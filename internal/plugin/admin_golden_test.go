package plugin

import (
	"fmt"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"testing"

	"cpa-key-billing/internal/billing"
)

var (
	// A new key is stamped with the wall clock rather than the store's.
	goldenCreatedAt = regexp.MustCompile(`"created_at":"[^"]*"`)
	// Processors that fuse multiply and add differ in the last digits of a sum.
	goldenLongFloat = regexp.MustCompile(`\d+\.\d{12,}`)
)

// Administrators and visitors share handlers, so isolating visitors must not touch a byte of what
// administrators read. The golden file was recorded before the isolation change; it has no update
// switch, because regenerating it would accept exactly the regressions it exists to catch. One approved
// change was compared field by field and recorded since: request events gained the audio costs, generate,
// selection_id and measurements of upstream v1.5.6.
func TestAdminResponsesUnchanged(t *testing.T) {
	app, databasePath := sharedAccountsApp(t, true)
	own, other := billing.CallerScope(accountTestKeyA), billing.CallerScope(accountTestKeyB)
	setVisitorHistory(t, app, billing.VisitorHistorySinceCreated)
	resetQuery := url.Values{"auth_index": {fixtureSharedIndex}, "auth_name": {"shared@example.com.json"}, "auth_revision": {"2026-03-01T00:00:00Z"}}
	index := func(value string) url.Values { return url.Values{"auth_index": {value}} }
	ref := func(id string) url.Values { return url.Values{"credential_ref": {billing.CredentialFingerprint(id)}} }
	day := url.Values{"from": {"2026-03-10T00:00:00Z"}, "to": {"2026-03-10T12:00:00Z"}}
	with := func(base url.Values, pairs ...string) url.Values {
		query := url.Values{}
		for name, values := range base {
			query[name] = values
		}
		for i := 0; i < len(pairs); i += 2 {
			query.Add(pairs[i], pairs[i+1])
		}
		return query
	}
	cases := []struct {
		method, path string
		query        url.Values
		body         any
	}{
		{"GET", routeKeys, nil, nil},
		{"GET", routePlans, nil, nil},
		{"GET", routeRoutes, nil, nil},
		{"GET", routeCredentials, nil, nil},
		{"GET", routeCurrency, nil, nil},
		{"GET", routePrices, with(nil, "model", "gpt-5.5", "model", "unknown-model"), nil},
		{"GET", routePrices, with(nil, "include_custom", "false"), nil},
		{"GET", routePrices, with(nil, "include_custom", "maybe"), nil},
		{"GET", routeReferencePrices, with(nil, "q", "gpt-5.5"), nil},
		{"GET", routeReferencePricesStatus, nil, nil},
		{"GET", routeKeysGuardStatus, nil, nil},
		{"GET", routeOnboardPresets, nil, nil},
		{"GET", routeCredentialTestModel, index(fixtureRelayIndex), nil},
		{"GET", routeEventKeys, nil, nil},
		{"GET", routeEvents, nil, nil},
		{"GET", routeEvents, with(day, "api_key", own, "failed", "false", "limit", "2"), nil},
		{"GET", routeEvents, with(nil, "credential", credentialFilterToken("", "Relay One · sk-rel…9f3e")), nil},
		{"GET", routeEvents, with(nil, "credential", "bad"), nil},
		{"GET", routeErrors, nil, nil},
		{"GET", routeErrors, with(nil, "api_key", other, "status_code", "502"), nil},
		{"GET", routeAnalysis, day, nil},
		{"GET", routeAnalysis, with(day, "api_key", own), nil},
		{"GET", routeAnalysisSpeed, with(day, "model", "gpt-5.5"), nil},
		{"GET", routeAnalysisSpeed, day, nil},
		{"GET", routeAuthFiles, nil, nil},
		{"GET", routeAuthFiles, day, nil},
		{"GET", routeAuthFiles, with(nil, "from", "2025-06-01T00:00:00Z"), nil},
		{"GET", routeAuthFileHistory, index(fixtureSharedIndex), nil},
		{"GET", routeAuthFileHistory, index(fixtureOffIndex), nil},
		{"GET", routeAuthFileHistory, index("missing"), nil},
		{"GET", routeAuthFileHistory, nil, nil},
		{"GET", routeUsageModels, nil, nil},
		{"GET", routeUsageModels, index(fixtureSharedIndex), nil},
		{"GET", routeUsageModels, with(index(fixtureSharedIndex), "from", "2025-06-01T00:00:00Z", "provider", "codex", "exclude", "marker"), nil},
		{"GET", routeUsageModels, index(""), nil},
		{"GET", routeUsageModels, with(index(fixtureSharedIndex), "api_key", own), nil},
		{"GET", routeUsageModels, ref("cfg-relay"), nil},
		{"GET", routeUsageModels, ref("cfg-missing"), nil},
		{"GET", routeUsageModels, with(nil, "dimension", "api_keys", "value", other), nil},
		{"GET", routeUsageModels, with(nil, "dimension", "models", "value", "gpt-5.5"), nil},
		{"GET", routeUsageModels, with(nil, "dimension", "credentials", "value", credentialFilterToken("", "Relay One · sk-rel…9f3e")), nil},
		{"GET", routeUsageModels, with(nil, "dimension", "credentials", "value", "expired"), nil},
		{"GET", routeUsageModels, with(nil, "dimension", "credentials"), nil},
		{"GET", routeAIProviders, nil, nil},
		{"GET", routeAIProviders, day, nil},
		{"GET", routeAuthQuota, index(fixtureOffIndex), nil},
		{"GET", routeAuthQuota, index("missing"), nil},
		{"GET", routeAuthQuota, index("marker-index-key"), nil},
		{"GET", routeAuthQuota, nil, nil},
		{"GET", routeAuthQuota, index(fixtureSharedIndex), nil},
		{"GET", routeAuthFiles, day, nil},
		{"POST", routeAuthQuotaReset, resetQuery, nil},
		{"POST", routeAuthQuotaReset, index(fixtureSharedIndex), nil},
		{"POST", routeKeysLabel, url.Values{"view": {"1"}}, map[string]any{"data": map[string]any{"scope": own, "label": "Alice Dummy"}}},
		{"GET", routePluginLogs, nil, nil},
	}
	// Window IDs are random.
	windowID := app.store.PlanViews()[0].Windows[0].ID
	covered := map[string]bool{}
	var got strings.Builder
	for _, tc := range cases {
		covered[tc.method+" "+tc.path] = true
		request := ManagementRequest{Method: tc.method, Path: managementBase + tc.path, Query: tc.query, Headers: http.Header{}}
		if tc.path == routeAuthQuotaReset {
			request.Headers.Set("X-Quota-Reset-ID", fixtureResetID)
		}
		if tc.body != nil {
			request.Body = mustMarshal(t, tc.body)
		}
		raw, err := app.HandleMethod(MethodManagementHandle, mustMarshal(t, request))
		if err != nil {
			t.Fatal(err)
		}
		var response ManagementResponse
		decodeResult(t, raw, &response)
		body := goldenCreatedAt.ReplaceAllString(string(response.Body), `"created_at":"<created>"`)
		body = goldenLongFloat.ReplaceAllStringFunc(body, func(text string) string {
			value, _ := strconv.ParseFloat(text, 64)
			return strconv.FormatFloat(value, 'g', 12, 64)
		})
		body = strings.ReplaceAll(body, databasePath, "<database>")
		body = strings.ReplaceAll(body, windowID, "<window>")
		if got.Len() > 0 {
			got.WriteString("\n")
		}
		fmt.Fprintf(&got, "%s %s?%s\n%d %v\n%s\n", tc.method, tc.path, tc.query.Encode(), response.StatusCode, response.Headers, body)
	}
	for _, endpoint := range managementEndpoints {
		if endpoint.method == http.MethodGet && !covered["GET "+endpoint.path] {
			t.Errorf("GET %s has no recorded response", endpoint.path)
		}
	}
	golden, err := os.ReadFile(filepath.Join("testdata", "admin_responses.golden"))
	if err != nil {
		t.Fatal(err)
	}
	want, have := string(golden), got.String()
	for i := range max(len(want), len(have)) {
		if i < len(want) && i < len(have) && want[i] == have[i] {
			continue
		}
		context := func(text string) string {
			return strings.ToValidUTF8(text[min(len(text), max(0, i-120)):min(len(text), i+120)], "")
		}
		t.Fatalf("administrator response changed at byte %d\nwant …%s\ngot  …%s", i, context(want), context(have))
	}
}
