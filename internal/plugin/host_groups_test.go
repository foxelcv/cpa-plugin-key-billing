package plugin

import (
	"encoding/json"
	"net/http"
	"slices"
	"testing"

	"cpa-key-billing/internal/billing"
)

func TestCredentialGroupsRoundTrip(t *testing.T) {
	meta := map[string]any{"credential_group": "a", "credential-groups": []any{"b", "a", ""}}
	if got := credentialGroupsOf(meta); !slices.Equal(got, []string{"a", "b"}) {
		t.Fatalf("groups = %v", got)
	}
	setCredentialGroups(meta, []string{"a"})
	if meta["credential_group"] != "a" || meta["credential-groups"] != nil {
		t.Fatalf("single group meta = %v", meta)
	}
	setCredentialGroups(meta, []string{"a", "c"})
	if got := credentialGroupsOf(meta); !slices.Equal(got, []string{"a", "c"}) {
		t.Fatalf("multi groups = %v", got)
	}
	setCredentialGroups(meta, nil)
	if _, ok := meta["credential_group"]; ok {
		t.Fatalf("empty groups left field: %v", meta)
	}
}

func TestSyncHostGroupsAddsAndRemovesOnlyKeyGroup(t *testing.T) {
	app := newConfiguredApp(t)
	if _, err := app.store.SyncKeys([]string{accountTestKeyA}, false); err != nil {
		t.Fatal(err)
	}
	scope := billing.CallerScope(accountTestKeyA)
	files := map[string]map[string]any{
		"bound-new.json":   {"type": "claude", "access_token": "dummy"},
		"bound-other.json": {"type": "claude", "credential_group": "other"},
		"bound-done.json":  {"type": "claude", "credential_group": "kir"},
		"unbound.json":     {"type": "claude", "credential_group": []any{"kir", "other"}},
	}
	saved := map[string]map[string]any{}
	app.SetHostCaller(func(method string, payload any) (json.RawMessage, error) {
		switch method {
		case hostAuthList:
			list := []map[string]any{}
			for _, name := range []string{"bound-done.json", "bound-new.json", "bound-other.json", "unbound.json"} {
				list = append(list, map[string]any{"id": name, "name": name, "auth_index": name, "type": "claude", "source": "file", "path": "/auths/" + name})
			}
			return json.Marshal(map[string]any{"files": list})
		case hostAuthGet:
			index := payload.(map[string]string)["auth_index"]
			raw, _ := json.Marshal(files[index])
			return json.Marshal(map[string]any{"json": json.RawMessage(raw)})
		case hostAuthSave:
			body := payload.(map[string]any)
			var meta map[string]any
			if err := json.Unmarshal(body["json"].(json.RawMessage), &meta); err != nil {
				t.Fatal(err)
			}
			saved[body["name"].(string)] = meta
			return json.RawMessage(`{}`), nil
		}
		t.Fatalf("unexpected host method %s", method)
		return nil, nil
	})
	refs := []string{
		billing.CredentialFingerprint("bound-new.json"), billing.CredentialFingerprint("bound-other.json"), billing.CredentialFingerprint("bound-done.json"),
	}
	if err := app.store.SetKeyRoutes(scope, billing.RouteBindings{RouteRule: billing.RouteRule{CredentialIDs: refs}}); err != nil {
		t.Fatal(err)
	}

	status := app.hostGroupStatus(ManagementRequest{Body: mustJSONRaw(t, map[string]any{"groups": map[string][]string{scope: {"kir"}}})})
	if status.StatusCode != http.StatusOK {
		t.Fatalf("status = %d %s", status.StatusCode, status.Body)
	}
	var report struct {
		Keys []hostGroupKeyStatus `json:"keys"`
	}
	if err := json.Unmarshal(status.Body, &report); err != nil {
		t.Fatal(err)
	}
	if len(report.Keys) != 1 || len(report.Keys[0].Missing) != 2 || len(report.Keys[0].Extra) != 1 {
		t.Fatalf("report = %+v", report)
	}

	response := app.syncHostGroups(ManagementRequest{Body: mustJSONRaw(t, map[string]any{"scope": scope, "group": "kir"})})
	if response.StatusCode != http.StatusOK {
		t.Fatalf("sync = %d %s", response.StatusCode, response.Body)
	}
	if len(saved) != 3 {
		t.Fatalf("saved %d files: %v", len(saved), saved)
	}
	if saved["bound-new.json"]["credential_group"] != "kir" || saved["bound-new.json"]["access_token"] != "dummy" {
		t.Fatalf("bound-new = %v", saved["bound-new.json"])
	}
	if got := credentialGroupsOf(saved["bound-other.json"]); !slices.Equal(got, []string{"other", "kir"}) {
		t.Fatalf("bound-other groups = %v", got)
	}
	if saved["unbound.json"]["credential_group"] != "other" {
		t.Fatalf("unbound = %v", saved["unbound.json"])
	}
	if _, ok := saved["bound-done.json"]; ok {
		t.Fatal("already-synced file was rewritten")
	}
}
