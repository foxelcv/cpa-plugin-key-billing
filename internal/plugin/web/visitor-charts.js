const chartDraws = new WeakMap();
const chartObserver = new ResizeObserver((entries) => { for (const { target } of entries) chartDraws.get(target)?.(); });

function svgNode(tag, attrs, children = []) {
  const node = document.createElementNS("http://www.w3.org/2000/svg", tag);
  for (const [name, value] of Object.entries(attrs)) if (value != null) node.setAttribute(name, value);
  node.append(...children.filter(Boolean));
  return node;
}

function chartText(x, y, text, anchor = "middle") { return svgNode("text", { x, y, "text-anchor": anchor }, [String(text)]); }

// draw(width) returns the SVG and runs again whenever the host's width changes.
function visitorChart(attrs, draw) {
  const host = el("div", { ...attrs, class: "visitor-chart " + (attrs.class || "") });
  const tip = el("div", { class: "visitor-chart-tip", "aria-hidden": "true" });
  chartDraws.set(host, () => { if (host.clientWidth) host.replaceChildren(draw(host.clientWidth), tip); });
  chartObserver.observe(host);
  const showTip = (event, content) => {
    tip.classList.toggle("visible", !!content);
    if (!content) return;
    tip.replaceChildren(...content);
    const box = host.getBoundingClientRect();
    const left = event.clientX - box.left - tip.offsetWidth / 2;
    tip.style.left = Math.max(0, Math.min(left, box.width - tip.offsetWidth)) + "px";
    tip.style.top = event.clientY - box.top - tip.offsetHeight - 14 + "px";
  };
  host.addEventListener("pointerleave", () => showTip());
  return { host, showTip };
}

function chartCeiling(value) {
  const scale = 10 ** Math.floor(Math.log10(value || 1));
  return [1, 2, 2.5, 5, 10].find((step) => value <= step * scale) * scale;
}

function chartAxis(ticks, { width, left, y, format }) {
  return ticks.flatMap((tick) => [
    svgNode("line", { class: "grid", x1: left, x2: width, y1: y(tick), y2: y(tick) }),
    chartText(left - 8, y(tick) + 4, format(tick), "end")
  ]);
}

function chartTimeLabels(points, { width, left, step, baseline }) {
  const every = Math.max(1, Math.ceil(points.length / Math.max(2, Math.floor((width - left) / 72))));
  return points.map((point, index) => {
    if ((points.length - 1 - index) % every) return null;
    return chartText(Math.max(left + 14, Math.min(width - 18, left + (index + 0.5) * step)), baseline, point.short);
  });
}

function chartBar(x, width, top, bottom, className) {
  const radius = Math.min(4, width / 2, bottom - top);
  const path = `M${x},${bottom}V${top + radius}q0,${-radius} ${radius},${-radius}h${width - 2 * radius}q${radius},0 ${radius},${radius}V${bottom}z`;
  return svgNode("path", { class: className, d: path });
}

// points: { value, title, short }. onSelect(index) follows a click or the arrow keys, onRange(first, last) a drag.
function visitorBars(points, { label, format, maximum, average = false, height = 226, selected = -1, detail, onSelect, onRange }) {
  const top = 12, bottom = 26;
  let left = 0, step = 1, dragged = null, range = null;
  const { host, showTip } = visitorChart({ role: "img", tabindex: onSelect ? "0" : null, "aria-label": label }, (width) => {
    const ceiling = maximum || chartCeiling(Math.max(...points.map((point) => point.value)));
    left = Math.max(...[ceiling, ceiling / 2].map((tick) => String(format(tick)).length)) * 7 + 10;
    step = (width - left) / points.length;
    const bar = Math.min(26, Math.max(1, step - Math.min(4, step * 0.3)));
    const baseline = height - bottom;
    const y = (value) => top + (baseline - top) * (1 - value / ceiling);
    const mean = points.reduce((sum, point) => sum + point.value, 0) / points.length;
    range = svgNode("rect", { class: "range", y: top, height: baseline - top, width: 0 });
    return svgNode("svg", { viewBox: `0 0 ${width} ${height}`, height }, [
      ...chartAxis([0, ceiling / 2, ceiling], { width, left, y, format }),
      ...points.map((point, index) =>
        point.value > 0
          ? chartBar(
              left + index * step + (step - bar) / 2,
              bar,
              Math.min(y(point.value), baseline - 2),
              baseline,
              index === selected ? "bar selected" : "bar"
            )
          : null
      ),
      ...chartTimeLabels(points, { width, left, step, baseline: height - 6 }),
      average && points.length > 3 ? svgNode("line", { class: "average", x1: left, x2: width, y1: y(mean), y2: y(mean) }) : null,
      range
    ]);
  });
  const indexAt = (event) =>
    Math.max(0, Math.min(points.length - 1, Math.floor((event.clientX - host.getBoundingClientRect().left - left) / step)));
  host.addEventListener("pointermove", (event) => {
    const index = indexAt(event), point = points[index];
    showTip(
      event,
      [el("b", {}, point.title), el("span", {}, format(point.value)), detail && el("span", {}, detail(point))].filter(Boolean)
    );
    if (dragged === null || index === dragged) return;
    const first = Math.min(index, dragged);
    range.setAttribute("x", left + first * step);
    range.setAttribute("width", (Math.abs(index - dragged) + 1) * step);
  });
  if (!onSelect) return host;
  host.classList.add("selectable");
  // Touch drags scroll the page, so only a mouse or pen marks a range.
  host.addEventListener("pointerdown", (event) => {
    if (!onRange || event.button !== 0 || event.pointerType === "touch") return;
    dragged = indexAt(event);
    host.setPointerCapture(event.pointerId);
  });
  host.addEventListener("pointercancel", () => { dragged = null; });
  host.addEventListener("click", (event) => {
    const index = indexAt(event), from = dragged;
    dragged = null;
    if (from !== null && from !== index) onRange(Math.min(from, index), Math.max(from, index));
    else onSelect(index === selected ? -1 : index);
  });
  host.addEventListener("keydown", (event) => {
    const move = { ArrowLeft: -1, ArrowRight: 1 }[event.key];
    if (!move) return;
    event.preventDefault();
    onSelect(selected < 0 ? points.length - 1 : Math.max(0, Math.min(points.length - 1, selected + move)), true);
  });
  return host;
}

// days: { time, value }, one entry a local day from a Monday on. mode groups them by day, week or running total.
function visitorHeatmap(days, { label, mode, format }) {
  const weeks = Math.ceil(days.length / 7);
  const date = new Intl.DateTimeFormat(locale(), { month: "numeric", day: "numeric" });
  const month = new Intl.DateTimeFormat(locale(), { month: "short" });
  let hits = [];
  const { host, showTip } = visitorChart({ class: "heatmap", role: "img", "aria-label": label }, (width) => {
    const cell = Math.max(12, Math.min(26, width / weeks));
    const maximum = Math.max(1, ...days.map((day) => day.value));
    const marks = [];
    hits = [];
    const mark = (item, attrs) => {
      hits.push(item);
      marks.push(svgNode("rect", { "data-index": hits.length - 1, width: cell - 3, ...attrs }));
    };
    if (mode === "day")
      days.forEach((day, index) => {
        const level = day.value ? Math.min(4, 1 + Math.floor(Math.sqrt(day.value / maximum) * 3.99)) : 0;
        mark(day, { class: "level-" + level, x: Math.floor(index / 7) * cell, y: (index % 7) * cell, height: cell - 3, rx: 3 });
      });
    else {
      let total = 0;
      const sums = Array.from({ length: weeks }, (_, week) => {
        const value = days.slice(week * 7, week * 7 + 7).reduce((sum, day) => sum + day.value, 0);
        total += value;
        return { time: days[week * 7].time, value: mode === "total" ? total : value };
      });
      const peak = Math.max(1, ...sums.map((sum) => sum.value));
      sums.forEach((sum, week) => {
        const height = Math.max(1, (sum.value / peak) * (cell * 7 - 6));
        mark(sum, { class: "bar", x: week * cell, y: cell * 7 - 3 - height, height, rx: 2.5 });
      });
    }
    const labels = [];
    for (let week = 0, previous = -1; week < weeks; week++) {
      const time = days[week * 7].time;
      const current = new Date(time).getMonth();
      if (current === previous) continue;
      previous = current;
      if (labels.length && week - labels.at(-1).week < 3) labels.pop();
      labels.push({ week, node: chartText(week * cell, cell * 7 + 18, month.format(new Date(time)), "start") });
    }
    // Without the last column's gap a rounded-up host width leaves nothing to scroll.
    const size = { width: cell * weeks - 3, height: cell * 7 + 24 };
    const scroller = el("div", { class: "heatmap-scroll" }, svgNode("svg", size, [...marks, ...labels.map((item) => item.node)]));
    // Narrow screens open on the latest weeks.
    requestAnimationFrame(() => { scroller.scrollLeft = scroller.scrollWidth; });
    return scroller;
  });
  host.addEventListener("pointermove", (event) => {
    const item = hits[event.target.dataset?.index];
    showTip(event, item && [el("b", {}, date.format(new Date(item.time))), el("span", {}, format(item.value))]);
  });
  return host;
}

// points: { samples, p10, p25, p50, p75, p90, title, short }. A stem spans P10–P90, a box P25–P75 and the dot the median.
function visitorSpeedChart(points, { label, format, lines }) {
  const height = 190, top = 12, bottom = 26;
  let left = 0, step = 1;
  const { host, showTip } = visitorChart({ role: "img", "aria-label": label }, (width) => {
    const ceiling = chartCeiling(Math.max(...points.map((point) => point.p90 || 0)));
    left = String(format(ceiling)).length * 7 + 10;
    step = (width - left) / points.length;
    const baseline = height - bottom;
    const y = (value) => top + (baseline - top) * (1 - value / ceiling);
    const box = Math.min(14, Math.max(2, step * 0.5));
    return svgNode("svg", { viewBox: `0 0 ${width} ${height}`, height }, [
      ...chartAxis([0, ceiling / 2, ceiling], { width, left, y, format }),
      ...points.flatMap((point, index) => {
        if (!point.samples) return [];
        const x = left + (index + 0.5) * step;
        return [
          svgNode("line", { class: "stem", x1: x, x2: x, y1: y(point.p90), y2: y(point.p10) }),
          svgNode("rect", {
            class: "box",
            x: x - box / 2,
            y: y(point.p75),
            width: box,
            height: Math.max(2, y(point.p25) - y(point.p75)),
            rx: Math.min(3, box / 2)
          }),
          svgNode("circle", { class: "median", cx: x, cy: y(point.p50), r: Math.min(3.5, Math.max(1.5, step / 3)) })
        ];
      }),
      ...chartTimeLabels(points, { width, left, step, baseline: height - 6 })
    ]);
  });
  host.addEventListener("pointermove", (event) => {
    const index = Math.floor((event.clientX - host.getBoundingClientRect().left - left) / step);
    const point = points[index];
    showTip(event, point?.samples && [el("b", {}, point.title), ...lines(point).map((line) => el("span", {}, line))]);
  });
  return host;
}
