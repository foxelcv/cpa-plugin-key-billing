package sqlite

import (
	"path/filepath"
	"testing"
)

func TestMigrateKeySyncedFromV36(t *testing.T) {
	path := filepath.Join(t.TempDir(), "state.db")
	database := openDatabase(t, path)
	if _, err := database.db.Exec(`
		INSERT INTO api_keys(scope, preview, in_config, deleted_at) VALUES
			('live', 'sk-dum…0001', 1, 0), ('deleted', 'sk-dum…0002', 0, 100), ('traffic', 'sk-dum…0003', 0, 0);
		ALTER TABLE api_keys DROP COLUMN synced;
		PRAGMA user_version=36;`); err != nil {
		t.Fatal(err)
	}
	if err := database.Close(); err != nil {
		t.Fatal(err)
	}
	keys := mustLoad(t, openDatabase(t, path)).State.Keys
	if len(keys) != 3 || !keys["live"].Synced || !keys["deleted"].Synced || keys["traffic"].Synced {
		t.Fatalf("keys = %+v", keys)
	}
}
