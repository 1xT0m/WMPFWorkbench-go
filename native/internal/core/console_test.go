package core

import (
	"context"
	"strings"
	"testing"
)

func TestConsoleRequiresConnection(t *testing.T) {
	s := &Service{}
	out, err := s.Call(context.Background(), "console.list", map[string]any{})
	if err != nil {
		t.Fatal(err)
	}
	if m := out.(map[string]any); m["ok"] != false {
		t.Fatalf("console.list without CDP should fail: %#v", m)
	}
	out, err = s.Call(context.Background(), "console.eval", map[string]any{"expression": "1+1"})
	if err != nil {
		t.Fatal(err)
	}
	if m := out.(map[string]any); m["ok"] != false {
		t.Fatalf("console.eval without CDP should fail: %#v", m)
	}
}

func TestConsoleEvalRequiresExpression(t *testing.T) {
	s := &Service{}
	out, err := s.Call(context.Background(), "console.eval", map[string]any{})
	if err != nil {
		t.Fatal(err)
	}
	m := out.(map[string]any)
	if m["ok"] != false || !strings.Contains(m["error"].(string), "expression") {
		t.Fatalf("expected expression error, got %#v", m)
	}
}

func TestShapeConsoleRendersText(t *testing.T) {
	params := map[string]any{
		"type": "log",
		"args": []any{
			map[string]any{"type": "string", "value": "hello"},
			map[string]any{"type": "number", "value": float64(42), "description": "42"},
		},
	}
	row := shapeConsole(params)
	if row["level"] != "log" {
		t.Fatalf("level=%v", row["level"])
	}
	if text, _ := row["text"].(string); !strings.Contains(text, "hello") || !strings.Contains(text, "42") {
		t.Fatalf("text=%q", text)
	}
	if args, _ := row["args"].([]any); len(args) != 2 {
		t.Fatalf("args=%v", args)
	}
}

func TestBreakpointEvaluateRequiresPause(t *testing.T) {
	tool := newBreakpointTool()
	s := &Service{breakpoints: tool}
	out, err := s.Call(context.Background(), "cdp.breakpoint",
		map[string]any{"action": "evaluate", "expression": "1+1"})
	if err != nil {
		t.Fatal(err)
	}
	if m := out.(map[string]any); m["ok"] != false {
		t.Fatalf("evaluate without pause should fail: %#v", m)
	}
	out, err = s.Call(context.Background(), "cdp.breakpoint",
		map[string]any{"action": "set_variable", "variable": "x", "value": "1"})
	if err != nil {
		t.Fatal(err)
	}
	if m := out.(map[string]any); m["ok"] != false {
		t.Fatalf("set_variable without pause should fail: %#v", m)
	}
}

func TestDecodeLiteral(t *testing.T) {
	cases := map[string]any{
		"123":   float64(123),
		"true":  true,
		"null":  nil,
		"hello": "hello",
	}
	for raw, want := range cases {
		if got := decodeLiteral(raw); got != want {
			t.Fatalf("decodeLiteral(%q)=%#v, want %#v", raw, got, want)
		}
	}
}
