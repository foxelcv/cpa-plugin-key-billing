package plugin

import (
	"encoding/json"
	"net/http"
	"slices"
	"sort"
	"strings"

	"cpa-key-billing/internal/billing"
	"cpa-key-billing/internal/messages"
)

// CLIProxyAPI filters upstream credentials by api-key-credential-groups before this plugin's
// routing rules run, so a credential bound to a key here is only reachable when its auth file
// also carries one of the key's credential groups. These endpoints keep the two layers aligned
// through host.auth.get/host.auth.save; the key's group mapping itself is written by the page
// through the host management API, which the plugin cannot reach.

const (
	hostAuthSave         = "host.auth.save"
	routeKeysHostGroups  = "/keys/host-groups"
	routeKeysHostSync    = "/keys/host-groups/sync"
	maxHostGroupNameSize = 128
)

var credentialGroupFields = []string{"credential_group", "credential-group", "credential_groups", "credential-groups"}

// credentialGroupsOf reads every group an auth file declares, in any accepted spelling.
func credentialGroupsOf(metadata map[string]any) []string {
	var groups []string
	add := func(value string) {
		if value = strings.TrimSpace(value); value != "" && !slices.Contains(groups, value) {
			groups = append(groups, value)
		}
	}
	for _, field := range credentialGroupFields {
		switch value := metadata[field].(type) {
		case string:
			add(value)
		case []any:
			for _, item := range value {
				if text, ok := item.(string); ok {
					add(text)
				}
			}
		case []string:
			for _, item := range value {
				add(item)
			}
		}
	}
	return groups
}

// setCredentialGroups writes groups to the canonical credential_group field: a string for one
// group, a list for several, and no field for none.
func setCredentialGroups(metadata map[string]any, groups []string) {
	for _, field := range credentialGroupFields {
		delete(metadata, field)
	}
	switch len(groups) {
	case 0:
	case 1:
		metadata["credential_group"] = groups[0]
	default:
		values := make([]any, len(groups))
		for i, group := range groups {
			values[i] = group
		}
		metadata["credential_group"] = values
	}
}

func validHostGroupName(group string) bool {
	group = strings.TrimSpace(group)
	return group != "" && len(group) <= maxHostGroupNameSize && !strings.ContainsAny(group, "\r\n\t")
}

type hostGroupFile struct {
	Name   string   `json:"name"`
	Email  string   `json:"email,omitempty"`
	Groups []string `json:"groups"`
}

type hostGroupKeyStatus struct {
	Scope string `json:"scope"`
	// Missing lists credentials bound to the key that carry none of its host groups (unreachable).
	Missing []hostGroupFile `json:"missing"`
	// Extra lists credentials that carry the key's group but are not bound to it (filtered out by the plugin).
	Extra []hostGroupFile `json:"extra"`
}

type hostGroupEntry struct {
	file   hostAuthFile
	ref    string
	groups []string
	meta   map[string]any
}

// credentialAllowList returns the key's effective credential allowlist, or nil when the key does
// not restrict credentials by ID (then the host group alone decides and nothing is synced).
func credentialAllowList(decision billing.RoutingDecision) (map[string]struct{}, map[string]struct{}) {
	if len(decision.CredentialIDs) == 0 || len(decision.CredentialProviders) > 0 {
		return nil, nil
	}
	allow := make(map[string]struct{}, len(decision.CredentialIDs))
	for _, ref := range decision.CredentialIDs {
		allow[strings.ToLower(ref)] = struct{}{}
	}
	deny := make(map[string]struct{}, len(decision.DeniedCredentialIDs))
	for _, ref := range decision.DeniedCredentialIDs {
		deny[strings.ToLower(ref)] = struct{}{}
	}
	return allow, deny
}

func (a *App) hostGroupEntries() ([]hostGroupEntry, error) {
	files, err := a.listHostAuthFiles()
	if err != nil {
		return nil, err
	}
	entries := make([]hostGroupEntry, 0, len(files))
	for _, file := range files {
		if file.RuntimeOnly || strings.TrimSpace(file.ID) == "" || strings.TrimSpace(file.AuthIndex) == "" {
			continue
		}
		if credentialSourceFromHost(file) == billing.CredentialSourceAIProviders {
			continue
		}
		meta, errRead := a.readHostAuthFile(file.AuthIndex)
		if errRead != nil {
			return nil, errRead
		}
		entries = append(entries, hostGroupEntry{
			file: file, ref: strings.ToLower(billing.CredentialFingerprint(file.ID)), groups: credentialGroupsOf(meta), meta: meta,
		})
	}
	sort.Slice(entries, func(i, j int) bool { return entries[i].file.ID < entries[j].file.ID })
	return entries, nil
}

func entryFile(entry hostGroupEntry) hostGroupFile {
	name := entry.file.Name
	if name == "" {
		name = entry.file.ID
	}
	groups := entry.groups
	if groups == nil {
		groups = []string{}
	}
	return hostGroupFile{Name: name, Email: entry.file.Email, Groups: groups}
}

func intersects(a, b []string) bool {
	for _, value := range a {
		if slices.Contains(b, value) {
			return true
		}
	}
	return false
}

// hostGroupStatus compares each key's credential bindings with the host groups the page reports.
func (a *App) hostGroupStatus(req ManagementRequest) ManagementResponse {
	var body struct {
		Groups map[string][]string `json:"groups"`
	}
	if errDecode := decodeStrict(req.Body, &body); errDecode != nil {
		return errorResponse(errDecode)
	}
	entries, err := a.hostGroupEntries()
	if err != nil {
		return errorResponse(err)
	}
	scopes := make([]string, 0, len(body.Groups))
	for scope := range body.Groups {
		scopes = append(scopes, scope)
	}
	sort.Strings(scopes)
	result := make([]hostGroupKeyStatus, 0, len(scopes))
	for _, scope := range scopes {
		if _, ok := a.store.KeyViewForScope(scope); !ok {
			continue
		}
		allow, deny := credentialAllowList(a.store.ResolveRouting(scope, "", ""))
		if allow == nil {
			continue
		}
		keyGroups := body.Groups[scope]
		status := hostGroupKeyStatus{Scope: scope, Missing: []hostGroupFile{}, Extra: []hostGroupFile{}}
		for _, entry := range entries {
			_, bound := allow[entry.ref]
			if _, denied := deny[entry.ref]; denied {
				bound = false
			}
			inGroup := len(keyGroups) > 0 && intersects(entry.groups, keyGroups)
			// A key without host groups reaches every credential, so nothing bound is missing.
			if bound && len(keyGroups) > 0 && !inGroup {
				status.Missing = append(status.Missing, entryFile(entry))
			} else if !bound && inGroup {
				status.Extra = append(status.Extra, entryFile(entry))
			}
		}
		result = append(result, status)
	}
	return JSONResponse(http.StatusOK, map[string]any{"keys": result})
}

// syncHostGroups adds group to every auth file bound to the key and removes it from auth files
// that are no longer bound, leaving any other groups on those files untouched.
func (a *App) syncHostGroups(req ManagementRequest) ManagementResponse {
	var body struct {
		Scope string `json:"scope"`
		Group string `json:"group"`
	}
	if errDecode := decodeStrict(req.Body, &body); errDecode != nil {
		return errorResponse(errDecode)
	}
	group := strings.TrimSpace(body.Group)
	if !validHostGroupName(group) {
		return errorResponse(messages.Errorf("Invalid credential group name"))
	}
	if _, ok := a.store.KeyViewForScope(body.Scope); !ok {
		return errorResponse(messages.Errorf("API key not found"))
	}
	added, removed := []string{}, []string{}
	allow, deny := credentialAllowList(a.store.ResolveRouting(body.Scope, "", ""))
	if allow == nil {
		return JSONResponse(http.StatusOK, map[string]any{"group": group, "added": added, "removed": removed, "skipped": true})
	}
	entries, err := a.hostGroupEntries()
	if err != nil {
		return errorResponse(err)
	}
	for _, entry := range entries {
		_, bound := allow[entry.ref]
		if _, denied := deny[entry.ref]; denied {
			bound = false
		}
		has := slices.Contains(entry.groups, group)
		var next []string
		switch {
		case bound && !has:
			next = append(slices.Clone(entry.groups), group)
		case !bound && has:
			next = slices.DeleteFunc(slices.Clone(entry.groups), func(value string) bool { return value == group })
		default:
			continue
		}
		setCredentialGroups(entry.meta, next)
		raw, errMarshal := json.Marshal(entry.meta)
		if errMarshal != nil {
			return errorResponse(errMarshal)
		}
		name := entry.file.Name
		if name == "" {
			name = entry.file.ID
		}
		if _, errSave := a.hostCaller(hostAuthSave, map[string]any{"name": name, "json": json.RawMessage(raw)}); errSave != nil {
			return errorResponse(messages.Errorf("Save auth file %s: %w", name, errSave))
		}
		if bound {
			added = append(added, name)
		} else {
			removed = append(removed, name)
		}
	}
	return JSONResponse(http.StatusOK, map[string]any{"group": group, "added": added, "removed": removed, "skipped": false})
}
