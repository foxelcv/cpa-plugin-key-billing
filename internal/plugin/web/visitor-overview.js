const VISITOR_POOLS = [
  { seconds: 604800, name: m("visitor.accounts_weekly_quota") },
  { seconds: 18000, name: m("visitor.accounts_5_hour_quota") }
];
const VISITOR_LEFT_LABELS = { amount: m("visitor.cost_left"), tokens: m("visitor.tokens_left"), requests: m("visitor.requests_left") };
const VISITOR_TILE_THRESHOLD = 8;
const VISITOR_CARD_WINDOWS = 4;
let visitorAccountCategory = "";
let visitorAccountTerm = "";

// Any reachable account can serve the key, so a pool is their mean, spent ones included, rather than its weakest account.
function visitorPool(name, windows) {
  const resets = windows.map((window) => window.resetAt).filter(Number.isFinite);
  return {
    name,
    percent: windows.reduce((sum, window) => sum + window.percent, 0) / windows.length,
    resetAt: resets.length ? Math.min(...resets) : NaN,
    seconds: windows[0].seconds,
    pooled: windows.length,
    scope: m("visitor.account_average", { count: windows.length }),
    averaged: true
  };
}

function visitorGeneralPools(accounts) {
  return VISITOR_POOLS.flatMap(({ seconds, name }) => {
    const windows = accounts.flatMap(({ general }) => general.filter((window) => window.seconds === seconds).slice(0, 1));
    return windows.length ? visitorPool(name, windows) : [];
  });
}

// Some accounts only have quotas per model group or for other periods, which keep their own names.
function visitorNamedPools(accounts) {
  const pools = new Map();
  for (const window of accounts.flatMap(({ windows }) => windows)) {
    const name = String(window.name);
    if (window.percent != null) pools.set(name, [...(pools.get(name) || []), window]);
  }
  return [...pools.values()].map((windows) => visitorPool(windows[0].name, windows));
}

// The plan's own windows lead, tightest first; without a plan the account pools do.
function visitorQuotas(subscription) {
  const tightest = (a, b) => a.percent - b.percent;
  const accounts = visitorAccounts().filter(({ state }) => state !== "disabled" && state !== "unavailable");
  const windows = subscriptionQuotaWindows(subscription).sort(tightest);
  const general = visitorGeneralPools(accounts);
  if (windows.length) return [...windows, ...general];
  // A lone account is worth naming and keeps its pace; an average of several has none.
  const only = accounts.length === 1 && { scope: visitorAccountMeta(accounts[0].file) };
  return (general.length ? general : visitorNamedPools(accounts)).map((pool) => ({ ...pool, ...only, averaged: pool.pooled > 1 }))
    .sort(tightest);
}

// The header keeps the key's state in view on every page.
function renderVisitorStatus() {
  const { value } = resources.account.subscription;
  $("visitor-status").replaceChildren(value ? visitorKeyStatus(value.subscription, visitorQuotas(value.subscription)[0]) : "");
}

function visitorKeyStatus(subscription, tightest) {
  if (subscription.expired) return visitorTag("bad", m("ui.plan_expired"));
  if (subscription.blocked) return visitorTag("bad", m("ui.quota_exhausted"));
  if (tightest && quotaLevel(tightest.percent) === "low") return visitorTag("warn", m("visitor.quota_low"));
  return visitorTag("ok", m("ui.active"));
}

function renderVisitorQuota() {
  const target = $("visitor-quota");
  const data = resources.account.subscription;
  // Without a plan the account pools are the quota, so they load before anything shows. Concurrency does not depend on them.
  const accounts = authFilesQueries.account;
  if (visitorPending(target, data.value?.subscription.unlimited && !accounts.error ? [data, accounts] : [data], [330])) return;
  const { subscription, concurrency } = data.value;
  const unbound = subscription.unlimited === true;
  const [main, ...rest] = visitorQuotas(subscription);
  target.replaceChildren(
    visitorCard(m("ui.quota"), {
      extra: [
        unbound && concurrency.limit > 0 && visitorNote([m("visitor.concurrency"), " ", ...visitorConcurrency(concurrency)]),
        main &&
          el(
            "div",
            { class: "visitor-legend", "aria-hidden": "true" },
            el("span", {}, el("i", { class: "fill" }), m("visitor.quota_left")),
            [main, ...rest].some((window) => !window.averaged) && el("span", {}, el("i", { class: "notch" }), m("visitor.time_left"))
          )
      ],
      bodyClass: "visitor-quota-cells" + (rest.length === 1 ? " pair" : ""),
      body: !main
        ? unbound
          ? el(
              "div",
              { class: "visitor-cell visitor-none" },
              accounts.value === null ? m("ui.failed_to_load_data") : m("visitor.no_account_quota")
            )
          : visitorCell(m("ui.quota"), "—")
        : [
            renderMainQuota(main, subscription),
            rest.length === 1
              ? renderMainQuota(rest[0], subscription)
              : rest.length > 0 && el("div", { class: "visitor-quota-side" + (rest.length > 3 ? " dense" : "") }, rest.map(renderSideQuota))
          ]
    }),
    ...(unbound ? [] : [renderVisitorPlan(subscription, concurrency)])
  );
}

function visitorConcurrency({ current, limit }) { return [int(current), el("small", {}, DISPLAY_SLASH, limit > 0 ? int(limit) : "∞")]; }

function renderMainQuota(window, subscription) {
  const facts = [
    ...(window.limits || []).map((limit) => [
      VISITOR_LEFT_LABELS[limit.metric],
      limit.remaining,
      m("visitor.of_value", { v0: limit.limit })
    ]),
    window.pooled && [m("visitor.scope"), window.scope],
    [window.pooled ? m("visitor.next_reset") : m("visitor.reset_time"), ...quotaResetFact(window)]
  ].filter(Boolean);
  return el(
    "div",
    { class: "visitor-cell visitor-quota-main" },
    el("div", { class: "visitor-quota-title" }, el("h2", {}, window.name), !subscription.expired && quotaForecastTag(window)),
    el("div", { class: "visitor-figure" }, el("strong", {}, quotaPercent(window.percent)), el("span", { text: m("visitor.left") })),
    visitorMeter(window, { large: true }),
    el(
      "dl",
      { class: "visitor-quota-facts" },
      facts.map(([label, value, caption]) => el("div", {}, el("dt", {}, label), el("dd", {}, value, caption && el("span", {}, caption))))
    )
  );
}

function renderSideQuota(window) {
  const limits = window.limits || [];
  const amount = (limit) => limit.remaining + DISPLAY_SLASH + limit.limit;
  const single = limits.length === 1 ? amount(limits[0]) : window.scope || "";
  return visitorQuotaCell(window, {
    foot: [el("span", {}, single), el("span", {}, quotaResetText(window))],
    limits: limits.length > 1 && limits.map((limit) => [limit.label, amount(limit)])
  });
}

function visitorQuotaCell(window, { foot, limits, name = window.name, tag = "div" } = {}) {
  return el(
    tag,
    { class: "visitor-cell visitor-quota-cell" },
    el("span", { class: "visitor-quota-head" }, el("span", { class: "visitor-label" }, name), el("b", {}, quotaPercent(window.percent))),
    visitorMeter(window),
    limits && el("span", { class: "visitor-quota-limits" }, limits.map(([label, value]) => el("span", {}, el("span", {}, label), value))),
    el("span", { class: "visitor-quota-foot" }, foot)
  );
}

function renderVisitorPlan(subscription, concurrency) {
  const tag = subscription.expired ? visitorTag("bad", m("ui.plan_expired")) : visitorTag("ok", m("visitor.plan_active"));
  const expiresAt = Date.parse(subscription.expires_at);
  const left = (expiresAt - Date.now()) / 1000;
  const expiry = !Number.isFinite(expiresAt)
    ? m("visitor.no_expiry")
    : left > 0 ? m("visitor.in_value", { v0: visitorDuration(left) }) : m("visitor.value_ago", { v0: visitorDuration(-left) });
  return visitorCard(m("ui.subscription"), {
    extra: [subscription.shared_quota && visitorTag("plain", m("ui.shared_quota")), tag],
    bodyClass: "visitor-plan",
    body: [
      visitorCell(m("visitor.plan"), displayLabel(subscription.name || "—"), { className: "wide strong" }),
      visitorCell(m("visitor.expiry"), expiry, {
        caption: Number.isFinite(expiresAt) && [
          visitorDate(new Date(expiresAt)),
          left > 0 && subscription.stop_on_expiry && el("span", {}, m("visitor.stops_on_expiry"))
        ]
      }),
      subscription.expired
        ? visitorCell(m("visitor.renewal"), m("visitor.contact_admin"))
        : visitorCell(m("visitor.concurrency"), visitorConcurrency(concurrency))
    ]
  });
}

// Quota reads change accounts in place, so they repaint every view of an account.
function renderVisitorAuthFiles() {
  renderVisitorAccounts();
  if (currentTab === "overview") renderVisitorQuota();
}

function updateVisitorBatchProgress(label) {
  const button = $("visitor-quota-refresh");
  if (button) setText(button.lastChild, label);
}

function renderVisitorAccounts() {
  renderVisitorAccountPanel();
  if (currentTab !== "overview") return;
  const target = $("visitor-accounts");
  if (visitorPending(target, [authFilesQueries.account], [26, 166, 166])) return;
  const accounts = visitorAccounts();
  if (!accounts.length) {
    target.replaceChildren();
    return;
  }
  const active = accounts.filter(({ state }) => state !== "disabled");
  const disabled = accounts.length - active.length;
  const categories = [...new Set(active.map(({ file }) => file.category))];
  if (visitorAccountCategory && visitorAccountCategory !== "disabled" && !categories.includes(visitorAccountCategory))
    visitorAccountCategory = "";
  if (visitorAccountCategory === "disabled" && !disabled) visitorAccountCategory = "";
  const layout = active.length > VISITOR_TILE_THRESHOLD ? visitorChoice("accounts", "tiles") : "grid";
  const focused = document.activeElement?.closest("#visitor-accounts [data-focus]")?.dataset.focus;
  target.replaceChildren(
    renderVisitorAccountHeader(active, layout),
    renderVisitorAccountFilters(active, disabled, categories),
    el("div", { id: "visitor-account-list" })
  );
  renderVisitorAccountList(accounts, layout);
  if (focused) target.querySelector(`[data-focus="${CSS.escape(focused)}"]`)?.focus({ preventScroll: true });
}

function renderVisitorAccountHeader(active, layout) {
  const count = (state) => active.filter((account) => account.state === state).length;
  const usable = count("ready") + count("low");
  const batch = accountUIState.authQuotaBatch;
  const refreshable = active.some(({ file }) => canRefreshAuthQuota(file));
  return el(
    "div",
    { class: "visitor-heading" },
    el("h2", {}, m("visitor.accounts")),
    visitorTag(usable ? "ok" : "bad", m("visitor.usable_value_value", { v0: usable, v1: active.length })),
    count("low") > 0 && visitorTag("warn", m("visitor.quota_low_value", { v0: count("low") })),
    count("exhausted") > 0 && visitorTag("bad", m("visitor.quota_exhausted_value", { v0: count("exhausted") })),
    count("unavailable") > 0 && visitorTag("bad", m("visitor.unavailable_value", { v0: count("unavailable") })),
    el(
      "div",
      { class: "visitor-heading-actions" },
      active.length > VISITOR_TILE_THRESHOLD &&
        segmentedControl(
          m("visitor.layout"),
          [{ value: "tiles", label: m("visitor.tiles") }, { value: "list", label: m("visitor.list") }],
          layout,
          (value) => {
            setVisitorChoice("accounts", value);
            renderVisitorAccounts();
          }
        ),
      active.length > 1 &&
        el(
          "ui-select",
          {
            "aria-label": m("visitor.sort_accounts"),
            onchange: (event) => {
              setVisitorChoice("account-sort", event.target.value);
              renderVisitorAccounts();
            }
          },
          [
            ["quota", m("visitor.least_quota_first")],
            ["name", m("visitor.by_name")]
          ].map(([value, text]) => el("option", { value, text, selected: visitorChoice("account-sort", "quota") === value }))
        ),
      refreshable &&
        el(
          "button",
          {
            type: "button",
            id: "visitor-quota-refresh",
            class: "labeled-icon-button" + (batch ? " loading" : ""),
            disabled: !!batch,
            onclick: () => guard(() => refreshFilteredAuthQuotas(true))
          },
          actionIcon("refresh"),
          el("span", {}, batch ? m("ui.updating_value_value", { v0: batch.done, v1: batch.total }) : m("ui.update_quotas"))
        )
    )
  );
}

function renderVisitorAccountFilters(active, disabled, categories) {
  const pills = categories.map((category) => ({
    value: category,
    label: PROVIDER_LABELS[category] || category,
    count: active.filter(({ file }) => file.category === category).length,
    icon: authProviderIcon(category)
  }));
  if (disabled) pills.push({ value: "disabled", label: m("ui.disabled"), count: disabled });
  const searchable = active.length > VISITOR_TILE_THRESHOLD;
  if (pills.length < 2 && !searchable) return "";
  return el(
    "div",
    { class: "visitor-pills" },
    pills.length > 1 &&
      [{ value: "", label: m("visitor.all"), count: active.length }, ...pills].map((pill) =>
        el(
          "button",
          {
            type: "button",
            class: "visitor-tile visitor-pill",
            "data-focus": "category-" + pill.value,
            "aria-pressed": String(visitorAccountCategory === pill.value),
            onclick: () => {
              visitorAccountCategory = pill.value;
              renderVisitorAccounts();
            }
          },
          pill.icon,
          pill.label,
          el("span", { class: "visitor-pill-count" }, int(pill.count))
        )
      ),
    searchable &&
      el("input", {
        type: "search",
        autocomplete: "off",
        "data-focus": "search",
        placeholder: m("visitor.search_accounts"),
        "aria-label": m("visitor.search_accounts"),
        value: visitorAccountTerm,
        oninput: (event) => {
          visitorAccountTerm = event.target.value;
          renderVisitorAccountList(visitorAccounts(), visitorChoice("accounts", "tiles"));
        }
      })
  );
}

function renderVisitorAccountList(accounts, layout) {
  const term = visitorAccountTerm.trim().toLocaleLowerCase();
  const name = ({ file }) => String(file.title);
  const shown = accounts.filter(({ file, state }) => {
    if ((visitorAccountCategory === "disabled") !== (state === "disabled")) return false;
    if (visitorAccountCategory && visitorAccountCategory !== "disabled" && file.category !== visitorAccountCategory) return false;
    return (!term || [file.title, file.name, file.quota?.plan].some((value) => String(value || "").toLocaleLowerCase().includes(term)));
  });
  const byName = (a, b) => name(a).localeCompare(name(b), locale());
  // Unknown quotas follow the known ones and accounts that cannot serve come last.
  const rank = ({ state, lowest }) => (state === "unavailable" ? 102 : (lowest ?? 101));
  shown.sort(visitorChoice("account-sort", "quota") === "name" ? byName : (a, b) => rank(a) - rank(b) || byName(a, b));
  const render = { grid: renderVisitorAccountCard, tiles: renderVisitorAccountTile, list: renderVisitorAccountRow }[layout];
  $("visitor-account-list").replaceChildren(
    ...(shown.length
      ? [
          layout === "list"
            ? el("div", { class: "visitor-card visitor-account-table" }, renderVisitorAccountTableHead(), shown.map(render))
            : el("div", { class: "visitor-account-" + layout }, shown.map(render))
        ]
      : [visitorEmpty(m("ui.no_matches"))]),
    renderVisitorNextResets(shown)
  );
}

function visitorAccountButton({ file, state }, className, children) {
  return el(
    "button",
    {
      type: "button",
      class: "visitor-tile " + className + (state === "disabled" ? " disabled" : ""),
      "data-focus": "account-" + file.account_id,
      "aria-haspopup": "dialog",
      onclick: () => openVisitorAccount(file.account_id)
    },
    children
  );
}

function visitorAccountUsage(file) {
  return el(
    "span",
    { class: "visitor-account-usage" },
    el("b", {}, visitorMoney(file.usage.cost_usd, file.usage.charged_in)),
    el("span", {}, m("visitor.this_key_30_days"))
  );
}

function visitorAccountStatus({ file, state, windows }) {
  if (accountUIState.authQuotaLoading.has(file.account_id)) return m("ui.updating_quotas");
  if (accountUIState.authQuotaErrors.has(file.account_id) && !windows.length) return m("visitor.quota_refresh_failed");
  if (state === "disabled") return m("ui.disabled");
  return file.quota_supported ? m("visitor.quota_not_queried") : m("visitor.quota_not_supported");
}

function renderVisitorAccountCard(account) {
  const { file, windows, state } = account;
  return visitorAccountButton(account, "visitor-card visitor-account", [
    el(
      "span",
      { class: "visitor-head" },
      authProviderIcon(file.category),
      el(
        "span",
        { class: "visitor-account-name" },
        visitorAccountName(file),
        el("span", { class: "visitor-account-meta" }, el("span", {}, visitorAccountMeta(file)), VISITOR_ACCOUNT_TAGS[state]?.())
      ),
      visitorAccountUsage(file),
      actionIcon("chevron")
    ),
    el(
      "span",
      { class: "visitor-body" + (windows.length > 1 ? " pair" : "") },
      windows.length
        ? windows.slice(0, VISITOR_CARD_WINDOWS).map((window) =>
            visitorQuotaCell(window, { tag: "span", foot: [el("span", {}, quotaResetText(window)), quotaForecastTag(window)] })
          )
        : el("span", { class: "visitor-cell visitor-account-status" }, visitorAccountStatus(account))
    )
  ]);
}

function renderVisitorAccountTile(account) {
  const { file, windows, state } = account;
  return visitorAccountButton(account, "visitor-card visitor-account-tile", [
    el("span", { class: "visitor-head" }, authProviderIcon(file.category), visitorAccountName(file), VISITOR_ACCOUNT_TAGS[state]?.()),
    el(
      "span",
      { class: "visitor-body" },
      windows.length
        ? windows.slice(0, 2).map((window) =>
            el(
              "span",
              { class: "visitor-tile-window" },
              el("span", {}, window.name),
              visitorMeter(window),
              el("b", {}, window.percent == null ? "—" : window.percent.toFixed(0) + "%")
            )
          )
        : el("span", { class: "visitor-note" }, visitorAccountStatus(account))
    )
  ]);
}

function renderVisitorAccountTableHead() {
  return el(
    "div",
    { class: "visitor-account-row head", "aria-hidden": "true" },
    [m("visitor.account"), m("visitor.short_window"), m("visitor.long_window"), m("visitor.this_key_30_days"), ""].map((label) =>
      el("span", {}, label)
    )
  );
}

function renderVisitorAccountRow(account) {
  const { file, windows, state } = account;
  const ordered = [...windows].filter((window) => window.seconds).sort((a, b) => a.seconds - b.seconds);
  const long = ordered.findLast((window) => window.seconds >= 86400);
  const short = ordered.find((window) => window.seconds < 86400);
  const cell = (window) =>
    window
      ? el(
          "span",
          { class: "visitor-row-window" },
          el(
            "span",
            { class: "visitor-quota-head" },
            el("span", { class: "visitor-label" }, window.name),
            el("b", {}, quotaPercent(window.percent))
          ),
          visitorMeter(window),
          el("span", { class: "visitor-caption" }, quotaResetText(window))
        )
      : el("span", { class: "visitor-note" }, windows.length ? "—" : visitorAccountStatus(account));
  return visitorAccountButton(account, "visitor-account-row", [
    el(
      "span",
      { class: "visitor-account-identity" },
      authProviderIcon(file.category),
      el(
        "span",
        { class: "visitor-account-name" },
        visitorAccountName(file),
        el("span", { class: "visitor-account-meta" }, el("span", {}, visitorAccountMeta(file)), VISITOR_ACCOUNT_TAGS[state]?.())
      )
    ),
    cell(short),
    cell(long),
    el("span", { class: "visitor-account-usage" }, el("b", {}, visitorMoney(file.usage.cost_usd, file.usage.charged_in))),
    actionIcon("chevron")
  ]);
}

function renderVisitorNextResets(accounts) {
  const now = Date.now();
  const next = accounts.flatMap(({ file, windows, state }) =>
    state === "disabled" ? [] : windows.filter((window) => window.percent < 90 && window.resetAt > now).map((window) => ({ file, window }))
  )
    .sort((a, b) => a.window.resetAt - b.window.resetAt)
    .slice(0, 3);
  if (accounts.length < 2 || !next.length) return "";
  return el(
    "div",
    { class: "visitor-card visitor-next" },
    el("h3", {}, m("visitor.next_resets")),
    next.map(({ file, window }) =>
      el(
        "div",
        { class: "visitor-cell" },
        el("span", { class: "visitor-next-name" }, visitorAccountName(file), el("span", {}, window.name)),
        el("b", {}, m("visitor.in_value", { v0: visitorDuration((window.resetAt - now) / 1000) }))
      )
    )
  );
}

$("visitor-usage-open").append(actionIcon("chevron"));
$("visitor-usage-open").onclick = () => {
  openTab("usage");
  scrollTo({ top: 0 });
};
