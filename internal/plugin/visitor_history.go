package plugin

import (
	"time"

	"cpa-key-billing/internal/billing"
)

// visitorUsagePolicy is an administrator's choice of what a key's page counts towards an auth file. Everything
// else on that page counts the key's own requests only.
type visitorUsagePolicy struct {
	// Scope is empty where the requests of every key count, which quota estimates need.
	Scope       string
	HistoryFrom time.Time
	// Mode is empty for administrators, who always read the whole account.
	Mode string
}

func (a *App) visitorUsage(access viewAccess) visitorUsagePolicy {
	now := a.store.Now()
	policy := visitorUsagePolicy{HistoryFrom: now.Add(-quotaHistoryRange)}
	if !access.APIKey {
		return policy
	}
	created := access.Key.CreatedAt
	policy.Mode = billing.NormalizeVisitorHistory(access.Key.VisitorHistory)
	if policy.Mode == billing.VisitorHistorySinceCreated && created.IsZero() {
		// Without a creation time there is no telling which of the account's usage the key may see.
		policy.Mode = billing.VisitorHistoryKeyScoped
	}
	switch policy.Mode {
	case billing.VisitorHistorySinceCreated:
		// Even a key from this very moment leaves a range to read.
		if latest := now.Add(-time.Nanosecond); created.After(latest) {
			created = latest
		}
		if created.After(policy.HistoryFrom) {
			policy.HistoryFrom = created
		}
	case billing.VisitorHistoryKeyScoped:
		policy.Scope = access.Scope
	}
	return policy
}

func (p visitorUsagePolicy) countsAccount() bool { return p.Scope == "" }

// from raises the start of a requested range to what the page may show. A range that ended before then is refused,
// unless the key's creation is what limits it: a page with a slow clock asks for such a range, which holds nothing.
func (p visitorUsagePolicy) from(from, to time.Time) time.Time {
	if from.Before(p.HistoryFrom) {
		from = p.HistoryFrom
	}
	if !to.IsZero() && !to.After(from) {
		if p.Mode == billing.VisitorHistorySinceCreated {
			return to.Add(-time.Nanosecond)
		}
		return to
	}
	return from
}
