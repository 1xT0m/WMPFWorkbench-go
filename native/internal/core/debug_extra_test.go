package core

import (
	"context"
	"path/filepath"
	"testing"
	"time"

	"wmpfworkbench/internal/netdb"
)

func TestParseCDPBreakpointID(t *testing.T) {
	line, col := parseCDPBreakpointID("186:0:0")
	if line != 0 || col != 0 {
		t.Fatalf("line=%d col=%d", line, col)
	}
	line, col = parseCDPBreakpointID("12:34:56")
	if line != 34 || col != 56 {
		t.Fatalf("line=%d col=%d", line, col)
	}
	if l, c := parseCDPBreakpointID("bad"); l != 0 || c != 0 {
		t.Fatalf("bad id should give 0,0 got %d,%d", l, c)
	}
}

func TestCountHitsIncrements(t *testing.T) {
	tool := newBreakpointTool()
	tool.breakpoints["0:0:b1"] = map[string]any{"line": 0, "column": 0, "hit_count": 0}
	tool.breakpoints["5:2:b2"] = map[string]any{"line": 5, "column": 2, "hit_count": 4}

	counts := tool.countHits([]any{"186:0:0"})
	if counts["0:0:b1"] != 1 {
		t.Fatalf("b1 hit_count=%v", counts["0:0:b1"])
	}
	counts = tool.countHits([]any{"186:5:2"})
	if counts["5:2:b2"] != 5 {
		t.Fatalf("b2 hit_count=%v", counts["5:2:b2"])
	}
}

func TestMatchesLevel(t *testing.T) {
	if !matchesLevel("assert", "error") {
		t.Fatal("assert should count as error")
	}
	if !matchesLevel("warning", "warn") {
		t.Fatal("warning should match warn")
	}
	if matchesLevel("log", "error") {
		t.Fatal("log should not match error")
	}
}

func TestWSFramesRoundTrip(t *testing.T) {
	store, err := netdb.Open(filepath.Join(t.TempDir(), "network.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	ctx := context.Background()
	_ = store.AddWSFrame(ctx, netdb.WSFrame{RequestID: "w1", URL: "wss://a/b",
		Direction: "received", Opcode: 1, Payload: []byte("hello"), TSMS: 10})
	_ = store.AddWSFrame(ctx, netdb.WSFrame{RequestID: "w1", URL: "wss://a/b",
		Direction: "sent", Opcode: 2, Payload: []byte{0x00, 0x01, 0xff}, TSMS: 11})

	frames, err := store.ListWSFrames(ctx, "w1", "", 10, true)
	if err != nil || len(frames) != 2 {
		t.Fatalf("frames=%v err=%v", frames, err)
	}
	// Newest first.
	if frames[0].Direction != "sent" || len(frames[0].Payload) != 3 {
		t.Fatalf("unexpected newest frame: %+v", frames[0])
	}
	if frames[1].Direction != "received" || string(frames[1].Payload) != "hello" {
		t.Fatalf("unexpected older frame: %+v", frames[1])
	}
	// URL filter.
	byURL, err := store.ListWSFrames(ctx, "", "a/b", 10, false)
	if err != nil || len(byURL) != 2 || byURL[0].Payload != nil {
		t.Fatalf("url filter wrong: %v %v", byURL, err)
	}
	// Cleanup removes old frames.
	if err := store.CleanupWSFrames(ctx, time.UnixMilli(20)); err != nil {
		t.Fatal(err)
	}
	left, _ := store.ListWSFrames(ctx, "w1", "", 10, false)
	if len(left) != 0 {
		t.Fatalf("cleanup left %d frames", len(left))
	}
}

func TestSnapshotListAndRead(t *testing.T) {
	tool := newBreakpointTool()
	tool.mu.Lock()
	tool.snapshots["snap-1"] = &bpSnapshot{ID: "snap-1", TakenAt: time.Now(),
		Reason: "other", Frames: []any{map[string]any{"line": 1}}, Variables: []any{}}
	tool.snapOrder = []string{"snap-1"}
	tool.mu.Unlock()

	list := tool.listSnapshots()
	if list["count"] != 1 {
		t.Fatalf("snapshots=%v", list)
	}
	got := tool.readSnapshot(map[string]any{"snapshot_id": "snap-1"})
	if got["ok"] != true {
		t.Fatalf("read snapshot failed: %v", got)
	}
	if miss := tool.readSnapshot(map[string]any{"snapshot_id": "nope"}); miss["ok"] != false {
		t.Fatalf("missing snapshot should fail: %v", miss)
	}
}
