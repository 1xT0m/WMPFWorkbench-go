package core

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
	"wmpfworkbench/internal/account"
	"wmpfworkbench/internal/app"
	"wmpfworkbench/internal/config"
	"wmpfworkbench/internal/launch"
	"wmpfworkbench/internal/loginsvc"
)

type inventoryRuntime struct {
	rows []map[string]any
}

func (r *inventoryRuntime) Launch(context.Context, string, string, int, *bool) (any, error) {
	return nil, nil
}
func (r *inventoryRuntime) CloseSession(context.Context, string) (any, error) { return nil, nil }
func (r *inventoryRuntime) Sessions() []map[string]any                        { return nil }
func (r *inventoryRuntime) Close()                                            {}
func (r *inventoryRuntime) ProcessInventory() []map[string]any                { return r.rows }

type launchRecordingRuntime struct {
	seconds []int
}

func (r *launchRecordingRuntime) Launch(_ context.Context, _, _ string, seconds int, _ *bool) (any, error) {
	r.seconds = append(r.seconds, seconds)
	return map[string]any{"ok": true}, nil
}
func (*launchRecordingRuntime) CloseSession(context.Context, string) (any, error) { return nil, nil }
func (*launchRecordingRuntime) Sessions() []map[string]any                        { return nil }
func (*launchRecordingRuntime) Close()                                            {}

type sessionRuntime struct {
	rows []map[string]any
}

func (*sessionRuntime) Launch(context.Context, string, string, int, *bool) (any, error) {
	return nil, nil
}
func (*sessionRuntime) CloseSession(context.Context, string) (any, error) { return nil, nil }
func (r *sessionRuntime) Sessions() []map[string]any                      { return r.rows }
func (*sessionRuntime) Close()                                            {}
func (*sessionRuntime) ProcessInventory() []map[string]any                { return nil }

func TestTwoHopDoesNotClaimTargetBeforeRuntimeReportsIt(t *testing.T) {
	launcher := "wx1644df8e4fe6f725"
	target := "wxde8ac0a21135c07d"
	s := &Service{
		Runtime: &sessionRuntime{rows: []map[string]any{{"session_id": "s1", "active_appid": launcher, "state": "debug_ready"}}},
		twoHop: map[string]twoHopSession{"s1": {
			RequestedAppID: target, LauncherAppID: launcher, ListingState: "unlisted", TargetActive: true,
		}},
	}
	rows := s.Sessions()
	if len(rows) != 1 {
		t.Fatalf("rows=%v", rows)
	}
	if rows[0]["active_appid"] != launcher || rows[0]["jumped"] != false {
		t.Fatalf("fake jump: %#v", rows[0])
	}
	annotated := annotateLaunch(map[string]any{"active_appid": launcher}, target, twoHopSession{RequestedAppID: target, LauncherAppID: launcher}).(map[string]any)
	if annotated["jumped"] != false || annotated["active_appid"] != launcher {
		t.Fatalf("annotated fake jump: %#v", annotated)
	}
}

func TestRuntimeStatusProcessInventory(t *testing.T) {
	p, _ := app.Resolve(t.TempDir())
	s := &Service{Paths: p, Runtime: &inventoryRuntime{rows: []map[string]any{{"pid": 1234, "session_id": "s1"}}}}
	out, err := s.Call(context.Background(), "runtime_status", map[string]any{"include_processes": true})
	if err != nil {
		t.Fatal(err)
	}
	result := out.(map[string]any)
	rows, _ := result["processes"].([]map[string]any)
	if len(rows) != 1 || rows[0]["pid"] != 1234 {
		t.Fatal("runtime_status did not return native inventory", result)
	}
	if strings.Contains(fmt.Sprint(result["diagnostics_note"]), "not yet connected") {
		t.Fatal("stale placeholder note", result)
	}
}

func TestLaunchDurationIsOptionalAndUnbounded(t *testing.T) {
	runtime := &launchRecordingRuntime{}
	s := &Service{Runtime: runtime}
	cases := []struct {
		name    string
		args    map[string]any
		seconds int
		wantErr bool
	}{
		{name: "omitted means unlimited", args: map[string]any{"appid": "wx0123456789abcdef"}, seconds: 0},
		{name: "zero means unlimited", args: map[string]any{"appid": "wx0123456789abcdef", "seconds": 0}, seconds: 0},
		{name: "explicit standard duration", args: map[string]any{"appid": "wx0123456789abcdef", "seconds": 60}, seconds: 60},
		{name: "duration above former cap", args: map[string]any{"appid": "wx0123456789abcdef", "seconds": 7200}, seconds: 7200},
		{name: "short positive duration rejected", args: map[string]any{"appid": "wx0123456789abcdef", "seconds": 59}, wantErr: true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, err := s.Call(context.Background(), "launch", tc.args)
			if tc.wantErr {
				if err == nil {
					t.Fatal("expected invalid duration to be rejected")
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			if got := runtime.seconds[len(runtime.seconds)-1]; got != tc.seconds {
				t.Fatalf("Launch received seconds=%d, want %d", got, tc.seconds)
			}
		})
	}
}

// login_status must distinguish "service not running" from "no accounts"
// instead of a bare error string, without exposing the desktop token.
func TestLoginStatusReportsServiceState(t *testing.T) {
	p, _ := app.Resolve(t.TempDir())
	cfg := config.New(filepath.Join(t.TempDir(), "config.json"))
	if _, err := cfg.Update(context.Background(), map[string]any{"login_url": "http://127.0.0.1:1", "login_port": float64(1), "login_token": "fixture", "selected_account": "acct", "login_mode": "legacy"}); err != nil {
		t.Fatal(err)
	}
	s := &Service{Paths: p, Config: cfg, Account: account.New(cfg), LoginSvc: loginsvc.New(p, cfg)}
	out, err := s.Call(context.Background(), "login_status", nil)
	if err != nil {
		t.Fatal(err)
	}
	result := out.(map[string]any)
	service, ok := result["login_service"].(loginsvc.Status)
	if !ok {
		t.Fatal("missing login service state", result)
	}
	if service.Running || service.URL != "http://127.0.0.1:1" {
		t.Fatal("unexpected service state", service)
	}
	if result["error"] == nil {
		t.Fatal("missing service must be reported", result)
	}
	if strings.Contains(fmt.Sprint(result), "fixture") {
		t.Fatal("token must not be exposed", result)
	}
}

type hideTrackingRuntime struct {
	launchedHide []bool
	hiddenState  map[string]bool
}

func (r *hideTrackingRuntime) Launch(_ context.Context, _ string, _ string, _ int, hide *bool) (any, error) {
	h := false
	if hide != nil {
		h = *hide
	}
	r.launchedHide = append(r.launchedHide, h)
	if r.hiddenState == nil {
		r.hiddenState = map[string]bool{}
	}
	r.hiddenState["s-twohop-win"] = h
	return map[string]any{"session_id": "s-twohop-win", "hide_window": h}, nil
}
func (*hideTrackingRuntime) CloseSession(context.Context, string) (any, error) { return nil, nil }
func (*hideTrackingRuntime) Sessions() []map[string]any                        { return nil }
func (*hideTrackingRuntime) Close()                                            {}
func (r *hideTrackingRuntime) SetWindowHidden(id string, hidden bool) bool {
	if r.hiddenState == nil {
		r.hiddenState = map[string]bool{}
	}
	r.hiddenState[id] = hidden
	return true
}

func TestTwoHopHidesBridgeAndRevealsOnlyWhenUserRequestedVisible(t *testing.T) {
	sid := "ab12cd34ef560001"
	modePath := filepath.Join(os.TempDir(), "wmpf-window-mode-"+sid+".txt")
	unhidePath := filepath.Join(os.TempDir(), "wmpf-unhide-"+sid+".flag")
	closePath := filepath.Join(os.TempDir(), "wmpf-close-bridge-"+sid+".txt")
	defer os.Remove(modePath)
	defer os.Remove(unhidePath)
	defer os.Remove(closePath)

	rt := &hideTrackingRuntime{}
	s := &Service{
		Runtime:     rt,
		BridgeAppID: "wx1644df8e4fe6f725",
		Listing: func(context.Context, string) (launch.Listing, error) {
			return launch.Listing{State: "unlisted"}, nil
		},
	}

	// Two-hop always enters waitBridgeReady; use a short timeout so we inspect
	// the Launch(hide) argument immediately without waiting 60s.
	launchCtx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
	defer cancel()
	_, _ = s.Call(launchCtx, "launch", map[string]any{
		"appid":       "wxde8ac0a21135c07d",
		"seconds":     0,
		"hide_window": false,
		"wait_ready":  false,
	})
	if len(rt.launchedHide) != 1 || !rt.launchedHide[0] {
		t.Fatalf("bridge must be launched hidden during two-hop, got %v", rt.launchedHide)
	}

	// Case 1: User wanted visible (UserHideWindow=false) -> finishTwoHopWindow reveals target after closing bridge.
	hopVisible := twoHopSession{
		RequestedAppID: "wxde8ac0a21135c07d",
		LauncherAppID:  "wx1644df8e4fe6f725",
		BridgeHidden:   true,
		UserHideWindow: false,
	}
	s.rememberTwoHop(sid, hopVisible)
	s.finishTwoHopWindow(context.Background(), sid, &hopVisible)
	if !hopVisible.TargetRevealed || rt.hiddenState[sid] {
		t.Fatalf("expected target window revealed when UserHideWindow=false: hop=%+v hidden=%v", hopVisible, rt.hiddenState[sid])
	}
	modeRaw, err := os.ReadFile(modePath)
	if err != nil || string(modeRaw) != "show" {
		t.Fatalf("expected window mode 'show', got %q err=%v", string(modeRaw), err)
	}
	closeRaw, err := os.ReadFile(closePath)
	if err != nil || string(closeRaw) != hopVisible.LauncherAppID {
		t.Fatalf("expected close-bridge file with launcher appid, got %q err=%v", string(closeRaw), err)
	}

	// Case 2: User wanted hidden (UserHideWindow=true) -> finishTwoHopWindow must NOT reveal target.
	_ = os.Remove(modePath)
	_ = os.Remove(unhidePath)
	rt.hiddenState[sid] = true
	hopHidden := twoHopSession{
		RequestedAppID: "wxde8ac0a21135c07d",
		LauncherAppID:  "wx1644df8e4fe6f725",
		BridgeHidden:   true,
		UserHideWindow: true,
	}
	s.rememberTwoHop(sid, hopHidden)
	s.finishTwoHopWindow(context.Background(), sid, &hopHidden)
	if hopHidden.TargetRevealed || !rt.hiddenState[sid] {
		t.Fatalf("expected target window to stay hidden when UserHideWindow=true: hop=%+v hidden=%v", hopHidden, rt.hiddenState[sid])
	}
	if _, err := os.Stat(modePath); err == nil {
		t.Fatalf("window mode show file must not be written when UserHideWindow=true")
	}
}
