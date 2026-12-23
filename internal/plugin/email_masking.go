package plugin

import (
	"regexp"
	"slices"
	"strings"

	"cpa-key-billing/internal/messages"
)

var viewEmailToken = regexp.MustCompile(`[\p{L}\p{N}._%+\-]+@[\p{L}\p{N}\-]+(?:\.[\p{L}\p{N}\-]+)*`)

func maskEmails(value string) string {
	return viewEmailToken.ReplaceAllStringFunc(value, maskEmail)
}

func maskEmail(email string) string {
	at := strings.LastIndexByte(email, '@')
	if at <= 0 || at == len(email)-1 {
		return email
	}
	local := []rune(email[:at])
	var masked string
	switch len(local) {
	case 1:
		masked = "*"
	case 2, 3:
		masked = string(local[:1]) + strings.Repeat("*", len(local)-1)
	default:
		masked = string(local[:2]) + strings.Repeat("*", len(local)-3) + string(local[len(local)-1])
	}
	return masked + email[at:]
}

func maskMessage(message messages.Message) messages.Message {
	message.Text = maskEmails(message.Text)
	if len(message.Params) > 0 {
		params := make(map[string]string, len(message.Params))
		for key, value := range message.Params {
			params[key] = maskEmails(value)
		}
		message.Params = params
	}
	return message
}

func maskAPIKeyPayload(payload any) (any, bool) {
	switch value := payload.(type) {
	case accountProfileResponse:
		value.Identity.Label = maskEmails(value.Identity.Label)
		return value, true
	case visitorSubscription:
		value.Subscription.Name = maskEmails(value.Subscription.Name)
		for i := range value.Subscription.Windows {
			value.Subscription.Windows[i].Name = maskEmails(value.Subscription.Windows[i].Name)
		}
		return value, true
	case accountRoutingResponse:
		for i := range value.Credentials {
			value.Credentials[i].Provider = maskEmails(value.Credentials[i].Provider)
			value.Credentials[i].ProviderName = maskEmails(value.Credentials[i].ProviderName)
			value.Credentials[i].Name = maskEmails(value.Credentials[i].Name)
		}
		for i := range value.Warnings {
			value.Warnings[i] = maskEmails(value.Warnings[i])
		}
		for i := range value.WarningMessages {
			value.WarningMessages[i] = maskMessage(value.WarningMessages[i])
		}
		return value, true
	case visitorEventList:
		for i := range value.Entries {
			value.Entries[i].UserAgent = maskEmails(value.Entries[i].UserAgent)
			value.Entries[i].XForwardedFor = maskEmails(value.Entries[i].XForwardedFor)
			value.Entries[i].Credential = maskEmails(value.Entries[i].Credential)
			value.Entries[i].ErrorBody = maskEmails(value.Entries[i].ErrorBody)
			value.Entries[i].Provider = maskEmails(value.Entries[i].Provider)
			value.Entries[i].ExecutorType = maskEmails(value.Entries[i].ExecutorType)
			if execution := value.Entries[i].Execution; execution != nil {
				execution.RequestID = maskEmails(execution.RequestID)
				execution.TraceID = maskEmails(execution.TraceID)
				execution.SessionID = maskEmails(execution.SessionID)
				execution.ParentSessionID = maskEmails(execution.ParentSessionID)
				execution.AccessProvider = maskEmails(execution.AccessProvider)
			}
		}
		maskFilterOptions(value.Filters)
		return value, true
	case visitorErrorList:
		for i := range value.Entries {
			value.Entries[i].Credential = maskEmails(value.Entries[i].Credential)
			value.Entries[i].Body = maskEmails(value.Entries[i].Body)
			value.Entries[i].Provider = maskEmails(value.Entries[i].Provider)
			value.Entries[i].ExecutorType = maskEmails(value.Entries[i].ExecutorType)
		}
		maskFilterOptions(value.Filters)
		return value, true
	case visitorAnalysis:
		for i := range value.UsageDistribution.Credentials {
			value.UsageDistribution.Credentials[i].Key = maskEmails(value.UsageDistribution.Credentials[i].Key)
			value.UsageDistribution.Credentials[i].Label = maskEmails(value.UsageDistribution.Credentials[i].Label)
		}
		return value, true
	case visitorAccountList:
		for i := range value.Files {
			value.Files[i].Name = maskEmails(value.Files[i].Name)
			value.Files[i].Title = maskEmails(value.Files[i].Title)
			value.Files[i].Category = maskEmails(value.Files[i].Category)
			value.Files[i].QuotaReason = maskEmails(value.Files[i].QuotaReason)
			value.Files[i].QuotaReasonMessage = maskMessage(value.Files[i].QuotaReasonMessage)
			maskQuota(value.Files[i].Quota)
		}
		return value, true
	case visitorProviderList:
		for i := range value.Providers {
			value.Providers[i].Provider = maskEmails(value.Providers[i].Provider)
			value.Providers[i].Label = maskEmails(value.Providers[i].Label)
		}
		return value, true
	case *visitorQuota:
		maskQuota(value)
		return value, true
	case []visitorPrice, visitorSpeed:
		return value, true
	default:
		return payload, false
	}
}

func maskFilterOptions(filters *visitorFilterOptions) {
	if filters == nil {
		return
	}
	for i := range filters.CredentialOptions {
		filters.CredentialOptions[i].Label = maskEmails(filters.CredentialOptions[i].Label)
	}
	// These options are sent back as filters, so a masked one would match nothing. The credential options cover them.
	filters.Providers = slices.DeleteFunc(filters.Providers, viewEmailToken.MatchString)
	filters.Executors = slices.DeleteFunc(filters.Executors, viewEmailToken.MatchString)
}

func maskQuota(quota *visitorQuota) {
	if quota == nil {
		return
	}
	quota.Plan = maskEmails(quota.Plan)
	for i := range quota.Quota {
		quota.Quota[i].Label = maskEmails(quota.Quota[i].Label)
		quota.Quota[i].GroupLabel = maskEmails(quota.Quota[i].GroupLabel)
		quota.Quota[i].LabelPrefix = maskEmails(quota.Quota[i].LabelPrefix)
		quota.Quota[i].LabelMessage = maskMessage(quota.Quota[i].LabelMessage)
		quota.Quota[i].GroupMessage = maskMessage(quota.Quota[i].GroupMessage)
	}
}
