import assert from "node:assert/strict";
import fs from "node:fs";
import test from "node:test";
import vm from "node:vm";

// The page's writes to CLIProxyAPI's client keys and their credential groups, against a v8 host (v0 retired)
// and a v0-only host. Both hosts are small models of the management API; the page code is the real one.
const ORIGIN = "https://cpa.example.invalid";
const ACCESS = "/v8/management/config/access";
const GROUPS = "api-key-credential-groups";
const root = new URL("../internal/plugin/web/", import.meta.url);
const read = (name) => fs.readFileSync(new URL(name + ".js", root), "utf8");
const script = '"use strict";\n' + ["core", "format", "data", "credentials", "table-selection", "auth-files", "ai-balances", "keys"].map(read).join("\n");
const plain = (value) => JSON.parse(JSON.stringify(value));

function openPage(respond) {
  const requests = [];
  const element = { addEventListener() {}, replaceChildren() {}, classList: { toggle() {} } };
  const noop = () => {};
  const window = {
    crypto,
    billingI18n: {
      message: (key) => key, UIError: class extends Error {}, serverMessage: (_, fallback) => fallback, locale: () => "en-US",
      initialize: noop, setText: noop, setAttribute: noop
    }
  };
  window.parent = window;
  const page = vm.createContext({
    window, crypto, TextEncoder, TextDecoder, URL, URLSearchParams, AbortController, setTimeout, clearTimeout,
    document: { body: element, documentElement: { dataset: {}, toggleAttribute() {} }, getElementById: () => element },
    location: { origin: ORIGIN, hash: "" }, sessionStorage: { getItem: () => null }, sharedTimeRanges: { admin: {}, account: {} },
    el: () => element, renderDataPending: () => true, statusFilter: noop, searchFilter: noop, notify: noop, renderPage: noop,
    requestEventQuery: noop, renderRequestEvents: noop, errorEventQuery: noop, renderErrors: noop, pluginLogQuery: noop, renderPluginLogs: noop,
    fetch: async (url, init) => {
      const request = { method: init.method, path: url.slice(ORIGIN.length), headers: init.headers, body: init.body && JSON.parse(init.body) };
      requests.push(request);
      const { status = 200, body, etag } = respond(request) || { status: 404, body: "404 page not found" };
      return new Response(typeof body === "string" ? body : JSON.stringify(body), { status, headers: etag ? { ETag: etag } : {} });
    }
  });
  vm.runInContext(script, page);
  vm.runInContext('currentRole = "admin"; authKey = "dummy-login-key";', page);
  const writes = () => requests.filter(({ method }) => method !== "GET").map(({ method, path }) => method + " " + path);
  return { page, requests, writes, legacy: () => requests.filter(({ path }) => path.startsWith("/v0/")) };
}

function v8Host(access, { conflicts = 0 } = {}) {
  const host = { access: plain(access), revision: 1, conflicts };
  const etag = () => `"${host.revision}"`;
  const merge = (into, from) => {
    for (const [key, value] of Object.entries(from)) {
      const objects = [into[key], value].every((item) => item && typeof item === "object" && !Array.isArray(item));
      if (objects) merge(into[key], value); else into[key] = value;
    }
  };
  host.respond = ({ method, path, headers, body }) => {
    if (path.startsWith("/v8/management/credentials")) return { body: { files: [] } };
    if (!path.startsWith(ACCESS)) return null;
    if (method === "GET") {
      const value = path === ACCESS ? host.access : host.access[path.slice(ACCESS.length + 1)];
      return value === undefined ? { status: 404, body: { error: "not_found" } } : { body: value, etag: etag() };
    }
    assert.equal(path, ACCESS);
    if (host.conflicts && host.conflicts--) {
      host.access["api-keys"].push("dummy-other-tab-" + host.revision++);
    }
    if (headers["If-Match"] && headers["If-Match"] !== etag()) return { status: 412, body: { error: "precondition_failed" } };
    if (method === "PUT") host.access = body; else merge(host.access, body);
    host.revision++;
    return { body: { status: "ok" } };
  };
  return host;
}

const access = () => ({
  "api-keys": ["dummy-a", " dummy-b ", "dummy-c"], "disabled-api-keys": ["dummy-b", "dummy-c"],
  [GROUPS]: { "dummy-a": ["team"], "dummy-b": ["solo"] }, "ws-auth": true
});

test("v8: a removed key leaves with its groups and disabled mark in one conditional write", async () => {
  const host = v8Host(access());
  const { page, requests, writes, legacy } = openPage(host.respond);
  await page.removeHostAPIKeys(["dummy-b"]);
  assert.deepEqual(writes(), ["PUT " + ACCESS]);
  assert.equal(requests.at(-1).headers["If-Match"], '"1"');
  assert.deepEqual(host.access, {
    "api-keys": ["dummy-a", "dummy-c"], "disabled-api-keys": ["dummy-c"], [GROUPS]: { "dummy-a": ["team"] }, "ws-auth": true
  });
  await page.removeHostAPIKeys([]);
  assert.equal(writes().length, 1);
  assert.deepEqual(legacy(), []);
});

test("v8: hosts without the optional access fields are not given them", async () => {
  const host = v8Host({ "api-keys": ["dummy-a"] });
  await openPage(host.respond).page.removeHostAPIKeys(["dummy-a"]);
  assert.deepEqual(host.access, { "api-keys": [] });
});

test("v8: adding a key keeps the others and skips a configured key", async () => {
  const host = v8Host(access());
  const { page, writes, legacy } = openPage(host.respond);
  await page.addHostAPIKey("dummy-new");
  await page.addHostAPIKey("dummy-b");
  assert.deepEqual(writes(), ["PATCH " + ACCESS]);
  assert.deepEqual(host.access, { ...access(), "api-keys": [...access()["api-keys"], "dummy-new"] });
  assert.deepEqual(legacy(), []);

  const empty = v8Host({});
  await openPage(empty.respond).page.addHostAPIKey("dummy-new");
  assert.deepEqual(empty.access, { "api-keys": ["dummy-new"] });
});

test("v8: a write rebuilds once on a concurrent change and then gives up", async () => {
  const host = v8Host(access(), { conflicts: 1 });
  await openPage(host.respond).page.removeHostAPIKeys(["dummy-a"]);
  assert.deepEqual(host.access["api-keys"], [" dummy-b ", "dummy-c", "dummy-other-tab-1"]);

  const busy = v8Host(access(), { conflicts: 9 });
  const { page, writes } = openPage(busy.respond);
  await assert.rejects(page.removeHostAPIKeys(["dummy-a"]), { status: 412 });
  assert.equal(writes().length, 2);
  assert.ok(busy.access["api-keys"].includes("dummy-a"));
});

test("v8: groups are read and set per key", async () => {
  const host = v8Host(access());
  const { page, legacy } = openPage(host.respond);
  assert.deepEqual(plain(await page.fetchHostKeyGroups()), access()[GROUPS]);
  await page.setHostKeyGroups("dummy-c", ["new"]);
  await page.setHostKeyGroups("dummy-a", ["moved"]);
  assert.deepEqual(host.access[GROUPS], { "dummy-a": ["moved"], "dummy-b": ["solo"], "dummy-c": ["new"] });
  assert.deepEqual(legacy(), []);
  assert.deepEqual(plain(await openPage(v8Host({ "api-keys": [] }).respond).page.fetchHostKeyGroups()), {});
});

test("v0-only hosts keep the original requests", async () => {
  const { page, writes, requests } = openPage(({ method, path }) => {
    if (!path.startsWith("/v0/management/")) return null;
    return { body: method === "GET" ? { [GROUPS]: { "dummy-a": ["team"] } } : { status: "ok" } };
  });
  assert.deepEqual(plain(await page.fetchHostKeyGroups()), { "dummy-a": ["team"] });
  await page.addHostAPIKey("dummy-new");
  await page.setHostKeyGroups("dummy-new", ["new"]);
  await page.removeHostAPIKeys(["dummy a", "dummy-b"]);
  assert.deepEqual(writes(), [
    "PATCH /v0/management/api-keys", "PATCH /v0/management/" + GROUPS,
    "DELETE /v0/management/api-keys?value=dummy%20a", "DELETE /v0/management/api-keys?value=dummy-b"
  ]);
  const patches = requests.filter(({ method }) => method === "PATCH").map(({ body }) => body);
  assert.deepEqual(patches, [{ old: "dummy-new", new: "dummy-new" }, { key: "dummy-new", groups: ["new"] }]);
});

test("only a missing route reads as no groups", async () => {
  const missing = openPage(() => null);
  assert.deepEqual(plain(await missing.page.fetchHostKeyGroups()), {});
  for (const v8 of [true, false]) {
    const { page } = openPage(({ path }) => (v8 || path.startsWith("/v0/") ? { status: 500, body: { error: "broken" } } : null));
    await assert.rejects(page.fetchHostKeyGroups(), { message: "broken" });
  }
});
