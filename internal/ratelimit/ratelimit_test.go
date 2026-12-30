package ratelimit

import (
	"testing"
	"time"
)

func TestAllowLimitsPerKeyAndResetsAfterWindow(t *testing.T) {
	l := New(2, time.Minute)
	now := time.Unix(1000, 0)
	l.now = func() time.Time { return now }

	if !l.Allow("a") || !l.Allow("a") {
		t.Fatal("first two requests must pass")
	}
	if l.Allow("a") {
		t.Fatal("third request must be blocked")
	}
	if !l.Allow("b") {
		t.Fatal("other key must be independent")
	}
	now = now.Add(time.Minute + time.Second)
	if !l.Allow("a") {
		t.Fatal("window expired, must pass again")
	}
}

func TestAllowEnforcesHardCapAndPrunesOnWindow(t *testing.T) {
	l := New(5, time.Minute)
	now := time.Unix(2000, 0)
	l.now = func() time.Time { return now }

	for i := 0; i < maxRateLimitKeys; i++ {
		if !l.Allow(string(rune(i + 1))) {
			t.Fatalf("expected key %d to be allowed", i)
		}
	}
	// New unseen key beyond hard cap must fail closed while window is active.
	if l.Allow("overflow-ip") {
		t.Fatal("expected overflow key to be rejected when table is full")
	}
	// Advance past window: lazy prune frees expired entries and allows new keys again.
	now = now.Add(time.Minute + time.Second)
	if !l.Allow("overflow-ip") {
		t.Fatal("expected overflow key to pass after window expiry and prune")
	}
}
