package core

import (
	"context"
	"testing"

	"wmpfworkbench/internal/cdp"
)

func TestCDPConnectReusesHealthyBridge(t *testing.T) {
	conn := &cdp.Session{}
	s := &Service{
		Runtime: &sessionRuntime{rows: []map[string]any{
			{"session_id": "s1", "cdp_websocket": "ws://127.0.0.1:62001", "state": "debug_ready"},
		}},
		cdpPool:         map[string]*cdp.Session{"ws://127.0.0.1:62001": conn},
		cdpUA:           map[string]any{"ws://127.0.0.1:62001": "UA-cached"},
		connectionCheck: func(*cdp.Session) bool { return true },
	}
	out, err := s.Call(context.Background(), "cdp_connect", map[string]any{"session_id": "s1"})
	if err != nil {
		t.Fatal(err)
	}
	m := out.(map[string]any)
	if m["reused"] != true || m["ok"] != true {
		t.Fatalf("expected reused connect, got %#v", m)
	}
	if m["version"] != "UA-cached" {
		t.Fatalf("cached UA not returned: %#v", m)
	}
	if s.current() != conn {
		t.Fatal("active connection was not kept")
	}
	if s.cdpPool["ws://127.0.0.1:62001"] != conn {
		t.Fatal("pooled connection was replaced")
	}
}

func TestCDPSelectRequiresSessionID(t *testing.T) {
	s := &Service{Runtime: &sessionRuntime{rows: []map[string]any{}}}
	out, err := s.Call(context.Background(), "cdp_select", map[string]any{})
	if err != nil {
		t.Fatal(err)
	}
	m := out.(map[string]any)
	if m["ok"] != false || m["error"] == "" {
		t.Fatalf("expected missing session_id error, got %#v", m)
	}
}

func TestCDPSelectSwitchesPooledBridge(t *testing.T) {
	conn1, conn2 := &cdp.Session{}, &cdp.Session{}
	s := &Service{
		Runtime: &sessionRuntime{rows: []map[string]any{
			{"session_id": "s1", "cdp_websocket": "ws://127.0.0.1:62001", "state": "debug_ready"},
			{"session_id": "s2", "cdp_websocket": "ws://127.0.0.1:62002", "state": "debug_ready"},
		}},
		cdpPool: map[string]*cdp.Session{
			"ws://127.0.0.1:62001": conn1,
			"ws://127.0.0.1:62002": conn2,
		},
		session:         conn1,
		activeWS:        "ws://127.0.0.1:62001",
		connectionCheck: func(*cdp.Session) bool { return true },
	}
	out, err := s.Call(context.Background(), "cdp_select", map[string]any{"session_id": "s2"})
	if err != nil {
		t.Fatal(err)
	}
	m := out.(map[string]any)
	if m["reused"] != true || m["cdp_websocket"] != "ws://127.0.0.1:62002" {
		t.Fatalf("select result=%#v", m)
	}
	if s.current() != conn2 {
		t.Fatal("active session was not switched")
	}
}
