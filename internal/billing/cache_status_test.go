package billing

import (
	"testing"
	"time"
)

func TestCacheStatusCountsKeepalivePings(t *testing.T) {
	base := time.Date(2026, 12, 2, 14, 0, 0, 0, time.UTC)
	events := []CacheSessionEvent{ // newest first
		{At: base.Add(90 * time.Minute), CacheRead: 260000},
		{At: base.Add(50 * time.Minute), Scope: "other", Endpoint: "/v1/messages", CacheRead: 9},
		{At: base, Scope: "mine", Endpoint: "/v1/messages", CacheRead: 250000, CacheWrite: 10, CacheWrite1h: 10},
	}
	view, found, err := cacheStatusFromEvents("mine", "sid", events, base.Add(100*time.Minute))
	if err != nil || !found {
		t.Fatalf("found=%v err=%v", found, err)
	}
	if view.TTLSeconds != 3600 || view.RefreshedBy != "keepalive" || !view.ExpiresAt.Equal(base.Add(150*time.Minute)) {
		t.Fatalf("view=%+v", view)
	}
	if !view.LastRequestAt.Equal(base) || !view.LastKeepaliveHit || view.LastKeepaliveCacheRead != 260000 {
		t.Fatalf("view=%+v", view)
	}
}

func TestCacheStatusHidesOtherKeysSessions(t *testing.T) {
	now := time.Now()
	events := []CacheSessionEvent{{At: now, Scope: "other", Endpoint: "/v1/messages", CacheRead: 1}, {At: now, CacheRead: 1}}
	if _, found, _ := cacheStatusFromEvents("mine", "sid", events, now); found {
		t.Fatal("must not reveal a session the key never used")
	}
}

func TestCacheStatusMissedPingDoesNotExtend(t *testing.T) {
	base := time.Now()
	events := []CacheSessionEvent{
		{At: base.Add(time.Minute), CacheWrite: 0, CacheRead: 0},
		{At: base, Scope: "mine", Endpoint: "/v1/messages", CacheRead: 5},
	}
	view, _, _ := cacheStatusFromEvents("mine", "sid", events, base)
	if view.RefreshedBy != "client" || view.LastKeepaliveHit || !view.ExpiresAt.Equal(base.Add(5*time.Minute)) {
		t.Fatalf("view=%+v", view)
	}
}
