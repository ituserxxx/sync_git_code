//go:build windows

package gitrun

import (
	"os/exec"
	"strconv"
)

// killTree 在 Windows 上通过 taskkill 杀掉进程树。
func killTree(cmd *exec.Cmd) {
	if cmd.Process == nil {
		return
	}
	pid := strconv.Itoa(cmd.Process.Pid)
	kill := exec.Command("taskkill", "/T", "/F", "/PID", pid)
	_ = kill.Run()
	_ = cmd.Process.Kill()
}

// prepareCmd Windows 下无需额外设置（默认创建独立进程）。
func prepareCmd(cmd *exec.Cmd) {}
