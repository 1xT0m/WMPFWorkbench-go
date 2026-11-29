//go:build windows

package hostruntime

import (
	"encoding/csv"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
)

func listenerOwner(port int) string {
	pid := netstatListenerPID(port, systemProcessExe("netstat.exe"))
	if pid == "" {
		return ""
	}
	name := tasklistProcessName(pid, systemProcessExe("tasklist.exe"))
	if name == "" {
		return fmt.Sprintf("pid=%s", pid)
	}
	return fmt.Sprintf("pid=%s process=%s", pid, name)
}

func systemProcessExe(name string) string {
	root := os.Getenv("SystemRoot")
	if root == "" {
		root = `C:\Windows`
	}
	path := filepath.Join(root, "System32", name)
	if _, err := os.Stat(path); err == nil {
		return path
	}
	return name
}

func netstatListenerPID(port int, executable string) string {
	raw, err := exec.Command(executable, "-ano", "-p", "tcp").Output()
	if err != nil {
		return ""
	}
	for _, line := range strings.Split(string(raw), "\n") {
		if pid, ok := parseListenerLine(line, port); ok {
			return pid
		}
	}
	return ""
}

func parseListenerLine(line string, port int) (string, bool) {
	fields := strings.Fields(strings.TrimSpace(line))
	if len(fields) < 5 || !strings.EqualFold(fields[3], "LISTENING") {
		return "", false
	}
	address := fields[1]
	index := strings.LastIndex(address, ":")
	if index < 0 {
		return "", false
	}
	got, err := strconv.Atoi(address[index+1:])
	if err != nil || got != port {
		return "", false
	}
	return fields[4], true
}

func tasklistProcessName(pid, executable string) string {
	raw, err := exec.Command(executable, "/fo", "csv", "/nh").Output()
	if err != nil {
		return ""
	}
	return parseTasklistName(string(raw), pid)
}

func parseTasklistName(output, pid string) string {
	reader := csv.NewReader(strings.NewReader(output))
	reader.FieldsPerRecord = -1
	rows, err := reader.ReadAll()
	if err != nil {
		return ""
	}
	for _, row := range rows {
		if len(row) >= 2 && strings.TrimSpace(row[1]) == pid {
			return strings.TrimSpace(row[0])
		}
	}
	return ""
}
