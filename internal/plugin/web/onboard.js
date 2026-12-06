// One-click onboarding: pick accounts, apply a preset ("snapshot"), preview, then run the same steps as the cpa-acct CLI
// against the CPA management API and this plugin. Presets live in the plugin; built-in Team and Pro cannot be deleted.
const ONBOARD_AUTH_MODE = "setup-token\u81ea\u52a8\u6388\u6743";
const ONBOARD_CREDENTIAL_SALT = "cpa-key-billing:credential:v1\u0000";
const ONBOARD_TEST_MODEL = "claude-sonnet-4-6";
const ONBOARD_BUILTINS = [
  {
    id: "builtin-team",
    name: "Team",
    builtin: true,
    tags: ["team"],
    auth_mode: ONBOARD_AUTH_MODE,
    sub_mode: "today",
    sub_start: "",
    cycle: "monthly",
    duration_days: 0,
    plan: "30\u5929",
    concurrency: 10,
    panel_group: "",
    key_mode: "shared",
    test: true
  },
  {
    id: "builtin-pro",
    name: "Pro",
    builtin: true,
    tags: ["pro"],
    auth_mode: ONBOARD_AUTH_MODE,
    sub_mode: "today",
    sub_start: "",
    cycle: "monthly",
    duration_days: 30,
    plan: "30\u5929",
    concurrency: 10,
    panel_group: "",
    key_mode: "shared",
    test: true
  }
];
const PRESET_FIELDS = [
  "tags",
  "auth_mode",
  "sub_mode",
  "sub_start",
  "cycle",
  "duration_days",
  "trial_days",
  "trial_until",
  "plan",
  "concurrency",
  "panel_group",
  "key_mode",
  "test"
];
// Key expiry fields are saved in a preset only when "save expiry to preset" is ticked, so presets do not pile up per day count.
const EXPIRY_FIELDS = ["expire_days", "expire_time", "expire_stop"];
const onboard = { ctx: null, form: null, running: false };

function onboardToday() {
  return new Intl.DateTimeFormat("en-CA", { timeZone: "Asia/Shanghai", year: "numeric", month: "2-digit", day: "2-digit" }).format(
    new Date()
  );
}

function addDays(date, days) {
  const d = new Date(date + "T00:00:00Z");
  d.setUTCDate(d.getUTCDate() + Number(days));
  return d.toISOString().slice(0, 10);
}

function onboardKey() {
  const alphabet = "ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz0123456789";
  let out = "";
  while (out.length < 48) {
    for (const byte of crypto.getRandomValues(new Uint8Array(64))) { if (byte < 248 && out.length < 48) out += alphabet[byte % 62]; }
  }
  return "sk-cpa-" + out;
}

// The visitor-facing key expiry: Beijing today + N days at the chosen time (00:00 by default).
function onboardExpiry(form) {
  const days = Number(form.expire_days);
  if (!Number.isInteger(days) || days <= 0) return null;
  const date = new Date(addDays(onboardToday(), days) + "T" + (form.expire_time || "00:00") + ":00+08:00");
  return isNaN(date.getTime()) ? null : date;
}

function expiryPlanName(form) {
  const date = addDays(onboardToday(), Number(form.expire_days));
  const time = form.expire_time || "00:00";
  return (
    Number(form.expire_days) + "\u5929-\u5230\u671f" + date.slice(5, 7) + date.slice(8, 10) +
    (time === "00:00" ? "" : "-" + time.replace(":", ""))
  );
}

function isoSeconds(date) { return new Date(Math.floor(date.getTime() / 1000) * 1000).toISOString().replace(".000Z", "Z"); }

// Reuses a plan with the same name and expiry, else clones the template plan's limits into a new one whose longest window
// runs from Beijing today 00:00 to the expiry, so the visitor page counts down to it straight away.
async function ensureExpiryPlan(form) {
  const expires = onboardExpiry(form);
  if (!expires) return planID(form.plan);
  const name = expiryPlanName(form);
  const iso = isoSeconds(expires);
  const stop = form.expire_stop !== false;
  const existing = onboard.ctx.plans.find((p) => p.name === name && p.expires_at === iso);
  if (existing) {
    onboardStep(m("ui.onboard_step_expiry_plan_reused_value", { v0: name }), "ok");
    if (!!existing.stop_on_expiry !== stop)
      onboardStep(
        m("ui.onboard_step_expiry_stop_differs_value", {
          v0: m(existing.stop_on_expiry ? "ui.stop_on_expiry_on" : "ui.stop_on_expiry_off")
        }),
        "warn"
      );
    return existing.id;
  }
  const template = onboard.ctx.plans.find((p) => p.id === planID(form.plan));
  if (!template) throw new UIError(m("ui.onboard_expiry_needs_template"));
  const start = new Date(onboardToday() + "T00:00:00+08:00");
  const period = Math.round((expires.getTime() - start.getTime()) / 1000);
  const longest = template.windows.reduce((best, w, i) => (w.period_seconds > template.windows[best].period_seconds ? i : best), 0);
  const windows = template.windows.map((w, i) => {
    const { id, cycle_anchor_at, ...limits } = w;
    return i === longest ? { ...limits, period_seconds: period, cycle_anchor_at: iso } : limits;
  });
  const result = await mutateAdmin("POST", "/plans", { name, currency: template.currency, windows, expires_at: iso, stop_on_expiry: stop });
  const created = result?.plan;
  if (!created?.id) throw new UIError(m("ui.onboard_expiry_plan_failed"));
  onboard.ctx.plans.push(created);
  onboardStep(m("ui.onboard_step_expiry_plan_created_value", { v0: name }), "ok");
  return created.id;
}

function credentialRef(name) { return sha256Hex(ONBOARD_CREDENTIAL_SALT + name).then((hex) => "sha256:" + hex); }
function localPart(file) { return String(file.email || file.name || "").split("@")[0]; }
function dateOnly(value) { return String(value || "").slice(0, 10); }

function presetFromNote(file) {
  const note = String(file.note || "");
  const parts = note.split("--");
  const tags = parts.filter((part) => part === "team" || part === "pro");
  const auth = parts[1] && !parts[1].startsWith("\u8ba2\u9605") ? parts[1] : ONBOARD_AUTH_MODE;
  const start = dateOnly(file.subscription?.start) || (note.match(/\u8ba2\u9605(\d{4}-\d{1,2}-\d{1,2})/) || [])[1] || "";
  return {
    tags: tags.length ? tags : ["team"],
    auth_mode: auth,
    sub_mode: start ? "fixed" : "today",
    sub_start: start,
    cycle: file.subscription?.cycle || "monthly"
  };
}

function buildNote(email, form) {
  let note = email + "--" + (form.auth_mode || ONBOARD_AUTH_MODE);
  const start = subscriptionStart(form);
  if (start) note += "--\u8ba2\u9605" + start;
  if (form.tags.includes("team")) note += "--team";
  if (form.tags.includes("pro") || form.trial_days || form.trial_until) note += "--pro";
  if (form.trial_days || form.trial_until)
    note +=
      "--\u8bd5\u7528" + (form.trial_days ? Number(form.trial_days) + "\u5929" : "") +
      (form.trial_until ? "\u81f3" + form.trial_until : "");
  return note;
}

function subscriptionStart(form) { return form.sub_mode === "fixed" ? form.sub_start : onboardToday(); }

function buildSubscription(form) {
  const start = subscriptionStart(form);
  if (!/^\d{4}-\d{2}-\d{2}$/.test(start || "")) return null;
  const sub = { auto_renew: false, cycle: form.cycle || "monthly", start };
  const end = form.trial_until || (Number(form.duration_days) > 0 ? addDays(start, form.duration_days) : "");
  if (end) sub.end = end;
  return sub;
}

async function loadOnboardContext() {
  const [creds, groups, presets, cgroups, keys, plans] = await Promise.all([
    api("GET", "/v8/management/credentials", null),
    api("GET", "/v8/management/account-groups", null).catch(() => ({ groups: [] })),
    plugin("GET", "/onboard/presets").catch(() => ({ presets: [], default_id: "" })),
    api("GET", "/v0/management/api-key-credential-groups", null).catch(() => ({})),
    plugin("GET", "/keys"),
    plugin("GET", "/plans")
  ]);
  const whitelisted = new Set((keys.keys || []).flatMap((key) => key.route_bindings?.credential_ids || []));
  const files = await Promise.all(
    (creds.files || []).filter((file) => !file.runtime_only).map(async (file) => {
      const ref = await credentialRef(file.name);
      return { ...file, ref, onboarded: whitelisted.has(ref) || !!String(file.note || "").trim() };
    })
  );
  files.sort((a, b) => String(b.created_at || "").localeCompare(String(a.created_at || "")));
  return {
    files,
    panelGroups: groups.groups || [],
    custom: presets.presets || [],
    defaultID: presets.default_id || "",
    cgroups: cgroups["api-key-credential-groups"] || {},
    keys: keys.keys || [],
    plans: plans.plans || []
  };
}

function allPresets() { return [...ONBOARD_BUILTINS, ...onboard.ctx.custom]; }

function applyPreset(id) {
  const preset = allPresets().find((p) => p.id === id) || ONBOARD_BUILTINS[0];
  const form = onboard.form;
  form.preset = preset.id;
  for (const field of PRESET_FIELDS) form[field] = structuredClone(preset[field] ?? (field === "tags" ? [] : ""));
  // A preset's plan or panel group may not exist on this CPA; leave it unset instead of failing on Run.
  if (!planID(form.plan)) form.plan = "";
  if (form.panel_group && !onboard.ctx.panelGroups.some((g) => g.id === form.panel_group)) form.panel_group = "";
  form.save_expiry = preset.expire_days != null && preset.expire_days !== "";
  form.expire_days = form.save_expiry ? preset.expire_days : "";
  form.expire_time = (form.save_expiry && preset.expire_time) || "00:00";
  form.expire_stop = form.save_expiry ? preset.expire_stop !== false : true;
}

function newForm() {
  onboard.form = { accounts: new Set(), showAll: false, cg: "", label: "", cgEdited: false, labelEdited: false };
  const ctx = onboard.ctx;
  applyPreset(allPresets().some((p) => p.id === ctx.defaultID) ? ctx.defaultID : "builtin-team");
}

function selectedFiles() { return onboard.ctx.files.filter((file) => onboard.form.accounts.has(file.name)); }

// One entry per key: shared mode gives one key for all accounts, per-account mode one key each.
function onboardEntries() {
  const form = onboard.form;
  const files = selectedFiles();
  if (!files.length) return [];
  const groups = form.key_mode === "per_account" ? files.map((file) => [file]) : [files];
  return groups.map((accounts) => {
    const auto = accounts.map(localPart).join("+");
    const cg = form.key_mode === "shared" && form.cgEdited && form.cg.trim() ? form.cg.trim() : auto;
    const template = form.key_mode === "shared" && form.labelEdited && form.label.trim() ? form.label.trim() : "{cg}\u4e13\u7528--{date}";
    return { accounts, cg, label: template.replaceAll("{cg}", cg).replaceAll("{date}", onboardToday()) };
  });
}

function planID(name) {
  const plans = onboard.ctx.plans;
  if (!name) return "";
  return (plans.find((plan) => plan.id === name || plan.name === name) || {}).id || "";
}

async function existingKeyFor(cg) {
  const configured = await fetchConfiguredAPIKeys();
  for (const key of configured) {
    const groups = onboard.ctx.cgroups[key];
    if (Array.isArray(groups) && groups.length === 1 && groups[0] === cg) return key.trim();
  }
  return "";
}

function onboardField(label, control) { return el("label", { class: "field" }, el("span", { text: label }), control); }

function onboardInput(value, oninput, attrs = {}) {
  return el("input", { class: "dialog-input", value: value ?? "", oninput: (event) => oninput(event.target.value), ...attrs });
}

function onboardSelect(value, options, onchange) {
  const node = el(
    "ui-select",
    { onchange: (event) => onchange(event.target.value) },
    options.map(([v, text]) => el("option", { value: String(v), selected: String(v) === String(value ?? ""), text }))
  );
  return node;
}

function onboardCheck(checked, text, onchange) {
  return el(
    "label",
    { class: "onboard-check" },
    el("input", { type: "checkbox", checked: checked || null, onchange: (event) => onchange(event.target.checked) }),
    el("span", { text })
  );
}

function renderOnboard() {
  const form = onboard.form, ctx = onboard.ctx;
  const rerender = () => renderOnboard();
  const files = ctx.files.filter((file) => form.showAll ? !file.disabled || form.accounts.has(file.name) : !file.onboarded && !file.disabled
  );
  const presets = allPresets();
  const current = presets.find((p) => p.id === form.preset);
  const entries = onboardEntries();
  const sample = entries[0]?.accounts[0];
  const presetBar = el(
    "div",
    { class: "row onboard-presets" },
    onboardField(
      m("ui.onboard_preset"),
      onboardSelect(
        form.preset,
        presets.map((p) => [p.id, p.name + (p.id === ctx.defaultID ? " ★" : "")]),
        (id) => {
          applyPreset(id);
          rerender();
        }
      )
    ),
    el("button", { type: "button", class: "link", text: m("ui.onboard_save_as_preset"), onclick: () => savePresetAs() }),
    current && !current.builtin
      ? el("button", { type: "button", class: "link", text: m("ui.onboard_update_preset"), onclick: () => guard(updatePreset) })
      : null,
    el("button", { type: "button", class: "link", text: m("ui.onboard_set_default"), onclick: () => guard(setDefaultPreset) }),
    current && !current.builtin
      ? el("button", { type: "button", class: "link danger", text: m("ui.onboard_delete_preset"), onclick: () => guard(deletePreset) })
      : null
  );
  const accountList = el(
    "div",
    { class: "onboard-accounts" },
    files.length
      ? files.map((file) =>
          el(
            "div",
            { class: "onboard-account" },
            onboardCheck(form.accounts.has(file.name), file.email || file.name, (on) => {
              on ? form.accounts.add(file.name) : form.accounts.delete(file.name);
              rerender();
            }),
            el("span", {
              class: "muted small",
              text: [
                file.provider || file.type,
                file.onboarded ? m("ui.onboard_already_set_up") : m("ui.onboard_new"),
                file.subscription?.start ? m("ui.onboard_subscribed_value", { v0: dateOnly(file.subscription.start) }) : ""
              ]
                .filter(Boolean)
                .join(" · ")
            }),
            file.subscription?.start || file.note
              ? el("button", {
                  type: "button",
                  class: "link small",
                  text: m("ui.onboard_preset_from_account"),
                  onclick: () => savePresetAs(presetFromNote(file), (file.email || file.name).split("@").pop())
                })
              : null
          )
        )
      : el("div", { class: "muted small", text: m("ui.onboard_no_new_accounts") })
  );
  const tagsRow = el(
    "div",
    { class: "row" },
    onboardCheck(form.tags.includes("team"), "team", (on) => {
      form.tags = on ? [...new Set([...form.tags, "team"])] : form.tags.filter((t) => t !== "team");
      rerender();
    }),
    onboardCheck(form.tags.includes("pro"), "pro", (on) => {
      form.tags = on ? [...new Set([...form.tags, "pro"])] : form.tags.filter((t) => t !== "pro");
      rerender();
    })
  );
  const shared = form.key_mode === "shared";
  const sub = buildSubscription(form);
  const expiry = onboardExpiry(form);
  $("onboard-content").replaceChildren(
    presetBar,
    el(
      "div",
      { class: "row onboard-head" },
      el("strong", { text: m("ui.onboard_accounts") }),
      onboardCheck(form.showAll, m("ui.onboard_show_all"), (on) => {
        form.showAll = on;
        rerender();
      })
    ),
    accountList,
    el(
      "div",
      { class: "onboard-grid" },
      onboardField(
        m("ui.onboard_key_mode"),
        onboardSelect(
          form.key_mode,
          [["shared", m("ui.onboard_key_shared")], ["per_account", m("ui.onboard_key_per_account")]],
          (v) => {
            form.key_mode = v;
            rerender();
          }
        )
      ),
      onboardField(
        m("ui.onboard_credential_group"),
        onboardInput(
          shared ? (form.cgEdited ? form.cg : entries[0]?.cg || "") : m("ui.onboard_auto"),
          (v) => {
            form.cg = v;
            form.cgEdited = !!v.trim();
          },
          { disabled: !shared || null, onchange: rerender }
        )
      ),
      onboardField(
        m("ui.label"),
        onboardInput(
          shared ? (form.labelEdited ? form.label : entries[0]?.label || "") : "{cg}\u4e13\u7528--{date}",
          (v) => {
            form.label = v;
            form.labelEdited = !!v.trim();
          },
          { disabled: !shared || null, onchange: rerender }
        )
      ),
      onboardField(m("ui.concurrency_limit"), onboardInput(form.concurrency, (v) => { form.concurrency = v; }, { inputmode: "numeric" })),
      onboardField(
        m("ui.subscription_plans"),
        onboardSelect(planID(form.plan), [["", m("ui.unlimited")], ...ctx.plans.map((p) => [p.id, p.name || p.id])], (v) => {
          form.plan = (ctx.plans.find((p) => p.id === v) || {}).name || v;
        })
      ),
      onboardField(
        m("ui.onboard_expire_days"),
        onboardInput(
          form.expire_days ?? "",
          (v) => { form.expire_days = v.trim() === "" ? "" : Number(v); },
          { inputmode: "numeric", placeholder: m("ui.onboard_expire_none"), onchange: rerender }
        )
      ),
      onboardField(
        m("ui.onboard_expire_time"),
        onboardInput(form.expire_time || "00:00", (v) => { form.expire_time = v || "00:00"; }, { type: "time", onchange: rerender })
      ),
      onboardField(
        m("ui.onboard_panel_group"),
        onboardSelect(form.panel_group, [["", m("ui.onboard_none")], ...ctx.panelGroups.map((g) => [g.id, g.name])], (v) => {
          form.panel_group = v;
        })
      ),
      onboardField(m("ui.onboard_auth_mode"), onboardInput(form.auth_mode, (v) => { form.auth_mode = v; }, { onchange: rerender })),
      onboardField(
        m("ui.onboard_sub_start"),
        el(
          "div",
          { class: "row" },
          onboardSelect(
            form.sub_mode,
            [["today", m("ui.onboard_today")], ["fixed", m("ui.onboard_fixed_date")]],
            (v) => {
              form.sub_mode = v;
              rerender();
            }
          ),
          form.sub_mode === "fixed"
            ? onboardInput(form.sub_start, (v) => { form.sub_start = v; }, { type: "date", onchange: rerender })
            : null
        )
      ),
      onboardField(
        m("ui.onboard_duration_days"),
        onboardInput(
          form.duration_days || "",
          (v) => { form.duration_days = Number(v) || 0; },
          { inputmode: "numeric", placeholder: "0", onchange: rerender }
        )
      ),
      onboardField(
        m("ui.onboard_trial_days"),
        onboardInput(form.trial_days || "", (v) => { form.trial_days = Number(v) || ""; }, { inputmode: "numeric", onchange: rerender })
      ),
      onboardField(
        m("ui.onboard_trial_until"),
        onboardInput(form.trial_until || "", (v) => { form.trial_until = v; }, { type: "date", onchange: rerender })
      )
    ),
    tagsRow,
    el(
      "div",
      { class: "row" },
      onboardCheck(form.expire_stop !== false, m("ui.stop_on_expiry"), (on) => { form.expire_stop = on; }),
      onboardCheck(form.save_expiry, m("ui.onboard_save_expiry"), (on) => { form.save_expiry = on; })
    ),
    onboardCheck(form.test, m("ui.onboard_send_test"), (on) => { form.test = on; }),
    el(
      "div",
      { class: "onboard-preview muted small" },
      el("div", { text: m("ui.onboard_note_preview_value", { v0: buildNote(sample?.email || "user@example.com", form) }) }),
      el("div", { text: m("ui.onboard_sub_preview_value", { v0: sub ? JSON.stringify(sub) : "-" }) }),
      expiry ? el("div", { text: m("ui.onboard_expiry_preview_value", { v0: beijingDateTime(expiry), v1: expiryPlanName(form) }) }) : null
    ),
    el("div", { id: "onboard-steps", class: "onboard-steps small" })
  );
  $("onboard-run").disabled = onboard.running || !entries.length;
  $("onboard-preview").disabled = onboard.running || !entries.length;
}

async function savePresets(custom, defaultID) {
  const result = await plugin(
    "PUT",
    "/onboard/presets",
    { presets: custom, default_id: defaultID ?? onboard.ctx.defaultID },
    { command: true }
  );
  onboard.ctx.custom = result.presets || [];
  onboard.ctx.defaultID = result.default_id || "";
}

function presetFromForm(base = {}) {
  const out = { ...base };
  for (const field of PRESET_FIELDS) out[field] = structuredClone(onboard.form[field]);
  for (const field of EXPIRY_FIELDS) {
    if (onboard.form.save_expiry && Number(onboard.form.expire_days) > 0) out[field] = onboard.form[field]; else delete out[field];
  }
  return out;
}

function savePresetAs(overrides, suggested) {
  openActionDialog(m("ui.onboard_save_as_preset"), m("ui.onboard_preset_name_hint"), suggested || "", async (name) => {
    name = String(name || "").trim();
    if (!name) throw new UIError(m("ui.onboard_preset_name_required"));
    const preset = { ...presetFromForm(), ...(overrides || {}), id: "p-" + Date.now().toString(36), name };
    await savePresets([...onboard.ctx.custom, preset]);
    applyPreset(preset.id);
    renderOnboard();
    notify(m("ui.onboard_preset_saved"));
  });
}

async function updatePreset() {
  const id = onboard.form.preset;
  await savePresets(onboard.ctx.custom.map((p) => (p.id === id ? presetFromForm(p) : p)));
  renderOnboard();
  notify(m("ui.onboard_preset_saved"));
}

async function deletePreset() {
  const id = onboard.form.preset;
  await savePresets(onboard.ctx.custom.filter((p) => p.id !== id), onboard.ctx.defaultID === id ? "" : undefined);
  applyPreset("builtin-team");
  renderOnboard();
}

async function setDefaultPreset() {
  await savePresets(onboard.ctx.custom, onboard.form.preset);
  renderOnboard();
  notify(m("ui.onboard_preset_saved"));
}

function onboardStep(text, state = "info") {
  const box = $("onboard-steps");
  const icon = state === "ok" ? "✓ " : state === "bad" ? "✗ " : state === "warn" ? "! " : "· ";
  box.append(el("div", { class: "onboard-step " + state, text: icon + text }));
  box.scrollTop = box.scrollHeight;
}

function validateForm() {
  const form = onboard.form;
  const limit = String(form.concurrency ?? "").trim();
  if (limit && (!/^\d+$/.test(limit) || Number(limit) > 10000))
    throw new UIError(m("ui.concurrency_limit_must_be_an_integer_from_0_to_10000"));
  if (form.sub_mode === "fixed" && !/^\d{4}-\d{2}-\d{2}$/.test(form.sub_start || "")) throw new UIError(m("ui.onboard_sub_start_required"));
  if (form.plan && !planID(form.plan)) form.plan = "";
  if (form.expire_days !== "" && form.expire_days != null) {
    const days = Number(form.expire_days);
    if (!Number.isInteger(days) || days < 1 || days > 3650) throw new UIError(m("ui.onboard_expire_days_invalid"));
    if (!/^\d{2}:\d{2}$/.test(form.expire_time || "")) throw new UIError(m("ui.onboard_expire_time_invalid"));
    if (!planID(form.plan)) throw new UIError(m("ui.onboard_expiry_needs_template"));
  }
  for (const entry of onboardEntries())
    if (!/^[\w.+@-]+$/u.test(entry.cg)) throw new UIError(m("ui.onboard_bad_group_value", { v0: entry.cg }));
}

async function previewOnboard() {
  validateForm();
  $("onboard-steps").replaceChildren();
  const form = onboard.form;
  for (const entry of onboardEntries()) {
    const key = await existingKeyFor(entry.cg);
    onboardStep(
      m("ui.onboard_preview_key_value", { v0: entry.label, v1: entry.cg, v2: key ? m("ui.onboard_reuse_key") : m("ui.onboard_new_key") })
    );
    for (const file of entry.accounts) {
      onboardStep(
        m("ui.onboard_preview_account_value", {
          v0: file.email || file.name,
          v1: buildNote(file.email || file.name, form),
          v2: file.note || "-"
        })
      );
    }
    const sub = buildSubscription(form);
    onboardStep(
      m("ui.onboard_preview_settings_value", {
        v0: sub ? JSON.stringify(sub) : "-",
        v1: String(form.concurrency || 0),
        v2: form.plan || "-",
        v3: (onboard.ctx.panelGroups.find((g) => g.id === form.panel_group) || {}).name || "-"
      })
    );
    const expiry = onboardExpiry(form);
    if (expiry) onboardStep(m("ui.onboard_expiry_preview_value", { v0: beijingDateTime(expiry), v1: expiryPlanName(form) }));
  }
}

async function onboardTest(key, scope, refs) {
  const result = await fetch(location.origin + "/v1/messages", {
    method: "POST",
    cache: "no-store",
    headers: { Authorization: "Bearer " + key, "Content-Type": "application/json" },
    body: JSON.stringify({ model: ONBOARD_TEST_MODEL, max_tokens: 8, messages: [{ role: "user", content: "reply ok" }] })
  });
  if (!result.ok) {
    onboardStep(m("ui.onboard_test_failed_value", { v0: result.status }), "bad");
    return;
  }
  await new Promise((resolve) => setTimeout(resolve, 1500));
  const events = await plugin("GET", "/events?api_key=" + encodeURIComponent(scope) + "&limit=1").catch(() => null);
  const ref = events?.entries?.[0]?.execution?.credential_ref;
  if (!ref) onboardStep(m("ui.onboard_test_ok_no_event"), "warn");
  else if (refs.includes(ref)) onboardStep(m("ui.onboard_test_ok_inside"), "ok"); else onboardStep(m("ui.onboard_test_outside"), "bad");
}

async function runOnboardEntry(entry, form) {
  let key = await existingKeyFor(entry.cg);
  const configured = (await fetchConfiguredAPIKeys()).map((k) => k.trim());
  if (!key) key = onboardKey();
  if (!configured.includes(key)) {
    await api("PATCH", "/v0/management/api-keys", { old: key, new: key });
    configured.push(key);
    onboardStep(m("ui.onboard_step_key_added_value", { v0: key.slice(0, 6) + "…" + key.slice(-4) }), "ok");
  }
  await api("PATCH", "/v0/management/api-key-credential-groups", { key, groups: [entry.cg] });
  onboard.ctx.cgroups[key] = [entry.cg];
  onboardStep(m("ui.onboard_step_group_value", { v0: entry.cg }), "ok");
  const sub = buildSubscription(form);
  for (const file of entry.accounts) {
    const body = { name: file.name, note: buildNote(file.email || file.name, form) };
    if (sub) body.subscription = sub;
    await api("PATCH", "/v8/management/credentials/fields", body);
  }
  onboardStep(m("ui.onboard_step_accounts_value", { v0: entry.accounts.length }), "ok");
  if (form.panel_group) {
    await api("POST", "/v8/management/account-groups/assign", { group_id: form.panel_group, names: entry.accounts.map((f) => f.name) });
    onboardStep(m("ui.onboard_step_panel_group"), "ok");
  }
  await plugin("POST", "/keys/sync", { keys: configured, allow_empty: true }, { command: true });
  const scope = await callerScope(key);
  const view = ((await plugin("GET", "/keys")).keys || []).find((k) => k.scope === scope);
  if (!view) throw new UIError(m("ui.onboard_sync_missing"));
  await mutateAdmin("POST", "/keys/label", { scope, label: entry.label });
  const limit = Number(String(form.concurrency ?? "").trim() || 0);
  await mutateAdmin("POST", "/keys/concurrency", { scope, concurrency_limit: limit });
  const refs = await Promise.all(entry.accounts.map((f) => credentialRef(f.name)));
  // Adding accounts to an existing key keeps the accounts it already had.
  const keptRefs = view.route_bindings?.credential_ids || [];
  await mutateAdmin("PUT", "/keys/routes", {
    scope,
    bindings: { ...(view.route_bindings || {}), credential_ids: [...new Set([...keptRefs, ...refs])] }
  });
  // The plugin writes the key's credential group into each bound auth file, keeping groups the files already carry.
  await plugin("POST", "/keys/host-groups/sync", { scope, group: entry.cg }, { command: true });
  const plan = await ensureExpiryPlan(form);
  if (plan && view.plan_id !== plan) await mutateAdmin("POST", "/keys/bind", { scope, plan_id: plan });
  onboardStep(m("ui.onboard_step_billing"), "ok");
  const check = await fetch(location.origin + "/v1/models", { cache: "no-store", headers: { Authorization: "Bearer " + key } });
  if (check.status === 401) {
    onboardStep(m("ui.onboard_step_restart_needed"), "warn");
    return { scope, ok: false };
  }
  if (form.test) await onboardTest(key, scope, refs);
  return { scope, ok: true };
}

async function runOnboard() {
  validateForm();
  onboard.running = true;
  $("onboard-run").disabled = $("onboard-preview").disabled = true;
  $("onboard-steps").replaceChildren();
  const form = structuredClone({ ...onboard.form, accounts: [] });
  const done = [];
  try {
    for (const entry of onboardEntries()) {
      onboardStep(m("ui.onboard_step_start_value", { v0: entry.label }));
      done.push(await runOnboardEntry(entry, form));
    }
    onboardStep(m("ui.onboard_done"), "ok");
  } catch (error) {
    onboardStep(error?.message || String(error), "bad");
    throw error;
  } finally {
    onboard.running = false;
    $("onboard-run").disabled = $("onboard-preview").disabled = false;
    refreshPage();
  }
  const last = done.filter((d) => d.ok).pop();
  if (last && done.length === 1) {
    await new Promise((resolve) => setTimeout(resolve, 800));
    const view = (resources.admin.keys.value || []).find((k) => k.scope === last.scope) || { scope: last.scope, in_config: true };
    $("onboard-dialog").close();
    await openUseKeyDialog(view);
  } else notify(m("ui.onboard_done"));
}

async function openOnboardDialog() {
  onboard.ctx = await loadOnboardContext();
  newForm();
  const dialog = $("onboard-dialog");
  $("onboard-close").onclick = () => { if (!onboard.running) dialog.close(); };
  $("onboard-preview").onclick = () => guard(previewOnboard);
  $("onboard-run").onclick = () => guard(runOnboard);
  renderOnboard();
  closeHoverTooltip();
  dialog.showModal();
}
