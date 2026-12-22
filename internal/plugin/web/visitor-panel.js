// kind is "account" or "request"; an account opened from a request keeps the request to go back to.
const visitorPanel = { kind: "", account: "", entry: null, back: null, window: "", history: null, day: null, error: "", ticket: 0 };

function closeVisitorPanel() { if ($("visitor-panel").open) $("visitor-panel").close(); }

function showVisitorPanel() {
  closeHoverTooltip();
  $("visitor-panel-body").scrollTop = 0;
  if (!$("visitor-panel").open) $("visitor-panel").showModal();
}

function openVisitorRequest(entry) {
  Object.assign(visitorPanel, { kind: "request", entry, back: null });
  renderVisitorRequestPanel();
  showVisitorPanel();
}

function visitorPanelView() {
  return { ...visitorPanelQueries, filter: { account_id: visitorPanel.account }, range: { mode: VISITOR_USAGE_MODE } };
}

function openVisitorAccount(account) {
  const back = $("visitor-panel").open && visitorPanel.kind === "request" ? visitorPanel.entry : visitorPanel.back;
  Object.assign(visitorPanel, {
    kind: "account",
    account,
    back: $("visitor-panel").open ? back : null,
    history: null,
    day: null,
    error: ""
  });
  // Starting the reads first drops the previous account's figures before anything is shown.
  guard(loadVisitorPanel);
  renderVisitorAccountPanel(true);
  showVisitorPanel();
  const file = visitorPanelFile();
  // Manual resets are only known after a quota query.
  if (
    AUTH_RESET_PROVIDERS.includes(file.category) && canRefreshAuthQuota(file) && !file.quota?.fetched_at && !accountUIState.authQuotaBatch
  )
    guard(() => refreshAuthQuota(file, true));
}

function visitorPanelFile() { return authFilesQueries.account.value?.find((file) => file.account_id === visitorPanel.account); }

function loadVisitorPanel() { return settleLoads([loadVisitorAccount(), loadVisitorPanelUsage()]); }

function loadVisitorPanelUsage() {
  const view = visitorPanelView();
  const reads = [readAnalysis(true, visitorStale(view.analysis, true), view), readVisitorActivity(view, true)];
  return settleLoads(reads.map((read) => read.then(() => renderVisitorAccountPanel())));
}

async function loadVisitorAccount() {
  const ticket = ++visitorPanel.ticket;
  const query = { account_id: visitorPanel.account };
  const day = new URLSearchParams({ ...query, ...recentTimeRange("24h") });
  visitorPanel.error = "";
  try {
    const [history, models] = await Promise.all([
      accountAPI("/auth-files/history?" + new URLSearchParams(query)),
      accountAPI("/usage/models?" + day)
    ]);
    if (ticket === visitorPanel.ticket) Object.assign(visitorPanel, { history, day: models.models });
  } catch (error) {
    if (error instanceof AuthError || error instanceof StaleRequestError) throw error;
    if (ticket === visitorPanel.ticket) visitorPanel.error = error.message || String(error);
  } finally { if (ticket === visitorPanel.ticket) renderVisitorAccountPanel(); }
}

function fillVisitorPanel({ icon, title, masked, pills, body, footer }) {
  const content = $("visitor-panel-body");
  const top = content.scrollTop;
  const focused = $("visitor-panel").contains(document.activeElement) && document.activeElement.dataset.focus;
  $("visitor-panel-icon").replaceChildren(...(icon ? [icon] : []));
  setText($("visitor-panel-title"), title);
  $("visitor-panel-title").classList.toggle("mask-blur", !!masked);
  $("visitor-panel-pills").replaceChildren(...(pills || []));
  content.replaceChildren(...body.filter(Boolean));
  $("visitor-panel-footer").replaceChildren(...footer.filter(Boolean));
  content.scrollTop = top;
  if (focused) $("visitor-panel").querySelector(`[data-focus="${CSS.escape(focused)}"]`)?.focus({ preventScroll: true });
}

// Quota refreshes repaint an open panel; opening one renders it before it shows.
function renderVisitorAccountPanel(opening = false) {
  if (visitorPanel.kind !== "account" || !(opening || $("visitor-panel").open)) return;
  const file = visitorPanelFile();
  if (!file) return closeVisitorPanel();
  const { history } = visitorPanel;
  const view = visitorPanelView();
  const errors = [...new Set([visitorPanel.error, view.analysis.error, view.activity.error].map(String).filter(Boolean))].join("\n");
  const account = visitorAccounts().find((item) => item.file === file);
  const quotas = account.windows;
  const names = [
    ...new Set([...quotas.map((window) => String(window.name)), ...(history?.windows || []).map((window) => String(quotaLabel(window)))])
  ];
  if (!names.includes(visitorPanel.window)) visitorPanel.window = names[0] || "";
  const others = visitorAccounts().filter(({ state }) => state !== "disabled");
  const filter = credentialForAccount(file);
  const observed = quotas.find((window) => String(window.name) === visitorPanel.window)?.row.observed_at || file.quota?.fetched_at;
  const loading = accountUIState.authQuotaLoading.has(file.account_id);
  fillVisitorPanel({
    icon: authProviderIcon(file.category),
    title: file.title,
    masked: true,
    pills: others.length > 1 && others.map(({ file: other }) => renderVisitorPanelPill(other, file)),
    body: [
      errors && notice(errors, "error", el("button", { type: "button", onclick: () => guard(loadVisitorPanel) }, m("ui.retry"))),
      el("div", { class: "visitor-sheet-columns" }, renderVisitorPanelQuota(account, names), renderVisitorPanelPlan(account)),
      renderVisitorPanelUsage(),
      renderVisitorPanelTrend(view),
      renderVisitorActivity(view),
      renderVisitorPanelPeriods(),
      renderVisitorPanelModels(file),
      renderVisitorPanelResets(file)
    ],
    footer: [
      visitorPanel.back && renderVisitorPanelBack(),
      visitorNote(observed ? m("ui.quota_observed_at_value", { v0: compactResetDate(new Date(observed)) }) : ""),
      filter &&
        el(
          "button",
          { type: "button", "data-focus": "records", onclick: () => openVisitorRecords({ credential: filter }) },
          m("visitor.account_records")
        ),
      el(
        "button",
        {
          type: "button",
          class: "labeled-icon-button" + (loading ? " loading" : ""),
          "data-focus": "refresh",
          disabled: loading || !canRefreshAuthQuota(file) || !!accountUIState.authQuotaBatch,
          "data-tip": authQuotaRefreshTitle(file),
          onclick: () => guard(() => refreshAuthQuota(file, true))
        },
        actionIcon("refresh"),
        el("span", {}, m("ui.update_quotas"))
      )
    ]
  });
}

function renderVisitorPanelBack() {
  return el("button", { type: "button", onclick: () => openVisitorRequest(visitorPanel.back) }, m("visitor.back_to_request"));
}

function renderVisitorPanelPill(file, current) {
  return el(
    "button",
    {
      type: "button",
      class: "visitor-tile visitor-pill",
      "data-focus": "pill-" + file.account_id,
      "aria-pressed": String(file === current),
      onclick: () => { if (file !== current) openVisitorAccount(file.account_id); }
    },
    authProviderIcon(file.category),
    el("span", { class: "mask-blur", text: String(file.title).split("@")[0] })
  );
}

function renderVisitorPanelQuota(account, names) {
  const { file, windows } = account;
  const window = windows.find((item) => String(item.name) === visitorPanel.window);
  const error = accountUIState.authQuotaErrors.get(file.account_id);
  const row = window?.row;
  const facts = window
    ? [
        [m("ui.quota_used"), window.percent == null ? "—" : (100 - window.percent).toFixed(0) + "%"],
        [m("visitor.reset_time"), ...quotaResetFact(window)],
        row.usage && [m("visitor.this_key_period"), quotaMoney(row.usage), tokens(row.usage.tokens) + " Token"]
      ].filter(Boolean)
    : [];
  return visitorCard(m("ui.quota"), {
    extra:
      names.length > 1 &&
      (names.length > 3
        ? el(
            "ui-select",
            { "aria-label": m("ui.quota_windows"), onchange: (event) => selectVisitorWindow(event.target.value) },
            names.map((name) => el("option", { value: name, text: name, selected: name === visitorPanel.window }))
          )
        : segmentedControl(
            m("ui.quota_windows"),
            names.map((name) => ({ value: name, label: name })),
            visitorPanel.window,
            selectVisitorWindow
          )),
    body: [
      error && el("div", { class: "credential-error", text: error }),
      window
        ? el(
            "div",
            { class: "visitor-cell visitor-quota-main" },
            el("div", { class: "visitor-quota-title" }, el("h2", {}, window.name), quotaForecastTag(window)),
            el("div", { class: "visitor-figure" }, el("strong", {}, quotaPercent(window.percent)), el("span", { text: m("visitor.left") })),
            visitorMeter(window, { large: true }),
            el(
              "dl",
              { class: "visitor-quota-facts" },
              facts.map(([label, value, caption]) =>
                el("div", {}, el("dt", {}, label), el("dd", {}, value, caption && el("span", {}, caption)))
              )
            )
          )
        : el("div", { class: "visitor-cell visitor-none" }, visitorAccountStatus(account))
    ].filter(Boolean)
  });
}

function selectVisitorWindow(name) {
  visitorPanel.window = name;
  renderVisitorAccountPanel();
}

function renderVisitorPanelPlan({ file, state }) {
  const resets = authQuotaResets(file.quota).count;
  const tag = VISITOR_ACCOUNT_TAGS[state]?.() || visitorTag("ok", m("visitor.usable"));
  return visitorCard(m("visitor.plan"), {
    extra: tag,
    bodyClass: "stretch",
    body: [
      visitorCell(PROVIDER_LABELS[file.category] || file.category, file.quota?.plan || "—", { className: "strong" }),
      visitorFacts([[m("ui.in_flight_requests"), int(file.in_flight)], resets != null && [m("ui.manual_resets"), int(resets)]])
    ]
  });
}

function sumVisitorUsage(models) {
  const sum = (field) => models.reduce((total, row) => total + (row[field] || 0), 0);
  return {
    requests: sum("requests"),
    tokens: sum("input_tokens") + sum("output_tokens"),
    cost: sum("cost_usd"),
    chargedIn: commonChargedIn(models)
  };
}

function renderVisitorPanelUsage() {
  const { history, day } = visitorPanel;
  const month = history && { ...credentialUsageSummary(history.usage), cost: history.usage.cost_usd, chargedIn: history.usage.charged_in };
  const today = day && sumVisitorUsage(day);
  const hours = m("time.duration_hour", { count: 24 }), days = m("time.duration_day", { count: 30 });
  const pending = visitorPanel.error ? "—" : "…";
  const label = (metric, period) => m("ui.join", { v0: metric, v1: DISPLAY_SEPARATOR, v2: period });
  return visitorCard(m("visitor.usage"), {
    extra: visitorNote(m("visitor.this_key_30_days")),
    bodyClass: "visitor-triple",
    body: [
      visitorCell(label(m("ui.cost"), hours), today ? visitorMoney(today.cost, today.chargedIn) : pending),
      visitorCell(label(m("ui.tokens"), hours), today ? tokens(today.tokens) : pending),
      visitorCell(label(m("ui.requests"), hours), today ? int(today.requests) : pending),
      visitorCell(label(m("ui.cost"), days), month ? visitorMoney(month.cost, month.chargedIn) : pending),
      visitorCell(label(m("ui.tokens"), days), month ? tokens(month.totalTokens) : pending),
      visitorCell(label(m("ui.requests"), days), month ? int(month.requests) : pending, {
        caption: month?.requests > 0 && m("visitor.success_rate_value", { v0: month.successRate })
      })
    ]
  });
}

function renderVisitorPanelTrend(view) {
  const { value, error } = view.analysis;
  if (value) return renderVisitorTrend(view, { detailed: true });
  return visitorCard(m("ui.value_trend", { v0: VISITOR_METRICS[visitorMetric()].label }), {
    body: el("div", { class: "visitor-cell visitor-none" }, error ? m("ui.failed_to_load_data") : m("ui.loading"))
  });
}

function renderVisitorPanelPeriods() {
  const { history } = visitorPanel;
  const window = history?.windows.find((item) => String(quotaLabel(item)) === visitorPanel.window);
  if (!window?.periods.length) return null;
  const periods = [...window.periods].reverse();
  const range = (period) => quotaPeriodRange(new Date(period.start), new Date(period.end || period.reset_at));
  const used = (period) => Math.min(100, period.used_percent);
  const ownUsage = (value) => m("visitor.this_key_value", { v0: value });
  const title = m("visitor.past_periods");
  return visitorCard([title, visitorNote(window.name || visitorPanel.window)], {
    extra: visitorNote(m("visitor.quota_used_share")),
    body: [
      visitorBars(
        periods.map((period) => ({
          value: used(period),
          title: range(period),
          short: compactResetDate(new Date(period.start)).slice(0, 5),
          usage: period.usage
        })),
        {
          label: title,
          format: (value) => Math.round(value) + "%",
          maximum: 100,
          height: 170,
          selected: periods.findIndex((period) => !period.end),
          detail: (point) => ownUsage(quotaMoney(point.usage) + DISPLAY_SEPARATOR + tokens(point.usage.tokens) + " Token")
        }
      ),
      el(
        "details",
        { class: "visitor-details" },
        el("summary", {}, m("visitor.data_table")),
        el(
          "div",
          { class: "visitor-table-scroll" },
          visitorTable(
            [m("visitor.period"), m("ui.quota_used"), ownUsage(m("ui.tokens")), ownUsage(m("ui.cost")), m("ui.status")],
            window.periods.map((period) => {
              const [tone, reason] = QUOTA_PERIOD_ENDS[period.end_reason] || ["ok", "ui.quota_period_running"];
              return [
                range(period),
                used(period).toFixed(0) + "%",
                tokens(period.usage.tokens),
                quotaMoney(period.usage),
                visitorTag(tone, m(reason))
              ];
            })
          )
        )
      )
    ]
  });
}

function renderVisitorPanelModels(file) {
  const { history } = visitorPanel;
  if (!(history?.usage.requests > 0)) return null;
  const state = modelUsage(true, { ...authFileQuery(file, true), from: history.from, to: history.to });
  if (!state.models && !state.error) state.task.then(() => { if (visitorPanel.history === history) renderVisitorAccountPanel(); });
  const models = [...(state.models || [])].sort((a, b) => b.cost_usd - a.cost_usd);
  return visitorCard(m("visitor.model_usage"), {
    extra: visitorNote(m("visitor.this_key_30_days")),
    bodyClass: "flush",
    body: state.models
      ? el(
          "div",
          { class: "visitor-table-scroll" },
          visitorTable(
            [m("ui.model"), m("ui.requests"), m("ui.tokens"), m("ui.cache_rate"), m("ui.cost")],
            models.map((row) => [
              el("b", { class: "visitor-model-name" }, row.model || m("ui.unknown_model")),
              int(row.requests),
              tokens(row.input_tokens + row.output_tokens),
              visitorShare(row.cache_read_tokens, row.input_tokens),
              el("b", {}, visitorMoney(row.cost_usd, row.charged_in))
            ])
          )
        )
      : el("div", { class: "visitor-none" }, state.error || m("ui.loading"))
  });
}

function renderVisitorPanelResets(file) {
  if (!AUTH_RESET_PROVIDERS.includes(file.category) || !file.quota?.fetched_at || !authQuotaResets(file.quota).count) return null;
  const allowed = resources.account.profile.value?.can_reset_auth_quota === true;
  const reset = el("button", {
    type: "button",
    class: "labeled-icon-button",
    "data-focus": "reset",
    disabled: !canResetAuthQuota(file, true),
    onclick: () => guard(() => resetAuthQuota(file, true))
  });
  setLabeledActionIcon(reset, "rotate-cw-clock", m("ui.reset_quota"));
  return visitorCard(m("ui.manual_resets"), {
    extra: allowed && reset,
    body: renderAuthResetCredits(file, file.quota) || visitorCell(m("visitor.resets_left"), int(authQuotaResets(file.quota).count))
  });
}

function visitorErrorAdvice(status) {
  if (status === 401 || status === 403) return m("visitor.contact_admin");
  if (status === 429 || status >= 500) return m("visitor.retry_later");
  return status >= 400 ? m("visitor.check_request") : "";
}

function renderVisitorRequestPanel() {
  const { entry } = visitorPanel;
  const failed = entry.failed ?? true;
  const { cost } = entry;
  const measured = entry.accounting_quality === "complete";
  const speed = cost ? outputTPS(cost, entry.latency_ms, measured) : null;
  const body = failed ? entry.body || entry.error_body : "";
  const advice = visitorErrorAdvice(entry.status_code);
  const model = entry.billing_model || entry.upstream_model || m("ui.unknown_model");
  fillVisitorPanel({
    title: model,
    body: [
      visitorCard(m("visitor.request_summary"), {
        extra: [
          visitorNote(when(entry.at)),
          failed ? visitorTag("bad", entry.status_code ? "HTTP " + entry.status_code : m("ui.failed")) : visitorTag("ok", m("ui.succeeded"))
        ],
        bodyClass: "visitor-quad",
        body: [
          cost && visitorCell(m("ui.cost"), failed && !cost.total ? "—" : costMoney(cost.total, cost.currency)),
          visitorCell(m("visitor.duration"), latency(entry.latency_ms)),
          visitorCell(m("visitor.first_token"), latency(entry.ttft_ms)),
          cost && visitorCell(m("visitor.output_speed"), speed == null ? "—" : tokenRate(speed))
        ].filter(Boolean)
      }),
      failed &&
        visitorCard(m("visitor.error"), {
          bodyClass: "pair",
          body: [
            visitorCell(m("ui.type"), entry.error_type || m("ui.uncategorized"), { className: advice ? "" : "wide" }),
            advice && visitorCell(m("visitor.next_step"), advice),
            el("pre", { class: "visitor-cell visitor-error-body", tabindex: "0", text: body || m("ui.no_error_details") })
          ].filter(Boolean)
        }),
      measured && renderVisitorCost(entry),
      renderVisitorSource(entry)
    ],
    footer: [
      visitorNote(""),
      (entry.billing_model || entry.upstream_model) &&
        el(
          "button",
          { type: "button", onclick: () => openVisitorRecords({ model: entry.billing_model || entry.upstream_model }) },
          m("visitor.same_model")
        )
    ]
  });
}

function renderVisitorCost({ cost }) {
  const rows = costRows(cost, cost.cache_write_tokens > 0);
  const input = requestInputTokens(cost);
  return visitorCard(m("ui.cost_breakdown"), {
    extra: [
      input > 0 && visitorNote([m("ui.cache_rate"), " ", cacheReadRate(cost.cache_read_tokens, input)]),
      cost.tiered && visitorTag("plain", costTierText(cost)),
      cost.multiplier === 2.5 && visitorTag("plain", "×2.5")
    ],
    bodyClass: "flush",
    body: visitorTable(
      [m("ui.type"), m("ui.tokens"), m("visitor.unit_price"), m("ui.cost")],
      rows.map(([name, count, price, amount]) => [
        el("span", {}, name),
        exactTokens(count),
        costMoney(price, cost.currency),
        el("b", {}, costMoney(amount, cost.currency))
      ])
    )
  });
}

function renderVisitorSource(entry) {
  const file = accountForCredential(entry.credential);
  const { session_id: session, parent_session_id: parent, request_id: request } = entry.execution || {};
  const tier = [entry.effective_service_tier ?? entry.service_tier, entry.response_service_tier].filter(Boolean).join(DISPLAY_SLASH);
  const transport = entry.transport === "websocket" ? "WebSocket" : entry.stream == null ? "" : entry.stream ? "SSE" : "HTTP";
  const code = (value) => value && el("span", { class: "mono" }, value);
  const mismatch = entry.response_model && entry.response_model !== entry.upstream_model;
  const quota = (value) => value && value.remaining_percent.toFixed(0) + "%";
  const facts = [
    [m("visitor.upstream_model"), entry.upstream_model !== entry.billing_model && code(entry.upstream_model)],
    [m("visitor.response_model"), mismatch && code(entry.response_model)],
    [m("visitor.reasoning_effort"), entry.reasoning_effort],
    [m("visitor.service_tier"), tier],
    [m("visitor.endpoint"), code(entry.endpoint)],
    [m("visitor.transport"), transport],
    [m("visitor.executor"), entry.executor_type],
    [m("backend.5_hour_limit"), quota(entry.quota_five_hour)],
    [m("backend.weekly_limit"), quota(entry.quota_weekly)],
    [m("ui.session_id"), code(session)],
    [m("ui.parent_session_id"), code(parent)],
    [m("visitor.request_id"), code(request)],
    ["User-Agent", code(entry.user_agent)],
    ["X-Forwarded-For", code(entry.x_forwarded_for)]
  ].filter(([, value]) => value);
  const identity = [
    file && authProviderIcon(file.category),
    el(
      "span",
      { class: "visitor-account-name" },
      file
        ? visitorAccountName(file)
        : el("b", { class: "visitor-name" }, entry.credential ? maskedLabelText(entry.credential) : m("ui.unknown_credential")),
      el("span", { class: "visitor-account-meta" }, file ? visitorAccountMeta(file) : m("ui.credential"))
    ),
    file && actionIcon("chevron")
  ];
  return visitorCard(m("visitor.source"), {
    body: [
      file
        ? el(
            "button",
            {
              type: "button",
              class: "visitor-tile visitor-cell visitor-source-account",
              onclick: () => openVisitorAccount(file.account_id)
            },
            identity
          )
        : el("div", { class: "visitor-cell visitor-source-account" }, identity),
      facts.length > 0 && visitorFacts(facts)
    ].filter(Boolean)
  });
}

$("visitor-panel-close").replaceChildren(actionIcon("x"));
$("visitor-panel-close").onclick = closeVisitorPanel;
// A press must start on the backdrop to close the panel, as text selections may end there.
let visitorBackdropPress = false;
$("visitor-panel").addEventListener("pointerdown", (event) => { visitorBackdropPress = event.target === event.currentTarget; });
$("visitor-panel").addEventListener("click", (event) => {
  if (visitorBackdropPress && event.target === event.currentTarget) closeVisitorPanel();
});
$("visitor-panel").addEventListener("close", () => {
  visitorPanel.ticket++;
  visitorPanel.kind = "";
  visitorPanel.back = null;
});
