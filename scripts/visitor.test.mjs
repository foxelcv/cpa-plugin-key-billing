import assert from "node:assert/strict";
import fs from "node:fs";
import test from "node:test";
import vm from "node:vm";
import { parse } from "@babel/parser";

// The key holder's pages against the visitor responses. The real page scripts run in a context whose elements are plain
// { tag, attrs, children } trees, and whose API calls are recorded and answered from a table.
const root = new URL("../internal/plugin/web/", import.meta.url);
const read = (name) => fs.readFileSync(new URL(name, root), "utf8");
const catalogs = { en: JSON.parse(read("locales/en.json")), "zh-CN": JSON.parse(read("locales/zh-CN.json")) };
const scripts = [...read("ui.html").matchAll(/\/\*([a-z0-9-]+\.js)\*\//g)].map((match) => match[1])
  .filter((name) => !["i18n.js", "standalone.js", "theme.js"].includes(name))
  .map((name) => { const source = read(name); return { source, body: parse(source).program.body }; });
const plain = (value) => JSON.parse(JSON.stringify(value)); // objects made inside the vm context differ in prototype

const HOUR = 3600000, WEEK = 604800;
const ID = "a".repeat(64), OTHER_ID = "b".repeat(64);
const soon = (hours) => new Date(Date.now() + hours * HOUR).toISOString();
const none = { tokens: 0, cost_usd: 0, charged_in: "" };
const usage = { requests: 0, failed: 0, input_tokens: 0, cache_read_tokens: 0, output_tokens: 0, cost_usd: 0, charged_in: "" };
const weekly = (remaining_percent, extra) => ({
  label: "Weekly limit", label_message: { message_key: "backend.weekly_limit" }, remaining_percent,
  reset_at: soon(72), window_seconds: WEEK, meter: {}, usage: none, usage_query: { from: soon(-96), to: soon(0), account_id: ID }, ...extra
});
const visitorAccount = (extra = {}, quota = {}) => ({
  account_id: ID, name: "codex-de***v@example.com.json", title: "de***v@example.com", category: "codex", disabled: false, unavailable: false,
  in_flight: 0, quota_supported: true, revision: "r1", usage, quota: { fetched_at: soon(-1), plan: "Pro", quota: [weekly(40)], ...quota }, ...extra
});
const unbound = { unlimited: true, blocked: false, shared_quota: false, windows: [] };
const bound = {
  name: "Team", unlimited: false, blocked: false, shared_quota: false,
  windows: [{
    id: "w", name: "Budget", period_seconds: WEEK, started: true, end_at: soon(24),
    dimensions: [{ metric: "requests", limit: 100, used: 30, remaining: 70, used_percent: 30 }]
  }]
};
const routing = (extra) => ({ models: [], denied_models: [], credentials_restricted: false, credentials: [], warnings: [], ...extra });

function page(role = "account", answers = {}) {
  const calls = [], nodes = new Map();
  const node = () => ({
    children: [], dataset: {}, style: {}, open: false, classList: { toggle() {}, add() {}, remove() {}, contains: () => true },
    replaceChildren(...children) { this.children = children; }, append(...children) { this.children.push(...children); },
    querySelector(tag) { return find(this.children, (item) => item.tag === tag)[0] || null; }, querySelectorAll: () => [], addEventListener() {}, setAttribute() {}, contains: () => false,
    showModal() { this.open = true; }, close() { this.open = false; }, focus() { document.activeElement = this; }
  });
  const document = {
    body: node(), documentElement: { ...node(), lang: "" }, activeElement: null, createElement: node, createDocumentFragment: node,
    createTextNode: (value) => ({ value }), createTreeWalker: () => ({ currentNode: node(), nextNode: () => false }),
    getElementById: (id) => nodes.get(id) || nodes.set(id, node()).get(id), querySelector: node, querySelectorAll: () => [], addEventListener() {}
  };
  const window = { addEventListener() {}, dispatchEvent() {}, matchMedia: () => ({ matches: false, addEventListener() {} }) };
  window.parent = window;
  const context = vm.createContext({
    window, document, URL, URLSearchParams, console, crypto, location: { search: "", hash: "" }, history: { replaceState() {} },
    NodeFilter: {}, HTMLElement: class {}, CustomEvent: class {}, MutationObserver: class { observe() {} }, ResizeObserver: class { observe() {} },
    matchMedia: window.matchMedia, setTimeout, clearTimeout, structuredClone, BILLING_MESSAGES: catalogs,
    localStorage: { getItem: () => null, setItem() {} }, sessionStorage: { getItem: () => null, setItem() {} },
    record(base, method, path) {
      calls.push(base + " " + method + " " + path);
      const answer = Object.entries(answers).find(([prefix]) => path.startsWith(prefix));
      if (typeof answer?.[1] === "function") return Promise.resolve(path).then(answer[1]);
      return Promise.resolve(answer ? answer[1] : {});
    },
    element: (tag, attrs, ...children) => ({ tag, attrs: attrs || {}, children: children.flat(Infinity), focus() { document.activeElement = this; } })
  });
  vm.runInContext(read("i18n.js"), context);
  const run = (code) => vm.runInContext(code, context);
  const top = (kinds) => scripts.flatMap(({ source, body }) => body.filter(({ type }) => kinds.includes(type)).map(({ start, end }) => source.slice(start, end)));
  run(top(["FunctionDeclaration"]).join("\n"));
  run("el = element; actionIcon = authProviderIcon = providerIcon = (name) => element('icon', { name });");
  for (const code of top(["VariableDeclaration", "ClassDeclaration"])) run(code);
  run(`
    api = (method, path) => record("host", method, path.replace(ACCOUNT_BASE, "visitor:").replace(PLUGIN_BASE, "admin:"));
    paintPage = renderPage;
    renderPage = renderToolbar = updateRefreshControls = closeHoverTooltip = refreshHoverTooltip = notify = () => {};
    guard = async (operation) => { try { await operation(); } catch (error) { if (!(error instanceof StaleRequestError)) throw error; } };
    restoreDisplaySettings("admin");
    restoreDisplaySettings("account");
    currentRole = ${JSON.stringify(role)};
  `);
  const set = (name, value) => { context.input = structuredClone(value); run(name + " = input"); };
  set("resources.account.profile.value", { tracked: true, identity: {}, can_reset_auth_quota: true });
  return {
    run, set, calls,
    target: (id) => document.getElementById(id),
    focused: () => document.activeElement,
    call: (name, ...args) => { context.args = args; return run(name + "(...args)"); }
  };
}

const isNode = (value) => value && typeof value === "object" && "children" in value;
function text(value) {
  if (value === null || value === undefined || value === false) return "";
  if (Array.isArray(value)) return value.map(text).filter(Boolean).join(" ");
  if (!isNode(value)) return String(value);
  return [value.attrs?.text === undefined ? "" : text(value.attrs.text), text(value.children)].filter(Boolean).join(" ");
}
function find(value, match) {
  if (Array.isArray(value)) return value.flatMap((item) => find(item, match));
  return isNode(value) ? [...(match(value) ? [value] : []), ...find(value.children, match)] : [];
}
const withClass = (value, name) => find(value, ({ attrs }) => String(attrs?.class || "").split(" ").includes(name));

// Requests of the last three hours that every /analysis answer is counted from, so filtered figures add up.
const TOKENS = { plus: "1".repeat(64), relay: "2".repeat(64) };
const REQUESTS = [
  { model: "gpt-a", credential: "plus", tokens: 100, cost: 1, age: 1 }, { model: "gpt-a", credential: "relay", tokens: 40, cost: 4, age: 2 },
  { model: "gpt-b", credential: "plus", tokens: 7, cost: 0.5, age: 2 }, { model: "", credential: "", tokens: 1, cost: 0, age: 1 }
];
const LABELS = { plus: "codex · de***v@example.com", relay: "Relay · #3f9a", "": "" };
const parameters = (call) => new URL(call.split(" ").at(-1).replace("visitor:", "http://visitor")).searchParams;
function analysisAnswer(path) {
  const query = parameters(path);
  const start = new Date(query.get("from")).setMinutes(0, 0, 0), end = Date.parse(query.get("to"));
  const hour = ({ age }) => Math.floor((Date.now() - age * HOUR - start) / HOUR);
  const rows = REQUESTS.filter((row) => Date.now() - row.age * HOUR >= start && Date.now() - row.age * HOUR < end &&
    (!query.get("model") || row.model === query.get("model")) && (!query.get("credential") || TOKENS[row.credential] === query.get("credential")));
  const sum = (field, list = rows) => list.reduce((total, row) => total + (field ? row[field] : 1), 0);
  const trend = (field) => { const hours = Array(Math.ceil((end - start) / HOUR)).fill(0); for (const row of rows) hours[hour(row)] += field ? row[field] : 1; return hours; };
  const split = (field, extra) => [...new Set(rows.map((row) => row[field]))].map((key) => {
    const own = rows.filter((row) => row[field] === key);
    return { key, label: key, requests: own.length, total_tokens: sum("tokens", own), cost_usd: sum("cost", own), charged_in: "USD", ...extra?.(key) };
  });
  const none = trend().map(() => 0);
  return {
    summary: { requests: rows.length, failed: 0, success_rate: 100, total_tokens: sum("tokens"), input_tokens: sum("tokens"), output_tokens: 0, cache_read_tokens: 0, cache_write_tokens: 0, cache_rate: 0,
      cost: { input_usd: sum("cost"), cache_read_usd: 0, cache_write_usd: 0, output_usd: 0, total_usd: sum("cost"), charged_in: "USD" } },
    trends: { start: new Date(start).toISOString(), requests: trend(), total_tokens: trend("tokens"), total_cost: trend("cost"), input_tokens: trend("tokens"), output_tokens: none, cache_read_tokens: none, cache_write_tokens: none },
    usage_distribution: { models: split("model"), credentials: split("credential", (key) => ({ key: LABELS[key], label: LABELS[key], filter: TOKENS[key] })) }
  };
}
const speedAnswer = () => ({ summary: { samples: 1, p10: 1, p25: 1, p50: 1, p75: 1, p90: 1 }, trend: [] });
const failure = (code, message) => Object.assign(new Error(message), { payload: { error: { code, message } } });
const settled = () => new Promise((resolve) => setTimeout(resolve, 5));

// Charts and segmented controls draw into real elements, so their data stands in for them.
function plainCharts(p) {
  p.run(`
    visitorBars = (points, { detail }) => element("bars", {}, points.map(detail || ((point) => point.value)));
    visitorHeatmap = (days) => element("heatmap", {}, days.map((day) => day.value));
    segmentedControl = (label, options, value, select) => element("segmented", { value, select });
  `);
}

async function usagePage(answers = {}) {
  const p = page("account", { "visitor:/analysis/speed": speedAnswer, "visitor:/analysis": analysisAnswer, ...answers });
  plainCharts(p);
  p.set("resources.account.subscription.value", { subscription: unbound, concurrency: { limit: 0, current: 0 } });
  p.run(`
    currentTab = "usage"; renderPage = paintPage; notices = []; opened = [];
    notify = (message, kind) => { notices.push(kind + ": " + message); };
    openVisitorRecords = (values) => { opened.push(values); };
    refilterPage();
  `);
  await settled();
  const body = () => p.target("visitor-usage").children;
  return {
    ...p, body,
    chips: () => p.target("visitor-usage-filters").children,
    rows: () => withClass(body(), "visitor-bar-row").filter(({ attrs }) => attrs["aria-expanded"] === undefined),
    row(name) { return this.rows().find((item) => text(item).includes(name)); },
    kpis: () => withClass(body(), "visitor-kpi").map((item) => text(item)),
    dimension: (value) => { p.call("setVisitorChoice", "dimension", value); p.call("renderVisitorUsage"); },
    async press(node) { p.calls.length = 0; node.attrs.onclick(); await settled(); return p.calls.map(parameters); }
  };
}

function overview({ subscription = unbound, files = [visitorAccount()], limit = 0, current = 1, error = "" } = {}) {
  const p = page();
  p.run('currentTab = "overview"');
  p.set("resources.account.subscription.value", { subscription, concurrency: { limit, current } });
  p.set("authFilesQueries.account.value", files);
  p.set("authFilesQueries.account.error", error);
  p.call("renderVisitorQuota");
  return p.target("visitor-quota").children;
}

test("visitors name an account by account_id and administrators by auth_index", async () => {
  const quota = { quota: [] };
  const visitor = page("account", { "visitor:/auth-files/history": { windows: [], usage }, "visitor:/usage/models": { models: [] }, "visitor:/auth-files/quota/reset": { reset: true, cooldown_cleared: true }, "visitor:/auth-files/quota": quota });
  const file = visitorAccount({}, { rate_limit_reset_credits_available_count: 1 });
  visitor.set("authFilesQueries.account.value", [file]);
  visitor.run("openActionDialog = async (title, body, fields, confirm) => { await confirm(); }; renderVisitorAuthFiles = renderVisitorAccountPanel = () => {};");
  await visitor.run("loadAuthQuota(authFilesQueries.account.value[0], true)");
  assert.deepEqual(visitor.calls, ["host GET visitor:/auth-files/quota?account_id=" + ID]);
  assert.deepEqual(plain(visitor.run("authFilesQueries.account.value[0].quota")), quota, "the answer reaches the account it was asked for");
  visitor.calls.length = 0;
  visitor.set("authFilesQueries.account.value", [file]);
  await visitor.run("resetAuthQuota(authFilesQueries.account.value[0], true)");
  assert.match(visitor.calls[0], new RegExp(`^host GET visitor:/auth-files/quota/reset\\?account_id=${ID}&auth_name=`));
  visitor.calls.length = 0;
  visitor.call("openVisitorAccount", ID);
  await visitor.run("loadVisitorAccount()");
  assert.ok(visitor.calls.includes("host GET visitor:/auth-files/history?account_id=" + ID));
  assert.ok(visitor.calls.some((call) => call.startsWith(`host GET visitor:/usage/models?account_id=${ID}&from=`)));
  assert.ok(!visitor.calls.some((call) => /auth_index|credential_ref|provider=/.test(call)));

  const admin = page("admin", { "admin:/auth-files/history": { windows: [], usage }, "admin:/auth-files/quota/reset": { reset: true, cooldown_cleared: true }, "admin:/auth-files/quota": quota });
  admin.run("openActionDialog = async (title, body, fields, confirm) => { await confirm(); }; renderAuthFiles = renderAuthDrawerFile = renderAuthDrawerHistory = () => {};");
  admin.set("authFilesQueries.admin.value", [{ ...file, account_id: undefined, auth_index: "index 1" }]);
  await admin.run("loadAuthQuota(authFilesQueries.admin.value[0], false)");
  await admin.run("Object.assign(authDrawer, { account: false, file: authFilesQueries.admin.value[0] }); loadAuthDrawerHistory()");
  admin.set("authFilesQueries.admin.value", [{ ...file, account_id: undefined, auth_index: "index 1" }]);
  await admin.run("resetAuthQuota(authFilesQueries.admin.value[0], false)");
  assert.deepEqual(admin.calls.map((call) => call.split("&")[0].replace("%20", "+")).slice(0, 3), [
    "host GET admin:/auth-files/quota?auth_index=index+1", "host GET admin:/auth-files/history?auth_index=index+1", "host POST admin:/auth-files/quota/reset?auth_index=index+1"
  ]);
});

test("a usage query goes back to the server as it came", async () => {
  const p = page("account", { "visitor:/usage/models": { models: [] } });
  const query = { from: "2026-01-01T00:00:00Z", to: "2026-01-02T00:00:00Z", include: ["gemini-", "claude-"], exclude: ["gemini-4"], account_id: ID };
  await p.call("modelUsage", true, query).task;
  const sent = new URL(p.calls[0].split(" ").at(-1).replace("visitor:", "http://visitor")).searchParams;
  assert.deepEqual([...sent], [["from", query.from], ["to", query.to], ["include", "gemini-"], ["include", "claude-"], ["exclude", "gemini-4"], ["account_id", ID]]);
});

test("records link to the account their credential label names", () => {
  const p = page();
  p.set("authFilesQueries.account.value", [visitorAccount(), visitorAccount({ account_id: OTHER_ID, title: "op***s@example.com", name: "codex-op.json" })]);
  p.set("analysisQueries.account.value", { usage_distribution: { credentials: [
    { key: "codex · op***s@example.com", label: "codex · op***s@example.com", filter: "token-2" }, { key: "Relay · #3f9a", label: "Relay · #3f9a", filter: "token-3" }
  ] } });
  assert.equal(p.run('accountForCredential("codex · op***s@example.com").account_id'), OTHER_ID);
  assert.equal(p.run('accountForCredential("Relay · #3f9a")'), null);
  assert.equal(p.run("credentialForAccount(authFilesQueries.account.value[0])"), "");
  assert.equal(p.run("credentialForAccount(authFilesQueries.account.value[1])"), "token-2");
});

test("credential access tells unrestricted, listed and nothing usable apart", () => {
  const p = page();
  const access = (extra) => text(p.call("renderAccountAccess", routing(extra)));
  assert.match(access(), /All models(?! within).*All credentials/);
  const listed = access({ credentials_restricted: true, credentials: [
    { source: "auth-files", provider: "codex", provider_name: "codex", name: "de***v@example.com", status: "active" },
    { source: "ai-providers", provider: "codex", provider_name: "Codex Relay", name: "#3f9a", status: "error" },
    { source: "ai-providers", provider: "local", provider_name: "local", name: "", status: "active" }
  ] });
  assert.match(listed, /All models within credential access/);
  assert.match(listed, /codex\s+·\s+de\*\*\*v@example\.com.*Codex Relay\s+·\s+#3f9a.*local$/);
  assert.doesNotMatch(listed, /All credentials|Credential unavailable/);
  const empty = access({ credentials_restricted: true });
  assert.match(empty, /All models within credential access.*No credential is currently available/);
  assert.doesNotMatch(empty, /All credentials/);
  assert.equal(catalogs["zh-CN"]["ui.no_credential_available"], "当前没有可用凭证");
  const denied = p.call("renderAccountAccess", routing({ denied_models: ["gpt-image-2"] }));
  assert.equal(text(withClass(denied, "routing-deny")), "gpt-image-2");
});

test("without a plan the overview is the account quota alone", () => {
  const [card, ...others] = overview();
  assert.equal(others.length, 0, "no subscription block");
  assert.match(text(card), /Account weekly quota/);
  assert.match(text(card), /40 %/);
  assert.doesNotMatch(text(card), /No plan|Unlimited|Concurrency|Subscription/);
  assert.match(text(overview({ limit: 4, current: 2 })), /Concurrency\s+2\s+\/\s+4/);
});

test("a single usable account is named, several are counted", () => {
  const scope = (options) => text(overview(options)).match(/Account weekly quota (.*?) (?:Next r|R)esets in/)?.[1];
  assert.equal(scope(), "Codex Pro");
  assert.equal(scope({ files: [visitorAccount({}, { plan: "" })] }), "Codex");
  const second = visitorAccount({ account_id: OTHER_ID });
  assert.equal(scope({ files: [visitorAccount(), second] }), "2 accounts");
  assert.equal(scope({ files: [visitorAccount(), { ...second, disabled: true }] }), "Codex Pro");
  assert.equal(scope({ files: [visitorAccount(), { ...second, unavailable: true }] }), "Codex Pro");
  assert.equal(scope({ files: [visitorAccount(), { ...second, quota: undefined }] }), "1 account", "the average covers one of two accounts");
});

test("without a plan a lone account shows the time left of its window and an average does not", () => {
  const time = (options) => {
    const [card] = overview(options);
    return { legend: withClass(card, "notch").length, marks: withClass(card, "visitor-meter").flatMap((meter) => find(meter, ({ tag }) => tag === "b")).length };
  };
  assert.deepEqual(time(), { legend: 1, marks: 1 });
  assert.doesNotMatch(text(overview()), /Runs out/);
  assert.deepEqual(time({ files: [visitorAccount(), visitorAccount({ account_id: OTHER_ID })] }), { legend: 0, marks: 0 });
});

test("an overview without a plan or any account quota stays calm", () => {
  for (const files of [[], [visitorAccount({ quota: undefined })], [visitorAccount({ disabled: true })]]) {
    const [card, ...others] = overview({ files, limit: 3 });
    assert.equal(others.length, 0);
    assert.match(text(card), /No account quota to show yet/);
    assert.match(text(card), /Concurrency\s+1\s+\/\s+3/);
    assert.doesNotMatch(text(card), /No plan|Unlimited/);
  }
});

test("without a plan, quotas per model group stand in for general ones", () => {
  const row = (group_label, remaining_percent, extra) => ({ ...weekly(remaining_percent), group_label, ...extra });
  const account = (id, ...quota) => visitorAccount({ account_id: id, category: "antigravity" }, { plan: "Pro", quota });
  const files = [account(ID, row("Gemini Models", 80), row("Claude & GPT Models", 30), row("Other", null))];
  const [card] = overview({ files });
  assert.match(text(card), /Claude.* Weekly limit Antigravity Pro.* 30 %.*Gemini.* Weekly limit Antigravity Pro.* 80 %/);
  assert.doesNotMatch(text(card), /No account quota|Other|Account weekly quota/);
  const several = text(overview({ files: [...files, account(OTHER_ID, row("Gemini Models", 40), row("Claude & GPT Models", 90))] }));
  assert.match(several, /2 accounts.* 60 % left on average.*2 accounts.* 60 % left on average/);
  const monthly = weekly(55, { label: "Monthly limit", label_message: { message_key: "backend.monthly_limit" }, window_seconds: 30 * 86400 });
  assert.match(text(overview({ files: [visitorAccount({}, { quota: [monthly] })] })), /Monthly limit.*55 %/);
  assert.match(text(overview({ files: [visitorAccount({}, { quota: [weekly(40), row("Gemini Models", 5)] })] })), /^(?!.* 5 %).*40 %/);
});

test("without a plan the concurrency outlives accounts that fail to load", () => {
  const [card, ...others] = overview({ files: null, error: "host unavailable", limit: 3 });
  assert.equal(others.length, 0);
  assert.match(text(card), /Concurrency\s+1\s+\/\s+3.*Failed to load data/);
  assert.doesNotMatch(text(card), /No account quota/);
  assert.match(text(overview({ error: "host unavailable" })), /40 %/, "a failed refresh keeps what was read");
  assert.equal(withClass(overview({ files: null }), "visitor-skeleton").length, 1);
});

test("a bound plan keeps its block, its count of accounts and its concurrency", () => {
  for (const subscription of [bound, { ...bound, shared_quota: true }, { ...bound, expired: true, expires_at: soon(-24) }]) {
    const cards = overview({ subscription });
    assert.equal(cards.length, 2);
    assert.match(text(cards[0]), /Budget.*70 %.*Account weekly quota.*1 account/);
    assert.match(text(cards[1]), subscription.expired ? /Subscription.*Team.*Contact/i : /Subscription.*Team.*Concurrency\s+1\s+\/\s+∞/);
  }
});

// One account whose weekly window is 60% used, as each visitor history setting makes the server answer it.
async function accountPanel(visitor_history, { estimate, created_at = soon(-24 * 90) } = {}) {
  const used = { tokens: 600, cost_usd: 77, charged_in: "USD" };
  const history = { from: soon(-720), to: soon(0), usage: { ...usage, cost_usd: 90, charged_in: "USD" }, windows: [{
    label: "Weekly limit", label_message: { message_key: "backend.weekly_limit" },
    periods: [{ start: soon(-96), reset_at: soon(72), used_percent: 60, usage: used, usage_query: { account_id: ID } }]
  }] };
  const p = page("account", { "visitor:/auth-files/history": history, "visitor:/usage/models": { models: [] }, "visitor:/analysis": analysisAnswer });
  p.set("resources.account.profile.value", { tracked: true, identity: {}, visitor_history, created_at, ...(visitor_history !== "key_scoped" && { show_auth_estimates: true }) });
  p.set("authFilesQueries.account.value", [visitorAccount({}, { quota: [weekly(40, { usage: used, ...(estimate && { estimate }) })] })]);
  plainCharts(p);
  p.run('currentTab = "overview"; $("visitor-panel").open = true;');
  p.set("resources.account.subscription.value", { subscription: unbound, concurrency: { limit: 0, current: 0 } });
  p.call("renderVisitorQuota");
  p.call("openVisitorAccount", ID);
  await p.run("loadVisitorAccount()");
  return { ...p, body: () => p.target("visitor-panel-body").children, account: () => text(p.call("visitorAccountUsage", p.run("authFilesQueries.account.value[0]"))) };
}
const ESTIMATE = { used_percent: 60, used: { tokens: 600, cost_usd: 77, charged_in: "USD" }, full: { tokens: 1000, cost_usd: 128, charged_in: "USD" } };

test("the account history settings show the account's usage with its estimate", async () => {
  for (const [mode, created_at, label] of [["full", soon(-24), "Account, 30 days"], ["since_created", undefined, "Account, 30 days"], ["since_created", soon(-240), "Account since "]]) {
    const p = await accountPanel(mode, { estimate: ESTIMATE, created_at });
    for (const place of [p.body(), p.target("visitor-quota").children]) {
      const shown = text(place);
      assert.match(shown, /40 % left\s+Est\. left\s+·\s+Full ≈ \$128\.00\s+≈ \$51\.00\s+Used\s+600 Token\s+\$77\.00/);
      assert.equal(withClass(place, "visitor-switch").length, 1, "both places have the switch");
      assert.doesNotMatch(shown, /Used by this key|other keys/i);
    }
    const body = text(p.body());
    assert.ok(body.includes(label), body);
    assert.ok(p.account().includes(label));
    assert.match(body, /Account: \$77\.00.*Account: Tokens\s+Account: Cost/);
    assert.match(body, /Token activity This key/, "the charts count this key alone");
  }
});

test("the setting for this key alone shows its own usage and no estimate", async () => {
  // An estimate that an answer carried anyway must not surface.
  const p = await accountPanel("key_scoped", { estimate: ESTIMATE });
  for (const place of [p.body(), p.target("visitor-quota").children]) {
    assert.match(text(place), /40 % left\s+Used by this key\s+600 Token\s+\$77\.00/);
    assert.equal(withClass(place, "visitor-switch").length + withClass(place, "visitor-estimate").length, 0);
    assert.doesNotMatch(text(place), /estimate|Est\.|≈|\$128|Account(:|,| since)/i);
  }
  assert.match(text(p.body()), /This key, 30 days.*This key: \$77\.00.*This key: Tokens\s+This key: Cost/);
  assert.match(p.account(), /This key, 30 days/);
});

test("the estimate switch repaints nothing, so the page behind an account keeps still", async () => {
  const p = await accountPanel("since_created", { estimate: ESTIMATE });
  const classes = [];
  p.run("document.body").classList.toggle = (name, on) => classes.push([name, on]);
  const before = [p.body(), p.target("visitor-quota").children, p.target("visitor-account-list").children];
  const input = find(withClass(p.body(), "visitor-switch"), ({ tag }) => tag === "input")[0];
  assert.equal(input.attrs.checked, false, "off until the visitor turns it on");
  input.attrs.onchange({ currentTarget: { checked: true } });
  assert.deepEqual(classes, [["visitor-estimates", true]]);
  assert.equal(p.run("visitorEstimating()"), true);
  [p.body(), p.target("visitor-quota").children, p.target("visitor-account-list").children].forEach((children, index) => assert.equal(children, before[index]));
});

test("a window without usage keeps its place for the estimate and says why it is empty", async () => {
  const p = await accountPanel("full");
  const [money] = withClass(p.body(), "visitor-estimate");
  assert.match(text(money), /Est\. left\s+—/);
  assert.equal(String(money.attrs["data-tip"]), catalogs.en["ui.quota_estimate_unavailable"]);
});

test("a provider shows its label, type, balance and this key's usage", () => {
  const p = page();
  const provider = { provider: "codex", type: "codex", label: "Codex Relay · #3f9a", disabled: false, in_flight: 0, usage,
    balance: { fetched_at: soon(-1), balances: [{ amount: 5, currency: "USD" }] } };
  assert.match(text(p.call("renderVisitorProvider", provider)), /^Codex Relay\s*·\s*#3f9a codex.*Balance.*5/);
});

test("quota levels share one pair of thresholds", () => {
  const p = page("admin");
  const bar = (used_percent) => withClass(p.call("renderQuotaWindows", { windows: [{
    name: "w", started: false, dimensions: [{ metric: "requests", limit: 100, used: used_percent, remaining: 100 - used_percent, used_percent }]
  }] }), "bar-fill")[0].attrs.class.split(" ")[1];
  for (const [used, level] of [[50, "high"], [51, "medium"], [80, "medium"], [81, "low"]]) {
    assert.equal(p.call("quotaLevel", 100 - used), level);
    assert.equal(bar(used), level);
  }
});

test("the admin account row keeps its estimate, without a share for one key", () => {
  const p = page("admin");
  p.run("displaySettings.admin.quotaEstimate = true");
  const estimate = { used_percent: 60, used: { tokens: 6, cost_usd: 6, charged_in: "USD" }, full: { tokens: 10, cost_usd: 10, charged_in: "USD" }, own_share: 0.25 };
  const file = { auth_index: "index-1", title: "dev@example.com", note: "Team account", category: "codex", priority: 1, weight: 2, usage,
    quota_supported: true, quota: { quota: [weekly(40, { estimate, usage: estimate.used, used: 60, limit: 100, currency: "USD" })] } };
  const row = text(p.call("renderAuthFileQuota", file, false));
  assert.match(row, /40% left|40%/);
  assert.match(row, /Used 60% ≈ \$6\.00.*Full ≈ \$10\.00/);
  assert.match(row, /\$60\s\/\s\$100/);
  assert.doesNotMatch(row, /This key/);
});

test("administrators choose what a key's page counts, starting from the key's creation", async () => {
  const p = page("admin", { "admin:/keys/visitor-history": { view: { keys: [] } } });
  const key = { scope: "scope-1", preview: "sk-dum…0001", label: "Team", in_config: true, unlimited: true, windows: [], route_bindings: { route_ids: [], models: [], credential_ids: [], credential_providers: [] } };
  const select = (view) => {
    p.run('currentTab = "keys"; rendered = null; renderCollection = (target, rows, { render }) => { rendered = rows.map(render); }; renderKeyGuard = renderKeyRoutes = refreshHostGroupReport = refreshGuardSync = () => {};');
    p.set("resources.admin.plans.value", []);
    p.set("resources.admin.keys.value", [view]);
    p.call("renderKeys");
    return find(p.run("rendered"), ({ tag, attrs }) => tag === "ui-select" && String(attrs["aria-label"]) === "Visitor history for Team")[0];
  };
  const chosen = (node) => node.children.filter(({ attrs }) => attrs.selected).map(({ attrs }) => attrs.value);
  assert.deepEqual(select(key).children.map(({ attrs }) => attrs.value), ["since_created", "full", "key_scoped"]);
  assert.deepEqual(chosen(select(key)), ["since_created"]);
  const node = select({ ...key, visitor_history: "key_scoped" });
  assert.deepEqual(chosen(node), ["key_scoped"]);
  await node.attrs.onchange({ target: { value: "full" } });
  assert.deepEqual(p.calls, ["host POST admin:/keys/visitor-history?view=1"]);
});

test("a usage row filters every request of its page until its chip or a second click clears it", async () => {
  const p = await usagePage();
  assert.ok(p.calls.length >= 4);
  assert.ok(!p.calls.some((call) => parameters(call).has("credential")));
  assert.equal(p.chips().length, 0);
  assert.equal(p.row("gpt-a").tag, "button");
  assert.equal(p.row("gpt-a").attrs["aria-pressed"], "false");
  assert.match(p.kpis()[0], /\$5\.50/);

  let sent = await p.press(p.row("gpt-a"));
  const spans = sent.map((query) => Math.round((Date.parse(query.get("to")) - Date.parse(query.get("from"))) / 86400000));
  assert.equal(sent.length, 4, "the range, the period before it, the activity and one model's speed");
  assert.ok(spans[2] > 170);
  assert.equal(sent[1].get("to").slice(0, 16), sent[0].get("from").slice(0, 16), "the previous period");
  assert.ok(sent.every((query) => query.get("model") === "gpt-a" && !query.has("credential")));
  assert.match(p.kpis()[0], /\$5\.00/);
  assert.equal(p.row("gpt-a").attrs["aria-pressed"], "true");
  assert.match(text(p.chips()), /^Model gpt-a/);
  const removers = () => find(p.chips(), ({ tag }) => tag === "button");
  assert.equal(p.focused(), removers()[0], "the pressed row was replaced");

  p.dimension("credentials");
  sent = await p.press(p.row("Relay"));
  assert.ok(sent.length === 4 && sent.every((query) => query.get("model") === "gpt-a" && query.get("credential") === TOKENS.relay));
  assert.match(p.kpis()[0], /\$4\.00/);
  assert.match(text(p.chips()), /Model gpt-a.*Account Relay\s+·\s+#3f9a/);
  assert.deepEqual(removers().map(({ attrs }) => String(attrs["aria-label"])), ["Remove filter: Model", "Remove filter: Account"]);

  sent = await p.press(removers()[0]);
  assert.equal(removers().length, 1);
  assert.equal(p.focused(), removers()[0], "the chip that is left");
  assert.deepEqual(sent.map((query) => query.get("model")), [null, null, null, "gpt-a"], "only the speed still names a model");
  assert.ok(sent.every((query) => query.get("credential") === TOKENS.relay));
  sent = await p.press(p.row("Relay"));
  assert.equal(sent.length, 0, "the unfiltered figures are still there");
  assert.equal(p.chips().length, 0);
  assert.equal(p.focused(), p.target("time-range-trigger"));
  assert.match(p.kpis()[0], /\$5\.50/);
});

test("a usage filter leaves the overview alone and follows the time range", async () => {
  const p = await usagePage();
  const before = p.run("analysisQueries.account.value");
  await p.press(p.row("gpt-b"));
  p.run('sharedTimeRanges.account = { mode: "7d" }');
  p.calls.length = 0;
  p.run("refilterPage()");
  await settled();
  assert.equal(p.calls.length, 3, "all but the activity, whose span is fixed");
  assert.ok(p.calls.every((call) => parameters(call).get("model") === "gpt-b"));
  assert.equal(p.run("analysisQueries.account.value"), before);
  p.run('sharedTimeRanges.account = { mode: "30d" }; currentTab = "overview"');
  p.calls.length = 0;
  p.run("pages.account.overview.load(false)");
  await settled();
  assert.ok(!p.calls.some((call) => call.includes("/analysis")), "the overview still has its figures");
  assert.ok(p.calls.every((call) => !parameters(call).has("model")));
  assert.match(text(p.target("visitor-summary").children), /\$5\.50/);
  p.run('currentTab = "usage"; renderPage()');
  assert.match(text(p.chips()), /gpt-b/, "the filter outlasts a change of pages");
  p.run("resetRoleData('account')");
  assert.deepEqual(plain(p.run("visitorUsageFilter()")), {});
  assert.ok(p.run("Object.values(visitorFilteredQueries).every((query) => query.value === null)"));
});

test("filtered figures open the records behind them", async () => {
  const p = await usagePage();
  await p.press(p.row("gpt-a"));
  withClass(p.body(), "visitor-kpi").at(-1).attrs.onclick();
  assert.deepEqual(plain(p.run("opened")), [{ model: "gpt-a", result: "true" }]);
});

test("usage rows without a name or a token cannot be pressed", async () => {
  const p = await usagePage();
  assert.equal(p.row("Unknown").tag, "div");
  assert.equal(p.row("Unknown").attrs["aria-pressed"], null);
  p.dimension("credentials");
  p.run("delete analysisQueries.account.value.usage_distribution.credentials.find((row) => row.label.startsWith('Relay')).filter; renderVisitorUsage()");
  assert.equal(p.row("Relay").tag, "div");
  assert.equal(p.row("codex").tag, "button");
});

test("a filter without records says so and stays clearable", async () => {
  const p = await usagePage();
  await p.press(p.row("gpt-a"));
  p.run('sharedTimeRanges.account = { mode: "custom", unit: "day", from: "2026-01-01T00:00:00Z", to: "2026-01-02T00:00:00Z" }; refilterPage()');
  await settled();
  assert.match(text(p.body()), /No matching records/);
  assert.equal(p.chips().length, 1);
});

test("an expired account filter clears itself once and keeps the page", async () => {
  let expired = false;
  const answer = (path) => {
    if (expired && parameters(path).has("credential")) throw failure("expired_filter", "Credential filter expired; refresh the page");
    return analysisAnswer(path);
  };
  const p = await usagePage({ "visitor:/analysis": answer });
  await p.press(p.row("gpt-a"));
  p.dimension("credentials");
  expired = true;
  const sent = await p.press(p.row("codex"));
  assert.deepEqual(plain(p.run("notices")), ["warning: The account filter expired and was cleared"]);
  assert.equal(p.chips().length, 1);
  assert.equal(sent.at(-1).get("credential"), null);
  assert.match(p.kpis()[0], /\$5\.00/);
  assert.ok(p.run("currentPage().sources.every((source) => !source.error)"));
});

test("an expired account is no longer offered once its filter is cleared", async () => {
  let expired = false;
  const answer = (path) => {
    if (expired && parameters(path).has("credential")) throw failure("expired_filter", "Credential filter expired; refresh the page");
    const view = analysisAnswer(path);
    if (expired) view.usage_distribution.credentials = view.usage_distribution.credentials.filter((row) => !row.label.startsWith("codex"));
    return view;
  };
  const p = await usagePage({ "visitor:/analysis": answer });
  p.dimension("credentials");
  expired = true;
  await p.press(p.row("codex"));
  assert.equal(p.run("notices").length, 1);
  assert.equal(p.chips().length, 0);
  assert.ok(p.row("Relay"));
  assert.equal(p.row("codex"), undefined);
});

test("accounts whose masked names are the same are told apart", async () => {
  const answer = (path) => {
    const view = analysisAnswer(path);
    for (const row of view.usage_distribution.credentials) if (row.key) row.key = row.label = LABELS.plus;
    return view;
  };
  const p = await usagePage({ "visitor:/analysis": answer });
  p.dimension("credentials");
  assert.match(text(p.row("#111111")), /codex.*example\.com/);
  assert.match(text(p.row("#222222")), /codex.*example\.com/);
  await p.press(p.row("#222222"));
  assert.match(text(p.chips()), /#222222/);
});

test("the speeds of a cleared filter stop after the model being read", async () => {
  const waiting = [];
  let held = false;
  const p = await usagePage({ "visitor:/analysis/speed": () => (held ? new Promise((resolve) => waiting.push(resolve)) : speedAnswer()) });
  p.dimension("credentials");
  held = true;
  const sent = await p.press(p.row("codex"));
  assert.equal(sent.filter((query) => query.get("model")).length, 1);
  assert.deepEqual((await p.press(p.row("codex"))).length, 0);
  waiting[0](speedAnswer());
  await settled();
  assert.deepEqual(p.calls, []);
});

test("answers to an earlier usage filter are dropped", async () => {
  const waiting = [];
  let held = false;
  const answer = (path) => (held ? new Promise((resolve) => waiting.push([path, resolve])) : analysisAnswer(path));
  const p = await usagePage({ "visitor:/analysis": answer });
  held = true;
  const first = p.row("gpt-a"), second = p.row("gpt-b");
  await p.press(first);
  await p.press(second);
  assert.match(text(p.chips()), /gpt-b/);
  for (const [path, resolve] of waiting.reverse()) resolve(analysisAnswer(path));
  held = false;
  await settled();
  assert.match(p.kpis()[0], /\$0\.50/);
  assert.equal(p.run("visitorFilteredQueries.analysis.value.usage_query.model"), "gpt-b");
});

test("a failed read of the filtered page is not mixed with the unfiltered ones", async () => {
  let failing = true;
  const p = await usagePage({ "visitor:/analysis/speed": () => { if (failing) throw new Error("speed failed"); return speedAnswer(); } });
  const errors = () => plain(p.run("currentPage().sources.map((source) => source.error)")).filter(Boolean);
  assert.deepEqual(errors(), ["speed failed"]);
  failing = false;
  await p.press(p.row("gpt-a"));
  assert.deepEqual(errors(), []);
  await p.press(p.row("gpt-a"));
  assert.deepEqual(errors(), ["speed failed"]);
  p.run("currentPage().load(true)");
  await settled();
  assert.deepEqual(errors(), [], "a retry reads what failed again");
});

test("an account's trend and activity are read by account_id and belong to the open account", async () => {
  const waiting = [];
  let answer = (path) => new Promise((resolve) => waiting.push([path, resolve]));
  const p = page("account", { "visitor:/analysis": (path) => answer(path), "visitor:/auth-files/history": { windows: [], usage }, "visitor:/usage/models": { models: [] } });
  plainCharts(p);
  p.run("notice = (message, kind, action) => element('notice', {}, message, action);");
  p.set("authFilesQueries.account.value", [visitorAccount(), visitorAccount({ account_id: OTHER_ID, title: "op***s@example.com" })]);
  const body = () => p.target("visitor-panel-body").children;
  const bars = () => find(body(), ({ tag }) => tag === "bars").map((node) => node.children.reduce((sum, value) => sum + value, 0));
  p.call("openVisitorAccount", ID);
  await settled();
  assert.match(text(body()), /Cost trend This key Loading.*Token activity This key\s+·\s+26 weeks Loading/);
  p.call("openVisitorAccount", OTHER_ID);
  await settled();
  const sent = waiting.map(([path]) => parameters(path));
  assert.deepEqual(sent.map((query) => query.get("account_id")), [ID, ID, OTHER_ID, OTHER_ID]);
  assert.ok(sent.every((query) => !query.has("credential") && !query.has("model")));
  assert.equal(Math.round((Date.parse(sent[2].get("to")) - Date.parse(sent[2].get("from"))) / 86400000), 30);
  const scaled = (path, factor) => { const value = analysisAnswer(path); value.trends.total_cost = value.trends.total_cost.map((cost) => cost * factor); return value; };
  for (const [path, resolve] of waiting) resolve(scaled(path, parameters(path).get("account_id") === ID ? 100 : 1));
  await settled();
  assert.deepEqual(bars(), [5.5], "the first account's late answers are dropped");
  assert.equal(find(body(), ({ tag }) => tag === "heatmap").length, 1);

  answer = () => { throw new Error("analysis failed"); };
  p.call("openVisitorAccount", ID);
  assert.deepEqual(bars(), [], "nothing of the previous account shows while the next one loads");
  await settled();
  assert.match(text(body()), /^analysis failed Retry.*Cost trend This key Failed to load data.*Token activity This key\s+·\s+26 weeks Failed to load data/);
  answer = analysisAnswer;
  find(body(), ({ tag }) => tag === "notice")[0].children[1].attrs.onclick();
  await settled();
  assert.deepEqual(bars(), [5.5]);
  assert.doesNotMatch(text(body()), /analysis failed/);
});
