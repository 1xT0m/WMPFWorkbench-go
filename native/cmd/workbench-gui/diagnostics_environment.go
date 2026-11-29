package main

import (
	"context"
	"crypto/sha256"
	"encoding/csv"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	goruntime "runtime"
	"sort"
	"strconv"
	"strings"
	"time"

	"wmpfworkbench/internal/hostruntime"
)

const (
	diagnosticEnvironmentSchema = 1
	diagnosticRuntimeVersion    = "5.10.7300.414"
	diagnosticRuntimeHashLimit  = int64(1 << 30)
	diagnosticRuntimeFileLimit  = 20000
	diagnosticBundleFileLimit   = 80
)

type diagnosticEnvironment struct {
	Schema      int                      `json:"schema"`
	CapturedAt  string                   `json:"captured_at"`
	AppVersion  string                   `json:"app_version"`
	GoVersion   string                   `json:"go_version"`
	OS          string                   `json:"os"`
	Arch        string                   `json:"arch"`
	Executable  string                   `json:"executable"`
	WorkingDir  string                   `json:"working_dir"`
	TempDir     string                   `json:"temp_dir"`
	Paths       map[string]string        `json:"paths"`
	Env         map[string]string        `json:"env"`
	Runtime     diagnosticRuntimeSummary `json:"runtime"`
	Bundle      diagnosticBundle         `json:"bundle"`
	Processes   diagnosticProcessReport  `json:"processes"`
	Ports       diagnosticPortReport     `json:"ports"`
	Sidecar     diagnosticSidecar        `json:"sidecar"`
	Account     diagnosticAccountSummary `json:"account"`
	Limitations []string                 `json:"limitations,omitempty"`
}

type diagnosticRuntimeSummary struct {
	Root            string                         `json:"root"`
	ExpectedVersion string                         `json:"expected_version"`
	Exists          bool                           `json:"exists"`
	OK              bool                           `json:"ok"`
	Missing         []string                       `json:"missing,omitempty"`
	Mismatched      []string                       `json:"mismatched,omitempty"`
	Checks          []hostruntime.RuntimeFileCheck `json:"checks"`
	FileCount       int                            `json:"file_count"`
	DirectoryCount  int                            `json:"directory_count"`
	TotalBytes      int64                          `json:"total_bytes"`
	HashComplete    bool                           `json:"hash_complete"`
	HashedBytes     int64                          `json:"hashed_bytes"`
	HashLimitBytes  int64                          `json:"hash_limit_bytes"`
	TreeSHA256      string                         `json:"tree_sha256,omitempty"`
	InventoryError  string                         `json:"inventory_error,omitempty"`
}

type diagnosticRuntimeFiles struct {
	Root            string                  `json:"root"`
	RootRaw         string                  `json:"-"`
	ExpectedVersion string                  `json:"expected_version"`
	Exists          bool                    `json:"exists"`
	FileCount       int                     `json:"file_count"`
	DirectoryCount  int                     `json:"directory_count"`
	TotalBytes      int64                   `json:"total_bytes"`
	HashComplete    bool                    `json:"hash_complete"`
	HashedBytes     int64                   `json:"hashed_bytes"`
	HashLimitBytes  int64                   `json:"hash_limit_bytes"`
	TreeSHA256      string                  `json:"tree_sha256,omitempty"`
	Truncated       bool                    `json:"truncated"`
	Error           string                  `json:"error,omitempty"`
	Files           []diagnosticRuntimeFile `json:"files"`
}

type diagnosticRuntimeFile struct {
	Path    string `json:"path"`
	Bytes   int64  `json:"bytes"`
	Mode    string `json:"mode,omitempty"`
	ModTime string `json:"mod_time,omitempty"`
	SHA256  string `json:"sha256,omitempty"`
	Error   string `json:"error,omitempty"`
	Skipped string `json:"skipped,omitempty"`
}

type diagnosticBundle struct {
	Root      string                          `json:"root"`
	Versions  []string                        `json:"versions,omitempty"`
	Files     []diagnosticBundleFile          `json:"files"`
	Overrides map[string]diagnosticBundleFile `json:"overrides,omitempty"`
	Error     string                          `json:"error,omitempty"`
}

type diagnosticBundleFile struct {
	Path   string `json:"path"`
	Bytes  int64  `json:"bytes"`
	SHA256 string `json:"sha256,omitempty"`
	Error  string `json:"error,omitempty"`
}

type diagnosticProcessReport struct {
	CapturedAt string              `json:"captured_at"`
	Error      string              `json:"error,omitempty"`
	Items      []diagnosticProcess `json:"items"`
}

type diagnosticProcess struct {
	Name    string `json:"name"`
	PID     string `json:"pid"`
	Session string `json:"session,omitempty"`
	Memory  string `json:"memory,omitempty"`
}

type diagnosticPortReport struct {
	CapturedAt string           `json:"captured_at"`
	Error      string           `json:"error,omitempty"`
	Items      []diagnosticPort `json:"items"`
}

type diagnosticPort struct {
	Port    int    `json:"port"`
	PID     string `json:"pid"`
	Process string `json:"process,omitempty"`
	Address string `json:"address"`
}

type diagnosticSidecar struct {
	Configured        bool     `json:"configured"`
	Exe               string   `json:"exe,omitempty"`
	ExeSHA256         string   `json:"exe_sha256,omitempty"`
	BaseURL           string   `json:"base_url,omitempty"`
	Workspace         string   `json:"workspace,omitempty"`
	Reachable         bool     `json:"reachable"`
	Status            string   `json:"status,omitempty"`
	Online            bool     `json:"online"`
	AccountCount      int      `json:"account_count"`
	CurrentOpenIDHash string   `json:"current_openid_sha256_12,omitempty"`
	CurrentOpenID     string   `json:"-"`
	Warnings          []string `json:"warnings,omitempty"`
	Error             string   `json:"error,omitempty"`
}

type diagnosticAccountSummary struct {
	SidecarOpenIDHash  string   `json:"sidecar_openid_sha256_12,omitempty"`
	SelectedOpenIDHash string   `json:"selected_openid_sha256_12,omitempty"`
	Mismatch           string   `json:"mismatch,omitempty"`
	ProfileUserIDs     []string `json:"profile_user_ids"`
	ProfileNote        string   `json:"profile_note"`
}

func collectDiagnosticEnvironment(root string, b *Backend) (diagnosticEnvironment, diagnosticRuntimeFiles, diagnosticBundle, diagnosticProcessReport, diagnosticPortReport) {
	now := time.Now()
	root, _ = filepath.Abs(root)
	env := diagnosticEnvironment{
		Schema: diagnosticEnvironmentSchema, CapturedAt: now.Format(time.RFC3339),
		AppVersion: appVersion, GoVersion: goruntime.Version(), OS: goruntime.GOOS, Arch: goruntime.GOARCH,
		WorkingDir: redactDiagnosticText(mustWorkingDir(), root, os.TempDir()),
		TempDir:    redactDiagnosticText(os.TempDir(), root, os.TempDir()),
		Paths:      diagnosticPaths(root, b),
		Env:        diagnosticEnv(root),
		Limitations: []string{
			"processes/ports use tasklist/netstat snapshots; a process can exit between snapshots",
			"runtime files and bundle files are read-only hashes; no file content is included",
		},
	}
	env.Executable = redactDiagnosticText(mustExecutable(), root, os.TempDir())
	runtimeFiles := collectDiagnosticRuntime(root, b)
	env.Runtime = diagnosticRuntimeSummary{
		Root: runtimeFiles.Root, ExpectedVersion: runtimeFiles.ExpectedVersion,
		Exists: runtimeFiles.Exists, OK: false,
		FileCount: runtimeFiles.FileCount, DirectoryCount: runtimeFiles.DirectoryCount,
		TotalBytes: runtimeFiles.TotalBytes, HashComplete: runtimeFiles.HashComplete,
		HashedBytes: runtimeFiles.HashedBytes, HashLimitBytes: runtimeFiles.HashLimitBytes,
		TreeSHA256: runtimeFiles.TreeSHA256, InventoryError: runtimeFiles.Error,
	}
	inspection := hostruntime.InspectRuntime(context.Background(), runtimeFiles.RootRaw)
	env.Runtime.OK = inspection.OK
	env.Runtime.Missing = inspection.Missing
	env.Runtime.Mismatched = inspection.Mismatched
	env.Runtime.Checks = inspection.Checks
	bundle := collectDiagnosticBundle(root)
	env.Bundle = bundle
	processes := collectDiagnosticProcesses()
	env.Processes = processes
	ports := collectDiagnosticPorts(processes)
	env.Ports = ports
	env.Sidecar = collectDiagnosticSidecar(b, root)
	selected := ""
	profile := filepath.Join(root, "data", "runtime-profile")
	if b != nil && b.svc != nil {
		profile = b.svc.Paths.Profile
		if values, err := b.svc.Config.Read(); err == nil {
			selected, _ = values["selected_account"].(string)
		}
	}
	env.Account = collectAccountSummary(profile, selected, env.Sidecar.CurrentOpenID)
	return env, runtimeFiles, bundle, processes, ports
}

func collectAccountSummary(profile, selectedOpenID, sidecarOpenID string) diagnosticAccountSummary {
	out := diagnosticAccountSummary{ProfileUserIDs: []string{}}
	if sidecarOpenID != "" {
		out.SidecarOpenIDHash = shortDiagnosticHash(sidecarOpenID)
	}
	if selectedOpenID != "" {
		out.SelectedOpenIDHash = shortDiagnosticHash(selectedOpenID)
	}
	if out.SidecarOpenIDHash != "" && out.SelectedOpenIDHash != "" && out.SidecarOpenIDHash != out.SelectedOpenIDHash {
		out.Mismatch = "selected_account_differs_from_sidecar"
	}
	entries, err := os.ReadDir(filepath.Join(profile, "users"))
	if err == nil {
		for _, entry := range entries {
			name := entry.Name()
			if !entry.IsDir() || len(name) != 32 || !isHex32(name) {
				continue
			}
			out.ProfileUserIDs = append(out.ProfileUserIDs, name)
		}
		sort.Strings(out.ProfileUserIDs)
	}
	out.ProfileNote = "profile user ids are opaque runtime identifiers; they are recorded but not treated as openid"
	return out
}

func isHex32(value string) bool {
	for _, c := range value {
		if (c < '0' || c > '9') && (c < 'a' || c > 'f') && (c < 'A' || c > 'F') {
			return false
		}
	}
	return true
}

func diagnosticPaths(root string, b *Backend) map[string]string {
	out := map[string]string{
		"root": root, "out": filepath.Join(root, "out"), "data": filepath.Join(root, "data"),
		"profile":  filepath.Join(root, "data", "runtime-profile"),
		"runtime":  filepath.Join(root, "runtime", diagnosticRuntimeVersion),
		"data_bin": filepath.Join(root, "data", "bin"), "temp": os.TempDir(),
	}
	if b != nil && b.svc != nil {
		out["root"] = b.svc.Paths.Root
		out["out"] = b.svc.Paths.Out
		out["data"] = b.svc.Paths.Data
		out["profile"] = b.svc.Paths.Profile
		out["runtime"] = b.svc.Paths.Runtime
	}
	for key, value := range out {
		out[key] = redactDiagnosticText(value, root, os.TempDir())
	}
	return out
}

func diagnosticEnv(root string) map[string]string {
	keys := []string{
		"WMPF_RUNTIME_DIR", "WMPF_DATA_ROOT", "WMPF_HOST_PATH", "WMPF_OBSERVER_PATH",
		"WMPF_OBSERVER_DLL", "WXAPKG_DUMP_EXE", "WX_DUMP_EXE", "WXAPKG_REMOTE_HOME",
		"TEMP", "TMP", "LOCALAPPDATA", "PROGRAMDATA", "PROCESSOR_ARCHITECTURE", "OS",
	}
	out := map[string]string{}
	for _, key := range keys {
		if value := strings.TrimSpace(os.Getenv(key)); value != "" {
			out[key] = redactDiagnosticText(value, root, os.TempDir())
		}
	}
	return out
}

func collectDiagnosticRuntime(root string, b *Backend) diagnosticRuntimeFiles {
	runtimeRoot := filepath.Join(root, "runtime", diagnosticRuntimeVersion)
	if b != nil && b.svc != nil {
		runtimeRoot = b.svc.Paths.Runtime
	}
	out := diagnosticRuntimeFiles{
		Root: redactDiagnosticText(runtimeRoot, root, os.TempDir()), RootRaw: runtimeRoot,
		ExpectedVersion: diagnosticRuntimeVersion,
		HashLimitBytes:  diagnosticRuntimeHashLimit, HashComplete: true,
		Files: []diagnosticRuntimeFile{},
	}
	st, err := os.Stat(runtimeRoot)
	if err != nil {
		out.Error = redactDiagnosticText(err.Error(), root, os.TempDir())
		out.HashComplete = false
		return out
	}
	if !st.IsDir() {
		out.Error = "runtime path is not a directory"
		out.HashComplete = false
		return out
	}
	out.Exists = true
	ctx, cancel := context.WithTimeout(context.Background(), 45*time.Second)
	defer cancel()
	var tree strings.Builder
	walkErr := filepath.WalkDir(runtimeRoot, func(path string, entry os.DirEntry, err error) error {
		if err != nil {
			out.Files = append(out.Files, diagnosticRuntimeFile{Path: relativeDiagnosticPath(runtimeRoot, path), Error: redactDiagnosticText(err.Error(), root, os.TempDir())})
			return nil
		}
		if entry.IsDir() {
			out.DirectoryCount++
			return nil
		}
		rel := relativeDiagnosticPath(runtimeRoot, path)
		info, infoErr := entry.Info()
		if infoErr != nil {
			out.Files = append(out.Files, diagnosticRuntimeFile{Path: rel, Error: redactDiagnosticText(infoErr.Error(), root, os.TempDir())})
			return nil
		}
		file := diagnosticRuntimeFile{Path: rel, Bytes: info.Size(), Mode: info.Mode().String(), ModTime: info.ModTime().Format(time.RFC3339)}
		out.FileCount++
		out.TotalBytes += info.Size()
		if len(out.Files) >= diagnosticRuntimeFileLimit {
			out.Truncated = true
			out.HashComplete = false
			file.Skipped = "file entry limit reached"
		} else if out.HashedBytes+info.Size() > diagnosticRuntimeHashLimit || ctx.Err() != nil {
			out.HashComplete = false
			file.Skipped = "hash budget or deadline reached"
		} else {
			sum, hashErr := diagnosticFileSHA256(ctx, path)
			if hashErr != nil {
				file.Error = redactDiagnosticText(hashErr.Error(), root, os.TempDir())
				out.HashComplete = false
			} else {
				file.SHA256 = sum
				out.HashedBytes += info.Size()
			}
		}
		if file.SHA256 != "" {
			fmt.Fprintf(&tree, "%s\x00%d\x00%s\n", rel, info.Size(), file.SHA256)
		}
		if len(out.Files) < diagnosticRuntimeFileLimit {
			out.Files = append(out.Files, file)
		}
		return nil
	})
	if walkErr != nil {
		out.Error = redactDiagnosticText(walkErr.Error(), root, os.TempDir())
		out.HashComplete = false
	}
	if out.HashedBytes < out.TotalBytes {
		out.HashComplete = false
	}
	if tree.Len() > 0 {
		out.TreeSHA256 = sha256Hex([]byte(tree.String()))
	}
	sort.Slice(out.Files, func(i, j int) bool { return out.Files[i].Path < out.Files[j].Path })
	return out
}

func collectDiagnosticBundle(root string) diagnosticBundle {
	bin := filepath.Join(root, "data", "bin")
	out := diagnosticBundle{Root: redactDiagnosticText(bin, root, os.TempDir()), Files: []diagnosticBundleFile{}, Overrides: map[string]diagnosticBundleFile{}}
	entries, err := os.ReadDir(filepath.Join(bin, "versions"))
	if err == nil {
		for _, entry := range entries {
			if entry.IsDir() {
				out.Versions = append(out.Versions, entry.Name())
			}
		}
		sort.Strings(out.Versions)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	walkErr := filepath.WalkDir(bin, func(path string, entry os.DirEntry, err error) error {
		if err != nil || entry.IsDir() {
			return nil
		}
		if len(out.Files) >= diagnosticBundleFileLimit {
			return filepath.SkipAll
		}
		ext := strings.ToLower(filepath.Ext(path))
		if ext != ".exe" && ext != ".dll" {
			return nil
		}
		info, infoErr := entry.Info()
		if infoErr != nil {
			return nil
		}
		file := diagnosticBundleFile{Path: relativeDiagnosticPath(root, path), Bytes: info.Size()}
		if sum, hashErr := diagnosticFileSHA256(ctx, path); hashErr == nil {
			file.SHA256 = sum
		} else {
			file.Error = redactDiagnosticText(hashErr.Error(), root, os.TempDir())
		}
		out.Files = append(out.Files, file)
		return nil
	})
	if walkErr != nil {
		out.Error = redactDiagnosticText(walkErr.Error(), root, os.TempDir())
	}
	sort.Slice(out.Files, func(i, j int) bool { return out.Files[i].Path < out.Files[j].Path })
	for _, key := range []string{"WMPF_HOST_PATH", "WMPF_OBSERVER_PATH", "WMPF_OBSERVER_DLL", "WXAPKG_DUMP_EXE", "WX_DUMP_EXE"} {
		value := os.Getenv(key)
		if value == "" {
			continue
		}
		file := diagnosticBundleFile{Path: redactDiagnosticText(value, root, os.TempDir())}
		if info, statErr := os.Stat(value); statErr == nil {
			file.Bytes = info.Size()
			if sum, hashErr := diagnosticFileSHA256(ctx, value); hashErr == nil {
				file.SHA256 = sum
			} else {
				file.Error = redactDiagnosticText(hashErr.Error(), root, os.TempDir())
			}
		} else {
			file.Error = redactDiagnosticText(statErr.Error(), root, os.TempDir())
		}
		out.Overrides[key] = file
	}
	return out
}

func collectDiagnosticProcesses() diagnosticProcessReport {
	out := diagnosticProcessReport{CapturedAt: time.Now().Format(time.RFC3339), Items: []diagnosticProcess{}}
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, systemExe("tasklist.exe"), "/fo", "csv", "/nh")
	raw, err := cmd.Output()
	if err != nil {
		out.Error = err.Error()
		return out
	}
	reader := csv.NewReader(strings.NewReader(string(raw)))
	reader.FieldsPerRecord = -1
	rows, err := reader.ReadAll()
	if err != nil {
		out.Error = err.Error()
		return out
	}
	relevant := func(name string) bool {
		name = strings.ToLower(name)
		return strings.Contains(name, "wmpf") || strings.Contains(name, "wechat") ||
			strings.Contains(name, "weixin") || strings.Contains(name, "wx-dump") || strings.Contains(name, "wxapkg-dump")
	}
	for _, row := range rows {
		if len(row) < 2 || !relevant(row[0]) {
			continue
		}
		item := diagnosticProcess{Name: strings.TrimSpace(row[0]), PID: strings.TrimSpace(row[1])}
		if len(row) > 2 {
			item.Session = strings.TrimSpace(row[2])
		}
		if len(row) > 4 {
			item.Memory = strings.TrimSpace(row[4])
		}
		out.Items = append(out.Items, item)
	}
	sort.Slice(out.Items, func(i, j int) bool { return out.Items[i].PID < out.Items[j].PID })
	return out
}

func collectDiagnosticPorts(processes diagnosticProcessReport) diagnosticPortReport {
	out := diagnosticPortReport{CapturedAt: time.Now().Format(time.RFC3339), Items: []diagnosticPort{}}
	names := map[string]string{}
	for _, process := range processes.Items {
		names[process.PID] = process.Name
	}
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	raw, err := exec.CommandContext(ctx, systemExe("netstat.exe"), "-ano", "-p", "tcp").Output()
	if err != nil {
		out.Error = err.Error()
		return out
	}
	for _, line := range strings.Split(string(raw), "\n") {
		fields := strings.Fields(strings.TrimSpace(line))
		if len(fields) < 5 || !strings.EqualFold(fields[3], "LISTENING") {
			continue
		}
		address := fields[1]
		index := strings.LastIndex(address, ":")
		if index < 0 {
			continue
		}
		port, err := strconv.Atoi(address[index+1:])
		if err != nil {
			continue
		}
		pid := fields[4]
		out.Items = append(out.Items, diagnosticPort{Port: port, PID: pid, Process: names[pid], Address: address})
	}
	sort.Slice(out.Items, func(i, j int) bool {
		if out.Items[i].Port != out.Items[j].Port {
			return out.Items[i].Port < out.Items[j].Port
		}
		return out.Items[i].PID < out.Items[j].PID
	})
	return out
}

func collectDiagnosticSidecar(b *Backend, root string) diagnosticSidecar {
	out := diagnosticSidecar{}
	if b == nil || b.svc == nil || b.svc.Dump == nil {
		return out
	}
	out.Configured = true
	exePath := b.svc.Dump.ResolveExe()
	out.Exe = redactDiagnosticText(exePath, root, os.TempDir())
	out.BaseURL = b.svc.Dump.BaseURL()
	out.Workspace = redactDiagnosticText(b.svc.Dump.Workspace(), root, os.TempDir())
	if exePath != "" {
		if sum, err := diagnosticFileSHA256(context.Background(), exePath); err == nil {
			out.ExeSHA256 = sum
		}
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	out.Reachable = b.svc.Dump.Reachable(ctx)
	if !out.Reachable {
		return out
	}
	statusCtx, statusCancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer statusCancel()
	status, err := b.svc.Dump.Status(statusCtx)
	if err != nil {
		out.Error = redactDiagnosticText(err.Error(), root, os.TempDir())
		return out
	}
	out.AccountCount = len(status.Accounts)
	if status.Account != nil {
		out.Online = status.Account.Online
		out.Status = status.Account.Status
		out.CurrentOpenID = status.Account.OpenID
		out.CurrentOpenIDHash = shortDiagnosticHash(status.Account.OpenID)
		if out.AccountCount == 0 {
			out.AccountCount = 1
		}
	}
	out.Warnings = status.Warnings
	return out
}

func diagnosticFileSHA256(ctx context.Context, path string) (string, error) {
	f, err := os.Open(path)
	if err != nil {
		return "", err
	}
	defer f.Close()
	h := sha256.New()
	buf := make([]byte, 1<<20)
	for {
		if err := ctx.Err(); err != nil {
			return "", err
		}
		n, readErr := f.Read(buf)
		if n > 0 {
			h.Write(buf[:n])
		}
		if readErr != nil {
			if errors.Is(readErr, io.EOF) {
				break
			}
			return "", readErr
		}
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}

func relativeDiagnosticPath(root, path string) string {
	rel, err := filepath.Rel(root, path)
	if err != nil {
		return filepath.ToSlash(path)
	}
	return filepath.ToSlash(rel)
}

func mustExecutable() string {
	exe, err := os.Executable()
	if err != nil {
		return ""
	}
	return exe
}

func mustWorkingDir() string {
	dir, err := os.Getwd()
	if err != nil {
		return ""
	}
	return dir
}

func systemExe(name string) string {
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

func shortDiagnosticHash(value string) string {
	if value == "" {
		return ""
	}
	sum := sha256.Sum256([]byte(value))
	return hex.EncodeToString(sum[:])[:12]
}

func marshalDiagnosticJSON(value any) ([]byte, error) {
	data, err := json.MarshalIndent(value, "", "  ")
	if err != nil {
		return nil, err
	}
	return append(data, '\n'), nil
}
