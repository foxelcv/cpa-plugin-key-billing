package plugin

import (
	"net/http"
	"testing"

	"cpa-key-billing/internal/billing"
)

func TestDisabledKeyIsRefusedForRequestsAndVisitorPage(t *testing.T) {
	app := newAppWithPrice(t, true)
	if _, errSync := app.store.SyncKeys([]string{testAPIKey}, false); errSync != nil {
		t.Fatal(errSync)
	}
	scope := billing.CallerScope(testAPIKey)
	if errSet := app.store.SetKeyDisabled(scope, true); errSet != nil {
		t.Fatal(errSet)
	}
	if response := interceptWithID(t, app, "disabled", true); !response.Terminate || response.StatusCode != http.StatusForbidden {
		t.Fatalf("disabled key admitted: %+v", response)
	}
	if response := callAccount(t, app, routeProfile, testAPIKey, nil); response.StatusCode != http.StatusForbidden {
		t.Fatalf("disabled key opened the visitor page: %+v", response)
	}
	if views := app.store.KeyViews(); len(views) != 1 || !views[0].Disabled {
		t.Fatalf("key view does not report disabled: %+v", views)
	}
	if errSet := app.store.SetKeyDisabled(scope, false); errSet != nil {
		t.Fatal(errSet)
	}
	if response := interceptWithID(t, app, "enabled", true); response.Terminate {
		t.Fatalf("re-enabled key refused: %+v", response)
	}
	if response := callAccount(t, app, routeProfile, testAPIKey, nil); response.StatusCode != http.StatusOK {
		t.Fatalf("re-enabled key cannot open the visitor page: %+v", response)
	}
}
