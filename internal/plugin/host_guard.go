package plugin

import (
	"bytes"
	"encoding/json"
	"net/http"
	"reflect"
	"sync"
	"time"

	"cpa-key-billing/internal/billing"
	"cpa-key-billing/internal/messages"
)

// Per-key moderation trust settings live in this plugin's state and are synced into
// CLIProxyAPI's moderation.trust_policy.callers. As with credential groups, the page
// performs the host write through the management API (the plugin cannot reach it):
//
//  1. the page probes the host (GET /v8/management/guard/status, then
//     GET /v8/management/config/moderation) and reads the current callers list with its ETag;
//  2. POST /keys/guard/plan merges: the plugin's whole block (rules marked
//     source: key-billing, one exact-scope rule per key) goes first, every other rule
//     is kept verbatim in its original order;
//  3. the page PUTs the list with If-Match; CLIProxyAPI validates the whole
//     configuration and writes it atomically, so a rejected write leaves the previous
//     version in place;
//  4. POST /keys/guard/result reports the outcome; keys stay "pending" (未同步) until a
//     success for the current revision, and the page retries.

const (
	routeKeysGuard       = "/keys/guard"
	routeKeysGuardPlan   = "/keys/guard/plan"
	routeKeysGuardResult = "/keys/guard/result"
	routeKeysGuardStatus = "/keys/guard/status"

	guardSource = "key-billing"
	// Skip warnings are constants so that plugin logs translate through the message catalog.
	guardWarnNoGuard      = "This CLIProxyAPI version does not support moderation; key trust settings were not synced and its configuration was not changed"
	guardWarnNoModeration = "CLIProxyAPI has no moderation section; key trust settings were not synced and its configuration was not changed"
	maxGuardErrorLength   = 500
	maxHostCallerRules    = 10000
)

type callerMatch struct {
	Scope string `json:"scope"`
}

// callerRule is the shape of a plugin-owned rule in moderation.trust_policy.callers.
type callerRule struct {
	Match   callerMatch `json:"match"`
	Tier    string      `json:"tier,omitempty"`
	Profile string      `json:"profile,omitempty"`
	Source  string      `json:"source"`
}

type guardSyncStatus struct {
	mu          sync.Mutex
	lastError   string
	lastAttempt time.Time
	failures    int
	warning     string
	// hostMu serializes the host.policy.sync_block calls, which read and mark under it.
	hostMu sync.Mutex
}

func guardCallerRules(rules []billing.GuardRule) []callerRule {
	out := make([]callerRule, 0, len(rules))
	for _, r := range rules {
		out = append(out, callerRule{Match: callerMatch{Scope: r.Scope}, Tier: r.Tier, Profile: r.Profile, Source: guardSource})
	}
	return out
}

// mergeGuardCallers returns current (the plugin block) followed by every host rule not
// marked source: key-billing, byte-for-byte and in order. Non-object entries are refused
// rather than guessed at.
func mergeGuardCallers(host []json.RawMessage, current []callerRule) ([]json.RawMessage, error) {
	merged := make([]json.RawMessage, 0, len(current)+len(host))
	for _, r := range current {
		raw, err := json.Marshal(r)
		if err != nil {
			return nil, err
		}
		merged = append(merged, raw)
	}
	for i, raw := range host {
		var probe map[string]any
		if err := json.Unmarshal(raw, &probe); err != nil || probe == nil {
			return nil, messages.Errorf("Host caller rule %d is not an object", i)
		}
		if source, _ := probe["source"].(string); source == guardSource {
			continue
		}
		merged = append(merged, append(json.RawMessage(nil), bytes.TrimSpace(raw)...))
	}
	return merged, nil
}

func sameRules(a, b []json.RawMessage) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		var x, y any
		if json.Unmarshal(a[i], &x) != nil || json.Unmarshal(b[i], &y) != nil || !reflect.DeepEqual(x, y) {
			return false
		}
	}
	return true
}

func (a *App) setKeyGuard(req ManagementRequest) ManagementResponse {
	var body struct {
		Scopes  []string `json:"scopes"`
		Tier    string   `json:"tier"`
		Profile string   `json:"profile"`
	}
	if err := decodeStrict(req.Body, &body); err != nil {
		return errorResponse(err)
	}
	if err := a.store.SetKeyGuard(body.Scopes, body.Tier, body.Profile); err != nil {
		return errorResponse(err)
	}
	a.store.AddPluginLog(billing.PluginLogInfo, "Administrator set moderation trust settings for %d API key(s)", len(body.Scopes))
	a.syncGuardViaHost()
	return JSONResponse(http.StatusOK, struct{}{})
}

func (a *App) planGuardSync(req ManagementRequest) ManagementResponse {
	var body struct {
		Host struct {
			GuardRoutes bool `json:"guard_routes"`
			Moderation  bool `json:"moderation"`
		} `json:"host"`
		Callers []json.RawMessage `json:"callers"`
	}
	if err := decodeStrict(req.Body, &body); err != nil {
		return errorResponse(err)
	}
	if len(body.Callers) > maxHostCallerRules {
		return JSONError(http.StatusBadRequest, "invalid", "Too many host caller rules")
	}
	rules, revision := a.store.GuardRules()
	skip := func(warning string) ManagementResponse {
		a.guardSync.mu.Lock()
		repeated := a.guardSync.warning == warning
		a.guardSync.warning, a.guardSync.lastAttempt = warning, a.store.Now()
		a.guardSync.mu.Unlock()
		if !repeated { // the page retries; log a skip once, not on every attempt
			if warning == guardWarnNoGuard {
				a.store.AddPluginLog(billing.PluginLogError, guardWarnNoGuard)
			} else {
				a.store.AddPluginLog(billing.PluginLogError, guardWarnNoModeration)
			}
		}
		return JSONResponse(http.StatusOK, map[string]any{"action": "skip", "warning": warning, "callers": []json.RawMessage{}, "revision": revision})
	}
	switch {
	case !body.Host.GuardRoutes:
		return skip(guardWarnNoGuard)
	case !body.Host.Moderation:
		return skip(guardWarnNoModeration)
	}
	if outcome := a.syncGuardViaHost(); outcome != guardHostNotApplicable {
		// The plugin writes its block itself; the page has nothing to PUT or report. This call is also
		// the retry of a failed sync: the page plans again while keys are pending. A failure comes back
		// as action "retry" so the page backs off on its existing schedule (the failure is already
		// recorded here, so the page must not report it again).
		a.guardSync.mu.Lock()
		a.guardSync.warning = ""
		lastError := a.guardSync.lastError
		a.guardSync.mu.Unlock()
		_, current := a.store.GuardRules()
		result := map[string]any{"action": "skip", "warning": "", "callers": []json.RawMessage{}, "revision": current}
		if outcome == guardHostFailed {
			result["action"], result["error"] = "retry", lastError
		}
		return JSONResponse(http.StatusOK, result)
	}
	merged, err := mergeGuardCallers(body.Callers, guardCallerRules(rules))
	if err != nil {
		return jsonMessageError(http.StatusBadRequest, "invalid", messages.FromError(err))
	}
	action := "write"
	if sameRules(merged, body.Callers) {
		action = "noop"
	}
	a.guardSync.mu.Lock()
	a.guardSync.warning = ""
	a.guardSync.mu.Unlock()
	return JSONResponse(http.StatusOK, map[string]any{"action": action, "callers": merged, "revision": revision})
}

func (a *App) recordGuardSync(req ManagementRequest) ManagementResponse {
	var body struct {
		Revision string `json:"revision"`
		OK       bool   `json:"ok"`
		Error    string `json:"error"`
	}
	if err := decodeStrict(req.Body, &body); err != nil {
		return errorResponse(err)
	}
	if !body.OK {
		a.noteGuardFailure(body.Error)
		return JSONResponse(http.StatusOK, map[string]any{"synced": false})
	}
	now := a.store.Now()
	a.guardSync.mu.Lock()
	defer a.guardSync.mu.Unlock()
	a.guardSync.lastAttempt = now
	matched, err := a.store.MarkGuardSynced(body.Revision)
	if err != nil {
		return errorResponse(err)
	}
	if matched {
		a.guardSync.lastError, a.guardSync.failures = "", 0
	}
	return JSONResponse(http.StatusOK, map[string]any{"synced": matched, "stale": !matched})
}

func (a *App) guardSyncState(_ ManagementRequest) ManagementResponse {
	_, revision := a.store.GuardRules()
	a.guardSync.mu.Lock()
	defer a.guardSync.mu.Unlock()
	return JSONResponse(http.StatusOK, map[string]any{
		"pending": a.store.GuardPending(), "revision": revision, "last_error": a.guardSync.lastError,
		"last_attempt": a.guardSync.lastAttempt, "failures": a.guardSync.failures, "warning": a.guardSync.warning,
	})
}
