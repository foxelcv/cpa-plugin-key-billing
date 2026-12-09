package sqlite

import (
	"bytes"
	"path/filepath"
	"testing"

	"cpa-key-billing/internal/billing"
)

func openWithScrub(t *testing.T, path string, mode billing.ScrubLegacyPlaintext) *DB {
	t.Helper()
	database, err := Open(path, nil, OpenOptions{ScrubLegacyPlaintext: mode})
	if err != nil {
		t.Fatalf("Open error = %v", err)
	}
	return database
}

func scrubMarker(t *testing.T, database *DB) (string, bool) {
	t.Helper()
	recorded, err := database.legacyPlaintextScrubRecorded()
	if err != nil {
		t.Fatal(err)
	}
	if !recorded {
		return "", false
	}
	var value string
	if err := database.db.QueryRow(`SELECT value FROM plugin_maintenance WHERE key = ?`, legacyPlaintextScrubMarkerKey).Scan(&value); err != nil {
		t.Fatal(err)
	}
	return value, true
}

func pluginLogMessages(t *testing.T, database *DB) []string {
	t.Helper()
	rows, err := database.db.Query(`SELECT message FROM plugin_logs ORDER BY id`)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	var messages []string
	for rows.Next() {
		var message string
		if err := rows.Scan(&message); err != nil {
			t.Fatal(err)
		}
		messages = append(messages, message)
	}
	return messages
}

// scrub_legacy_plaintext: off never rebuilds the database, so the legacy residue stays.
// Asserting residue > 0 also proves the residue scan can still see plaintext, so the
// zero-residue assertions of TestLegacyPlaintextResidueAfterOpen are not vacuous.
func TestLegacyPlaintextScrubOffLeavesResidue(t *testing.T) {
	for _, sc := range legacyScenarios {
		t.Run(sc.name, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "state.db")
			sc.build(t, path)
			database := openWithScrub(t, path, billing.ScrubLegacyPlaintextOff)
			defer database.Close()
			after := scanResidue(t, path)
			t.Logf("off: after Open (connection open): %s", after)
			if after.hits == 0 {
				t.Fatalf("scrub_legacy_plaintext off must not scrub, but no residue remains: %s", after)
			}
			if _, marked := scrubMarker(t, database); marked {
				t.Fatal("scrub_legacy_plaintext off must not write the completion marker")
			}
		})
	}
}

// Once the completion marker exists, later opens do not rebuild the database again,
// whatever the file still holds.
func TestLegacyPlaintextScrubMarkerPreventsRerun(t *testing.T) {
	path := filepath.Join(t.TempDir(), "state.db")
	legacyScenarios[0].build(t, path)
	database := openWithScrub(t, path, "")
	marker, marked := scrubMarker(t, database)
	if !marked {
		t.Fatal("default (once) scrub did not record its completion marker")
	}
	if err := database.Close(); err != nil {
		t.Fatal(err)
	}

	// Residue appears again after the scrub was recorded: an extra table filled with
	// plaintext keys and dropped on a connection with secure_delete OFF.
	h := rawConn(t, path, "OFF")
	mustExec(t, h, `CREATE TABLE probe_legacy (v TEXT)`)
	tx, err := h.Begin()
	if err != nil {
		t.Fatal(err)
	}
	for i := 0; i < legacyRows; i++ {
		if _, err := tx.Exec(`INSERT INTO probe_legacy VALUES (?)`, legacySecret(i)); err != nil {
			t.Fatal(err)
		}
	}
	if err := tx.Commit(); err != nil {
		t.Fatal(err)
	}
	mustExec(t, h, `DROP TABLE probe_legacy`)
	closeRaw(t, h)
	planted := scanResidue(t, path)
	if planted.hits == 0 {
		t.Fatalf("precondition: planted residue missing: %s", planted)
	}

	database = openWithScrub(t, path, "")
	defer database.Close()
	after := scanResidue(t, path)
	t.Logf("planted after marker: %s; after reopen with marker: %s", planted, after)
	if after.hits == 0 {
		t.Fatalf("the scrub ran again although the completion marker was set (planted %s)", planted)
	}
	if again, _ := scrubMarker(t, database); again != marker {
		t.Fatalf("completion marker changed: %q -> %q", marker, again)
	}
}

// A failed scrub (here: another connection holds the database) keeps the plugin running,
// writes no marker and logs a warning; the next open retries and completes.
func TestLegacyPlaintextScrubFailureRetriesOnNextOpen(t *testing.T) {
	path := filepath.Join(t.TempDir(), "state.db")
	legacyScenarios[2].build(t, path)

	// Another process keeps a read snapshot open: migration and VACUUM still run, but the
	// checkpoint that moves the rebuilt database into the main file cannot complete.
	blocker := rawConn(t, path, "OFF")
	reader, err := blocker.Query(`SELECT scope FROM api_keys`)
	if err != nil {
		t.Fatal(err)
	}
	if !reader.Next() {
		t.Fatal("fixture has no rows")
	}

	database := openWithScrub(t, path, "")
	failed := scanResidue(t, path)
	t.Logf("failed scrub: after Open (connection open): %s", failed)
	if failed.hits == 0 {
		t.Fatal("precondition: the blocked scrub unexpectedly cleared the residue")
	}
	if _, marked := scrubMarker(t, database); marked {
		t.Fatal("a failed scrub must not write the completion marker")
	}
	warned := false
	for _, message := range pluginLogMessages(t, database) {
		if len(message) > 0 && containsAll(message, "Could not scrub", "retries on the next start") {
			warned = true
		}
	}
	if !warned {
		t.Fatalf("no scrub warning in the plugin log: %q", pluginLogMessages(t, database))
	}
	if err := database.Close(); err != nil {
		t.Fatal(err)
	}
	reader.Close()
	closeRaw(t, blocker)

	database = openWithScrub(t, path, "")
	defer database.Close()
	retried := scanResidue(t, path)
	t.Logf("retry: after Open (connection open): %s", retried)
	if retried.hits != 0 {
		t.Fatalf("the next open did not complete the scrub: %s", retried)
	}
	if _, marked := scrubMarker(t, database); !marked {
		t.Fatal("the retried scrub did not record its completion marker")
	}
}

// Not enough free disk space: skip with a warning, no marker; with space, the next open scrubs.
func TestLegacyPlaintextScrubSkipsWhenDiskSpaceIsLow(t *testing.T) {
	path := filepath.Join(t.TempDir(), "state.db")
	legacyScenarios[2].build(t, path)

	original := availableDiskBytes
	availableDiskBytes = func(string) (uint64, bool) { return 1024, true }
	database := openWithScrub(t, path, "")
	availableDiskBytes = original
	skipped := scanResidue(t, path)
	t.Logf("low disk: after Open (connection open): %s", skipped)
	if skipped.hits == 0 {
		t.Fatal("the scrub ran although free disk space was reported insufficient")
	}
	if _, marked := scrubMarker(t, database); marked {
		t.Fatal("a skipped scrub must not write the completion marker")
	}
	if err := database.Close(); err != nil {
		t.Fatal(err)
	}

	database = openWithScrub(t, path, "")
	defer database.Close()
	retried := scanResidue(t, path)
	t.Logf("retry with disk space: after Open (connection open): %s", retried)
	if retried.hits != 0 {
		t.Fatalf("the next open did not complete the scrub: %s", retried)
	}
	if _, marked := scrubMarker(t, database); !marked {
		t.Fatal("the retried scrub did not record its completion marker")
	}
}

func containsAll(s string, parts ...string) bool {
	for _, part := range parts {
		if !bytes.Contains([]byte(s), []byte(part)) {
			return false
		}
	}
	return true
}
