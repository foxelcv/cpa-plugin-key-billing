package plugin

import (
	"encoding/json"
	"errors"
	"net/http"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"cpa-key-billing/internal/billing"
)

// policyHost scripts the host side of host.policy.sync_block: it records every call and
// answers from reply (an applied result when reply is nil).
type policyHost struct {
	mu    sync.Mutex
	calls []policySyncRequest
	reply func(n int) (json.RawMessage, error)
	onHit func() // runs inside the callback, before the answer
}

type policySyncRequest struct {
	Table string            `json:"table"`
	Rules []json.RawMessage `json:"rules"`
}

func (h *policyHost) caller(method string, payload any) (json.RawMessage, error) {
	if method != "host.policy.sync_block" {
		return nil, errors.New("unexpected host call " + method)
	}
	raw, err := json.Marshal(payload)
	if err != nil {
		return nil, err
	}
	var req policySyncRequest
	if err := json.Unmarshal(raw, &req); err != nil {
		return nil, err
	}
	h.mu.Lock()
	h.calls = append(h.calls, req)
	n := len(h.calls)
	h.mu.Unlock()
	if h.onHit != nil {
		h.onHit()
	}
	if h.reply != nil {
		return h.reply(n)
	}
	return json.RawMessage(`{"applied":true,"revision":"abc","replaced":0,"written":1}`), nil
}

func (h *policyHost) callCount() int {
	h.mu.Lock()
	defer h.mu.Unlock()
	return len(h.calls)
}

// guardSyncApp is guardApp with the state path written the way YAML reads it on every platform.
func guardSyncApp(t *testing.T, capability bool, host *policyHost) *App {
	t.Helper()
	return guardSyncAppWith(t, capability, host, guardSyncYAML(t))
}

func guardSyncYAML(t *testing.T) []byte {
	t.Helper()
	return []byte("enabled: true\nstate_file: \"" + filepath.ToSlash(filepath.Join(t.TempDir(), "state.db")) + "\"\n")
}

func guardSyncAppWith(t *testing.T, capability bool, host *policyHost, configYAML []byte) *App {
	t.Helper()
	app := newTestApp(t)
	t.Cleanup(app.Shutdown)
	if _, err := app.HandleMethod(MethodPluginRegister, mustMarshal(t, LifecycleRequest{
		ConfigYAML:      configYAML,
		PolicySyncBlock: capability,
	})); err != nil {
		t.Fatalf("plugin.register: %v", err)
	}
	if host != nil {
		app.SetHostCaller(host.caller)
	}
	if _, err := app.store.SyncKeys([]string{guardKeyA, guardKeyB, guardKeyC}, false); err != nil {
		t.Fatal(err)
	}
	return app
}

func guardSyncInfo(t *testing.T, app *App) map[string]any {
	t.Helper()
	_, out := mgmt(t, app, http.MethodGet, routeKeysGuardStatus, nil)
	return out
}

func TestSetKeyGuardSyncsBlockThroughHostCallback(t *testing.T) {
	host := &policyHost{}
	app := guardSyncApp(t, true, host)
	setGuard(t, app, guardKeyA, "trusted", "strict")
	if host.callCount() != 1 {
		t.Fatalf("sync_block calls = %d, want exactly 1", host.callCount())
	}
	call := host.calls[0]
	if call.Table != "moderation.trust_policy.callers" || len(call.Rules) != 1 {
		t.Fatalf("call = %+v", call)
	}
	var rule map[string]any
	if err := json.Unmarshal(call.Rules[0], &rule); err != nil {
		t.Fatal(err)
	}
	want := map[string]any{"match": map[string]any{"scope": billing.CallerScope(guardKeyA)}, "tier": "trusted", "profile": "strict", "source": "key-billing"}
	if !jsonEqual(t, mustJSONRaw(t, rule), mustJSONRaw(t, want)) {
		t.Fatalf("rule = %v, want %v", rule, want)
	}
	if got := keyRowByScope(t, app, billing.CallerScope(guardKeyA))["guard_sync"]; got != "synced" {
		t.Fatalf("guard_sync = %v, want synced", got)
	}
	if st := guardSyncInfo(t, app); st["last_error"] != "" || st["pending"] != float64(0) {
		t.Fatalf("status = %v", st)
	}
}

func TestSetKeyGuardRejectedBlockStaysPendingWithError(t *testing.T) {
	for _, code := range []string{"conflict", "validation_failed", "moderation_missing", "source_not_owned"} {
		host := &policyHost{reply: func(int) (json.RawMessage, error) {
			return json.RawMessage(`{"applied":false,"error_code":"` + code + `","message":"host said no"}`), nil
		}}
		app := guardSyncApp(t, true, host)
		setGuard(t, app, guardKeyA, "trusted", "")
		if got := keyRowByScope(t, app, billing.CallerScope(guardKeyA))["guard_sync"]; got != "pending" {
			t.Fatalf("%s: guard_sync = %v, want pending", code, got)
		}
		st := guardSyncInfo(t, app)
		if msg, _ := st["last_error"].(string); !strings.Contains(msg, code) {
			t.Fatalf("%s: last_error = %q", code, msg)
		}
		if st["failures"] != float64(1) {
			t.Fatalf("%s: failures = %v", code, st["failures"])
		}
	}
}

func TestSetKeyGuardHostCallbackErrorStaysPending(t *testing.T) {
	host := &policyHost{reply: func(int) (json.RawMessage, error) { return nil, errors.New("host down") }}
	app := guardSyncApp(t, true, host)
	setGuard(t, app, guardKeyA, "trusted", "")
	if got := keyRowByScope(t, app, billing.CallerScope(guardKeyA))["guard_sync"]; got != "pending" {
		t.Fatalf("guard_sync = %v, want pending", got)
	}
	if msg, _ := guardSyncInfo(t, app)["last_error"].(string); !strings.Contains(msg, "host down") {
		t.Fatalf("last_error = %q", msg)
	}
}

func TestSetKeyGuardWithoutCapabilityMakesNoCallback(t *testing.T) {
	host := &policyHost{}
	app := guardSyncApp(t, false, host)
	setGuard(t, app, guardKeyA, "trusted", "")
	if host.callCount() != 0 {
		t.Fatalf("sync_block calls = %d, want 0 on a host without the capability", host.callCount())
	}
	if got := keyRowByScope(t, app, billing.CallerScope(guardKeyA))["guard_sync"]; got != "pending" {
		t.Fatalf("guard_sync = %v, want pending (page sync pending)", got)
	}
	// The page path still works.
	p := plan(t, app, supportedHost([]any{}))
	if p.Action != "write" || len(p.Callers) != 1 {
		t.Fatalf("plan = %+v, want the page path to write the block", p)
	}
}

func TestPolicySyncCapabilityFollowsEveryReconfigure(t *testing.T) {
	host := &policyHost{}
	cfg := guardSyncYAML(t)
	app := guardSyncAppWith(t, true, host, cfg)
	if _, err := app.HandleMethod(MethodPluginReconfigure, mustMarshal(t, LifecycleRequest{ConfigYAML: cfg})); err != nil {
		t.Fatalf("plugin.reconfigure: %v", err)
	}
	setGuard(t, app, guardKeyA, "trusted", "")
	if host.callCount() != 0 {
		t.Fatalf("a reconfigure without the capability must clear it, calls = %d", host.callCount())
	}
}

func TestRegistrationDeclaresPolicySource(t *testing.T) {
	cfg := guardSyncYAML(t)
	app := guardSyncAppWith(t, true, nil, cfg)
	raw, err := app.HandleMethod(MethodPluginRegister, mustMarshal(t, LifecycleRequest{ConfigYAML: cfg}))
	if err != nil {
		t.Fatal(err)
	}
	var registration map[string]any
	decodeResult(t, raw, &registration)
	if registration["policy_source"] != "key-billing" {
		t.Fatalf("policy_source = %v, want key-billing", registration["policy_source"])
	}
}

func TestGuardSyncNeverMarksARevisionItDidNotWrite(t *testing.T) {
	var app *App
	host := &policyHost{}
	host.onHit = func() { // the administrator edits key B while the host call for key A is in flight
		host.onHit = nil
		if err := app.store.SetKeyGuard([]string{billing.CallerScope(guardKeyB)}, "trusted", ""); err != nil {
			t.Error(err)
		}
	}
	app = guardSyncApp(t, true, host)
	setGuard(t, app, guardKeyA, "trusted", "")
	if got := keyRowByScope(t, app, billing.CallerScope(guardKeyA))["guard_sync"]; got != "pending" {
		t.Fatalf("A guard_sync = %v: the written revision no longer matches, nothing may be marked synced", got)
	}
	if got := keyRowByScope(t, app, billing.CallerScope(guardKeyB))["guard_sync"]; got != "pending" {
		t.Fatalf("B guard_sync = %v, want pending", got)
	}
}

func TestDeleteKeyWithRuleRewritesBlockWithoutIt(t *testing.T) {
	host := &policyHost{}
	app := guardSyncApp(t, true, host)
	setGuard(t, app, guardKeyA, "trusted", "")
	if code, out := mgmt(t, app, http.MethodPost, routeKeysDelete, map[string]any{"scopes": []string{billing.CallerScope(guardKeyA)}}); code != http.StatusOK {
		t.Fatalf("delete: %d %v", code, out)
	}
	if host.callCount() != 2 {
		t.Fatalf("sync_block calls = %d, want 2 (set, delete)", host.callCount())
	}
	last := host.calls[1]
	if last.Rules == nil || len(last.Rules) != 0 {
		t.Fatalf("delete must send an empty (non-null) rules list, got %v", last.Rules)
	}
}

func TestGuardPlanWithCapabilityRetriesThroughTheCallbackAndSkipsThePagePut(t *testing.T) {
	failing := true
	host := &policyHost{reply: func(int) (json.RawMessage, error) {
		if failing {
			return json.RawMessage(`{"applied":false,"error_code":"conflict","message":"busy"}`), nil
		}
		return json.RawMessage(`{"applied":true,"revision":"r","replaced":0,"written":1}`), nil
	}}
	app := guardSyncApp(t, true, host)
	setGuard(t, app, guardKeyA, "trusted", "")
	failing = false
	p := plan(t, app, supportedHost([]any{}))
	if p.Action == "write" || p.Action == "noop" {
		t.Fatalf("plan action = %q: the page must not PUT or report when the plugin syncs itself", p.Action)
	}
	if host.callCount() != 2 {
		t.Fatalf("sync_block calls = %d, want 2 (set failed, plan retried)", host.callCount())
	}
	if got := keyRowByScope(t, app, billing.CallerScope(guardKeyA))["guard_sync"]; got != "synced" {
		t.Fatalf("guard_sync = %v, want synced after the retry", got)
	}
}

func TestGuardPlanWithCapabilityStillSkipsHostsWithoutModeration(t *testing.T) {
	host := &policyHost{}
	app := guardSyncApp(t, true, host)
	setGuard(t, app, guardKeyA, "trusted", "")
	before := host.callCount()
	p := plan(t, app, map[string]any{"host": map[string]any{"guard_routes": true, "moderation": false}, "callers": nil})
	if p.Action != "skip" || p.Warning == "" {
		t.Fatalf("plan = %+v, want the usual skip warning", p)
	}
	if host.callCount() != before {
		t.Fatal("no callback may be made for a host without moderation")
	}
}

func TestGuardPlanWithCapabilityReportsCallbackFailureAsRetryNotSkip(t *testing.T) {
	host := &policyHost{reply: func(int) (json.RawMessage, error) {
		return json.RawMessage(`{"applied":false,"error_code":"conflict","message":"busy"}`), nil
	}}
	app := guardSyncApp(t, true, host)
	setGuard(t, app, guardKeyA, "trusted", "") // fails once: failures == 1
	resp := callManagement(t, app, http.MethodPost, routeKeysGuardPlan, nil, supportedHost([]any{}))
	var out map[string]any
	if err := json.Unmarshal(resp.Body, &out); err != nil {
		t.Fatal(err)
	}
	if out["action"] != "retry" {
		t.Fatalf("action = %v, want retry: a failed callback must not look like a skip", out["action"])
	}
	if msg, _ := out["error"].(string); !strings.Contains(msg, "conflict") {
		t.Fatalf("error = %q, want the host error", msg)
	}
	if got := keyRowByScope(t, app, billing.CallerScope(guardKeyA))["guard_sync"]; got != "pending" {
		t.Fatalf("guard_sync = %v, want pending", got)
	}
	// The plan's own callback attempt counted once; the page must not report it again.
	if st := guardSyncInfo(t, app); st["failures"] != float64(2) {
		t.Fatalf("failures = %v, want 2 (set + plan, one per attempt)", st["failures"])
	}
}
