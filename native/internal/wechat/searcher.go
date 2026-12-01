// Package wechat wraps the optional wx-search sidecar, which calls WeChat's own
// "search Mini Programs" service through the iLink runtime-transfer channel.
//
// The sidecar is deliberately not embedded in the build: it is a separate,
// locally-built executable that a user may or may not place next to the app.
// When it is absent the workbench falls back to the 应用宝 online search or the
// local index, and nothing else changes.
package wechat

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
	"time"
)

// Searcher invokes the sidecar for one keyword at a time.
type Searcher struct {
	Exe   string
	Store string
}

// Locate finds wx-search.exe. Order: explicit env override, the executable's
// own directory, <data>/bin, then the newest versioned bundle directory.
func Locate(dataDir string) string {
	if v := strings.TrimSpace(os.Getenv("WMPF_WX_SEARCH")); v != "" {
		if fileExists(v) {
			return v
		}
	}
	if exe, err := os.Executable(); err == nil {
		candidate := filepath.Join(filepath.Dir(exe), "wx-search.exe")
		if fileExists(candidate) {
			return candidate
		}
	}
	if dataDir != "" {
		candidate := filepath.Join(dataDir, "bin", "wx-search.exe")
		if fileExists(candidate) {
			return candidate
		}
		// Versioned bundle directories: pick the most recently modified.
		versionRoot := filepath.Join(dataDir, "bin", "versions")
		entries, err := os.ReadDir(versionRoot)
		if err == nil {
			type cand struct {
				path string
				mod  time.Time
			}
			var found []cand
			for _, entry := range entries {
				if !entry.IsDir() {
					continue
				}
				path := filepath.Join(versionRoot, entry.Name(), "wx-search.exe")
				if info, err := os.Stat(path); err == nil {
					found = append(found, cand{path: path, mod: info.ModTime()})
				}
			}
			if len(found) > 0 {
				sort.Slice(found, func(i, j int) bool { return found[i].mod.After(found[j].mod) })
				return found[0].path
			}
		}
	}
	return ""
}

func fileExists(path string) bool {
	info, err := os.Stat(path)
	return err == nil && !info.IsDir()
}

// Available reports whether the sidecar and an account store both exist.
func (s *Searcher) Available() bool {
	if s == nil || s.Exe == "" || !fileExists(s.Exe) {
		return false
	}
	if s.Store == "" {
		return false
	}
	_, err := os.Stat(filepath.Join(s.Store, "account.json"))
	return err == nil
}

// Search runs the sidecar and returns its normalised JSON payload. appid is the
// host appid used by the transfer envelope; pass the caller's active mini
// program so a machine that never installed the built-in default still works.
func (s *Searcher) Search(ctx context.Context, keyword string, limit int, appid string) (map[string]any, error) {
	if !s.Available() {
		return nil, errors.New("微信搜索不可用：缺少 wx-search.exe 或账号数据")
	}
	keyword = strings.TrimSpace(keyword)
	if keyword == "" {
		return nil, errors.New("关键词不能为空")
	}
	if limit < 1 || limit > 50 {
		limit = 30
	}
	if ctx == nil {
		ctx = context.Background()
	}
	runCtx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()

	args := []string{"--store", s.Store, "--keyword", keyword,
		"--limit", itoa(limit), "--json"}
	if strings.TrimSpace(appid) != "" {
		args = append(args, "--appid", strings.TrimSpace(appid))
	}
	cmd := exec.CommandContext(runCtx, s.Exe, args...)
	cmd.Env = append(os.Environ(), "WXAPKG_REMOTE_HOME="+s.Store)
	hideWindow(cmd)
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	err := cmd.Run()

	payload := map[string]any{}
	if trimmed := strings.TrimSpace(stdout.String()); trimmed != "" {
		// The sidecar prints exactly one JSON line.
		line := trimmed
		if idx := strings.IndexByte(trimmed, '\n'); idx >= 0 {
			line = trimmed[:idx]
		}
		if jsonErr := json.Unmarshal([]byte(line), &payload); jsonErr != nil {
			return nil, errors.New("wx-search 输出无法解析: " + jsonErr.Error())
		}
	}
	if err != nil && len(payload) == 0 {
		detail := strings.TrimSpace(stderr.String())
		if detail == "" {
			detail = err.Error()
		}
		return nil, errors.New("wx-search 执行失败: " + detail)
	}
	if ok, _ := payload["ok"].(bool); !ok {
		msg, _ := payload["error"].(string)
		if msg == "" {
			msg = "微信搜索返回失败"
		}
		return payload, errors.New(msg)
	}
	return payload, nil
}

func itoa(v int) string {
	if v == 0 {
		return "0"
	}
	var buf [8]byte
	i := len(buf)
	for v > 0 {
		i--
		buf[i] = byte('0' + v%10)
		v /= 10
	}
	return string(buf[i:])
}
