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
    children: [], dataset: {}, style: {}, open: false, classList: { toggle() {}, add() {}, remove() {} },
    replaceChildren(...children) { this.children = children; }, append(...children) { this.children.push(...children); },
    querySelector: () => null, querySelectorAll: () => [], addEventListener() {}, setAttribute() {}, contains: () => false,
    showModal() { this.open = true; }, close() { this.open = false; }
  });
  const document = {
    body: node(), documentElement: { ...node(), lang: "" }, activeElement: null, createElement: node,
    createTextNode: (value) => ({ value }), createTreeWalker: () => ({ currentNode: node(), nextNode: () => false }),
    getElementById: (id) => nodes.get(id) || nodes.set(id, node()).get(id), querySelector: node, querySelectorAll: () => [], addEventListener() {}
  };
  const window = { addEventListener() {}, dispatchEvent() {}, matchMedia: () => ({ matches: false, addEventListener() {} }) };
  window.parent = window;
  const context = vm.createContext({
    window, document, URL, URLSearchParams, console, crypto, location: { search: "", hash: "" }, history: { replaceState() {} },
    NodeFilter: {}, HTMLElement: class {}, CustomEvent: class {}, MutationObserver: class { observe() {} }, ResizeObserver: class { observe() {} },
    matchMedia: window.matchMedia, setTimeout, clearTimeout, BILLING_MESSAGES: catalogs,
    localStorage: { getItem: () => null, setItem() {} }, sessionStorage: { getItem: () => null, setItem() {} },
    record(base, method, path) {
      calls.push(base + " " + method + " " + path);
      const answer = Object.entries(answers).find(([prefix]) => path.startsWith(prefix));
      return Promise.resolve(answer ? answer[1] : {});
    },
    element: (tag, attrs, ...children) => ({ tag, attrs: attrs || {}, children: children.flat(Infinity) })
  });
  vm.runInContext(read("i18n.js"), context);
  const run = (code) => vm.runInContext(code, context);
  const top = (kinds) => scripts.flatMap(({ source, body }) => body.filter(({ type }) => kinds.includes(type)).map(({ start, end }) => source.slice(start, end)));
  run(top(["FunctionDeclaration"]).join("\n"));
  run("el = element; actionIcon = authProviderIcon = providerIcon = (name) => element('icon', { name });");
  for (const code of top(["VariableDeclaration", "ClassDeclaration"])) run(code);
  run(`
    api = (method, path) => record("host", method, path.replace(ACCOUNT_BASE, "visitor:").replace(PLUGIN_BASE, "admin:"));
    renderPage = renderToolbar = updateRefreshControls = closeHoverTooltip = refreshHoverTooltip = notify = () => {};
    guard = async (operation) => operation();
    restoreDisplaySettings("admin");
    restoreDisplaySettings("account");
    currentRole = ${JSON.stringify(role)};
  `);
  const set = (name, value) => { context.input = structuredClone(value); run(name + " = input"); };
  set("resources.account.profile.value", { tracked: true, identity: {}, can_reset_auth_quota: true });
  return {
    run, set, calls,
    target: (id) => document.getElementById(id),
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
  const scope = (options) => text(overview(options)).match(/Scope (.*?) Next reset/)?.[1];
  assert.equal(scope(), "Codex Pro");
  assert.equal(scope({ files: [visitorAccount({}, { plan: "" })] }), "Codex");
  const second = visitorAccount({ account_id: OTHER_ID });
  assert.equal(scope({ files: [visitorAccount(), second] }), "Average of 2 accounts");
  assert.equal(scope({ files: [visitorAccount(), { ...second, disabled: true }] }), "Codex Pro");
  assert.equal(scope({ files: [visitorAccount(), { ...second, unavailable: true }] }), "Codex Pro");
  assert.equal(scope({ files: [visitorAccount(), { ...second, quota: undefined }] }), "1 account", "the average covers one of two accounts");
});

test("without a plan a lone account keeps its pace and an average has none", () => {
  const pace = (options) => {
    const [card] = overview(options);
    return { legend: withClass(card, "notch").length, marks: withClass(card, "visitor-meter").flatMap((meter) => find(meter, ({ tag }) => tag === "b")).length };
  };
  assert.deepEqual(pace(), { legend: 1, marks: 1 });
  assert.match(text(overview()), /Runs out in/);
  assert.deepEqual(pace({ files: [visitorAccount(), visitorAccount({ account_id: OTHER_ID })] }), { legend: 0, marks: 0 });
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
  assert.match(text(card), /Claude.* Weekly limit.* 30 %.*Scope Antigravity Pro.*Gemini.* Weekly limit.* 80 %/);
  assert.doesNotMatch(text(card), /No account quota|Other|Account weekly quota/);
  const several = text(overview({ files: [...files, account(OTHER_ID, row("Gemini Models", 40), row("Claude & GPT Models", 90))] }));
  assert.match(several, / 60 %.*Average of 2 accounts.* 60 %/);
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

test("an account's usage reads as this key's next to the account's remaining quota", async () => {
  const history = { from: soon(-720), to: soon(0), usage, windows: [{
    label: "Weekly limit", label_message: { message_key: "backend.weekly_limit" },
    periods: [{ start: soon(-96), reset_at: soon(72), used_percent: 60, usage: none, usage_query: { account_id: ID } }]
  }] };
  const p = page("account", { "visitor:/auth-files/history": history, "visitor:/usage/models": { models: [] } });
  // Fields that an older or other response might carry must not surface.
  p.set("resources.account.profile.value", { tracked: true, identity: {}, visitor_history: "full", show_auth_estimates: true });
  const file = visitorAccount({}, { quota: [weekly(40, {
    used: 60, limit: 100, currency: "USD", estimate: { used_percent: 60, used: { ...none, cost_usd: 77 }, full: { ...none, cost_usd: 128 }, own_share: 0.25 }
  })] });
  p.set("authFilesQueries.account.value", [file]);
  p.run('currentTab = "overview"; visitorBars = (points, { detail }) => element("bars", {}, points.map(detail)); $("visitor-panel").open = true;');
  p.call("openVisitorAccount", ID);
  await p.run("loadVisitorAccount()");
  const body = text(p.target("visitor-panel-body").children);
  assert.match(body, /40 % left/);
  assert.match(body, /This key, this period\s+\$0\.00/);
  assert.match(body, /This key, 30 days/);
  assert.match(body, /This key: \$0\.00.*This key: Tokens\s+This key: Cost/);
  assert.doesNotMatch(body, /estimate|share|All keys|\$77|\$128|\$60|25%/i);
  p.call("renderVisitorAccounts");
  assert.match(text(p.call("visitorAccountUsage", file)), /This key, 30 days/);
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

test("nothing is left of the visitor history option", () => {
  const sources = scripts.map(({ source }) => source).join("\n");
  assert.doesNotMatch(sources, /visitor_history|visitor-history|show_auth_estimates|own_share|denied_credentials|provider_wide/);
  for (const catalog of Object.values(catalogs)) assert.deepEqual(Object.keys(catalog).filter((key) => key.startsWith("ui.visitor_history")), []);
});
