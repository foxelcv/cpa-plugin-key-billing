package plugin

import (
	"encoding/json"
	"fmt"
	"strings"

	"cpa-key-billing/internal/billing"
)

// When CLIProxyAPI advertises policy_sync_block in plugin.register / plugin.reconfigure, the plugin
// writes its own block of moderation.trust_policy.callers itself through host.policy.sync_block,
// synchronously inside the management request that changed the rules (or inside the page's plan
// request while keys are still pending, which is the retry). The host replaces exactly the rules
// marked with the source this plugin declares in its plugin.register result and keeps every other
// rule verbatim. Hosts without the capability keep the page-driven sync in host_guard.go.
//
// The request and response types mirror CLIProxyAPI's sdk/pluginapi/policy_sync.go
// (HostPolicySyncBlockRequest / HostPolicySyncBlockResponse); the plugin does not import that module.
const (
	hostPolicySyncBlock = "host.policy.sync_block"
	guardPolicyTable    = "moderation.trust_policy.callers"
)

type hostPolicySyncRequest struct {
	Table string       `json:"table"`
	Rules []callerRule `json:"rules"`
}

type hostPolicySyncResponse struct {
	Applied   bool   `json:"applied"`
	Revision  string `json:"revision,omitempty"`
	Replaced  int    `json:"replaced"`
	Written   int    `json:"written"`
	ErrorCode string `json:"error_code,omitempty"`
	Message   string `json:"message,omitempty"`
}

// syncGuardViaHost writes the plugin's rule block through the host callback and marks the written
// revision synced. It reports whether the plugin handled the sync, so the caller knows the page
// path is not needed; a failed attempt is handled too: the keys stay pending with last_error.
func (a *App) syncGuardViaHost() bool {
	if !a.policySyncBlock.Load() || a.hostCaller == nil {
		return false
	}
	// One sync at a time, reading the rules inside the lock: a later request never loses to an
	// earlier one that read older rules.
	a.guardSync.hostMu.Lock()
	defer a.guardSync.hostMu.Unlock()
	if a.store.GuardPending() == 0 {
		return true
	}
	rules, revision := a.store.GuardRules()
	if err := a.callPolicySyncBlock(rules); err != nil {
		a.noteGuardFailure(err.Error())
		return true
	}
	matched, err := a.store.MarkGuardSynced(revision)
	if err != nil {
		a.noteGuardFailure(err.Error())
		return true
	}
	a.guardSync.mu.Lock()
	a.guardSync.lastAttempt = a.store.Now()
	if matched {
		a.guardSync.lastError, a.guardSync.failures = "", 0
	}
	a.guardSync.mu.Unlock()
	return true
}

func (a *App) callPolicySyncBlock(rules []billing.GuardRule) error {
	raw, err := a.hostCaller(hostPolicySyncBlock, hostPolicySyncRequest{Table: guardPolicyTable, Rules: guardCallerRules(rules)})
	if err != nil {
		return err
	}
	var response hostPolicySyncResponse
	if err := json.Unmarshal(raw, &response); err != nil {
		return fmt.Errorf("Parse host policy sync response: %w", err)
	}
	if !response.Applied {
		return fmt.Errorf("%s: %s", response.ErrorCode, response.Message)
	}
	return nil
}

// noteGuardFailure keeps the keys pending and records why, logging a repeated message once.
func (a *App) noteGuardFailure(msg string) {
	msg = strings.TrimSpace(msg)
	if msg == "" {
		msg = "unknown error"
	}
	if r := []rune(msg); len(r) > maxGuardErrorLength {
		msg = string(r[:maxGuardErrorLength])
	}
	a.guardSync.mu.Lock()
	repeated := a.guardSync.lastError == msg
	a.guardSync.lastError = msg
	a.guardSync.lastAttempt = a.store.Now()
	a.guardSync.failures++
	a.guardSync.mu.Unlock()
	if !repeated {
		a.store.AddPluginLog(billing.PluginLogError, "Moderation trust settings sync to CLIProxyAPI failed: %s", msg)
	}
}
