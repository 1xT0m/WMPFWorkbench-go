package netdb

import (
	"context"
	"path/filepath"
	"testing"
	"time"
)

func openTestStore(t *testing.T) *Store {
	t.Helper()
	store, err := Open(filepath.Join(t.TempDir(), "cache.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { store.Close() })
	return store
}

func TestSearchCacheRoundTrip(t *testing.T) {
	store := openTestStore(t)
	ctx := context.Background()

	if entry, err := store.GetSearchCache(ctx, "wechat|记账", time.Minute); err != nil || entry != nil {
		t.Fatalf("empty cache: entry=%v err=%v", entry, err)
	}

	items := []byte(`[{"appid":"wx1"},{"appid":"wx2"}]`)
	if err := store.PutSearchCache(ctx, SearchCacheEntry{
		Key: "wechat|记账", Source: "wechat", Keyword: "记账",
		Items: items, ItemCount: 2, Extra: []byte(`{"cache_seconds":600}`),
		CreatedMS: time.Now().UnixMilli(),
	}); err != nil {
		t.Fatal(err)
	}

	entry, err := store.GetSearchCache(ctx, "wechat|记账", time.Minute)
	if err != nil || entry == nil {
		t.Fatalf("expected hit: %v %v", entry, err)
	}
	if entry.ItemCount != 2 || string(entry.Items) != string(items) {
		t.Fatalf("payload mismatch: %+v", entry)
	}
	if entry.Hits != 0 {
		t.Fatalf("hits read before increment: %d", entry.Hits)
	}
	// A second read sees the incremented counter.
	again, _ := store.GetSearchCache(ctx, "wechat|记账", time.Minute)
	if again == nil || again.Hits != 1 {
		t.Fatalf("hit counter not bumped: %+v", again)
	}
}

func TestSearchCacheExpiryAndReplace(t *testing.T) {
	store := openTestStore(t)
	ctx := context.Background()

	if err := store.PutSearchCache(ctx, SearchCacheEntry{
		Key: "yyb|外卖", Source: "yyb", Keyword: "外卖",
		Items: []byte(`[]`), ItemCount: 0, CreatedMS: time.Now().UnixMilli(),
	}); err != nil {
		t.Fatal(err)
	}
	// Expired entries are invisible.
	if entry, _ := store.GetSearchCache(ctx, "yyb|外卖", -time.Second); entry != nil {
		t.Fatalf("expired entry returned: %+v", entry)
	}

	// Writing the same key replaces it.
	if err := store.PutSearchCache(ctx, SearchCacheEntry{
		Key: "yyb|外卖", Source: "yyb", Keyword: "外卖",
		Items: []byte(`[{"appid":"wx9"}]`), ItemCount: 1, CreatedMS: time.Now().UnixMilli(),
	}); err != nil {
		t.Fatal(err)
	}
	entry, _ := store.GetSearchCache(ctx, "yyb|外卖", time.Minute)
	if entry == nil || entry.ItemCount != 1 {
		t.Fatalf("replace failed: %+v", entry)
	}
}

func TestCleanupSearchCache(t *testing.T) {
	store := openTestStore(t)
	ctx := context.Background()
	old := time.Now().Add(-48 * time.Hour).UnixMilli()
	if err := store.PutSearchCache(ctx, SearchCacheEntry{
		Key: "wechat|旧", Source: "wechat", Keyword: "旧",
		Items: []byte(`[{"appid":"wx1"}]`), ItemCount: 1, CreatedMS: old,
	}); err != nil {
		t.Fatal(err)
	}
	if err := store.CleanupSearchCache(ctx, time.Now().Add(-24*time.Hour)); err != nil {
		t.Fatal(err)
	}
	if entry, _ := store.GetSearchCache(ctx, "wechat|旧", 72*time.Hour); entry != nil {
		t.Fatalf("stale entry survived cleanup: %+v", entry)
	}
}
