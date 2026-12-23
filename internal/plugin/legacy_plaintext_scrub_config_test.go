package plugin

import (
	"database/sql"
	"encoding/json"
	"errors"
	"path/filepath"
	"testing"
)

// The scrub_legacy_plaintext setting from plugin.register reaches the database open:
// off leaves a fresh database without the completion marker, the default (once) records it.
func TestScrubLegacyPlaintextConfigReachesDatabaseOpen(t *testing.T) {
	for _, tc := range []struct {
		name       string
		config     string
		wantMarker bool
	}{
		{"default once", "", true},
		{"explicit once", "scrub_legacy_plaintext: once\n", true},
		{"off", "scrub_legacy_plaintext: off\n", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			app := NewApp()
			app.SetHostCaller(func(method string, _ any) (json.RawMessage, error) {
				return nil, errors.New("unsupported host callback " + method)
			})
			t.Cleanup(app.Shutdown)
			statePath := filepath.Join(t.TempDir(), "state.db")
			configYAML := "enabled: true\nstate_file: \"" + statePath + "\"\n" + tc.config
			request, err := json.Marshal(LifecycleRequest{ConfigYAML: []byte(configYAML)})
			if err != nil {
				t.Fatal(err)
			}
			if _, err := app.HandleMethod(MethodPluginRegister, request); err != nil {
				t.Fatalf("plugin.register error = %v", err)
			}
			raw, err := sql.Open("sqlite3", statePath)
			if err != nil {
				t.Fatal(err)
			}
			defer raw.Close()
			var tables int
			if err := raw.QueryRow(`SELECT count(*) FROM sqlite_master WHERE type = 'table' AND name = 'plugin_maintenance'`).Scan(&tables); err != nil {
				t.Fatal(err)
			}
			if marked := tables == 1; marked != tc.wantMarker {
				t.Fatalf("completion marker table present = %v, want %v", marked, tc.wantMarker)
			}
		})
	}
}
