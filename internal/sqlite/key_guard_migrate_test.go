package sqlite

import (
	"bytes"
	"database/sql"
	"os"
	"path/filepath"
	"strings"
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

// The schema 35 migration blanks and drops restore_secret / restore_groups_json, but in
// WAL mode the rewritten pages land in the -wal file, so the main database file keeps
// the old pages holding the plaintext until a checkpoint. The plugin process keeps its
// connection open, so the scrub must be checkpointed before Open returns.
func TestMigrateKeyGuardScrubsPlaintextFromDiskWhileOpen(t *testing.T) {
	path := filepath.Join(t.TempDir(), "state.db")
	database := openDatabase(t, path)
	const plaintext = "sk-dummy-plaintext-open-0001"
	if _, err := database.db.Exec(`
		ALTER TABLE api_keys ADD COLUMN restore_secret TEXT NOT NULL DEFAULT '';
		ALTER TABLE api_keys ADD COLUMN restore_groups_json TEXT NOT NULL DEFAULT '[]';
		INSERT INTO api_keys(scope, preview, disabled, restore_secret, restore_groups_json)
			VALUES('s1', 'sk-dum…0001', 1, '` + plaintext + `', '["` + plaintext + `"]');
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
	for _, name := range []string{path, path + "-wal", path + "-journal"} {
		raw, err := os.ReadFile(name)
		if os.IsNotExist(err) {
			continue
		}
		if err != nil {
			t.Fatal(err)
		}
		if bytes.Contains(raw, []byte(plaintext)) {
			t.Errorf("plaintext key still present in %s while the connection is open after migration", filepath.Base(name))
		}
	}
	var version int
	if err := database.db.QueryRow("PRAGMA user_version").Scan(&version); err != nil || version != schemaVersion {
		t.Fatalf("version=%d err=%v want %d", version, err, schemaVersion)
	}
	if columns := apiKeyColumns(t, database); columns["restore_secret"] || columns["restore_groups_json"] {
		t.Fatalf("plaintext columns survived the migration: %v", columns)
	}
}

// snapshotDatabaseFiles copies the database and its WAL/SHM while connections are open,
// which reproduces the on-disk state left by a process that crashed.
func snapshotDatabaseFiles(t *testing.T, path, target string) {
	t.Helper()
	for _, suffix := range []string{"", "-wal", "-shm"} {
		raw, err := os.ReadFile(path + suffix)
		if os.IsNotExist(err) {
			continue
		}
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(target+suffix, raw, 0o600); err != nil {
			t.Fatal(err)
		}
	}
}

// NOTE (S2-P2): previousBuild below runs the CURRENT initSchema, i.e. the migration with
// secure_delete ON, so it models "scrubbed but not yet checkpointed", not an old build.
// The old build's behaviour (secure_delete OFF, thousands of rows, scan while open) is in
// key_guard_scrub_test.go.
// A previous build that migrated to schema 35 without checkpointing and then crashed
// leaves the stale pages in the main file plus the new pages in the -wal file. Opening
// that database migrates nothing, so the leftover WAL alone must trigger the checkpoint.
func TestOpenCheckpointsLeftoverWALOfAlreadyMigratedDatabase(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "state.db")
	database := openDatabase(t, path)
	const plaintext = "sk-dummy-plaintext-crash-0001"
	if _, err := database.db.Exec(`
		ALTER TABLE api_keys ADD COLUMN restore_secret TEXT NOT NULL DEFAULT '';
		INSERT INTO api_keys(scope, preview, disabled, restore_secret)
			VALUES('s1', 'sk-dum…0001', 1, '` + plaintext + `');
		PRAGMA user_version=34;`); err != nil {
		t.Fatal(err)
	}
	if err := database.Close(); err != nil {
		t.Fatal(err)
	}
	// Keep one connection open so closing the migrating connection does not checkpoint.
	keeper, err := sql.Open("sqlite3", path)
	if err != nil {
		t.Fatal(err)
	}
	defer keeper.Close()
	var one int
	if err := keeper.QueryRow("SELECT 1").Scan(&one); err != nil {
		t.Fatal(err)
	}
	previousBuild, err := connect(path)
	if err != nil {
		t.Fatal(err)
	}
	if err := previousBuild.transact(func(tx *sql.Tx) error {
		_, err := previousBuild.initSchema(tx, nil)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	crashed := filepath.Join(dir, "crashed.db")
	snapshotDatabaseFiles(t, path, crashed)
	if err := previousBuild.Close(); err != nil {
		t.Fatal(err)
	}
	if !fileContains(t, crashed, plaintext) {
		t.Fatal("precondition: the crash snapshot must still hold the plaintext on disk")
	}
	reopened := openDatabase(t, crashed)
	var version int
	if err := reopened.db.QueryRow("PRAGMA user_version").Scan(&version); err != nil || version != schemaVersion {
		t.Fatalf("version=%d err=%v want %d", version, err, schemaVersion)
	}
	for _, name := range []string{crashed, crashed + "-wal"} {
		raw, err := os.ReadFile(name)
		if os.IsNotExist(err) {
			continue
		}
		if err != nil {
			t.Fatal(err)
		}
		if bytes.Contains(raw, []byte(plaintext)) {
			t.Errorf("plaintext key still present in %s after reopening the crash snapshot", filepath.Base(name))
		}
	}
}

// A checkpoint blocked by another connection must not stop the plugin from starting;
// it is reported in the plugin log without any key material.
func TestOpenContinuesWhenPostMigrationCheckpointIsBusy(t *testing.T) {
	path := filepath.Join(t.TempDir(), "state.db")
	database := openDatabase(t, path)
	const plaintext = "sk-dummy-plaintext-busy-0001"
	if _, err := database.db.Exec(`
		ALTER TABLE api_keys ADD COLUMN restore_secret TEXT NOT NULL DEFAULT '';
		INSERT INTO api_keys(scope, preview, disabled, restore_secret)
			VALUES('s1', 'sk-dum…0001', 1, '` + plaintext + `');
		PRAGMA user_version=34;`); err != nil {
		t.Fatal(err)
	}
	if err := database.Close(); err != nil {
		t.Fatal(err)
	}
	reader, err := sql.Open("sqlite3", path)
	if err != nil {
		t.Fatal(err)
	}
	defer reader.Close()
	readTx, err := reader.Begin()
	if err != nil {
		t.Fatal(err)
	}
	defer readTx.Rollback()
	var count int
	if err := readTx.QueryRow("SELECT count(*) FROM api_keys").Scan(&count); err != nil {
		t.Fatal(err)
	}
	database, err = Open(path, nil)
	if err != nil {
		t.Fatalf("Open must not fail when the post-migration checkpoint is busy: %v", err)
	}
	defer database.Close()
	page, err := database.PluginLogsPage(billing.PluginLogQuery{Limit: 10})
	if err != nil {
		t.Fatal(err)
	}
	found := false
	for _, entry := range page.Entries {
		if strings.Contains(entry.Message, "checkpoint") {
			found = true
			if entry.Level != billing.PluginLogError {
				t.Errorf("checkpoint warning level=%s want error", entry.Level)
			}
			if strings.Contains(entry.Message, plaintext) {
				t.Errorf("checkpoint warning leaks key material: %s", entry.Message)
			}
		}
	}
	if !found {
		t.Fatalf("no checkpoint warning in plugin logs: %+v", page.Entries)
	}
}
