package plugin

import (
	"net/http"
	"testing"
	"time"

	"cpa-key-billing/internal/billing"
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

func interceptWithoutKey(t *testing.T, app *App, path string) RequestInterceptResponse {
	t.Helper()
	raw, err := app.HandleMethod(MethodRequestInterceptBefore, mustMarshal(t, RequestInterceptRequest{
		RequestID: "keyless", SourceFormat: "openai", Model: "gpt-5.5", Metadata: map[string]any{MetadataRequestPath: path},
	}))
	if err != nil {
		t.Fatal(err)
	}
	var response RequestInterceptResponse
	decodeResult(t, raw, &response)
	return response
}

func TestInterceptRefusesRequestsWithoutAKeyOnceKeysAreManaged(t *testing.T) {
	app := newAppWithPrice(t, true)
	const chat = "/v1/chat/completions"
	if response := interceptWithoutKey(t, app, chat); response.Terminate {
		t.Fatalf("keyless install refused: %s", response.ResponseBody)
	}
	app.completeRequest(mustMarshal(t, RequestCompletion{RequestID: "keyless"}))
	// Another access provider's caller appears in usage only; deleting that record says nothing about CPA's keys.
	publishUsageRecord(t, app, UsageRecord{APIKey: "other-provider-caller", Provider: "codex", Model: "gpt-5.5", Alias: "gpt-5.5",
		RequestedAt: time.Now(), Detail: UsageDetail{InputTokens: 1, TotalTokens: 1}})
	if deleted, err := app.store.DeleteKeys([]string{billing.CallerScope("other-provider-caller")}); err != nil || deleted != 1 {
		t.Fatalf("deleted = %d, err = %v", deleted, err)
	}
	if response := interceptWithoutKey(t, app, chat); response.Terminate {
		t.Fatalf("keyless install refused after deleting a usage-only record: %s", response.ResponseBody)
	}
	app.completeRequest(mustMarshal(t, RequestCompletion{RequestID: "keyless"}))
	sync := func(keys ...string) {
		t.Helper()
		if _, err := app.store.SyncKeys(keys, true); err != nil {
			t.Fatal(err)
		}
	}
	sync(testAPIKey)
	for _, path := range []string{chat, "/v1/messages/count_tokens"} {
		if response := interceptWithoutKey(t, app, path); response.StatusCode != http.StatusUnauthorized {
			t.Fatalf("%s without a key = %+v", path, response)
		}
	}
	// Removing the last key opens CPA to everyone.
	sync()
	if app.store.KeySynced(billing.CallerScope(testAPIKey)) {
		t.Fatal("key still synced")
	}
	if response := interceptWithoutKey(t, app, chat); response.StatusCode != http.StatusUnauthorized {
		t.Fatalf("request without a key after the last key was removed = %+v", response)
	}
	cfg := app.store.Config()
	cfg.AllowUnsyncedKeys = true
	if err := app.store.Configure(cfg); err != nil {
		t.Fatal(err)
	}
	if response := interceptWithoutKey(t, app, chat); response.Terminate {
		t.Fatalf("refused with allow_unsynced_keys: %s", response.ResponseBody)
	}
}
