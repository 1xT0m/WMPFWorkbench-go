package hostruntime

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"
)

const runtimeHelp = "当前缺少微信 WMPF 运行时文件，无法启动小程序。" +
	"请安装应用宝 PC 版，把其安装目录下的 WmpfRuntime\\5.10.7300.414\\ 整个目录拷贝为工作台根目录的 runtime\\5.10.7300.414\\（约 386MB，含 host\\ 与 runtime\\ 子目录）。" +
	"这些 DLL 因可能侵权不随项目分发，必须由使用者本机提供。"

// RuntimeFileRequirement is one measured fingerprint file.
type RuntimeFileRequirement struct {
	Path   string `json:"path"`
	SHA256 string `json:"sha256"`
}

// RuntimeFileCheck is one actual file verdict from InspectRuntime.
type RuntimeFileCheck struct {
	Path           string `json:"path"`
	ExpectedSHA256 string `json:"expected_sha256"`
	ActualSHA256   string `json:"actual_sha256,omitempty"`
	OK             bool   `json:"ok"`
	Error          string `json:"error,omitempty"`
}

// RuntimeInspection is the structured result used by startup preflight and
// the diagnostics export. ValidateRuntime is the error-only wrapper.
type RuntimeInspection struct {
	Root       string             `json:"root"`
	OK         bool               `json:"ok"`
	Checks     []RuntimeFileCheck `json:"checks"`
	Missing    []string           `json:"missing"`
	Mismatched []string           `json:"mismatched"`
}

// RuntimeRequirements returns the fingerprint files in stable path order.
func RuntimeRequirements() []RuntimeFileRequirement {
	paths := make([]string, 0, len(runtimeManifest))
	for path := range runtimeManifest {
		paths = append(paths, path)
	}
	sort.Strings(paths)
	out := make([]RuntimeFileRequirement, 0, len(paths))
	for _, path := range paths {
		out = append(out, RuntimeFileRequirement{Path: path, SHA256: runtimeManifest[path]})
	}
	return out
}

const runtimeInspectionCacheTTL = 10 * time.Minute

var runtimeInspectionCache struct {
	sync.Mutex
	key        string
	at         time.Time
	inspection RuntimeInspection
}

// InspectRuntime checks every required runtime file and reports ALL missing
// or mismatched files at once. It never stops at the first bad file. A
// successful result is cached for 10 minutes keyed by path/size/mtime so each
// launch does not re-hash the full 386MB runtime.
func InspectRuntime(ctx context.Context, root string) RuntimeInspection {
	key, stampErr := runtimeInspectionKey(root)
	if stampErr == nil {
		runtimeInspectionCache.Lock()
		if runtimeInspectionCache.key == key && time.Since(runtimeInspectionCache.at) < runtimeInspectionCacheTTL {
			result := runtimeInspectionCache.inspection
			runtimeInspectionCache.Unlock()
			return result
		}
		runtimeInspectionCache.Unlock()
	}
	result := inspectRuntimeUncached(ctx, root)
	if result.OK && stampErr == nil {
		runtimeInspectionCache.Lock()
		runtimeInspectionCache.key = key
		runtimeInspectionCache.at = time.Now()
		runtimeInspectionCache.inspection = result
		runtimeInspectionCache.Unlock()
	}
	return result
}

func runtimeInspectionKey(root string) (string, error) {
	var key strings.Builder
	key.WriteString(root)
	key.WriteByte('\n')
	for _, requirement := range RuntimeRequirements() {
		info, err := os.Stat(filepath.Join(root, filepath.FromSlash(requirement.Path)))
		if err != nil {
			return "", err
		}
		fmt.Fprintf(&key, "%s|%d|%d\n", requirement.Path, info.Size(), info.ModTime().UnixNano())
	}
	return key.String(), nil
}

func inspectRuntimeUncached(ctx context.Context, root string) RuntimeInspection {
	result := RuntimeInspection{Root: root, Checks: make([]RuntimeFileCheck, 0, len(runtimeManifest))}
	for _, requirement := range RuntimeRequirements() {
		if err := ctx.Err(); err != nil {
			result.Checks = append(result.Checks, RuntimeFileCheck{
				Path: requirement.Path, ExpectedSHA256: requirement.SHA256, Error: err.Error(),
			})
			result.Mismatched = append(result.Mismatched, requirement.Path+"（读取中断："+err.Error()+"）")
			continue
		}
		path := filepath.Join(root, filepath.FromSlash(requirement.Path))
		actual, err := runtimeFileSHA256(ctx, path)
		check := RuntimeFileCheck{
			Path: requirement.Path, ExpectedSHA256: requirement.SHA256, ActualSHA256: actual,
		}
		if err != nil {
			check.Error = err.Error()
			if errors.Is(err, os.ErrNotExist) {
				result.Missing = append(result.Missing, requirement.Path)
			} else {
				result.Mismatched = append(result.Mismatched, requirement.Path+"（读取失败："+err.Error()+"）")
			}
			result.Checks = append(result.Checks, check)
			continue
		}
		check.OK = actual == requirement.SHA256
		if !check.OK {
			result.Mismatched = append(result.Mismatched, fmt.Sprintf(
				"%s（实际 %s，期望 %s）", requirement.Path, actual, requirement.SHA256))
		}
		result.Checks = append(result.Checks, check)
	}
	result.OK = len(result.Missing) == 0 && len(result.Mismatched) == 0
	return result
}

func runtimeFileSHA256(ctx context.Context, path string) (string, error) {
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

// ValidateRuntime checks every required runtime file and reports ALL missing
// or mismatched files at once, with an actionable fix, instead of failing on
// the first file with an opaque message.
func ValidateRuntime(ctx context.Context, root string) error {
	inspection := InspectRuntime(ctx, root)
	if inspection.OK {
		return nil
	}
	var parts []string
	if len(inspection.Missing) > 0 {
		parts = append(parts, "缺失文件: "+strings.Join(inspection.Missing, ", "))
	}
	if len(inspection.Mismatched) > 0 {
		parts = append(parts, "校验不匹配: "+strings.Join(inspection.Mismatched, ", "))
	}
	return errors.New("运行时预检失败。" + strings.Join(parts, "；") + "。" + runtimeHelp)
}
