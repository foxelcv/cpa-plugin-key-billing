package plugin

import (
	"net/http"
	"net/url"
	"testing"
)

func TestCacheStatusRequiresKeyAndOwnSession(t *testing.T) {
	app := configuredAccountApp(t)
	if response := callAccount(t, app, routeCacheStatus, "", url.Values{"session_id": {"sid"}}); response.StatusCode != http.StatusUnauthorized {
		t.Fatalf("keyless response = %+v", response)
	}
	response := callAccount(t, app, routeCacheStatus, accountTestKeyA, url.Values{"session_id": {"unknown-session"}})
	if response.StatusCode != http.StatusNotFound || response.Headers.Get("Cache-Control") != "private, no-store" {
		t.Fatalf("unknown session response = %+v", response)
	}
}
