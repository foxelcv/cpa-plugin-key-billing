package sqlite

import (
	"bytes"
	"os"
	"path/filepath"
	"testing"
	"time"

	"cpa-key-billing/internal/billing"
)

func apiKeyColumns(t *testing.T, database *DB) map[string]bool {
	t.Helper()
	rows, err := database.db.Query(`SELECT name FROM pragma_table_info('api_keys')`)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	columns := map[string]bool{}
	for rows.Next() {
		var name string
		if err := rows.Scan(&name); err != nil {
			t.Fatal(err)
		}
		columns[name] = true
	}
	return columns
}

// No column of api_keys may hold a plaintext key (AGENTS.md: never persist plaintext keys).
func TestAPIKeysSchemaHasNoPlaintextColumns(t *testing.T) {
	database := openDatabase(t, filepath.Join(t.TempDir(), "state.db"))
	columns := apiKeyColumns(t, database)
	for _, forbidden := range []string{"restore_secret", "restore_groups_json"} {
		if columns[forbidden] {
			t.Fatalf("api_keys has plaintext column %s", forbidden)
		}
	}
	for _, want := range []string{"guard_tier", "guard_profile", "guard_synced"} {
		if !columns[want] {
			t.Fatalf("api_keys lacks %s", want)
		}
	}
}

func TestMigrateKeyGuardFromV33(t *testing.T) {
	path := filepath.Join(t.TempDir(), "state.db")
	database := openDatabase(t, path)
	if _, err := database.db.Exec(`
		INSERT INTO api_keys(scope, preview, disabled) VALUES('s1', 'sk-dum…0001', 1);
		ALTER TABLE api_keys DROP COLUMN guard_tier;
		ALTER TABLE api_keys DROP COLUMN guard_profile;
		ALTER TABLE api_keys DROP COLUMN guard_synced;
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
	var tier, profile, synced string
	var disabled bool
	if err := database.db.QueryRow(`SELECT guard_tier, guard_profile, guard_synced, disabled FROM api_keys WHERE scope='s1'`).Scan(&tier, &profile, &synced, &disabled); err != nil {
		t.Fatal(err)
	}
	if tier != "" || profile != "" || synced != "" || !disabled {
		t.Fatalf("migrated row: %q %q %q %v", tier, profile, synced, disabled)
	}
}

// A database written by the unreleased schema 34 build carries restore_secret /
// restore_groups_json, possibly with plaintext keys, and tier "probation". The
// migration drops both columns (the plaintext is gone) and turns probation into
// an automatic tier with the strict review profile.
func TestMigrateKeyGuardFromV34DropsPlaintextAndProbation(t *testing.T) {
	path := filepath.Join(t.TempDir(), "state.db")
	database := openDatabase(t, path)
	const plaintext = "sk-dummy-plaintext-0001"
	if _, err := database.db.Exec(`
		ALTER TABLE api_keys ADD COLUMN restore_secret TEXT NOT NULL DEFAULT '';
		ALTER TABLE api_keys ADD COLUMN restore_groups_json TEXT NOT NULL DEFAULT '[]';
		INSERT INTO api_keys(scope, preview, disabled, guard_tier, guard_profile, guard_synced, restore_secret, restore_groups_json)
			VALUES('s1', 'sk-dum…0001', 1, 'probation', '', 'probation|', '` + plaintext + `', '["main"]');
		INSERT INTO api_keys(scope, preview, guard_tier, guard_profile, guard_synced)
			VALUES('s2', 'sk-dum…0002', 'probation', 'light', 'probation|light');
		INSERT INTO api_keys(scope, preview, guard_tier, guard_profile, guard_synced)
			VALUES('s3', 'sk-dum…0003', 'trusted', 'light', 'trusted|light');
		PRAGMA user_version=34;`); err != nil {
		t.Fatal(err)
	}
	if err := database.Close(); err != nil {
		t.Fatal(err)
	}
	if !fileContains(t, path, plaintext) {
		t.Fatal("precondition: the schema 34 fixture must hold the plaintext on disk")
	}
	database = openDatabase(t, path)
	columns := apiKeyColumns(t, database)
	if columns["restore_secret"] || columns["restore_groups_json"] {
		t.Fatalf("plaintext columns survived the migration: %v", columns)
	}
	snap, err := database.Load(time.Time{}, time.Time{})
	if err != nil {
		t.Fatal(err)
	}
	for scope, want := range map[string][3]string{
		"s1": {"", "strict", "probation|"},
		"s2": {"", "light", "probation|light"},
		"s3": {"trusted", "light", "trusted|light"},
	} {
		k := snap.State.Keys[scope]
		if k == nil || k.GuardTier != want[0] || k.GuardProfile != want[1] || k.GuardSynced != want[2] {
			t.Fatalf("%s migrated to %+v, want tier=%q profile=%q synced=%q", scope, k, want[0], want[1], want[2])
		}
	}
	if !snap.State.Keys["s1"].Disabled {
		t.Fatal("disabled flag lost")
	}
	if err := database.Close(); err != nil {
		t.Fatal(err)
	}
	// Re-opening a migrated database is a no-op.
	database = openDatabase(t, path)
	if err := database.Close(); err != nil {
		t.Fatal(err)
	}
	if fileContains(t, path, plaintext) {
		t.Fatal("plaintext key still present in the database files after migration")
	}
}

// fileContains looks for needle in the database file and its WAL/journal siblings.
func fileContains(t *testing.T, path, needle string) bool {
	t.Helper()
	for _, name := range []string{path, path + "-wal", path + "-journal"} {
		raw, err := os.ReadFile(name)
		if os.IsNotExist(err) {
			continue
		}
		if err != nil {
			t.Fatal(err)
		}
		if bytes.Contains(raw, []byte(needle)) {
			return true
		}
	}
	return false
}

func TestKeyGuardFieldsRoundTrip(t *testing.T) {
	path := filepath.Join(t.TempDir(), "state.db")
	database := openDatabase(t, path)
	state := billing.NewState()
	state.Keys["s1"] = &billing.KeyState{Preview: "sk-dum…0001", GuardTier: "trusted", GuardProfile: "light", GuardSynced: "trusted|light", Disabled: true}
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
	if k == nil || k.GuardTier != "trusted" || k.GuardProfile != "light" || k.GuardSynced != "trusted|light" || !k.Disabled {
		t.Fatalf("round trip: %+v", k)
	}
}
