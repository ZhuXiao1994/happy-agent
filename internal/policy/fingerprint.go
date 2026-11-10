package policy

import (
	"os"
	"path/filepath"
	"sort"
	"strings"
)

// wsFingerprint 是工作区的轻量"指纹"：路径 → (大小, mtime)。
//
// 用途（里程碑 165）：**发现 Bash 改动了哪些文件**。
//
// 为什么需要：Edit/Write 走快照，可以 /undo；但 Bash 一整行命令，
// 事先无法知道它改哪些文件，所以一直没有快照——
// 于是 Bash 删掉/改掉的文件**救不回来，用户也不知道**。
//
// 四轮安全加固（161–164）共补了 26 条危险命令规则，但枚举永远有遗漏。
// 结构性兜底的价值在于：**不管命令怎么变，改动都能被发现**。
//
// 成本实测：1000 个文件约 28ms，相对一次 LLM 调用（10–100s）可忽略。
type wsFingerprint map[string]fileStamp

type fileStamp struct {
	Size  int64
	Mtime int64
}

// fingerprint 扫描 root 下的文件（跳过 .git 和已知的重型目录）。
func fingerprint(root string) wsFingerprint {
	fp := wsFingerprint{}
	if root == "" {
		return fp
	}
	_ = filepath.WalkDir(root, func(p string, d os.DirEntry, err error) error {
		if err != nil {
			return nil
		}
		if d.IsDir() {
			name := d.Name()
			// 跳过版本库与依赖目录：它们文件多、变化大，但不属于"用户工作产出"
			if name == ".git" || name == "node_modules" || name == "vendor" ||
				name == ".gocache" || name == ".gotmp" {
				return filepath.SkipDir
			}
			return nil
		}
		info, err := d.Info()
		if err != nil {
			return nil
		}
		fp[p] = fileStamp{Size: info.Size(), Mtime: info.ModTime().UnixNano()}
		return nil
	})
	return fp
}

// diff 返回两次指纹之间有变化的路径，按类别分组。
//
// added：执行后新出现的
// removed：执行后消失的
// modified：大小或 mtime 变了
func (a wsFingerprint) diff(b wsFingerprint) (added, removed, modified []string) {
	for p, sa := range a {
		sb, ok := b[p]
		if !ok {
			removed = append(removed, p)
			continue
		}
		if sa != sb {
			modified = append(modified, p)
		}
	}
	for p := range b {
		if _, ok := a[p]; !ok {
			added = append(added, p)
		}
	}
	sort.Strings(added)
	sort.Strings(removed)
	sort.Strings(modified)
	return
}

// isSignificant 判断这次变化是否值得告诉用户。
//
// 不是所有变化都要提示——构建产物、缓存文件会被大量改动，
// 每次都报告会变成噪音，反而让人忽略真正重要的提示。
func isSignificant(path string) bool {
	base := strings.ToLower(filepath.Base(path))
	switch filepath.Ext(base) {
	case ".o", ".a", ".obj", ".pdb", ".ilk", ".exp", ".lib":
		return false // 编译中间产物
	}
	if strings.HasSuffix(base, ".exe") && strings.Contains(strings.ToLower(path), "go-build") {
		return false
	}
	// 明确的临时/缓存目录
	for _, seg := range []string{"__pycache__", ".pytest_cache", "target/debug", "target/release"} {
		if strings.Contains(filepath.ToSlash(path), seg) {
			return false
		}
	}
	return true
}

// filterSignificant 过掉噪音，只留下值得报告的变化。
//
// 第二个返回值是被省略的条数。
//
// 里程碑 166：原来只返回前 limit 条，多余的**静默丢弃**——
// 一次 Bash 改了 50 个文件，用户只看到 20 条，以为就这些。
// 截断本身没问题（避免刷屏），但必须告诉用户"还有 N 个没列出"。
func filterSignificant(paths []string, limit int) (kept []string, omitted int) {
	kept = make([]string, 0, limit)
	for _, p := range paths {
		if !isSignificant(p) {
			continue
		}
		if len(kept) < limit {
			kept = append(kept, p)
		} else {
			omitted++
		}
	}
	return kept, omitted
}
