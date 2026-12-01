package netdb

import (
	"context"
	"path/filepath"
	"testing"
	"time"
)

func enqueueRequests(store *Store, n int) {
	for i := 0; i < n; i++ {
		store.Enqueue(&Record{
			RequestID: "req-" + itoa(i), URL: "https://example/" + itoa(i),
			Method: "GET", StartedMS: int64(1000 + i),
		})
	}
	store.Flush(2 * time.Second)
}

func itoa(v int) string {
	if v == 0 {
		return "0"
	}
	var buf [12]byte
	i := len(buf)
	for v > 0 {
		i--
		buf[i] = byte('0' + v%10)
		v /= 10
	}
	return string(buf[i:])
}

func countRequests(t *testing.T, store *Store) int {
	t.Helper()
	var n int
	if err := store.read.QueryRow("SELECT COUNT(*) FROM requests").Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n
}

func TestTrimToLimitKeepsNewest(t *testing.T) {
	store, err := Open(filepath.Join(t.TempDir(), "trim.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	ctx := context.Background()

	enqueueRequests(store, 10)
	if got := countRequests(t, store); got != 10 {
		t.Fatalf("setup rows = %d", got)
	}

	dropped, err := store.TrimToLimit(ctx, 4)
	if err != nil {
		t.Fatal(err)
	}
	if dropped != 6 {
		t.Fatalf("dropped = %d, want 6", dropped)
	}
	if got := countRequests(t, store); got != 4 {
		t.Fatalf("rows after trim = %d, want 4", got)
	}
	// The newest rows survive (started_ms 1006..1009).
	var minStarted int64
	if err := store.read.QueryRow("SELECT MIN(started_ms) FROM requests").Scan(&minStarted); err != nil {
		t.Fatal(err)
	}
	if minStarted != 1006 {
		t.Fatalf("oldest surviving started_ms = %d, want 1006", minStarted)
	}
}

func TestTrimToLimitNoopWhenUnderLimit(t *testing.T) {
	store, err := Open(filepath.Join(t.TempDir(), "trim2.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	ctx := context.Background()

	enqueueRequests(store, 3)
	dropped, err := store.TrimToLimit(ctx, 100)
	if err != nil || dropped != 0 {
		t.Fatalf("dropped=%d err=%v", dropped, err)
	}
	if got := countRequests(t, store); got != 3 {
		t.Fatalf("rows = %d", got)
	}
}

func TestClearAllKeepsSearchCache(t *testing.T) {
	store, err := Open(filepath.Join(t.TempDir(), "clear.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	ctx := context.Background()

	enqueueRequests(store, 5)
	_ = store.AddWSFrame(ctx, WSFrame{RequestID: "w", URL: "wss://x",
		Direction: "received", Opcode: 1, Payload: []byte("hi"), TSMS: time.Now().UnixMilli()})
	_ = store.PutSearchCache(ctx, SearchCacheEntry{
		Key: "wechat|记账", Source: "wechat", Keyword: "记账",
		Items: []byte(`[{"appid":"wx1"}]`), ItemCount: 1, CreatedMS: time.Now().UnixMilli(),
	})

	deleted, err := store.ClearAll(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if deleted != 5 {
		t.Fatalf("deleted = %d, want 5", deleted)
	}
	if got := countRequests(t, store); got != 0 {
		t.Fatalf("requests left = %d", got)
	}
	var frames int
	_ = store.read.QueryRow("SELECT COUNT(*) FROM ws_frames").Scan(&frames)
	if frames != 0 {
		t.Fatalf("ws frames left = %d", frames)
	}
	// The keyword cache must survive a capture wipe.
	if entry, _ := store.GetSearchCache(ctx, "wechat|记账", time.Minute); entry == nil {
		t.Fatal("search cache should survive ClearAll")
	}
}
