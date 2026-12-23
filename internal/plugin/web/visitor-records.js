const VISITOR_EVENT_COLUMN_LAYOUT = "visitor-event-columns";
const VISITOR_RECORD_FILTERS = {
  result: { id: "record-result", label: m("ui.result") },
  model: { ...modelFilter("record-model", "events"), all: m("ui.all_models") },
  credential: { ...credentialFilter("record-credential", "events"), all: m("visitor.all_accounts") },
  error_type: { ...ERROR_EVENT_FILTERS.error_type, id: "record-error-type" }
};

// width is the column's grid track, sized without its content so that rows line up; the first six columns are the default table.
const VISITOR_EVENT_COLUMNS = [
  { id: "time", label: m("ui.time"), width: "96px", required: true, cell: ({ entry }) => visitorEventTime(entry) },
  { id: "model", label: m("ui.model"), width: "minmax(160px, 1.4fr)", cell: requestEventModel },
  { id: "credential", label: m("visitor.account"), width: "minmax(130px, 1.2fr)", cell: ({ entry }) => visitorEventCredential(entry) },
  { id: "tokens", label: m("visitor.input_output_tokens"), width: "minmax(170px, 1.2fr)", cell: visitorEventTokens },
  { id: "latency", label: m("visitor.duration"), width: "72px", class: "num", cell: ({ entry }) => latency(entry.latency_ms) },
  { id: "cost", label: m("ui.cost"), width: "92px", class: "num", cell: visitorEventCost },
  ...REQUEST_EVENT_COLUMNS.filter((column) => !column.admin && !["time", "model", "cost"].includes(column.id)).map((column) => ({
    ...column,
    width: { session_id: "340px", user_agent: "220px", x_forwarded_for: "180px", executor_credential: "200px" }[column.id] || "130px",
    defaultVisible: false
  }))
];

function visitorFilterValue(name) { return filterValue(true, VISITOR_RECORD_FILTERS[name]); }

function setVisitorFilter(filter, value) {
  filterValues.account.set(filter.id, value);
  saveViewPreference("account", "filter." + filter.id, value);
}

function visitorRecordKind() { return visitorFilterValue("result") === "true" ? "errors" : "events"; }

function visitorFiltered() { return Object.keys(VISITOR_RECORD_FILTERS).some((name) => visitorFilterValue(name) !== ""); }

// The failed view reads the errors and keeps the unfiltered results for the counts of the other views.
function visitorRecordQuery(kind) {
  const { model, credential, error_type: errorType } = VISITOR_RECORD_FILTERS;
  if (kind === "errors") return filterQuery(true, { model, credential, error_type: errorType });
  const failed = visitorFilterValue("result") === "false" ? { failed: "false" } : {};
  return { ...filterQuery(true, { model, credential }), ...failed };
}

function readVisitorRecords(reload) {
  const { events, errors } = pagedLists.account;
  return settleLoads([
    events.load(reload),
    visitorRecordKind() === "errors" && errors.load(reload),
    readAnalysis(true, reload),
    readAuthFiles(true, reload)
  ]);
}

function visitorEventTime(entry) {
  return el(
    "span",
    { class: "visitor-record-time" },
    el("i", {
      class: "visitor-dot" + (entry.failed ? " failed" : ""),
      role: "img",
      "aria-label": entry.failed ? m("ui.failed") : m("ui.succeeded")
    }),
    visitorTimeOnly(entry.at)
  );
}

function visitorEventCredential(entry) {
  return el(
    "span",
    { class: "visitor-ellipsis", "data-tip": displayLabel(entry.credential) || null, "data-tip-overflow": "" },
    entry.credential ? maskedLabelText(entry.credential) : m("ui.unknown_credential")
  );
}

function visitorEventTokens({ entry, cost, measured, input }) {
  if (entry.failed && !measured) return failureTag(entry);
  if (!measured) return "—";
  return [
    tokens(input) + DISPLAY_SLASH + tokens(cost.billed_output_tokens),
    input > 0 && el("small", {}, m("visitor.cached_value", { v0: Math.round((cost.cache_read_tokens * 100) / input) }))
  ];
}

function visitorEventCost({ entry, cost }) { return entry.failed && !cost.total ? "—" : costMoney(cost.total, cost.currency); }

function renderVisitorRecords() {
  renderVisitorRecordFilters();
  const failed = visitorRecordKind() === "errors";
  $("visitor-events-body").classList.toggle("hidden", failed);
  $("visitor-errors-body").classList.toggle("hidden", !failed);
  renderVisitorRecordErrors(failed);
  const list = pagedLists.account[failed ? "errors" : "events"];
  if (!list.data) {
    list.scroller.replaceChildren(
      list.query.error
        ? visitorEmpty(m("ui.failed_to_load_value_value", { v0: list.query.label, v1: list.query.error }), visitorRetry(list))
        : el("div", { class: "visitor-skeleton", role: "status", "aria-label": m("ui.loading") }, el("i", { style: "height:320px" }))
    );
    return;
  }
  const entries = list.data.entries;
  if (!entries.length) {
    list.scroller.replaceChildren(visitorEmpty(m("visitor.no_records"), visitorFiltered() && visitorClearButton()));
    return;
  }
  list.scroller.replaceChildren(
    ...renderVisitorDays(entries, failed ? visitorErrorTable() : visitorEventTable(entries)),
    renderVisitorMore(list)
  );
}

function visitorRetry(list) { return el("button", { type: "button", onclick: () => guard(() => list.load(true)) }, m("ui.retry")); }

function visitorClearButton() {
  return el("button", { type: "button", class: "visitor-clear", onclick: () => openVisitorRecords() }, m("visitor.clear_filters"));
}

function renderVisitorRecordFilters() {
  const { events, errors } = pagedLists.account;
  const counts = events.data?.status_counts;
  const count = (value) => (counts ? " " + int(value) : "");
  const result = visitorFilterValue("result");
  const choose = (name) => (value) => {
    setVisitorFilter(VISITOR_RECORD_FILTERS[name], value);
    if (name === "result" && value !== "true") setVisitorFilter(VISITOR_RECORD_FILTERS.error_type, "");
    refilterPage();
  };
  const select = (name) => {
    const filter = VISITOR_RECORD_FILTERS[name];
    const value = visitorFilterValue(name);
    return el(
      "ui-select",
      {
        searchable: true,
        class: (value ? "active" : "") + (filter.masked ? " mask-blur" : ""),
        "aria-label": filter.label,
        onchange: (event) => choose(name)(event.target.value)
      },
      el("option", { value: "", text: filter.all, selected: !value }),
      filterOptions(true, filter).map((option) =>
        el("option", { value: option.value, text: displayLabel(option.label), selected: option.value === value })
      )
    );
  };
  const actions = [
    visitorRecordKind() === "events" && {
      id: "visitor-record-columns",
      label: m("ui.columns"),
      icon: "columns-3-cog",
      run: () => openRequestEventColumns(true)
    },
    eventExportAction(visitorRecordKind(), true)
  ].filter(Boolean);
  $("visitor-record-filters").replaceChildren(
    segmentedControl(
      m("ui.result"),
      [
        { value: "", label: m("visitor.all_count", { v0: count(counts?.all) }) },
        { value: "false", label: m("visitor.succeeded_count", { v0: count(counts?.normal) }) },
        { value: "true", label: m("visitor.failed_count", { v0: count(counts?.failed) }) }
      ],
      result,
      choose("result")
    ),
    select("model"),
    select("credential"),
    ...(visitorFiltered() ? [visitorClearButton()] : []),
    el(
      "div",
      { class: "visitor-heading-actions" },
      actions.map((action) =>
        el(
          "button",
          {
            type: "button",
            id: action.id,
            class: "labeled-icon-button",
            disabled: action.disabled || (action.icon === "download" && !(errors.data || events.data)),
            onclick: action.run
          },
          actionIcon(action.icon),
          el("span", {}, action.label)
        )
      )
    )
  );
}

function renderVisitorRecordErrors(failed) {
  const target = $("visitor-record-errors");
  const counts = Object.entries(pagedLists.account.errors.data?.error_type_counts || {}).sort((a, b) => b[1] - a[1]);
  const current = visitorFilterValue("error_type");
  target.replaceChildren(
    ...(failed && counts.length
      ? [
          visitorCard(m("ui.error_type"), {
            extra: visitorNote(m("visitor.count")),
            bodyClass: "issues across",
            body: counts.map(([type, count]) => {
              const value = type || EMPTY_FIELD;
              return visitorErrorButton(type, count, {
                pressed: value === current,
                onclick: () => {
                  setVisitorFilter(VISITOR_RECORD_FILTERS.error_type, value === current ? "" : value);
                  refilterPage();
                }
              });
            })
          })
        ]
      : [])
  );
}

function visitorEventTable(entries) {
  const layout = requestEventColumnLayout(true).filter(
    ({ column, visible }) => visible && (!column.hasData || entries.some(column.hasData))
  );
  const columns = layout.map(({ column }) => column);
  const hasCacheWrite = entries.some((entry) => entry.cost.cache_write_tokens > 0);
  const context = (entry) => {
    const measured = entry.accounting_quality === "complete";
    return {
      entry,
      account: true,
      cost: entry.cost,
      measured,
      hasCacheWrite,
      input: requestInputTokens(entry.cost),
      tokens: (value, modalities) => (measured ? requestEventTokens(value, modalities) : "—")
    };
  };
  return {
    columns,
    row: (entry) => {
      const row = context(entry);
      const summary = entry.failed ? failureTag(entry) : [visitorEventTokens(row), DISPLAY_SEPARATOR, latency(entry.latency_ms)].flat();
      return { cells: columns.map((column) => column.cell(row)), summary, amount: visitorEventCost(row) };
    }
  };
}

function visitorErrorTable() {
  const columns = [
    { label: m("ui.time"), width: "104px" },
    { label: m("ui.model"), width: "minmax(150px, 1.3fr)" },
    { label: m("visitor.account"), width: "minmax(130px, 1.2fr)" },
    { label: m("ui.error_type"), width: "minmax(210px, 1.6fr)" },
    { label: m("visitor.duration"), width: "84px", class: "num" }
  ];
  return {
    columns,
    row: (entry) => {
      const error = () => visitorErrorTags(entry);
      const model = el("span", { class: "visitor-ellipsis" }, entry.billing_model || entry.upstream_model || m("ui.unknown_model"));
      return {
        cells: [visitorEventTime({ ...entry, failed: true }), model, visitorEventCredential(entry), error(), latency(entry.latency_ms)],
        summary: error(),
        amount: ""
      };
    }
  };
}

function visitorErrorTags(entry) {
  return el(
    "span",
    { class: "visitor-error-tags" },
    entry.status_code ? visitorTag("bad", "HTTP " + entry.status_code) : null,
    el("span", { class: "visitor-ellipsis" }, entry.error_type || m("ui.uncategorized"))
  );
}

// Day totals come from the analysis, which covers rows not loaded yet but knows no filters.
function visitorDayTotals() {
  const analysis = analysisQueries.account.value;
  if (!analysis || visitorFiltered()) return new Map();
  const series = usageTrendSeries(analysis.trends, true);
  return new Map(series.times.map((time, index) => [time, { requests: series.requests[index], cost: series.total_cost[index] }]));
}

function renderVisitorDays(entries, table) {
  const totals = visitorDayTotals();
  const chargedIn = analysisQueries.account.value?.summary.cost.charged_in;
  const days = [];
  for (const entry of entries) {
    const day = new Date(entry.at).setHours(0, 0, 0, 0);
    if (days.at(-1)?.day !== day) days.push({ day, entries: [] });
    days.at(-1).entries.push(entry);
  }
  const tracks = table.columns.map((column) => column.width);
  // Track minimums, a 14px gap after each, the row's own arrow and its padding.
  const width = tracks.reduce((sum, track) => sum + Number(track.match(/\d+/)[0]) + 14, 16 + 36);
  const template = "--record-columns:" + tracks.join(" ") + ";--record-width:" + width + "px";
  return days.map(({ day, entries }) => {
    const total = totals.get(day);
    return el(
      "section",
      { class: "visitor-card visitor-records" },
      el(
        "div",
        { class: "visitor-head" },
        el("h3", {}, visitorDayName(day)),
        total && el("span", { class: "visitor-day-total" }, m("ui.requests"), el("b", {}, int(total.requests))),
        total && el("span", { class: "visitor-day-total" }, m("ui.cost"), el("b", {}, visitorMoney(total.cost, chargedIn)))
      ),
      el(
        "div",
        { class: "visitor-record-table", style: template, role: "table", "aria-label": visitorDayName(day) },
        el(
          "div",
          { class: "visitor-record head", role: "row" },
          table.columns.map((column) => el("span", { class: column.class === "num" ? "num" : "", role: "columnheader" }, column.label))
        ),
        entries.map((entry) => renderVisitorRecord(entry, table))
      )
    );
  });
}

function visitorDayName(day) {
  const today = new Date().setHours(0, 0, 0, 0);
  const yesterday = new Date(today);
  yesterday.setDate(yesterday.getDate() - 1);
  if (day === today) return m("ui.today");
  if (day === yesterday.getTime()) return m("ui.yesterday");
  return window.billingI18n.date(day, { month: "numeric", day: "numeric", weekday: "short" });
}

function renderVisitorRecord(entry, table) {
  const { cells, summary, amount } = table.row(entry);
  const model = entry.billing_model || entry.upstream_model || m("ui.unknown_model");
  const open = () => openVisitorRequest(entry);
  return el(
    "div",
    {
      class: "visitor-record",
      role: "row",
      // Copy buttons and values with a tooltip keep their own click.
      onclick: (event) => { if (!event.target.closest("button, [tabindex]")) open(); }
    },
    cells.map((cell, index) => el("div", { class: "cell" + (table.columns[index].class === "num" ? " num" : ""), role: "cell" }, cell)),
    el(
      "div",
      { class: "compact", role: "cell" },
      el(
        "span",
        { class: "visitor-record-main" },
        visitorEventTime({ ...entry, failed: entry.failed ?? true }),
        el("b", {}, model),
        el("b", {}, amount)
      ),
      el("span", { class: "visitor-record-sub" }, summary)
    ),
    el(
      "button",
      {
        type: "button",
        class: "visitor-tile visitor-record-open",
        "aria-label": m("visitor.view_request_value", { v0: model }),
        onclick: open
      },
      actionIcon("chevron")
    )
  );
}

function renderVisitorMore(list) {
  const { total, entries } = list.data;
  const { task, error, value } = list.query;
  return el(
    "div",
    { class: "visitor-more" },
    error && notice(m("ui.failed_to_load_more", { v0: error }), "error"),
    value.cursor &&
      el(
        "button",
        { type: "button", disabled: !!task, onclick: () => list.loadMore(true) },
        task ? m("ui.loading_more") : error ? m("ui.retry") : m("visitor.load_more")
      ),
    visitorNote(int(entries.length) + DISPLAY_SLASH + int(total))
  );
}
