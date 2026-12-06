package cardinality

import (
	"fmt"
	"testing"
	"time"
)

func TestGuard(t *testing.T) {
	g := New[string](2)
	t0 := time.Unix(0, 0)

	if !g.Allow("web", "db", t0) || !g.Allow("web", "cache", t0) {
		t.Fatal("free slots refused")
	}
	if g.Allow("web", "scanner-1", t0) {
		t.Error("third peer allowed with 2 slots")
	}
	if !g.Allow("web", "db", t0.Add(time.Minute)) {
		t.Error("peer holding a slot refused")
	}
	if !g.Allow("api", "scanner-1", t0) {
		t.Error("slots are per source")
	}

	// cache is idle since t0, db was seen at t0+1m: only cache's slot is released.
	g.Expire(t0.Add(30 * time.Second))
	if !g.Allow("web", "scanner-2", t0.Add(time.Minute)) {
		t.Error("released slot not reused")
	}
	if g.Allow("web", "cache", t0.Add(time.Minute)) {
		t.Error("expired peer got a slot while all slots are taken")
	}
	if g.Len() != 2 { // web: db and scanner-2; api's only peer expired
		t.Errorf("Len = %d, want 2", g.Len())
	}

	g.Expire(t0.Add(time.Hour))
	if g.Len() != 0 || len(g.sources) != 0 {
		t.Errorf("Len after expiring everything = %d (%d sources)", g.Len(), len(g.sources))
	}
}

func TestGuardScanKeepsKnownPeers(t *testing.T) {
	g := New[string](50)
	now := time.Unix(0, 0)
	g.Allow("web", "db", now)
	allowed := 0
	for i := range 10_000 {
		if g.Allow("web", fmt.Sprintf("10.1.%d.%d", i/256, i%256), now) {
			allowed++
		}
	}
	if allowed != 49 {
		t.Errorf("scan got %d slots, want 49", allowed)
	}
	if !g.Allow("web", "db", now) {
		t.Error("known peer lost its slot to the scan")
	}
}

func TestGuardUnlimited(t *testing.T) {
	g := New[int](0)
	for i := range 1000 {
		if !g.Allow(0, i, time.Time{}) {
			t.Fatal("unlimited guard refused a peer")
		}
	}
}
