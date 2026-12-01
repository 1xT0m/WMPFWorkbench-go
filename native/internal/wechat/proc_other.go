//go:build !windows

package wechat

import "os/exec"

// hideWindow is a no-op outside Windows, where the flag does not exist.
func hideWindow(cmd *exec.Cmd) {}
