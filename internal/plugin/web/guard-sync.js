// Per-key moderation trust settings live in the plugin and are mirrored into CLIProxyAPI's
// moderation.trust_policy.callers. The plugin plans the list (its own block first, every other rule kept
// verbatim); this page performs the write through the management API with If-Match, because CLIProxyAPI
// validates and saves the whole configuration atomically: a rejected write leaves the previous version.
// "" is automatic: CLIProxyAPI alone puts new or recently struck keys on probation, so the plugin never sends
// probation and an ordinary key carries no tier (an explicit normal would switch automatic probation off).
const GUARD_TIERS = ["", "trusted", "normal"];
const GUARD_BUILTIN_PROFILES = ["light", "standard", "strict"];
const GUARD_SYNC_TTL_MS = 60000;
const GUARD_RETRY_MS = [15000, 60000, 300000];
const GUARD_CALLERS_PATH = "/v8/management/config/moderation/trust_policy/callers";
const GUARD_MAX_PASSES = 5;
const guardSyncState = {
  running: false,
  rerun: false,
  loadedAt: 0,
  failures: 0,
  timer: 0,
  status: null,
  profiles: [],
  strictProfile: "strict"
};

function guardProfileText(value) {
  if (!value) return m("ui.guard_default");
  return value === guardSyncState.strictProfile ? m("ui.guard_profile_strict_review") : value;
}

function guardProfileOptions(current) {
  const names = new Set([...GUARD_BUILTIN_PROFILES, ...guardSyncState.profiles]);
  if (current) names.add(current);
  return ["", ...[...names].sort()];
}

// Older CLIProxyAPI builds have no guard routes; a build without a moderation section has nothing to sync into.
async function probeGuardHost() {
  try { await api("GET", "/v8/management/guard/status", null, { keepSessionOnForbidden: true, command: true }); } catch (error) {
    if (error.status === 404) return { host: { guard_routes: false, moderation: false } };
    if (error.status !== 503) throw error;
  }
  let moderation;
  try { moderation = await api("GET", "/v8/management/config/moderation", null, { withETag: true, command: true }); } catch (error) {
    if (error.status === 404) return { host: { guard_routes: true, moderation: false } };
    throw error;
  }
  const section = moderation.payload || {};
  guardSyncState.profiles = Object.keys(section.review_profiles || {});
  // "Strict review" is the profile CLIProxyAPI escalates probation callers to.
  guardSyncState.strictProfile = section.escalation?.on_probation || "strict";
  return { host: { guard_routes: true, moderation: true }, callers: section.trust_policy?.callers || [], etag: moderation.etag };
}

async function reportGuardSync(revision, ok, error) {
  return writeAdmin("POST", "/keys/guard/result", { revision, ok, error: ok ? "" : String(error?.message || error || "").slice(0, 500) });
}

// One plan, write and report. Returns the plugin's answer to the report, or null when there was nothing to report
// (host without moderation) or {retry} when the plugin's own host write failed. progress.revision always holds the last planned revision for failure reports.
async function syncGuardOnce(progress) {
  for (let attempt = 0; attempt < 2; attempt++) {
    const probe = await probeGuardHost();
    const plan = await plugin("POST", "/keys/guard/plan", { host: probe.host, callers: probe.callers || null }, { command: true });
    progress.revision = plan.revision;
    if (plan.action === "skip") return null;
    if (plan.action === "retry") return { retry: plan.error || "host write failed" }; // the plugin's own write failed and is recorded
    if (plan.action === "write") {
      try {
        await api("PUT", GUARD_CALLERS_PATH, plan.callers, { headers: probe.etag ? { "If-Match": probe.etag } : {}, command: true });
      } catch (error) {
        if (error.status === 412 && attempt === 0) continue; // configuration changed underneath us: re-read once
        throw error;
      }
    }
    return reportGuardSync(plan.revision, true);
  }
  return null;
}

// Counts one failed sync and retries on the growing, capped schedule.
function scheduleGuardRetry() {
  guardSyncState.failures++;
  const delay = GUARD_RETRY_MS[Math.min(guardSyncState.failures - 1, GUARD_RETRY_MS.length - 1)];
  guardSyncState.timer = setTimeout(() => runGuardSync().then(renderKeys), delay);
}

async function runGuardSync() {
  if (guardSyncState.running || currentRole !== "admin") return;
  guardSyncState.running = true;
  clearTimeout(guardSyncState.timer);
  const progress = { revision: "" };
  try {
    // A sync requested while one is in flight (rerun), or a report the plugin calls stale because the settings
    // changed after the plan, plans again from the latest revision, so overlapping edits converge.
    for (let pass = 0; pass < GUARD_MAX_PASSES; pass++) {
      guardSyncState.rerun = false;
      const result = await syncGuardOnce(progress);
      if (result?.retry) {
        scheduleGuardRetry();
        break;
      }
      if (result?.stale) guardSyncState.rerun = true; else if (result) guardSyncState.failures = 0;
      if (!guardSyncState.rerun) break;
    }
  } catch (error) {
    if (error instanceof StaleRequestError || error instanceof AuthError) return;
    await reportGuardSync(progress.revision, false, error).catch(() => {});
    scheduleGuardRetry();
  } finally {
    guardSyncState.running = false;
    guardSyncState.loadedAt = Date.now();
    guardSyncState.status = await plugin("GET", "/keys/guard/status", null, { command: true }).catch(() => guardSyncState.status);
  }
}

async function refreshGuardSync(force = false) {
  if (guardSyncState.running) {
    if (force) guardSyncState.rerun = true; // picked up by the running sync once it finishes
    return;
  }
  if (!force && Date.now() - guardSyncState.loadedAt < GUARD_SYNC_TTL_MS) return;
  const pending = (resources.admin.keys.value || []).some((view) => view.guard_sync === "pending");
  if (!pending && !force && guardSyncState.loadedAt) return;
  await runGuardSync();
  renderKeys();
}
async function saveKeyGuard(view, tier, profile) {
  await submitKeyChange(view.scope, async () => {
    await mutateAdmin("POST", "/keys/guard", { scopes: [view.scope], tier, profile });
    notify(m("ui.guard_settings_saved"));
  });
  refreshGuardSync(true);
}

function renderKeyGuard(view, disabled) {
  const name = apiKeyIdentity(view).primary;
  const tier = view.guard_tier || "";
  const profile = view.guard_profile || "";
  const tierSelect = el(
    "ui-select",
    {
      "aria-label": m("ui.guard_tier_for_value", { v0: name }),
      "data-tip": tier ? null : m("ui.guard_tier_auto_tip"),
      disabled,
      onchange: (event) =>
        guard(async () => {
          const value = event.target.value;
          event.target.value = tier;
          await saveKeyGuard(view, value, profile);
        })
    },
    GUARD_TIERS.map((value) => el("option", { value, selected: value === tier, text: m("ui.guard_tier_" + (value || "auto")) }))
  );
  const profileSelect = el(
    "ui-select",
    {
      "aria-label": m("ui.guard_profile_for_value", { v0: name }),
      disabled,
      onchange: (event) =>
        guard(async () => {
          const value = event.target.value;
          event.target.value = profile;
          await saveKeyGuard(view, tier, value);
        })
    },
    guardProfileOptions(profile).map((value) => el("option", { value, selected: value === profile, text: guardProfileText(value) }))
  );
  const status = guardSyncState.status;
  const pending =
    view.guard_sync === "pending"
      ? el("span", {
          class: "tag warn",
          text: m("ui.guard_unsynced"),
          "data-tip": status?.warning || status?.last_error || m("ui.guard_unsynced_tip")
        })
      : null;
  return el("div", { class: "concurrency-editor" }, tierSelect, profileSelect, pending);
}
