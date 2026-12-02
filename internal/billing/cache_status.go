package billing

import (
	"strings"
	"time"
)

// CacheSessionEvent is the slice of a request event that matters for prompt cache expiry.
type CacheSessionEvent struct {
	At           time.Time
	Scope        string
	Endpoint     string
	Failed       bool
	CacheRead    int64
	CacheWrite   int64
	CacheWrite1h int64
}

// CacheStatusView reports when a client session's prompt cache expires, counting server-side keepalive pings.
type CacheStatusView struct {
	SessionID              string    `json:"session_id"`
	TTLSeconds             int64     `json:"ttl_seconds"`
	ExpiresAt              time.Time `json:"expires_at,omitzero"`
	RefreshedAt            time.Time `json:"refreshed_at,omitzero"`
	RefreshedBy            string    `json:"refreshed_by,omitempty"`
	LastRequestAt          time.Time `json:"last_request_at,omitzero"`
	LastKeepaliveAt        time.Time `json:"last_keepalive_at,omitzero"`
	LastKeepaliveCacheRead int64     `json:"last_keepalive_cache_read"`
	LastKeepaliveHit       bool      `json:"last_keepalive_hit"`
	Now                    time.Time `json:"now"`
}

const (
	cacheStatusWindow = 6 * time.Hour
	cacheStatusLimit  = 500
	maxSessionIDLen   = 256
)

// CacheStatus is found only when the session carries at least one request from scope.
func (s *Store) CacheStatus(scope, sessionID string) (CacheStatusView, bool, error) {
	sessionID = strings.TrimSpace(sessionID)
	if scope == "" || sessionID == "" || len(sessionID) > maxSessionIDLen {
		return CacheStatusView{}, false, nil
	}
	now := s.Now()
	since := now.Add(-cacheStatusWindow)
	if cutoff := s.cfg.RequestEventRetentionDays.cutoff(now); cutoff.After(since) {
		since = cutoff
	}
	events, err := withRepository(s, func(repo Repository) ([]CacheSessionEvent, error) {
		return repo.SessionCacheEvents(sessionIDVariants(sessionID), since, cacheStatusLimit)
	})
	if err != nil {
		return CacheStatusView{}, false, err
	}
	return cacheStatusFromEvents(scope, sessionID, events, now)
}

// events are newest first. A keepalive ping carries no client key, so it has an empty scope and endpoint.
func cacheStatusFromEvents(scope, sessionID string, events []CacheSessionEvent, now time.Time) (CacheStatusView, bool, error) {
	view := CacheStatusView{SessionID: sessionID, TTLSeconds: 300, Now: now}
	owned := false
	for _, event := range events {
		if event.Scope == scope {
			owned = true
		} else if event.Scope != "" {
			// Another key used the same session ID: never mix or reveal it.
			continue
		}
		if event.CacheWrite1h > 0 {
			view.TTLSeconds = 3600
		}
		keepalive := event.Scope == "" && event.Endpoint == ""
		if keepalive && view.LastKeepaliveAt.IsZero() {
			view.LastKeepaliveAt, view.LastKeepaliveCacheRead = event.At, event.CacheRead
			view.LastKeepaliveHit = !event.Failed && event.CacheRead > 0
		}
		if event.Scope == scope && view.LastRequestAt.IsZero() {
			view.LastRequestAt = event.At
		}
		if view.RefreshedAt.IsZero() && !event.Failed && event.CacheRead+event.CacheWrite > 0 {
			view.RefreshedAt = event.At
			if keepalive {
				view.RefreshedBy = "keepalive"
			} else {
				view.RefreshedBy = "client"
			}
		}
	}
	if !owned {
		return CacheStatusView{}, false, nil
	}
	if !view.RefreshedAt.IsZero() {
		view.ExpiresAt = view.RefreshedAt.Add(time.Duration(view.TTLSeconds) * time.Second)
	}
	return view, true, nil
}

// CPA stores Claude Code session IDs as "claude:<id>"; clients know only the bare ID.
func sessionIDVariants(sessionID string) []string {
	if strings.Contains(sessionID, ":") {
		return []string{sessionID}
	}
	return []string{sessionID, "claude:" + sessionID}
}
