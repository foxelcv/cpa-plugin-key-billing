package plugin

import (
	"bytes"
	"database/sql"
	"encoding/json"
	"math"
	"net/http"
	"net/url"
	"strings"
	"testing"
	"time"

	"cpa-key-billing/internal/billing"
)

const (
	filterRelayCredential  = "Relay One · sk-rel…9f3e"
	filterSharedCredential = "codex · " + fixtureSharedEmail
	// Masked like the shared account's email.
	filterTwinEmail = "shaped@example.com"
)

// analysisFilterApp adds to key A's requests a second model, an account whose masked name is taken, and a
// credential last used 40 days ago.
func analysisFilterApp(t *testing.T) (*App, string) {
	t.Helper()
	app, path := sharedAccountsApp(t, true)
	add := func(record UsageRecord, ago time.Duration, input, output int64) {
		record.APIKey, record.Alias, record.Generate = accountTestKeyA, record.Model, json.RawMessage("true")
		record.RequestedAt, record.Latency = fixtureNow.Add(-ago), 2*time.Second
		record.Detail = UsageDetail{InputTokens: input, OutputTokens: output, TotalTokens: input + output}
		publishUsageRecord(t, app, record)
	}
	shared := UsageRecord{Provider: "codex", ExecutorType: "CodexExecutor", AuthType: "oauth", AuthID: "auth-shared", AuthIndex: fixtureSharedIndex,
		Source: fixtureSharedEmail, Model: "gpt-5.6"}
	add(shared, 26*time.Hour, 30, 40)
	twin := shared
	twin.AuthID, twin.AuthIndex, twin.Source, twin.Model = "auth-twin", "marker-index-twin", filterTwinEmail, "gpt-5.5"
	add(twin, 2*time.Hour, 5, 7)
	relay := UsageRecord{Provider: "openai-compatible-relay", ExecutorType: "OpenAICompatExecutor", AuthType: "apikey", AuthID: "cfg-relay",
		AuthIndex: fixtureRelayIndex, Source: fixtureRelayKey, Model: "gpt-5.6"}
	add(relay, 3*time.Hour, 11, 13)
	old := twin
	old.AuthID, old.AuthIndex, old.Source = "auth-old", "marker-index-old", "old@example.com"
	add(old, 40*24*time.Hour, 17, 19)
	return app, path
}

func ownToken(credential string) string {
	return credentialFilterToken(billing.CallerScope(accountTestKeyA), credential)
}

func assertRefused(t *testing.T, name string, response ManagementResponse, status int, code string) {
	t.Helper()
	var body map[string]any
	if err := json.Unmarshal(response.Body, &body); err != nil {
		t.Fatal(err)
	}
	failure, _ := body["error"].(map[string]any)
	if response.StatusCode != status || len(body) != 1 || failure["code"] != code {
		t.Errorf("%s = %d %s, want %d %s without data", name, response.StatusCode, response.Body, status, code)
	}
}

func sum(series []float64) (total float64) {
	for _, value := range series {
		total += value
	}
	return total
}

func TestAnalysisFiltersMatchEvents(t *testing.T) {
	app, _ := analysisFilterApp(t)
	if maskEmails(filterTwinEmail) != maskEmails(fixtureSharedEmail) {
		t.Fatal("the twins' masked names differ")
	}
	app.SetHostCaller(func(method string, _ any) (json.RawMessage, error) {
		t.Errorf("filtering by model or credential calls the host: %s", method)
		return nil, http.ErrNotSupported
	})
	week := url.Values{"from": {fixtureNow.Add(-7 * 24 * time.Hour).Format(time.RFC3339)}, "to": {fixtureNow.Format(time.RFC3339)}}
	for name, tc := range map[string]struct {
		model, credential string
		requests          int
	}{
		"unfiltered":           {"", "", 7},
		"model":                {"gpt-5.5", "", 5},
		"padded model":         {" gpt-5.6 ", "", 2},
		"unknown model":        {"no-such-model", "", 0},
		"credential":           {"", filterRelayCredential, 3},
		"credential and model": {"gpt-5.5", filterRelayCredential, 2},
		"same masked name":     {"", filterSharedCredential, 2},
		"its twin":             {"", "codex · " + filterTwinEmail, 1},
		"never both":           {"gpt-5.6", "claude · off@example.com", 0},
	} {
		t.Run(name, func(t *testing.T) {
			for _, admin := range []bool{false, true} {
				query := url.Values{"limit": {"1000"}, "from": week["from"], "to": week["to"]}
				if tc.model != "" {
					query.Set("model", tc.model)
				}
				scope := billing.CallerScope(accountTestKeyA)
				get := func(path string, target any) {
					t.Helper()
					var response ManagementResponse
					if admin {
						query.Set("api_key", scope)
						response = callManagement(t, app, http.MethodGet, path, query, nil)
					} else {
						response = callVisitor(t, app, path, accountTestKeyA, query, nil)
					}
					if err := json.Unmarshal(response.Body, target); err != nil || response.StatusCode != http.StatusOK {
						t.Fatalf("GET %s = %d %s", path, response.StatusCode, response.Body)
					}
				}
				if tc.credential != "" {
					query.Set("credential", ownToken(tc.credential))
					if admin {
						query.Set("credential", credentialFilterToken("", tc.credential))
					}
				}
				var events billing.RequestEventView
				var failures billing.RequestErrorView
				var analysis billing.AnalysisView
				get(routeEvents, &events)
				get(routeErrors, &failures)
				get(routeAnalysis, &analysis)
				var input, output, samples int64
				var cost float64
				for _, row := range events.Entries {
					input += row.Cost.UncachedInputTokens + row.Cost.CacheReadTokens + row.Cost.CacheWriteTokens
					output += row.Cost.BilledOutputTokens
					cost += row.Cost.Total
					if row.UpstreamModel == "gpt-5.5" && !row.Failed && row.Cost.BilledOutputTokens > 0 {
						samples++
					}
				}
				summary := analysis.Summary
				if events.Total != tc.requests || summary.Requests != int64(tc.requests) || summary.Failed != int64(events.Statuses.Failed) ||
					summary.Failed != int64(failures.Total) || summary.InputTokens != input || summary.OutputTokens != output ||
					summary.TotalTokens != input+output || math.Abs(summary.Cost.TotalUSD-cost) > 1e-12 {
					t.Errorf("admin %t: summary = %+v, events = %d %+v with %d+%d tokens for %v, %d errors", admin, summary, events.Total,
						events.Statuses, input, output, cost, failures.Total)
				}
				trends := analysis.Trends
				if sum(trends.Requests) != float64(tc.requests) || sum(trends.TotalTokens) != float64(input+output) ||
					math.Abs(sum(trends.TotalCost)-cost) > 1e-12 || len(trends.Requests) != 7*24 {
					t.Errorf("admin %t: trends = %+v", admin, trends)
				}
				for dimension, rows := range map[string][]billing.AnalysisComposition{
					"models": analysis.UsageDistribution.Models, "credentials": analysis.UsageDistribution.Credentials} {
					var requests, tokens int64
					for _, row := range rows {
						requests += row.Requests
						tokens += row.TotalTokens
						if dimension == "credentials" && tc.credential != "" && row.Filter != query.Get("credential") ||
							dimension == "models" && tc.model != "" && row.Key != strings.TrimSpace(tc.model) {
							t.Errorf("admin %t: %s row outside the filter: %+v", admin, dimension, row)
						}
					}
					if requests != int64(tc.requests) || tokens != input+output {
						t.Errorf("admin %t: %s = %+v", admin, dimension, rows)
					}
				}
				if strings.TrimSpace(tc.model) != "gpt-5.5" {
					continue
				}
				var speed billing.AnalysisSpeedView
				get(routeAnalysisSpeed, &speed)
				if int64(speed.Summary.Samples) != samples {
					t.Errorf("admin %t: speed = %+v, want %d samples", admin, speed.Summary, samples)
				}
			}
		})
	}
}

func TestAnalysisRejectsForeignCredentialToken(t *testing.T) {
	app, _ := analysisFilterApp(t)
	publishUsageRecord(t, app, UsageRecord{APIKey: accountTestKeyA, Model: "gpt-5.5", Generate: json.RawMessage("true"), RequestedAt: fixtureNow.Add(-time.Hour), Failed: true})
	foreign := credentialFilterToken(billing.CallerScope(accountTestKeyB), filterSharedCredential)
	for _, path := range []string{routeAnalysis, routeAnalysisSpeed, routeEvents, routeErrors} {
		for name, tc := range map[string]struct{ token, code string }{
			"another key's token":    {foreign, "expired_filter"},
			"administrator's token":  {credentialFilterToken("", filterSharedCredential), "expired_filter"},
			"an unknown token":       {strings.Repeat("0", 64), "expired_filter"},
			"a credential name":      {filterSharedCredential, "invalid_filter"},
			"a short token":          {foreign[:62], "invalid_filter"},
			"the unnamed credential": {ownToken(""), "invalid_filter"},
		} {
			query := url.Values{"credential": {tc.token}, "model": {"gpt-5.5"}}
			assertRefused(t, path+" with "+name, callVisitor(t, app, path, accountTestKeyA, query, nil), http.StatusBadRequest, tc.code)
		}
	}
	// A key without usage reads nothing, whatever it asks for.
	const untracked = "sk-account-test-key-0003"
	query := url.Values{"credential": {ownToken(filterSharedCredential)}, "model": {"gpt-5.5"}}
	if summary := visitorJSON(t, app, routeAnalysis, untracked, query)["summary"].(map[string]any); summary["requests"] != 0.0 {
		t.Errorf("untracked key's summary = %v", summary)
	}
	if summary := visitorJSON(t, app, routeAnalysisSpeed, untracked, query)["summary"].(map[string]any); summary["samples"] != 0.0 {
		t.Errorf("untracked key's speed = %v", summary)
	}
}

func TestAnalysisCredentialOutsideRangeIsZero(t *testing.T) {
	app, path := analysisFilterApp(t)
	token := ownToken("codex · old@example.com")
	check := func(app *App) {
		t.Helper()
		query := url.Values{"credential": {token}, "model": {"gpt-5.5"}}
		if summary := visitorJSON(t, app, routeAnalysis, accountTestKeyA, query)["summary"].(map[string]any); summary["requests"] != 0.0 || summary["total_tokens"] != 0.0 {
			t.Errorf("summary = %v", summary)
		}
		if summary := visitorJSON(t, app, routeAnalysisSpeed, accountTestKeyA, query)["summary"].(map[string]any); summary["samples"] != 0.0 {
			t.Errorf("speed = %v", summary)
		}
		query.Set("from", fixtureNow.Add(-50*24*time.Hour).Format(time.RFC3339))
		if summary := visitorJSON(t, app, routeAnalysis, accountTestKeyA, query)["summary"].(map[string]any); summary["requests"] != 1.0 || summary["total_tokens"] != 36.0 {
			t.Errorf("summary of the credential's time = %v", summary)
		}
		query.Set("to", fixtureNow.Add(-45*24*time.Hour).Format(time.RFC3339))
		for _, path := range []string{routeEvents, routeErrors} {
			if total := visitorJSON(t, app, path, accountTestKeyA, query)["total"]; total != 0.0 {
				t.Errorf("%s before the credential's time = %v", path, total)
			}
		}
	}
	check(app)

	// The history does not begin with the key's creation, which older keys never recorded.
	app.Shutdown()
	database, err := sql.Open("sqlite3", path)
	if err != nil {
		t.Fatal(err)
	}
	_, err = database.Exec("UPDATE api_keys SET created_at = 0")
	database.Close()
	if err != nil {
		t.Fatal(err)
	}
	app = openSharedAccountsApp(t, path, true)
	check(app)

	// A renamed credential is another filter.
	renamed := url.Values{"credential": {ownToken(filterRelayCredential)}}
	if summary := visitorJSON(t, app, routeAnalysis, accountTestKeyA, renamed)["summary"].(map[string]any); summary["requests"] != 3.0 {
		t.Errorf("summary before the rename = %v", summary)
	}
	callOK(t, app, http.MethodPost, routeCredentialsSync, nil, map[string]any{"credentials": []map[string]any{
		{"config_ref": billing.CredentialFingerprint("entry-relay"), "provider": "openai-compatible-relay", "type": "openai-compatibility", "name": "Relay Two",
			"auth_index": fixtureRelayIndex, "key_preview": fixtureRelayKey}}}, http.StatusOK, nil)
	assertRefused(t, "the old name", callVisitor(t, app, routeAnalysis, accountTestKeyA, renamed, nil), http.StatusBadRequest, "expired_filter")
	renamed.Set("credential", ownToken("Relay Two · sk-rel…9f3e"))
	if summary := visitorJSON(t, app, routeAnalysis, accountTestKeyA, renamed)["summary"].(map[string]any); summary["requests"] != 3.0 {
		t.Errorf("summary after the rename = %v", summary)
	}
}

func TestAnalysisAccountFilterMatchesAccountUsage(t *testing.T) {
	app, _ := analysisFilterApp(t)
	for name, period := range map[string]url.Values{
		"default range": {},
		"last day":      {"from": {fixtureNow.Add(-24 * time.Hour).Format(time.RFC3339)}, "to": {fixtureNow.Format(time.RFC3339)}},
		"day before":    {"from": {fixtureNow.Add(-48 * time.Hour).Format(time.RFC3339)}, "to": {fixtureNow.Add(-24 * time.Hour).Format(time.RFC3339)}},
	} {
		accounts := visitorAccounts(t, app, accountTestKeyA, period)
		if len(accounts) != 3 {
			t.Fatalf("accounts = %v", accounts)
		}
		for id, account := range accounts {
			query := url.Values{"account_id": {id}, "from": period["from"], "to": period["to"]}
			response := callVisitor(t, app, routeAnalysis, accountTestKeyA, query, nil)
			assertVisitorBody(t, response.Body, true, false)
			var analysis billing.AnalysisView
			if err := json.Unmarshal(response.Body, &analysis); err != nil || response.StatusCode != http.StatusOK {
				t.Fatalf("%s: analysis of %v = %d %s", name, account["title"], response.StatusCode, response.Body)
			}
			var usage billing.CredentialUsageStats
			if err := json.Unmarshal(mustMarshal(t, account["usage"]), &usage); err != nil {
				t.Fatal(err)
			}
			summary := analysis.Summary
			got := billing.CredentialUsageStats{Requests: summary.Requests, Failed: summary.Failed, InputTokens: summary.InputTokens,
				CacheReadTokens: summary.CacheReadTokens, OutputTokens: summary.OutputTokens, CostUSD: usage.CostUSD, ChargedIn: summary.Cost.ChargedIn}
			if got != usage || math.Abs(summary.Cost.TotalUSD-usage.CostUSD) > 1e-12 {
				t.Errorf("%s: analysis of %v = %+v, account list has %+v", name, account["title"], summary, usage)
			}
			if sum(analysis.Trends.Requests) != float64(usage.Requests) {
				t.Errorf("%s: trend of %v = %v", name, account["title"], analysis.Trends.Requests)
			}
		}
	}
	shared := contractAccountID(accountTestKeyA, fixtureSharedIndex)
	for model, samples := range map[string]float64{"gpt-5.5": 0, "gpt-5.6": 1} {
		speed := visitorJSON(t, app, routeAnalysisSpeed, accountTestKeyA, url.Values{"account_id": {shared}, "model": {model}})
		if speed["summary"].(map[string]any)["samples"] != samples {
			t.Errorf("speed of %s = %v", model, speed["summary"])
		}
	}
	for _, path := range []string{routeAnalysis, routeAnalysisSpeed} {
		for name, tc := range map[string]struct {
			query  url.Values
			status int
			code   string
		}{
			"another key's id":     {url.Values{"account_id": {contractAccountID(accountTestKeyB, fixtureSharedIndex)}}, http.StatusNotFound, "not_found"},
			"a denied account":     {url.Values{"account_id": {contractAccountID(accountTestKeyA, fixtureDeniedIndex)}}, http.StatusNotFound, "not_found"},
			"an unknown id":        {url.Values{"account_id": {strings.Repeat("0", 64)}}, http.StatusNotFound, "not_found"},
			"an empty id":          {url.Values{"account_id": {""}}, http.StatusBadRequest, "invalid"},
			"an auth index":        {url.Values{"account_id": {fixtureSharedIndex}}, http.StatusBadRequest, "invalid"},
			"an id and credential": {url.Values{"account_id": {shared}, "credential": {ownToken(filterSharedCredential)}}, http.StatusBadRequest, "invalid"},
		} {
			tc.query.Set("model", "gpt-5.5")
			assertRefused(t, path+" with "+name, callVisitor(t, app, path, accountTestKeyA, tc.query, nil), tc.status, tc.code)
		}
		// Administrators have no account IDs.
		query := url.Values{"model": {"gpt-5.5"}}
		plain := callManagement(t, app, http.MethodGet, path, query, nil)
		query.Set("account_id", shared)
		if response := callManagement(t, app, http.MethodGet, path, query, nil); plain.StatusCode != http.StatusOK || !bytes.Equal(response.Body, plain.Body) {
			t.Errorf("administrator's %s with an account ID = %d %s", path, response.StatusCode, response.Body)
		}
	}
}
