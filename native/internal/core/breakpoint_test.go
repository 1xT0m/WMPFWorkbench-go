package core

import (
	"context"
	"strings"
	"testing"

	"wmpfworkbench/internal/cdp"
)

func TestBreakpointToolListAndUnknownAction(t *testing.T) {
	tool := newBreakpointTool()
	s := &Service{breakpoints: tool}
	out, err := s.Call(context.Background(), "cdp.breakpoint", map[string]any{"action": "list"})
	if err != nil {
		t.Fatal(err)
	}
	m := out.(map[string]any)
	if m["ok"] != true || m["paused"] != false {
		t.Fatalf("list=%#v", m)
	}
	out, err = s.Call(context.Background(), "cdp.breakpoint", map[string]any{"action": "bogus"})
	if err != nil {
		t.Fatal(err)
	}
	m = out.(map[string]any)
	if m["ok"] != false {
		t.Fatalf("unknown action=%#v", m)
	}
}

func TestBreakpointToolRequiresConnection(t *testing.T) {
	tool := newBreakpointTool()
	s := &Service{breakpoints: tool}
	for _, action := range []string{"set_by_name", "set_by_script", "hit", "resume", "inspect"} {
		out, err := s.Call(context.Background(), "cdp.breakpoint", map[string]any{"action": action})
		if err != nil {
			t.Fatalf("%s: %v", action, err)
		}
		m := out.(map[string]any)
		if m["ok"] != false {
			t.Fatalf("%s should fail without CDP, got %#v", action, m)
		}
	}
}

func TestParseCallFrames(t *testing.T) {
	raw := []any{map[string]any{
		"callFrameId": "f-1", "functionName": "foo",
		"location": map[string]any{"scriptId": "7", "lineNumber": float64(2), "columnNumber": float64(9)},
		"scopeChain": []any{map[string]any{
			"type": "local", "name": "foo",
			"object": map[string]any{"objectId": "o-1", "description": "Object"},
		}},
	}}
	rows := parseCallFrames(raw)
	if len(rows) != 1 {
		t.Fatalf("rows=%v", rows)
	}
	row := rows[0].(map[string]any)
	if row["function"] != "foo" || row["script_id"] != "7" {
		t.Fatalf("row=%#v", row)
	}
	scopes := row["scopes"].([]any)
	if len(scopes) != 1 || scopes[0].(map[string]any)["object_id"] != "o-1" {
		t.Fatalf("scopes=%v", scopes)
	}
}

func TestInspectScopeSelection(t *testing.T) {
	frame := map[string]any{
		"scopes": []any{
			map[string]any{"type": "script", "object_id": "o-script"},
			map[string]any{"type": "local", "object_id": "o-local"},
			map[string]any{"type": "global", "object_id": "o-global"},
		},
	}
	if got := pickScope(frame); got != "o-local" {
		t.Fatalf("pickScope=%q, want o-local", got)
	}
	closure := map[string]any{"scopes": []any{
		map[string]any{"type": "script", "object_id": "o-script"},
		map[string]any{"type": "closure", "object_id": "o-closure"},
	}}
	if got := pickScope(closure); got != "o-closure" {
		t.Fatalf("pickScope=%q, want o-closure", got)
	}
	if got := pickScope(map[string]any{}); got != "" {
		t.Fatalf("empty frame should return empty, got %q", got)
	}
}

func TestInspectWithoutFramesExplainsPrecondition(t *testing.T) {
	tool := newBreakpointTool()
	s := &Service{breakpoints: tool}
	out, err := s.Call(context.Background(), "cdp.breakpoint", map[string]any{"action": "inspect"})
	if err != nil {
		t.Fatal(err)
	}
	m := out.(map[string]any)
	if m["ok"] != false {
		t.Fatalf("expected failure, got %#v", m)
	}
	if msg, _ := m["error"].(string); !strings.Contains(msg, "CDP 未连接") {
		t.Fatalf("error should be about connection first: %q", msg)
	}
}

func TestURLPatternStripsJSSuffix(t *testing.T) {
	if got := urlPattern("foo"); got != `foo\.js` {
		t.Fatalf("urlPattern(foo)=%q", got)
	}
	if got := urlPattern("foo.js"); got != `foo\.js` {
		t.Fatalf("urlPattern(foo.js)=%q", got)
	}
	if got := urlPattern("a.b"); got != `a\.b\.js` {
		t.Fatalf("urlPattern(a.b)=%q", got)
	}
}

func TestRemoveRequiresID(t *testing.T) {
	tool := newBreakpointTool()
	s := &Service{breakpoints: tool}
	out, err := s.Call(context.Background(), "cdp.breakpoint", map[string]any{"action": "remove"})
	if err != nil {
		t.Fatal(err)
	}
	if m := out.(map[string]any); m["ok"] != false {
		t.Fatalf("remove without id should fail: %#v", m)
	}
}

func TestStateResetsOnConnectionChange(t *testing.T) {
	tool := newBreakpointTool()
	a, b := &cdp.Session{}, &cdp.Session{}
	tool.state(a)
	tool.savePause(a, "c-1", []any{map[string]any{"function": "f"}})
	if _, paused, frames := tool.state(a); !paused || len(frames) != 1 {
		t.Fatal("state not saved for connection a")
	}
	// Switching connection must reset cursor/pause/breakpoints.
	tool.mu.Lock()
	tool.breakpoints["bp-1"] = map[string]any{"id": "bp-1"}
	tool.mu.Unlock()
	cursor, paused, frames := tool.state(b)
	if cursor != "" || paused || len(frames) != 0 {
		t.Fatalf("state not reset: cursor=%q paused=%v frames=%v", cursor, paused, frames)
	}
	tool.mu.Lock()
	defer tool.mu.Unlock()
	if len(tool.breakpoints) != 0 {
		t.Fatal("breakpoints of the old connection were kept")
	}
}

func TestPauseOnExceptionsStateValidation(t *testing.T) {
	tool := newBreakpointTool()
	s := &Service{breakpoints: tool}
	out, err := s.Call(context.Background(), "cdp.breakpoint",
		map[string]any{"action": "pause_on_exceptions", "state": "bogus"})
	if err != nil {
		t.Fatal(err)
	}
	if m := out.(map[string]any); m["ok"] != false {
		t.Fatalf("invalid state should fail: %#v", m)
	}
	// Valid state without a connection fails on the connection, not the state.
	out, err = s.Call(context.Background(), "cdp.breakpoint",
		map[string]any{"action": "pause_on_exceptions", "state": "uncaught"})
	if err != nil {
		t.Fatal(err)
	}
	m := out.(map[string]any)
	if msg, _ := m["error"].(string); !strings.Contains(msg, "CDP 未连接") {
		t.Fatalf("expected connection error for valid state, got %#v", m)
	}
}

func TestBreakpointHelpers(t *testing.T) {
	if got := friendlyBreakpointError(errTest("Debugger.setBreakpoint: Could not resolve breakpoint"), 100); !strings.Contains(got, "100") {
		t.Fatalf("friendly error lost column: %q", got)
	}
	if got := friendlyBreakpointError(errTest("Invalid scriptId"), 0); !strings.Contains(got, "script_id") {
		t.Fatalf("invalid scriptId not mapped: %q", got)
	}
	if intValue(float64(7)) != 7 || intValue(3) != 3 {
		t.Fatal("intValue failed")
	}
	opts := readOpts(map[string]any{
		"method_filter": []any{"Debugger.paused"}, "limit": 3, "wait_ms": 1200, "since": "c-1",
	}, 0)
	if len(opts.Methods) != 1 || opts.Methods[0] != "Debugger.paused" || opts.WaitMS != 1200 || opts.Since != "c-1" {
		t.Fatalf("opts=%+v", opts)
	}
	if opts.MaxBytes != 40000 {
		t.Fatalf("max bytes=%d", opts.MaxBytes)
	}
}

type errTest string

func (e errTest) Error() string { return string(e) }
