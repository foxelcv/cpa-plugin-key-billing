package sqlite

import (
	"path/filepath"
	"testing"
)

func TestMigrateKeyDisabledFromV32(t *testing.T) {
	path := filepath.Join(t.TempDir(), "state.db")
	database := openDatabase(t, path)
	if _, err := database.db.Exec(`
		INSERT INTO api_keys(scope, preview) VALUES('s1', 'sk-dum…0001');
		ALTER TABLE api_keys DROP COLUMN disabled;
		PRAGMA user_version=32;`); err != nil {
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
	var disabled bool
	if err := database.db.QueryRow(`SELECT disabled FROM api_keys WHERE scope='s1'`).Scan(&disabled); err != nil || disabled {
		t.Fatalf("disabled=%v err=%v", disabled, err)
	}
}
