package config

import (
	"path/filepath"
	"testing"
)

func TestNotifyConfigDefaultsAndSaveRoundTrip(t *testing.T) {
	cfg := Defaults()
	if !cfg.Notify.Enabled || cfg.Notify.MinSeconds != 10 || !cfg.Notify.OnDone || !cfg.Notify.OnApproval || !cfg.Notify.OnError || !cfg.Notify.Sound || cfg.Notify.Channel != "auto" {
		t.Fatalf("unexpected default Notify config: %+v", cfg.Notify)
	}

	path := filepath.Join(t.TempDir(), "config.toml")
	// 先写一个 provider 确保 SaveNotify 保留其它段
	if err := UpsertProvider(path, ProviderConfig{Name: "p1", BaseURL: "https://example.com/v1", Model: "m1"}, true); err != nil {
		t.Fatalf("UpsertProvider: %v", err)
	}
	want := NotifyConfig{
		Enabled:    false,
		MinSeconds: 25,
		OnDone:     true,
		OnApproval: false,
		OnError:    true,
		Sound:      false,
		Channel:    "flash",
	}
	if err := SaveNotify(path, want); err != nil {
		t.Fatalf("SaveNotify: %v", err)
	}

	got := Defaults()
	if err := applyFile(got, path); err != nil {
		t.Fatalf("applyFile: %v", err)
	}
	if got.Notify != want {
		t.Fatalf("Notify mismatch:\ngot  %+v\nwant %+v", got.Notify, want)
	}
	if _, ok := got.Providers["p1"]; !ok {
		t.Fatalf("SaveNotify clobbered existing [providers.p1] section")
	}
}
