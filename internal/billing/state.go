package billing

import (
	"strings"
	"time"
)

// State holds everything the request path consults without disk; events are queried from the repository.
type State struct {
	// Prices is keyed by NormalizeModelID; each value retains its stored spelling.
	Prices            map[string]CustomPrice
	Plans             []Plan
	Keys              map[string]*KeyState
	Routes            []Route
	ConfigCredentials map[string]ConfigCredential
}

func NewState() *State {
	return &State{
		Prices:            make(map[string]CustomPrice),
		Keys:              make(map[string]*KeyState),
		ConfigCredentials: make(map[string]ConfigCredential),
	}
}

// LongContextPrice replaces the whole request's rates above ThresholdInputTokens; omitted cache prices use
// the tier's input price.
type LongContextPrice struct {
	ThresholdInputTokens int64    `json:"threshold_input_tokens"`
	InputPer1M           float64  `json:"input_per_1m"`
	OutputPer1M          float64  `json:"output_per_1m"`
	CacheReadPer1M       *float64 `json:"cache_read_per_1m,omitempty"`
	CacheWritePer1M      *float64 `json:"cache_write_per_1m,omitempty"`
}

// Visitor history modes control what the API-key usage page shows for auth-file
// usage and quota windows. Empty means VisitorHistorySinceCreated.
const (
	VisitorHistoryFull         = "full"
	VisitorHistorySinceCreated = "since_created"
	VisitorHistoryKeyScoped    = "key_scoped"
)

func NormalizeVisitorHistory(mode string) string {
	switch strings.TrimSpace(mode) {
	case VisitorHistoryFull, VisitorHistorySinceCreated, VisitorHistoryKeyScoped:
		return strings.TrimSpace(mode)
	default:
		return VisitorHistorySinceCreated
	}
}

// KeyState is identified by caller scope. Plaintext keys are never stored, with one
// exception: RestoreSecret holds a key the administrator disabled through the panel,
// which removed it from CLIProxyAPI's api-keys, so that re-enabling can write it back.
// It is cleared as soon as a key-list sync sees the key in CLIProxyAPI again, is never
// serialized into views or logs, and is only returned by the enable endpoint.
type KeyState struct {
	Preview string `json:"preview,omitempty"`
	Label   string `json:"label,omitempty"`
	// InConfig: CPA holds the key. DeletedAt: CPA held it and no longer does. Neither: a principal seen only in
	// traffic, possibly another access provider's, which a key-list sync must never delete. Records are permanent.
	InConfig       bool      `json:"in_config,omitempty"`
	DeletedAt      time.Time `json:"deleted_at,omitzero"`
	CreatedAt      time.Time `json:"created_at,omitzero"`
	VisitorHistory string    `json:"visitor_history,omitempty"`
	// Disabled keys are refused before routing and cannot sign in to the visitor page.
	Disabled      bool   `json:"disabled,omitempty"`
	RestoreSecret string `json:"-"`
	// RestoreGroups are the key's api-key-credential-groups, which CLIProxyAPI prunes
	// together with the key; they are written back with it.
	RestoreGroups []string `json:"-"`
	// GuardTier/GuardProfile are synced into moderation.trust_policy.callers;
	// GuardSynced is the "tier|profile" value CLIProxyAPI last confirmed.
	GuardTier        string        `json:"guard_tier,omitempty"`
	GuardProfile     string        `json:"guard_profile,omitempty"`
	GuardSynced      string        `json:"guard_synced,omitempty"`
	PlanID           string        `json:"plan_id,omitempty"`
	ConcurrencyLimit int           `json:"concurrency_limit,omitempty"`
	RouteBindings    RouteBindings `json:"route_bindings"`
	Cycles           QuotaCycles   `json:"cycles"`
}
