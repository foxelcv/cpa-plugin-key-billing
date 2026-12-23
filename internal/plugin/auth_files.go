package plugin

import (
	"crypto/rand"
	"encoding/json"
	"fmt"
	"math"
	"net/http"
	"regexp"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"

	"cpa-key-billing/internal/billing"
	"cpa-key-billing/internal/messages"
)

var authQuotaProviders = []string{"claude", "antigravity", "codex", "xai", "kimi"}

var quotaResetIDPattern = regexp.MustCompile(`^[0-9a-f]{8}-[0-9a-f]{4}-4[0-9a-f]{3}-[89ab][0-9a-f]{3}-[0-9a-f]{12}$`)

type authFileView struct {
	AuthIndex          string                       `json:"auth_index"`
	Name               string                       `json:"name"`
	Title              string                       `json:"title"`
	Note               string                       `json:"note"`
	Category           string                       `json:"category"`
	Disabled           bool                         `json:"disabled"`
	Unavailable        bool                         `json:"unavailable"`
	Priority           int                          `json:"priority"`
	Weight             *int64                       `json:"weight,omitempty"`
	WeightEditable     bool                         `json:"weight_editable,omitempty"`
	InFlight           int                          `json:"in_flight"`
	QuotaSupported     bool                         `json:"quota_supported"`
	QuotaReason        string                       `json:"quota_unavailable_reason,omitempty"`
	QuotaReasonMessage messages.Message             `json:"quota_unavailable_message,omitzero"`
	Revision           string                       `json:"revision,omitempty"`
	Usage              billing.CredentialUsageStats `json:"usage"`
	Quota              *authFileQuota               `json:"quota,omitempty"`
}

type authFileListResponse struct {
	Files []authFileView `json:"files"`
}

func (a *App) authFiles(req ManagementRequest, access viewAccess) ManagementResponse {
	if access.APIKey && !access.Tracked {
		return apiKeyUnauthorized()
	}
	var from, to time.Time
	if err := timeRangeParams(req.Query, &from, &to); err != nil {
		return viewErrorResponse(access, err)
	}
	// Administrators can take weights from CPA's own list instead of one credential read per file.
	includeWeight := req.Query.Get("include_weight") != "false"
	if access.APIKey {
		if hasAdministratorSelector(req.Query) {
			return viewJSONError(access, http.StatusBadRequest, "invalid", "Invalid auth file identifier")
		}
		from, includeWeight = a.visitorAccountFrom(from, to), false
	}
	files, errList := a.readAuthFileViews(access, from, to, includeWeight)
	if errList != nil {
		if billing.KindOf(errList) == billing.KindInvalid {
			return viewErrorResponse(access, errList)
		}
		return viewDetailedError(access, http.StatusBadGateway, "host_unavailable", errList)
	}
	if access.APIKey {
		return viewJSON(access, http.StatusOK, newVisitorAccountList(access.Scope, files))
	}
	return viewJSON(access, http.StatusOK, authFileListResponse{Files: files})
}

// A visitor reads at most quotaHistoryRange of an account's usage. A range that ended before then holds nothing.
func (a *App) visitorAccountFrom(from, to time.Time) time.Time {
	if earliest := a.store.Now().Add(-quotaHistoryRange); from.Before(earliest) {
		from = earliest
	}
	if !to.IsZero() && to.Before(from) {
		return to
	}
	return from
}

func (a *App) authQuota(req ManagementRequest, access viewAccess) ManagementResponse {
	if access.APIKey && !access.Tracked {
		return apiKeyUnauthorized()
	}
	selected, failure := a.resolveQuotaAuthFile(req, access)
	if selected == nil {
		return failure
	}
	quota, errQuota := a.fetchAuthQuota(req.HostCallbackID, *selected)
	if errQuota != nil {
		return viewAccountError(access, "quota_failed", errQuota, *selected)
	}
	if errSave := a.saveQuotaQuery(*selected, quota); errSave != nil {
		return viewErrorResponse(access, errSave)
	}
	credential := quotaCredential{selected.AuthIndex, authCategory(selected.Provider)}
	quotas, errCurrent := a.currentQuotas(access.usageScope(), []quotaCredential{credential})
	if errCurrent != nil {
		return viewErrorResponse(access, errCurrent)
	}
	if access.APIKey {
		return viewJSON(access, http.StatusOK, newVisitorQuota(access.Scope, quotas[credential]))
	}
	return viewJSON(access, http.StatusOK, quotas[credential])
}

func (a *App) authFileHistory(req ManagementRequest, access viewAccess) ManagementResponse {
	if access.APIKey && !access.Tracked {
		return apiKeyUnauthorized()
	}
	selected, failure := a.resolveAuthFile(req, access)
	if selected == nil {
		return failure
	}
	history, err := a.readAuthFileHistory(quotaCredential{selected.AuthIndex, authCategory(selected.Provider)}, access.usageScope())
	if err != nil {
		return viewErrorResponse(access, err)
	}
	if access.APIKey {
		return viewJSON(access, http.StatusOK, newVisitorAccountHistory(access.Scope, history))
	}
	return viewJSON(access, http.StatusOK, history)
}

// Resource routes are GET-only. Require a reset ID header and preserve it on retries.
func (a *App) authQuotaReset(req ManagementRequest, access viewAccess) ManagementResponse {
	if access.APIKey && !access.Tracked {
		return apiKeyUnauthorized()
	}
	if access.APIKey && !a.store.Config().AllowAPIKeyQuotaReset {
		return viewJSONError(access, http.StatusForbidden, "forbidden", "Quota resets are disabled for API key users")
	}
	resetID := req.Headers.Get("X-Quota-Reset-ID")
	if !quotaResetIDPattern.MatchString(resetID) {
		return viewJSONError(access, http.StatusBadRequest, "invalid", "Invalid quota reset request ID")
	}
	selected, failure := a.resolveQuotaAuthFile(req, access)
	if selected == nil {
		return failure
	}
	if category := authCategory(selected.Provider); category != "codex" && category != "claude" {
		return viewJSONError(access, http.StatusUnprocessableEntity, "unsupported", "Quota resets are not supported for this auth file type")
	}
	name := selected.Name
	if access.APIKey && access.MaskEmails {
		name = maskEmails(name)
	}
	if !req.Query.Has("auth_revision") || req.Query.Get("auth_revision") != authFileRevision(*selected) || req.Query.Get("auth_name") != name {
		return viewJSONError(access, http.StatusConflict, "auth_file_changed", "Auth file changed; refresh the auth file list and try again")
	}
	cleared, errReset := a.resetAuthQuota(req.HostCallbackID, *selected, resetID)
	if errReset != nil {
		return viewAccountError(access, "reset_failed", errReset, *selected)
	}
	return viewJSON(access, http.StatusOK, map[string]bool{"reset": true, "cooldown_cleared": cleared})
}

func (a *App) resolveQuotaAuthFile(req ManagementRequest, access viewAccess) (*hostAuthFile, ManagementResponse) {
	selected, failure := a.resolveAuthFile(req, access)
	if selected == nil {
		return nil, failure
	}
	if supported, reason := authQuotaAvailability(*selected, authCategory(selected.Provider)); !supported {
		code := "unsupported"
		if selected.Disabled {
			code = "disabled"
		}
		return nil, viewJSONError(access, http.StatusUnprocessableEntity, code, reason)
	}
	return selected, ManagementResponse{}
}

func (a *App) resolveAuthFile(req ManagementRequest, access viewAccess) (*hostAuthFile, ManagementResponse) {
	var selected *hostAuthFile
	var errList error
	if access.APIKey {
		accountID := req.Query.Get("account_id")
		if hasAdministratorSelector(req.Query) || !validCredentialFilterToken(accountID) {
			return nil, viewJSONError(access, http.StatusBadRequest, "invalid", "Invalid auth file identifier")
		}
		selected, errList = a.findVisitorAccount(access, accountID)
	} else {
		authIndex := strings.TrimSpace(req.Query.Get("auth_index"))
		if authIndex == "" || len(authIndex) > 512 {
			return nil, viewJSONError(access, http.StatusBadRequest, "invalid", "Invalid auth file identifier")
		}
		if file, found := a.authFile(authIndex); found {
			selected = &file
		}
	}
	if errList != nil {
		return nil, viewDetailedError(access, http.StatusBadGateway, "host_unavailable", errList)
	}
	if selected == nil {
		return nil, viewJSONError(access, http.StatusNotFound, "not_found", "Auth file does not exist")
	}
	return selected, ManagementResponse{}
}

// visibleAuthFiles leaves out API key files, which are configured credentials rather than accounts.
func (a *App) visibleAuthFiles(access viewAccess) ([]hostAuthFile, error) {
	files, err := a.listHostAuthFiles()
	if err != nil {
		return nil, err
	}
	var routing billing.RouteRule
	if access.APIKey {
		routing = a.store.Routing(access.Scope)
	}
	restricted := routing.RestrictsCredentials()
	return slices.DeleteFunc(files, func(file hostAuthFile) bool {
		return strings.TrimSpace(file.AuthIndex) == "" || strings.EqualFold(strings.TrimSpace(file.AccountType), "api_key") ||
			restricted && !routingAllowsAuthFile(file, routing)
	}), nil
}

func (a *App) findVisitorAccount(access viewAccess, accountID string) (*hostAuthFile, error) {
	files, err := a.visibleAuthFiles(access)
	if err != nil {
		return nil, err
	}
	for _, file := range files {
		if visitorAccountID(access.Scope, file.AuthIndex) == accountID {
			return &file, nil
		}
	}
	return nil, nil
}

func (a *App) listAuthFiles(access viewAccess, from, to time.Time) ([]authFileView, error) {
	return a.readAuthFileViews(access, from, to, !access.APIKey)
}

// Without weights, each view only marks whether its weight is editable. Visitors see neither.
func (a *App) readAuthFileViews(access viewAccess, from, to time.Time, includeWeight bool) ([]authFileView, error) {
	files, errList := a.visibleAuthFiles(access)
	if errList != nil {
		return nil, errList
	}
	concurrency := a.store.CredentialConcurrency(access.usageScope())
	views := make([]authFileView, 0, len(files))
	for _, file := range files {
		category := authCategory(file.Provider)
		quotaSupported, quotaReason := authQuotaAvailability(file, category)
		view := authFileView{
			AuthIndex: file.AuthIndex, Name: file.Name, Title: authFileTitle(file), Note: cleanText(file.Note), Category: category,
			Disabled: file.Disabled, Unavailable: file.Unavailable, Priority: file.Priority,
			InFlight:       concurrency[billing.CredentialFingerprint(file.ID)],
			QuotaSupported: quotaSupported, QuotaReason: quotaReason, Revision: authFileRevision(file),
			QuotaReasonMessage: messages.Literal(quotaReason),
		}
		if includeWeight {
			view.Weight = a.authFileWeight(file)
		} else {
			view.WeightEditable = authFileWeightEditable(file)
		}
		views = append(views, view)
	}
	indexes := make([]string, len(views))
	credentials := make([]quotaCredential, len(views))
	for i, view := range views {
		indexes[i] = view.AuthIndex
		credentials[i] = quotaCredential{view.AuthIndex, view.Category}
	}
	usage, errUsage := a.store.CredentialUsageStats(indexes, access.usageScope(), from, to)
	if errUsage != nil {
		return nil, errUsage
	}
	quotas, errQuotas := a.currentQuotas(access.usageScope(), credentials)
	if errQuotas != nil {
		return nil, errQuotas
	}
	for i := range views {
		views[i].Usage = usage[views[i].AuthIndex]
		views[i].Quota = quotas[credentials[i]]
	}
	sort.SliceStable(views, func(i, j int) bool {
		left, right := authCategoryOrder(views[i].Category), authCategoryOrder(views[j].Category)
		if left != right {
			return left < right
		}
		if left == len(authQuotaProviders) && views[i].Category != views[j].Category {
			return views[i].Category < views[j].Category
		}
		leftName, rightName := strings.ToLower(views[i].Name), strings.ToLower(views[j].Name)
		if leftName != rightName {
			return leftName < rightName
		}
		return views[i].AuthIndex < views[j].AuthIndex
	})
	return views, nil
}

func authQuotaAvailability(file hostAuthFile, category string) (bool, string) {
	if file.Disabled {
		return false, "Auth file is disabled"
	}
	if file.RuntimeOnly {
		return false, "Runtime-only auth files have no readable credentials"
	}
	if !slices.Contains(authQuotaProviders, category) {
		return false, "Quota queries are not supported for this auth file type"
	}
	return true, ""
}

func authFileRevision(file hostAuthFile) string {
	if file.ModTime.IsZero() {
		return ""
	}
	return file.ModTime.UTC().Format(time.RFC3339Nano)
}

func authFileWeightEditable(file hostAuthFile) bool {
	return !file.RuntimeOnly && strings.TrimSpace(file.Path) != ""
}

func (a *App) authFileWeight(file hostAuthFile) *int64 {
	if !authFileWeightEditable(file) {
		return nil
	}
	// The list callback omits weight; a failed file read must remain unknown.
	metadata, err := a.readHostAuthFile(file.AuthIndex)
	if err != nil {
		return nil
	}
	weight := int64(1)
	switch value := metadata["weight"].(type) {
	case float64:
		weight = int64(value)
	case string:
		if value = strings.TrimSpace(value); value != "" {
			weight, _ = strconv.ParseInt(value, 10, 64)
		}
	}
	weight = max(0, weight)
	return &weight
}

// Titled as CPAMC titles auth files: email, project ID, then file name; never parse an email from the name.
func authFileTitle(file hostAuthFile) string {
	for _, title := range []string{file.Email, file.ProjectID} {
		if title = cleanText(title); title != "" {
			return title
		}
	}
	name := cleanText(file.Name)
	if base := len(name) - len(".json"); base > 0 && strings.EqualFold(name[base:], ".json") {
		return name[:base]
	}
	return name
}

func authCategory(authType string) string {
	return strings.ToLower(strings.TrimSpace(authType))
}

func authCategoryOrder(category string) int {
	if index := slices.Index(authQuotaProviders, category); index >= 0 {
		return index
	}
	return len(authQuotaProviders)
}

// The host has no runtime entry for an index that is not an auth file.
func (a *App) authFile(authIndex string) (hostAuthFile, bool) {
	file, err := a.hostAuthRuntime(authIndex)
	return file, err == nil && file.AccountType != "api_key"
}

func (a *App) handleQuota(method string, raw []byte) ([]byte, error) {
	var req QuotaRequest
	if err := json.Unmarshal(raw, &req); err != nil {
		return nil, err
	}
	file, found := a.authFile(strings.TrimSpace(req.AuthIndex))
	if !found {
		return nil, messages.Errorf("Auth file does not exist")
	}
	if req.AuthID != "" && req.AuthID != file.ID {
		return nil, fmt.Errorf("Credential changed; refresh the credential list")
	}
	if req.Provider != "" && !strings.EqualFold(req.Provider, file.Provider) {
		return nil, fmt.Errorf("Credential provider does not match")
	}
	if supported, reason := authQuotaAvailability(file, authCategory(file.Provider)); !supported {
		return nil, fmt.Errorf("%s", reason)
	}
	if method == MethodQuotaFetch {
		quota, err := a.fetchAuthQuota(req.HostCallbackID, file)
		if err != nil {
			return nil, err
		}
		if err := a.saveQuotaQuery(file, quota); err != nil {
			return nil, err
		}
		return OKEnvelope(quota.normalized())
	}
	cleared, err := a.resetAuthQuota(req.HostCallbackID, file, newQuotaResetID())
	if err != nil {
		return nil, err
	}
	response := QuotaResetResponse{Success: true}
	if !cleared {
		response.Message = "Upstream quota reset succeeded; local routing cooldown could not be cleared"
	}
	return OKEnvelope(response)
}

func (input authFileQuota) normalized() QuotaResponse {
	result := QuotaResponse{}
	if input.Plan != "" {
		result.Subscription = &QuotaSubscription{Plan: input.Plan}
	}
	if input.CreditsUnlimited {
		result.Groups = append(result.Groups, QuotaGroup{DisplayName: "Credits", Buckets: []QuotaBucket{{Window: "Unlimited credits", RemainingFraction: 1}}})
	} else if value, err := strconv.ParseFloat(input.CreditBalance, 64); err == nil && value >= 0 && !math.IsNaN(value) && !math.IsInf(value, 0) {
		metric := QuotaMetric{Key: "credit_balance", Label: "Credit balance", Value: value, Format: "number"}
		if input.CreditCurrency != "" {
			metric.Format, metric.Currency = "currency", input.CreditCurrency
		}
		result.Summary = append(result.Summary, metric)
	}
	if input.RateLimitResetCreditsAvailableCount != nil {
		result.Summary = append(result.Summary, QuotaMetric{Key: "reset_credits", Label: "Available quota resets", Value: float64(*input.RateLimitResetCreditsAvailableCount), Format: "number"})
	}
	positions := map[string]int{}
	for _, row := range input.Quota {
		percent := row.RemainingPercent
		if percent == nil && row.Used != nil && row.Limit != nil && *row.Limit > 0 {
			value := 100 * (1 - *row.Used / *row.Limit)
			percent = &value
		}
		// The host requires a number for each bucket. Unknown remaining quota must
		// be omitted instead of being presented as exhausted or unlimited.
		if percent == nil || math.IsNaN(*percent) || math.IsInf(*percent, 0) {
			continue
		}
		name := firstNonEmptyString(row.GroupLabel, row.GroupMessage.Text, "Quota")
		index, exists := positions[name]
		if !exists {
			index = len(result.Groups)
			positions[name] = index
			result.Groups = append(result.Groups, QuotaGroup{DisplayName: name})
		}
		result.Groups[index].Buckets = append(result.Groups[index].Buckets, QuotaBucket{
			Window:            row.LabelPrefix + firstNonEmptyString(row.Label, row.LabelMessage.Text, "Quota"),
			RemainingFraction: math.Max(0, math.Min(1, *percent/100)), ResetTime: row.ResetAt,
		})
	}
	return result
}

func newQuotaResetID() string {
	var bytes [16]byte
	_, _ = rand.Read(bytes[:])
	bytes[6] = bytes[6]&0x0f | 0x40
	bytes[8] = bytes[8]&0x3f | 0x80
	return fmt.Sprintf("%x-%x-%x-%x-%x", bytes[:4], bytes[4:6], bytes[6:8], bytes[8:10], bytes[10:])
}
