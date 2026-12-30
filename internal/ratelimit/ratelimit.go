// Package ratelimit è un limitatore a finestra fissa, in memoria, per proteggere il login dal brute force.
// Non si applica all'MCP: lì la protezione sono le approvazioni.
package ratelimit

import (
	"sync"
	"time"
)

const maxRateLimitKeys = 10000

type Limiter struct {
	mu        sync.Mutex
	max       int
	window    time.Duration
	hits      map[string]*bucket
	lastPrune time.Time
	now       func() time.Time
}

type bucket struct {
	count int
	reset time.Time
}

func New(max int, window time.Duration) *Limiter {
	return &Limiter{max: max, window: window, hits: map[string]*bucket{}, now: time.Now}
}

// Allow conta una richiesta per key e dice se rientra nel limite.
func (l *Limiter) Allow(key string) bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	now := l.now()
	// Periodic lazy prune (at most once per window) avoids O(N^2) scans under load.
	if len(l.hits) > 1024 && now.Sub(l.lastPrune) >= l.window {
		for k, b := range l.hits {
			if now.After(b.reset) {
				delete(l.hits, k)
			}
		}
		l.lastPrune = now
	}
	b := l.hits[key]
	if b == nil || now.After(b.reset) {
		if b == nil && len(l.hits) >= maxRateLimitKeys {
			// Hard cap: fail closed under IP-rotation flood instead of growing heap unboundedly.
			return false
		}
		b = &bucket{reset: now.Add(l.window)}
		l.hits[key] = b
	}
	b.count++
	return b.count <= l.max
}
