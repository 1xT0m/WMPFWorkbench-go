//go:build windows

package wechat

import (
	"os/exec"
	"syscall"
)

// hideWindow prevents the console subsystem sidecar from flashing a terminal
// window when the GUI (itself windowless) spawns it.
func hideWindow(cmd *exec.Cmd) {
	cmd.SysProcAttr = &syscall.SysProcAttr{HideWindow: true}
}
