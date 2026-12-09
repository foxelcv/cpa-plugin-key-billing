package billing

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"regexp"
	"sort"
	"strings"
)

// Moderation trust tiers the plugin may write into CLIProxyAPI's moderation.trust_policy.callers.
// An empty tier means automatic: CLIProxyAPI alone puts a new or recently struck key on
// probation, so the plugin never sends "probation" and never writes "normal" by default
// (a rule with tier normal pins the caller to normal and disables automatic probation).
const (
	GuardTierTrusted = "trusted"
	GuardTierNormal  = "normal"

	GuardSyncSynced  = "synced"
	GuardSyncPending = "pending"
)

var guardProfilePattern = regexp.MustCompile(`^[A-Za-z0-9_-]{1,64}$`)

// GuardRule is one per-key caller rule the plugin owns in CLIProxyAPI.
type GuardRule struct {
	Scope   string
	Tier    string
	Profile string
}

func normalizeGuardTier(tier string) (string, error) {
	switch tier = strings.ToLower(strings.TrimSpace(tier)); tier {
	case "", GuardTierTrusted, GuardTierNormal:
		return tier, nil
	}
	return "", invalidf("Trust tier must be trusted, normal or empty (automatic)")
}

func normalizeGuardProfile(profile string) (string, error) {
	profile = strings.TrimSpace(profile)
	if profile != "" && !guardProfilePattern.MatchString(profile) {
		return "", invalidf("Review profile must be 1 to 64 letters, digits, hyphens or underscores")
	}
	return profile, nil
}

// guardValue is what the host must hold for the key: "" when the key contributes no rule.
// Deleted keys contribute nothing; disabled keys keep their rule so re-enabling needs no sync.
func guardValue(key *KeyState) string {
	if key == nil || (key.GuardTier == "" && key.GuardProfile == "") {
		return ""
	}
	if !key.DeletedAt.IsZero() && !key.Disabled {
		return ""
	}
	return key.GuardTier + "|" + key.GuardProfile
}

func guardSyncState(key *KeyState) string {
	if guardValue(key) == key.GuardSynced {
		return GuardSyncSynced
	}
	return GuardSyncPending
}

// SetKeyGuard sets the trust tier and review profile of existing keys. Empty values
// clear them. The change stays pending until MarkGuardSynced confirms the host holds it.
func (s *Store) SetKeyGuard(scopes []string, tier, profile string) error {
	scopes = normalizeScopes(scopes)
	if len(scopes) == 0 {
		return invalidf("API key identifier is required")
	}
	tier, errTier := normalizeGuardTier(tier)
	if errTier != nil {
		return errTier
	}
	profile, errProfile := normalizeGuardProfile(profile)
	if errProfile != nil {
		return errProfile
	}
	_, err := editConfiguration(s, func(state *State) (struct{}, Changes, error) {
		for _, scope := range scopes {
			if state.Keys[scope] == nil {
				return struct{}{}, Changes{}, notFoundf("API key %q does not exist", scope)
			}
		}
		for _, scope := range scopes {
			state.Keys[scope].GuardTier, state.Keys[scope].GuardProfile = tier, profile
		}
		return struct{}{}, Changes{Keys: scopes}, nil
	})
	return err
}

func guardRulesOf(state *State) []GuardRule {
	var rules []GuardRule
	for scope, key := range state.Keys {
		if guardValue(key) != "" {
			rules = append(rules, GuardRule{Scope: scope, Tier: key.GuardTier, Profile: key.GuardProfile})
		}
	}
	sort.Slice(rules, func(i, j int) bool { return rules[i].Scope < rules[j].Scope })
	return rules
}

// GuardRevision fingerprints a rule set; a sync result only counts for the revision it was planned for.
func GuardRevision(rules []GuardRule) string {
	raw, _ := json.Marshal(rules)
	sum := sha256.Sum256(raw)
	return hex.EncodeToString(sum[:8])
}

// GuardRules returns the plugin's caller rules, ordered by scope, and their revision.
func (s *Store) GuardRules() ([]GuardRule, string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	rules := guardRulesOf(s.state)
	return rules, GuardRevision(rules)
}

// GuardPending counts keys whose host rule differs from the last confirmed sync.
func (s *Store) GuardPending() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	n := 0
	for _, key := range s.state.Keys {
		if key != nil && guardSyncState(key) == GuardSyncPending {
			n++
		}
	}
	return n
}

// MarkGuardSynced records that the host now holds the rules of revision. It returns
// false (and changes nothing) when the rules changed since that revision was planned.
func (s *Store) MarkGuardSynced(revision string) (bool, error) {
	return editConfiguration(s, func(state *State) (bool, Changes, error) {
		if GuardRevision(guardRulesOf(state)) != revision {
			return false, Changes{}, nil
		}
		var changed []string
		for scope, key := range state.Keys {
			if key == nil {
				continue
			}
			if value := guardValue(key); key.GuardSynced != value {
				key.GuardSynced = value
				changed = append(changed, scope)
			}
		}
		sort.Strings(changed)
		return true, Changes{Keys: changed}, nil
	})
}
