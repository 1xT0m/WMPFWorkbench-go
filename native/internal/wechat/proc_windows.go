//go:build windows

package wechat

import (
	"os/exec"
	"syscall"
)

// hideWindow detaches the sidecar from the GUI console, matching the other
// sidecars (dumpclient, wxapkg): CREATE_NO_WINDOW stops the console from being
// created at all; HideWindow covers any window the child might still own.
func hideWindow(cmd *exec.Cmd) {
	cmd.SysProcAttr = &syscall.SysProcAttr{
		HideWindow:    true,
		CreationFlags: 0x08000000, // CREATE_NO_WINDOW
	}
}
