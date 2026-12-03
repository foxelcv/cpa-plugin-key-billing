package plugin

import (
	"net/http"
	"testing"
)

func TestInterceptRefusesKeysBillingHasNotSynced(t *testing.T) {
	app := newAppWithPrice(t, true)
	response := interceptWithID(t, app, "unsynced", true)
	if !response.Terminate || response.StatusCode != http.StatusForbidden {
		t.Fatalf("unsynced key admitted: %+v", response)
	}
	if _, errSync := app.store.SyncKeys([]string{testAPIKey}, false); errSync != nil {
		t.Fatal(errSync)
	}
	if response := interceptWithID(t, app, "synced", true); response.Terminate {
		t.Fatalf("synced key refused: %+v", response)
	}
	app.completeRequest(mustMarshal(t, RequestCompletion{RequestID: "synced"}))
	if _, errSync := app.store.SyncKeys([]string{"sk-other"}, false); errSync != nil {
		t.Fatal(errSync)
	}
	if response := interceptWithID(t, app, "removed", true); !response.Terminate {
		t.Fatalf("key removed from CPA admitted")
	}
}

func TestAllowUnsyncedKeysAdmitsUnsyncedKeys(t *testing.T) {
	app := newAppWithPrice(t, true)
	cfg := app.store.Config()
	cfg.AllowUnsyncedKeys = true
	if err := app.store.Configure(cfg); err != nil {
		t.Fatal(err)
	}
	if response := interceptWithID(t, app, "unsynced", true); response.Terminate {
		t.Fatalf("unsynced key refused with allow_unsynced_keys: %+v", response)
	}
}
