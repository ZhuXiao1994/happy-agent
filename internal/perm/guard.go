// Package perm 实现权限判定：路径守卫、命令分析、三级决策（docs/05）。
package perm

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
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
type Guard struct {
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

// Write 判定一次写入操作是否允许。
func (g *Guard) Write(path string) Decision {
	abs, inRoot, err := g.resolve(path)
	if err != nil {
		return Deny
	}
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
	if g.isExtraWritable(abs) {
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
	if g.policy.Boundary == BoundaryWorkspace {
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

// isExtraWritable 判断是否落在某个已授权可写目录内。
func (g *Guard) isExtraWritable(abs string) bool {
	labs := strings.ToLower(abs)
	for _, d := range g.policy.ExtraWritableDirs {
		rd := evalSymlinksForTarget(d)
		if isWithin(rd, labs) || strings.EqualFold(rd, labs) {
			return true
		}
	}
	return false
}

// GrantDir 记录一个可写目录（"本目录允许"）。
func (g *Guard) GrantDir(dir string) {
	abs, _ := filepath.Abs(dir)
	g.policy.ExtraWritableDirs = append(g.policy.ExtraWritableDirs, abs)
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
var systemProtected = func() []string {
	var out []string
	if os.PathSeparator == '\\' {
		drive := os.Getenv("SystemDrive")
		if drive == "" {
			drive = "C:"
		}
		for _, p := range []string{
			`Windows`, `Program Files`, `Program Files (x86)`, `boot`, `Recovery`,
			`ProgramData\Microsoft`,
		} {
			out = append(out, drive+`\`+p)
		}
	} else {
		out = []string{"/etc", "/usr", "/bin", "/sbin", "/boot", "/System", "/Library/LaunchDaemons"}
	}
	return out
}()

// isSystemProtected 判断路径是否落在系统保护目录内。
func isSystemProtected(abs string) bool {
	for _, sp := range systemProtected {
		if isWithin(sp, abs) {
			return true
		}
	}
	return false
}
