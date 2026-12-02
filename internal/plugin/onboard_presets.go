package plugin

import (
	"bytes"
	"encoding/json"
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
)

// Onboarding presets ("snapshots") are UI-owned parameter sets for the one-click key setup.
// The plugin only stores them: a JSON file beside the billing database, one per CPA instance.
const (
	routeOnboardPresets      = "/onboard/presets"
	onboardPresetsFile       = "cpa-key-billing-onboard-presets.json"
	onboardPresetsMaxBytes   = 256 << 10
	onboardPresetsMaxEntries = 200
)

var onboardPresetsMu sync.Mutex

type onboardPresets struct {
	Presets   []map[string]any `json:"presets"`
	DefaultID string           `json:"default_id"`
}

func (a *App) onboardPresetsPath() (string, error) {
	if a.store == nil {
		return "", errors.New("billing store is unavailable")
	}
	dir := a.store.DataDir()
	if dir == "" {
		return "", errors.New("billing database is not configured")
	}
	return filepath.Join(dir, onboardPresetsFile), nil
}

func (a *App) getOnboardPresets(_ ManagementRequest) ManagementResponse {
	path, err := a.onboardPresetsPath()
	if err != nil {
		return JSONError(http.StatusServiceUnavailable, "unavailable", err.Error())
	}
	onboardPresetsMu.Lock()
	raw, errRead := os.ReadFile(path)
	onboardPresetsMu.Unlock()
	out := onboardPresets{Presets: []map[string]any{}}
	if errRead != nil {
		if !os.IsNotExist(errRead) {
			return JSONError(http.StatusInternalServerError, "internal_error", "Read onboarding presets: "+errRead.Error())
		}
		return JSONResponse(http.StatusOK, out)
	}
	if errParse := json.Unmarshal(raw, &out); errParse != nil {
		return JSONError(http.StatusInternalServerError, "internal_error", "Parse onboarding presets: "+errParse.Error())
	}
	if out.Presets == nil {
		out.Presets = []map[string]any{}
	}
	return JSONResponse(http.StatusOK, out)
}

func (a *App) putOnboardPresets(req ManagementRequest) ManagementResponse {
	if len(req.Body) > onboardPresetsMaxBytes {
		return JSONError(http.StatusBadRequest, "invalid", "Onboarding presets are too large")
	}
	var in onboardPresets
	decoder := json.NewDecoder(bytes.NewReader(bytes.TrimSpace(req.Body)))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&in); err != nil {
		return JSONError(http.StatusBadRequest, "invalid", "Invalid onboarding presets: "+err.Error())
	}
	if len(in.Presets) > onboardPresetsMaxEntries {
		return JSONError(http.StatusBadRequest, "invalid", "Too many onboarding presets")
	}
	seen := map[string]bool{}
	for _, preset := range in.Presets {
		id, _ := preset["id"].(string)
		name, _ := preset["name"].(string)
		id, name = strings.TrimSpace(id), strings.TrimSpace(name)
		if id == "" || name == "" || len(id) > 64 || len(name) > 100 {
			return JSONError(http.StatusBadRequest, "invalid", "Each preset needs an id and a name")
		}
		if seen[id] {
			return JSONError(http.StatusBadRequest, "invalid", "Duplicate preset id: "+id)
		}
		seen[id] = true
	}
	in.DefaultID = strings.TrimSpace(in.DefaultID)
	if in.Presets == nil {
		in.Presets = []map[string]any{}
	}
	path, err := a.onboardPresetsPath()
	if err != nil {
		return JSONError(http.StatusServiceUnavailable, "unavailable", err.Error())
	}
	raw, _ := json.MarshalIndent(in, "", "  ")
	onboardPresetsMu.Lock()
	defer onboardPresetsMu.Unlock()
	tmp := path + ".tmp"
	if errWrite := os.WriteFile(tmp, raw, 0o600); errWrite != nil {
		return JSONError(http.StatusInternalServerError, "internal_error", "Write onboarding presets: "+errWrite.Error())
	}
	if errRename := os.Rename(tmp, path); errRename != nil {
		_ = os.Remove(tmp)
		return JSONError(http.StatusInternalServerError, "internal_error", "Save onboarding presets: "+errRename.Error())
	}
	return JSONResponse(http.StatusOK, in)
}
