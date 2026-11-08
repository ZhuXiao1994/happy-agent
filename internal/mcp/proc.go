package mcp

import (
	"os"
	"os/exec"
	"runtime"
)

func lookupEnv(k string) (string, bool) { return os.LookupEnv(k) }

// killTree 杀掉进程树（Windows 用 taskkill，Unix 用 Kill）。
func killTree(cmd *exec.Cmd) {
	if cmd.Process == nil {
		return
	}
	if runtime.GOOS == "windows" {
		// taskkill /T 杀整棵树，避免残留子进程（docs/03 §7.2）
		if p, err := exec.LookPath("taskkill"); err == nil {
			kill := exec.Command(p, "/T", "/F", "/PID", itoa(cmd.Process.Pid))
			kill.Run()
			return
		}
	}
	cmd.Process.Kill()
}

func itoa(n int) string {
	if n == 0 {
		return "0"
	}
	var b []byte
	neg := n < 0
	if neg {
		n = -n
	}
	for n > 0 {
		b = append([]byte{byte('0' + n%10)}, b...)
		n /= 10
	}
	if neg {
		b = append([]byte{'-'}, b...)
	}
	return string(b)
}
