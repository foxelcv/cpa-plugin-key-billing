package plugin

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"testing"
	"time"

	"cpa-key-billing/internal/billing"
)

func TestVisitorCredentialLabel(t *testing.T) {
	const scope = "dummy-scope"
	code := func(label string) string { return "#" + credentialFilterToken(scope, label)[:4] }
	for label, want := range map[string]string{
		"Relay · sk-dum…1234":              "Relay · " + code("Relay · sk-dum…1234"),
		"Relay · Backup · sk-dum…1234":     "Relay · Backup · " + code("Relay · Backup · sk-dum…1234"),
		"Relay · ******":                   "Relay · " + code("Relay · ******"),
		"sk-dum…1234":                      code("sk-dum…1234"),
		"********":                         code("********"),
		"Relay · ab · c…d · f":             "Relay · ab · c…d · f",
		"codex · private@example.com":      "codex · private@example.com",
		"codex · team · owner@example.com": "codex · team · owner@example.com",
		"Relay":                            "Relay",
		"Relay sk-dum…1234":                "Relay sk-dum…1234",
		"":                                 "",
	} {
		if got := visitorCredentialLabel(scope, label); got != want {
			t.Errorf("visitorCredentialLabel(%q) = %q, want %q", label, got, want)
		}
	}
	// A key may itself hold the separator.
	for _, key := range []string{"ab · cd-dummy-key", "short", "dummy-upstream-key"} {
		label := credentialLabel("Relay", billing.PreviewKey(key))
		if got := visitorCredentialLabel(scope, label); got != "Relay · "+code(label) {
			t.Errorf("label of key %q = %q", key, got)
		}
	}
}

// configCredentialLabel repeats in Go how SQLite names a request's credential, so both must agree.
func TestVisitorLabelsAgreeWithRequestEvents(t *testing.T) {
	app := newAppWithPrice(t, true)
	if _, err := app.store.SyncKeys([]string{accountTestKeyA}, false); err != nil {
		t.Fatal(err)
	}
	entries := []struct{ name, provider, key, want string }{
		{"Named", "openai-compatible-named", "sk-dummy-key-named-0001", "Named · #"},
		{"", "openai-compatible-unnamed", "sk-dummy-key-plain-0002", "unnamed · #"},
		{"", "openai-compatible-", "sk-dummy-key-empty-0003", "#"},
		{"Short · Key", "codex", "dummy", "Short · Key · #"},
	}
	var loaded, configured []map[string]any
	for i, entry := range entries {
		id := "config-" + string(rune('a'+i))
		loaded = append(loaded, map[string]any{"id": id, "auth_index": id, "provider": entry.provider})
		configured = append(configured, map[string]any{"config_ref": billing.CredentialFingerprint("entry-" + id), "provider": entry.provider,
			"auth_index": id, "type": "openai-compatibility", "name": entry.name, "key_preview": entry.key})
		publishUsageRecord(t, app, UsageRecord{Provider: entry.provider, AuthType: "apikey", AuthID: id, AuthIndex: id, Source: entry.key,
			APIKey: accountTestKeyA, Model: "gpt-5.5", RequestedAt: app.store.Now().Add(-time.Minute), Detail: UsageDetail{InputTokens: 10, TotalTokens: 10}})
	}
	app.SetHostCaller(hostDirectoryCaller(string(mustJSONRaw(t, loaded)), "[]"))
	callOK(t, app, http.MethodPost, routeCredentialsSync, nil, map[string]any{"credentials": configured}, http.StatusOK, nil)
	labels := func() (events, providers map[string]bool) {
		events, providers = map[string]bool{}, map[string]bool{}
		for _, item := range visitorJSON(t, app, routeEvents, accountTestKeyA, nil)["entries"].([]any) {
			events[item.(map[string]any)["credential"].(string)] = true
		}
		for _, item := range visitorJSON(t, app, routeAIProviders, accountTestKeyA, nil)["providers"].([]any) {
			providers[item.(map[string]any)["label"].(string)] = true
		}
		return events, providers
	}
	events, providers := labels()
	for _, entry := range entries {
		found := false
		for label := range events {
			// The code is four hex digits after the expected text.
			if len(label) == len(entry.want)+4 && strings.HasPrefix(label, entry.want) {
				found = providers[label]
			}
		}
		if !found {
			t.Errorf("no label %q on both pages: events %v, providers %v", entry.want, events, providers)
		}
	}
	// Requests of a credential since removed keep a label without its fragment.
	callOK(t, app, http.MethodPost, routeCredentialsSync, nil, map[string]any{"credentials": []any{}}, http.StatusOK, nil)
	events, _ = labels()
	if len(events) != len(entries) {
		t.Errorf("labels after removal = %v", events)
	}
	for label := range events {
		if strings.Contains(label, "…") || strings.Contains(label, "*") {
			t.Errorf("label after removal shows the key: %q", label)
		}
	}
}

func TestVisitorUsageQueriesReadTheSameUsage(t *testing.T) {
	app, _ := sharedAccountsApp(t, true)
	id := contractAccountID(accountTestKeyA, fixtureSharedIndex)
	for mode, count := range map[string]int{billing.VisitorHistoryKeyScoped: 1, billing.VisitorHistoryFull: 2} {
		setVisitorHistory(t, app, mode)
		history := visitorJSON(t, app, routeAuthFileHistory, accountTestKeyA, url.Values{"account_id": {id}})
		for _, window := range history["windows"].([]any) {
			for _, item := range window.(map[string]any)["periods"].([]any) {
				period := item.(map[string]any)
				query := url.Values{}
				for name, value := range period["usage_query"].(map[string]any) {
					query.Set(name, fmt.Sprint(value))
				}
				models, tokens := visitorJSON(t, app, routeUsageModels, accountTestKeyA, query)["models"].([]any), 0.0
				for _, model := range models {
					tokens += model.(map[string]any)["input_tokens"].(float64)
				}
				if len(models) != count || tokens != period["usage"].(map[string]any)["tokens"] {
					t.Errorf("%s: models of %v = %v, want %v", mode, query, models, period["usage"])
				}
			}
		}
	}
}

func TestVisitorAccountErrorsHideTheAuthIndex(t *testing.T) {
	app, _ := sharedAccountsApp(t, true)
	host := fixtureHost(t)
	app.SetHostCaller(func(method string, payload any) (json.RawMessage, error) {
		if method == hostAuthGet {
			return nil, errors.New("auth not found for auth_index " + fixtureSharedIndex)
		}
		return host(method, payload)
	})
	id := contractAccountID(accountTestKeyA, fixtureSharedIndex)
	for _, path := range []string{routeAuthQuota, routeAuthQuotaReset} {
		response := callVisitor(t, app, path, accountTestKeyA, url.Values{"account_id": {id},
			"auth_name": {"sh***d@example.com.json"}, "auth_revision": {"2026-03-01T00:00:00Z"}}, map[string]string{"X-Quota-Reset-ID": fixtureResetID})
		if response.StatusCode != http.StatusFailedDependency || strings.Contains(string(response.Body), fixtureSharedIndex) {
			t.Errorf("GET %s = %d %s", path, response.StatusCode, response.Body)
		}
	}
	admin := callManagement(t, app, http.MethodGet, routeAuthQuota, url.Values{"auth_index": {fixtureSharedIndex}}, nil)
	if !strings.Contains(string(admin.Body), fixtureSharedIndex) {
		t.Errorf("administrator error = %s", admin.Body)
	}
}

func TestVisitorBalanceOmitsUsedAmounts(t *testing.T) {
	app, _ := sharedAccountsApp(t, true)
	for _, item := range visitorJSON(t, app, routeAIProviders, accountTestKeyA, nil)["providers"].([]any) {
		provider := item.(map[string]any)
		balance, _ := provider["balance"].(map[string]any)
		if provider["provider"] != "openai-compatible-relay" {
			if balance != nil {
				t.Errorf("provider without a balance = %v", provider)
			}
			continue
		}
		amount := balance["balances"].([]any)[0].(map[string]any)
		parts := amount["parts"].([]any)
		if amount["amount"] != 12.5 || len(parts) != 1 || parts[0].(map[string]any)["label"] != "ui.balance_granted_value" {
			t.Errorf("balance = %v", balance)
		}
	}
}

func TestUntrackedKeyReadsNoAccountData(t *testing.T) {
	app, _ := sharedAccountsApp(t, true)
	const untracked = "sk-untracked-dummy-key-0003"
	for _, call := range visitorCalls(true) {
		response := callVisitor(t, app, call.path, untracked, call.query, call.headers)
		switch call.path {
		case routeSubscription, routeRouting, routeAuthFiles, routeAuthFileHistory, routeAuthQuota, routeAuthQuotaReset, routeUsageModels, routeAIProviders:
			if response.StatusCode != http.StatusUnauthorized {
				t.Errorf("GET %s = %d %s", call.path, response.StatusCode, response.Body)
			}
		default:
			assertVisitorBody(t, response.Body, true, false)
			if strings.Contains(string(response.Body), fixtureSharedEmail) || strings.Contains(string(response.Body), "Relay One") {
				t.Errorf("GET %s = %s", call.path, response.Body)
			}
		}
	}
}
