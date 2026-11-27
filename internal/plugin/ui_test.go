package plugin

import (
	"bytes"
	"encoding/json"
	"net/http"
	"path"
	"testing"
)

func TestUITemplateInlinesEveryWebAssetOnce(t *testing.T) {
	template, err := uiFiles.ReadFile("web/ui.html")
	if err != nil {
		t.Fatal(err)
	}
	entries, err := uiFiles.ReadDir("web")
	if err != nil {
		t.Fatal(err)
	}
	assets := 0
	for _, entry := range entries {
		name := entry.Name()
		closing := map[string]string{".css": "</style", ".js": "</script"}[path.Ext(name)]
		if entry.IsDir() || closing == "" {
			continue
		}
		assets++
		if count := bytes.Count(template, []byte("/*"+name+"*/")); count != 1 {
			t.Errorf("%s is included %d times", name, count)
		}
		content, err := uiFiles.ReadFile("web/" + name)
		if err != nil {
			t.Fatal(err)
		}
		// Inlined assets must not close their own element early.
		if bytes.Contains(bytes.ToLower(content), []byte(closing)) {
			t.Errorf("%s contains %s", name, closing)
		}
	}
	if markers := len(uiInclude.FindAll(template, -1)); assets == 0 || markers != assets {
		t.Fatalf("template has %d include markers for %d assets", markers, assets)
	}
}

func TestUIMarksAPIKeyOnlyPageWhenConfigured(t *testing.T) {
	marker := []byte(`data-billing-api-key-only="true"`)
	if bytes.Contains(uiHTML, marker) || bytes.Count(uiHTMLAPIKeyOnly, marker) != 1 {
		t.Fatal("API key only marker must appear once, only in the API key only page")
	}
	app, path := newAppWithPriceAndState(t, true)
	serve := func() []byte {
		raw, errHandle := app.handleManagement(mustMarshal(t, ManagementRequest{Method: http.MethodGet, Path: resourceBase + resourceUIPath}))
		if errHandle != nil {
			t.Fatal(errHandle)
		}
		var envelope Envelope
		var response ManagementResponse
		if json.Unmarshal(raw, &envelope) != nil || json.Unmarshal(envelope.Result, &response) != nil || response.StatusCode != http.StatusOK {
			t.Fatalf("ui response = %s", raw)
		}
		return response.Body
	}
	if bytes.Contains(serve(), marker) {
		t.Fatal("default page is marked API key only")
	}
	raw, errHandle := app.HandleMethod(MethodPluginReconfigure, mustMarshal(t, LifecycleRequest{ConfigYAML: []byte(
		"enabled: true\napi_key_only_ui: true\nstate_file: \"" + path + "\"\n",
	)}))
	if errHandle != nil {
		t.Fatal(errHandle)
	}
	decodeResult(t, raw, nil)
	if !bytes.Contains(serve(), marker) {
		t.Fatal("configured page is not marked API key only")
	}
}
