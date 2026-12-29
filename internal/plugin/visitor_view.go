package plugin

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"net/url"
	"strings"
	"time"

	"cpa-key-billing/internal/billing"
	"cpa-key-billing/internal/messages"
)

// API key visitors read only what this file lists. Internal structs never reach them, so a field added
// for administrators stays private; the struct conversions stop compiling instead.

// visitorAccountID names an auth file for one key: it neither reveals the auth index nor matches another key's ID.
func visitorAccountID(scope, authIndex string) string {
	digest := sha256.Sum256([]byte("visitor-account:v1\x00" + scope + "\x00" + authIndex))
	return hex.EncodeToString(digest[:])
}

// Visitors select accounts by account_id alone.
func hasAdministratorSelector(query url.Values) bool {
	return query.Has("auth_index") || query.Has("credential_ref") || query.Has("provider")
}

// credentialLabel names a credential as credentialNameSQL names it for its requests.
func credentialLabel(provider, account string) string {
	switch {
	case provider == "":
		return account
	case account == "" || strings.EqualFold(account, provider):
		return provider
	}
	return provider + credentialLabelSeparator + account
}

func configCredentialLabel(credential billing.ConfigCredential) string {
	name := providerName(credential.Provider)
	if credential.AuthIndex != "" && credential.Name != "" {
		name = credential.Name
	}
	return credentialLabel(name, credential.KeyPreview)
}

const (
	credentialLabelSeparator = " · "
	keyPreviewEllipsis       = "…"
	keyPreviewLength         = 6 + len(keyPreviewEllipsis) + 4
)

// isKeyPreview recognises what billing.PreviewKey returns.
func isKeyPreview(value string) bool {
	return len(value) == keyPreviewLength && value[6:6+len(keyPreviewEllipsis)] == keyPreviewEllipsis ||
		value != "" && strings.Trim(value, "*") == ""
}

func visitorCredentialCode(scope, label string) string {
	return "#" + credentialFilterToken(scope, label)[:4]
}

// visitorCredentialLabel replaces the upstream key's fragment in a label with a code that tells
// credentials of one provider apart. Names may hold the separator, so only the end of a label is read.
func visitorCredentialLabel(scope, label string) string {
	provider, account := "", label
	if start := len(label) - keyPreviewLength; start >= 0 && isKeyPreview(label[start:]) {
		provider, account = label[:start], label[start:]
	} else if index := strings.LastIndex(label, credentialLabelSeparator); index >= 0 {
		provider, account = label[:index+len(credentialLabelSeparator)], label[index+len(credentialLabelSeparator):]
	}
	if !isKeyPreview(account) || provider != "" && !strings.HasSuffix(provider, credentialLabelSeparator) {
		return label
	}
	return provider + visitorCredentialCode(scope, label)
}

type visitorAccountList struct {
	Files []visitorAccount `json:"files"`
}

type visitorAccount struct {
	AccountID          string                 `json:"account_id"`
	Name               string                 `json:"name"`
	Title              string                 `json:"title"`
	Category           string                 `json:"category"`
	Disabled           bool                   `json:"disabled"`
	Unavailable        bool                   `json:"unavailable"`
	InFlight           int                    `json:"in_flight"`
	QuotaSupported     bool                   `json:"quota_supported"`
	QuotaReason        string                 `json:"quota_unavailable_reason,omitempty"`
	QuotaReasonMessage messages.Message       `json:"quota_unavailable_message,omitzero"`
	Revision           string                 `json:"revision,omitempty"`
	Usage              visitorCredentialUsage `json:"usage"`
	Quota              *visitorQuota          `json:"quota,omitempty"`
}

func newVisitorAccountList(scope string, files []authFileView) visitorAccountList {
	list := visitorAccountList{Files: make([]visitorAccount, len(files))}
	for i, file := range files {
		list.Files[i] = visitorAccount{
			AccountID: visitorAccountID(scope, file.AuthIndex), Name: file.Name, Title: file.Title, Category: file.Category,
			Disabled: file.Disabled, Unavailable: file.Unavailable, InFlight: file.InFlight,
			QuotaSupported: file.QuotaSupported, QuotaReason: file.QuotaReason, QuotaReasonMessage: file.QuotaReasonMessage,
			Revision: file.Revision, Usage: visitorCredentialUsage(file.Usage), Quota: newVisitorQuota(scope, file.Quota),
		}
	}
	return list
}

type visitorCredentialUsage struct {
	Requests        int64            `json:"requests"`
	Failed          int64            `json:"failed"`
	InputTokens     int64            `json:"input_tokens"`
	CacheReadTokens int64            `json:"cache_read_tokens"`
	OutputTokens    int64            `json:"output_tokens"`
	CostUSD         float64          `json:"cost_usd"`
	ChargedIn       billing.Currency `json:"charged_in,omitempty"`
}

type visitorUsageTotal struct {
	Tokens    int64            `json:"tokens"`
	CostUSD   float64          `json:"cost_usd"`
	ChargedIn billing.Currency `json:"charged_in,omitempty"`
}

// visitorUsageQuery is a /usage/models query, which the page passes back as it is. Quota marks a quota window, whose usage
// leaves out what other providers served on the same auth index.
type visitorUsageQuery struct {
	From      time.Time `json:"from"`
	To        time.Time `json:"to"`
	Include   []string  `json:"include,omitempty"`
	Exclude   []string  `json:"exclude,omitempty"`
	AccountID string    `json:"account_id"`
	Quota     bool      `json:"quota"`
}

func newVisitorUsageQuery(scope string, query billing.UsageQuery) visitorUsageQuery {
	return visitorUsageQuery{From: query.From, To: query.To, Include: query.Include, Exclude: query.Exclude,
		AccountID: visitorAccountID(scope, query.AuthIndex), Quota: true}
}

type visitorQuota struct {
	FetchedAt                           time.Time            `json:"fetched_at,omitzero"`
	Plan                                string               `json:"plan,omitempty"`
	CreditBalance                       string               `json:"credit_balance,omitempty"`
	CreditCurrency                      string               `json:"credit_currency,omitempty"`
	CreditsUnlimited                    bool                 `json:"credits_unlimited,omitempty"`
	RateLimitResetCreditsAvailableCount *int                 `json:"rate_limit_reset_credits_available_count,omitempty"`
	RateLimitResetCredits               []visitorResetCredit `json:"rate_limit_reset_credits,omitempty"`
	RateLimitResetCreditsUnavailable    bool                 `json:"rate_limit_reset_credits_unavailable,omitempty"`
	Quota                               []visitorQuotaRow    `json:"quota"`
}

type visitorResetCredit struct {
	ExpiresAt string `json:"expires_at"`
}

// A row tells what remains of the account and what was used: by this key, or by the whole account where
// visitorUsagePolicy counts it. Only then does it have an estimate.
type visitorQuotaRow struct {
	Label            string                `json:"label,omitempty"`
	GroupLabel       string                `json:"group_label,omitempty"`
	LabelMessage     messages.Message      `json:"label_message,omitzero"`
	GroupMessage     messages.Message      `json:"group_message,omitzero"`
	LabelPrefix      string                `json:"label_prefix,omitempty"`
	RemainingPercent *float64              `json:"remaining_percent,omitempty"`
	ResetAt          string                `json:"reset_at,omitempty"`
	WindowSeconds    int64                 `json:"window_seconds,omitempty"`
	ObservedAt       time.Time             `json:"observed_at,omitzero"`
	Meter            *visitorQuotaMeter    `json:"meter,omitempty"`
	Usage            *visitorUsageTotal    `json:"usage,omitempty"`
	UsageQuery       *visitorUsageQuery    `json:"usage_query,omitempty"`
	Estimate         *visitorQuotaEstimate `json:"estimate,omitempty"`
}

type visitorQuotaEstimate struct {
	UsedPercent float64           `json:"used_percent"`
	Used        visitorUsageTotal `json:"used"`
	Full        visitorUsageTotal `json:"full"`
}

type visitorQuotaMeter struct {
	Models    visitorModelMatch `json:"models,omitzero"`
	Exclusive bool              `json:"exclusive,omitempty"`
}

type visitorModelMatch struct {
	Include []string `json:"include,omitempty"`
	Exclude []string `json:"exclude,omitempty"`
}

func newVisitorQuota(scope string, quota *authFileQuota) *visitorQuota {
	if quota == nil {
		return nil
	}
	view := &visitorQuota{
		FetchedAt: quota.FetchedAt, Plan: quota.Plan, CreditBalance: quota.CreditBalance, CreditCurrency: quota.CreditCurrency,
		CreditsUnlimited: quota.CreditsUnlimited, RateLimitResetCreditsAvailableCount: quota.RateLimitResetCreditsAvailableCount,
		RateLimitResetCreditsUnavailable: quota.RateLimitResetCreditsUnavailable, Quota: make([]visitorQuotaRow, len(quota.Quota)),
	}
	for _, credit := range quota.RateLimitResetCredits {
		view.RateLimitResetCredits = append(view.RateLimitResetCredits, visitorResetCredit(credit))
	}
	for i, row := range quota.Quota {
		item := visitorQuotaRow{
			Label: row.Label, GroupLabel: row.GroupLabel, LabelMessage: row.LabelMessage, GroupMessage: row.GroupMessage,
			LabelPrefix: row.LabelPrefix, RemainingPercent: row.RemainingPercent, ResetAt: row.ResetAt,
			WindowSeconds: row.WindowSeconds, ObservedAt: row.ObservedAt, Usage: (*visitorUsageTotal)(row.Usage),
		}
		if row.Meter != nil {
			item.Meter = &visitorQuotaMeter{Models: visitorModelMatch(row.Meter.Models), Exclusive: row.Meter.Exclusive}
		}
		if row.UsageQuery != nil {
			query := newVisitorUsageQuery(scope, *row.UsageQuery)
			item.UsageQuery = &query
		}
		if row.Estimate != nil {
			item.Estimate = &visitorQuotaEstimate{UsedPercent: row.Estimate.UsedPercent, Used: visitorUsageTotal(row.Estimate.Used),
				Full: visitorUsageTotal(row.Estimate.Full)}
		}
		view.Quota[i] = item
	}
	return view
}

type visitorAccountHistory struct {
	From    time.Time              `json:"from"`
	To      time.Time              `json:"to"`
	Usage   visitorCredentialUsage `json:"usage"`
	Windows []visitorQuotaWindow   `json:"windows"`
}

type visitorQuotaWindow struct {
	Label        string               `json:"label"`
	LabelMessage messages.Message     `json:"label_message,omitzero"`
	LabelPrefix  string               `json:"label_prefix,omitempty"`
	Periods      []visitorQuotaPeriod `json:"periods"`
}

type visitorQuotaPeriod struct {
	Start     time.Time              `json:"start"`
	End       time.Time              `json:"end,omitzero"`
	ResetAt   time.Time              `json:"reset_at,omitzero"`
	EndReason billing.QuotaPeriodEnd `json:"end_reason,omitempty"`
	// UsedPercent is what the period's remaining percentage leaves, not an amount.
	UsedPercent float64           `json:"used_percent"`
	Plans       []string          `json:"plans,omitempty"`
	Usage       visitorUsageTotal `json:"usage"`
	UsageQuery  visitorUsageQuery `json:"usage_query"`
}

func newVisitorAccountHistory(scope string, history authFileHistoryResponse) visitorAccountHistory {
	view := visitorAccountHistory{From: history.From, To: history.To, Usage: visitorCredentialUsage(history.Usage),
		Windows: make([]visitorQuotaWindow, len(history.Windows))}
	for i, window := range history.Windows {
		view.Windows[i] = visitorQuotaWindow{Label: window.Label, LabelMessage: window.LabelMessage, LabelPrefix: window.LabelPrefix,
			Periods: make([]visitorQuotaPeriod, len(window.Periods))}
		for j, period := range window.Periods {
			view.Windows[i].Periods[j] = visitorQuotaPeriod{
				Start: period.Start, End: period.End, ResetAt: period.ResetAt, EndReason: period.EndReason, UsedPercent: period.UsedPercent,
				Plans: period.Plans, Usage: visitorUsageTotal(period.Usage), UsageQuery: newVisitorUsageQuery(scope, period.UsageQuery),
			}
		}
	}
	return view
}

type visitorProviderList struct {
	Providers []visitorProvider `json:"providers"`
}

type visitorProvider struct {
	Provider string                  `json:"provider"`
	Type     string                  `json:"type"`
	Label    string                  `json:"label"`
	Disabled bool                    `json:"disabled"`
	InFlight int                     `json:"in_flight"`
	Usage    *visitorCredentialUsage `json:"usage"`
	Balance  *visitorBalance         `json:"balance"`
}

type visitorBalance struct {
	FetchedAt time.Time                `json:"fetched_at"`
	Balances  []visitorCurrencyBalance `json:"balances"`
}

type visitorCurrencyBalance struct {
	Currency string               `json:"currency"`
	Amount   float64              `json:"amount"`
	Depleted bool                 `json:"depleted"`
	Parts    []visitorBalancePart `json:"parts"`
}

type visitorBalancePart struct {
	Label   string    `json:"label"`
	Amounts []float64 `json:"amounts"`
}

// The panel labels the parts it queries. These divide the remaining balance; the others tell what the account used.
var visitorBalanceParts = map[string]bool{
	"ui.balance_topped_up_value": true, "ui.balance_granted_value": true,
	"ui.balance_cash_value": true, "ui.balance_voucher_value": true,
}

func newVisitorProviderList(scope string, providers []aiProviderView) visitorProviderList {
	list := visitorProviderList{Providers: make([]visitorProvider, len(providers))}
	for i, provider := range providers {
		list.Providers[i] = visitorProvider{
			Provider: provider.Provider, Type: provider.Type, Disabled: provider.Disabled, InFlight: provider.InFlight,
			Label: visitorCredentialLabel(scope, configCredentialLabel(provider.ConfigCredential)),
			Usage: (*visitorCredentialUsage)(provider.Usage), Balance: newVisitorBalance(provider.Balance),
		}
	}
	return list
}

func newVisitorBalance(balance *billing.CredentialBalance) *visitorBalance {
	if balance == nil {
		return nil
	}
	view := &visitorBalance{FetchedAt: balance.FetchedAt, Balances: make([]visitorCurrencyBalance, len(balance.Balances))}
	for i, item := range balance.Balances {
		view.Balances[i] = visitorCurrencyBalance{Currency: item.Currency, Amount: item.Amount, Depleted: item.Depleted, Parts: []visitorBalancePart{}}
		for _, part := range item.Parts {
			if visitorBalanceParts[part.Label] {
				view.Balances[i].Parts = append(view.Balances[i].Parts, visitorBalancePart(part))
			}
		}
	}
	return view
}

type visitorEventList struct {
	SnapshotID int64                 `json:"snapshot_id,string"`
	Entries    []visitorEvent        `json:"entries"`
	Total      int                   `json:"total"`
	Statuses   visitorEventStatuses  `json:"status_counts"`
	Filters    *visitorFilterOptions `json:"filter_options,omitempty"`
}

type visitorEventStatuses struct {
	All    int `json:"all"`
	Normal int `json:"normal"`
	Failed int `json:"failed"`
}

type visitorEvent struct {
	ID                   int64                          `json:"id,string"`
	Endpoint             string                         `json:"endpoint,omitempty"`
	Transport            string                         `json:"transport,omitempty"`
	UserAgent            string                         `json:"user_agent,omitempty"`
	XForwardedFor        string                         `json:"x_forwarded_for,omitempty"`
	Execution            *visitorExecution              `json:"execution,omitempty"`
	Stream               *bool                          `json:"stream,omitempty"`
	At                   time.Time                      `json:"at"`
	Provider             string                         `json:"provider,omitempty"`
	ExecutorType         string                         `json:"executor_type,omitempty"`
	ReasoningEffort      string                         `json:"reasoning_effort,omitempty"`
	ServiceTier          string                         `json:"service_tier,omitempty"`
	EffectiveServiceTier *string                        `json:"effective_service_tier,omitempty"`
	ResponseServiceTier  string                         `json:"response_service_tier,omitempty"`
	UpstreamModel        string                         `json:"upstream_model,omitempty"`
	ResponseModel        string                         `json:"response_model,omitempty"`
	BillingModel         string                         `json:"billing_model,omitempty"`
	Failed               bool                           `json:"failed"`
	LatencyMS            int64                          `json:"latency_ms,omitempty"`
	TTFTMS               int64                          `json:"ttft_ms,omitempty"`
	AccountingQuality    billing.TokenAccountingQuality `json:"accounting_quality,omitempty"`
	PriceSource          billing.PriceSource            `json:"price_source,omitempty"`
	Cost                 visitorCost                    `json:"cost"`
	ReasoningTokens      int64                          `json:"reasoning_tokens,omitempty"`
	Credential           string                         `json:"credential,omitempty"`
	ErrorBody            string                         `json:"error_body,omitempty"`
	QuotaFiveHour        *visitorQuotaSnapshot          `json:"quota_five_hour,omitempty"`
	QuotaWeekly          *visitorQuotaSnapshot          `json:"quota_weekly,omitempty"`
}

type visitorExecution struct {
	RequestID       string `json:"request_id,omitempty"`
	TraceID         string `json:"trace_id,omitempty"`
	SessionID       string `json:"session_id,omitempty"`
	ParentSessionID string `json:"parent_session_id,omitempty"`
	AccessProvider  string `json:"access_provider,omitempty"`
	IsNativeKey     *bool  `json:"is_native_key,omitempty"`
}

type visitorQuotaSnapshot struct {
	RemainingPercent float64   `json:"remaining_percent"`
	ResetAt          time.Time `json:"reset_at,omitzero"`
}

type visitorCost struct {
	Multiplier float64 `json:"multiplier,omitempty"`

	Currency       billing.Currency `json:"currency"`
	Total          float64          `json:"total"`
	UncachedInput  float64          `json:"uncached_input"`
	CacheRead      float64          `json:"cache_read"`
	CacheWrite     float64          `json:"cache_write"`
	Output         float64          `json:"output"`
	CacheWrite1h   float64          `json:"cache_write_1h"`
	ImageInput     float64          `json:"image_input"`
	ImageCacheRead float64          `json:"image_cache_read"`
	ImageOutput    float64          `json:"image_output"`
	AudioInput     float64          `json:"audio_input"`
	AudioCacheRead float64          `json:"audio_cache_read"`
	AudioOutput    float64          `json:"audio_output"`

	UncachedInputTokens  int64  `json:"uncached_input_tokens"`
	CacheReadTokens      int64  `json:"cache_read_tokens"`
	CacheWriteTokens     int64  `json:"cache_write_tokens"`
	BilledOutputTokens   int64  `json:"billed_output_tokens"`
	CacheWrite5mTokens   *int64 `json:"cache_write_5m_tokens"`
	CacheWrite1hTokens   *int64 `json:"cache_write_1h_tokens"`
	ImageInputTokens     *int64 `json:"image_input_tokens"`
	ImageCacheReadTokens *int64 `json:"image_cache_read_tokens"`
	ImageOutputTokens    *int64 `json:"image_output_tokens"`
	AudioInputTokens     *int64 `json:"audio_input_tokens"`
	AudioCacheReadTokens *int64 `json:"audio_cache_read_tokens"`
	AudioOutputTokens    *int64 `json:"audio_output_tokens"`

	Tiered                     bool    `json:"tiered,omitempty"`
	LongContext                bool    `json:"long_context,omitempty"`
	ThresholdInputTokens       int64   `json:"threshold_input_tokens,omitempty"`
	AppliedInputPer1M          float64 `json:"applied_input_per_1m,omitempty"`
	AppliedOutputPer1M         float64 `json:"applied_output_per_1m,omitempty"`
	AppliedCacheReadPer1M      float64 `json:"applied_cache_read_per_1m,omitempty"`
	AppliedCacheWritePer1M     float64 `json:"applied_cache_write_per_1m,omitempty"`
	AppliedCacheWrite1hPer1M   float64 `json:"applied_cache_write_1h_per_1m"`
	AppliedImageInputPer1M     float64 `json:"applied_image_input_per_1m"`
	AppliedImageCacheReadPer1M float64 `json:"applied_image_cache_read_per_1m"`
	AppliedImageOutputPer1M    float64 `json:"applied_image_output_per_1m"`
	AppliedAudioInputPer1M     float64 `json:"applied_audio_input_per_1m"`
	AppliedAudioCacheReadPer1M float64 `json:"applied_audio_cache_read_per_1m"`
	AppliedAudioOutputPer1M    float64 `json:"applied_audio_output_per_1m"`
}

type visitorFilterOptions struct {
	ModelCounts       map[string]int            `json:"model_counts"`
	Models            []string                  `json:"models"`
	CredentialOptions []visitorCredentialOption `json:"credential_options"`
	Executors         []string                  `json:"executors,omitempty"`
	Providers         []string                  `json:"providers,omitempty"`
	StatusCodes       []int                     `json:"status_codes,omitempty"`
	ErrorTypes        []string                  `json:"error_types,omitempty"`
}

type visitorCredentialOption struct {
	Value string `json:"value"`
	Label string `json:"label"`
	Count int    `json:"count"`
}

func newVisitorEventList(scope string, view billing.RequestEventView) visitorEventList {
	list := visitorEventList{SnapshotID: view.SnapshotID, Entries: make([]visitorEvent, len(view.Entries)), Total: view.Total,
		Statuses: visitorEventStatuses(view.Statuses)}
	for i, row := range view.Entries {
		event := visitorEvent{
			ID: row.ID, Endpoint: row.Endpoint, Transport: row.Transport, UserAgent: row.UserAgent, XForwardedFor: row.XForwardedFor,
			Stream: row.Stream, At: row.At, Provider: row.Provider, ExecutorType: row.ExecutorType, ReasoningEffort: row.ReasoningEffort,
			ServiceTier: row.ServiceTier, EffectiveServiceTier: row.EffectiveServiceTier, ResponseServiceTier: row.ResponseServiceTier,
			UpstreamModel: row.UpstreamModel, ResponseModel: row.ResponseModel, BillingModel: row.BillingModel, Failed: row.Failed,
			LatencyMS: row.LatencyMS, TTFTMS: row.TTFTMS, AccountingQuality: row.AccountingQuality, PriceSource: row.PriceSource,
			Cost: visitorCost(row.Cost), ReasoningTokens: row.ReasoningTokens, Credential: visitorCredentialLabel(scope, row.Credential),
			ErrorBody: row.ErrorBody, QuotaFiveHour: (*visitorQuotaSnapshot)(row.QuotaFiveHour), QuotaWeekly: (*visitorQuotaSnapshot)(row.QuotaWeekly),
		}
		if execution := row.Execution; execution != nil {
			event.Execution = &visitorExecution{RequestID: execution.RequestID, TraceID: execution.TraceID, SessionID: execution.SessionID,
				ParentSessionID: execution.ParentSessionID, AccessProvider: execution.AccessProvider, IsNativeKey: execution.IsNativeKey}
		}
		list.Entries[i] = event
	}
	if view.Filters != nil {
		list.Filters = newVisitorFilterOptions(scope, *view.Filters)
	}
	return list
}

func newVisitorFilterOptions(scope string, filters billing.RequestEventFilterValues) *visitorFilterOptions {
	options := &visitorFilterOptions{ModelCounts: filters.ModelCounts, Models: filters.Models, Executors: filters.Executors,
		Providers: filters.Providers, CredentialOptions: make([]visitorCredentialOption, len(filters.CredentialOptions))}
	for i, option := range filters.CredentialOptions {
		option.Label = visitorCredentialLabel(scope, option.Label)
		options.CredentialOptions[i] = visitorCredentialOption(option)
	}
	return options
}

type visitorErrorList struct {
	SnapshotID      int64                 `json:"snapshot_id,string"`
	ErrorTypeCounts map[string]int        `json:"error_type_counts"`
	Entries         []visitorError        `json:"entries"`
	Total           int                   `json:"total"`
	Filters         *visitorFilterOptions `json:"filter_options,omitempty"`
}

type visitorError struct {
	ID            int64     `json:"id,string"`
	At            time.Time `json:"at"`
	Credential    string    `json:"credential,omitempty"`
	Provider      string    `json:"provider,omitempty"`
	ExecutorType  string    `json:"executor_type,omitempty"`
	UpstreamModel string    `json:"upstream_model,omitempty"`
	BillingModel  string    `json:"billing_model,omitempty"`
	LatencyMS     int64     `json:"latency_ms,omitempty"`
	TTFTMS        int64     `json:"ttft_ms,omitempty"`
	StatusCode    int       `json:"status_code,omitempty"`
	ErrorType     string    `json:"error_type,omitempty"`
	Body          string    `json:"body,omitempty"`
}

func newVisitorErrorList(scope string, view billing.RequestErrorView) visitorErrorList {
	list := visitorErrorList{SnapshotID: view.SnapshotID, ErrorTypeCounts: view.ErrorTypeCounts, Entries: make([]visitorError, len(view.Entries)), Total: view.Total}
	for i, row := range view.Entries {
		list.Entries[i] = visitorError{
			ID: row.ID, At: row.At, Credential: visitorCredentialLabel(scope, row.Credential), Provider: row.Provider, ExecutorType: row.ExecutorType,
			UpstreamModel: row.UpstreamModel, BillingModel: row.BillingModel, LatencyMS: row.LatencyMS, TTFTMS: row.TTFTMS,
			StatusCode: row.StatusCode, ErrorType: row.ErrorType, Body: row.Body,
		}
	}
	if view.Filters != nil {
		list.Filters = newVisitorFilterOptions(scope, view.Filters.RequestEventFilterValues)
		list.Filters.StatusCodes, list.Filters.ErrorTypes = view.Filters.StatusCodes, view.Filters.ErrorTypes
	}
	return list
}

type visitorAnalysis struct {
	Summary           visitorAnalysisSummary   `json:"summary"`
	Trends            visitorAnalysisTrends    `json:"trends"`
	UsageDistribution visitorUsageDistribution `json:"usage_distribution"`
}

type visitorAnalysisSummary struct {
	Requests         int64               `json:"requests"`
	Succeeded        int64               `json:"succeeded"`
	Failed           int64               `json:"failed"`
	SuccessRate      float64             `json:"success_rate"`
	TotalTokens      int64               `json:"total_tokens"`
	InputTokens      int64               `json:"input_tokens"`
	OutputTokens     int64               `json:"output_tokens"`
	CacheReadTokens  int64               `json:"cache_read_tokens"`
	CacheWriteTokens int64               `json:"cache_write_tokens"`
	CacheRate        float64             `json:"cache_rate"`
	Cost             visitorAnalysisCost `json:"cost"`
}

type visitorAnalysisCost struct {
	TotalUSD      float64          `json:"total_usd"`
	InputUSD      float64          `json:"input_usd"`
	CacheReadUSD  float64          `json:"cache_read_usd"`
	CacheWriteUSD float64          `json:"cache_write_usd"`
	OutputUSD     float64          `json:"output_usd"`
	ChargedIn     billing.Currency `json:"charged_in,omitempty"`
}

type visitorAnalysisTrends struct {
	Start               time.Time `json:"start"`
	Requests            []float64 `json:"requests"`
	TotalTokens         []float64 `json:"total_tokens"`
	UncachedInputTokens []float64 `json:"input_tokens"`
	OutputTokens        []float64 `json:"output_tokens"`
	CacheReadTokens     []float64 `json:"cache_read_tokens"`
	CacheWriteTokens    []float64 `json:"cache_write_tokens"`
	TotalCost           []float64 `json:"total_cost"`
}

// APIKeys stays empty: a visitor has only the one key.
type visitorUsageDistribution struct {
	APIKeys     []visitorUsageShare `json:"api_keys"`
	Models      []visitorUsageShare `json:"models"`
	Credentials []visitorUsageShare `json:"credentials"`
}

type visitorUsageShare struct {
	Key              string           `json:"key"`
	Label            string           `json:"label"`
	TotalTokens      int64            `json:"total_tokens"`
	InputTokens      int64            `json:"input_tokens"`
	OutputTokens     int64            `json:"output_tokens"`
	CacheReadTokens  int64            `json:"cache_read_tokens"`
	CacheWriteTokens int64            `json:"cache_write_tokens"`
	Requests         int64            `json:"requests"`
	CostUSD          float64          `json:"cost_usd"`
	ChargedIn        billing.Currency `json:"charged_in,omitempty"`
	Percent          float64          `json:"percent"`
	Filter           string           `json:"filter,omitempty"`
}

func newVisitorAnalysis(scope string, view billing.AnalysisView) visitorAnalysis {
	shares := func(rows []billing.AnalysisComposition, name func(string) string) []visitorUsageShare {
		items := make([]visitorUsageShare, len(rows))
		for i, row := range rows {
			items[i] = visitorUsageShare{Key: name(row.Key), Label: name(row.Label), TotalTokens: row.TotalTokens, InputTokens: row.InputTokens,
				OutputTokens: row.OutputTokens, CacheReadTokens: row.CacheReadTokens, CacheWriteTokens: row.CacheWriteTokens,
				Requests: row.Requests, CostUSD: row.CostUSD, ChargedIn: row.ChargedIn, Percent: row.Percent, Filter: row.Filter}
		}
		return items
	}
	summary := view.Summary
	return visitorAnalysis{
		Summary: visitorAnalysisSummary{
			Requests: summary.Requests, Succeeded: summary.Succeeded, Failed: summary.Failed, SuccessRate: summary.SuccessRate,
			TotalTokens: summary.TotalTokens, InputTokens: summary.InputTokens, OutputTokens: summary.OutputTokens,
			CacheReadTokens: summary.CacheReadTokens, CacheWriteTokens: summary.CacheWriteTokens, CacheRate: summary.CacheRate,
			Cost: visitorAnalysisCost(summary.Cost),
		},
		Trends: visitorAnalysisTrends(view.Trends),
		UsageDistribution: visitorUsageDistribution{
			APIKeys: []visitorUsageShare{},
			Models:  shares(view.UsageDistribution.Models, func(name string) string { return name }),
			Credentials: shares(view.UsageDistribution.Credentials, func(name string) string {
				return visitorCredentialLabel(scope, name)
			}),
		},
	}
}

type visitorSpeed struct {
	Summary visitorSpeedStats        `json:"summary"`
	Trend   []visitorSpeedTrendPoint `json:"trend"`
}

type visitorSpeedStats struct {
	Samples int     `json:"samples"`
	P10     float64 `json:"p10"`
	P25     float64 `json:"p25"`
	P50     float64 `json:"p50"`
	P75     float64 `json:"p75"`
	P90     float64 `json:"p90"`
}

type visitorSpeedTrendPoint struct {
	Time time.Time `json:"time"`
	visitorSpeedStats
}

func newVisitorSpeed(view billing.AnalysisSpeedView) visitorSpeed {
	speed := visitorSpeed{Summary: visitorSpeedStats(view.Summary), Trend: make([]visitorSpeedTrendPoint, len(view.Trend))}
	for i, point := range view.Trend {
		speed.Trend[i] = visitorSpeedTrendPoint{Time: point.Time, visitorSpeedStats: visitorSpeedStats(point.SpeedStats)}
	}
	return speed
}

type visitorModelUsageList struct {
	Models []visitorModelUsage `json:"models"`
}

type visitorModelUsage struct {
	Model            string           `json:"model"`
	Requests         int64            `json:"requests"`
	InputTokens      int64            `json:"input_tokens"`
	OutputTokens     int64            `json:"output_tokens"`
	CacheReadTokens  int64            `json:"cache_read_tokens"`
	CacheWriteTokens int64            `json:"cache_write_tokens"`
	CostUSD          float64          `json:"cost_usd"`
	ChargedIn        billing.Currency `json:"charged_in,omitempty"`
}

func newVisitorModelUsageList(models []billing.ModelUsage) visitorModelUsageList {
	list := visitorModelUsageList{Models: make([]visitorModelUsage, len(models))}
	for i, model := range models {
		list.Models[i] = visitorModelUsage(model)
	}
	return list
}

type visitorSubscription struct {
	Subscription visitorPlan        `json:"subscription"`
	Concurrency  accountConcurrency `json:"concurrency"`
}

// The usage of a shared plan is the pool's, since that is what every key bound to it may still spend.
type visitorPlan struct {
	Name         string              `json:"name,omitempty"`
	SharedQuota  bool                `json:"shared_quota"`
	Unlimited    bool                `json:"unlimited"`
	Blocked      bool                `json:"blocked"`
	RetryAt      time.Time           `json:"retry_at,omitzero"`
	Windows      []visitorPlanWindow `json:"windows"`
	ExpiresAt    time.Time           `json:"expires_at,omitzero"`
	StopOnExpiry bool                `json:"stop_on_expiry,omitempty"`
	Expired      bool                `json:"expired,omitempty"`
}

type visitorPlanWindow struct {
	ID            string               `json:"id"`
	Name          string               `json:"name"`
	PeriodSeconds int64                `json:"period_seconds"`
	CycleAnchorAt time.Time            `json:"cycle_anchor_at,omitzero"`
	Started       bool                 `json:"started"`
	Blocked       bool                 `json:"blocked"`
	StartAt       time.Time            `json:"start_at,omitzero"`
	EndAt         time.Time            `json:"end_at,omitzero"`
	Dimensions    []visitorPlanBalance `json:"dimensions"`
}

type visitorPlanBalance struct {
	Metric      billing.QuotaMetric `json:"metric"`
	Currency    billing.Currency    `json:"currency,omitempty"`
	Limit       json.Number         `json:"limit"`
	Used        json.Number         `json:"used"`
	Remaining   json.Number         `json:"remaining"`
	UsedPercent float64             `json:"used_percent"`
	Blocked     bool                `json:"blocked"`
}

func newVisitorSubscription(key billing.KeyView) visitorSubscription {
	plan := visitorPlan{Name: key.PlanName, SharedQuota: key.SharedQuota, Unlimited: key.Unlimited, Blocked: key.Blocked, RetryAt: key.RetryAt,
		Windows: make([]visitorPlanWindow, len(key.Windows)), ExpiresAt: key.ExpiresAt, StopOnExpiry: key.StopOnExpiry, Expired: key.Expired}
	for i, window := range key.Windows {
		plan.Windows[i] = visitorPlanWindow{ID: window.ID, Name: window.Name, PeriodSeconds: window.PeriodSeconds, CycleAnchorAt: window.CycleAnchorAt,
			Started: window.Started, Blocked: window.Blocked, StartAt: window.StartAt, EndAt: window.EndAt,
			Dimensions: make([]visitorPlanBalance, len(window.Dimensions))}
		for j, balance := range window.Dimensions {
			plan.Windows[i].Dimensions[j] = visitorPlanBalance(balance)
		}
	}
	return visitorSubscription{Subscription: plan, Concurrency: accountConcurrency{Limit: key.ConcurrencyLimit, Current: key.CurrentConcurrency}}
}

type visitorPrice struct {
	ModelID             string                   `json:"model_id"`
	Currency            billing.Currency         `json:"currency,omitempty"`
	InputPer1M          float64                  `json:"input_per_1m"`
	OutputPer1M         float64                  `json:"output_per_1m"`
	CacheReadPer1M      *float64                 `json:"cache_read_per_1m,omitempty"`
	CacheWritePer1M     *float64                 `json:"cache_write_per_1m,omitempty"`
	ImageInputPer1M     *float64                 `json:"image_input_per_1m,omitempty"`
	ImageCacheReadPer1M *float64                 `json:"image_cache_read_per_1m,omitempty"`
	ImageOutputPer1M    *float64                 `json:"image_output_per_1m,omitempty"`
	AudioInputPer1M     *float64                 `json:"audio_input_per_1m,omitempty"`
	AudioCacheReadPer1M *float64                 `json:"audio_cache_read_per_1m,omitempty"`
	AudioOutputPer1M    *float64                 `json:"audio_output_per_1m,omitempty"`
	LongContext         *visitorLongContextPrice `json:"long_context,omitempty"`
	Source              billing.PriceSource      `json:"source"`
	InModels            bool                     `json:"in_models"`
	CustomPriceModelID  string                   `json:"custom_price_model_id,omitempty"`
	Lab                 visitorModelLab          `json:"lab,omitzero"`
}

type visitorLongContextPrice struct {
	ThresholdInputTokens int64    `json:"threshold_input_tokens"`
	InputPer1M           float64  `json:"input_per_1m"`
	OutputPer1M          float64  `json:"output_per_1m"`
	CacheReadPer1M       *float64 `json:"cache_read_per_1m,omitempty"`
	CacheWritePer1M      *float64 `json:"cache_write_per_1m,omitempty"`
}

type visitorModelLab struct {
	ID   string `json:"id"`
	Name string `json:"name"`
}

func newVisitorPrices(rows []billing.PriceRow) []visitorPrice {
	prices := make([]visitorPrice, len(rows))
	for i, row := range rows {
		prices[i] = visitorPrice{ModelID: row.ModelID, Currency: row.Currency, InputPer1M: row.InputPer1M, OutputPer1M: row.OutputPer1M,
			CacheReadPer1M: row.CacheReadPer1M, CacheWritePer1M: row.CacheWritePer1M, ImageInputPer1M: row.ImageInputPer1M,
			ImageCacheReadPer1M: row.ImageCacheReadPer1M, ImageOutputPer1M: row.ImageOutputPer1M,
			AudioInputPer1M: row.AudioInputPer1M, AudioCacheReadPer1M: row.AudioCacheReadPer1M, AudioOutputPer1M: row.AudioOutputPer1M,
			LongContext: (*visitorLongContextPrice)(row.LongContext), Source: row.Source, InModels: row.InModels,
			CustomPriceModelID: row.CustomPriceModelID, Lab: visitorModelLab(row.Lab)}
	}
	return prices
}

type visitorCacheStatus struct {
	SessionID              string    `json:"session_id"`
	TTLSeconds             int64     `json:"ttl_seconds"`
	ExpiresAt              time.Time `json:"expires_at,omitzero"`
	RefreshedAt            time.Time `json:"refreshed_at,omitzero"`
	RefreshedBy            string    `json:"refreshed_by,omitempty"`
	LastRequestAt          time.Time `json:"last_request_at,omitzero"`
	LastKeepaliveAt        time.Time `json:"last_keepalive_at,omitzero"`
	LastKeepaliveCacheRead int64     `json:"last_keepalive_cache_read"`
	LastKeepaliveHit       bool      `json:"last_keepalive_hit"`
	Now                    time.Time `json:"now"`
}
