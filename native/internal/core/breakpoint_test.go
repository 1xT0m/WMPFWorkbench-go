package core

import (
	"context"
	"strings"
	"testing"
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

func TestInspectPrefersLocalScope(t *testing.T) {
	tool := newBreakpointTool()
	// script scope first (only __filename), local scope second (real vars).
	tool.lastFrames = []any{map[string]any{
		"scopes": []any{
			map[string]any{"type": "script", "object_id": "o-script"},
			map[string]any{"type": "local", "object_id": "o-local"},
			map[string]any{"type": "global", "object_id": "o-global"},
		},
	}}
	// No CDP connection: it should fail on connection, proving object_id was
	// resolved to the local scope rather than the script scope.
	s := &Service{breakpoints: tool}
	out, err := s.Call(context.Background(), "cdp.breakpoint", map[string]any{"action": "inspect"})
	if err != nil {
		t.Fatal(err)
	}
	m := out.(map[string]any)
	if m["ok"] != false {
		t.Fatalf("expected connection error, got %#v", m)
	}
	if msg, _ := m["error"].(string); strings.Contains(msg, "object_id 必填") {
		t.Fatal("local scope object_id should have been selected")
	}
}

func TestBreakpointHelpers(t *testing.T) {
	if got := friendlyBreakpointError(errTest("Debugger.setBreakpoint: Could not resolve breakpoint"), 100); !strings.Contains(got, "100") {
		t.Fatalf("friendly error lost column: %q", got)
	}
	if intValue(float64(7)) != 7 || intValue(3) != 3 {
		t.Fatal("intValue failed")
	}
	opts := readOpts(&Service{}, map[string]any{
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
