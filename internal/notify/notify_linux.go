//go:build linux

package notify

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
)

var errNoDesktop = errors.New("no Linux desktop session (DISPLAY/WAYLAND_DISPLAY/DBUS_SESSION_BUS_ADDRESS unset)")

func hasLinuxDesktop() bool {
	return os.Getenv("DISPLAY") != "" ||
		os.Getenv("WAYLAND_DISPLAY") != "" ||
		os.Getenv("DBUS_SESSION_BUS_ADDRESS") != ""
}

func sendOS(ctx context.Context, ev Event, cfg Settings) (string, error) {
	if !hasLinuxDesktop() {
		return "", errNoDesktop
	}
	urgency := "normal"
	if ev.Kind == KindApproval || ev.Kind == KindError {
		urgency = "critical"
	}
	if bin, err := exec.LookPath("notify-send"); err == nil {
		// 使用 "--" 终止选项解析，防止标题以 "-" 开头被解析成参数
		cmd := exec.CommandContext(ctx, bin, "--app-name=happy-agent", "--urgency="+urgency, "--", ev.Title, ev.Body)
		if out, err := cmd.CombinedOutput(); err == nil {
			return "notify-send", nil
		} else {
			return "", fmt.Errorf("notify-send: %w (%s)", err, clipText(string(out), 160))
		}
	}
	if bin, err := exec.LookPath("kdialog"); err == nil {
		cmd := exec.CommandContext(ctx, bin, "--title", ev.Title, "--passivepopup", ev.Body, "6")
		if err := cmd.Run(); err == nil {
			return "kdialog", nil
		}
	}
	if bin, err := exec.LookPath("zenity"); err == nil {
		text := ev.Title
		if ev.Body != "" {
			text += "\n" + ev.Body
		}
		cmd := exec.CommandContext(ctx, bin, "--notification", "--text="+text)
		if err := cmd.Run(); err == nil {
			return "zenity", nil
		}
	}
	return "", fmt.Errorf("no desktop notification tool found (notify-send / kdialog / zenity)")
}
