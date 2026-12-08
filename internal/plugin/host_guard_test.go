package plugin

import (
	"encoding/json"
	"fmt"
	"math/rand"
	"net/http"
	"reflect"
	"strings"
	"testing"

	"cpa-key-billing/internal/billing"
)

const (
	guardKeyA = "sk-guard-test-aaaa0001"
	guardKeyB = "sk-guard-test-bbbb0002"
	guardKeyC = "sk-guard-test-cccc0003"
)

func guardApp(t *testing.T) *App {
	t.Helper()
	app := newAppWithPrice(t, true)
	if _, err := app.store.SyncKeys([]string{guardKeyA, guardKeyB, guardKeyC}, false); err != nil {
		t.Fatal(err)
	}
	return app
}

func mgmt(t *testing.T, app *App, method, path string, body any) (int, map[string]any) {
	t.Helper()
	resp := callManagement(t, app, method, path, nil, body)
	var out map[string]any
	if len(resp.Body) > 0 {
		if err := json.Unmarshal(resp.Body, &out); err != nil {
			t.Fatalf("%s %s: bad json %s", method, path, resp.Body)
		}
	}
	return resp.StatusCode, out
}

func setGuard(t *testing.T, app *App, key, tier, profile string) {
	t.Helper()
	if code, out := mgmt(t, app, http.MethodPost, routeKeysGuard, map[string]any{"scopes": []string{billing.CallerScope(key)}, "tier": tier, "profile": profile}); code != http.StatusOK {
		t.Fatalf("set guard %s: %d %v", key, code, out)
	}
}

type planOut struct {
	Action   string            `json:"action"`
	Warning  string            `json:"warning"`
	Callers  []json.RawMessage `json:"callers"`
	Revision string            `json:"revision"`
}

func plan(t *testing.T, app *App, body map[string]any) planOut {
	t.Helper()
	resp := callManagement(t, app, http.MethodPost, routeKeysGuardPlan, nil, body)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("plan: %d %s", resp.StatusCode, resp.Body)
	}
	var p planOut
	if err := json.Unmarshal(resp.Body, &p); err != nil {
		t.Fatal(err)
	}
	return p
}

func supportedHost(callers any) map[string]any {
	return map[string]any{"host": map[string]any{"guard_routes": true, "moderation": true}, "callers": callers}
}

func keyRowByScope(t *testing.T, app *App, scope string) map[string]any {
	t.Helper()
	_, out := mgmt(t, app, http.MethodGet, routeKeys, nil)
	for _, k := range out["keys"].([]any) {
		row := k.(map[string]any)
		if row["scope"] == scope {
			return row
		}
	}
	t.Fatalf("key %s not in view", scope)
	return nil
}

func TestGuardSettingsValidateAndMarkPending(t *testing.T) {
	app := guardApp(t)
	scope := billing.CallerScope(guardKeyA)
	for _, bad := range []map[string]any{
		{"scopes": []string{scope}, "tier": "god"},
		{"scopes": []string{scope}, "profile": "has space"},
		{"scopes": []string{scope}, "profile": strings.Repeat("p", 65)},
		{"scopes": []string{"no-such-scope"}, "tier": "trusted"},
	} {
		if code, _ := mgmt(t, app, http.MethodPost, routeKeysGuard, bad); code != http.StatusBadRequest && code != http.StatusNotFound {
			t.Errorf("%v accepted: %d", bad, code)
		}
	}
	setGuard(t, app, guardKeyA, "trusted", "light")
	row := keyRowByScope(t, app, scope)
	if row["guard_tier"] != "trusted" || row["guard_profile"] != "light" || row["guard_sync"] != "pending" {
		t.Fatalf("row: %v", row)
	}
	if row := keyRowByScope(t, app, billing.CallerScope(guardKeyB)); row["guard_sync"] != "synced" {
		t.Fatalf("untouched key must be synced (nothing to sync): %v", row["guard_sync"])
	}
}

func rule(t *testing.T, raw json.RawMessage) map[string]any {
	t.Helper()
	var m map[string]any
	if err := json.Unmarshal(raw, &m); err != nil {
		t.Fatal(err)
	}
	return m
}

// 10c.1 / 10c.4: the plugin block goes first, carries source: key-billing, replaces
// every earlier plugin rule wherever it sits, and hand-written rules stay verbatim.
func TestGuardPlanReplacesOnlyThePluginBlock(t *testing.T) {
	app := guardApp(t)
	setGuard(t, app, guardKeyB, "probation", "")
	setGuard(t, app, guardKeyA, "trusted", "light")
	hand1 := json.RawMessage(`{"match":{"credential_group":"internal"},"tier":"trusted","profile":"light"}`)
	hand2 := json.RawMessage(`{"match":{"scope":"deadbeef"},"tier":"normal","note_by_ops":"keep me","future":{"x":1}}`)
	stale := json.RawMessage(`{"match":{"scope":"stale"},"tier":"trusted","source":"key-billing"}`)
	p := plan(t, app, supportedHost([]json.RawMessage{hand1, stale, hand2}))
	if p.Action != "write" || p.Revision == "" {
		t.Fatalf("plan: %+v", p)
	}
	if len(p.Callers) != 4 {
		t.Fatalf("callers = %d: %s", len(p.Callers), p.Callers)
	}
	wantScopes := []string{billing.CallerScope(guardKeyA), billing.CallerScope(guardKeyB)}
	if wantScopes[0] > wantScopes[1] {
		wantScopes[0], wantScopes[1] = wantScopes[1], wantScopes[0]
	}
	for i := 0; i < 2; i++ {
		r := rule(t, p.Callers[i])
		if r["source"] != "key-billing" || r["match"].(map[string]any)["scope"] != wantScopes[i] {
			t.Fatalf("plugin rule %d: %v", i, r)
		}
		if r["match"].(map[string]any)["scope"] == billing.CallerScope(guardKeyB) {
			if r["tier"] != "probation" || r["profile"] != nil {
				t.Fatalf("tier-only rule must omit profile: %v", r)
			}
		}
	}
	for i, want := range []json.RawMessage{hand1, hand2} {
		if !jsonEqual(t, p.Callers[2+i], want) {
			t.Fatalf("hand-written rule %d changed: %s want %s", i, p.Callers[2+i], want)
		}
	}
	if strings.Contains(string(mustMarshal(t, p)), guardKeyA) {
		t.Fatal("plan leaked a plaintext key")
	}

	// Already in sync: noop.
	again := plan(t, app, supportedHost(p.Callers))
	if again.Action != "noop" || again.Revision != p.Revision {
		t.Fatalf("second plan: %+v", again)
	}
}

func jsonEqual(t *testing.T, a, b json.RawMessage) bool {
	t.Helper()
	var x, y any
	if json.Unmarshal(a, &x) != nil || json.Unmarshal(b, &y) != nil {
		return false
	}
	return reflect.DeepEqual(x, y)
}

// Property: for any host list, the result is exactly [current plugin block] ++
// [hand-written rules in their original order, byte-for-byte as JSON values].
func TestPropertyGuardMergeNeverTouchesHandWrittenRules(t *testing.T) {
	rng := rand.New(rand.NewSource(20261209))
	for iter := 0; iter < 300; iter++ {
		var current []callerRule
		for i := 0; i < rng.Intn(4); i++ {
			current = append(current, callerRule{Match: callerMatch{Scope: fmt.Sprintf("%064x", rng.Int63())}, Tier: "trusted", Source: guardSource})
		}
		var host, hand []json.RawMessage
		for i := 0; i < rng.Intn(8); i++ {
			var r json.RawMessage
			switch rng.Intn(4) {
			case 0:
				r = json.RawMessage(fmt.Sprintf(`{"match":{"scope":"old%d"},"tier":"normal","source":"key-billing"}`, i))
			case 1:
				r = json.RawMessage(fmt.Sprintf(`{"match":{"credential_group":"g%d"},"profile":"strict"}`, i))
				hand = append(hand, r)
			case 2:
				r = json.RawMessage(fmt.Sprintf(`{"match":{"keys":["k%d"]},"tier":"trusted","source":"someone-else"}`, i))
				hand = append(hand, r)
			default:
				r = json.RawMessage(fmt.Sprintf(`{"match":{"scope":"s%d"},"tier":"probation","x-extra":[%d]}`, i, i))
				hand = append(hand, r)
			}
			host = append(host, r)
		}
		merged, err := mergeGuardCallers(host, current)
		if err != nil {
			t.Fatal(err)
		}
		if len(merged) != len(current)+len(hand) {
			t.Fatalf("iter %d: %d rules, want %d", iter, len(merged), len(current)+len(hand))
		}
		for i := range current {
			if !jsonEqual(t, merged[i], mustMarshal(t, current[i])) {
				t.Fatalf("iter %d: plugin rule %d = %s", iter, i, merged[i])
			}
		}
		for i := range hand {
			if string(merged[len(current)+i]) != string(hand[i]) {
				t.Fatalf("iter %d: hand rule %d = %s want %s", iter, i, merged[len(current)+i], hand[i])
			}
		}
	}
}

func TestGuardPlanRejectsMalformedHostList(t *testing.T) {
	app := guardApp(t)
	resp := callManagement(t, app, http.MethodPost, routeKeysGuardPlan, nil, `{"host":{"guard_routes":true,"moderation":true},"callers":[1,"x"]}`)
	if resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("non-object rules must be refused, got %d %s", resp.StatusCode, resp.Body)
	}
}

// 10c.5: a host that does not know moderation is never written.
func TestGuardPlanSkipsWhenHostLacksModeration(t *testing.T) {
	app := guardApp(t)
	setGuard(t, app, guardKeyA, "trusted", "")
	for _, host := range []map[string]any{
		{"guard_routes": false, "moderation": false},
		{"guard_routes": true, "moderation": false},
	} {
		p := plan(t, app, map[string]any{"host": host, "callers": nil})
		if p.Action != "skip" || p.Warning == "" || len(p.Callers) != 0 {
			t.Fatalf("host %v: %+v", host, p)
		}
	}
	if row := keyRowByScope(t, app, billing.CallerScope(guardKeyA)); row["guard_sync"] != "pending" {
		t.Fatalf("a skipped sync must stay pending: %v", row["guard_sync"])
	}
	_, status := mgmt(t, app, http.MethodGet, routeKeysGuardStatus, nil)
	if status["warning"] == "" || status["warning"] == nil {
		t.Fatalf("status must surface the skip warning: %v", status)
	}
}

// 10c.4: failure keeps the panel at 未同步 with the reason; success with a stale
// revision does not clear it; success with the current revision does.
func TestGuardResultTracksSyncState(t *testing.T) {
	app := guardApp(t)
	setGuard(t, app, guardKeyA, "trusted", "light")
	p := plan(t, app, supportedHost(nil))
	if code, _ := mgmt(t, app, http.MethodPost, routeKeysGuardResult, map[string]any{"revision": p.Revision, "ok": false, "error": "invalid_config: moderation.trust_policy.callers[0].source: unknown key"}); code != http.StatusOK {
		t.Fatal(code)
	}
	scope := billing.CallerScope(guardKeyA)
	if row := keyRowByScope(t, app, scope); row["guard_sync"] != "pending" {
		t.Fatalf("after failure: %v", row["guard_sync"])
	}
	_, st := mgmt(t, app, http.MethodGet, routeKeysGuardStatus, nil)
	if !strings.Contains(fmt.Sprint(st["last_error"]), "unknown key") || st["pending"] != float64(1) || st["failures"] != float64(1) {
		t.Fatalf("status: %v", st)
	}
	// The operator changes the tier while the write is in flight: stale revision.
	setGuard(t, app, guardKeyA, "normal", "light")
	mgmt(t, app, http.MethodPost, routeKeysGuardResult, map[string]any{"revision": p.Revision, "ok": true})
	if row := keyRowByScope(t, app, scope); row["guard_sync"] != "pending" {
		t.Fatalf("stale success must not clear pending: %v", row["guard_sync"])
	}
	p2 := plan(t, app, supportedHost(nil))
	mgmt(t, app, http.MethodPost, routeKeysGuardResult, map[string]any{"revision": p2.Revision, "ok": true})
	if row := keyRowByScope(t, app, scope); row["guard_sync"] != "synced" {
		t.Fatalf("after success: %v", row["guard_sync"])
	}
	_, st = mgmt(t, app, http.MethodGet, routeKeysGuardStatus, nil)
	if st["pending"] != float64(0) || (st["last_error"] != nil && st["last_error"] != "") {
		t.Fatalf("status after success: %v", st)
	}
	// Clearing the settings needs a sync too (the rule must leave the host).
	setGuard(t, app, guardKeyA, "", "")
	if row := keyRowByScope(t, app, scope); row["guard_sync"] != "pending" {
		t.Fatalf("clearing must be pending until synced: %v", row["guard_sync"])
	}
	if p3 := plan(t, app, supportedHost(p2.Callers)); p3.Action != "write" || len(p3.Callers) != 0 {
		t.Fatalf("clear plan: %+v", p3)
	}
}

func TestGuardRulesSkipDeletedButKeepDisabledKeys(t *testing.T) {
	app := guardApp(t)
	setGuard(t, app, guardKeyA, "trusted", "")
	setGuard(t, app, guardKeyB, "probation", "")
	if code, out := mgmt(t, app, http.MethodPost, routeKeysDisabled, map[string]any{"scopes": []string{billing.CallerScope(guardKeyB)}, "disabled": true, "keys": []string{guardKeyB}}); code != http.StatusOK {
		t.Fatalf("disable: %d %v", code, out)
	}
	// The page removed B (disabled) and A (deleted by an operator) from CPA.
	if _, err := app.store.SyncKeys([]string{guardKeyC}, false); err != nil {
		t.Fatal(err)
	}
	p := plan(t, app, supportedHost(nil))
	if len(p.Callers) != 1 || rule(t, p.Callers[0])["match"].(map[string]any)["scope"] != billing.CallerScope(guardKeyB) {
		t.Fatalf("callers: %s", p.Callers)
	}
}

// 10c.2 / 10c.5: disabling stores the plaintext in the plugin's own state so the page
// can remove the key from CPA; enabling hands it back; a sync that sees the key in CPA
// again forgets it. Billing state survives and nothing leaks.
func TestDisabledKeyPlaintextRoundTrip(t *testing.T) {
	app, statePath := newAppWithPriceAndState(t, true)
	if _, err := app.store.SyncKeys([]string{guardKeyA, guardKeyB}, false); err != nil {
		t.Fatal(err)
	}
	scope := billing.CallerScope(guardKeyA)
	billOneRequest(t, app, guardKeyA, 1000)
	before := keyRowByScope(t, app, scope)

	if code, _ := mgmt(t, app, http.MethodPost, routeKeysDisabled, map[string]any{"scopes": []string{scope}, "disabled": true, "keys": []string{guardKeyB}}); code != http.StatusBadRequest {
		t.Fatalf("a plaintext that does not hash to the scope must be refused, got %d", code)
	}
	if code, out := mgmt(t, app, http.MethodPost, routeKeysDisabled, map[string]any{"scopes": []string{scope}, "disabled": true, "keys": []string{guardKeyA}, "groups": map[string][]string{scope: {"main", "side"}}}); code != http.StatusOK {
		t.Fatalf("disable: %d %v", code, out)
	}
	// The page then deletes it from CPA; the next key sync no longer lists it.
	if _, err := app.store.SyncKeys([]string{guardKeyB}, false); err != nil {
		t.Fatal(err)
	}
	_, keysView := mgmt(t, app, http.MethodGet, routeKeys, nil)
	logs, _ := app.store.PluginLogsPage(billing.PluginLogQuery{Limit: 500})
	for name, blob := range map[string][]byte{"keys view": mustMarshal(t, keysView), "plugin logs": mustMarshal(t, logs)} {
		if strings.Contains(string(blob), guardKeyA) {
			t.Fatalf("%s contains the plaintext key", name)
		}
	}

	// Restart: the plaintext survives in the plugin's state file.
	app.Shutdown()
	app2 := newTestApp(t)
	t.Cleanup(app2.Shutdown)
	raw, err := app2.HandleMethod(MethodPluginRegister, mustMarshal(t, LifecycleRequest{ConfigYAML: []byte("enabled: true\nstate_file: \"" + statePath + "\"\n")}))
	if err != nil {
		t.Fatal(err)
	}
	decodeResult(t, raw, nil)

	code, out := mgmt(t, app2, http.MethodPost, routeKeysDisabled, map[string]any{"scopes": []string{scope}, "disabled": false})
	if code != http.StatusOK {
		t.Fatalf("enable: %d %v", code, out)
	}
	restore, _ := out["restore"].([]any)
	if len(restore) != 1 || restore[0].(map[string]any)["key"] != guardKeyA || restore[0].(map[string]any)["scope"] != scope ||
		fmt.Sprint(restore[0].(map[string]any)["groups"]) != "[main side]" {
		t.Fatalf("restore payload: %v", out)
	}
	// The page writes it back into CPA api-keys and syncs.
	if _, err := app2.store.SyncKeys([]string{guardKeyA, guardKeyB}, false); err != nil {
		t.Fatal(err)
	}
	after := keyRowByScope(t, app2, scope)
	if after["disabled"] != false || after["in_config"] != true {
		t.Fatalf("not restored: %v", after)
	}
	for _, field := range []string{"plan_id", "concurrency_limit", "route_bindings", "created_at"} {
		if fmt.Sprint(after[field]) != fmt.Sprint(before[field]) {
			t.Errorf("%s changed across disable/enable: %v -> %v", field, before[field], after[field])
		}
	}
	if entries := requestEventEntries(t, app2); len(entries) == 0 {
		t.Fatal("usage history lost across disable/enable")
	}
	// Once back in CPA the plugin forgets the plaintext.
	_, out = mgmt(t, app2, http.MethodPost, routeKeysDisabled, map[string]any{"scopes": []string{scope}, "disabled": false})
	if r, _ := out["restore"].([]any); len(r) != 0 {
		t.Fatalf("plaintext kept after restore: %v", out)
	}
}

func TestDisableWithoutPlaintextStillWorksButCannotRestore(t *testing.T) {
	app := guardApp(t)
	scope := billing.CallerScope(guardKeyC)
	if code, _ := mgmt(t, app, http.MethodPost, routeKeysDisabled, map[string]any{"scopes": []string{scope}, "disabled": true}); code != http.StatusOK {
		t.Fatal(code)
	}
	_, out := mgmt(t, app, http.MethodPost, routeKeysDisabled, map[string]any{"scopes": []string{scope}, "disabled": false})
	if r, _ := out["restore"].([]any); len(r) != 0 {
		t.Fatalf("nothing was saved, nothing to restore: %v", out)
	}
}
