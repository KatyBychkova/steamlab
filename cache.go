package main

import (
	"sync"
	"time"
)

const (
	localCacheTTL      = 2 * time.Second
	localCacheCapacity = 256
)

type cachedAnalysis struct {
	result  analysis
	expires time.Time
}

type resultCache struct {
	mu      sync.Mutex
	entries map[string]cachedAnalysis
}

func (c *resultCache) get(stream string, now time.Time) (analysis, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	entry, found := c.entries[stream]
	if !found {
		return analysis{}, false
	}
	if !now.Before(entry.expires) {
		delete(c.entries, stream)
		return analysis{}, false
	}
	return entry.result, true
}

func (c *resultCache) put(stream string, result analysis, started time.Time) {
	c.mu.Lock()
	defer c.mu.Unlock()
	now := time.Now()
	expires := started.Add(localCacheTTL)
	if !now.Before(expires) {
		return
	}
	if c.entries == nil {
		c.entries = make(map[string]cachedAnalysis)
	}
	if current, found := c.entries[stream]; found {
		// Avoid replacing the response from a read that started later.
		if !current.expires.Before(expires) {
			return
		}
	} else if len(c.entries) == localCacheCapacity {
		for key, entry := range c.entries {
			if !now.Before(entry.expires) {
				delete(c.entries, key)
			}
		}
		if len(c.entries) == localCacheCapacity {
			return
		}
	}
	c.entries[stream] = cachedAnalysis{result: result, expires: expires}
}
