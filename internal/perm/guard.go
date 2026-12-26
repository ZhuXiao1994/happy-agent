// Package perm 实现权限判定：路径守卫、命令分析、三级决策（docs/05）。
package perm

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
)

// Decision 是三态权限判定。
type Decision int

const (
	Allow Decision = iota
	Ask
	Deny
)

func (d Decision) String() string {
	switch d {
	case Allow:
		return "allow"
	case Ask:
		return "ask"
	default:
		return "deny"
	}
}

// Boundary 是边界档位（docs/05 §3.1）。
type Boundary string

const (
	BoundaryWorkspace Boundary = "workspace"
	BoundaryGlobal    Boundary = "global"
)

// Policy 是权限策略。
type Policy struct {
	Root     string   // 工作区根（绝对路径）
	Boundary Boundary // workspace | global
	ReadOnly bool     // plan 模式强制只读
	// 额外允许的工作区外可写目录（来自"本目录允许"）
	ExtraWritableDirs []string
}

// Guard 基于工作区与边界判定路径。
//
// mu 保护 policy 里**运行时会变**的字段（ReadOnly 随 /mode 进出 plan 切换、
// ExtraWritableDirs 随"本目录允许"增长）。判定发生在工具 goroutine、
// 修改发生在 REPL goroutine，必须加锁（里程碑 206）。
type Guard struct {
	mu     sync.RWMutex
	policy Policy
	root   string // EvalSymlinks 后的根
}

// NewGuard 创建守卫。root 会被解析为绝对路径并尽可能解析符号链接。
func NewGuard(p Policy) (*Guard, error) {
	abs, err := filepath.Abs(p.Root)
	if err != nil {
		return nil, fmt.Errorf("解析工作区路径失败: %w", err)
	}
	real := abs
	if r, err := filepath.EvalSymlinks(abs); err == nil {
		real = r
	}
	g := &Guard{policy: p, root: real}
	g.policy.Root = real
	return g, nil
}

// Root 返回解析后的工作区根。
func (g *Guard) Root() string { return g.root }

// PolicyBoundary 返回当前边界档位（workspace | global）。
func (g *Guard) PolicyBoundary() Boundary {
	if g == nil {
		return BoundaryWorkspace
	}
	g.mu.RLock()
	defer g.mu.RUnlock()
	return g.policy.Boundary
}

// SetBoundary 更新边界档位（/perm global|workspace 切换时调用，并发安全）。
//
// 里程碑 220：Guard 的 policy 是**启动时**建好的，/perm 只改了 liveSession
// 里的展示字段，判定侧一直用旧边界。真实症状：底栏已经写"权限：所有目录"，
// Read / Bash 仍然报"在工作区外（当前边界为 workspace）"。
//
// 判定发生在工具 goroutine、切换发生在 REPL goroutine，必须与 PolicyBoundary /
// Read / Write 用同一把锁。未知值按最保守的 workspace 处理。
func (g *Guard) SetBoundary(b Boundary) {
	if g == nil {
		return
	}
	if b != BoundaryGlobal {
		b = BoundaryWorkspace
	}
	g.mu.Lock()
	g.policy.Boundary = b
	g.mu.Unlock()
}

// SetReadOnly 更新"plan 强制只读"开关。
//
// 由 /mode 切换调用：进 plan 置 true，出 plan 恢复 false（docs/14 §3.2）。
// 判定侧在 Write 里读它，必须与 SetReadOnly 用同一把锁。
func (g *Guard) SetReadOnly(on bool) {
	if g == nil {
		return
	}
	g.mu.Lock()
	g.policy.ReadOnly = on
	g.mu.Unlock()
}

// ReadOnly 报告当前是否处于"强制只读"状态。
func (g *Guard) ReadOnly() bool {
	if g == nil {
		return false
	}
	g.mu.RLock()
	defer g.mu.RUnlock()
	return g.policy.ReadOnly
}

// Write 判定一次写入操作是否允许。
func (g *Guard) Write(path string) Decision {
	abs, inRoot, err := g.resolve(path)
	if err != nil {
		return Deny
	}
	g.mu.RLock()
	defer g.mu.RUnlock()
	if g.policy.ReadOnly {
		return Deny
	}
	if isSystemProtected(abs) {
		return Deny // 系统保护目录：永久 Deny，连 Ask 都不给（docs/05 §3.6）
	}
	if inRoot {
		return Allow // 工作区内：由模式决定是否询问（yolo 不询问）
	}
	// 工作区外写入：必须授权（docs/05 §3.5）
	if g.policy.Boundary == BoundaryWorkspace {
		return Deny
	}
	if g.isExtraWritableLocked(abs) {
		return Allow
	}
	return Ask // 越界写：永不静默，yolo 也不能跳过
}

// Read 判定一次读取操作是否允许。
func (g *Guard) Read(path string) Decision {
	abs, inRoot, err := g.resolve(path)
	_ = abs
	if err != nil {
		return Deny
	}
	if inRoot {
		return Allow
	}
	g.mu.RLock()
	boundary := g.policy.Boundary
	g.mu.RUnlock()
	if boundary == BoundaryWorkspace {
		return Deny
	}
	return Allow // global 边界：全盘可读
}

// resolve 把用户路径解析为绝对路径，并判断是否在工作区内。
func (g *Guard) resolve(p string) (abs string, inRoot bool, err error) {
	var target string
	// 跨平台绝对路径判断：
	// Windows 上 filepath.IsAbs("/etc/passwd") 返回 false，但它明显是 Unix 绝对路径，
	// 在 Windows 下属于"工作区外"，必须按越界处理。
	if filepath.IsAbs(p) || strings.HasPrefix(p, "/") || hasDriveLetter(p) {
		if filepath.IsAbs(p) {
			target = filepath.Clean(p)
		} else {
			// Unix 风格绝对路径在 Windows 下无法 Clean 成合法路径，
			// 直接判定为工作区外（返回一个不可能在 root 之下的值）
			return p, false, nil
		}
	} else {
		target = filepath.Join(g.root, p)
	}
	resolved := evalSymlinksForTarget(target)
	return resolved, isWithin(g.root, resolved), nil
}

// hasDriveLetter 判断是否形如 C:\ 或 C:/。
func hasDriveLetter(p string) bool {
	if len(p) < 2 {
		return false
	}
	c := p[0]
	if !(c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z') {
		return false
	}
	return p[1] == ':'
}

// isExtraWritableLocked 判断是否落在某个已授权可写目录内。
// 调用方必须持有 g.mu 的读锁（Write 已持锁）。
func (g *Guard) isExtraWritableLocked(abs string) bool {
	labs := strings.ToLower(abs)
	for _, d := range g.policy.ExtraWritableDirs {
		rd := evalSymlinksForTarget(d)
		if isWithin(rd, labs) || strings.EqualFold(rd, labs) {
			return true
		}
	}
	return false
}

// IsGranted 报告 path 是否落在已通过“本目录允许”显式授权的工作区内目录。
// 仅用于 TierAutoApprovable 的 workspace 写操作去重询问；
// 越界路径、软链接/junction 逃逸、系统保护目录以及 TierMustApprove 绝不会被豁免。
func (g *Guard) IsGranted(path string) bool {
	if g == nil {
		return false
	}
	abs, inRoot, err := g.resolve(path)
	if err != nil || !inRoot || isSystemProtected(abs) {
		return false
	}
	g.mu.RLock()
	defer g.mu.RUnlock()
	return g.isExtraWritableLocked(abs)
}

// GrantDir 记录一个已授权可写的工作区内目录（"本目录允许"）。
// 仅允许工作区内、非系统保护的真实目录（自动解析相对路径、软链接与 Windows junction）；
// 越界路径或系统保护路径将被静默拒绝，绝不扩大边界。
func (g *Guard) GrantDir(dir string) {
	if g == nil || strings.TrimSpace(dir) == "" {
		return
	}
	abs, inRoot, err := g.resolve(dir)
	if err != nil || !inRoot || isSystemProtected(abs) {
		return
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	for _, existing := range g.policy.ExtraWritableDirs {
		if strings.EqualFold(existing, abs) {
			return
		}
	}
	g.policy.ExtraWritableDirs = append(g.policy.ExtraWritableDirs, abs)
}

// GrantedDirs 返回当前已通过“本目录允许”授权的工作区内目录（相对工作区根，'/' 分隔，已去重排序）。
func (g *Guard) GrantedDirs() []string {
	if g == nil {
		return nil
	}
	g.mu.RLock()
	raw := append([]string(nil), g.policy.ExtraWritableDirs...)
	g.mu.RUnlock()
	if len(raw) == 0 {
		return nil
	}
	seen := make(map[string]struct{}, len(raw))
	out := make([]string, 0, len(raw))
	for _, d := range raw {
		abs, inRoot, err := g.resolve(d)
		if err != nil || !inRoot || isSystemProtected(abs) {
			continue
		}
		rel, rerr := filepath.Rel(g.root, abs)
		if rerr != nil {
			continue
		}
		rel = filepath.ToSlash(rel)
		if rel == "" {
			rel = "."
		}
		key := strings.ToLower(rel)
		if _, ok := seen[key]; ok {
			continue
		}
		seen[key] = struct{}{}
		out = append(out, rel)
	}
	// 简单选择排序避免新增 import
	for i := 0; i < len(out); i++ {
		for j := i + 1; j < len(out); j++ {
			if out[j] < out[i] {
				out[i], out[j] = out[j], out[i]
			}
		}
	}
	return out
}

// evalSymlinksForTarget 对目标求符号链接；目标不存在时对最近存在的祖先求值
// （docs/05 §3.2：Write 新文件场景）。
//
// 里程碑 109：**必须额外处理 Windows junction**。
//
// 实测（Go 1.26 / Windows）：
//   - `mklink /J` 创建目录联接**不需要管理员权限**，普通用户就能建
//   - `filepath.EvalSymlinks` 对 junction **不做解析**，原样返回
//   - 对 junction 下的文件则直接报 "cannot find the path specified"
//   - 于是旧逻辑走进"祖先求值"分支，把未解析的路径当成工作区内 → **边界被绕过**
//
// junction 在 Lstat 下表现为 ModeIrregular（普通目录是 ModeDir）。
// 非 Windows 平台不会出现这种形态，检查是安全的。
func evalSymlinksForTarget(target string) string {
	if r, err := filepath.EvalSymlinks(target); err == nil {
		if !isJunction(r) {
			return r
		}
		target = r
	}
	dir := filepath.Dir(target)
	base := filepath.Base(target)
	for {
		if r, err := filepath.EvalSymlinks(dir); err == nil && !isJunction(r) {
			return filepath.Join(r, base)
		}
		// 这一级是 junction：读出它指向的真实目录，再继续
		if isJunction(dir) {
			if real := resolveJunction(dir); real != "" {
				return filepath.Join(real, base)
			}
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			return target
		}
		base = filepath.Join(filepath.Base(dir), base)
		dir = parent
	}
}

// isJunction 判断路径是否是一个 Windows 目录联接。
//
// junction 的 Lstat 模式带 ModeIrregular 且不是普通目录/文件。
// 这在 Windows 上稳定可判；其它平台不会产生这种形态。
func isJunction(path string) bool {
	info, err := os.Lstat(path)
	if err != nil {
		return false
	}
	return info.Mode()&os.ModeIrregular != 0
}

// resolveJunction 返回 junction 指向的真实路径（未解析到最终根，只解一层）。
//
// 用 os.Readlink 读；Windows 上会返回 `\\?\Global\C:\...` 这种前缀形式，
// 需要剥掉。失败返回空串，调用方应当按"无法确认"处理。
func resolveJunction(path string) string {
	r, err := os.Readlink(path)
	if err != nil {
		return ""
	}
	r = strings.TrimPrefix(r, `\\?\Global\`)
	r = strings.TrimPrefix(r, `\\?\`)
	if !filepath.IsAbs(r) {
		return ""
	}
	return filepath.Clean(r)
}

// isWithin 判断 target 是否在 root 之下（防前缀陷阱 C:\proj-evil vs C:\proj）。
func isWithin(root, target string) bool {
	r := strings.ToLower(strings.TrimRight(root, string(filepath.Separator)))
	t := strings.ToLower(strings.TrimRight(target, string(filepath.Separator)))
	if r == t {
		return true
	}
	return strings.HasPrefix(t, r+string(filepath.Separator))
}

// systemProtected 是永久禁写的系统目录（docs/05 §3.6）。
//
// 规格：任何模式、任何边界（含 global / yolo）下，写这些目录一律 Deny，
// 彻底拦截，不给"逐次授权"的机会。覆盖 Windows / Linux / macOS 三平台核心系统路径。
var systemProtected = func() []string {
	var out []string
	if os.PathSeparator == '\\' {
		drive := os.Getenv("SystemDrive")
		if drive == "" {
			drive = "C:"
		}
		for _, p := range []string{
			`Windows`, `Program Files`, `Program Files (x86)`, `ProgramData`,
			`boot`, `Recovery`, `EFI`, `Windows.old`,
			`$Recycle.Bin`, `System Volume Information`, `pagefile.sys`, `hiberfil.sys`,
			`ProgramData\Microsoft`,
		} {
			out = append(out, drive+`\`+p)
		}
	} else {
		// Linux / macOS 共用清单（不存在的目录不影响：isWithin 只会匹配真实命中）。
		out = []string{
			"/etc", "/usr", "/bin", "/sbin", "/lib", "/lib64", "/boot",
			"/sys", "/proc", "/dev", "/root", "/srv", "/var/lib",
			"/System", "/Library", "/private", "/cores", "/Applications",
		}
	}
	return out
}()

// isSystemProtected 判断路径是否落在系统保护目录内。
//
// 除正常的"在保护目录之下"外，额外兜底一种截断情形：当命令里的含空格路径
// 没加引号、被分词器切断时（如 `New-Item C:\Program Files\evil.txt` 被切成
// `C:\Program` + `Files\evil.txt`），前半段 `C:\Program` 不是任何保护目录的
// 子路径，却可能是保护目录的前缀。这种情况一律按命中处理（宁可误拦），
// 防止系统核心目录删除被空格绕过。
func isSystemProtected(abs string) bool {
	for _, sp := range systemProtected {
		if isWithin(sp, abs) {
			return true
		}
		// 截断兜底：abs 是某个保护目录的前缀片段（如 C:\Program ⊂ C:\Program Files）。
		if isPrefixSegment(sp, abs) {
			return true
		}
	}
	return false
}

// isPrefixSegment 判断 candidate 是否是保护目录 protected 在分隔符边界上的
// 路径前缀片段。例如 protected=`C:\Program Files`、candidate=`C:\Program`
// → 命中（`C:\Program` 后面紧跟分隔符/空格，是 `C:\Program Files` 的前缀）。
//
// 要求前缀至少到第二段（含盘符/分隔符），避免 `C:` 或 `/u` 这种过短片段误判。
func isPrefixSegment(protected, candidate string) bool {
	p := strings.ToLower(strings.TrimRight(protected, string(filepath.Separator)))
	c := strings.ToLower(strings.TrimRight(candidate, string(filepath.Separator)))
	if c == "" || len(c) >= len(p) {
		return false
	}
	if !strings.HasPrefix(p, c) {
		return false
	}
	// candidate 必须在分隔符边界处截断：protected 在 c 之后紧跟分隔符，或（Windows）
	// 紧跟空格——因为含空格的保护目录名（Program Files）被分词器从空格处切断。
	next := p[len(c)]
	if next == filepath.Separator {
		return true
	}
	return filepath.Separator == '\\' && next == ' '
}
