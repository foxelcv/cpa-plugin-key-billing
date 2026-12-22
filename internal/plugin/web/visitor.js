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
      general:
        !row.label_prefix && !row.group_label && !row.group_message && VISITOR_GENERAL_WINDOWS.includes(row.label_message?.message_key)
    };
  });
}

function quotaPace({ percent, resetAt, seconds }) {
  const left = (resetAt - Date.now()) / 1000;
  if (percent == null || !(left > 0) || !(seconds > 0)) return { timeLeft: null, exhausts: null };
  const elapsed = Math.max(0, seconds - left);
  // The first minutes of a window say too little about its rate.
  const lasts = percent < 100 && elapsed > seconds * 0.03 ? (percent * elapsed) / (100 - percent) : Infinity;
  return { timeLeft: Math.min(100, (left * 100) / seconds), exhausts: percent > 0 && lasts < left ? lasts : null };
}

function quotaResetText({ resetAt }) {
  if (!Number.isFinite(resetAt)) return m("ui.not_started");
  const left = (resetAt - Date.now()) / 1000;
  return left > 0 ? m("visitor.resets_in_value", { v0: visitorDuration(left) }) : m("ui.quota_reset_elapsed");
}

// The label already names the reset, so the value holds only the time left and the date.
function quotaResetFact(window) {
  const left = (window.resetAt - Date.now()) / 1000;
  return left > 0
    ? [m("visitor.in_value", { v0: visitorDuration(left) }), compactResetDate(new Date(window.resetAt))]
    : [quotaResetText(window)];
}

function quotaPercent(percent) { return percent == null ? "—" : [percent.toFixed(0), el("small", {}, "%")]; }

// The fill is the quota left and the notch the time left, so a fill short of the notch runs out early.
function visitorMeter(window, { large = false, name = window.name } = {}) {
  const { percent } = window;
  const { timeLeft } = quotaPace(window);
  return el(
    "div",
    {
      class: "visitor-meter " + (percent == null ? "" : quotaLevel(percent)) + (large ? " large" : ""),
      role: "progressbar",
      "aria-label": name,
      "aria-valuemin": "0",
      "aria-valuemax": "100",
      "aria-valuenow": percent == null ? null : Math.round(percent)
    },
    el("i", { style: "width:" + (percent ?? 0) + "%" }),
    timeLeft != null && !window.averaged && el("b", { style: "left:" + timeLeft + "%" })
  );
}

function quotaForecastTag(window) {
  const { exhausts } = window.averaged ? {} : quotaPace(window);
  return exhausts ? visitorTag("warn", m("visitor.exhausts_in_value", { v0: visitorDuration(exhausts) }), "triangle-alert") : null;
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
