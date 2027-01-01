const CONCURRENCY_OPTIONS = [0, 1, 2, 3, 5, 10, 20, 50];

const VISITOR_HISTORY_OPTIONS = [
  { value: "since_created", label: "ui.visitor_history_since_created" },
  { value: "full", label: "ui.visitor_history_full" },
  { value: "key_scoped", label: "ui.visitor_history_key_scoped" }
];

async function saveVisitorHistory(view, mode) {
  await submitKeyChange(view.scope, async () => {
    await mutateAdmin("POST", "/keys/visitor-history", { scope: view.scope, visitor_history: mode });
    notify(m("ui.visitor_history_updated"));
  });
}

async function saveKeyDisabled(view, disabled) {
  await submitKeyChange(view.scope, async () => {
    await writeKeysDisabled([view.scope], disabled);
    renderPage();
    notify(m(disabled ? "ui.api_key_disabled_notice" : "ui.api_key_enabled_notice"));
  });
}

// Disabling has two halves: the plugin's flag refuses the key before routing, and CLIProxyAPI's
// access.disabled-api-keys refuses it at authentication, before moderation, while it stays configured with its
// credential groups and billing state. Both orders fail closed: the plugin flag is set before the host write on
// disable and cleared after it on enable. Only this page sees the plaintext (from CLIProxyAPI); the plugin never does.
async function writeKeysDisabled(scopes, disabled) {
  if (disabled) await writeAdmin("POST", "/keys/disabled", { scopes, disabled: true });
  try {
    await writeHostKeysDisabled(scopes, disabled);
    await plugin("POST", "/keys/disabled/host", { scopes, disabled, ok: true }, { command: true });
  } catch (error) {
    if (error instanceof StaleRequestError || error instanceof AuthError) throw error;
    const unsupported = hostLacksDisabledKeys(error);
    const detail = String(error?.message || error || "").slice(0, 500);
    await plugin(
      "POST",
      "/keys/disabled/host",
      { scopes, disabled, ok: false, unsupported, error: unsupported ? "" : detail },
      { command: true }
    ).catch(() => {});
    if (unsupported) notify(m("backend.this_cliproxyapi_version_cannot_disable_api_keys_in_place"), "warning");
    else if (disabled) notify(m("ui.api_key_host_disable_failed_value", { v0: detail }), "warning");
    else throw new UIError(m("ui.api_key_host_enable_failed_value", { v0: detail }));
  }
  if (!disabled) await writeAdmin("POST", "/keys/disabled", { scopes, disabled: false });
}

const HOST_ACCESS_PATH = "/v8/management/config/access";
const HOST_DISABLED_KEYS_PATH = HOST_ACCESS_PATH + "/disabled-api-keys";

// CLIProxyAPI builds without access.disabled-api-keys refuse the field (strict v8 validation) and save nothing.
function hostLacksDisabledKeys(error) {
  if (error?.status === 404) return true;
  const detail = String(error?.payload?.message || "");
  return error?.status === 400 && error?.payload?.error === "invalid_config" && /disabled-api-keys|field access not found/.test(detail);
}

// Adds or removes only the selected keys in access.disabled-api-keys; every other entry is kept as is.
async function writeHostKeysDisabled(scopes, disabled) {
  const selected = new Set(scopes);
  for (let attempt = 0; attempt < 2; attempt++) {
    const current = await api("GET", HOST_ACCESS_PATH, null, { withETag: true, command: true });
    const access = current.payload || {};
    const keys = [];
    for (const raw of access["api-keys"] || []) {
      const key = String(raw).trim();
      if (key && selected.has(await callerScope(key))) keys.push(key);
    }
    const before = (access["disabled-api-keys"] || []).map((key) => String(key).trim()).filter(Boolean);
    const next = disabled ? [...new Set([...before, ...keys])] : before.filter((key) => !keys.includes(key));
    if (next.length === before.length && next.every((key, i) => key === before[i])) return;
    const headers = current.etag ? { "If-Match": current.etag } : {};
    try {
      if (next.length) await api("PUT", HOST_DISABLED_KEYS_PATH, next, { headers, command: true });
      else await api("DELETE", HOST_DISABLED_KEYS_PATH, null, { headers, command: true });
      return;
    } catch (error) {
      if (error.status === 412 && attempt === 0) continue; // configuration changed underneath us: re-read once
      throw error;
    }
  }
}

const HOST_KEY_GROUPS = "api-key-credential-groups";

// Applies change(access) to the current access section. The write holds only for the version that was read.
async function updateHostAccess(change) {
  for (let attempt = 0; ; attempt++) {
    const current = await api("GET", HOST_ACCESS_PATH, null, { withETag: true, command: true });
    if (!current.etag) throw new UIError(m("ui.invalid_server_response"));
    const write = change(current.payload || {});
    if (!write) return;
    try {
      await api(write.method, HOST_ACCESS_PATH, write.body, { headers: { "If-Match": current.etag }, command: true });
      return;
    } catch (error) { if (error.status !== 412 || attempt) throw error; }
  }
}

async function addHostAPIKey(key) {
  if (!(await managementV8())) return api("PATCH", "/v0/management/api-keys", { old: key, new: key });
  return updateHostAccess((access) => {
    const keys = access["api-keys"] || [];
    return keys.some((value) => String(value).trim() === key) ? null : { method: "PATCH", body: { "api-keys": [...keys, key] } };
  });
}

// v0 drops a removed key's credential groups and disabled mark by itself. v8 stores what it is given, so all
// three leave in one write; otherwise a re-added key would silently get its old restrictions back.
async function removeHostAPIKeys(values) {
  if (!values.length) return;
  if (!(await managementV8())) {
    for (const value of values) await api("DELETE", "/v0/management/api-keys?value=" + encodeURIComponent(value), null);
    return;
  }
  const kept = (value) => !values.includes(String(value).trim());
  await updateHostAccess((access) => {
    const body = { ...access, "api-keys": (access["api-keys"] || []).filter(kept) };
    if (body["disabled-api-keys"]) body["disabled-api-keys"] = body["disabled-api-keys"].filter(kept);
    if (body[HOST_KEY_GROUPS])
      body[HOST_KEY_GROUPS] = Object.fromEntries(Object.entries(body[HOST_KEY_GROUPS]).filter(([key]) => kept(key)));
    return { method: "PUT", body };
  });
}

// A host without credential groups has none. Other failures must surface: read as "no groups", a sync would overwrite them.
async function fetchHostKeyGroups() {
  const readLegacy = async () => {
    try { return (await api("GET", "/v0/management/" + HOST_KEY_GROUPS, null))?.[HOST_KEY_GROUPS]; } catch (error) {
      if (error.status !== 404) throw error;
      return {};
    }
  };
  const { payload } = await readManagement("config/access/" + HOST_KEY_GROUPS, readLegacy, { unset: {} });
  return payload || {};
}

// PATCH merges objects, so the other keys' groups stay as they are.
async function setHostKeyGroups(key, groups) {
  if (await managementV8()) return api("PATCH", HOST_ACCESS_PATH, { [HOST_KEY_GROUPS]: { [key]: groups } }, { command: true });
  return api("PATCH", "/v0/management/" + HOST_KEY_GROUPS, { key, groups });
}

// CLIProxyAPI owns the keys, so they leave its configuration first (which also drops their credential
// groups); the plugin then marks them deleted at once, keeping history so a re-added key is restored.
async function deleteAPIKeys(views) {
  const scopes = new Set(views.map((view) => view.scope));
  const values = [];
  for (const value of await fetchConfiguredAPIKeys()) { if (scopes.has(await callerScope(value))) values.push(value.trim()); }
  await removeHostAPIKeys(values);
  return writeAdmin("POST", "/keys/delete", { scopes: [...scopes] });
}

function confirmKeyDeletion(views, save) {
  const title = views.length === 1 ? m("ui.delete_api_key") : m("ui.delete_api_key_batch", { count: views.length });
  return openActionDialog(title, m("ui.delete_api_key_note"), undefined, save, m("ui.delete"));
}

function deleteSelectedKeys(keys) {
  return confirmKeyDeletion(keys, () =>
    keySelection.run(keys, (_, group) => deleteAPIKeys(group), { groupBy: () => "delete", success: m("ui.api_key_deleted_notice") })
  );
}

function setSelectedDisabled(keys, disabled) {
  return keySelection.run(
    keys,
    (_, group) => writeKeysDisabled(group.map((key) => key.scope), disabled),
    { groupBy: () => "disabled", keepSelection: true, success: m(disabled ? "ui.api_key_disabled_notice" : "ui.api_key_enabled_notice") }
  );
}

const CUSTOM_CONCURRENCY = "__custom__";
const CALLER_SCOPE_SALT = "cli-proxy-api:caller-scope:v1\u0000";

const KEY_FILTERS = {
  search: searchFilter("key-search"),
  deleted: { id: "key-deleted", label: m("ui.deleted"), icon: "trash-2", toggle: true }
};

const keySelection = createTableSelection({
  id: (key) => key.scope,
  label: (key) => apiKeyIdentity(key).primary,
  eligible: (key) => !key.deleted_at,
  context: () => filterSnapshot(false, Object.values(KEY_FILTERS)),
  render: renderKeys,
  actions: renderKeySelectionActions,
  busy: () => adminUIState.keySubmissions.size > 0
});

function callerScope(key) { return sha256Hex(CALLER_SCOPE_SALT + key.trim()); }

// A complete API key finds its row through its scope, which hashing yields a moment after the term changes.
const keySearch = { term: "", scope: "" };

function filteredKeys() {
  const term = filterValue(false, KEY_FILTERS.search).trim();
  if (keySearch.term !== term) {
    Object.assign(keySearch, { term, scope: "" });
    if (term)
      callerScope(term).then((scope) => {
        if (keySearch.term !== term) return;
        keySearch.scope = scope;
        renderKeys();
        renderToolbar();
      });
  }
  const deleted = filterValue(false, KEY_FILTERS.deleted);
  return resources.admin.keys.value.filter(
    (view) =>
      !!view.deleted_at === deleted &&
      (view.scope === keySearch.scope ||
        matchesTerm([apiKeyIdentity(view).text, view.plan_name, view.scope].filter(Boolean).join(" "), term))
  );
}

async function configuredAPIKey(view) {
  for (const value of await fetchConfiguredAPIKeys()) { if ((await callerScope(value)) === view.scope) return value.trim(); }
  throw new UIError(m("ui.this_api_key_no_longer_exists_refresh_the_list"));
}

async function saveConcurrency(view, raw) {
  const limit = concurrencyLimit(raw);
  await submitKeyChange(view.scope, async () => {
    await mutateAdmin("POST", "/keys/concurrency", { scope: view.scope, concurrency_limit: limit });
    notify(limit ? m("ui.concurrency_limit_updated_to_value", { v0: limit }) : m("ui.concurrency_limit_removed"));
  });
}

function concurrencyLimit(raw) {
  const value = String(raw ?? "").trim();
  const limit = Number(value);
  if (!/^\d+$/.test(value) || !Number.isSafeInteger(limit) || limit > 10000)
    throw new UIError(m("ui.concurrency_limit_must_be_an_integer_from_0_to_10000"));
  return limit;
}

function writeKeyPlan(scope, planID) {
  return writeAdmin("POST", planID ? "/keys/bind" : "/keys/unbind", { scope, ...(planID ? { plan_id: planID } : {}) });
}

function renderKeySelectionActions(keys) {
  const plans = resources.admin.plans.value;
  return [
    keySelection.action(m("ui.reset_quota"), keys.filter((key) => !key.unlimited), resetSelectedKeys),
    keySelection.select(
      m("ui.subscription_plans"),
      [
        el("option", { value: "", text: m("ui.unlimited") }),
        ...(plans || []).map((plan) => el("option", { value: plan.id, text: plan.name || plan.id }))
      ],
      (planID) =>
        keySelection.run(keys, (key) => writeKeyPlan(key.scope, planID), {
          keepSelection: true,
          success: m("ui.subscription_plan_updated")
        }),
      !plans
    ),
    keySelection.select(
      m("ui.concurrency_limit"),
      [
        ...CONCURRENCY_OPTIONS.map((limit) => el("option", { value: String(limit), text: limit === 0 ? m("ui.unlimited") : String(limit) })
        ),
        el("option", { value: CUSTOM_CONCURRENCY, text: m("ui.enter_manually") })
      ],
      (value) =>
        value === CUSTOM_CONCURRENCY
          ? openActionDialog(m("ui.set_concurrency_limit"), m("ui.enter_an_integer_from_0_to_10000_use_0_for_unlimited"), "0", (raw) =>
              setSelectedConcurrency(keys, raw)
            )
          : setSelectedConcurrency(keys, value)
    ),
    keySelection.action(
      m("ui.disable_api_key"),
      keys.filter((key) => !key.disabled),
      (selected) =>
        openActionDialog(m("ui.disable_api_key_batch", { count: selected.length }), m("ui.disable_api_key_note"), undefined, () =>
          setSelectedDisabled(selected, true)
        )
    ),
    keySelection.action(m("ui.enable_api_key"), keys.filter((key) => key.disabled), (selected) => setSelectedDisabled(selected, false)),
    keySelection.action(m("ui.delete_api_key"), keys, deleteSelectedKeys, true),
    keySelection.action(m("ui.routing_rules"), keys, (selected) =>
      editKeyRoutes(selected, async (bindings) => {
        await keySelection.run(selected, (key) => writeAdmin("PUT", "/keys/routes", { scope: key.scope, bindings }), {
          success: m("ui.api_key_routing_rules_saved")
        });
        await syncKeyHostGroups(selected, bindings);
      })
    )
  ];
}

function setSelectedConcurrency(keys, raw) {
  const limit = concurrencyLimit(raw);
  return keySelection.run(keys, (key) => writeAdmin("POST", "/keys/concurrency", { scope: key.scope, concurrency_limit: limit }), {
    keepSelection: true,
    success: limit ? m("ui.concurrency_limit_updated_to_value", { v0: limit }) : m("ui.concurrency_limit_removed")
  });
}

function resetSelectedKeys(keys) {
  const note = quotaResetNote(keys);
  return openActionDialog(m("ui.batch_reset_subscription_quota", { count: keys.length }), note, undefined, () =>
    keySelection.run(keys, (_, group) => writeAdmin("POST", "/keys/reset", { mode: "all", scopes: group.map((key) => key.scope) }), {
      groupBy: () => "reset",
      success: m("ui.subscription_quota_reset")
    })
  );
}

async function submitKeyChange(scope, save) {
  const owner = adminUIState;
  if (owner.keySubmissions.has(scope)) return;
  owner.keySubmissions.add(scope);
  renderKeys();
  try { await save(); } finally {
    owner.keySubmissions.delete(scope);
    if (owner === adminUIState) renderKeys();
  }
}

function renderKeys() {
  if (currentRole !== "admin" || currentTab !== "keys") return false;
  closeHoverTooltip();
  if (renderDataPending($("keys-body"), [resources.admin.keys], m("ui.loading"), "empty section-loading")) return;
  refreshHostGroupReport();
  refreshGuardSync();
  const plans = resources.admin.plans.value;
  renderCollection($("keys-body"), filteredKeys(), {
    selection: keySelection,
    headers: [
      "",
      "API Key",
      m("ui.subscription_plans"),
      m("ui.routing_rules"),
      m("ui.concurrency_limit"),
      m("ui.visitor_history"),
      m("ui.guard_column"),
      m("ui.subscription_quota"),
      m("ui.status"),
      m("ui.actions")
    ],
    render: (view, index) => {
      const deleted = !!view.deleted_at;
      const saving = adminUIState.keySubmissions.has(view.scope) || keySelection.running;
      const name = apiKeyIdentity(view).primary;
      const select = el(
        "ui-select",
        {
          class: "key-plan-select",
          searchable: true,
          name: "plan_id",
          disabled: deleted || saving || !plans,
          "data-tip": !plans ? resources.admin.plans.error || m("ui.loading_subscription_plans") : null,
          "aria-label": m("ui.subscription_plan_for_value", { v0: name }),
          onchange: (event) =>
            guard(async () => {
              const planID = event.target.value;
              event.target.value = view.plan_id || "";
              await submitKeyChange(view.scope, async () => {
                await writeKeyPlan(view.scope, planID);
                notify(m("ui.subscription_plan_updated"));
              });
            })
        },
        el("option", { value: "", text: m("ui.unlimited") }),
        view.plan_id && !(plans || []).some((plan) => plan.id === view.plan_id)
          ? el("option", { value: view.plan_id, selected: true, text: displayLabel(view.plan_name || view.plan_id) })
          : null,
        (plans || []).map((plan) => el("option", { value: plan.id, selected: plan.id === view.plan_id }, displayLabel(plan.name || plan.id))
        )
      );

      const usage = renderQuotaWindows(view);

      const currentConcurrencyLimit = Number(view.concurrency_limit || 0);
      const concurrencyValues = CONCURRENCY_OPTIONS.includes(currentConcurrencyLimit)
        ? CONCURRENCY_OPTIONS
        : [...CONCURRENCY_OPTIONS, currentConcurrencyLimit].sort((a, b) => a - b);
      const concurrencySelect = el(
        "ui-select",
        {
          "aria-label": m("ui.maximum_concurrent_requests_for_value", { v0: name }),
          disabled: deleted || saving,
          onchange: (event) =>
            guard(async () => {
              const value = event.target.value;
              event.target.value = String(currentConcurrencyLimit);
              if (value === CUSTOM_CONCURRENCY) {
                openActionDialog(
                  m("ui.set_concurrency_limit"),
                  m("ui.enter_an_integer_from_0_to_10000_use_0_for_unlimited"),
                  String(currentConcurrencyLimit),
                  (raw) => saveConcurrency(view, raw)
                );
                return;
              }
              await saveConcurrency(view, value);
            })
        },
        concurrencyValues.map((limit) =>
          el("option", {
            value: String(limit),
            selected: limit === currentConcurrencyLimit,
            text: limit === 0 ? m("ui.unlimited") : String(limit)
          })
        ),
        el("option", { value: CUSTOM_CONCURRENCY, text: m("ui.enter_manually") })
      );
      const concurrency = el(
        "div",
        { class: "concurrency-editor" },
        concurrencySelect,
        el("span", { class: "small muted", text: m("ui.current_value", { v0: int(view.current_concurrency) }) })
      );

      const currentVisitorHistory = view.visitor_history || "since_created";
      const visitorHistory = el(
        "ui-select",
        {
          "aria-label": m("ui.visitor_history_for_value", { v0: name }),
          disabled: deleted || saving,
          "data-tip": m("ui.visitor_history_tip"),
          onchange: (event) =>
            guard(async () => {
              const value = event.target.value;
              event.target.value = currentVisitorHistory;
              await saveVisitorHistory(view, value);
            })
        },
        VISITOR_HISTORY_OPTIONS.map((option) =>
          el("option", { value: option.value, selected: option.value === currentVisitorHistory, text: m(option.label) })
        )
      );

      const enabledSwitch = switchControl({
        input: el("input", {
          type: "checkbox",
          role: "switch",
          checked: !view.disabled,
          disabled: deleted || saving,
          "aria-label": m("ui.enable_api_key_for_value", { v0: name }),
          "data-tip": m(view.disabled ? "ui.api_key_disabled_tip" : "ui.api_key_enabled_tip"),
          onchange: (event) =>
            guard(async () => {
              const disable = !event.target.checked;
              event.target.checked = !view.disabled;
              if (!disable) return saveKeyDisabled(view, false);
              openActionDialog(m("ui.disable_api_key"), m("ui.disable_api_key_note"), undefined, () => saveKeyDisabled(view, true));
            })
        })
      });

      return el(
        "tr",
        { class: deleted ? "key-deleted" : view.disabled ? "key-disabled" : "" },
        el("td", { class: "key-index", text: "#" + (index + 1) }),
        el(
          "td",
          {},
          renderAPIKeyIdentity(view, {
            stacked: true,
            trailing: [
              copyButton(m("ui.copy_api_key"), () => configuredAPIKey(view), { disabled: deleted || !view.in_config }),
              !deleted && !view.in_config ? el("span", {}, displayText(m("ui.valueusage_tracking_only", { v0: DISPLAY_SEPARATOR }))) : null
            ]
          })
        ),
        el("td", {}, select),
        el("td", {}, renderKeyRoutes(view)),
        el("td", {}, concurrency),
        el("td", {}, visitorHistory),
        el("td", {}, renderKeyGuard(view, deleted || saving)),
        el("td", {}, usage),
        el(
          "td",
          {},
          el(
            "div",
            { class: "key-status-cell" },
            !deleted && enabledSwitch,
            deleted
              ? el("span", {
                  class: "tag plain",
                  text: m("ui.deleted"),
                  "data-tip": m("ui.removed_from_cpa_configuration_on_value", { v0: new Date(view.deleted_at).toLocaleString(locale()) })
                })
              : view.disabled
                ? el("span", { class: "tag bad", text: m("ui.api_key_disabled") })
                : view.blocked
                  ? el("span", { class: "tag bad", text: m("ui.quota_exhausted") })
                  : el("span", {
                      class: "tag " + (view.unlimited ? "plain" : "ok"),
                      text: view.unlimited ? m("ui.unlimited") : m("ui.active")
                    })
          )
        ),
        el(
          "td",
          { class: "small" },
          el("button", {
            class: "link",
            text: m("ui.use_api_key"),
            disabled: deleted || !view.in_config,
            onclick: () => guard(() => openUseKeyDialog(view))
          }),
          el("button", {
            class: "link",
            text: m("ui.reset"),
            disabled: deleted || view.unlimited || saving,
            onclick: () =>
              openActionDialog(m("ui.reset_subscription_quota"), quotaResetNote([view]), undefined, async () => {
                await mutateAdmin("POST", "/keys/reset", { mode: "all", scopes: [view.scope] });
                notify(m("ui.subscription_quota_reset"));
              })
          }),
          el("button", {
            class: "link danger",
            text: m("ui.delete"),
            disabled: deleted || saving,
            onclick: () =>
              confirmKeyDeletion([view], () =>
                submitKeyChange(view.scope, async () => {
                  await deleteAPIKeys([view]);
                  renderPage();
                  notify(m("ui.api_key_deleted_notice"));
                })
              )
          }),
          el("button", {
            class: "link",
            text: m("ui.label"),
            onclick: () =>
              openActionDialog(m("ui.label"), name, keyDirectory.resolve(view).label || "", async (label) => {
                await mutateAdmin("POST", "/keys/label", { scope: view.scope, label });
                notify(m("ui.label_saved"));
              })
          })
        )
      );
    }
  });
}

function renderKeyRoutes(view) {
  const bindings = view.route_bindings;
  const names = bindings.route_ids.map((id) => ({ iconName: "route", text: view.route_names[id] }))
    .concat(routingDimensionChips(bindings, "credential", view.credential_labels))
    .concat(routingDimensionChips(bindings, "model", view.credential_labels));
  const disabled = !!view.deleted_at || adminUIState.keySubmissions.has(view.scope) || keySelection.running;
  const tooltip = () => [
    el("div", {
      class: "hover-tooltip-heading",
      text: m("ui.full_routing_rulesvaluevalue_items", { v0: DISPLAY_SEPARATOR, v1: names.length })
    }),
    ...names.map((entry) => settingsChipTooltip(entry))
  ];
  return el(
    "div",
    { class: "key-route-cell" },
    el(
      "div",
      { class: "key-route-lines", ...hoverTooltipProps(tooltip, names.length > 3) },
      ...(names.length
        ? names.slice(0, 3).map((entry) => el("div", { class: "key-route-line" }, settingsChipList([entry])))
        : [el("div", { class: "key-route-line muted", text: m("ui.all_routes") })]),
      names.length > 3
        ? el("div", { class: "key-route-more", text: "…", "aria-label": m("ui.value_more", { v0: names.length - 3 }) })
        : null,
      renderHostGroupWarning(view, disabled)
    ),
    el(
      "div",
      { class: "key-route-actions compact-actions" },
      el("button", {
        type: "button",
        class: "link key-route-clear",
        text: m("ui.clear"),
        disabled: disabled || !names.length,
        "aria-label": m("ui.clear_routing_rules_for_value", { v0: apiKeyIdentity(view).primary }),
        onclick: () =>
          guard(() => {
            closeHoverTooltip();
            return openActionDialog(
              m("ui.clear_routing_rules_for_value_2", { v0: apiKeyIdentity(view).primary }),
              m("ui.remove_all_routing_rule_bindings_and_direct_model_and_credential_allowlists_and_denyl"),
              undefined,
              () =>
                submitKeyChange(view.scope, async () => {
                  await mutateAdmin("PUT", "/keys/routes", { scope: view.scope, bindings: {} });
                  notify(m("ui.api_key_routing_rules_cleared"));
                })
            );
          })
      }),
      el("button", {
        type: "button",
        class: "link key-route-edit",
        text: m("ui.edit"),
        disabled,
        "aria-label": m("ui.edit_routing_rules_for_value", { v0: apiKeyIdentity(view).primary }),
        onclick: () =>
          guard(() =>
            editKeyRoutes([view], async (bindings) => {
              await mutateAdmin("PUT", "/keys/routes", { scope: view.scope, bindings });
              notify(m("ui.api_key_routing_rules_saved"));
              await syncKeyHostGroups([view], bindings);
            })
          )
      })
    )
  );
}

/* Host panels know API keys only by hash, so each label source returns [hash, label] pairs with the hash it gives a key. */
async function importPanelLabels(load) {
  const generation = sessionGeneration;
  const { labels, fingerprint } = await load();
  const keys = await fetchConfiguredAPIKeys();
  const scopes = new Map();
  for (const key of keys) {
    const value = key.trim();
    if (value) scopes.set(await fingerprint(value), await callerScope(value));
  }
  if (generation !== sessionGeneration) throw new StaleRequestError();
  let imported = 0;
  let unchanged = 0;
  try {
    for (const [hash, alias] of labels) {
      if (generation !== sessionGeneration) throw new StaleRequestError();
      const scope = scopes.get(hash);
      if (!scope) continue;
      const label = alias.trim();
      const key = (resources.admin.keys.value || []).find((key) => key.scope === scope);
      if (key && (keyDirectory.resolve(key).label || "") === label) {
        unchanged++;
        continue;
      }
      await writeAdmin("POST", "/keys/label", { scope, label });
      imported++;
    }
  } catch (err) {
    if (err instanceof AuthError || err instanceof StaleRequestError) throw err;
    throw new UIError(m("ui.label_import_stopped", { count: imported, error: err.message || err }));
  } finally { if (imported && generation === sessionGeneration) renderPage(); }
  const skipped = labels.length - imported - unchanged;
  notify(
    m("ui.imported_labels", {
      count: imported,
      unchanged: unchanged ? m("ui.labels_unchanged", { count: unchanged }) : "",
      skipped: skipped ? m("ui.labels_unmatched", { count: skipped }) : ""
    })
  );
}

async function cpampLabels() {
  const result = await api("GET", "/v0/management/api-key-aliases", null);
  return { labels: result.items.map((item) => [item.apiKeyHash.toLowerCase(), item.alias]), fingerprint: sha256Hex };
}

/* CPAMC keeps labels in browser storage under the API base it is connected to, which must be this server. */
function cpamcLabels() {
  const apiBase = panelStoredValue("cli-proxy-auth")?.state?.apiBase;
  let origin = "";
  try { origin = new URL(apiBase).origin; } catch (_) {}
  if (origin !== location.origin) throw new UIError(m("ui.cannot_read_cpamc_labels_open_cpamc_from_this_cpa_s_address_and_try_again"));
  const stored = panelStoredValue("api-key-names:v1:" + apiBase);
  const labels = Object.entries(stored && typeof stored === "object" ? stored : {}).filter(([, label]) => typeof label === "string");
  return { labels, fingerprint: (key) => sha256Hex(JSON.stringify(["api-key-name", apiBase, key])) };
}

function keyActions() {
  return [
    ...(embedded ? [{ label: m("ui.import_labels"), icon: "import", run: openLabelImport }] : []),
    { label: m("ui.reset_all_quotas"), icon: "rotate-cw-clock", danger: true, run: confirmQuotaReset }
  ];
}

function openLabelImport() {
  const [panel, load] =
    document.documentElement.getAttribute("data-cpamp-plugin-host") === "true" ? ["CPAMP", cpampLabels] : ["CPAMC", cpamcLabels];
  openActionDialog(
    m("ui.import_value_labels", { v0: panel }),
    m("ui.import_value_api_key_labels_and_overwrite_existing_labels_for_matching_keys_unmatched", { v0: panel }),
    undefined,
    () => importPanelLabels(load)
  );
}

function confirmQuotaReset() {
  openActionDialog(
    m("ui.reset_all_subscription_quotas"),
    m("ui.clear_usage_for_all_non_deleted_api_keys_bound_to_a_plan_shared_cycles_keep_their_res"),
    undefined,
    async () => {
      const result = await mutateAdmin("POST", "/keys/reset", { mode: "global" });
      if (result.keys || result.pools) notify(m("ui.subscription_quota_reset")); else notify(m("ui.no_quotas_to_reset"), "info");
    }
  );
}

// CLIProxyAPI narrows upstream credentials to the key's credential group before these routing rules run, so a
// credential on a key's allowlist is reachable only when its auth file carries that group. Saving a key's
// credential allowlist writes the group to the bound auth files; the report flags rows that drifted apart.
const hostGroupState = { report: new Map(), loading: false, loadedAt: 0 };
const HOST_GROUP_REPORT_TTL_MS = 60000;

async function hostKeyGroups() {
  const [configured, groups] = await Promise.all([fetchConfiguredAPIKeys(), fetchHostKeyGroups()]);
  const byScope = new Map();
  for (const raw of configured) {
    const key = raw.trim();
    byScope.set(await callerScope(key), { key, groups: (groups[key] || groups[raw] || []).filter(Boolean) });
  }
  return byScope;
}

function hostGroupName(view) {
  const base = String(view.label || "").split("--")[0].replace(/\u4e13\u7528$/, "").trim().toLowerCase().replace(/[^a-z0-9_.-]+/g, "-")
    .replace(/^-+|-+$/g, "");
  return (base || "key") + "-" + view.scope.slice(0, 6);
}

async function refreshHostGroupReport(force = false) {
  if (hostGroupState.loading || (!force && Date.now() - hostGroupState.loadedAt < HOST_GROUP_REPORT_TTL_MS)) return;
  hostGroupState.loading = true;
  try {
    const byScope = await hostKeyGroups();
    const groups = {};
    for (const view of resources.admin.keys.value || []) {
      if (!view.deleted_at && byScope.has(view.scope)) groups[view.scope] = byScope.get(view.scope).groups;
    }
    const result = await plugin("POST", "/keys/host-groups", { groups }, { command: true });
    hostGroupState.report = new Map((result.keys || []).map((entry) => [entry.scope, entry]));
    hostGroupState.loadedAt = Date.now();
    renderKeys();
  } catch { hostGroupState.loadedAt = Date.now(); } finally { hostGroupState.loading = false; }
}

function hostGroupFileText(file) { return file.email || file.name; }

function renderHostGroupWarning(view, disabled) {
  const entry = hostGroupState.report.get(view.scope);
  if (!entry || view.deleted_at) return null;
  const missing = entry.missing || [];
  const extra = entry.extra || [];
  if (!missing.length && !extra.length) return null;
  const lines = [];
  if (missing.length) lines.push(m("ui.host_group_missing_value", { v0: missing.length }));
  if (extra.length) lines.push(m("ui.host_group_extra_value", { v0: extra.length }));
  const tooltip = () => [
    el("div", { class: "hover-tooltip-heading", text: m("ui.host_group_tooltip_heading") }),
    ...missing.map((file) => el("div", { text: m("ui.host_group_missing_item", { v0: hostGroupFileText(file) }) })),
    ...extra.map((file) => el("div", { text: m("ui.host_group_extra_item", { v0: hostGroupFileText(file) }) }))
  ];
  return el(
    "div",
    { class: "key-route-line key-host-group-warning", ...hoverTooltipProps(tooltip, true) },
    el("span", { class: "warning-text", text: "\u26a0 " + lines.join(DISPLAY_SEPARATOR) }),
    el("button", {
      type: "button",
      class: "link",
      text: m("ui.host_group_fix"),
      disabled,
      onclick: () =>
        guard(() => {
          closeHoverTooltip();
          return submitKeyChange(view.scope, () => syncKeyHostGroups([view], view.route_bindings));
        })
    })
  );
}

async function syncKeyHostGroups(views, bindings) {
  if (!(bindings?.credential_ids || []).length) return;
  const byScope = await hostKeyGroups();
  let added = 0;
  let removed = 0;
  const problems = [];
  for (const view of views) {
    const entry = byScope.get(view.scope);
    if (!entry) continue;
    let groups = entry.groups;
    if (groups.length > 1) {
      problems.push(m("ui.host_group_multiple_value", { v0: apiKeyIdentity(view).primary }));
      continue;
    }
    try {
      if (!groups.length) {
        groups = [hostGroupName(view)];
        await setHostKeyGroups(entry.key, groups);
      }
      const result = await plugin("POST", "/keys/host-groups/sync", { scope: view.scope, group: groups[0] }, { command: true });
      added += (result.added || []).length;
      removed += (result.removed || []).length;
    } catch (error) { problems.push(apiKeyIdentity(view).primary + ": " + (error?.message || String(error))); }
  }
  if (added || removed) notify(m("ui.host_group_synced_value", { v0: added, v1: removed }));
  if (problems.length) notify(problems.join("\n"), "warning");
  await refreshHostGroupReport(true);
}
