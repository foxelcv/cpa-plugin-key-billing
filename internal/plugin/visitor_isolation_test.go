package plugin

import (
	"bytes"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"maps"
	"net/http"
	"net/url"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"cpa-key-billing/internal/billing"
)

func callVisitor(t *testing.T, app *App, path, apiKey string, query url.Values, headers map[string]string) ManagementResponse {
	t.Helper()
	request := ManagementRequest{Method: http.MethodGet, Path: resourceBase + path, Headers: http.Header{}, Query: query}
	request.Headers.Set("Authorization", "Bearer "+apiKey)
	for name, value := range headers {
		request.Headers.Set(name, value)
	}
	raw, err := app.HandleMethod(MethodManagementHandle, mustMarshal(t, request))
	if err != nil {
		t.Fatal(err)
	}
	var response ManagementResponse
	decodeResult(t, raw, &response)
	return response
}

func visitorJSON(t *testing.T, app *App, path, apiKey string, query url.Values) map[string]any {
	t.Helper()
	response := callVisitor(t, app, path, apiKey, query, nil)
	var body map[string]any
	if err := json.Unmarshal(response.Body, &body); err != nil || response.StatusCode != http.StatusOK {
		t.Fatalf("GET %s?%s = %d %s", path, query.Encode(), response.StatusCode, response.Body)
	}
	return body
}

// The contract's formula, spelled out so that a change to the production one is noticed.
func contractAccountID(apiKey, authIndex string) string {
	digest := sha256.Sum256([]byte("visitor-account:v1\x00" + billing.CallerScope(apiKey) + "\x00" + authIndex))
	return hex.EncodeToString(digest[:])
}

type visitorCall struct {
	path    string
	query   url.Values
	headers map[string]string
}

// One successful call or more for every resource endpoint, as key A.
func visitorCalls(maskEmails bool) []visitorCall {
	account := func(pairs ...string) url.Values {
		query := url.Values{"account_id": {contractAccountID(accountTestKeyA, fixtureSharedIndex)}}
		for i := 0; i < len(pairs); i += 2 {
			query.Set(pairs[i], pairs[i+1])
		}
		return query
	}
	name := fixtureSharedEmail + ".json"
	if maskEmails {
		name = maskEmailsForTest(name)
	}
	other := billing.CallerScope(accountTestKeyB)
	relay := credentialFilterToken(billing.CallerScope(accountTestKeyA), "Relay One · "+billing.PreviewKey(fixtureRelayKey))
	return []visitorCall{
		{path: routeProfile},
		{path: routeSubscription},
		{path: routeRouting},
		{path: routeCurrency},
		{path: routePrices, query: url.Values{"model": {"gpt-5.5"}, "include_custom": {"true"}}},
		{path: routeAnalysis},
		{path: routeAnalysis, query: url.Values{"api_key": {other}, "from": {"2026-03-10T00:00:00Z"}}},
		{path: routeAnalysisSpeed, query: url.Values{"model": {"gpt-5.5"}, "api_key": {other}}},
		{path: routeAnalysis, query: url.Values{"credential": {relay}, "model": {"gpt-5.5"}, "api_key": {other}}},
		{path: routeAnalysis, query: account("api_key", other)},
		{path: routeAnalysisSpeed, query: account("model", "gpt-5.5", "api_key", other)},
		{path: routeEvents},
		{path: routeEvents, query: url.Values{"api_key": {other}, "offset": {"1"}}},
		{path: routeEvents, query: url.Values{"credential": {relay}}},
		{path: routeErrors},
		{path: routeErrors, query: url.Values{"api_key": {other}, "credential": {relay}}},
		{path: routeAuthFiles},
		{path: routeAuthFiles, query: url.Values{"from": {"2025-06-01T00:00:00Z"}, "api_key": {other}}},
		{path: routeAuthFileHistory, query: account()},
		{path: routeAuthFileHistory, query: account("api_key", other)},
		{path: routeAuthQuota, query: account()},
		{path: routeUsageModels},
		{path: routeUsageModels, query: account("api_key", other)},
		{path: routeUsageModels, query: url.Values{"dimension": {"credentials"}, "value": {relay}}},
		{path: routeAIProviders},
		{path: routeAIProviders, query: url.Values{"api_key": {other}}},
		{path: routeCacheStatus, query: url.Values{"session_id": {fixtureOwnSession}}},
		// Last, because it removes the cooldown and the cached quota's reset credits.
		{path: routeAuthQuotaReset, query: account("auth_name", name, "auth_revision", "2026-03-01T00:00:00Z"),
			headers: map[string]string{"X-Quota-Reset-ID": fixtureResetID}},
	}
}

func maskEmailsForTest(name string) string { return strings.ReplaceAll(name, "shared@", "sh***d@") }

func TestVisitorEndpointTableIsComplete(t *testing.T) {
	covered := map[string]bool{}
	for _, call := range visitorCalls(true) {
		covered[call.path] = true
	}
	var want []string
	for _, endpoint := range resourceEndpoints {
		want = append(want, endpoint.path)
	}
	got := slices.Sorted(maps.Keys(covered))
	slices.Sort(want)
	if !slices.Equal(got, want) {
		t.Fatalf("isolation table covers %v, resource endpoints are %v", got, want)
	}
}

func walkJSON(path string, value any, visit func(path, name string, value any)) {
	switch value := value.(type) {
	case map[string]any:
		for name, item := range value {
			visit(path+"."+name, name, item)
			walkJSON(path+"."+name, item, visit)
		}
	case []any:
		for i, item := range value {
			visit(fmt.Sprintf("%s[%d]", path, i), "", item)
			walkJSON(fmt.Sprintf("%s[%d]", path, i), item, visit)
		}
	}
}

var visitorForbiddenFields = []string{"auth_index", "credential_ref", "config_ref", "ref", "base_url", "key_preview",
	"note", "priority", "weight", "estimate", "own_share", "account", "scope",
	"generate", "selection_id", "measurements", "weight_editable"}

// Everything the other key or only an administrator may see is marked in the fixture.
func assertVisitorBody(t *testing.T, body []byte, maskEmails bool) {
	t.Helper()
	forbidden := []string{"marker", "sha256:", fixtureSelectionID, fixtureRelayKey, fixtureDeniedKey, "sk-rel", "9f3e", "sk-den", "7c1d",
		billing.CallerScope(accountTestKeyA), billing.CallerScope(accountTestKeyB), billing.PreviewKey(accountTestKeyB),
		contractAccountID(accountTestKeyB, fixtureSharedIndex)}
	if maskEmails {
		forbidden = append(forbidden, fixtureSharedEmail, "off@example.com")
	}
	// Key A may use the API key file, so routing names it.
	text := strings.ReplaceAll(string(body), `"marker-key"`, "")
	for _, secret := range forbidden {
		if strings.Contains(text, secret) {
			t.Errorf("response holds %q", secret)
		}
	}
	var decoded any
	if err := json.Unmarshal(body, &decoded); err != nil {
		t.Fatal(err)
	}
	walkJSON("", decoded, func(path, name string, value any) {
		if slices.Contains(visitorForbiddenFields, name) {
			t.Errorf("response has the field %s", path)
		}
		number, ok := value.(float64)
		if !ok {
			return
		}
		switch {
		case number > 1000000, number == 98765.25:
			t.Errorf("%s = %v is not the key's own usage", path, number)
		case strings.Contains(path, "cost") && !strings.Contains(path, "_per_1m") && !strings.HasSuffix(path, "_tokens") && number > 1:
			t.Errorf("%s = %v is not the key's own cost", path, number)
		case (name == "in_flight" || name == "current") && number > 1:
			t.Errorf("%s = %v counts another key's requests", path, number)
		case (name == "requests" || name == "total" || name == "all") && number > 4:
			t.Errorf("%s = %v counts another key's requests", path, number)
		}
	})
}

func TestVisitorEndpointsIsolateKeys(t *testing.T) {
	for _, maskEmails := range []bool{true, false} {
		app, _ := sharedAccountsApp(t, maskEmails)
		for _, call := range visitorCalls(maskEmails) {
			t.Run(fmt.Sprintf("mask=%t%s?%s", maskEmails, call.path, call.query.Encode()), func(t *testing.T) {
				response := callVisitor(t, app, call.path, accountTestKeyA, call.query, call.headers)
				if response.StatusCode != http.StatusOK {
					t.Errorf("status = %d: %s", response.StatusCode, response.Body)
				}
				assertVisitorBody(t, response.Body, maskEmails)
			})
		}
	}
}

func TestDisabledKeyIsRefusedOnEveryVisitorEndpoint(t *testing.T) {
	app, _ := sharedAccountsApp(t, true)
	if err := app.store.SetKeyDisabled(billing.CallerScope(accountTestKeyA), true); err != nil {
		t.Fatal(err)
	}
	for _, call := range visitorCalls(true) {
		response := callVisitor(t, app, call.path, accountTestKeyA, call.query, call.headers)
		if response.StatusCode != http.StatusForbidden || !strings.Contains(string(response.Body), `"api_key_disabled"`) {
			t.Errorf("GET %s with a disabled key = %d %s", call.path, response.StatusCode, response.Body)
		}
	}
}

func visitorAccounts(t *testing.T, app *App, apiKey string, query url.Values) map[string]map[string]any {
	t.Helper()
	accounts := map[string]map[string]any{}
	for _, item := range visitorJSON(t, app, routeAuthFiles, apiKey, query)["files"].([]any) {
		account := item.(map[string]any)
		id, _ := account["account_id"].(string)
		accounts[id] = account
	}
	return accounts
}

// Earlier versions let an administrator show visitors the whole account's usage. The stored choice no
// longer changes anything, not even for keys that never recorded when they were created.
func TestVisitorAccountUsageCountsOwnRequestsOnly(t *testing.T) {
	app, path := sharedAccountsApp(t, true)
	app.Shutdown()
	for _, mode := range []string{"full", "since_created", "key_scoped", ""} {
		for i, createdAt := range []int64{0, fixtureNow.Add(-10 * 24 * time.Hour).UnixNano()} {
			t.Run(fmt.Sprintf("%s created %d", mode, createdAt), func(t *testing.T) {
				database, err := sql.Open("sqlite3", path)
				if err != nil {
					t.Fatal(err)
				}
				_, err = database.Exec("UPDATE api_keys SET visitor_history = ?, created_at = ?", mode, createdAt)
				database.Close()
				if err != nil {
					t.Fatal(err)
				}
				app := openSharedAccountsApp(t, path, true)
				defer app.Shutdown()
				id := contractAccountID(accountTestKeyA, fixtureSharedIndex)
				account := visitorAccounts(t, app, accountTestKeyA, nil)[id]
				if account == nil {
					t.Fatal("shared account is missing")
				}
				if usage := account["usage"].(map[string]any); usage["requests"] != 1.0 || usage["input_tokens"] != float64(fixtureOwnTokens) {
					t.Errorf("list usage = %v", usage)
				}
				for _, row := range account["quota"].(map[string]any)["quota"].([]any) {
					if usage := row.(map[string]any)["usage"].(map[string]any); usage["tokens"] != float64(fixtureOwnTokens) {
						t.Errorf("quota window usage = %v", usage)
					}
				}
				history := visitorJSON(t, app, routeAuthFileHistory, accountTestKeyA, url.Values{"account_id": {id}})
				if usage := history["usage"].(map[string]any); usage["requests"] != 1.0 || usage["input_tokens"] != float64(fixtureOwnTokens) {
					t.Errorf("history usage = %v", usage)
				}
				if want := fixtureNow.Add(-quotaHistoryRange).Format(time.RFC3339); history["from"] != want {
					t.Errorf("history starts at %v, want %s", history["from"], want)
				}
				windows := history["windows"].([]any)
				if len(windows) != 2 {
					t.Fatalf("history windows = %v", windows)
				}
				for _, window := range windows {
					for _, period := range window.(map[string]any)["periods"].([]any) {
						if usage := period.(map[string]any)["usage"].(map[string]any); usage["tokens"] != float64(fixtureOwnTokens) {
							t.Errorf("period usage = %v", usage)
						}
					}
				}
				models := visitorJSON(t, app, routeUsageModels, accountTestKeyA, url.Values{"account_id": {id}})["models"].([]any)
				if len(models) != 1 || models[0].(map[string]any)["model"] != "gpt-5.5" || models[0].(map[string]any)["requests"] != 1.0 {
					t.Errorf("model usage = %v", models)
				}
				// Saving the key keeps the stored choice for an earlier version.
				if err := app.store.SetLabel(billing.CallerScope(accountTestKeyA), "Alice "+strconv.Itoa(i)); err != nil {
					t.Fatal(err)
				}
				app.Shutdown()
				if database, err = sql.Open("sqlite3", path); err != nil {
					t.Fatal(err)
				}
				defer database.Close()
				var stored string
				if err := database.QueryRow("SELECT visitor_history FROM api_keys WHERE label = ?", "Alice "+strconv.Itoa(i)).Scan(&stored); err != nil || stored != mode {
					t.Errorf("stored choice = %q, %v; want %q", stored, err, mode)
				}
			})
		}
	}
}

func TestVisitorQuotaOmitsAccountTotals(t *testing.T) {
	app, _ := sharedAccountsApp(t, true)
	id := contractAccountID(accountTestKeyA, fixtureSharedIndex)
	check := func(source string, quota map[string]any) {
		t.Helper()
		rows, _ := quota["quota"].([]any)
		if len(rows) != 2 || quota["plan"] != "Plus" {
			t.Fatalf("%s quota = %v", source, quota)
		}
		for _, item := range rows {
			row := item.(map[string]any)
			for _, name := range []string{"estimate", "used", "limit", "currency", "limit_key"} {
				if _, exists := row[name]; exists {
					t.Errorf("%s quota row has %s: %v", source, name, row)
				}
			}
			for _, name := range []string{"label", "remaining_percent", "reset_at", "window_seconds", "observed_at", "meter", "usage", "usage_query"} {
				if _, exists := row[name]; !exists {
					t.Errorf("%s quota row lacks %s: %v", source, name, row)
				}
			}
			query, _ := row["usage_query"].(map[string]any)
			if names := slices.Sorted(maps.Keys(query)); !slices.Equal(names, []string{"account_id", "from", "quota", "to"}) || query["account_id"] != id {
				t.Errorf("%s usage query = %v", source, query)
			}
		}
	}
	account := visitorAccounts(t, app, accountTestKeyA, nil)[id]
	if account == nil {
		t.Fatal("shared account is missing")
	}
	check("listed", account["quota"].(map[string]any))
	refreshed := visitorJSON(t, app, routeAuthQuota, accountTestKeyA, url.Values{"account_id": {id}})
	if refreshed["credit_balance"] != "12.5" || refreshed["rate_limit_reset_credits_available_count"] != 1.0 {
		t.Errorf("refreshed quota = %v", refreshed)
	}
	check("refreshed", refreshed)
}

func TestVisitorAccountIDIsPerKey(t *testing.T) {
	app, _ := sharedAccountsApp(t, true)
	own, other := contractAccountID(accountTestKeyA, fixtureSharedIndex), contractAccountID(accountTestKeyB, fixtureSharedIndex)
	if accounts := visitorAccounts(t, app, accountTestKeyA, nil); accounts[own] == nil || accounts[other] != nil {
		t.Fatalf("key A's accounts = %v", accounts)
	}
	if accounts := visitorAccounts(t, app, accountTestKeyB, nil); accounts[other] == nil || accounts[own] != nil {
		t.Fatalf("key B's accounts = %v", accounts)
	}
	reset := map[string]string{"X-Quota-Reset-ID": fixtureResetID}
	for _, path := range []string{routeAuthFileHistory, routeAuthQuota, routeAuthQuotaReset, routeUsageModels} {
		for name, tc := range map[string]struct {
			query  url.Values
			status int
			code   string
		}{
			"another key's id":  {url.Values{"account_id": {other}}, http.StatusNotFound, "not_found"},
			"a denied account":  {url.Values{"account_id": {contractAccountID(accountTestKeyA, fixtureDeniedIndex)}}, http.StatusNotFound, "not_found"},
			"an API key file":   {url.Values{"account_id": {contractAccountID(accountTestKeyA, "marker-index-key")}}, http.StatusNotFound, "not_found"},
			"an unknown id":     {url.Values{"account_id": {strings.Repeat("0", 64)}}, http.StatusNotFound, "not_found"},
			"an empty id":       {url.Values{"account_id": {""}}, http.StatusBadRequest, "invalid"},
			"a malformed id":    {url.Values{"account_id": {fixtureSharedIndex}}, http.StatusBadRequest, "invalid"},
			"an auth index":     {url.Values{"auth_index": {fixtureSharedIndex}}, http.StatusBadRequest, "invalid"},
			"an index and id":   {url.Values{"auth_index": {fixtureSharedIndex}, "account_id": {own}}, http.StatusBadRequest, "invalid"},
			"a credential ref":  {url.Values{"credential_ref": {billing.CredentialFingerprint("cfg-relay")}}, http.StatusBadRequest, "invalid"},
			"a provider and id": {url.Values{"provider": {"codex"}, "account_id": {own}}, http.StatusBadRequest, "invalid"},
		} {
			response := callVisitor(t, app, path, accountTestKeyA, tc.query, reset)
			if response.StatusCode != tc.status || !strings.Contains(string(response.Body), `"code":"`+tc.code+`"`) {
				t.Errorf("GET %s with %s = %d %s", path, name, response.StatusCode, response.Body)
			}
		}
		if path != routeUsageModels {
			if response := callVisitor(t, app, path, accountTestKeyA, nil, reset); response.StatusCode != http.StatusBadRequest {
				t.Errorf("GET %s without an id = %d", path, response.StatusCode)
			}
		}
	}
	for _, name := range []string{"auth_index", "credential_ref", "provider"} {
		if response := callVisitor(t, app, routeAuthFiles, accountTestKeyA, url.Values{name: {"codex"}}, nil); response.StatusCode != http.StatusBadRequest {
			t.Errorf("account list with %s = %d", name, response.StatusCode)
		}
	}
}

func TestDisabledAccountHistoryStaysReadable(t *testing.T) {
	app, _ := sharedAccountsApp(t, true)
	id := contractAccountID(accountTestKeyA, fixtureOffIndex)
	account := visitorAccounts(t, app, accountTestKeyA, nil)[id]
	if account == nil || account["disabled"] != true || account["quota_supported"] != false {
		t.Fatalf("disabled account = %v", account)
	}
	history := visitorJSON(t, app, routeAuthFileHistory, accountTestKeyA, url.Values{"account_id": {id}})
	if usage := history["usage"].(map[string]any); usage["requests"] != 1.0 {
		t.Errorf("history usage = %v", usage)
	}
	if models := visitorJSON(t, app, routeUsageModels, accountTestKeyA, url.Values{"account_id": {id}})["models"].([]any); len(models) != 1 {
		t.Errorf("model usage = %v", models)
	}
	for _, path := range []string{routeAuthQuota, routeAuthQuotaReset} {
		response := callVisitor(t, app, path, accountTestKeyA, url.Values{"account_id": {id}}, map[string]string{"X-Quota-Reset-ID": fixtureResetID})
		if response.StatusCode != http.StatusUnprocessableEntity || !strings.Contains(string(response.Body), `"code":"disabled"`) {
			t.Errorf("GET %s for a disabled account = %d %s", path, response.StatusCode, response.Body)
		}
	}
	// A temporarily unavailable account answers like any other.
	cooling := url.Values{"account_id": {contractAccountID(accountTestKeyA, fixtureCoolIndex)}}
	visitorJSON(t, app, routeAuthFileHistory, accountTestKeyA, cooling)
	visitorJSON(t, app, routeUsageModels, accountTestKeyA, cooling)
}

func TestVisitorCredentialLabelHidesKeyFragment(t *testing.T) {
	app, _ := sharedAccountsApp(t, false)
	scope := billing.CallerScope(accountTestKeyA)
	token := credentialFilterToken(scope, "Relay One · "+billing.PreviewKey(fixtureRelayKey))
	want := "Relay One · #" + token[:4]
	labels := func(path, list, field string, get func(map[string]any) any) {
		t.Helper()
		found := false
		for _, item := range get(visitorJSON(t, app, path, accountTestKeyA, nil)).([]any) {
			row := item.(map[string]any)
			if row[field] == want {
				found = true
			}
			if value, exists := row["value"]; exists && row[field] == want && value != token {
				t.Errorf("%s %s filter = %v, want the token of the stored label", path, list, value)
			}
		}
		if !found {
			t.Errorf("%s %s has no %s %q", path, list, field, want)
		}
	}
	at := func(names ...string) func(map[string]any) any {
		return func(body map[string]any) any {
			for _, name := range names[:len(names)-1] {
				body = body[name].(map[string]any)
			}
			return body[names[len(names)-1]]
		}
	}
	labels(routeEvents, "entries", "credential", at("entries"))
	labels(routeEvents, "options", "label", at("filter_options", "credential_options"))
	labels(routeErrors, "entries", "credential", at("entries"))
	labels(routeErrors, "options", "label", at("filter_options", "credential_options"))
	labels(routeAnalysis, "credentials", "label", at("usage_distribution", "credentials"))
	labels(routeAnalysis, "credentials", "key", at("usage_distribution", "credentials"))
	labels(routeAIProviders, "providers", "label", at("providers"))
	routed := false
	for _, item := range visitorJSON(t, app, routeRouting, accountTestKeyA, nil)["credentials"].([]any) {
		row := item.(map[string]any)
		routed = routed || row["provider_name"] == "Relay One" && row["name"] == "#"+token[:4]
	}
	if !routed {
		t.Errorf("routing does not name the credential #%s", token[:4])
	}
	// The other key reads another code for the same credential.
	if other := credentialFilterToken(billing.CallerScope(accountTestKeyB), "Relay One · "+billing.PreviewKey(fixtureRelayKey)); other[:4] == token[:4] {
		t.Fatal("fixture keys share a code")
	}
	body := callVisitor(t, app, routeEvents, accountTestKeyB, nil, nil).Body
	if strings.Contains(string(body), "#"+token[:4]) {
		t.Error("two keys read the same code")
	}
	// Filtering by the option's token still finds the requests.
	filtered := visitorJSON(t, app, routeEvents, accountTestKeyA, url.Values{"credential": {token}})
	if filtered["total"] != 2.0 {
		t.Errorf("filtered events = %v", filtered["total"])
	}
	// An account that is no key fragment stays as it is.
	labelsWithEmail := visitorJSON(t, app, routeAnalysis, accountTestKeyA, nil)["usage_distribution"].(map[string]any)["credentials"].([]any)
	if !slices.ContainsFunc(labelsWithEmail, func(item any) bool { return item.(map[string]any)["label"] == "codex · "+fixtureSharedEmail }) {
		t.Errorf("analysis credentials = %v", labelsWithEmail)
	}
}

func TestAccountRoutingListsUsableCredentialsOnly(t *testing.T) {
	app, _ := sharedAccountsApp(t, true)
	scope := billing.CallerScope(accountTestKeyA)
	names := func(want ...string) map[string]any {
		t.Helper()
		body := visitorJSON(t, app, routeRouting, accountTestKeyA, nil)
		got := []string{}
		for _, item := range body["credentials"].([]any) {
			row := item.(map[string]any)
			if fields := slices.Sorted(maps.Keys(row)); !slices.Equal(fields, []string{"name", "provider", "provider_name", "source", "status"}) {
				t.Errorf("credential fields = %v", fields)
			}
			got = append(got, fmt.Sprintf("%v/%v/%v", row["provider_name"], row["name"], row["status"]))
		}
		slices.Sort(got)
		slices.Sort(want)
		if !slices.Equal(got, want) {
			t.Errorf("credentials = %q, want %q", got, want)
		}
		for _, name := range []string{"denied_credentials", "provider_wide"} {
			if _, exists := body[name]; exists {
				t.Errorf("routing has %s", name)
			}
		}
		if warnings := body["warnings"].([]any); len(warnings) != 0 {
			t.Errorf("warnings = %v", warnings)
		}
		return body
	}
	relay := "Relay One/#" + credentialFilterToken(scope, "Relay One · "+billing.PreviewKey(fixtureRelayKey))[:4] + "/active"
	// Deny-only rules list everything else that can serve the key.
	body := names(relay, "codex//active", "codex/sh***d@example.com/active", "claude/cool/cooldown", "xai/marker-key/active")
	if body["credentials_restricted"] != true || body["denied_models"].([]any)[0] != "denied-model" {
		t.Errorf("routing = %v", body)
	}
	set := func(rule billing.RouteRule) {
		t.Helper()
		if err := app.store.SetKeyRoutes(scope, billing.RouteBindings{RouteRule: rule}); err != nil {
			t.Fatal(err)
		}
	}
	// Disabled, denied and removed credentials, and providers without any, leave no trace.
	set(billing.RouteRule{
		CredentialIDs: []string{billing.CredentialFingerprint("auth-cool"), billing.CredentialFingerprint("auth-off"), billing.CredentialFingerprint("marker-removed")},
		CredentialProviders: []billing.CredentialProviderSelector{{Source: billing.CredentialSourceAuthFiles, Provider: "marker-gone"},
			{Source: billing.CredentialSourceAuthFiles, Provider: "xai"}},
		DeniedCredentialIDs: []string{billing.CredentialFingerprint("auth-denied")},
	})
	names("claude/cool/cooldown", "xai/marker-key/active")
	set(billing.RouteRule{CredentialIDs: []string{billing.CredentialFingerprint("auth-off"), billing.CredentialFingerprint("marker-removed")}})
	if body := names(); body["credentials_restricted"] != true {
		t.Errorf("a rule without usable credentials reads as unrestricted: %v", body)
	}
	set(billing.RouteRule{Models: []string{"gpt-5.5"}})
	if body := names(); body["credentials_restricted"] != false {
		t.Errorf("a rule without credentials reads as restricted: %v", body)
	}
	// Whatever status the host reports, a disabled credential stays out.
	set(billing.RouteRule{CredentialIDs: []string{billing.CredentialFingerprint("auth-switched"), billing.CredentialFingerprint("cfg-relay")}})
	host := fixtureHost(t)
	app.SetHostCaller(func(method string, payload any) (json.RawMessage, error) {
		if method == hostAuthModels {
			return json.RawMessage(`{"credentials":[{"id":"auth-switched","auth_index":"marker-index-switched","provider":"codex"},
				{"id":"cfg-relay","auth_index":"marker-index-relay","provider":"openai-compatible-relay"}]}`), nil
		}
		if method == hostAuthList {
			return json.RawMessage(`{"files":[{"id":"auth-switched","auth_index":"marker-index-switched","name":"marker-switched.json","provider":"codex","path":"/dummy/switched.json","status":"active","disabled":true}]}`), nil
		}
		return host(method, payload)
	})
	callOK(t, app, http.MethodPost, routeCredentialsSync, nil, map[string]any{"credentials": []map[string]any{
		{"config_ref": billing.CredentialFingerprint("entry-relay"), "provider": "openai-compatible-relay", "type": "openai-compatibility", "name": "Relay One",
			"auth_index": fixtureRelayIndex, "key_preview": fixtureRelayKey, "disabled": true}}}, http.StatusOK, nil)
	names()
	// Existing credentials are still listed when the host cannot be read, with the only remaining warning.
	callOK(t, app, http.MethodPost, routeCredentialsSync, nil, map[string]any{"credentials": []map[string]any{
		{"config_ref": billing.CredentialFingerprint("entry-relay"), "provider": "openai-compatible-relay", "type": "openai-compatibility", "name": "Relay One",
			"auth_index": fixtureRelayIndex, "key_preview": fixtureRelayKey}}}, http.StatusOK, nil)
	app.SetHostCaller(func(string, any) (json.RawMessage, error) { return nil, fmt.Errorf("marker-host-failure") })
	response := callVisitor(t, app, routeRouting, accountTestKeyA, nil, nil)
	if !strings.Contains(string(response.Body), `"warnings":["Failed to load upstream credentials"]`) ||
		!strings.Contains(string(response.Body), `"provider_name":"Relay One"`) || strings.Contains(string(response.Body), "marker") {
		t.Errorf("routing without the host = %s", response.Body)
	}
}

func TestMaskEmailsDefaultsOn(t *testing.T) {
	for setting, masked := range map[string]bool{"": true, "mask_api_key_view_emails: true\n": true, "mask_api_key_view_emails: false\n": false} {
		app := newTestApp(t)
		t.Cleanup(app.Shutdown)
		app.SetHostCaller(fixtureHost(t))
		raw, err := app.HandleMethod(MethodPluginRegister, mustMarshal(t, LifecycleRequest{ConfigYAML: []byte(
			setting + "state_file: \"" + filepath.Join(t.TempDir(), "state.db") + "\"\n")}))
		if err != nil {
			t.Fatal(err)
		}
		decodeResult(t, raw, nil)
		if _, err := app.store.SyncKeys([]string{accountTestKeyA}, false); err != nil {
			t.Fatal(err)
		}
		if err := app.store.SetLabel(billing.CallerScope(accountTestKeyA), "owner@example.com"); err != nil {
			t.Fatal(err)
		}
		profile := callVisitor(t, app, routeProfile, accountTestKeyA, nil, nil)
		if got := !strings.Contains(string(profile.Body), "owner@example.com"); got != masked {
			t.Errorf("config %q masks emails: %t, want %t", setting, got, masked)
		}
		callOK(t, app, http.MethodPost, routeCredentialsSync, nil, map[string]any{"credentials": []map[string]any{
			{"config_ref": billing.CredentialFingerprint("entry-team"), "provider": "openai-compatible-team@example.com", "type": "openai-compatibility",
				"name": "team@example.com", "auth_index": "dummy-index-team", "key_preview": "sk-dummy-team-key"}}}, http.StatusOK, nil)
		providers := callVisitor(t, app, routeAIProviders, accountTestKeyA, nil, nil)
		if got := !strings.Contains(string(providers.Body), "team@example.com"); got != masked || !strings.Contains(string(providers.Body), "m@example.com") {
			t.Errorf("config %q masks provider emails: %t, want %t: %s", setting, got, masked, providers.Body)
		}
	}
}

// Administrators name providers, plans and quota windows freely and clients choose their headers, so any
// visitor field may carry an email address.
func TestVisitorResponsesMaskEmailsInEveryField(t *testing.T) {
	const email, masked = "nameowner@example.com", "*r@example.com"
	app, _ := sharedAccountsApp(t, true)
	host := fixtureHost(t)
	files := strings.TrimSuffix(fixtureAuthFiles, "]") + `,{"id":"auth-mail","auth_index":"index-mail","name":"mail.json","type":"plugin-` + email +
		`","provider":"plugin-` + email + `","source":"file","path":"/dummy/mail.json","status":"active"}]`
	app.SetHostCaller(func(method string, payload any) (json.RawMessage, error) {
		if method == hostAuthList || method == hostAuthGetRuntime {
			return authFileHost(files)(method, payload)
		}
		raw, err := host(method, payload)
		if method == hostAuthModels {
			raw = bytes.ReplaceAll(raw, []byte("openai-compatible-relay"), []byte("openai-compatible-"+email))
			raw = bytes.Replace(raw, []byte(`"credentials":[`), []byte(`"credentials":[{"id":"auth-mail","auth_index":"index-mail","provider":"plugin-`+email+`","models":["gpt-5.5"]},`), 1)
		}
		return raw, err
	})
	name, windows := "Plan "+email, []billing.QuotaWindow{{Name: "Window " + email, Amount: 5, PeriodSeconds: 86400}}
	if _, err := app.store.UpdatePlanWithBindings(billing.PlanPatch{ID: "plan-dummy", Name: &name, Windows: &windows}, nil); err != nil {
		t.Fatal(err)
	}
	headers := http.Header{"User-Agent": {"client " + email}, "X-Forwarded-For": {"proxy " + email}}
	intercept := RequestInterceptRequest{RequestID: "mail-request", TraceID: "mail-trace", SourceFormat: "openai", Model: "gpt-5.5", RequestedModel: "gpt-5.5",
		Headers: headers, Metadata: map[string]any{MetadataCallerScope: billing.CallerScope(accountTestKeyA), MetadataRequestPath: "/v1/responses"}}
	if _, err := app.HandleMethod(MethodRequestInterceptBefore, mustMarshal(t, intercept)); err != nil {
		t.Fatal(err)
	}
	record := UsageRecord{APIKey: accountTestKeyA, Provider: "openai-compatible-" + email, ExecutorType: "Executor " + email, AuthType: "apikey",
		AuthID: "cfg-email", AuthIndex: "marker-index-email", Source: "dummy-source", Model: "gpt-5.5", Alias: "gpt-5.5", TraceID: "mail-trace",
		RequestedAt: fixtureNow.Add(-time.Hour), Detail: UsageDetail{InputTokens: 1, TotalTokens: 1}}
	publishUsageRecord(t, app, record)
	record.Failed, record.Failure, record.Detail = true, UsageFailure{StatusCode: 502, Body: "failed for " + email}, UsageDetail{}
	publishUsageRecord(t, app, record)

	index := regexp.MustCompile(`\[\d+\]`)
	seen := map[string]bool{}
	for _, call := range visitorCalls(true) {
		response := callVisitor(t, app, call.path, accountTestKeyA, call.query, call.headers)
		var body any
		if err := json.Unmarshal(response.Body, &body); err != nil {
			t.Fatalf("%s: %v", call.path, err)
		}
		walkJSON(call.path, body, func(path, _ string, value any) {
			if text, _ := value.(string); strings.Contains(text, email) {
				t.Errorf("%s = %q shows an email address", path, text)
			} else if strings.Contains(text, masked) {
				seen[index.ReplaceAllString(path, "")] = true
			}
		})
	}
	for _, field := range []string{
		routeEvents + ".entries.provider", routeEvents + ".entries.executor_type", routeEvents + ".entries.user_agent", routeEvents + ".entries.x_forwarded_for",
		routeErrors + ".entries.provider", routeErrors + ".entries.executor_type", routeRouting + ".credentials.provider", routeAuthFiles + ".files.category",
		routeSubscription + ".subscription.name", routeSubscription + ".subscription.windows.name",
	} {
		if !seen[field] {
			t.Errorf("fixture never reached %s; saw %v", field, slices.Sorted(maps.Keys(seen)))
		}
	}
	for _, path := range []string{routeEvents, routeErrors} {
		filters := visitorJSON(t, app, path, accountTestKeyA, nil)["filter_options"].(map[string]any)
		for name, own := range map[string]string{"providers": "openai-compatible-relay", "executors": "OpenAICompatExecutor"} {
			if options := filters[name].([]any); !slices.Contains(options, any(own)) || slices.ContainsFunc(options, func(option any) bool { return strings.Contains(option.(string), "@") }) {
				t.Errorf("%s %s = %v", path, name, options)
			}
		}
	}
}
