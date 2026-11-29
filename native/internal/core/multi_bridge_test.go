package core

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/gorilla/websocket"
)

func startMockCDPBridge(t *testing.T, label string) string {
	t.Helper()
	upgrader := websocket.Upgrader{CheckOrigin: func(*http.Request) bool { return true }}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		ws, err := upgrader.Upgrade(w, r, nil)
		if err != nil {
			return
		}
		defer ws.Close()
		for {
			_, raw, err := ws.ReadMessage()
			if err != nil {
				return
			}
			var req struct {
				ID     int64          `json:"id"`
				Method string         `json:"method"`
				Params map[string]any `json:"params"`
			}
			if json.Unmarshal(raw, &req) != nil {
				continue
			}
			val := label
			if req.Method == "Runtime.evaluate" {
				if expr, _ := req.Params["expression"].(string); expr == "navigator.userAgent" {
					val = "ua-" + label
				}
			}
			resp := map[string]any{
				"id": req.ID,
				"result": map[string]any{
					"result": map[string]any{"type": "string", "value": val},
				},
			}
			_ = ws.WriteJSON(resp)
		}
	}))
	t.Cleanup(srv.Close)
	return "ws" + strings.TrimPrefix(srv.URL, "http")
}

type multiBridgeFakeRuntime struct {
	rows   []map[string]any
	closed []string
}

func (*multiBridgeFakeRuntime) Launch(context.Context, string, string, int, *bool) (any, error) {
	return nil, nil
}
func (r *multiBridgeFakeRuntime) CloseSession(_ context.Context, id string) (any, error) {
	r.closed = append(r.closed, id)
	for _, row := range r.rows {
		if row["session_id"] == id {
			row["state"] = "closed"
			row["cdp_websocket"] = nil
		}
	}
	return map[string]any{"ok": true, "session_id": id, "state": "closed"}, nil
}
func (r *multiBridgeFakeRuntime) Sessions() []map[string]any { return r.rows }
func (*multiBridgeFakeRuntime) Close()                       {}

func TestMultiBridgeCDPPoolIsolationAndIndependentClose(t *testing.T) {
	wsA := startMockCDPBridge(t, "bridge-A")
	wsB := startMockCDPBridge(t, "bridge-B")

	rt := &multiBridgeFakeRuntime{
		rows: []map[string]any{
			{"session_id": "aaaa1111bbbb2222", "appid": "wx1111111111111111", "state": "debug_ready", "cdp_websocket": wsA},
			{"session_id": "cccc3333dddd4444", "appid": "wx2222222222222222", "state": "debug_ready", "cdp_websocket": wsB},
		},
	}
	s := &Service{Runtime: rt}
	defer s.Close()

	// Connect both bridges concurrently.
	if _, err := s.Call(context.Background(), "cdp_connect", map[string]any{"session_id": "aaaa1111bbbb2222"}); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Call(context.Background(), "cdp_connect", map[string]any{"session_id": "cccc3333dddd4444"}); err != nil {
		t.Fatal(err)
	}

	// Evaluate on both bridges by session_id without disconnecting either.
	resA, err := s.Call(context.Background(), "cdp_evaluate", map[string]any{"session_id": "aaaa1111bbbb2222", "expression": "1"})
	if err != nil || !strings.Contains(string(resA.(json.RawMessage)), "bridge-A") {
		t.Fatalf("unexpected eval A: res=%s err=%v", string(resA.(json.RawMessage)), err)
	}
	resB, err := s.Call(context.Background(), "cdp_evaluate", map[string]any{"session_id": "cccc3333dddd4444", "expression": "2"})
	if err != nil || !strings.Contains(string(resB.(json.RawMessage)), "bridge-B") {
		t.Fatalf("unexpected eval B: res=%s err=%v", string(resB.(json.RawMessage)), err)
	}

	// Close session A -> session B must stay connected and responsive.
	if _, err := s.Call(context.Background(), "close_runtime", map[string]any{"session_id": "aaaa1111bbbb2222"}); err != nil {
		t.Fatal(err)
	}
	resBAfter, err := s.Call(context.Background(), "cdp_evaluate", map[string]any{"session_id": "cccc3333dddd4444", "expression": "3"})
	if err != nil || !strings.Contains(string(resBAfter.(json.RawMessage)), "bridge-B") {
		t.Fatalf("bridge B broken after closing A: res=%v err=%v", resBAfter, err)
	}
	// Default (unspecified session_id) must also still work via remaining bridge B.
	resDefault, err := s.Call(context.Background(), "cdp_evaluate", map[string]any{"expression": "4"})
	if err != nil || !strings.Contains(string(resDefault.(json.RawMessage)), "bridge-B") {
		t.Fatalf("default eval did not remain on bridge B: res=%v err=%v", resDefault, err)
	}
}
