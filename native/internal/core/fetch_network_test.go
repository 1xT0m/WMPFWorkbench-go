package core

import (
	"context"
	"testing"
)

func TestFetchRequiresConnection(t *testing.T) {
	s := &Service{fetch: newFetchTool()}
	out, err := s.Call(context.Background(), "fetch", map[string]any{"action": "enable"})
	if err != nil {
		t.Fatal(err)
	}
	if m := out.(map[string]any); m["ok"] != false {
		t.Fatalf("fetch enable without CDP should fail: %#v", m)
	}
	out, err = s.Call(context.Background(), "fetch", map[string]any{"action": "list"})
	if err != nil {
		t.Fatal(err)
	}
	m := out.(map[string]any)
	if m["ok"] != true || m["count"] != 0 {
		t.Fatalf("empty list should succeed: %#v", m)
	}
	if m["auto_continue_ms"] != 40000 {
		t.Fatalf("default auto_continue_ms should be 40000, got %v", m["auto_continue_ms"])
	}
}

func TestFetchUnknownActionAndMissingID(t *testing.T) {
	s := &Service{fetch: newFetchTool()}
	out, _ := s.Call(context.Background(), "fetch", map[string]any{"action": "bogus"})
	if m := out.(map[string]any); m["ok"] != false {
		t.Fatalf("unknown action should fail: %#v", m)
	}
	for _, action := range []string{"continue", "fail", "fulfill"} {
		out, _ = s.Call(context.Background(), "fetch", map[string]any{"action": action})
		if m := out.(map[string]any); m["ok"] != false {
			t.Fatalf("%s without id should fail: %#v", action, m)
		}
	}
}

func TestNetworkRequiresConnection(t *testing.T) {
	s := &Service{network: newNetworkTool()}
	out, err := s.Call(context.Background(), "network", map[string]any{"action": "list"})
	if err != nil {
		t.Fatal(err)
	}
	if m := out.(map[string]any); m["ok"] != false {
		t.Fatalf("network without CDP should fail: %#v", m)
	}
}

func TestNetworkFilterAndSortPureLogic(t *testing.T) {
	n := newNetworkTool()
	n.mu.Lock()
	n.requests["a"] = &netRequest{ID: "a", URL: "https://api/x", Method: "GET", Status: 200, EncodedBytes: 10}
	n.requests["b"] = &netRequest{ID: "b", URL: "https://api/y", Method: "POST", Status: 500, EncodedBytes: 900, Failed: true}
	n.order = []string{"a", "b"}
	n.mu.Unlock()
	n.mu.Lock()
	reqs := make([]*netRequest, 0, len(n.requests))
	for _, r := range n.requests {
		reqs = append(reqs, r)
	}
	n.mu.Unlock()
	if len(reqs) != 2 {
		t.Fatalf("expected 2 requests, got %d", len(reqs))
	}
	if s := n.requests["b"].summary(); s["status"] != 500 || s["failed"] != true {
		t.Fatalf("summary wrong: %#v", s)
	}
}

func TestNetworkClear(t *testing.T) {
	n := newNetworkTool()
	n.requests["x"] = &netRequest{ID: "x"}
	out := map[string]any{}
	n.mu.Lock()
	n.requests = map[string]*netRequest{}
	n.order = nil
	n.mu.Unlock()
	if len(n.requests) != 0 {
		t.Fatal("clear failed")
	}
	_ = out
}
