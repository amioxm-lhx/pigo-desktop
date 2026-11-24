import { readStoreModuleSync } from "./helpers/source-contracts.mjs";
import assert from "node:assert/strict";
import { readFileSync } from "node:fs";
import { register } from "node:module";
import { dirname, join } from "node:path";
import { fileURLToPath } from "node:url";
import test from "node:test";

register(new URL("./helpers/ts-import-hooks.mjs", import.meta.url));
const { createSessionCoordination } = await import(
  "../src/stores/runtime/session-coordination.ts"
);
const { api } = await import("../src/lib/api.ts");

const here = dirname(fileURLToPath(import.meta.url));
const sessionRuntime = readStoreModuleSync("runtime/session-runtime.ts");
const sessionCoordination = readStoreModuleSync("runtime/session-coordination.ts");
const sessionSlice = readStoreModuleSync("slices/session-slice.ts");
const eventsSlice = readStoreModuleSync("slices/events-slice.ts");

const between = (source, startMarker, endMarker) => {
  const start = source.indexOf(startMarker);
  assert.ok(start >= 0, `missing ${startMarker}`);
  const end = source.indexOf(endMarker, start);
  assert.ok(end > start, `missing ${endMarker} after ${startMarker}`);
  return source.slice(start, end);
};

test("staged next-turn configuration merges per field instead of replacing", () => {
  const merge = between(
    sessionRuntime,
    "mergeSessionConfiguration: (",
    "\n    queueWorkspaceAlignment,",
  );
  // Only defined fields overwrite; an omitted permissionMode keeps the staged one.
  assert.match(merge, /if \(!current\) return next;/);
  assert.match(merge, /if \(value !== undefined\) merged\[key\] = value;/);
  assert.match(
    sessionSlice,
    /runtime\.pendingSessionConfigurations\.set\(\n\s*sessionId,\n\s*runtime\.mergeSessionConfiguration\(\n\s*runtime\.pendingSessionConfigurations\.get\(sessionId\),\n\s*config,\n\s*\),\n\s*\)/,
  );
  // The direct (idle) path folds a leftover staged entry under the new fields.
  assert.match(
    sessionSlice,
    /const payload = runtime\.mergeSessionConfiguration\(\n\s*runtime\.pendingSessionConfigurations\.get\(sessionId\),\n\s*config,\n\s*\);\n\s*runtime\.pendingSessionConfigurations\.delete\(sessionId\);\n\s*const result = await api\.configureSession\(sessionId, payload\);/,
  );
});

test("a failed flush keeps the staged configuration instead of dropping it", () => {
  const flush = between(
    sessionCoordination,
    "function flushPendingSessionConfiguration(",
    "\n  function rememberSessionCompactions",
  );
  // The host call is wrapped in a timeout race, so the staged entry is only
  // cleared once that raced promise resolves — still after the call is issued.
  const call = flush.indexOf("api.configureSession(sessionId, config)");
  assert.match(flush, /session\.configure timeout/);
  const drop = flush.indexOf("runtime.pendingSessionConfigurations.delete(sessionId)");
  assert.ok(call >= 0 && drop > call, "the entry must outlive the host call");
  // Only the exact entry that was sent is cleared, so a choice staged while
  // the call was in flight survives.
  assert.match(
    flush,
    /if \(runtime\.pendingSessionConfigurations\.get\(sessionId\) === config\) \{\n\s*runtime\.pendingSessionConfigurations\.delete\(sessionId\);/,
  );
  // On failure the loop exits rather than retrying the same payload blind, and
  // the settle handler does not immediately re-enter the flush.
  assert.match(flush, /catch \(error\) \{[\s\S]*?failed = true;\n\s*break;/);
  assert.match(flush, /!failed &&\n\s*runtime\.pendingSessionConfigurations\.has\(sessionId\)/);
});

test("awaiting plan approval has no local time-based expiry", () => {
  const sources = [
    sessionRuntime,
    sessionCoordination,
    sessionSlice,
    eventsSlice,
  ].join("\n");
  assert.doesNotMatch(sources, /\bpendingPlanSince\b|\bSTALE_PLAN_MS\b/);

  const configure = between(
    sessionSlice,
    "    configureActiveSession: async (config) => {",
    "\n  };\n}",
  );
  assert.match(
    configure,
    /if \(get\(\)\.pendingPlans\[sessionId\]\?\.status === "pending"\) return;/,
  );
  assert.doesNotMatch(configure, /pendingPlans:\s*withoutRecordKey/);
});

test("a failed stale status query stages the choice and propagates the error", () => {
  const configure = between(
    sessionSlice,
    "    configureActiveSession: async (config) => {",
    "\n  };\n}",
  );
  const statusCheck = between(
    configure,
    "      if (staleRunning) {",
    "\n      if (get().pendingPlans",
  );
  assert.match(statusCheck, /await querySessionStatus\(sessionId\)/);
  assert.match(
    statusCheck,
    /status\.status\.isRunning \|\|\s*status\.status\.pendingToolConfirmations > 0/,
  );

  const explicitlyIdle = between(
    statusCheck,
    "          if (!isTurnRunning) {",
    "\n          }",
  );
  assert.match(explicitlyIdle, /\[sessionId\]: false/);
  assert.match(explicitlyIdle, /runningSessionSince\.delete\(sessionId\)/);

  const failure = between(
    statusCheck,
    "        } catch (error) {",
    "\n        }",
  );
  assert.match(failure, /runtime\.pendingSessionConfigurations\.set\(/);
  assert.match(failure, /runtime\.mergeSessionConfiguration\(/);
  assert.match(
    failure,
    /applyOptimisticSessionConfiguration\(session, config\)/,
  );
  assert.match(failure, /throw error;/);
  assert.doesNotMatch(
    failure,
    /\[sessionId\]: false|runningSessionSince\.delete|api\.configureSession/,
  );
});

test("a missing running timestamp requires an authoritative status check", () => {
  const staleCheck = between(
    sessionRuntime,
    "export function isStaleSince(",
    "\n\nexport function querySessionStatus",
  );
  assert.match(
    staleCheck,
    /return since === undefined \|\| Date\.now\(\) - since > maxAgeMs;/,
  );
  assert.match(sessionRuntime, /STALE_RUNNING_MS = 5 \* 60 \* 1000/);

  for (const source of [sessionSlice, sessionCoordination]) {
    assert.match(
      source,
      /isStaleSince\(\s*runtime\.runningSessionSince,\s*sessionId,\s*STALE_RUNNING_MS,?\s*\)/,
    );
  }

  const flush = between(
    sessionCoordination,
    "function flushPendingSessionConfiguration(",
    "\n  function rememberSessionCompactions",
  );
  assert.doesNotMatch(flush, /runningSessionSince\.has/);
  const freshRunning = between(
    flush,
    "    if (\n      get().runningSessions[sessionId] &&",
    "\n\n    const flush",
  );
  assert.match(freshRunning, /!isStaleSince\(/);
  assert.match(freshRunning, /return Promise\.resolve\(\)/);
  assert.doesNotMatch(sessionSlice, /STALE_FLUSH_MS|clearedRunning/);
});

test("a stale flush sends only after the host explicitly reports idle", () => {
  const flush = between(
    sessionCoordination,
    "function flushPendingSessionConfiguration(",
    "\n  function rememberSessionCompactions",
  );
  const statusCheck = between(
    flush,
    "      if (get().runningSessions[sessionId]) {",
    "\n      while (!get().runningSessions[sessionId]) {",
  );
  assert.match(statusCheck, /await querySessionStatus\(sessionId\)/);
  assert.match(
    statusCheck,
    /status\.status\.isRunning \|\|\s*status\.status\.pendingToolConfirmations > 0/,
  );
  assert.doesNotMatch(
    statusCheck,
    /api\.configureSession|pendingSessionConfigurations\.delete/,
  );

  const queryAt = flush.indexOf("await querySessionStatus(sessionId)");
  const stillRunningAt = flush.indexOf("return false;", queryAt);
  const clearAt = flush.indexOf("[sessionId]: false", stillRunningAt);
  const loopAt = flush.indexOf("while (!get().runningSessions[sessionId])");
  const configureAt = flush.indexOf("api.configureSession(sessionId, config)");
  assert.ok(queryAt >= 0 && stillRunningAt > queryAt, "running status must stop the flush");
  assert.ok(clearAt > stillRunningAt, "only an idle status may clear running");
  assert.ok(loopAt > clearAt && configureAt > loopAt, "sending follows the idle check");

  const failure = between(statusCheck, "        } catch {", "\n        }");
  assert.match(failure, /return true;/);
  assert.doesNotMatch(
    failure,
    /\[sessionId\]: false|runningSessionSince\.delete|pendingSessionConfigurations\.delete/,
  );
});

const staged = {
  mode: "agent",
  providerId: "provider",
  modelId: "model",
  thinkingLevel: "medium",
};

function coordinationHarness() {
  const runtime = {
    sessionConfigurationFlushes: new Map(),
    pendingSessionConfigurations: new Map([["session", staged]]),
    runningSessionSince: new Map(),
  };
  let state = {
    runningSessions: { session: true },
    sessions: [
      {
        id: "session",
        title: "session",
        projectPath: null,
        mode: "agent",
        createdAt: "2026-09-13T00:00:00.000Z",
        updatedAt: "2026-09-13T00:00:00.000Z",
        messageCount: 1,
      },
    ],
    sessionMeta: {},
    planningStates: { session: "inactive" },
    showToast: () => {},
    refreshSessions: async () => {},
  };
  const coordination = createSessionCoordination({
    get: () => state,
    set: (update) => {
      const patch = typeof update === "function" ? update(state) : update;
      state = { ...state, ...patch };
    },
    runtime,
    decorateSessions: (sessions) => sessions,
    withoutRecordKey: (record, key) => {
      const next = { ...record };
      delete next[key];
      return next;
    },
    untitledTaskTitle: () => "untitled",
  });
  return {
    runtime,
    coordination,
    get state() {
      return state;
    },
  };
}

test("a stale flush waits for an explicit idle host status before sending", async (t) => {
  t.mock.method(api, "getStatus", async () => ({
    status: { isRunning: true, pendingToolConfirmations: 0 },
  }));
  const configure = t.mock.method(api, "configureSession", async () => ({
    session: { id: "session", mode: "agent" },
  }));
  const harness = coordinationHarness();

  const pending = harness.coordination.flushPendingSessionConfiguration(
    "session",
  );
  await pending;
  assert.equal(configure.mock.callCount(), 0);
  assert.equal(harness.state.runningSessions.session, true);
  assert.ok(harness.runtime.pendingSessionConfigurations.has("session"));
});

test("a failed stale status query keeps running and the staged choice", async (t) => {
  t.mock.method(api, "getStatus", async () => {
    throw new Error("host unavailable");
  });
  const configure = t.mock.method(api, "configureSession", async () => ({
    session: { id: "session", mode: "agent" },
  }));
  const harness = coordinationHarness();

  await harness.coordination.flushPendingSessionConfiguration("session");
  assert.equal(configure.mock.callCount(), 0);
  assert.equal(harness.state.runningSessions.session, true);
  assert.deepEqual(harness.runtime.pendingSessionConfigurations.get("session"), staged);
});

test("an idle host clears running and sends the staged configuration", async (t) => {
  t.mock.method(api, "getStatus", async () => ({
    status: { isRunning: false, pendingToolConfirmations: 0 },
  }));
  const configure = t.mock.method(api, "configureSession", async () => ({
    session: { id: "session", mode: "agent" },
  }));
  const harness = coordinationHarness();

  await harness.coordination.flushPendingSessionConfiguration("session");
  assert.equal(configure.mock.callCount(), 1);
  assert.deepEqual(configure.mock.calls[0].arguments[1], staged);
  assert.equal(harness.state.runningSessions.session, false);
  assert.equal(harness.runtime.pendingSessionConfigurations.has("session"), false);
});
