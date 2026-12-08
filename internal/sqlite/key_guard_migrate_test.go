package sqlite

import (
	"path/filepath"
	"testing"
	"time"

	"cpa-key-billing/internal/billing"
)

func TestMigrateKeyGuardFromV33(t *testing.T) {
	path := filepath.Join(t.TempDir(), "state.db")
	database := openDatabase(t, path)
	if _, err := database.db.Exec(`
		INSERT INTO api_keys(scope, preview, disabled) VALUES('s1', 'sk-dum…0001', 1);
		ALTER TABLE api_keys DROP COLUMN guard_tier;
		ALTER TABLE api_keys DROP COLUMN guard_profile;
		ALTER TABLE api_keys DROP COLUMN guard_synced;
		ALTER TABLE api_keys DROP COLUMN restore_secret;
		ALTER TABLE api_keys DROP COLUMN restore_groups_json;
		PRAGMA user_version=33;`); err != nil {
		t.Fatal(err)
	}
	if err := database.Close(); err != nil {
		t.Fatal(err)
	}
	database = openDatabase(t, path)
	var version int
	if err := database.db.QueryRow("PRAGMA user_version").Scan(&version); err != nil || version != schemaVersion {
		t.Fatalf("version=%d err=%v want %d", version, err, schemaVersion)
	}
	var tier, profile, synced, secret string
	var disabled bool
	if err := database.db.QueryRow(`SELECT guard_tier, guard_profile, guard_synced, restore_secret, disabled FROM api_keys WHERE scope='s1'`).Scan(&tier, &profile, &synced, &secret, &disabled); err != nil {
		t.Fatal(err)
	}
	if tier != "" || profile != "" || synced != "" || secret != "" || !disabled {
		t.Fatalf("migrated row: %q %q %q %q %v", tier, profile, synced, secret, disabled)
	}
}

func TestKeyGuardFieldsRoundTrip(t *testing.T) {
	path := filepath.Join(t.TempDir(), "state.db")
	database := openDatabase(t, path)
	state := billing.NewState()
	state.Keys["s1"] = &billing.KeyState{Preview: "sk-dum…0001", GuardTier: "trusted", GuardProfile: "light", GuardSynced: "trusted|light", RestoreSecret: "sk-dummy-0001", RestoreGroups: []string{"main", "side"}, Disabled: true}
	if err := database.Save(state, billing.Changes{Keys: []string{"s1"}}); err != nil {
		t.Fatal(err)
	}
	if err := database.Close(); err != nil {
		t.Fatal(err)
	}
	database = openDatabase(t, path)
	snap, err := database.Load(time.Time{}, time.Time{})
	if err != nil {
		t.Fatal(err)
	}
	k := snap.State.Keys["s1"]
	if k == nil || k.GuardTier != "trusted" || k.GuardProfile != "light" || k.GuardSynced != "trusted|light" || k.RestoreSecret != "sk-dummy-0001" || len(k.RestoreGroups) != 2 || k.RestoreGroups[1] != "side" {
		t.Fatalf("round trip: %+v", k)
	}
}
