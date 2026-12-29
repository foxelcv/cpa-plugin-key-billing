const VISITOR_ACTIVITY_WEEKS = 26;
const VISITOR_SPEED_MODELS = 5;
const VISITOR_METRICS = {
  total_cost: { label: m("ui.cost"), field: "cost_usd", format: visitorMoney },
  total_tokens: { label: m("ui.tokens"), field: "total_tokens", format: (value) => tokens(value) },
  requests: { label: m("ui.requests"), field: "requests", format: (value) => int(value) }
};
// Set by the rows of the usage page for this session; an active value is { value, label }.
const VISITOR_USAGE_FILTERS = {
  model: { id: "usage-model", label: m("ui.model") },
  credential: { id: "usage-credential", label: m("visitor.account") }
};
// The picked bucket's start time, which outlasts a refresh of a rolling range.
let visitorTrendPick = null;
let visitorTrendTable = false;

function visitorMetric() {
  const metric = visitorChoice("metric", "total_cost");
  return Object.hasOwn(VISITOR_METRICS, metric) ? metric : "total_cost";
}

function visitorUsageFilter() {
  const values = Object.entries(VISITOR_USAGE_FILTERS).map(([name, filter]) => [name, filterValue(true, filter).value]);
  return Object.fromEntries(values.filter(([, value]) => value));
}

function visitorUsageView(filter = {}) {
  const queries = Object.keys(filter).length ? visitorFilteredQueries : { analysis: analysisQueries.account, ...visitorQueries };
  return { ...queries, filter };
}

function setVisitorUsageFilter(name, value) {
  filterValues.account.set(VISITOR_USAGE_FILTERS[name].id, value);
  for (const query of Object.values(visitorFilteredQueries)) query.clear();
  if (currentTab === "usage") refilterPage();
}

// The pressed row or chip is replaced, so the focus moves to a remaining chip or the range beside them.
function pickVisitorUsageFilter(name, value) {
  setVisitorUsageFilter(name, value);
  ($("visitor-usage-filters").querySelector("button") || $("time-range-trigger")).focus({ preventScroll: true });
}

function dropExpiredVisitorFilter(error) {
  if (error.payload?.error?.code !== "expired_filter") return false;
  notify(m("visitor.account_filter_expired"), "warning");
  // The unfiltered figures may still offer the expired account.
  analysisQueries.account.clear();
  setVisitorUsageFilter("credential", "");
  return true;
}

function readVisitorUsage(view, reload) { return settleLoads([readAnalysis(true, reload, view), readPreviousAnalysis(view, reload)]); }

// A natural day compares with the same hours a day earlier, a rolling range with the one before it.
function readPreviousAnalysis(view, reload) {
  const { usage, selection } = analysisRequest(true, view);
  const query = view.previous;
  return query.read(
    selection,
    () => {
      const from = Date.parse(usage.from), to = Date.parse(usage.to);
      const shift = ["today", "yesterday"].includes(sharedTimeRanges.account.mode) ? VISITOR_DAY_MS : to - from;
      const range = { from: new Date(from - shift).toISOString(), to: new Date(to - shift).toISOString() };
      return accountAPI("/analysis?" + new URLSearchParams({ ...view.filter, ...range }));
    },
    visitorStale(query, reload)
  );
}

function readVisitorFailures(reload) {
  const { usage, selection } = analysisRequest(true);
  return visitorQueries.failures.read(selection, () => accountAPI("/errors?" + new URLSearchParams({ ...usage, limit: 1 })), reload);
}

function readVisitorActivity({ activity: query, filter }, reload) {
  const today = new Date().setHours(0, 0, 0, 0);
  return query.read(
    JSON.stringify([today, filter]),
    async () => {
      const from = new Date(today);
      from.setDate(from.getDate() - ((from.getDay() + 6) % 7) - (VISITOR_ACTIVITY_WEEKS - 1) * 7);
      const range = { from: from.toISOString(), to: new Date().toISOString() };
      const { trends } = await accountAPI("/analysis?" + new URLSearchParams({ ...filter, ...range }));
      const series = usageTrendSeries(trends, true);
      const totals = new Map(series.times.map((time, index) => [time, series.total_tokens[index]]));
      const days = [];
      for (const day = from; day.getTime() <= today; day.setDate(day.getDate() + 1))
        days.push({ time: day.getTime(), value: totals.get(day.getTime()) || 0 });
      return days;
    },
    visitorStale(query, reload)
  );
}

async function readVisitorSpeeds(view, reload) {
  await readAnalysis(true, false, view);
  const analysis = view.analysis.value;
  if (!analysis) return;
  const query = view.speeds;
  const models = speedModelRows(analysis).slice(0, VISITOR_SPEED_MODELS);
  const selection = JSON.stringify([view.analysis.key, models.map((row) => row.key)]);
  await query.read(
    selection,
    async () => {
      const rows = [];
      // The endpoint answers for one model, so the reads take turns until the selection changes.
      for (const { key } of models) {
        if (query.key !== selection) throw new StaleRequestError();
        const params = new URLSearchParams({ ...analysis.usage_query, model: key });
        const speed = await accountAPI("/analysis/speed?" + params);
        if (speed.summary?.samples) rows.push({ model: key, ...speed });
      }
      return rows;
    },
    visitorStale(query, reload)
  );
}

function visitorTrendPoints(analysis) {
  const { from, to } = analysis.usage_query;
  const daily = Date.parse(to) - Date.parse(from) > 2 * VISITOR_DAY_MS;
  const series = usageTrendSeries(analysis.trends, daily);
  const labels = trendLabels(series.times, daily);
  const metric = visitorMetric();
  const points = series.times.map((time, index) => ({
    time,
    value: series[metric][index],
    title: labels[index],
    short: labels[index].split(" ").at(-1),
    total_cost: series.total_cost[index],
    total_tokens: series.total_tokens[index],
    requests: series.requests[index]
  }));
  return { daily, points };
}

function renderVisitorSummary() {
  const target = $("visitor-summary");
  const { account: query } = analysisQueries;
  if (visitorPending(target, [query], [110, 300])) return;
  if (!query.value.summary.requests) return target.replaceChildren(visitorEmpty(m("ui.no_billing_records_yet")));
  const view = visitorUsageView();
  target.replaceChildren(
    renderVisitorKpis(view, renderVisitorSummary),
    renderVisitorTrend(view, { redraw: renderVisitorSummary }),
    el("div", { class: "visitor-columns" }, renderVisitorRanking(5), renderVisitorErrorTypes(5))
  );
}

function renderVisitorUsage() {
  const target = $("visitor-usage");
  const view = visitorUsageView(visitorUsageFilter());
  const { value } = view.analysis;
  if (visitorPending(target, [view.analysis], [110, 300, 260])) return;
  if (!value.summary.requests) {
    const filtered = Object.keys(view.filter).length > 0;
    return target.replaceChildren(visitorEmpty(filtered ? m("visitor.no_records") : m("ui.no_billing_records_yet")));
  }
  target.replaceChildren(
    renderVisitorKpis(view, renderVisitorUsage),
    renderVisitorTrend(view, { redraw: renderVisitorUsage, detailed: true }),
    el("div", { class: "visitor-columns" }, renderVisitorDistribution(view), renderVisitorTokens(view)),
    el("div", { class: "visitor-columns" }, renderVisitorActivity(view), renderVisitorSpeeds(view))
  );
}

function renderVisitorUsageFilters() {
  const active = Object.entries(VISITOR_USAGE_FILTERS).filter(([, filter]) => filterActive(true, filter));
  $("visitor-usage-filters").replaceChildren(
    ...active.map(([name, filter]) => {
      const { label } = filterValue(true, filter);
      return el(
        "span",
        { class: "filter-chip" },
        el(
          "span",
          { class: "filter-chip-body" },
          el("span", { class: "filter-chip-label" }, filter.label),
          el("span", { class: "filter-chip-value" }, name === "credential" ? maskedLabelText(label) : label)
        ),
        el(
          "button",
          {
            type: "button",
            class: "icon-action filter-chip-remove",
            "aria-label": m("ui.remove_filter_value", { v0: filter.label }),
            onclick: () => pickVisitorUsageFilter(name, "")
          },
          actionIcon("x")
        )
      );
    })
  );
}

function visitorChange(current, previous) {
  if (!previous) return "—";
  const change = (current / previous - 1) * 100;
  return (change < 0 ? "−" : "+") + Math.abs(change).toFixed(Math.abs(change) < 10 ? 1 : 0) + "%";
}

function renderVisitorKpis(view, redraw) {
  const { summary } = view.analysis.value;
  const previous = view.previous.value?.summary;
  const selected = visitorMetric();
  const totals = (usage) => ({ ...usage, total_cost: usage.cost.total_usd });
  const now = totals(summary), before = previous && totals(previous);
  const kpi = (label, value, caption, attrs) =>
    el(
      "button",
      { type: "button", ...attrs, class: "visitor-tile visitor-card visitor-kpi" },
      el("span", { class: "visitor-label" }, label, attrs["aria-pressed"] ? null : actionIcon("chevron")),
      el("b", {}, value),
      el("span", { class: "visitor-caption" }, caption)
    );
  return el(
    "div",
    { class: "visitor-kpis", role: "group", "aria-label": m("ui.trend_metric") },
    Object.entries(VISITOR_METRICS).map(([metric, { label, format }]) =>
      kpi(
        label,
        format(now[metric], summary.cost.charged_in),
        m("visitor.change_value", { v0: before ? visitorChange(now[metric], before[metric]) : "—" }),
        {
          "aria-pressed": String(metric === selected),
          onclick: () => {
            setVisitorChoice("metric", metric);
            redraw();
            document.querySelector(".page-view:not(.hidden) .visitor-kpi[aria-pressed=true]")?.focus({ preventScroll: true });
          }
        }
      )
    ),
    kpi(m("ui.failed"), int(summary.failed), m("visitor.success_rate_value", { v0: Number(summary.success_rate || 0).toFixed(1) + "%" }), {
      onclick: () => openVisitorRecords({ ...view.filter, result: "true" })
    })
  );
}

// Without a redraw the bars show their values but cannot be picked.
function renderVisitorTrend({ analysis: { value: analysis }, filter, note }, { redraw, detailed = false }) {
  const chargedIn = analysis.summary.cost.charged_in;
  const { label, format } = VISITOR_METRICS[visitorMetric()];
  const { daily, points } = visitorTrendPoints(analysis);
  const show = (value) => format(value, chargedIn);
  const title = m("ui.value_trend", { v0: label });
  if (!points.some((point) => point.requests)) return visitorEmpty(m("ui.no_trend_data_in_this_time_range"));
  const selected = redraw ? points.findIndex((point) => point.time === visitorTrendPick) : -1;
  const picked = points[selected];
  const average = points.reduce((sum, point) => sum + point.value, 0) / points.length;
  const pick = (index, focus) => {
    visitorTrendPick = points[index]?.time ?? null;
    redraw();
    if (focus) document.querySelector(".page-view:not(.hidden) .visitor-trend .visitor-chart")?.focus({ preventScroll: true });
  };
  const records = (first, last) => ({
    mode: "custom",
    unit: daily ? "day" : "hour",
    from: new Date(points[first].time).toISOString(),
    to: new Date(points[last + 1]?.time ?? Math.min(Date.now(), Date.parse(analysis.usage_query.to))).toISOString()
  });
  return visitorCard([title, note && visitorNote(note)], {
    className: "visitor-trend",
    extra: el(
      "div",
      { class: "visitor-legend" },
      el("span", {}, daily ? m("ui.by_day") : m("ui.by_hour")),
      points.length > 3 && el("span", {}, el("i", { class: "average" }), m("ui.average_value", { v0: show(average) }))
    ),
    body: [
      visitorBars(points, {
        label: title,
        format: show,
        average: true,
        selected,
        onSelect: redraw && pick,
        onRange: (first, last) => {
          visitorTrendPick = null;
          guard(() => applyTimeRange(records(first, last)));
        }
      }),
      picked &&
        el(
          "div",
          { class: "visitor-cell visitor-pick", "aria-live": "polite" },
          el("b", {}, picked.title),
          Object.entries(VISITOR_METRICS).map(([metric, item]) =>
            el("span", {}, el("span", {}, item.label), el("b", {}, item.format(picked[metric], chargedIn)))
          ),
          el(
            "button",
            {
              type: "button",
              class: "link",
              onclick: () => {
                visitorTrendPick = null;
                openVisitorRecords({ ...filter, range: records(selected, selected) });
              }
            },
            m("visitor.view_records")
          )
        ),
      detailed && renderVisitorTrendTable(points, daily, chargedIn)
    ]
  });
}

function renderVisitorTrendTable(points, daily, chargedIn) {
  return el(
    "details",
    { class: "visitor-details", open: visitorTrendTable ? "" : null, ontoggle: (event) => { visitorTrendTable = event.target.open; } },
    el("summary", {}, m("visitor.data_table")),
    el(
      "div",
      { class: "visitor-table-scroll" },
      visitorTable(
        [daily ? m("visitor.date") : m("ui.time"), ...Object.values(VISITOR_METRICS).map((metric) => metric.label)],
        [...points].reverse()
          .map((point) => [point.title, ...Object.entries(VISITOR_METRICS).map(([metric, { format }]) => format(point[metric], chargedIn))])
      )
    )
  );
}

// The first column names the row; the others are numbers.
function visitorTable(headers, rows, className = "") {
  const cells = (tag, values) =>
    values.map((value, index) => el(tag, { class: index ? "num" : "", scope: tag === "th" ? "col" : null }, value));
  return el(
    "table",
    { class: "visitor-table " + className },
    el("thead", {}, el("tr", {}, cells("th", headers))),
    el("tbody", {}, rows.map((row) => el("tr", {}, cells("td", row))))
  );
}

// action(value, label) returns the button properties of a row that names a filter; the other rows are plain text.
function visitorRankingRows(analysis, dimension, action, limit = Infinity) {
  const { field, format } = VISITOR_METRICS[visitorMetric()];
  const rows = [...analysis.usage_distribution[dimension]].sort((a, b) => b[field] - a[field]);
  const total = rows.reduce((sum, row) => sum + row[field], 0);
  const peak = rows[0]?.[field] || 1;
  // Accounts whose masked names are the same are told apart as in the record filters.
  const named = rows.filter((row) => dimension === "credentials" && row.key && row.filter);
  const names = new Map(
    disambiguateCredentialOptions(named.map((row) => ({ value: row.filter, label: row.label || row.key }))).map((option) => [
      option.value,
      option.label
    ])
  );
  return rows.slice(0, limit).map((row) => {
    const byModel = dimension === "models";
    const label = byModel ? row.key : names.get(row.filter) || row.label || row.key;
    const filter = byModel ? row.key : row.key && row.filter;
    return visitorBarRow({
      name: !row.key ? m(byModel ? "ui.unknown_model" : "ui.unknown_credential") : byModel ? label : maskedLabelText(label),
      value: format(row[field], row.charged_in),
      share: visitorShare(row[field], total),
      width: (row[field] * 100) / peak,
      ...(filter && action(filter, label))
    });
  });
}

function visitorBarRow({ name, value, share, width, pressed, onclick }) {
  return el(
    onclick ? "button" : "div",
    {
      type: onclick ? "button" : null,
      class: "visitor-tile visitor-bar-row",
      "aria-pressed": pressed == null ? null : String(pressed),
      onclick
    },
    el("span", { class: "visitor-bar-name" }, name),
    el("b", {}, value),
    el("span", { class: "visitor-bar-share" }, share),
    el("span", { class: "visitor-track" }, el("i", { style: "width:" + Math.max(0.5, width) + "%" }))
  );
}

function renderVisitorRanking(limit) {
  const action = (model) => ({ onclick: () => openVisitorRecords({ model }) });
  const rows = visitorRankingRows(analysisQueries.account.value, "models", action, limit);
  return visitorCard(m("visitor.model_ranking"), {
    extra: visitorNote(VISITOR_METRICS[visitorMetric()].label),
    bodyClass: "rows",
    body: rows.length ? rows : visitorNote(m("ui.no_data"))
  });
}

function renderVisitorDistribution(view) {
  const labels = { models: m("ui.model"), credentials: m("visitor.account") };
  const dimension = labels[visitorChoice("dimension", "models")] ? visitorChoice("dimension", "models") : "models";
  const name = dimension === "models" ? "model" : "credential";
  const rows = visitorRankingRows(view.analysis.value, dimension, (value, label) => {
    const pressed = value === view.filter[name];
    return { pressed, onclick: () => pickVisitorUsageFilter(name, pressed ? "" : { value, label }) };
  });
  const card = visitorCard(m("visitor.value_distribution", { v0: VISITOR_METRICS[visitorMetric()].label }), {
    extra: segmentedControl(
      m("ui.distribution_dimension"),
      Object.entries(labels).map(([value, label]) => ({ value, label })),
      dimension,
      (value) => {
        setVisitorChoice("dimension", value);
        card.replaceWith(renderVisitorDistribution(view));
      }
    ),
    bodyClass: "rows",
    body: rows.length ? rows : visitorNote(m("ui.no_data"))
  });
  return card;
}

function visitorErrorCounts() {
  const counts = visitorQueries.failures.value?.error_type_counts || {};
  return Object.entries(counts).sort((a, b) => b[1] - a[1] || a[0].localeCompare(b[0]));
}

function visitorErrorButton(type, count, { pressed, onclick }) {
  return el(
    "button",
    { type: "button", class: "visitor-tile visitor-cell visitor-issue", "aria-pressed": pressed == null ? null : String(pressed), onclick },
    actionIcon("triangle-alert"),
    el("span", { class: "visitor-issue-name" }, type || m("ui.uncategorized")),
    el("b", {}, int(count))
  );
}

function renderVisitorErrorTypes(limit) {
  const query = visitorQueries.failures;
  const counts = visitorErrorCounts().slice(0, limit);
  return visitorCard(m("ui.error_type"), {
    extra: visitorNote(m("visitor.count")),
    bodyClass: "issues",
    body: counts.length
      ? counts.map(([type, count]) =>
          visitorErrorButton(type, count, { onclick: () => openVisitorRecords({ result: "true", error_type: type || EMPTY_FIELD }) })
        )
      : el(
          "div",
          { class: "visitor-cell visitor-none" },
          query.value ? m("visitor.no_errors") : query.error ? m("ui.failed_to_load_data") : m("ui.loading")
        )
  });
}

function renderVisitorTokens(view) {
  const { summary } = view.analysis.value;
  const { cost } = summary;
  const uncached = Math.max(0, summary.input_tokens - summary.cache_read_tokens - summary.cache_write_tokens);
  const rows = [
    [m("ui.uncached_input"), uncached, cost.input_usd],
    [m("ui.cache_read"), summary.cache_read_tokens, cost.cache_read_usd],
    [m("ui.cache_write"), summary.cache_write_tokens, cost.cache_write_usd],
    [m("ui.output"), summary.output_tokens, cost.output_usd]
  ];
  return visitorCard(m("visitor.token_breakdown"), {
    extra: visitorNote([m("ui.cache_rate"), " ", Number(summary.cache_rate || 0).toFixed(1) + "%"]),
    bodyClass: "flush",
    body: visitorTable(
      [m("ui.type"), m("ui.tokens"), m("visitor.share"), m("ui.cost"), m("visitor.share")],
      rows.map(([label, count, amount]) => [
        label,
        el("b", {}, tokens(count)),
        visitorShare(count, summary.total_tokens),
        el("b", {}, visitorMoney(amount, cost.charged_in)),
        visitorShare(amount, cost.total_usd)
      ]),
      "fill"
    )
  });
}

function renderVisitorActivity(view) {
  const query = view.activity;
  const mode = visitorChoice("activity", "day");
  const card = visitorCard(
    [
      m("visitor.token_activity"),
      visitorNote([view.note, view.note && DISPLAY_SEPARATOR, m("visitor.weeks", { count: VISITOR_ACTIVITY_WEEKS })])
    ],
    {
      extra: segmentedControl(
        m("visitor.activity_unit"),
        [
          ["day", m("visitor.daily")],
          ["week", m("visitor.weekly")],
          ["total", m("visitor.cumulative")]
        ].map(([value, label]) => ({ value, label })),
        mode,
        (value) => {
          setVisitorChoice("activity", value);
          card.replaceWith(renderVisitorActivity(view));
        }
      ),
      body: query.value
        ? [
            visitorHeatmap(query.value, { label: m("visitor.token_activity"), mode, format: (value) => tokens(value) }),
            renderVisitorPeaks(query.value)
          ]
        : el("div", { class: "visitor-cell visitor-none" }, query.error ? m("ui.failed_to_load_data") : m("ui.loading"))
    }
  );
  return card;
}

function renderVisitorPeaks(days) {
  const recent = days.slice(-30);
  const peak = recent.reduce((top, day) => (day.value > top.value ? day : top));
  const date = new Intl.DateTimeFormat(locale(), { month: "numeric", day: "numeric" });
  return el(
    "div",
    { class: "visitor-triple" },
    visitorCell(m("visitor.peak_day"), peak.value ? date.format(new Date(peak.time)) : "—"),
    visitorCell(m("visitor.peak_usage"), tokens(peak.value)),
    visitorCell(m("visitor.average_30_days"), tokens(Math.round(recent.reduce((sum, day) => sum + day.value, 0) / recent.length)))
  );
}

function renderVisitorSpeeds(view) {
  const query = view.speeds;
  const rows = query.value || [];
  const chosen = visitorChoice("speed-model", "");
  const peak = Math.max(1, ...rows.map((row) => row.summary.p90));
  const place = (value) => (value * 100) / peak;
  const card = visitorCard(m("visitor.output_speed"), {
    extra: visitorNote([m("ui.median_tps"), " · P10–P90"]),
    bodyClass: rows.length ? "rows" : "",
    body: rows.length
      ? rows.flatMap((row) => {
          const { summary, model } = row;
          const open = model === chosen;
          return [
            el(
              "button",
              {
                type: "button",
                class: "visitor-tile visitor-bar-row",
                "aria-expanded": String(open),
                onclick: () => {
                  setVisitorChoice("speed-model", open ? "" : model);
                  card.replaceWith(renderVisitorSpeeds(view));
                }
              },
              el("span", { class: "visitor-bar-name" }, model),
              el("b", {}, summary.p50.toFixed(1)),
              el("span", { class: "visitor-bar-share" }, summary.p10.toFixed(0) + "–" + summary.p90.toFixed(0)),
              el(
                "span",
                { class: "visitor-track range" },
                el("i", { style: `left:${place(summary.p10)}%;width:${place(summary.p90 - summary.p10)}%` }),
                el("u", { style: `left:${place(summary.p50)}%` })
              )
            ),
            open && renderVisitorSpeedTrend(row)
          ];
        })
      : el(
          "div",
          { class: "visitor-cell visitor-none" },
          query.value ? m("ui.no_data") : query.error ? m("ui.failed_to_load_data") : m("ui.loading")
        )
  });
  return card;
}

function renderVisitorSpeedTrend({ model, trend }) {
  const labels = trendLabels(trend.map((point) => point.time), isDailyTrend(trend));
  const points = trend.map((point, index) => ({ ...point, title: labels[index], short: labels[index].split(" ").at(-1) }));
  return el(
    "div",
    { class: "visitor-cell" },
    visitorSpeedChart(points, { label: m("ui.value_trend", { v0: model }), format: (value) => value.toFixed(0), lines: speedLines })
  );
}
