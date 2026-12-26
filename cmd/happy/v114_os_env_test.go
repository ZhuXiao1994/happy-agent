package main

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"
)

func TestV114_InspectEnvWriteStatusAndWebState(t *testing.T) {
	origInt := detectProcessIntegrityFn
	origProbe := probeWorkspaceWritableFn
	origExe := executablePathFn
	t.Cleanup(func() {
		detectProcessIntegrityFn = origInt
		probeWorkspaceWritableFn = origProbe
		executablePathFn = origExe
	})

	executablePathFn = func() (string, error) { return `C:\sandbox\build\happy.exe`, nil }

	t.Run("plan_mode_never_probes_disk_but_reports_low_integrity", func(t *testing.T) {
		probed := 0
		detectProcessIntegrityFn = func() (bool, string) { return true, "Low" }
		probeWorkspaceWritableFn = func(string) (bool, string) {
			probed++
			return true, ""
		}
		st := inspectEnvWriteStatus(t.TempDir(), false)
		if probed != 0 {
			t.Fatalf("plan mode must not probe disk, got %d probes", probed)
		}
		if !st.LowIntegrity || st.WorkspaceWritable || st.WorkspaceProbed {
			t.Fatalf("unexpected low integrity status in plan mode: %+v", st)
		}
		if !strings.Contains(st.Reason, "低完整性") || !strings.Contains(st.FixHint, `icacls "C:\sandbox\build\happy.exe" /setintegritylevel medium`) {
			t.Fatalf("unexpected reason/fixHint: %+v", st)
		}
	})

	t.Run("non_plan_mode_probes_real_writable_workspace", func(t *testing.T) {
		detectProcessIntegrityFn = func() (bool, string) { return false, "Medium" }
		probeWorkspaceWritableFn = origProbe
		st := inspectEnvWriteStatus(t.TempDir(), true)
		if st.LowIntegrity || !st.WorkspaceProbed || !st.WorkspaceWritable {
			t.Fatalf("expected writable medium-integrity workspace, got %+v", st)
		}
	})

	t.Run("dir_read_only_without_low_integrity", func(t *testing.T) {
		detectProcessIntegrityFn = func() (bool, string) { return false, "Medium" }
		probeWorkspaceWritableFn = func(string) (bool, string) { return false, "Access is denied." }
		st := inspectEnvWriteStatus(t.TempDir(), true)
		if st.LowIntegrity || !st.WorkspaceProbed || st.WorkspaceWritable {
			t.Fatalf("expected read-only dir status, got %+v", st)
		}
		if !strings.Contains(st.Reason, "无操作系统写权限") {
			t.Fatalf("unexpected dir read-only reason: %+v", st)
		}
	})

	t.Run("web_api_state_caches_and_refreshes_on_mode_change", func(t *testing.T) {
		probed := 0
		detectProcessIntegrityFn = func() (bool, string) { return false, "Medium" }
		probeWorkspaceWritableFn = func(string) (bool, string) {
			probed++
			return false, "Access is denied."
		}
		ws := t.TempDir()
		live := &liveSession{mode: "plan", boundary: "workspace", wsRoot: ws}
		wh := newWebHost(live)

		// Plan 下不探针
		rec := doWebJSON(t, wh.handler(), http.MethodGet, "/api/state", nil)
		if rec.Code != http.StatusOK {
			t.Fatalf("status=%d body=%s", rec.Code, rec.Body.String())
		}
		var st1 struct {
			EnvWrite EnvWriteStatus `json:"envWrite"`
		}
		if err := json.Unmarshal(rec.Body.Bytes(), &st1); err != nil {
			t.Fatal(err)
		}
		if probed != 0 || st1.EnvWrite.WorkspaceProbed {
			t.Fatalf("plan /api/state must not probe disk, probed=%d env=%+v", probed, st1.EnvWrite)
		}

		// 切到 build 后立即刷新探针并缓存
		live.SetMode("build")
		_ = doWebJSON(t, wh.handler(), http.MethodGet, "/api/state", nil)
		rec2 := doWebJSON(t, wh.handler(), http.MethodGet, "/api/state", nil)
		var st2 struct {
			EnvWrite EnvWriteStatus `json:"envWrite"`
		}
		if err := json.Unmarshal(rec2.Body.Bytes(), &st2); err != nil {
			t.Fatal(err)
		}
		if probed != 1 || !st2.EnvWrite.WorkspaceProbed || st2.EnvWrite.WorkspaceWritable {
			t.Fatalf("expected 1 cached probe reporting read-only dir, probed=%d env=%+v", probed, st2.EnvWrite)
		}
	})
}
