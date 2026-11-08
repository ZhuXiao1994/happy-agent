package perm

import "testing"

// 只读命令白名单的判定（plan 模式放行依据）。
func TestIsReadOnlyCommand(t *testing.T) {
	ro := []string{
		"ls -la",
		`Get-ChildItem -Recurse -Filter *.go`,
		`wc -l *.go`,
		`Get-Content a.txt`,
		`Select-String -Pattern "func" -Path *.go`,
		`git status`,
		`git log --oneline`,
		`go env GOMODCACHE`,
		`grep -rn "foo" .`,
		`cat a.txt`,
		// 管道接只读命令
		`ls | grep x`,
		`Get-ChildItem -Recurse -Filter *.go | Measure-Object`,
		`Get-ChildItem *.go | Sort-Object Length -Descending | Select-Object -First 1`,
		`(Get-ChildItem -Recurse -Filter *.go).Count`,
	}
	for _, c := range ro {
		if !IsReadOnlyCommand(c) {
			t.Errorf("应判为只读: %s", c)
		}
	}

	rw := []string{
		`echo hi > a.txt`,
		`rm a.txt`,
		`Remove-Item -Recurse x`,
		`Set-Content a.txt x`,
		`git commit -m x`,
		`git push`,
		`mkdir d`,
		`cp a b`,
		`mv a b`,
		`go install ./...`,
		`go get x`,
		`touch f`,
		`Get-ChildItem | Remove-Item`,
		`Get-Content a.txt | Set-Content b.txt`,
		`(New-Item x)`,
		`npm install`,
	}
	for _, c := range rw {
		if IsReadOnlyCommand(c) {
			t.Errorf("不应判为只读: %s", c)
		}
	}
}

// plan 模式下，只读命令应通过 Gate，写命令应被拒。
func TestPlanModeGate(t *testing.T) {
	root := t.TempDir()
	g, _ := NewGuard(Policy{Root: root, Boundary: BoundaryWorkspace})
	gate := NewGate(g, nil, ModePlan)

	for _, c := range []string{
		`Get-ChildItem -Recurse -Filter *.go`,
		`Get-ChildItem *.go | Measure-Object`,
		`echo hi`,
	} {
		if err := gate.CheckCommand(t.Context(), c); err != nil {
			t.Errorf("plan 模式应放行只读命令 %q，实得: %v", c, err)
		}
	}
	for _, c := range []string{
		`echo hi > a.txt`,
		`Remove-Item a.txt`,
		`Set-Content a.txt x`,
	} {
		if err := gate.CheckCommand(t.Context(), c); err == nil {
			t.Errorf("plan 模式应拒绝写命令 %q", c)
		}
	}
}
