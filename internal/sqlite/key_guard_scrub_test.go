package sqlite

import (
	"bytes"
	"database/sql"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"testing"

	"cpa-key-billing/internal/billing"
)

// Stage-2 review S2-D1 (2026-12-08), theme 2 P1/P2 (reviews/stage2-theme2.md).
//
// These tests model what an installation upgraded from an earlier build can still
// have on disk. The earlier schema 35 migration ran with secure_delete OFF: the
// restore_secret / restore_groups_json cells it blanked and the pages it freed
// keep their old bytes in unallocated space. The current code only checkpoints
// the WAL (c674cb9), which copies pages into the main file but does not clear
// freed space inside them.
//
// S2-D1 is closed by the one-time physical scrub (VACUUM + checkpoint(TRUNCATE)) that
// Open runs by default (scrub_legacy_plaintext: once). The assertions that demand zero
// residual plaintext after Open are enforced; knownGapS2D1 stays as the switch that
// would skip them again if the scrub were reverted.
const knownGapS2D1 = false

const (
	// legacyMarker prefixes every dummy plaintext key in the fixtures; each key
	// is legacyMarker + a six digit row number + padding, so hits are countable.
	legacyMarker = "sk-legacy-plain-"
	// legacyRows is the size of the fixtures: thousands of rows spanning many pages.
	legacyRows = 3000
)

func legacySecret(n int) string {
	return fmt.Sprintf("%s%06d-%s", legacyMarker, n, "abcdefghijklmnopqrstuvwxyz0123456789")
}

// rawConn opens a single raw connection the way the plugin does (WAL), with
// secure_delete forced to the given value, bypassing Open and its migration.
func rawConn(t *testing.T, path, secureDelete string) *sql.DB {
	t.Helper()
	dsn := (&url.URL{Scheme: "file", Path: path, OmitHost: true}).String() +
		"?_busy_timeout=5000&_foreign_keys=on&_journal_mode=WAL&_synchronous=NORMAL&_txlock=immediate"
	handle, err := sql.Open("sqlite3", dsn)
	if err != nil {
		t.Fatal(err)
	}
	handle.SetMaxOpenConns(1)
	handle.SetMaxIdleConns(1)
	handle.SetConnMaxLifetime(0)
	t.Cleanup(func() { _ = handle.Close() })
	if _, err := handle.Exec(`PRAGMA secure_delete = ` + secureDelete); err != nil {
		t.Fatal(err)
	}
	var got string
	if err := handle.QueryRow(`PRAGMA secure_delete`).Scan(&got); err != nil {
		t.Fatal(err)
	}
	want := map[string]string{"OFF": "0", "ON": "1", "FAST": "2"}[secureDelete]
	if got != want {
		t.Fatalf("PRAGMA secure_delete = %s, want %s (%s)", got, want, secureDelete)
	}
	return handle
}

// residue is the fixture plaintext found on disk.
type residue struct {
	hits     int            // occurrences of legacyMarker in all files
	distinct int            // distinct row numbers whose key is still readable
	byFile   map[string]int // hits per file ("db", "wal", "journal")
}

func (r residue) String() string {
	return fmt.Sprintf("%d hits / %d distinct keys (db=%d wal=%d journal=%d)", r.hits, r.distinct, r.byFile["db"], r.byFile["wal"], r.byFile["journal"])
}

// scanResidue counts occurrences of the fixture plaintext in the database file
// and its WAL/journal. Call it while a connection is still open: that is the
// state of the running plugin, and the files must be clean without a close.
func scanResidue(t *testing.T, path string) residue {
	t.Helper()
	out := residue{byFile: map[string]int{}}
	seen := map[string]bool{}
	for kind, name := range map[string]string{"db": path, "wal": path + "-wal", "journal": path + "-journal"} {
		raw, err := os.ReadFile(name)
		if os.IsNotExist(err) {
			continue
		}
		if err != nil {
			t.Fatal(err)
		}
		for rest := raw; ; {
			i := bytes.Index(rest, []byte(legacyMarker))
			if i < 0 {
				break
			}
			out.hits++
			out.byFile[kind]++
			if end := i + len(legacyMarker) + 6; end <= len(rest) {
				seen[string(rest[i:end])] = true
			}
			rest = rest[i+len(legacyMarker):]
		}
	}
	out.distinct = len(seen)
	return out
}

// newCurrentSchemaFile creates an empty database at the current schema, as a build
// without the one-time scrub would leave it (no completion marker).
func newCurrentSchemaFile(t *testing.T, path string) {
	t.Helper()
	database, err := Open(path, nil, OpenOptions{ScrubLegacyPlaintext: billing.ScrubLegacyPlaintextOff})
	if err != nil {
		t.Fatal(err)
	}
	if err := database.Close(); err != nil {
		t.Fatal(err)
	}
}

// fillLegacyColumns adds the unreleased schema 34 plaintext columns and stores
// rows plaintext keys. The connection's secure_delete is OFF, as in an old build.
func fillLegacyColumns(t *testing.T, handle *sql.DB, rows int) {
	t.Helper()
	if _, err := handle.Exec(`
		ALTER TABLE api_keys ADD COLUMN restore_secret TEXT NOT NULL DEFAULT '';
		ALTER TABLE api_keys ADD COLUMN restore_groups_json TEXT NOT NULL DEFAULT '[]';`); err != nil {
		t.Fatal(err)
	}
	tx, err := handle.Begin()
	if err != nil {
		t.Fatal(err)
	}
	for i := 0; i < rows; i++ {
		secret := legacySecret(i)
		if _, err := tx.Exec(`INSERT INTO api_keys(scope, preview, disabled, restore_secret, restore_groups_json) VALUES(?, ?, 1, ?, ?)`,
			fmt.Sprintf("scope-%06d", i), fmt.Sprintf("sk-leg…%04d", i%10000), secret, `["`+secret+`","main"]`); err != nil {
			t.Fatal(err)
		}
	}
	if err := tx.Commit(); err != nil {
		t.Fatal(err)
	}
}

// legacyMigration is the earlier build's schema 35 step: blank and drop the
// plaintext columns on a connection whose secure_delete is OFF (no scrub).
func legacyMigration(t *testing.T, handle *sql.DB) {
	t.Helper()
	if _, err := handle.Exec(`
		UPDATE api_keys SET restore_secret = '';
		UPDATE api_keys SET restore_groups_json = '[]';
		ALTER TABLE api_keys DROP COLUMN restore_secret;
		ALTER TABLE api_keys DROP COLUMN restore_groups_json;
		PRAGMA user_version = ` + fmt.Sprint(schemaVersion) + `;`); err != nil {
		t.Fatal(err)
	}
}

// legacyScenario builds a database file as an earlier build left it and returns
// its path. Every fixture holds legacyRows plaintext keys written with
// secure_delete OFF; the scan precondition (plaintext really is on disk) is
// checked here so a scan that cannot see anything cannot pass silently.
type legacyScenario struct {
	name string
	// minKeys is how many distinct plaintext keys the fixture must show on disk
	// before Open (a migrated-and-closed legacy database keeps only its residue).
	minKeys int
	build   func(t *testing.T, path string)
}

var legacyScenarios = []legacyScenario{
	{
		// An unreleased schema 34 database that the current migration upgrades.
		name:    "schema34 to current migration",
		minKeys: legacyRows,
		build: func(t *testing.T, path string) {
			newCurrentSchemaFile(t, path)
			h := rawConn(t, path, "OFF")
			fillLegacyColumns(t, h, legacyRows)
			mustExec(t, h, `PRAGMA user_version = 34`)
			closeRaw(t, h)
		},
	},
	{
		// Same, but half the rows were deleted earlier (secure_delete OFF), so
		// plaintext also sits in freelist pages the migration never touches.
		name:    "schema34 with earlier deletes to current migration",
		minKeys: legacyRows,
		build: func(t *testing.T, path string) {
			newCurrentSchemaFile(t, path)
			h := rawConn(t, path, "OFF")
			fillLegacyColumns(t, h, legacyRows)
			mustExec(t, h, `DELETE FROM api_keys WHERE CAST(substr(scope, 7) AS INTEGER) % 2 = 1`)
			mustExec(t, h, `PRAGMA user_version = 34`)
			closeRaw(t, h)
		},
	},
	{
		// An earlier build migrated to schema 35 with secure_delete OFF and shut
		// down cleanly; the WAL is gone, so nothing triggers a checkpoint on open.
		name:    "legacy schema35 migration, clean shutdown",
		minKeys: legacyRows / 3,
		build: func(t *testing.T, path string) {
			newCurrentSchemaFile(t, path)
			h := rawConn(t, path, "OFF")
			fillLegacyColumns(t, h, legacyRows)
			legacyMigration(t, h)
			closeRaw(t, h)
		},
	},
	{
		// The same migration followed by a crash: the main file and the WAL as
		// they are on disk while the old process still held its connection.
		name:    "legacy schema35 migration, crash with WAL",
		minKeys: legacyRows,
		build: func(t *testing.T, path string) {
			live := path + ".live"
			newCurrentSchemaFile(t, live)
			h := rawConn(t, live, "OFF")
			fillLegacyColumns(t, h, legacyRows)
			legacyMigration(t, h)
			snapshotDatabaseFiles(t, live, path)
			closeRaw(t, h)
		},
	},
}

func mustExec(t *testing.T, h *sql.DB, query string) {
	t.Helper()
	if _, err := h.Exec(query); err != nil {
		t.Fatalf("%s: %v", query, err)
	}
}

func closeRaw(t *testing.T, h *sql.DB) {
	t.Helper()
	if err := h.Close(); err != nil {
		t.Fatal(err)
	}
}

// The fixtures are valid: every scenario starts with the plaintext on disk (at
// scale), and a fixture built with secure_delete ON would not (control).
func TestLegacyWipeFixturesHoldPlaintextOnDisk(t *testing.T) {
	for _, sc := range legacyScenarios {
		t.Run(sc.name, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "state.db")
			sc.build(t, path)
			before := scanResidue(t, path)
			if before.distinct < sc.minKeys {
				t.Fatalf("precondition: only %s on disk, want the fixture's plaintext (>= %d keys)", before, sc.minKeys)
			}
			t.Logf("before Open: %s", before)
		})
	}
}

// What the current code (migration with secure_delete ON, c674cb9 checkpoint)
// leaves on disk, measured while the plugin's connection is open.
//
//   - The WAL must hold no plaintext: this is what c674cb9 guarantees and it
//     must pass today at thousands of rows.
//   - Unallocated page space must hold none either: this is the S2-D1 known gap,
//     so that assertion is skipped (with the numbers) while knownGapS2D1 is true
//     and fails the test once it is closed without flipping the flag.
//   - Control: one VACUUM plus checkpoint(TRUNCATE) clears everything while the
//     connection stays open, so a zero here is reachable and the scan is sound.
func TestLegacyPlaintextResidueAfterOpen(t *testing.T) {
	for _, sc := range legacyScenarios {
		t.Run(sc.name, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "state.db")
			sc.build(t, path)
			before := scanResidue(t, path)
			if before.distinct < sc.minKeys {
				t.Fatalf("precondition: only %s on disk, want >= %d keys", before, sc.minKeys)
			}

			database := openDatabase(t, path) // stays open while scanning
			after := scanResidue(t, path)
			t.Logf("before Open: %s", before)
			t.Logf("after  Open (connection open): %s", after)

			var version int
			if err := database.db.QueryRow("PRAGMA user_version").Scan(&version); err != nil || version != schemaVersion {
				t.Fatalf("version=%d err=%v want %d", version, err, schemaVersion)
			}
			var rowsLeft int
			if err := database.db.QueryRow(`SELECT count(*) FROM api_keys`).Scan(&rowsLeft); err != nil || rowsLeft == 0 {
				t.Fatalf("api_keys rows=%d err=%v; the migration must keep the key rows", rowsLeft, err)
			}
			if columns := apiKeyColumns(t, database); columns["restore_secret"] || columns["restore_groups_json"] {
				t.Fatalf("plaintext columns survived: %v", columns)
			}

			t.Run("no plaintext in the WAL", func(t *testing.T) {
				if n := after.byFile["wal"]; n != 0 {
					t.Fatalf("the WAL still holds plaintext after Open: %s", after)
				}
			})

			t.Run("no plaintext in unallocated pages (S2-D1 known gap)", func(t *testing.T) {
				if after.hits == 0 {
					if knownGapS2D1 {
						t.Fatal("S2-D1 looks fixed: set knownGapS2D1 = false so this assertion is enforced")
					}
					return
				}
				if knownGapS2D1 {
					t.Skipf("known gap S2-D1: %s remain after Open", after)
				}
				t.Fatalf("plaintext survives in the database file after Open: %s", after)
			})

			t.Run("control: VACUUM and checkpoint clear it while open", func(t *testing.T) {
				mustExec(t, database.db, `VACUUM`)
				var busy, logFrames, checkpointed int
				if err := database.db.QueryRow(`PRAGMA wal_checkpoint(TRUNCATE)`).Scan(&busy, &logFrames, &checkpointed); err != nil || busy != 0 {
					t.Fatalf("checkpoint busy=%d err=%v", busy, err)
				}
				cleaned := scanResidue(t, path)
				t.Logf("after VACUUM + checkpoint(TRUNCATE), connection open: %s", cleaned)
				if cleaned.hits != 0 {
					t.Fatalf("VACUUM did not clear the plaintext: %s", cleaned)
				}
				if err := database.Close(); err != nil {
					t.Fatal(err)
				}
				if closed := scanResidue(t, path); closed.hits != 0 {
					t.Fatalf("plaintext back after close: %s", closed)
				}
			})
		})
	}
}
