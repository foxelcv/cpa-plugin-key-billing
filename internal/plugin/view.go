package plugin

import (
	"crypto/sha256"
	"encoding/hex"
	"maps"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"
	_ "time/tzdata"

	"cpa-key-billing/internal/billing"
	"cpa-key-billing/internal/messages"
)

func credentialFilterToken(scope, credential string) string {
	digest := sha256.Sum256([]byte("filter:v1\x00credential\x00" + scope + "\x00" + credential))
	return hex.EncodeToString(digest[:])
}

func validCredentialFilterToken(value string) bool {
	if len(value) != sha256.Size*2 {
		return false
	}
	_, err := hex.DecodeString(value)
	return err == nil
}

// resolveCredentialFilter finds the credential a token names, first in the selected range and only then in the whole
// retained history, so a filter outlives the range without a full scan for every request.
// It returns "" with a failure, never as a credential: an empty filter matches everything.
func (a *App) resolveCredentialFilter(access viewAccess, token string, from, to time.Time) (string, ManagementResponse) {
	invalid := viewJSONError(access, http.StatusBadRequest, "invalid_filter", "Invalid credential filter; refresh the page")
	if !validCredentialFilterToken(token) {
		return "", invalid
	}
	named := func(credential string) bool { return credentialFilterToken(access.Scope, credential) == token }
	// A range outside the retained history cannot be read and counts as a miss.
	credentials, err := a.store.UsageCredentials(access.usageScope(), billing.UsageQuery{From: from, To: to})
	found := slices.IndexFunc(credentials, named)
	if found < 0 {
		if credentials, err = a.store.UsageCredentials(access.usageScope(), billing.UsageQuery{From: time.Unix(0, 0)}); err != nil {
			return "", viewErrorResponse(access, err)
		}
		found = slices.IndexFunc(credentials, named)
	}
	if found >= 0 {
		if strings.TrimSpace(credentials[found]) == "" {
			return "", invalid
		}
		return credentials[found], ManagementResponse{}
	}
	return "", viewJSONError(access, http.StatusBadRequest, "expired_filter", "Credential filter expired; refresh the page")
}

func credentialFilterOptions(scope string, credentials []string, counts map[string]int) []billing.CredentialFilterOption {
	options := make([]billing.CredentialFilterOption, 0, len(credentials))
	for _, credential := range credentials {
		options = append(options, billing.CredentialFilterOption{
			Value: credentialFilterToken(scope, credential),
			Label: credential,
			Count: counts[credential],
		})
	}
	return options
}

type viewAccess struct {
	APIKey     bool
	Scope      string
	Tracked    bool
	MaskEmails bool
	Key        billing.KeyView
}

func (access viewAccess) usageScope() string {
	if access.APIKey {
		return access.Scope
	}
	return ""
}

func (a *App) apiKeyViewAccess(req ManagementRequest) (viewAccess, bool) {
	scope, ok := accountScope(req.Headers)
	if !ok {
		return viewAccess{}, false
	}
	view, tracked := a.store.KeyViewForScope(scope)
	return viewAccess{APIKey: true, Scope: scope, Tracked: tracked, MaskEmails: a.store.Config().MaskAPIKeyViewEmails, Key: view}, true
}

func (a *App) routeResource(req ManagementRequest, suffix string) ManagementResponse {
	if req.Method != http.MethodGet {
		return apiKeyJSONError(http.StatusNotFound, "not_found", "Resource route not found: "+req.Method+" "+req.Path)
	}
	var handler func(*App, ManagementRequest, viewAccess) ManagementResponse
	for _, endpoint := range resourceEndpoints {
		if endpoint.path == suffix {
			handler = endpoint.handle
			break
		}
	}
	if handler == nil {
		return apiKeyJSONError(http.StatusNotFound, "not_found", "Resource route not found: "+req.Method+" "+req.Path)
	}
	access, ok := a.apiKeyViewAccess(req)
	if !ok {
		return apiKeyUnauthorized()
	}
	if access.Tracked && access.Key.Disabled {
		return apiKeyJSONError(http.StatusForbidden, "api_key_disabled", "This API key has been disabled by the administrator")
	}
	return handler(a, req, access)
}

func (a *App) analysis(req ManagementRequest, access viewAccess) ManagementResponse {
	if access.APIKey && !access.Tracked {
		return viewJSON(access, http.StatusOK, newVisitorAnalysis(access.Scope, billing.AnalysisView{}))
	}
	query, err := analysisQuery(req, access)
	if err != nil {
		return viewErrorResponse(access, err)
	}
	if failure, ok := a.filterAnalysisCredential(req, access, &query); !ok {
		return failure
	}
	view, err := a.store.Analysis(query)
	if err != nil {
		return viewErrorResponse(access, err)
	}
	if query.KeyScope != "" || query.KeyScopeEmpty {
		view.UsageDistribution.APIKeys = []billing.AnalysisComposition{}
	}
	for i := range view.UsageDistribution.Credentials {
		view.UsageDistribution.Credentials[i].Filter = credentialFilterToken(access.Scope, view.UsageDistribution.Credentials[i].Key)
	}
	if access.APIKey {
		return viewJSON(access, http.StatusOK, newVisitorAnalysis(access.Scope, view))
	}
	return viewJSON(access, http.StatusOK, view)
}

func (a *App) analysisSpeed(req ManagementRequest, access viewAccess) ManagementResponse {
	if access.APIKey && !access.Tracked {
		return viewJSON(access, http.StatusOK, newVisitorSpeed(billing.AnalysisSpeedView{}))
	}
	query, err := analysisQuery(req, access)
	if err != nil {
		return viewErrorResponse(access, err)
	}
	if query.Model == "" {
		return viewErrorResponse(access, &billing.Error{Kind: billing.KindInvalid, Msg: "Model ID is required"})
	}
	if failure, ok := a.filterAnalysisCredential(req, access, &query); !ok {
		return failure
	}
	view, err := a.store.AnalysisSpeed(query)
	if err != nil {
		return viewErrorResponse(access, err)
	}
	if access.APIKey {
		return viewJSON(access, http.StatusOK, newVisitorSpeed(view))
	}
	return viewJSON(access, http.StatusOK, view)
}

func (a *App) usageModels(req ManagementRequest, access viewAccess) ManagementResponse {
	if access.APIKey && !access.Tracked {
		return apiKeyUnauthorized()
	}
	scope := access.usageScope()
	query := billing.UsageQuery{ModelMatch: billing.ModelMatch{Include: req.Query["include"], Exclude: req.Query["exclude"]}}
	if err := timeRangeParams(req.Query, &query.From, &query.To); err != nil {
		return viewErrorResponse(access, err)
	}
	if access.APIKey {
		if req.Query.Has("account_id") || hasAdministratorSelector(req.Query) {
			selected, failure := a.resolveAuthFile(req, access)
			if selected == nil {
				return failure
			}
			query.AuthIndex = selected.AuthIndex
			if req.Query.Has("quota") {
				query.Provider = authCategory(selected.Provider)
			}
			policy := a.visitorUsage(access)
			scope, query.From = policy.Scope, policy.from(query.From, query.To)
		}
	} else {
		query.AuthIndex, query.Provider = strings.TrimSpace(req.Query.Get("auth_index")), strings.TrimSpace(req.Query.Get("provider"))
		if req.Query.Has("credential_ref") {
			credential, ok := a.store.ConfigCredentials()[req.Query.Get("credential_ref")]
			if !ok || credential.AuthIndex == "" {
				return viewJSONError(access, http.StatusNotFound, "not_found", "Configured credential does not exist")
			}
			query.AuthIndex = credential.AuthIndex
		} else if req.Query.Has("auth_index") && (query.AuthIndex == "" || len(query.AuthIndex) > 512) {
			return viewJSONError(access, http.StatusBadRequest, "invalid", "Invalid auth file identifier")
		}
		if key, empty := keyScopeFilter(req.Query); key != "" || empty {
			query.KeyScopes = []string{key}
		}
	}
	values := req.Query["value"]
	switch dimension := req.Query.Get("dimension"); {
	case dimension == "":
	case len(values) == 0:
		return viewJSONError(access, http.StatusBadRequest, "invalid", "Name the usage distribution rows")
	case dimension == "api_keys" && !access.APIKey && query.KeyScopes == nil:
		query.KeyScopes = values
	case dimension == "models":
		query.Models = values
	case dimension == "credentials":
		credentials, err := a.store.UsageCredentials(scope, query)
		if err != nil {
			return viewErrorResponse(access, err)
		}
		for _, credential := range credentials {
			if slices.Contains(values, credentialFilterToken(access.Scope, credential)) {
				query.Credentials = append(query.Credentials, credential)
			}
		}
		if query.Credentials == nil {
			return viewJSONError(access, http.StatusBadRequest, "expired_filter", "Credential filter expired; refresh the page")
		}
	default:
		return viewJSONError(access, http.StatusBadRequest, "invalid", "Invalid usage distribution dimension")
	}
	models, err := a.store.UsageByModel(scope, query)
	if err != nil {
		return viewErrorResponse(access, err)
	}
	if access.APIKey {
		return viewJSON(access, http.StatusOK, newVisitorModelUsageList(models))
	}
	return viewJSON(access, http.StatusOK, map[string][]billing.ModelUsage{"models": models})
}

func analysisQuery(req ManagementRequest, access viewAccess) (billing.RequestEventQuery, error) {
	query := billing.RequestEventQuery{Scope: access.Scope, Model: strings.TrimSpace(req.Query.Get("model"))}
	if !access.APIKey {
		query.KeyScope, query.KeyScopeEmpty = keyScopeFilter(req.Query)
	}
	if err := timeRangeParams(req.Query, &query.From, &query.To); err != nil {
		return query, err
	}
	if name := strings.TrimSpace(req.Query.Get("timezone")); name != "" {
		location, err := time.LoadLocation(name)
		if err != nil {
			return query, &billing.Error{Kind: billing.KindInvalid, Msg: "Timezone must be a valid IANA identifier"}
		}
		query.Timezone = location
	}
	return query, nil
}

// filterAnalysisCredential narrows the query to a credential's filter token or, for visitors, to an account.
// The account endpoints stop after 30 days; an analysis reads the key's own usage for as long as it is retained,
// and an account only narrows that.
func (a *App) filterAnalysisCredential(req ManagementRequest, access viewAccess, query *billing.RequestEventQuery) (ManagementResponse, bool) {
	token := strings.TrimSpace(req.Query.Get("credential"))
	if access.APIKey && req.Query.Has("account_id") {
		if token != "" {
			return viewJSONError(access, http.StatusBadRequest, "invalid", "Invalid auth file identifier"), false
		}
		selected, failure := a.resolveAuthFile(req, access)
		if selected == nil {
			return failure, false
		}
		query.AuthIndex = selected.AuthIndex
	}
	if token != "" {
		var failure ManagementResponse
		if query.Credential, failure = a.resolveCredentialFilter(access, token, query.From, query.To); query.Credential == "" {
			return failure, false
		}
	}
	return ManagementResponse{}, true
}

func keyScopeFilter(values url.Values) (string, bool) {
	if values.Get("api_key_empty") == "true" {
		return "", true
	}
	return strings.TrimSpace(values.Get("api_key")), false
}

func timeParam(query url.Values, name string, target *time.Time) error {
	raw := strings.TrimSpace(query.Get(name))
	if raw == "" {
		return nil
	}
	parsed, errParse := time.Parse(time.RFC3339Nano, raw)
	if errParse != nil {
		detail := messages.New("%s must be an RFC3339 timestamp", name)
		return &billing.Error{Kind: billing.KindInvalid, Msg: detail.Text, Detail: detail}
	}
	*target = parsed
	return nil
}

func timeRangeParams(query url.Values, from, to *time.Time) error {
	if err := timeParam(query, "from", from); err != nil {
		return err
	}
	if err := timeParam(query, "to", to); err != nil {
		return err
	}
	if !from.IsZero() && !to.IsZero() && !from.Before(*to) {
		return &billing.Error{Kind: billing.KindInvalid, Msg: "Start time must be earlier than end time"}
	}
	return nil
}

func countParam(query url.Values, name string, target *int) error {
	raw := strings.TrimSpace(query.Get(name))
	if raw == "" {
		return nil
	}
	parsed, errParse := strconv.Atoi(raw)
	if errParse != nil || parsed < 0 {
		detail := messages.New("%s must be a non-negative integer", name)
		return &billing.Error{Kind: billing.KindInvalid, Msg: detail.Text, Detail: detail}
	}
	*target = parsed
	return nil
}

func viewJSON(access viewAccess, status int, payload any) ManagementResponse {
	if access.APIKey {
		handled := false
		if access.MaskEmails {
			payload, handled = maskAPIKeyPayload(payload)
		}
		response := apiKeyJSON(status, payload)
		return protectAPIKeyResponse(access, response, handled)
	}
	return JSONResponse(status, payload)
}

func viewJSONError(access viewAccess, status int, code, message string) ManagementResponse {
	if access.APIKey {
		return protectAPIKeyResponse(access, apiKeyJSONError(status, code, message), false)
	}
	return JSONError(status, code, message)
}

func viewDetailedError(access viewAccess, status int, code string, err error) ManagementResponse {
	response := jsonMessageError(status, code, messages.FromError(err))
	if access.APIKey {
		response = protectAPIKeyResponse(access, response, false)
	}
	return response
}

// viewAccountError reports a failed account request with 424 rather than 502: reverse proxies such as
// Cloudflare Tunnel replace 502 bodies with their own page, hiding the upstream reason.
// Host errors name the auth index, which visitors know only as their account ID.
func viewAccountError(access viewAccess, code string, err error, file hostAuthFile) ManagementResponse {
	detail := messages.FromError(err)
	if access.APIKey {
		accountID := visitorAccountID(access.Scope, file.AuthIndex)
		detail.Text = strings.ReplaceAll(detail.Text, file.AuthIndex, accountID)
		detail.Params = maps.Clone(detail.Params)
		for name, value := range detail.Params {
			detail.Params[name] = strings.ReplaceAll(value, file.AuthIndex, accountID)
		}
	}
	return protectAPIKeyResponse(access, jsonMessageError(http.StatusFailedDependency, code, detail), false)
}

func viewErrorResponse(access viewAccess, err error) ManagementResponse {
	response := errorResponse(err)
	if access.APIKey {
		response = protectAPIKeyResponse(access, response, false)
	}
	return response
}

func protectAPIKeyResponse(access viewAccess, response ManagementResponse, handled bool) ManagementResponse {
	if access.APIKey {
		secureAPIKeyResponse(&response)
		if access.MaskEmails && !handled {
			response.Body = []byte(maskEmails(string(response.Body)))
		}
	}
	return response
}
