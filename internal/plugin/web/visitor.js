const VISITOR_TAB_ICONS = { overview: "gauge", usage: "square-activity", records: "logs", models: "astroid" };
const VISITOR_DAY_MS = 86400000;
const VISITOR_USAGE_MODE = "30d";
const VISITOR_RANGE_PRESETS = [
  { value: "today", label: m("ui.today") },
  { value: "7d", label: m("time.duration_day", { count: 7 }) },
  { value: "30d", label: m("time.duration_day", { count: 30 }) }
];

// Choices last for the session and, where the browser allows it, for the next visit of the same key.
const visitorChoices = new Map();
function visitorChoice(name, fallback) {
  if (!visitorChoices.has(name)) visitorChoices.set(name, viewPreference("account", "visitor-" + name, fallback));
  return visitorChoices.get(name);
}

function setVisitorChoice(name, value) {
  visitorChoices.set(name, value);
  saveViewPreference("account", "visitor-" + name, value);
}

const visitorQueries = {
  previous: createQuery(m("visitor.previous_period")),
  failures: createQuery(m("ui.error_type")),
  activity: createQuery(m("visitor.token_activity")),
  speeds: createQuery(m("visitor.output_speed")),
  models: createQuery(m("visitor.model_usage"))
};
// The usage page reads these while it is filtered, which leaves the other pages their unfiltered figures.
const visitorFilteredQueries = {
  analysis: createQuery(m("ui.analysis"), undefined, dropExpiredVisitorFilter),
  previous: createQuery(m("visitor.previous_period"), undefined, dropExpiredVisitorFilter),
  activity: createQuery(m("visitor.token_activity"), undefined, dropExpiredVisitorFilter),
  speeds: createQuery(m("visitor.output_speed"), undefined, dropExpiredVisitorFilter)
};
const visitorPanelQueries = { analysis: createQuery(m("ui.analysis")), activity: createQuery(m("visitor.token_activity")) };

function clearVisitorQueries() {
  for (const queries of [visitorQueries, visitorFilteredQueries, visitorPanelQueries])
    for (const query of Object.values(queries)) query.clear();
}

// Signing out also empties the pages, so the next key never sees figures of the previous one.
function resetVisitorData() {
  clearVisitorQueries();
  visitorChoices.clear();
  visitorAccountCategory = visitorAccountTerm = visitorModelTerm = "";
  closeVisitorPanel();
  const filled = '.visitor-page [id^="visitor-"]:not(button), #visitor-status, #visitor-panel [id^="visitor-panel-"]:not(button)';
  for (const target of document.querySelectorAll(filled)) target.replaceChildren();
  $("account-identity").replaceChildren();
}

// Slow-moving reads skip the short auto refresh intervals.
function visitorStale(query, reload) { return reload && (!!query.error || Date.now() - query.readAt >= PAGE_STALE_MS); }

// Visitor pages layer page > card (title bar and body) > cell, where a cell holds one figure or one record.
function visitorCard(title, { extra, body, className = "", bodyClass = "" }) {
  return el(
    "section",
    { class: "visitor-card " + className },
    el("div", { class: "visitor-head" }, el("h3", {}, title), extra),
    el("div", { class: "visitor-body " + bodyClass }, body)
  );
}

function visitorCell(label, value, { caption, className = "" } = {}) {
  return el(
    "div",
    { class: "visitor-cell " + className },
    el("span", { class: "visitor-label" }, label),
    el("b", { class: "visitor-value" }, value),
    caption && el("span", { class: "visitor-caption" }, caption)
  );
}

function visitorFacts(rows) {
  return el(
    "dl",
    { class: "visitor-cell visitor-facts" },
    rows.filter(Boolean).map(([label, value]) => el("div", {}, el("dt", {}, label), el("dd", {}, value)))
  );
}

function visitorTag(tone, text, icon) { return el("span", { class: "tag " + tone }, icon && actionIcon(icon), text); }

function visitorNote(text) { return el("span", { class: "visitor-note" }, text); }

function visitorEmpty(text, action) { return el("div", { class: "visitor-card visitor-empty" }, el("b", { text }), action); }

// The page notice names the error and offers the retry.
function visitorPending(target, sources, blocks = [160]) {
  const missing = sources.filter((source) => source.value === null);
  if (!missing.length) return false;
  target.replaceChildren(
    ...(missing.some((source) => source.error)
      ? [visitorEmpty(m("ui.failed_to_load_data"))]
      : [
          el(
            "div",
            { class: "visitor-skeleton", role: "status", "aria-label": m("ui.loading") },
            blocks.map((height) => el("i", { style: "height:" + height + "px" }))
          )
        ])
  );
  return true;
}

function visitorMoney(value, chargedIn) {
  const amount = Number(value || 0);
  return usageMoney(amount, chargedIn, amount >= 0.1 || amount === 0 ? 2 : undefined);
}

function visitorShare(value, total) { return total > 0 ? ((value * 100) / total).toFixed(1) + "%" : "—"; }

function visitorDuration(seconds) {
  const units = [["day", 86400], ["hour", 3600], ["minute", 60]];
  const minutes = Math.max(60, seconds);
  const index = units.findIndex(([, size]) => minutes >= size);
  const [unit, size] = units[index];
  const main = m("time.duration_" + unit, { count: Math.floor(minutes / size) });
  const next = units[index + 1];
  const rest = next ? Math.floor((minutes % size) / next[1]) : 0;
  return rest ? m("ui.join", { v0: main, v1: " ", v2: m("time.duration_" + next[0], { count: rest }) }) : main;
}

function visitorDate(date) {
  const year = date.getFullYear();
  return (year === new Date().getFullYear() ? "" : year + "/") + compactResetDate(date);
}

function visitorTimeOnly(value) { return dateTimeParts(value)?.time || "—"; }

const VISITOR_GENERAL_WINDOWS = ["backend.5_hour_limit", "backend.weekly_limit", "backend.monthly_limit"];

// A window reads the same whether it limits this key's plan or an upstream account.
function subscriptionQuotaWindows(subscription) {
  return (subscription.windows || []).filter((window) => window.dimensions.length).map((window) => {
    const limits = window.dimensions.map((balance) => {
      const metric = QUOTA_DIMENSIONS.find((item) => item.metric === balance.metric);
      return {
        metric: balance.metric,
        label: metric.label,
        percent: remainingQuota(balance.used_percent).percent,
        used: metric.format(balance.used, balance.currency),
        remaining: metric.format(balance.remaining, balance.currency),
        limit: metric.format(balance.limit, balance.currency)
      };
    });
    return {
      name: displayLabel(window.name),
      percent: Math.min(...limits.map((limit) => limit.percent)),
      limits,
      resetAt: window.started ? Date.parse(window.end_at) : NaN,
      seconds: window.period_seconds
    };
  });
}

function accountQuotaWindows(file) {
  return (file.quota?.quota || []).map((row) => {
    const elapsed = !!quotaResetMeta(row)?.elapsed;
    return {
      row,
      name: quotaLabel(row),
      percent: elapsed ? 100 : (row.remaining_percent ?? null),
      resetAt: elapsed ? NaN : Date.parse(row.reset_at),
      seconds: row.window_seconds || 0,
      // An elapsed window's figures belong to its last period.
      counted: true,
      usage: elapsed ? null : row.usage || null,
      estimate: elapsed ? null : row.estimate || null,
      general:
        !row.label_prefix && !row.group_label && !row.group_message && VISITOR_GENERAL_WINDOWS.includes(row.label_message?.message_key)
    };
  });
}

// The share of a window's time that is left.
function quotaTimeLeft({ resetAt, seconds }) {
  const left = (resetAt - Date.now()) / 1000;
  return left > 0 && seconds > 0 ? Math.min(100, (left * 100) / seconds) : null;
}

function quotaResetText({ resetAt, pooled }, { date = false } = {}) {
  if (!Number.isFinite(resetAt)) return m("ui.not_started");
  const left = (resetAt - Date.now()) / 1000;
  if (left <= 0) return m("ui.quota_reset_elapsed");
  const text = m(pooled > 1 ? "visitor.next_resets_in_value" : "visitor.resets_in_value", { v0: visitorDuration(left) });
  return date ? [text, el("span", { class: "visitor-window-date" }, DISPLAY_SEPARATOR, compactResetDate(new Date(resetAt)))] : text;
}

function quotaPercent(percent) { return percent == null ? "—" : [percent.toFixed(0), el("small", {}, "%")]; }

// The fill is the quota left and the notch the time left.
function visitorMeter(window, { large = false, name = window.name } = {}) {
  const { percent } = window;
  const timeLeft = percent == null || window.averaged ? null : quotaTimeLeft(window);
  return el(
    "div",
    {
      class: ["visitor-meter", percent != null && quotaLevel(percent), large && "large"].filter(Boolean).join(" "),
      role: "progressbar",
      "aria-label": name,
      "aria-valuemin": "0",
      "aria-valuemax": "100",
      "aria-valuenow": percent == null ? null : Math.round(percent)
    },
    el("i", { style: "width:" + (percent ?? 0) + "%" }),
    timeLeft != null && el("b", { style: "left:" + timeLeft + "%" })
  );
}

// The key's visitor history setting decides whose requests count towards an account and whether estimates show.
function visitorOwnUsage() { return resources.account.profile.value?.visitor_history === "key_scoped"; }

function visitorEstimatesAllowed() { return resources.account.profile.value?.show_auth_estimates === true; }

function accountUsageLabel() {
  if (visitorOwnUsage()) return m("visitor.this_key_30_days");
  const { visitor_history: mode, created_at: createdAt } = resources.account.profile.value || {};
  const created = Date.parse(createdAt);
  if (mode !== "full" && created > Date.now() - 30 * VISITOR_DAY_MS)
    return m("visitor.account_since_value", { v0: compactResetDate(new Date(created)).slice(0, 5) });
  return m("visitor.account_30_days");
}

function visitorEstimating() { return visitorChoice("quota-estimate", false); }

// Estimates are always in the page and only this class shows them, so the switch neither repaints nor moves anything.
function showVisitorEstimates() {
  document.body.classList.toggle("visitor-estimates", visitorEstimatesAllowed() && visitorEstimating());
  for (const input of document.querySelectorAll(".visitor-switch input")) input.checked = visitorEstimating();
}

function visitorTokenCount(usage) { return tokens(Math.round(usage.tokens)) + " Token"; }

function visitorUsedLabel({ pooled }) {
  if (visitorOwnUsage()) return m("visitor.this_key_used");
  return m(pooled > 1 ? "visitor.total_used" : "ui.quota_used");
}

// The money beside the share left: exact for a plan's own limit, estimated for an account.
function visitorWindowMoney({ limits = [], counted, estimate, estimated, pooled }) {
  if (limits.length === 1)
    return el(
      "span",
      { class: "visitor-window-money" },
      el("span", {}, VISITOR_LEFT_LABELS[limits[0].metric]),
      el("b", {}, limits[0].remaining)
    );
  if (!counted || !visitorEstimatesAllowed()) return null;
  const left = estimate && { cost_usd: Math.max(0, estimate.full.cost_usd - estimate.used.cost_usd), charged_in: estimate.full.charged_in };
  return el(
    "span",
    { class: "visitor-window-money visitor-estimate", "data-tip": estimate ? null : m("ui.quota_estimate_unavailable") },
    el(
      "span",
      {},
      m("visitor.estimated_left"),
      estimated < pooled &&
        el("span", { class: "visitor-window-count" }, DISPLAY_SEPARATOR, m("visitor.account_count", { count: estimated })),
      estimate &&
        el("span", { class: "visitor-window-full" }, DISPLAY_SEPARATOR, m("ui.quota_estimate_full", { v0: quotaMoney(estimate.full) }))
    ),
    el("b", {}, estimate ? "≈ " + quotaMoney(left) : "—")
  );
}

function visitorWindowUsed(window) {
  const { limits = [], usage, counted } = window;
  const [limit] = limits.length === 1 ? limits : [];
  if (!limit && !counted) return null;
  const used = limit
    ? el("b", {}, limit.used)
    : usage ? [el("b", {}, visitorTokenCount(usage)), el("b", {}, quotaMoney(usage))] : el("b", {}, "—");
  return el(
    "span",
    { class: "visitor-window-used" },
    el("span", {}, limit ? m("ui.quota_used") : visitorUsedLabel(window), used),
    limit && el("span", {}, m("visitor.limit_value", { v0: limit.limit }))
  );
}

// One layout for a quota window at every size: the share left, what is used, then the money it stands for.
function visitorWindow(window, { tag = "div", className = "visitor-cell", large = false } = {}) {
  const { name, scope, limits = [], averaged } = window;
  return el(
    tag,
    { class: "visitor-window " + className + (large ? " large" : "") },
    el(
      "span",
      { class: "visitor-window-top" },
      el(large ? "h2" : "span", {}, name, scope && visitorNote(scope)),
      el("span", {}, quotaResetText(window, { date: large }))
    ),
    el(
      "span",
      { class: "visitor-window-main" },
      el(
        "span",
        { class: "visitor-window-share" },
        el("b", {}, quotaPercent(window.percent)),
        m(averaged ? "visitor.average_left" : "visitor.left")
      ),
      visitorWindowMoney(window)
    ),
    visitorMeter(window, { large }),
    limits.length > 1 &&
      el(
        "span",
        { class: "visitor-window-limits" },
        limits.map(({ metric, remaining, limit }) =>
          el("span", {}, el("span", {}, VISITOR_LEFT_LABELS[metric]), el("span", {}, el("b", {}, remaining), DISPLAY_SLASH, limit))
        )
      ),
    visitorWindowUsed(window)
  );
}

// One switch for the estimates of every account, on the overview and in the account panel.
function visitorEstimateSwitch(accounts) {
  // The stored choice and the permission belong to the key, which is known by the time a switch is drawn.
  showVisitorEstimates();
  if (!visitorEstimatesAllowed() || !accounts.some(({ windows }) => windows.some(({ usage }) => usage))) return null;
  const input = el("input", {
    type: "checkbox",
    role: "switch",
    checked: visitorEstimating(),
    onchange: (event) => {
      setVisitorChoice("quota-estimate", event.currentTarget.checked);
      showVisitorEstimates();
    }
  });
  return el("label", { class: "visitor-switch" }, m("ui.quota_estimate"), switchControl({ input }));
}

function visitorQuotaLegend(windows) {
  if (!windows.length) return null;
  const item = (name, label) => el("span", {}, el("i", { class: name }), label);
  return el(
    "div",
    { class: "visitor-legend", "aria-hidden": "true" },
    item("fill", m("visitor.quota_left")),
    windows.some(({ counted }) => counted) && item("used", m("ui.quota_used")),
    windows.some((window) => !window.averaged) && item("notch", m("visitor.time_left"))
  );
}

function visitorAccounts() {
  return (authFilesQueries.account.value || []).map((file) => {
    const windows = accountQuotaWindows(file);
    const known = windows.filter((window) => window.percent != null);
    const general = known.filter((window) => window.general);
    const percents = (general.length ? general : known).map((window) => window.percent);
    const lowest = percents.length ? Math.min(...percents) : null;
    // Without a general window an account still serves while any of its model groups has quota.
    const exhausted = percents.length > 0 && (general.length ? lowest <= 0 : Math.max(...percents) <= 0);
    return {
      file,
      windows: [...windows].sort((a, b) => Number(b.general) - Number(a.general)),
      general,
      lowest,
      state: file.disabled
        ? "disabled"
        : file.unavailable ? "unavailable" : exhausted ? "exhausted" : lowest != null && quotaLevel(lowest) === "low" ? "low" : "ready"
    };
  });
}

const VISITOR_ACCOUNT_TAGS = {
  disabled: () => visitorTag("plain", m("ui.disabled")),
  unavailable: () => visitorTag("bad", m("ui.unavailable")),
  exhausted: () => visitorTag("bad", m("ui.quota_exhausted"))
};

function visitorAccountName(file) { return el("b", { class: "visitor-name mask-blur", text: file.title }); }

function visitorAccountMeta(file) { return [PROVIDER_LABELS[file.category] || file.category, file.quota?.plan].filter(Boolean).join(" "); }

// Event rows carry a credential label instead of an account identifier, so an ambiguous label stays plain text.
function accountForCredential(credential) {
  const [provider, name] = splitCredentialLabel(credential || "").map((part) => String(part).toLocaleLowerCase());
  const matches = visitorAccounts().filter(
    ({ file }) =>
      file.category === provider &&
      [file.title, file.name, String(file.name || "").replace(/\.json$/, "")].some(
        (value) => value && String(displayLabel(value)).toLocaleLowerCase() === name
      )
  );
  return matches.length === 1 ? matches[0].file : null;
}

function credentialForAccount(file) {
  const rows = analysisQueries.account.value?.usage_distribution.credentials || [];
  const matches = rows.filter((row) => row.filter && accountForCredential(row.label || row.key)?.account_id === file.account_id);
  return matches.length === 1 ? matches[0].filter : "";
}

function renderVisitorRangePresets(range) {
  const mode = VISITOR_RANGE_PRESETS.some((preset) => preset.value === range.mode) ? range.mode : "";
  $("time-range-presets").replaceChildren(
    segmentedControl(m("ui.time_range"), VISITOR_RANGE_PRESETS, mode, (value) => guard(() => applyTimeRange({ mode: value })))
  );
  return mode ? m("ui.custom") : null;
}

function setVisitorRange(range) {
  sharedTimeRanges.account = range;
  saveViewPreference("account", "time-range", range);
  updateSharedTimeControl();
}

// Opens the records behind a figure: filters it does not name are cleared.
function openVisitorRecords({ range, ...values } = {}) {
  closeVisitorPanel();
  if (range) setVisitorRange(range);
  for (const [name, filter] of Object.entries(VISITOR_RECORD_FILTERS)) setVisitorFilter(filter, values[name] ?? "");
  if (currentTab === "records") return refilterPage();
  if (!setTab("records")) return;
  scrollTo({ top: 0 });
  guard(() => loadPage(true));
}

function visitorShellItems() {
  if (embedded || document.querySelector("#app .standalone-actions").getClientRects().length) return [];
  return [
    { group: "app", label: m("language.select"), icon: "globe", ...visitorShellChoice(languageChoices(), window.billingI18n.select) },
    { group: "app", label: m("ui.switch_theme"), icon: "sun-moon", ...visitorShellChoice(themeChoices(), selectTheme) },
    { group: "app", label: m("ui.sign_out"), icon: "logout", run: signOut }
  ];
}

function visitorShellChoice(options, change) { return { options, current: options.find((option) => option.selected)?.value, change }; }

// The four visitor pages: what each one reads, when it repaints and which shared controls it uses.
function visitorPages() {
  const { account } = resources;
  const { previous, failures, models } = visitorQueries;
  const analysis = analysisQueries.account, authFiles = authFilesQueries.account, aiProviders = aiProvidersQueries.account;
  const { events, errors } = pagedLists.account;
  const section = (sources, render) => ({ sources, render, displayed: null });
  const usage = [analysis, previous, failures];
  const status = section([account.subscription, authFiles], renderVisitorStatus);
  return {
    overview: {
      timeRange: true,
      currency: true,
      autoRefresh: true,
      queries: [...usage, authFiles],
      load: (reload) =>
        settleLoads([readVisitorUsage(visitorUsageView(), reload), readVisitorFailures(reload), readAuthFiles(true, reload)]),
      sections: [
        status,
        section([account.subscription, authFiles], renderVisitorQuota),
        section([authFiles, account.profile], renderVisitorAccounts),
        section(usage, renderVisitorSummary)
      ]
    },
    usage: {
      timeRange: true,
      currency: true,
      autoRefresh: true,
      filters: Object.values(VISITOR_USAGE_FILTERS),
      load: (reload) => {
        const view = visitorUsageView(visitorUsageFilter());
        return settleLoads([readVisitorUsage(view, reload), readVisitorActivity(view, reload), readVisitorSpeeds(view, reload)]);
      },
      sections: [
        status,
        section([], renderVisitorUsageFilters),
        {
          get sources() {
            const { analysis, previous, activity, speeds } = visitorUsageView(visitorUsageFilter());
            return [analysis, previous, activity, speeds];
          },
          render: renderVisitorUsage,
          displayed: null
        }
      ]
    },
    records: {
      timeRange: true,
      currency: true,
      autoRefresh: true,
      get list() { return pagedLists.account[visitorRecordKind()]; },
      queries: [events.query, errors.query, analysis, authFiles],
      load: readVisitorRecords,
      renderStatus: () => {
        const { list } = pages.account.records;
        if (list.data) list.renderStatus();
      },
      filters: Object.values(VISITOR_RECORD_FILTERS),
      sections: [status, section([events.query, errors.query, analysis], renderVisitorRecords)]
    },
    models: {
      currency: true,
      queries: [models, aiProviders],
      load: (reload) => settleLoads([readVisitorModelUsage(reload), readAIProviders(true, reload)]),
      sections: [
        status,
        section([account.models, account.catalog, account.profile, models], renderVisitorPrices),
        section([account.routing], renderVisitorAccess),
        section([aiProviders, account.profile], renderVisitorProviders)
      ]
    }
  };
}
