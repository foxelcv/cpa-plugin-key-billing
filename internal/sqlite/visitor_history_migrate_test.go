package sqlite

import (
	"path/filepath"
	"testing"
)

func TestMigrateVisitorHistoryFromV31(t *testing.T) {
	path := filepath.Join(t.TempDir(), "state.db")
	database := openDatabase(t, path)
	if _, err := database.db.Exec(`
		INSERT INTO api_keys(scope, preview, created_at, visitor_history)
		VALUES('s1', 'sk-dum…0001', 0, '')
		ON CONFLICT(scope) DO UPDATE SET preview=excluded.preview, created_at=0, visitor_history='';
		INSERT INTO request_events(at, scope) VALUES(1000, 's1');
		ALTER TABLE api_keys DROP COLUMN created_at;
		ALTER TABLE api_keys DROP COLUMN visitor_history;
		PRAGMA user_version=31;`); err != nil {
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
	var createdAt int64
	var history string
	if err := database.db.QueryRow(`SELECT created_at, visitor_history FROM api_keys WHERE scope='s1'`).Scan(&createdAt, &history); err != nil {
		t.Fatal(err)
	}
	if createdAt != 1000 || history != "since_created" {
		t.Fatalf("created_at=%d history=%q", createdAt, history)
	}
}
