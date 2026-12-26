package core

// 本文件实现基于真实磁盘字节的工作区版本指纹与纳入/排除规则（V113-P1-01）：
//   - 不以命令文本或工具参数字符串代替磁盘事实；
//   - 对外部编辑、删除、新建、重命名与生成器/Bash 改文件统一通过真实文件 SHA-256 感知；
//   - 对测试生成物、编译中间产物、缓存/VCS 目录定义明确排除规则，避免只读查询或测试噪音制造假变更；
//   - 扫描失败、超文件数上限或超时返回 Unknown=true，强制上层标 UNKNOWN 并要求重新验证，绝不静默假装未变。

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"
)

// 可在测试中覆写扫描阈值，用于确定性验证"无法确认工作区是否变化 → UNKNOWN"分支。
var (
	wsScanMaxFiles       = 20000
	wsScanMaxDuration    = 2 * time.Second
	wsHashMaxFileBytes   = int64(4 * 1024 * 1024)
	wsMaxStreamFileBytes = int64(256 * 1024 * 1024)
	wsScanMaxTotalBytes  = int64(512 * 1024 * 1024)
	// wsOnHashChunk 仅供单元测试注入读取期间并发修改以验证 TOCTOU → UNKNOWN，生产环境为 nil 零开销。
	wsOnHashChunk func(relPath string, bytesRead int64)
)

// WorkspaceSnapshot 是工作区在某一时刻的真实磁盘指纹快照。
type WorkspaceSnapshot struct {
	Root        string            `json:"root,omitempty"`
	Fingerprint string            `json:"fingerprint,omitempty"`
	Files       map[string]string `json:"files,omitempty"` // rel slash path -> content sha256 (streaming real bytes, never size:mtime)
	Unknown     bool              `json:"unknown,omitempty"`
	UnknownWhy  string            `json:"unknown_why,omitempty"`
	ScannedAt   time.Time         `json:"scanned_at,omitempty"`
}

// WorkspaceDiff 描述两次真实工作区快照之间的相关文件变化。
type WorkspaceDiff struct {
	Added    []string
	Removed  []string
	Modified []string
	Unknown  bool
	Why      string
}

// HasChanges 报告是否有任意相关文件新增、删除或修改。
func (d WorkspaceDiff) HasChanges() bool {
	return len(d.Added) > 0 || len(d.Removed) > 0 || len(d.Modified) > 0
}

// WorkspaceSkipDir 定义工作区版本指纹扫描的显式目录排除规则。
// 跳过 VCS 内部目录、依赖目录、本地工具缓存、测试缓存与 Bash 输出临时目录。
func WorkspaceSkipDir(name string) bool {
	low := strings.ToLower(strings.TrimSpace(name))
	if strings.HasPrefix(low, ".happy-bash-") {
		return true
	}
	switch low {
	case ".git", ".hg", ".svn",
		"node_modules", "vendor", ".venv", "venv",
		".gocache", ".gotmp",
		".happy", ".dsh", ".codex",
		".cache", "code cache", "gpucache",
		"__pycache__", ".pytest_cache", ".mypy_cache", ".ruff_cache",
		".tox", ".next", ".nuxt", ".turbo":
		return true
	}
	return false
}

// IsRelevantWorkspaceFile 定义单文件纳入/排除规则：
// 排除编译中间产物、测试覆盖率/剖析产物、编辑器临时文件与系统元数据；
// 其余源码、测试、配置、脚本、模板、构建描述文件全部纳入真实指纹。
func IsRelevantWorkspaceFile(relSlashPath string) bool {
	p := strings.ToLower(strings.TrimSpace(filepath.ToSlash(relSlashPath)))
	if p == "" {
		return false
	}
	// 路径段级别排除（仅排除确定性的构建产物、VCS/依赖与隐藏工具缓存，绝不静默排除业务源码如 internal/cache、pkg/log、internal/snapshots）
	for _, seg := range []string{
		"target/debug/", "target/release/", "go-build",
		"/.happy-bash-", "__pycache__/", ".pytest_cache/",
		"/.happy/", "/.dsh/", "/.codex/",
		"/.cache/", "/code cache/", "/gpucache/",
	} {
		if strings.Contains("/"+p, seg) {
			return false
		}
	}
	base := filepath.Base(p)
	switch base {
	case ".ds_store", "thumbs.db", "desktop.ini",
		"coverage.out", "coverage.txt", "cover.out", "cover.html",
		"cpu.prof", "mem.prof", "trace.out":
		return false
	}
	if strings.HasSuffix(base, ".test") || strings.HasSuffix(base, ".test.exe") {
		return false
	}
	switch filepath.Ext(base) {
	case ".o", ".a", ".obj", ".pdb", ".ilk", ".exp", ".lib",
		".pyc", ".pyo", ".class",
		".tmp", ".swp", ".swo", ".bak", ".orig":
		return false
	}
	return true
}

// SnapshotWorkspace 对工作区根目录做真实磁盘字节扫描，返回确定性指纹。
// 若根目录不可访问、文件数超上限或超时，返回 Unknown=true（绝不静默伪装未变化）。
func SnapshotWorkspace(root string) WorkspaceSnapshot {
	root = strings.TrimSpace(root)
	if root == "" {
		return WorkspaceSnapshot{Unknown: true, UnknownWhy: "未配置工作区根目录", ScannedAt: now()}
	}
	abs, err := filepath.Abs(root)
	if err != nil {
		return WorkspaceSnapshot{Root: root, Unknown: true, UnknownWhy: fmt.Sprintf("解析工作区路径失败: %v", err), ScannedAt: now()}
	}
	st, err := os.Stat(abs)
	if err != nil {
		return WorkspaceSnapshot{Root: abs, Unknown: true, UnknownWhy: fmt.Sprintf("工作区不可访问: %v", err), ScannedAt: now()}
	}
	if !st.IsDir() {
		return WorkspaceSnapshot{Root: abs, Unknown: true, UnknownWhy: "工作区路径不是目录", ScannedAt: now()}
	}

	files := map[string]string{}
	deadline := time.Now().Add(wsScanMaxDuration)
	remainBytes := wsScanMaxTotalBytes
	buf := make([]byte, 64*1024)
	count := 0
	unknownWhy := ""

	walkErr := filepath.WalkDir(abs, func(p string, d os.DirEntry, err error) error {
		if err != nil {
			if p == abs {
				unknownWhy = fmt.Sprintf("遍历工作区失败: %v", err)
				return filepath.SkipAll
			}
			// 个别子项权限受限或扫描期间瞬时消失：记为无法完整确认
			rel, rerr := filepath.Rel(abs, p)
			if rerr == nil && rel != "." && IsRelevantWorkspaceFile(rel) {
				unknownWhy = fmt.Sprintf("无法读取工作区条目 %s: %v", filepath.ToSlash(rel), err)
				return filepath.SkipAll
			}
			return nil
		}
		if p == abs {
			return nil
		}
		if d.IsDir() {
			if WorkspaceSkipDir(d.Name()) {
				return filepath.SkipDir
			}
			return nil
		}
		rel, rerr := filepath.Rel(abs, p)
		if rerr != nil {
			return nil
		}
		relSlash := filepath.ToSlash(rel)
		if !IsRelevantWorkspaceFile(relSlash) {
			return nil
		}
		count++
		if count > wsScanMaxFiles {
			unknownWhy = fmt.Sprintf("工作区相关文件数超过上限(%d)", wsScanMaxFiles)
			return filepath.SkipAll
		}
		if time.Now().After(deadline) {
			unknownWhy = fmt.Sprintf("工作区指纹扫描超时(%s)", wsScanMaxDuration)
			return filepath.SkipAll
		}
		// 跳过符号链接避免环路或逃逸出工作区，但记录链接目标文本以感知链接变更
		if d.Type()&os.ModeSymlink != 0 {
			target, lerr := os.Readlink(p)
			if lerr != nil {
				files[relSlash] = "symlink:unreadable"
			} else {
				files[relSlash] = "symlink:" + shortSHA256(target)
			}
			return nil
		}
		info, ierr := d.Info()
		if ierr != nil {
			if os.IsNotExist(ierr) {
				unknownWhy = fmt.Sprintf("扫描期间相关文件消失或被替换: %s", relSlash)
				return filepath.SkipAll
			}
			unknownWhy = fmt.Sprintf("读取文件元信息失败 %s: %v", relSlash, ierr)
			return filepath.SkipAll
		}
		if !info.Mode().IsRegular() {
			return nil
		}
		digest, herr := hashWorkspaceFile(p, relSlash, deadline, &remainBytes, buf)
		if herr != nil {
			if os.IsNotExist(herr) {
				unknownWhy = fmt.Sprintf("扫描期间相关文件消失或被替换: %s", relSlash)
				return filepath.SkipAll
			}
			unknownWhy = herr.Error()
			return filepath.SkipAll
		}
		files[relSlash] = digest
		return nil
	})
	if walkErr != nil && unknownWhy == "" {
		unknownWhy = fmt.Sprintf("扫描工作区异常: %v", walkErr)
	}
	if unknownWhy != "" {
		return WorkspaceSnapshot{
			Root:       abs,
			Unknown:    true,
			UnknownWhy: unknownWhy,
			ScannedAt:  now(),
		}
	}

	return WorkspaceSnapshot{
		Root:        abs,
		Fingerprint: computeSnapshotDigest(files),
		Files:       files,
		ScannedAt:   now(),
	}
}

func hashWorkspaceFile(path, relSlash string, deadline time.Time, remainBytes *int64, buf []byte) (string, error) {
	f, err := os.Open(path)
	if err != nil {
		if os.IsNotExist(err) {
			return "", err
		}
		return "", fmt.Errorf("读取文件内容失败 %s: %v", relSlash, err)
	}
	defer f.Close()

	beforeStat, err := f.Stat()
	if err != nil {
		return "", fmt.Errorf("读取文件元信息失败 %s: %v", relSlash, err)
	}
	if !beforeStat.Mode().IsRegular() {
		return "", fmt.Errorf("读取期间文件类型变化 %s", relSlash)
	}
	if beforeStat.Size() > wsMaxStreamFileBytes {
		return "", fmt.Errorf("文件 %s 超过真实内容哈希大小上限(%d bytes)", relSlash, wsMaxStreamFileBytes)
	}

	h := sha256.New()
	var totalRead int64
	var sinceCheck int64
	for {
		n, rerr := f.Read(buf)
		if n > 0 {
			if _, werr := h.Write(buf[:n]); werr != nil {
				return "", fmt.Errorf("计算文件哈希失败 %s: %v", relSlash, werr)
			}
			totalRead += int64(n)
			sinceCheck += int64(n)
			*remainBytes -= int64(n)
			if *remainBytes < 0 {
				return "", fmt.Errorf("工作区真实内容扫描总量超过上限(%d bytes)", wsScanMaxTotalBytes)
			}
			if wsOnHashChunk != nil {
				wsOnHashChunk(relSlash, totalRead)
			}
			if sinceCheck >= 256*1024 {
				sinceCheck = 0
				if time.Now().After(deadline) {
					return "", fmt.Errorf("工作区指纹扫描超时(%s)", wsScanMaxDuration)
				}
			}
		}
		if rerr != nil {
			if errors.Is(rerr, io.EOF) {
				break
			}
			return "", fmt.Errorf("读取文件内容失败 %s: %v", relSlash, rerr)
		}
	}

	afterStat, err1 := f.Stat()
	pathStat, err2 := os.Lstat(path)
	if err1 != nil || err2 != nil ||
		totalRead != beforeStat.Size() ||
		afterStat.Size() != beforeStat.Size() ||
		!afterStat.ModTime().Equal(beforeStat.ModTime()) ||
		!os.SameFile(beforeStat, pathStat) {
		return "", fmt.Errorf("读取期间文件发生变更: %s", relSlash)
	}
	return hex.EncodeToString(h.Sum(nil))[:16], nil
}

func computeSnapshotDigest(files map[string]string) string {
	keys := make([]string, 0, len(files))
	for k := range files {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	h := sha256.New()
	for _, k := range keys {
		fmt.Fprintf(h, "%s=%s\n", k, files[k])
	}
	return hex.EncodeToString(h.Sum(nil))[:16]
}

// DiffWorkspaceSnapshots 比对两次真实工作区快照，产出新增/删除/修改文件清单或 Unknown。
func DiffWorkspaceSnapshots(before, after WorkspaceSnapshot) WorkspaceDiff {
	if before.Unknown {
		return WorkspaceDiff{Unknown: true, Why: before.UnknownWhy}
	}
	if after.Unknown {
		return WorkspaceDiff{Unknown: true, Why: after.UnknownWhy}
	}
	if before.Fingerprint != "" && before.Fingerprint == after.Fingerprint {
		return WorkspaceDiff{}
	}
	var diff WorkspaceDiff
	for p, bh := range before.Files {
		ah, ok := after.Files[p]
		if !ok {
			diff.Removed = append(diff.Removed, p)
			continue
		}
		if ah != bh {
			diff.Modified = append(diff.Modified, p)
		}
	}
	for p := range after.Files {
		if _, ok := before.Files[p]; !ok {
			diff.Added = append(diff.Added, p)
		}
	}
	sort.Strings(diff.Added)
	sort.Strings(diff.Removed)
	sort.Strings(diff.Modified)
	return diff
}

// hasShellWriteOperator 保守判断命令文本是否包含显式重定向或写入/变更原语。
// 仅用于无真实磁盘根目录的合成测试或区分普通命令与纯验证/查询命令，绝不替代真实磁盘快照。
func hasShellWriteOperator(cmd string) bool {
	s := strings.TrimSpace(cmd)
	if s == "" {
		return false
	}
	// 排除常见 stderr 重定向如 2>&1，但捕获 > / >> 文件写入
	stripped := strings.ReplaceAll(s, "2>&1", "")
	stripped = strings.ReplaceAll(stripped, "1>&2", "")
	if strings.Contains(stripped, ">") {
		return true
	}
	low := " " + strings.ToLower(stripped) + " "
	for _, tok := range []string{
		" tee ", " set-content ", " add-content ", " out-file ", " new-item ",
		" remove-item ", " move-item ", " copy-item ", " rename-item ",
		" rm ", " mv ", " cp ", " touch ", " mkdir ", " patch ", " git apply ",
		" sed -i", " perl -i", " go generate", " gofmt -w",
	} {
		if strings.Contains(low, tok) {
			return true
		}
	}
	return false
}

// isValidationBashCommand 判断一条普通 Bash 工具调用是否属于明确的测试/构建/检查类验证命令。
// 文件写入（echo >）、信息查询（ls / git status）等普通命令不属于验证命令，不得记作验收通过。
func isValidationBashCommand(cmd string) bool {
	s := strings.TrimSpace(cmd)
	if s == "" || hasShellWriteOperator(s) {
		return false
	}
	low := strings.ToLower(s)
	// 取最后一个命令段或整个命令前缀做检查
	prefixes := []string{
		"go test", "go vet", "go build",
		"pytest", "python -m pytest", "python3 -m pytest", "python -m unittest", "python3 -m unittest",
		"npm test", "npm run test", "npm run build", "npm run lint", "npm run check",
		"pnpm test", "pnpm run test", "pnpm build", "pnpm lint",
		"yarn test", "yarn build", "yarn lint",
		"cargo test", "cargo check", "cargo clippy", "cargo build",
		"mvn test", "mvn verify", "gradle test", "./gradlew test",
		"dotnet test", "dotnet build", "ctest",
		"make test", "make check", "make lint", "make build",
		"eslint", "tsc", "npx tsc", "mypy", "ruff check", "flake8", "golangci-lint",
		"jest", "vitest", "mocha",
	}
	for _, p := range prefixes {
		if low == p || strings.HasPrefix(low, p+" ") || strings.Contains(low, "; "+p) || strings.Contains(low, "&& "+p) {
			return true
		}
	}
	if strings.Contains(low, "gate.ps1") {
		return true
	}
	return false
}

// isReadOnlyQueryCommand 判断无磁盘根目录场景下的纯只读查询命令（不产生工作区变更）。
func isReadOnlyQueryCommand(cmd string) bool {
	s := strings.TrimSpace(cmd)
	if s == "" || hasShellWriteOperator(s) {
		return false
	}
	low := strings.ToLower(s)
	for _, p := range []string{
		"ls", "dir", "pwd", "cat ", "head ", "tail ", "wc ", "find ", "which ", "where ",
		"grep ", "rg ", "git status", "git diff", "git log", "git branch", "git show", "git rev-parse",
		"get-childitem", "get-content", "get-location", "select-string", "test-path",
	} {
		if low == strings.TrimSpace(p) || strings.HasPrefix(low, p) {
			return true
		}
	}
	return false
}
