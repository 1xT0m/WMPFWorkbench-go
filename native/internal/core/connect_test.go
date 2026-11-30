package core

import (
	"context"
	"testing"

	"wmpfworkbench/internal/cdp"
)

func TestPreferredCDPBaseRespectsExplicitBase(t *testing.T) {
	s := &Service{
		Runtime: &sessionRuntime{rows: []map[string]any{
			{"session_id": "s1", "cdp_websocket": "ws://127.0.0.1:62000", "state": "debug_ready"},
			{"session_id": "s2", "cdp_websocket": "ws://127.0.0.1:62001", "state": "debug_ready"},
		}},
	}
	s.mu.Lock()
	s.activeWS = "ws://127.0.0.1:62001"
	s.mu.Unlock()

	if got := s.preferredCDPBase(""); got != "ws://127.0.0.1:62001" {
		t.Fatalf("empty base should use active ws, got %q", got)
	}
	if got := s.preferredCDPBase("ws://127.0.0.1:62000"); got != "ws://127.0.0.1:62000" {
		t.Fatalf("explicit 62000 must be honored, got %q", got)
	}
	if got := s.preferredCDPBase("ws://127.0.0.1:9222"); got != "ws://127.0.0.1:9222" {
		t.Fatalf("explicit custom base must be honored, got %q", got)
	}
}

func TestSessionWebsocketFallsBackToCDPPort(t *testing.T) {
	s := &Service{
		Runtime: &sessionRuntime{rows: []map[string]any{
			{"session_id": "s-bridge-closed", "active_appid": "wxacdc0917b2fdfe6e",
				"state": "running", "cdp_websocket": nil, "cdp_port": 62000},
		}},
		twoHop: map[string]twoHopSession{
			"s-bridge-closed": {RequestedAppID: "wxacdc0917b2fdfe6e", LauncherAppID: "wx1644df8e4fe6f725", BridgeClosed: true},
		},
	}
	if got := s.sessionWebsocket("s-bridge-closed"); got != "ws://127.0.0.1:62000" {
		t.Fatalf("expected ws rebuilt from cdp_port, got %q", got)
	}
	if got := s.sessionWebsocket("s-unknown"); got != "" {
		t.Fatalf("unknown session should have no ws, got %q", got)
	}
}

func TestSelectSessionDropsDeadBridge(t *testing.T) {
	dead := &cdp.Session{}
	s := &Service{
		Runtime: &sessionRuntime{rows: []map[string]any{
			{"session_id": "s-dead", "cdp_websocket": "ws://127.0.0.1:62999", "state": "running"},
		}},
		cdpPool:         map[string]*cdp.Session{"ws://127.0.0.1:62999": dead},
		session:         dead,
		activeWS:        "ws://127.0.0.1:62999",
		connectionCheck: func(*cdp.Session) bool { return false },
	}
	out, err := s.SelectSession(context.Background(), "s-dead")
	if err != nil {
		t.Fatal(err)
	}
	if out["reused"] == true {
		t.Fatalf("dead bridge must not be reused: %#v", out)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if _, still := s.cdpPool["ws://127.0.0.1:62999"]; still {
		t.Fatal("dead connection stayed in the pool")
	}
	if s.session == dead {
		t.Fatal("dead connection stayed active")
	}
}

func TestCDPConnectSessionIDSwitchesInsteadOfDial(t *testing.T) {
	conn1 := &cdp.Session{}
	conn2 := &cdp.Session{}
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
	out, err := s.Call(context.Background(), "cdp_connect", map[string]any{"session_id": "s2"})
	if err != nil {
		t.Fatal(err)
	}
	m := out.(map[string]any)
	if m["reused"] != true || m["cdp_websocket"] != "ws://127.0.0.1:62002" {
		t.Fatalf("switch result=%#v", m)
	}
	if s.current() != conn2 {
		t.Fatal("active session was not switched")
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.activeWS != "ws://127.0.0.1:62002" {
		t.Fatalf("activeWS=%q", s.activeWS)
	}
}
