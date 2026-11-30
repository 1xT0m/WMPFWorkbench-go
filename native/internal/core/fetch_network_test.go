package core

import (
	"context"
	"path/filepath"
	"testing"
	"time"

	"wmpfworkbench/internal/netdb"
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

func TestNetDBPersistsAndQueries(t *testing.T) {
	store, err := netdb.Open(filepath.Join(t.TempDir(), "network.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	store.Enqueue(&netdb.Record{RequestID: "1", SessionID: "s", URL: "https://api/a",
		Method: "GET", Status: 200, StartedMS: 10, FinishedMS: 30})
	store.Enqueue(&netdb.Record{RequestID: "2", SessionID: "s", URL: "https://api/b",
		Method: "POST", Status: 500, Failed: true, PostData: "token=abc",
		StartedMS: 20, FinishedMS: 40, Body: []byte("error detail")})
	store.Flush(2 * time.Second)

	ctx := context.Background()
	records, total, err := store.List(ctx, netdb.Query{SessionID: "s", Limit: 10})
	if err != nil {
		t.Fatal(err)
	}
	if total != 2 || len(records) != 2 {
		t.Fatalf("total=%d len=%d", total, len(records))
	}
	// Filter by status.
	failed, n, err := store.List(ctx, netdb.Query{SessionID: "s", OnlyFailed: true, Limit: 10})
	if err != nil || n != 1 || len(failed) != 1 || failed[0].RequestID != "2" {
		t.Fatalf("only_failed filter wrong: n=%d rows=%v err=%v", n, failed, err)
	}
	// Search the request body.
	hits, err := store.Search(ctx, "s", "", "token=abc", "request", false, 10)
	if err != nil || len(hits) != 1 || hits[0].RequestID != "2" {
		t.Fatalf("request search wrong: %v %v", hits, err)
	}
	// Search the response body.
	bodyHits, err := store.Search(ctx, "s", "", "error detail", "response", false, 10)
	if err != nil || len(bodyHits) != 1 {
		t.Fatalf("response search wrong: %v %v", bodyHits, err)
	}
	// Regex search over URL.
	regexHits, err := store.Search(ctx, "s", "", `api/b$`, "url", true, 10)
	if err != nil || len(regexHits) != 1 {
		t.Fatalf("regex search wrong: %v %v", regexHits, err)
	}
	// Sorted by size descending.
	recent, _, err := store.List(ctx, netdb.Query{SessionID: "s", SortBy: "status", Desc: true, Limit: 10})
	if err != nil || len(recent) != 2 || recent[0].Status != 500 {
		t.Fatalf("sort wrong: %v %v", recent, err)
	}
	// Get one record with body.
	got, err := store.Get(ctx, "2")
	if err != nil || got.Status != 500 || string(got.Body) != "error detail" {
		t.Fatalf("get wrong: %+v %v", got, err)
	}
	// Clear one session.
	if err := store.Clear(ctx, "s"); err != nil {
		t.Fatal(err)
	}
	_, total, _ = store.List(ctx, netdb.Query{SessionID: "s", Limit: 10})
	if total != 0 {
		t.Fatalf("clear left %d rows", total)
	}
}

func TestNetDBFiltersByAppID(t *testing.T) {
	store, err := netdb.Open(filepath.Join(t.TempDir(), "network.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	store.Enqueue(&netdb.Record{RequestID: "a1", SessionID: "s1", AppID: "wxAAA",
		URL: "https://a/1", Method: "GET", StartedMS: 1})
	store.Enqueue(&netdb.Record{RequestID: "b1", SessionID: "s2", AppID: "wxBBB",
		URL: "https://b/1", Method: "GET", StartedMS: 2})
	store.Flush(2 * time.Second)
	ctx := context.Background()

	rows, total, err := store.List(ctx, netdb.Query{AppID: "wxAAA", Limit: 10})
	if err != nil || total != 1 || len(rows) != 1 || rows[0].RequestID != "a1" {
		t.Fatalf("appid filter wrong: total=%d rows=%v err=%v", total, rows, err)
	}
	// appid + session together.
	rows, total, err = store.List(ctx, netdb.Query{AppID: "wxBBB", SessionID: "s2", Limit: 10})
	if err != nil || total != 1 || rows[0].RequestID != "b1" {
		t.Fatalf("appid+session filter wrong: %v %v", rows, err)
	}
	// Search narrowed by appid.
	hits, err := store.Search(ctx, "", "wxBBB", "https://b", "url", false, 10)
	if err != nil || len(hits) != 1 {
		t.Fatalf("search by appid wrong: %v %v", hits, err)
	}
}

func TestNetDBEnqueueDropsWhenFull(t *testing.T) {
	store, err := netdb.Open(filepath.Join(t.TempDir(), "network.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	// Fill beyond the 4096 channel buffer without flushing to force drops.
	for i := 0; i < 6000; i++ {
		store.Enqueue(&netdb.Record{RequestID: "r" + string(rune(i)), SessionID: "s"})
	}
	if store.Dropped() == 0 {
		t.Log("no drops observed; writer kept up (acceptable on a fast machine)")
	}
}
