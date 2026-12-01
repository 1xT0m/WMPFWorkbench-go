package core

import (
	"testing"
	"time"
)

func TestSearchCacheReuseAndExpiry(t *testing.T) {
	s := &Service{}
	key := "wechat|记账|30"
	if _, ok := s.cachedSearch(key); ok {
		t.Fatal("empty cache must miss")
	}

	s.rememberSearch(key, map[string]any{"count": 2, "items": []any{map[string]any{"appid": "wx1"}}})
	hit, ok := s.cachedSearch(key)
	if !ok {
		t.Fatal("expected a cache hit")
	}
	if hit["cached"] != true {
		t.Fatalf("cached flag missing: %v", hit)
	}
	if hit["count"] != 2 {
		t.Fatalf("payload not preserved: %v", hit)
	}

	// Mutating the returned copy must not corrupt the stored entry.
	hit["count"] = 99
	again, _ := s.cachedSearch(key)
	if again["count"] != 2 {
		t.Fatalf("stored entry was mutated: %v", again)
	}

	// Expired entries are dropped.
	s.searchMu.Lock()
	entry := s.searchCache[key]
	entry.at = time.Now().Add(-searchReuseWindow - time.Second)
	s.searchCache[key] = entry
	s.searchMu.Unlock()
	if _, ok := s.cachedSearch(key); ok {
		t.Fatal("expired entry must miss")
	}
}

func TestSearchCacheDistinguishesKeys(t *testing.T) {
	s := &Service{}
	s.rememberSearch("wechat|a|10", map[string]any{"count": 1})
	if _, ok := s.cachedSearch("wechat|b|10"); ok {
		t.Fatal("different keyword must miss")
	}
	if _, ok := s.cachedSearch("yyb|a|10"); ok {
		t.Fatal("different source must miss")
	}
	if _, ok := s.cachedSearch("wechat|a|20"); ok {
		t.Fatal("different limit must miss")
	}
	if _, ok := s.cachedSearch("wechat|a|10"); !ok {
		t.Fatal("same key must hit")
	}
}
