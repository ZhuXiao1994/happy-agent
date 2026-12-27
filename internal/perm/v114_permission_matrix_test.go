package perm

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"testing"
)

// TestV114_PermissionMatrix 完整锁死 v1.14 最终拍板的 6 行权限矩阵：
//   - 授权范围内只读操作：Plan / Ask / Auto 均直接通过（0 次弹窗）
//   - 工作区内修改文件：Ask 询问（MustApprove=false，支持本目录允许），Auto 直接通过，Plan 硬拒
//   - 工作区内普通非只读 Bash：Ask 询问（MustApprove=false），Auto 直接通过，Plan 硬拒
//   - Global 下工作区外写入：Ask 与 Auto 均必须人工确认（MustApprove=true，ChoiceAlwaysDir 不豁免）
//   - 不可逆 / 敏感 / 不确定副作用命令 / EnvVarPaths / MCP：Ask 与 Auto 均必须人工确认（MustApprove=true）
//   - 硬禁止操作、系统保护目录、Workspace 越界、Plan 写入：全部硬拒（0 次弹窗）
func TestV114_PermissionMatrix(t *testing.T) {
	ctx := context.Background()
	root := t.TempDir()
	outside := filepath.Join(t.TempDir(), "outside.txt")

	t.Run("readonly_ops_zero_prompts", func(t *testing.T) {
		for _, b := range []Boundary{BoundaryWorkspace, BoundaryGlobal} {
			g, _ := NewGuard(Policy{Root: root, Boundary: b})
			for _, lvl := range []ApprovalLevel{LevelReadOnly, LevelAsk, LevelAuto} {
				ap := &tierCountingApprover{choice: ChoiceNo}
				gate := NewGate(g, ap, ModeBuild)
				gate.SetApprovalLevel(lvl)
				for _, cmd := range []string{"Get-ChildItem", "git status", "ls -la", "Get-Content a.txt"} {
					if err := gate.CheckCommand(ctx, cmd); err != nil {
						t.Errorf("%s/%s 只读命令 %q 应直接通过，实得: %v", b, lvl, cmd, err)
					}
				}
				if len(ap.reqs) != 0 {
					t.Errorf("%s/%s 只读命令不应弹窗，实得 %d 次", b, lvl, len(ap.reqs))
				}
			}
		}
	})

	t.Run("workspace_file_write_ask_vs_auto_vs_plan", func(t *testing.T) {
		g, _ := NewGuard(Policy{Root: root, Boundary: BoundaryWorkspace})

		// Plan：硬拒，0 弹窗
		apPlan := &tierCountingApprover{choice: ChoiceYes}
		planGate := NewGate(g, apPlan, ModePlan)
		if err := planGate.CheckWrite(ctx, "Write", "a.txt", ""); err == nil || len(apPlan.reqs) != 0 {
			t.Fatalf("Plan 写入应硬拒且不弹窗，err=%v reqs=%d", err, len(apPlan.reqs))
		}

		// Auto：直接通过，0 弹窗
		apAuto := &tierCountingApprover{choice: ChoiceNo}
		autoGate := NewGate(g, apAuto, ModeBuild)
		autoGate.SetApprovalLevel(LevelAuto)
		if err := autoGate.CheckWrite(ctx, "Write", "a.txt", ""); err != nil || len(apAuto.reqs) != 0 {
			t.Fatalf("Auto 工作区内写入应直接通过，err=%v reqs=%d", err, len(apAuto.reqs))
		}

		// Ask：询问（MustApprove=false）；ChoiceNo 拒；ChoiceYes 通过
		apNo := &tierCountingApprover{choice: ChoiceNo}
		askGate := NewGate(g, apNo, ModeBuild)
		askGate.SetApprovalLevel(LevelAsk)
		if err := askGate.CheckWrite(ctx, "Write", "sub/a.txt", ""); err == nil {
			t.Fatal("Ask 工作区内写入拒绝时必须报错")
		}
		if len(apNo.reqs) != 1 || apNo.reqs[0].MustApprove {
			t.Fatalf("Ask 工作区内写入应为 TierAutoApprovable，实得 %+v", apNo.reqs)
		}

		// Ask + ChoiceAlwaysDir：后续同目录不再重复弹窗
		apAlways := &tierCountingApprover{choice: ChoiceAlwaysDir}
		askGateAlways := NewGate(g, apAlways, ModeBuild)
		askGateAlways.SetApprovalLevel(LevelAsk)
		if err := askGateAlways.CheckWrite(ctx, "Write", "granted/one.txt", ""); err != nil {
			t.Fatalf("ChoiceAlwaysDir 首次写入应放行: %v", err)
		}
		if err := askGateAlways.CheckWrite(ctx, "Write", "granted/two.txt", ""); err != nil {
			t.Fatalf("ChoiceAlwaysDir 同目录二次写入应放行: %v", err)
		}
		if len(apAlways.reqs) != 1 {
			t.Fatalf("ChoiceAlwaysDir 后同目录不应重复询问，实得 %d 次", len(apAlways.reqs))
		}
	})

	t.Run("workspace_ordinary_bash_ask_vs_auto_vs_plan", func(t *testing.T) {
		g, _ := NewGuard(Policy{Root: root, Boundary: BoundaryWorkspace})
		cmds := []string{
			`Set-Content a.txt "hi"`,
			`echo hi > a.txt`,
			`Remove-Item a.txt`,
			`go build ./...`,
			`go test ./...`,
		}
		for _, cmd := range cmds {
			// Plan：硬拒
			apPlan := &tierCountingApprover{choice: ChoiceYes}
			planGate := NewGate(g, apPlan, ModePlan)
			if err := planGate.CheckCommand(ctx, cmd); err == nil || len(apPlan.reqs) != 0 {
				t.Errorf("Plan 下非只读命令 %q 应硬拒不弹窗，err=%v reqs=%d", cmd, err, len(apPlan.reqs))
			}

			// Ask：普通审批
			apAsk := &tierCountingApprover{choice: ChoiceYes}
			askGate := NewGate(g, apAsk, ModeBuild)
			askGate.SetApprovalLevel(LevelAsk)
			if err := askGate.CheckCommand(ctx, cmd); err != nil {
				t.Errorf("Ask 下经确认命令 %q 应放行: %v", cmd, err)
			}
			if len(apAsk.reqs) != 1 || apAsk.reqs[0].MustApprove {
				t.Errorf("Ask 下普通工作区命令 %q 应为 TierAutoApprovable，实得 %+v", cmd, apAsk.reqs)
			}

			// Auto：直接通过
			apAuto := &tierCountingApprover{choice: ChoiceNo}
			autoGate := NewGate(g, apAuto, ModeBuild)
			autoGate.SetApprovalLevel(LevelAuto)
			if err := autoGate.CheckCommand(ctx, cmd); err != nil || len(apAuto.reqs) != 0 {
				t.Errorf("Auto 下普通工作区命令 %q 应直接通过，err=%v reqs=%d", cmd, err, len(apAuto.reqs))
			}
		}
	})

	t.Run("global_outside_write_must_approve_both_ask_and_auto", func(t *testing.T) {
		g, _ := NewGuard(Policy{Root: root, Boundary: BoundaryGlobal})
		for _, lvl := range []ApprovalLevel{LevelAsk, LevelAuto} {
			// nil approver 必须拒
			nilGate := NewGate(g, nil, ModeBuild)
			nilGate.SetApprovalLevel(lvl)
			if err := nilGate.CheckWrite(ctx, "Write", outside, ""); err == nil {
				t.Errorf("global/%s 无审批器写工作区外必须拒", lvl)
			}
			if err := nilGate.CheckCommand(ctx, `Set-Content "`+outside+`" x`); err == nil {
				t.Errorf("global/%s 无审批器 Bash 写工作区外必须拒", lvl)
			}

			// ChoiceAlwaysDir 不得豁免 MustApprove 的越界写
			ap := &tierCountingApprover{choice: ChoiceAlwaysDir}
			gate := NewGate(g, ap, ModeBuild)
			gate.SetApprovalLevel(lvl)
			if err := gate.CheckWrite(ctx, "Write", outside, ""); err != nil {
				t.Fatalf("global/%s 首次确认应放行: %v", lvl, err)
			}
			if err := gate.CheckWrite(ctx, "Write", outside, ""); err != nil {
				t.Fatalf("global/%s 二次确认应放行: %v", lvl, err)
			}
			if len(ap.reqs) != 2 || !ap.reqs[0].MustApprove || !ap.reqs[1].MustApprove {
				t.Errorf("global/%s 越界写不得被 ChoiceAlwaysDir 记住豁免，实得 reqs=%+v", lvl, ap.reqs)
			}

			// Bash 写工作区外：只弹 1 次 MustApprove（不因 TierAutoApprovable 二次弹窗）
			ap.reqs = nil
			ap.choice = ChoiceYes
			if err := gate.CheckCommand(ctx, `Set-Content "`+outside+`" x`); err != nil {
				t.Errorf("global/%s Bash 越界写经确认应放行: %v", lvl, err)
			}
			if len(ap.reqs) != 1 || !ap.reqs[0].MustApprove {
				t.Errorf("global/%s Bash 越界写应只触发 1 次 MustApprove，实得 %+v", lvl, ap.reqs)
			}
		}
	})

	t.Run("irreversible_and_uncertain_commands_must_approve", func(t *testing.T) {
		g, _ := NewGuard(Policy{Root: root, Boundary: BoundaryWorkspace})
		cmds := []string{
			`git push origin main`,
			`git reset --hard`,
			`eval "echo hi"`,
			`Start-Process notepad.exe`,
			`ssh user@host uptime`,
			`curl -X POST https://example.com/api`,
			`npm install -g typescript`,
			`kubectl apply -f deploy.yaml`,
			`terraform apply`,
			`gh pr merge 1`,
			`bash -c "touch a.txt"`,
			`cmd /c dir`,
			`echo $(whoami) > a.txt`,
		}
		for _, lvl := range []ApprovalLevel{LevelAsk, LevelAuto} {
			for _, cmd := range cmds {
				ap := &tierCountingApprover{choice: ChoiceNo}
				gate := NewGate(g, ap, ModeBuild)
				gate.SetApprovalLevel(lvl)
				err := gate.CheckCommand(ctx, cmd)
				if err == nil || len(ap.reqs) != 1 || !ap.reqs[0].MustApprove {
					t.Errorf("%s 命令 %q 必须触发 MustApprove 并在拒绝后报错，err=%v reqs=%+v", lvl, cmd, err, ap.reqs)
				}
			}
		}
	})

	t.Run("M01_plan_overrides_saved_auto_and_restores_on_exit", func(t *testing.T) {
		g, _ := NewGuard(Policy{Root: root, Boundary: BoundaryGlobal})
		ap := &tierCountingApprover{choice: ChoiceYes}
		gate := NewGate(g, ap, ModeBuild)
		gate.SetApprovalLevel(LevelAuto)

		// 进 Plan：即使保存的是 Auto + Global，有效档位也强制 ReadOnly
		gate.SetModePreservingApproval(ModePlan)
		if gate.ApprovalLevel() != LevelReadOnly {
			t.Fatalf("Plan 下有效档位应为 read-only，实得 %q", gate.ApprovalLevel())
		}
		if gate.SavedApprovalLevel() != LevelAuto {
			t.Fatalf("Plan 下保存的档位应仍为 auto，实得 %q", gate.SavedApprovalLevel())
		}
		if err := gate.CheckWrite(ctx, "Write", "a.txt", ""); err == nil || len(ap.reqs) != 0 {
			t.Fatalf("Plan+saved Auto+Global 写文件必须硬拒不弹窗，err=%v reqs=%d", err, len(ap.reqs))
		}
		if err := gate.CheckCommand(ctx, `Set-Content a.txt hi`); err == nil || len(ap.reqs) != 0 {
			t.Fatalf("Plan+saved Auto+Global 非只读命令必须硬拒不弹窗，err=%v reqs=%d", err, len(ap.reqs))
		}
		// Plan 下 SetApprovalLevel(LevelAuto) 仍不可突破 Plan 只读
		gate.SetApprovalLevel(LevelAuto)
		if gate.ApprovalLevel() != LevelReadOnly || !g.ReadOnly() {
			t.Fatal("Plan 模式下 SetApprovalLevel(auto) 不得解除只读锁定")
		}

		// 退出 Plan 回到 Build：恢复之前显式保存的 Auto
		gate.SetModePreservingApproval(ModeBuild)
		if gate.ApprovalLevel() != LevelAuto || g.ReadOnly() {
			t.Fatalf("退出 Plan 后应恢复 saved Auto，got=%q ro=%v", gate.ApprovalLevel(), g.ReadOnly())
		}
		if err := gate.CheckWrite(ctx, "Write", "a.txt", ""); err != nil || len(ap.reqs) != 0 {
			t.Fatalf("恢复 Auto 后工作区内写入应自动放行，err=%v reqs=%d", err, len(ap.reqs))
		}
	})

	t.Run("M04_build_loop_switch_preserves_approval_and_boundary", func(t *testing.T) {
		g, _ := NewGuard(Policy{Root: root, Boundary: BoundaryWorkspace})
		ap := &tierCountingApprover{choice: ChoiceNo}
		gate := NewGate(g, ap, ModeBuild)
		gate.SetApprovalLevel(LevelAsk)

		gate.SetModePreservingApproval(ModeLoop)
		if gate.ApprovalLevel() != LevelAsk {
			t.Fatalf("Build(Ask) → Loop 不得静默提权为 Auto，实得 %q", gate.ApprovalLevel())
		}
		if g.PolicyBoundary() != BoundaryWorkspace {
			t.Fatalf("Build → Loop 不得扩大边界，实得 %q", g.PolicyBoundary())
		}
		if err := gate.CheckWrite(ctx, "Write", "a.txt", ""); err == nil || len(ap.reqs) != 1 || ap.reqs[0].MustApprove {
			t.Fatalf("Loop(Ask) 下工作区内写入仍应询问（MustApprove=false），err=%v reqs=%+v", err, ap.reqs)
		}

		ap.reqs = nil
		gate.SetModePreservingApproval(ModeBuild)
		if gate.ApprovalLevel() != LevelAsk {
			t.Fatalf("Loop(Ask) → Build 仍应保持 Ask，实得 %q", gate.ApprovalLevel())
		}
	})

	t.Run("choice_always_dir_hardening_and_visibility", func(t *testing.T) {
		ws := t.TempDir()
		extDir := t.TempDir()
		subDir := filepath.Join(ws, "sub")
		if err := os.MkdirAll(subDir, 0o755); err != nil {
			t.Fatal(err)
		}

		// 1) 拒绝授权工作区外或相对逃逸目录
		g, _ := NewGuard(Policy{Root: ws, Boundary: BoundaryGlobal})
		g.GrantDir(extDir)
		g.GrantDir("../outside")
		if got := g.GrantedDirs(); len(got) != 0 {
			t.Fatalf("GrantDir 不得接受工作区外或逃逸路径，实得 %v", got)
		}

		// 2) ChoiceAlwaysDir 授权工作区子目录后可见且同目录去重
		ap := &tierCountingApprover{choice: ChoiceAlwaysDir}
		askGate := NewGate(g, ap, ModeBuild)
		askGate.SetApprovalLevel(LevelAsk)
		if err := askGate.CheckWrite(ctx, "Write", "sub/a.txt", ""); err != nil {
			t.Fatalf("首次写入 sub/a.txt 应放行: %v", err)
		}
		if err := askGate.CheckWrite(ctx, "Write", "sub/b.txt", ""); err != nil {
			t.Fatalf("同目录二次写入 sub/b.txt 应免问放行: %v", err)
		}
		if len(ap.reqs) != 1 {
			t.Fatalf("已授权目录不应重复询问，实得 %d 次", len(ap.reqs))
		}
		dirs := g.GrantedDirs()
		if len(dirs) != 1 || dirs[0] != "sub" {
			t.Fatalf("GrantedDirs 应返回 [\"sub\"]，实得 %v", dirs)
		}

		// 3) 相对逃逸路径 sub/../../outside.txt 绝不被豁免
		ap.reqs = nil
		ap.choice = ChoiceNo
		if err := askGate.CheckWrite(ctx, "Write", "sub/../../outside.txt", ""); err == nil || len(ap.reqs) != 1 || !ap.reqs[0].MustApprove {
			t.Fatalf("Global 下相对逃逸路径仍须 MustApprove，err=%v reqs=%+v", err, ap.reqs)
		}
		wsGuard, _ := NewGuard(Policy{Root: ws, Boundary: BoundaryWorkspace})
		wsGuard.GrantDir("sub")
		apWS := &tierCountingApprover{choice: ChoiceYes}
		wsGate := NewGate(wsGuard, apWS, ModeBuild)
		wsGate.SetApprovalLevel(LevelAsk)
		if err := wsGate.CheckWrite(ctx, "Write", "sub/../../outside.txt", ""); err == nil || len(apWS.reqs) != 0 {
			t.Fatalf("Workspace 下相对逃逸路径必须硬拒不弹窗，err=%v reqs=%d", err, len(apWS.reqs))
		}

		// 4) 软链接 / Windows junction 逃逸绝不被已授权目录豁免
		linkPath := filepath.Join(subDir, "link")
		linked := false
		if err := os.Symlink(extDir, linkPath); err == nil {
			linked = true
		} else if runtime.GOOS == "windows" {
			if out, jerr := exec.Command("cmd", "/c", "mklink", "/J", linkPath, extDir).CombinedOutput(); jerr == nil {
				linked = true
			} else {
				t.Logf("跳过 symlink/junction 用例（无权限创建）: %v %s", jerr, string(out))
			}
		}
		if linked {
			defer os.Remove(linkPath)
			apLink := &tierCountingApprover{choice: ChoiceYes}
			wsLinkGate := NewGate(wsGuard, apLink, ModeBuild)
			wsLinkGate.SetApprovalLevel(LevelAsk)
			if err := wsLinkGate.CheckWrite(ctx, "Write", "sub/link/evil.txt", ""); err == nil || len(apLink.reqs) != 0 {
				t.Fatalf("Workspace 下经授权目录内的 link 逃逸必须硬拒不弹窗，err=%v reqs=%d", err, len(apLink.reqs))
			}
			apGlobLink := &tierCountingApprover{choice: ChoiceNo}
			globLinkGate := NewGate(g, apGlobLink, ModeBuild)
			globLinkGate.SetApprovalLevel(LevelAsk)
			if err := globLinkGate.CheckWrite(ctx, "Write", "sub/link/evil.txt", ""); err == nil || len(apGlobLink.reqs) != 1 || !apGlobLink.reqs[0].MustApprove {
				t.Fatalf("Global 下经授权目录内的 link 逃逸仍须 MustApprove，err=%v reqs=%+v", err, apGlobLink.reqs)
			}
		}

		// 5) 即使授权工作区根 '.'，敏感命令 / EnvVarPaths / MCP / 硬禁止仍严格拦截
		g.GrantDir(".")
		ap.reqs = nil
		ap.choice = ChoiceNo
		for _, cmd := range []string{
			`git push origin main`,
			`eval "echo hi"`,
			`Set-Content "$env:TEMP\x.txt" hi`,
		} {
			ap.reqs = nil
			if err := askGate.CheckCommand(ctx, cmd); err == nil || len(ap.reqs) != 1 || !ap.reqs[0].MustApprove {
				t.Errorf("授权工作区根后敏感命令 %q 仍须 MustApprove，err=%v reqs=%+v", cmd, err, ap.reqs)
			}
		}
		ap.reqs = nil
		if err := askGate.CheckForeignTool(ctx, "mcp__fs__write", "a", "{}"); err == nil || len(ap.reqs) != 1 || !ap.reqs[0].MustApprove {
			t.Errorf("授权工作区根后 MCP 工具仍须 MustApprove，err=%v reqs=%+v", err, ap.reqs)
		}
		ap.reqs = nil
		if err := askGate.CheckCommand(ctx, `rm -rf /`); err == nil || len(ap.reqs) != 0 {
			t.Errorf("授权工作区根后硬禁止命令仍须硬拒不弹窗，err=%v reqs=%d", err, len(ap.reqs))
		}

		// 6) Bash 工具选择 ChoiceAlwaysDir 不得写入垃圾目录
		gBash, _ := NewGuard(Policy{Root: ws, Boundary: BoundaryWorkspace})
		apBash := &tierCountingApprover{choice: ChoiceAlwaysDir}
		bashGate := NewGate(gBash, apBash, ModeBuild)
		bashGate.SetApprovalLevel(LevelAsk)
		if err := bashGate.CheckCommand(ctx, `Set-Content a.txt x`); err != nil {
			t.Fatalf("Bash ChoiceAlwaysDir 应仅本次放行: %v", err)
		}
		if got := gBash.GrantedDirs(); len(got) != 0 {
			t.Fatalf("Bash 选择 ChoiceAlwaysDir 不得记录 GrantedDirs，实得 %v", got)
		}
	})

	t.Run("full_approval_auto_allows_must_approve_but_keeps_hard_denies_and_plan_lock", func(t *testing.T) {
		outsideFile := filepath.Join(outside, "full-ok.txt")

		// 1) Global + Full：自动放行工作区外写、$env:TEMP、敏感命令、嵌套 shell、MCP（0 弹窗）
		gGlobal, err := NewGuard(Policy{Root: root, Boundary: BoundaryGlobal})
		if err != nil {
			t.Fatal(err)
		}
		ap := &tierCountingApprover{choice: ChoiceNo}
		fullGate := NewGate(gGlobal, ap, ModeBuild)
		fullGate.SetApprovalLevel(LevelFull)

		if err := fullGate.CheckWrite(ctx, "Write", outsideFile, "ok"); err != nil {
			t.Fatalf("Global+Full 应自动放行工作区外写: %v", err)
		}
		for _, cmd := range []string{
			`New-Item -Path "$env:TEMP\x.txt" -ItemType File`,
			`git push origin feat`,
			`pwsh -Command "Set-Content a.txt x"`,
		} {
			if err := fullGate.CheckCommand(ctx, cmd); err != nil {
				t.Fatalf("Global+Full 应自动放行 %q: %v", cmd, err)
			}
		}
		if err := fullGate.CheckForeignTool(ctx, "mcp__fs__write", "a", "{}"); err != nil {
			t.Fatalf("Global+Full 应自动放行 MCP 工具: %v", err)
		}
		if len(ap.reqs) != 0 {
			t.Fatalf("Global+Full 上述操作应 0 弹窗，实得 %d: %+v", len(ap.reqs), ap.reqs)
		}

		// 2) Global + Full：硬禁止命令与系统保护目录仍永远拒绝（0 弹窗）
		for _, cmd := range []string{`rm -rf /`, `format C:`, `reg add HKCU\Software\Test`, `iex "ls"`} {
			if err := fullGate.CheckCommand(ctx, cmd); err == nil {
				t.Fatalf("Global+Full 仍须硬拒绝危险命令 %q", cmd)
			}
		}
		// 平台自适配：真实系统保护目录断言不能删除，Linux 使用对应的系统保护路径。
		protectedWrite := "/etc/happy-evil.txt"
		if runtime.GOOS == "windows" {
			protectedWrite = `C:\Windows\System32\evil.txt`
		}
		if err := fullGate.CheckWrite(ctx, "Write", protectedWrite, "x"); err == nil {
			t.Fatalf("Global+Full 仍须硬拒绝系统保护目录写入")
		}
		if len(ap.reqs) != 0 {
			t.Fatalf("硬拒绝不得弹窗，实得 %d: %+v", len(ap.reqs), ap.reqs)
		}

		// 3) Workspace + Full：工作区外写入仍硬拒绝（不因 Full 突破 Boundary）
		gWS, _ := NewGuard(Policy{Root: root, Boundary: BoundaryWorkspace})
		wsFullGate := NewGate(gWS, ap, ModeBuild)
		wsFullGate.SetApprovalLevel(LevelFull)
		if err := wsFullGate.CheckWrite(ctx, "Write", outsideFile, "x"); err == nil || len(ap.reqs) != 0 {
			t.Fatalf("Workspace+Full 仍须硬拒工作区外写，err=%v reqs=%d", err, len(ap.reqs))
		}

		// 4) Plan + saved Full + Global：仍强制只读，退出 Plan 恢复 Full
		fullGate.SetModePreservingApproval(ModePlan)
		if fullGate.ApprovalLevel() != LevelReadOnly || !gGlobal.ReadOnly() {
			t.Fatalf("Plan 必须覆盖 Full 强制为 ReadOnly，got=%q ro=%v", fullGate.ApprovalLevel(), gGlobal.ReadOnly())
		}
		if err := fullGate.CheckWrite(ctx, "Write", "a.txt", "x"); err == nil || len(ap.reqs) != 0 {
			t.Fatalf("Plan+saved Full 写入必须硬拒且 0 弹窗，err=%v reqs=%d", err, len(ap.reqs))
		}
		fullGate.SetModePreservingApproval(ModeBuild)
		if fullGate.ApprovalLevel() != LevelFull || gGlobal.ReadOnly() {
			t.Fatalf("退出 Plan 后应恢复 saved Full，got=%q ro=%v", fullGate.ApprovalLevel(), gGlobal.ReadOnly())
		}
	})
}
