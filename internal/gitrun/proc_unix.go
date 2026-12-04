//go:build !windows

package gitrun

import (
	"os/exec"
	"syscall"
)

// killTree 杀掉整个进程组（git 会派生子进程，例如 git-remote-https）。
func killTree(cmd *exec.Cmd) {
	if cmd.Process == nil {
		return
	}
	pgid := cmd.Process.Pid
	if cmd.SysProcAttr != nil && cmd.SysProcAttr.Setpgid {
		// 子进程自成一个进程组，负号代表整组
		_ = syscall.Kill(-pgid, syscall.SIGKILL)
		return
	}
	_ = cmd.Process.Kill()
}

// prepareCmd 让子进程运行在独立进程组中，便于整组取消。
func prepareCmd(cmd *exec.Cmd) {
	if cmd.SysProcAttr == nil {
		cmd.SysProcAttr = &syscall.SysProcAttr{}
	}
	cmd.SysProcAttr.Setpgid = true
}
