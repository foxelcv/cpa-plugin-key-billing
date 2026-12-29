package plugin

import (
	"cmp"
	"net/http"
	"slices"
	"strings"
	"time"

	"cpa-key-billing/internal/billing"
	"cpa-key-billing/internal/messages"
)

type accountIdentity struct {
	Preview string `json:"preview,omitempty"`
	Label   string `json:"label,omitempty"`
}

type accountConcurrency struct {
	Limit   int `json:"limit"`
	Current int `json:"current"`
}

type accountProfileResponse struct {
	Tracked              bool            `json:"tracked"`
	Identity             accountIdentity `json:"identity"`
	CanResetAuthQuota    bool            `json:"can_reset_auth_quota"`
	CanUseUnpricedModels bool            `json:"can_use_unpriced_models"`
	VisitorHistory       string          `json:"visitor_history,omitempty"`
	CreatedAt            time.Time       `json:"created_at,omitzero"`
	ShowAuthEstimates    bool            `json:"show_auth_estimates,omitempty"`
}

// CredentialsRestricted tells a key without usable credentials from one that may use all of them.
type accountRoutingResponse struct {
	Models                []string                 `json:"models"`
	DeniedModels          []string                 `json:"denied_models"`
	CredentialsRestricted bool                     `json:"credentials_restricted"`
	Credentials           []accountRouteCredential `json:"credentials"`
	Warnings              []string                 `json:"warnings"`
	WarningMessages       []messages.Message       `json:"warning_messages,omitempty"`
}

type accountRouteCredential struct {
	Source       string `json:"source"`
	Provider     string `json:"provider"`
	ProviderName string `json:"provider_name"`
	Name         string `json:"name"`
	Status       string `json:"status"`
}

func (a *App) accountProfile(access viewAccess) ManagementResponse {
	response := accountProfileResponse{Tracked: access.Tracked}
	if access.Tracked {
		cfg := a.store.Config()
		response.Identity = accountIdentity{Preview: access.Key.Preview, Label: access.Key.Label}
		response.CanResetAuthQuota = cfg.AllowAPIKeyQuotaReset
		response.CanUseUnpricedModels = cfg.AllowUnpricedModels
		policy := a.visitorUsage(access)
		response.VisitorHistory, response.CreatedAt, response.ShowAuthEstimates = policy.Mode, access.Key.CreatedAt, policy.countsAccount()
	}
	return viewJSON(access, http.StatusOK, response)
}

func (a *App) accountSubscription(access viewAccess) ManagementResponse {
	if !access.Tracked {
		return apiKeyUnauthorized()
	}
	return viewJSON(access, http.StatusOK, newVisitorSubscription(access.Key))
}

func (a *App) accountRouting(access viewAccess) ManagementResponse {
	if !access.Tracked {
		return apiKeyUnauthorized()
	}
	routing := a.store.Routing(access.Scope)
	response := accountRoutingResponse{
		Models: routing.Models, DeniedModels: routing.DeniedModels, CredentialsRestricted: routing.RestrictsCredentials(),
		Credentials: []accountRouteCredential{}, Warnings: []string{},
	}
	if !response.CredentialsRestricted {
		return viewJSON(access, http.StatusOK, response)
	}
	if _, err := a.readCredentialDirectory(); err != nil {
		response.Warnings = append(response.Warnings, "Failed to load upstream credentials")
		response.WarningMessages = append(response.WarningMessages, messages.New("Failed to load upstream credentials"))
	}
	response.Credentials = a.usableCredentials(access.Scope, routing)
	return viewJSON(access, http.StatusOK, response)
}

// usableCredentials leaves out denied, disabled and missing credentials without a trace:
// they would tell the key about accounts it cannot use.
func (a *App) usableCredentials(scope string, routing billing.RouteRule) []accountRouteCredential {
	configured := a.store.ConfigCredentials()
	credentials := []accountRouteCredential{}
	for _, item := range credentialInventory(a.credentialViews()) {
		credential, synced := configured[item.Ref]
		if item.Disabled || credential.Disabled || strings.EqualFold(item.Status, "disabled") ||
			!routing.AllowsCredential(item.Ref, item.Source, item.Provider) {
			continue
		}
		name := item.DisplayName
		if item.Source == billing.CredentialSourceAIProviders {
			if !synced {
				credential = billing.ConfigCredential{ConfigCredentialDetails: billing.ConfigCredentialDetails{Provider: item.Provider, KeyPreview: name}}
			}
			name = ""
			if isKeyPreview(credential.KeyPreview) {
				name = visitorCredentialCode(scope, configCredentialLabel(credential))
			}
		}
		credentials = append(credentials, accountRouteCredential{Source: item.Source, Provider: item.Provider, ProviderName: item.ProviderName,
			Name: name, Status: cmp.Or(item.Status, "active")})
	}
	slices.SortFunc(credentials, func(left, right accountRouteCredential) int {
		return cmp.Or(strings.Compare(left.Source, right.Source), strings.Compare(left.Provider, right.Provider),
			strings.Compare(left.ProviderName, right.ProviderName), strings.Compare(left.Name, right.Name))
	})
	return credentials
}

func accountScope(headers http.Header) (string, bool) {
	values := headers.Values("Authorization")
	if len(values) != 1 {
		return "", false
	}
	parts := strings.Fields(values[0])
	if len(parts) != 2 || !strings.EqualFold(parts[0], "Bearer") || len(parts[1]) > 8192 {
		return "", false
	}
	scope := billing.CallerScope(parts[1])
	return scope, scope != ""
}

func apiKeyUnauthorized() ManagementResponse {
	response := apiKeyJSONError(http.StatusUnauthorized, "unauthorized", "Invalid API key")
	response.Headers.Set("WWW-Authenticate", `Bearer realm="cpa-key-billing-account"`)
	return response
}

func apiKeyJSON(status int, payload any) ManagementResponse {
	response := JSONResponse(status, payload)
	secureAPIKeyResponse(&response)
	return response
}

func apiKeyJSONError(status int, code, message string) ManagementResponse {
	response := JSONError(status, code, message)
	secureAPIKeyResponse(&response)
	return response
}

func secureAPIKeyResponse(response *ManagementResponse) {
	response.Headers.Set("Cache-Control", "private, no-store")
	response.Headers.Set("Pragma", "no-cache")
	response.Headers.Set("Vary", "Authorization")
	response.Headers.Set("Referrer-Policy", "no-referrer")
	response.Headers.Set("X-Content-Type-Options", "nosniff")
}
