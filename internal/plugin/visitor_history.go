package plugin

import (
	"time"

	"cpa-key-billing/internal/billing"
)

type visitorUsagePolicy struct {
	Scope         string
	HistoryFrom   time.Time
	ShowEstimates bool
	Mode          string
}

func (a *App) visitorUsage(access viewAccess) visitorUsagePolicy {
	now := a.store.Now()
	from := now.Add(-quotaHistoryRange)
	if !access.APIKey {
		return visitorUsagePolicy{Scope: "", HistoryFrom: from, ShowEstimates: true, Mode: ""}
	}
	mode := billing.NormalizeVisitorHistory(access.Key.VisitorHistory)
	created := access.Key.CreatedAt
	switch mode {
	case billing.VisitorHistoryFull:
		return visitorUsagePolicy{Scope: "", HistoryFrom: from, ShowEstimates: true, Mode: mode}
	case billing.VisitorHistorySinceCreated:
		if created.IsZero() {
			// Legacy row without created_at: keep prior key-scoped behaviour.
			return visitorUsagePolicy{Scope: access.Scope, HistoryFrom: from, ShowEstimates: false, Mode: billing.VisitorHistoryKeyScoped}
		}
		if created.After(from) {
			from = created
		}
		return visitorUsagePolicy{Scope: "", HistoryFrom: from, ShowEstimates: true, Mode: mode}
	default:
		return visitorUsagePolicy{Scope: access.Scope, HistoryFrom: from, ShowEstimates: false, Mode: billing.VisitorHistoryKeyScoped}
	}
}
