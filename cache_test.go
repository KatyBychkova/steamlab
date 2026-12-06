package main

import (
	"testing"
	"time"
)

func TestLocalCacheExpiresAndPreservesRecentRead(t *testing.T) {
	var cache resultCache
	now := time.Now()
	cache.put("test", analysis{Sequence: 4}, now)
	cache.put("test", analysis{Sequence: 3}, now.Add(-time.Millisecond))
	result, ok := cache.get("test", now)
	if !ok || result.Sequence != 4 {
		t.Fatalf("expected the more recent cache entry, got %+v, found=%v", result, ok)
	}
	if _, ok := cache.get("test", now.Add(localCacheTTL)); ok {
		t.Fatal("snapshot must expire at the configured TTL")
	}
}
