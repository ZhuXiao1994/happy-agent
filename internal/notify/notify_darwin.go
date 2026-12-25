//go:build darwin

package notify

import (
	"context"
	"fmt"
	"os/exec"
)

// AppleScript 通过 argv 接收参数，避免任何引号或换行注入。
const darwinScriptWithSound = `on run argv
display notification (item 2 of argv) with title (item 1 of argv) sound name "Glass"
end run`

const darwinScriptSilent = `on run argv
display notification (item 2 of argv) with title (item 1 of argv)
end run`

func sendOS(ctx context.Context, ev Event, cfg Settings) (string, error) {
	if bin, err := exec.LookPath("terminal-notifier"); err == nil {
		args := []string{"-title", ev.Title, "-message", ev.Body, "-group", "happy-agent"}
		if cfg.Sound {
			args = append(args, "-sound", "Glass")
		}
		cmd := exec.CommandContext(ctx, bin, args...)
		if err := cmd.Run(); err == nil {
			return "terminal-notifier", nil
		}
	}
	script := darwinScriptSilent
	if cfg.Sound {
		script = darwinScriptWithSound
	}
	body := ev.Body
	if body == "" {
		body = ev.Title
	}
	cmd := exec.CommandContext(ctx, "/usr/bin/osascript", "-e", script, ev.Title, body)
	out, err := cmd.CombinedOutput()
	if err != nil {
		return "", fmt.Errorf("osascript: %w (%s)", err, clipText(string(out), 160))
	}
	return "osascript", nil
}
