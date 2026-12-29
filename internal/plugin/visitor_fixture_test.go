package plugin

import (
	"encoding/json"
	"fmt"
	"net/http"
	"path/filepath"
	"reflect"
	"strconv"
	"strings"
	"testing"
	"time"
	"unsafe"

	"cpa-key-billing/internal/billing"
)

// Key A is the visitor under test. Key B uses the same accounts and providers, and everything only
// it or an administrator may see carries a marker.
const (
	fixtureOwnTokens    = 100
	fixtureOtherTokens  = 7654321
	fixtureRelayKey     = "sk-relay-dummy-upstream-key-9f3e"
	fixtureDeniedKey    = "sk-denied-dummy-upstream-key-7c1d"
	fixtureSelectionID  = "0f0e0d0c-0b0a-4908-8706-050403020100"
	fixtureResetID      = "00112233-4455-4677-8899-aabbccddeeff"
	fixtureSharedIndex  = "marker-index-shared"
	fixtureOffIndex     = "marker-index-off"
	fixtureCoolIndex    = "marker-index-cool"
	fixtureDeniedIndex  = "marker-index-denied"
	fixtureRelayIndex   = "marker-index-relay"
	fixtureSharedEmail  = "shared@example.com"
	fixtureOwnSession   = "session-own"
	fixtureMarkerModel  = "marker-model-b"
	fixtureMarkerPrompt = "marker-session-b"
)

var fixtureNow = time.Date(2026, 3, 10, 12, 0, 0, 0, time.UTC)

// The store's clock is private to its package, and no production setter should exist for tests.
func setStoreClock(app *App, now time.Time) {
	field := reflect.ValueOf(app.store).Elem().FieldByName("now")
	reflect.NewAt(field.Type(), unsafe.Pointer(field.UnsafeAddr())).Elem().Set(reflect.ValueOf(func() time.Time { return now }))
}

const fixtureAuthFiles = `[
	{"id":"auth-shared","auth_index":"marker-index-shared","name":"shared@example.com.json","type":"codex","provider":"codex","source":"file","path":"/dummy/shared.json",
	"email":"shared@example.com","note":"marker-note-auth","priority":77,"status":"active","modtime":"2026-03-01T00:00:00Z"},
	{"id":"auth-off","auth_index":"marker-index-off","name":"off.json","type":"claude","provider":"claude","source":"file","path":"/dummy/off.json","status":"disabled","disabled":true},
	{"id":"auth-cool","auth_index":"marker-index-cool","name":"cool.json","type":"claude","provider":"claude","source":"file","path":"/dummy/cool.json","status":"cooldown","unavailable":true},
	{"id":"auth-denied","auth_index":"marker-index-denied","name":"marker-denied.json","type":"xai","provider":"xai","source":"file","path":"/dummy/denied.json","status":"active"},
	{"id":"auth-key","auth_index":"marker-index-key","name":"marker-key.json","type":"xai","provider":"xai","account_type":"api_key","source":"file","path":"/dummy/key.json"}]`

func fixtureHost(t *testing.T) HostCaller {
	return func(method string, payload any) (json.RawMessage, error) {
		switch method {
		case hostAuthModels:
			return json.RawMessage(`{"credentials":[
				{"id":"cfg-relay","auth_index":"marker-index-relay","provider":"openai-compatible-relay","models":["gpt-5.5"]},
				{"id":"cfg-keyless","auth_index":"marker-index-keyless","provider":"codex","models":["gpt-5.5"]},
				{"id":"cfg-denied","auth_index":"marker-index-cfg-denied","provider":"claude","models":["claude-opus-4-1"]},
				{"id":"auth-shared","auth_index":"marker-index-shared","provider":"codex","models":["gpt-5.5","gpt-5.6"]},
				{"id":"auth-off","auth_index":"marker-index-off","provider":"claude"},
				{"id":"auth-cool","auth_index":"marker-index-cool","provider":"claude","models":["claude-opus-4-1"]},
				{"id":"auth-denied","auth_index":"marker-index-denied","provider":"xai","models":["marker-model-b"]},
				{"id":"auth-key","auth_index":"marker-index-key","provider":"xai"}]}`), nil
		case hostAuthList, hostAuthGetRuntime:
			return authFileHost(fixtureAuthFiles)(method, payload)
		case hostAuthGet:
			return json.RawMessage(`{"json":{"access_token":"dummy-upstream-token","weight":88}}`), nil
		case hostRoutingResetCooldown:
			return json.RawMessage(`{}`), nil
		case hostHTTPDo:
			request := payload.(hostHTTPRequest)
			body := ""
			switch {
			case strings.HasSuffix(request.URL, "/wham/usage"):
				body = fmt.Sprintf(`{"plan_type":"plus","credits":{"balance":"12.5"},"rate_limit":{
					"primary_window":{"used_percent":50,"limit_window_seconds":18000,"reset_at":%d},
					"secondary_window":{"used_percent":20,"limit_window_seconds":604800,"reset_at":%d}}}`,
					fixtureNow.Add(3*time.Hour).Unix(), fixtureNow.Add(5*24*time.Hour).Unix())
			case strings.HasSuffix(request.URL, "/wham/rate-limit-reset-credits"):
				body = `{"available_count":1,"credits":[{"reset_type":"codex_rate_limits","status":"available","expires_at":"2026-04-01T00:00:00Z"}]}`
			case strings.HasSuffix(request.URL, "/consume"):
			default:
				t.Errorf("unexpected upstream request %s", request.URL)
			}
			return mustJSONRaw(t, hostHTTPResponse{StatusCode: http.StatusOK, Body: []byte(body)}), nil
		}
		return nil, fmt.Errorf("unsupported host callback %s", method)
	}
}

func openSharedAccountsApp(t *testing.T, path string, maskEmails bool) *App {
	t.Helper()
	app := newTestApp(t)
	t.Cleanup(app.Shutdown)
	setStoreClock(app, fixtureNow)
	app.SetHostCaller(fixtureHost(t))
	raw, err := app.HandleMethod(MethodPluginRegister, mustMarshal(t, LifecycleRequest{ConfigYAML: []byte(
		"enabled: true\nallow_api_key_quota_reset: true\nmask_api_key_view_emails: " + strconv.FormatBool(maskEmails) +
			"\nstate_file: \"" + path + "\"\n")}))
	if err != nil {
		t.Fatal(err)
	}
	decodeResult(t, raw, nil)
	return app
}

func setVisitorHistory(t *testing.T, app *App, mode string) {
	t.Helper()
	for _, key := range []string{accountTestKeyA, accountTestKeyB} {
		if err := app.store.SetVisitorHistory(billing.CallerScope(key), mode); err != nil {
			t.Fatal(err)
		}
	}
}

// sharedAccountsApp has both keys using one codex auth file, one disabled and one cooling claude file,
// and one configured provider; key A's routing denies an auth file and a provider. Each key's page counts
// its own requests only, the strictest choice of visitor history.
func sharedAccountsApp(t *testing.T, maskEmails bool) (*App, string) {
	t.Helper()
	path := filepath.Join(t.TempDir(), "state.db")
	app := openSharedAccountsApp(t, path, maskEmails)
	for _, model := range []string{"gpt-5.5", fixtureMarkerModel} {
		if _, err := app.store.UpsertPrice(billing.CustomPrice{ModelID: model, PriceRates: billing.PriceRates{InputPer1M: 1, OutputPer1M: 2}}); err != nil {
			t.Fatal(err)
		}
	}
	callOK(t, app, http.MethodPost, routeKeysSync, nil, map[string]any{"keys": []string{accountTestKeyA, accountTestKeyB}}, http.StatusOK, nil)
	own, other := billing.CallerScope(accountTestKeyA), billing.CallerScope(accountTestKeyB)
	for scope, label := range map[string]string{own: "Alice", other: "marker-label-b"} {
		if err := app.store.SetLabel(scope, label); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := app.store.CreatePlanWithBindings(billing.Plan{ID: "plan-dummy", Name: "Dummy plan", Windows: []billing.QuotaWindow{
		{Name: "Daily", Amount: 5, TokenLimit: 1000000, PeriodSeconds: 86400}}}, []string{own, other}); err != nil {
		t.Fatal(err)
	}
	callOK(t, app, http.MethodPost, routeCredentialsSync, nil, map[string]any{"credentials": []map[string]any{
		{"config_ref": billing.CredentialFingerprint("entry-relay"), "provider": "openai-compatible-relay", "type": "openai-compatibility", "name": "Relay One",
			"auth_index": fixtureRelayIndex, "key_preview": fixtureRelayKey, "base_url": "https://marker-relay.example.com/v1", "priority": 66, "weight": 55},
		{"config_ref": billing.CredentialFingerprint("entry-keyless"), "provider": "codex", "type": "codex", "auth_index": "marker-index-keyless"},
		{"config_ref": billing.CredentialFingerprint("entry-denied"), "provider": "claude", "type": "claude", "name": "marker-provider-denied",
			"auth_index": "marker-index-cfg-denied", "key_preview": fixtureDeniedKey},
	}}, http.StatusOK, nil)
	callOK(t, app, http.MethodPost, routeAIProviderNote, nil,
		map[string]any{"ref": billing.CredentialFingerprint("cfg-relay"), "note": "marker-note-provider"}, http.StatusOK, nil)
	callOK(t, app, http.MethodPost, routeAIProviderBalance, nil, map[string]any{"auth_index": fixtureRelayIndex, "balance": billing.CredentialBalance{
		FetchedAt: fixtureNow.Add(-time.Minute), Balances: []billing.CurrencyBalance{{Currency: "USD", Amount: 12.5, Parts: []billing.BalancePart{
			{Label: "ui.balance_granted_value", Amounts: []float64{2.5}}, {Label: "ui.balance_used_value", Amounts: []float64{98765.25, 98777.75}}}}},
	}}, http.StatusOK, nil)
	if err := app.store.SetKeyRoutes(own, billing.RouteBindings{RouteRule: billing.RouteRule{
		DeniedModels:        []string{"denied-model"},
		DeniedCredentialIDs: []string{billing.CredentialFingerprint("auth-denied"), billing.CredentialFingerprint("cfg-denied")},
	}}); err != nil {
		t.Fatal(err)
	}
	for _, key := range []string{accountTestKeyA, accountTestKeyB, accountTestKeyB} {
		id := key + strconv.Itoa(app.store.CredentialConcurrency("")[billing.CredentialFingerprint("auth-shared")])
		app.store.AcquireSlot(billing.CallerScope(key), id)
		app.store.AssignSlotCredential(id, billing.CredentialFingerprint("auth-shared"))
	}
	codex := http.Header{
		"X-Codex-Plan-Type": {"plus"}, "X-Codex-Primary-Used-Percent": {"40"}, "X-Codex-Primary-Window-Minutes": {"300"},
		"X-Codex-Primary-Reset-At":       {strconv.FormatInt(fixtureNow.Add(3*time.Hour).Unix(), 10)},
		"X-Codex-Secondary-Used-Percent": {"10"}, "X-Codex-Secondary-Window-Minutes": {"10080"},
		"X-Codex-Secondary-Reset-At": {strconv.FormatInt(fixtureNow.Add(5*24*time.Hour).Unix(), 10)},
	}
	for _, key := range []string{accountTestKeyA, accountTestKeyB} {
		model, tokens, session, ago := "gpt-5.5", int64(fixtureOwnTokens), fixtureOwnSession, time.Hour
		if key == accountTestKeyB {
			model, tokens, session, ago = fixtureMarkerModel, fixtureOtherTokens, fixtureMarkerPrompt, 30*time.Minute
		}
		usage := UsageDetail{InputTokens: tokens, CacheReadTokens: tokens / 2, TotalTokens: tokens}
		for _, record := range []UsageRecord{
			{Provider: "codex", ExecutorType: "CodexExecutor", AuthType: "oauth", AuthID: "auth-shared", AuthIndex: fixtureSharedIndex, Source: fixtureSharedEmail,
				ResponseHeaders: codex},
			{Provider: "openai-compatible-relay", ExecutorType: "OpenAICompatExecutor", AuthType: "apikey", AuthID: "cfg-relay", AuthIndex: fixtureRelayIndex,
				Source: fixtureRelayKey, BaseURL: "https://marker-relay.example.com/v1"},
			{Provider: "claude", ExecutorType: "ClaudeExecutor", AuthType: "oauth", AuthID: "auth-off", AuthIndex: fixtureOffIndex, Source: "off@example.com"},
			{Provider: "openai-compatible-relay", ExecutorType: "OpenAICompatExecutor", AuthType: "apikey", AuthID: "cfg-relay", AuthIndex: fixtureRelayIndex,
				Source: fixtureRelayKey, Failed: true, Failure: UsageFailure{StatusCode: 502, Body: `{"error":{"message":"bad gateway","type":"upstream_error"}}`}},
		} {
			record.APIKey, record.Model, record.Alias, record.SessionID, record.Generate = key, model, model, session, json.RawMessage("true")
			record.RequestedAt, record.Latency = fixtureNow.Add(-ago), 2*time.Second
			record.SelectionID = json.RawMessage(`"` + fixtureSelectionID + `"`)
			if !record.Failed {
				record.Detail = usage
				record.Detail.Measurements = json.RawMessage(`[{"name":"marker:credits","value":3,"unit":"marker-unit"}]`)
			}
			if record.Provider == "claude" {
				record.Detail.TotalTokens += usage.CacheReadTokens
			}
			publishUsageRecord(t, app, record)
		}
	}
	setVisitorHistory(t, app, billing.VisitorHistoryKeyScoped)
	return app, path
}
