import assert from "node:assert/strict";
import fs from "node:fs";
import test from "node:test";
import vm from "node:vm";

// The page side of the moderation trust sync (guard-sync.js): probe the host, ask the plugin for a plan,
// PUT it with If-Match, report the outcome. Each test runs the real file against scripted host and plugin
// answers and checks the requests it makes. The host-side behavior (validation, If-Match, previous version
// kept on a rejected write) is covered by scripts/e2e_guard_joint.sh and the host's own tests.
const plain = (value) => JSON.parse(JSON.stringify(value)); // objects made inside the vm context differ in prototype
const source = fs.readFileSync(new URL("../internal/plugin/web/guard-sync.js", import.meta.url), "utf8");

class HttpError extends Error {
  constructor(status, message = `HTTP ${status}`) {
    super(message);
    this.status = status;
  }
}

function harness({ role = "admin", pendingKeys = true } = {}) {
  const calls = [];
  const timers = [];
  const script = { host: {}, hostCallers: [], plan: null, putOutcomes: [], putGates: [], reportResults: [] };
  const sandbox = {
    m: (key) => key,
    currentRole: role,
    resources: { admin: { keys: { value: pendingKeys ? [{ guard_sync: "pending" }] : [] } } },
    renderKeys() {},
    StaleRequestError: class StaleRequestError extends Error {},
    AuthError: class AuthError extends Error {},
    setTimeout: (fn, delay) => (timers.push({ fn, delay }), timers.length),
    clearTimeout() {},
    async api(method, path, body, options = {}) {
      calls.push({ kind: "host", method, path, body, headers: options.headers || {} });
      if (path === "/v8/management/guard/status") {
        if (script.host.guardStatus) throw new HttpError(script.host.guardStatus);
        return {};
      }
      if (path === "/v8/management/config/moderation") {
        if (script.host.moderationStatus) throw new HttpError(script.host.moderationStatus);
        return {
          payload: { trust_policy: { callers: script.hostCallers }, escalation: { on_probation: "strict" }, review_profiles: { light: {}, strict: {} } },
          etag: script.host.etag()
        };
      }
      if (method === "PUT") {
        const gate = script.putGates.shift();
        if (gate) await gate; // lets a test hold a write open while it requests another sync
        const outcome = script.putOutcomes.shift();
        if (outcome) throw new HttpError(outcome);
        return {};
      }
      throw new Error(`unexpected host call ${method} ${path}`);
    },
    async plugin(method, path, body) {
      calls.push({ kind: "plugin", method, path, body });
      if (path === "/keys/guard/plan") return script.plan(body);
      if (path === "/keys/guard/status") return { pending: true };
      throw new Error(`unexpected plugin call ${method} ${path}`);
    },
    async writeAdmin(method, path, body) {
      calls.push({ kind: "report", method, path, body });
      return script.reportResults.shift() || {};
    }
  };
  let etags = 0;
  script.host.etag = () => `"etag-${++etags}"`;
  const exported = vm.runInNewContext(`${source}; ({ runGuardSync, refreshGuardSync, guardSyncState, GUARD_RETRY_MS, GUARD_CALLERS_PATH, GUARD_MAX_PASSES })`, sandbox);
  const puts = () => calls.filter((c) => c.kind === "host" && c.method === "PUT").map((c) => ({ ...c, body: plain(c.body) }));
  const reports = () => calls.filter((c) => c.kind === "report").map((c) => plain(c.body));
  return { ...exported, calls, timers, script, puts, reports };
}

const writePlan = (revision = "rev1") => ({ action: "write", revision, callers: [{ match: { scope: "s1" }, profile: "strict", source: "key-billing" }] });

test("a write plan is PUT with the ETag it was planned against and reported as synced", async () => {
  const h = harness();
  h.script.hostCallers = [{ match: { keys: ["sk-hand"] }, tier: "trusted" }];
  h.script.plan = (body) => {
    assert.deepEqual(plain(body.callers), h.script.hostCallers, "the plan is built from the host's current rules");
    assert.deepEqual(plain(body.host), { guard_routes: true, moderation: true });
    return writePlan();
  };
  await h.runGuardSync();
  assert.equal(h.puts().length, 1);
  assert.equal(h.puts()[0].path, h.GUARD_CALLERS_PATH);
  assert.deepEqual(h.puts()[0].body, writePlan().callers);
  assert.equal(h.puts()[0].headers["If-Match"], '"etag-1"');
  assert.deepEqual(h.reports(), [{ revision: "rev1", ok: true, error: "" }]);
  assert.equal(h.guardSyncState.failures, 0);
  assert.equal(h.timers.length, 0);
});

test("a 412 re-reads the host once and writes with the fresh ETag", async () => {
  const h = harness();
  h.script.plan = () => writePlan();
  h.script.putOutcomes = [412];
  await h.runGuardSync();
  assert.deepEqual(h.puts().map((c) => c.headers["If-Match"]), ['"etag-1"', '"etag-2"']);
  assert.deepEqual(h.reports(), [{ revision: "rev1", ok: true, error: "" }], "the interim 412 is not reported as a failure");
  assert.equal(h.timers.length, 0);
});

test("two 412 in a row leave the keys unsynced: failure reported, retry scheduled", async () => {
  const h = harness();
  h.script.plan = () => writePlan();
  h.script.putOutcomes = [412, 412];
  await h.runGuardSync();
  assert.equal(h.puts().length, 2);
  const [report] = h.reports();
  assert.equal(report.ok, false);
  assert.equal(report.revision, "rev1");
  assert.match(report.error, /412/);
  assert.equal(h.guardSyncState.failures, 1);
  assert.deepEqual(h.timers.map((t) => t.delay), [h.GUARD_RETRY_MS[0]]);
  // The scheduled retry runs the whole sync again and succeeds.
  await h.timers[0].fn();
  assert.equal(h.puts().length, 3);
  assert.deepEqual(h.reports().at(-1), { revision: "rev1", ok: true, error: "" });
  assert.equal(h.guardSyncState.failures, 0);
});

test("a rejected write (not 412) is reported once and retried later with growing, capped delays", async () => {
  const h = harness();
  h.script.plan = () => writePlan();
  h.script.putOutcomes = [400, 500, 500, 500];
  await h.runGuardSync();
  assert.equal(h.puts().length, 1, "no immediate second write after a validation failure");
  assert.deepEqual(h.reports().map((r) => r.ok), [false]);
  for (let i = 0; i < 3; i++) await h.timers.at(-1).fn();
  assert.deepEqual(h.timers.map((t) => t.delay), [15000, 60000, 300000, 300000]);
  assert.equal(h.reports().filter((r) => !r.ok).length, 4);
});

test("a host without guard routes or moderation is skipped without any write", async () => {
  for (const [host, expected] of [
    [{ guardStatus: 404 }, { guard_routes: false, moderation: false }],
    [{ moderationStatus: 404 }, { guard_routes: true, moderation: false }]
  ]) {
    const h = harness();
    Object.assign(h.script.host, host);
    let seen;
    h.script.plan = (body) => ((seen = plain(body)), { action: "skip", warning: "w", revision: "rev1", callers: [] });
    await h.runGuardSync();
    assert.deepEqual(seen.host, expected);
    assert.equal(h.puts().length, 0);
    assert.equal(h.reports().length, 0, "a skip is not a sync result");
    assert.equal(h.timers.length, 0);
  }
});

test("a host that has guard routes but answers 503 on status still gets the sync", async () => {
  const h = harness();
  h.script.host.guardStatus = 503;
  h.script.plan = () => writePlan();
  await h.runGuardSync();
  assert.equal(h.puts().length, 1);
});

test("an already matching host list is reported as synced without a write", async () => {
  const h = harness();
  h.script.plan = () => ({ action: "noop", revision: "rev9", callers: [] });
  await h.runGuardSync();
  assert.equal(h.puts().length, 0);
  assert.deepEqual(h.reports(), [{ revision: "rev9", ok: true, error: "" }]);
});

test("only administrators sync", async () => {
  const h = harness({ role: "viewer" });
  h.script.plan = () => writePlan();
  await h.runGuardSync();
  assert.equal(h.calls.length, 0);
});

test("a forced refresh requested while a sync is in flight re-plans from the latest revision", async () => {
  const h = harness();
  let release;
  h.script.putGates = [new Promise((resolve) => (release = resolve))];
  // The first plan is for rev1; by the time the plugin hears the report the settings are at rev2, so it answers stale.
  const revisions = ["rev1", "rev2"];
  h.script.plan = () => writePlan(revisions.shift());
  h.script.reportResults = [{ synced: false, stale: true }];
  const first = h.refreshGuardSync(true);
  while (h.puts().length < 1) await new Promise((resolve) => setImmediate(resolve));
  await h.refreshGuardSync(true); // returns at once: a sync is running
  assert.equal(h.puts().length, 1);
  release();
  await first;
  assert.equal(h.puts().length, 2, "the request made during the first sync produced a second plan and write");
  assert.deepEqual(h.reports(), [
    { revision: "rev1", ok: true, error: "" },
    { revision: "rev2", ok: true, error: "" }
  ]);
  assert.equal(h.guardSyncState.failures, 0);
  assert.equal(h.guardSyncState.running, false);
  assert.equal(h.timers.length, 0);
});

test("a stale report alone triggers a re-plan, and a stale answer is never treated as a failure", async () => {
  const h = harness();
  const revisions = ["rev1", "rev2"];
  h.script.plan = () => writePlan(revisions.shift());
  h.script.reportResults = [{ synced: false, stale: true }];
  h.guardSyncState.failures = 2;
  await h.runGuardSync();
  assert.equal(h.puts().length, 2);
  assert.deepEqual(h.reports().map((r) => r.revision), ["rev1", "rev2"]);
  assert.equal(h.guardSyncState.failures, 0, "only the final synced answer clears failures");
  assert.equal(h.timers.length, 0);
});

test("endless stale answers stop after a bounded number of passes", async () => {
  const h = harness();
  let n = 0;
  h.script.plan = () => writePlan(`rev${++n}`);
  h.script.reportResults = Array.from({ length: 50 }, () => ({ synced: false, stale: true }));
  await h.runGuardSync();
  assert.equal(h.puts().length, h.GUARD_MAX_PASSES);
  assert.equal(h.guardSyncState.running, false);
  assert.equal(h.timers.length, 0, "stale is not a failure: no retry timer");
});
test("a retry plan (the plugin's own host write failed) enters the failure backoff without a PUT or a second report", async () => {
  const h = harness();
  h.script.plan = () => ({ action: "retry", revision: "rev1", error: "conflict: busy", callers: [] });
  await h.runGuardSync();
  assert.equal(h.puts().length, 0, "no page PUT when the plugin owns the write");
  assert.equal(h.reports().length, 0, "the plugin already recorded this failure");
  assert.equal(h.guardSyncState.failures, 1);
  assert.deepEqual(h.timers.map((t) => t.delay), [h.GUARD_RETRY_MS[0]]);
  await h.timers[0].fn();
  assert.deepEqual(h.timers.map((t) => t.delay), [15000, 60000], "backoff grows on the existing schedule");
  // The retry succeeds: the plugin syncs by itself and the page plan is a plain skip.
  h.script.plan = () => ({ action: "skip", revision: "rev1", warning: "", callers: [] });
  await h.timers[1].fn();
  assert.equal(h.timers.length, 2, "no further timer once the plugin reports no failure");
});
