package plugin

import (
	"net/http"
	"strings"
	"sync"

	"cpa-key-billing/internal/billing"
)

// Disabling a key has two halves. The plugin's own flag refuses it before routing
// (POST /keys/disabled); the page also flips CLIProxyAPI's access.disabled-api-keys
// through the v8 management API, so the key is refused at authentication, before
// moderation, while staying configured with its credential groups. The page holds
// the plaintext (it already lists CLIProxyAPI's api-keys); the plugin never does.
// POST /keys/disabled/host records how CLIProxyAPI took that write.

const (
	routeKeysDisabledHost = "/keys/disabled/host"

	// Constant so that the plugin log translates through the message catalog.
	disabledWarnHostTooOld = "This CLIProxyAPI version cannot disable API keys in place; disabled keys are refused by this plugin only and its configuration was not changed"
)

type disabledHostStatus struct {
	mu      sync.Mutex
	warned  bool
	lastErr string
}

func (a *App) recordDisabledHost(req ManagementRequest) ManagementResponse {
	var body struct {
		Scopes      []string `json:"scopes"`
		Disabled    bool     `json:"disabled"`
		OK          bool     `json:"ok"`
		Unsupported bool     `json:"unsupported"`
		Error       string   `json:"error"`
	}
	if err := decodeStrict(req.Body, &body); err != nil {
		return errorResponse(err)
	}
	a.disabledHost.mu.Lock()
	defer a.disabledHost.mu.Unlock()
	switch {
	case body.OK:
		a.disabledHost.warned, a.disabledHost.lastErr = false, ""
		return JSONResponse(http.StatusOK, struct{}{})
	case body.Unsupported:
		if !a.disabledHost.warned {
			a.disabledHost.warned = true
			a.store.AddPluginLog(billing.PluginLogError, disabledWarnHostTooOld)
		}
		return JSONResponse(http.StatusOK, map[string]any{"warning": disabledWarnHostTooOld})
	}
	msg := strings.TrimSpace(body.Error)
	if msg == "" {
		msg = "unknown error"
	}
	if r := []rune(msg); len(r) > maxGuardErrorLength {
		msg = string(r[:maxGuardErrorLength])
	}
	if msg != a.disabledHost.lastErr {
		a.disabledHost.lastErr = msg
		if body.Disabled {
			a.store.AddPluginLog(billing.PluginLogError, "Failed to disable %d API key(s) in CLIProxyAPI: %s", len(body.Scopes), msg)
		} else {
			a.store.AddPluginLog(billing.PluginLogError, "Failed to enable %d API key(s) in CLIProxyAPI: %s", len(body.Scopes), msg)
		}
	}
	return JSONResponse(http.StatusOK, struct{}{})
}
