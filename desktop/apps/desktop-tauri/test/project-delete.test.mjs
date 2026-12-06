import assert from "node:assert/strict";
import { readFile } from "node:fs/promises";
import { register } from "node:module";
import test from "node:test";

register(new URL("./helpers/ts-import-hooks.mjs", import.meta.url));
const { createProjectSlice } = await import(
  "../src/stores/slices/project-slice.ts"
);
const { api } = await import("../src/lib/api.ts");

const read = (path) => readFile(new URL(path, import.meta.url), "utf8");
const [
  sidebarSource,
  projectsSource,
  dialogSource,
  apiSource,
  protocolSource,
  hostSource,
  deleteModuleSource,
  sessionsSource,
  enSource,
  zhSource,
  projectSliceSource,
  appStateSource,
] = await Promise.all([
  read("../src/components/Sidebar.tsx"),
  read("../src/pages/ProjectsPage.tsx"),
  read("../src/components/ProjectDeleteDialog.tsx"),
  read("../src/lib/api.ts"),
  read("../../../packages/shared/src/protocol.ts"),
  read("../../../crates/host-core/src/rpc/mod.rs"),
  read("../../../crates/host-core/src/project_delete.rs"),
  read("../../../crates/host-core/src/sessions.rs"),
  read("../../../packages/i18n/src/locales/en/index.ts"),
  read("../../../packages/i18n/src/locales/zh-CN/index.ts"),
  read("../src/stores/slices/project-slice.ts"),
  read("../src/stores/app-state.ts"),
]);

test("both project surfaces expose a delete action and open the confirm dialog", () => {
  assert.match(sidebarSource, /data-action="delete-project"/);
  assert.match(sidebarSource, /ProjectDeleteDialog/);
  assert.match(sidebarSource, /legacy:\$\{entryKey \?\? entry\.path\}/);
  assert.match(projectsSource, /data-action="delete-project"/);
  assert.match(projectsSource, /ProjectDeleteDialog/);
  assert.match(
    projectsSource,
    /setDeleteProjectFor\(\{\s*name: project\.name,\s*groupId: project\.groupId,/,
  );
});

test("the confirm dialog previews the delete and blocks running work", () => {
  assert.match(dialogSource, /export function ProjectDeleteDialog/);
  assert.match(dialogSource, /api\s*\.previewProjectGroupDelete\(project\.groupId\)/);
  assert.match(dialogSource, /runningSessionIds\.length/);
  assert.match(dialogSource, /runningTaskRunIds\.length/);
  assert.match(dialogSource, /id="project-delete-dialog-title"/);
  assert.match(dialogSource, /aria-modal="true"/);
  assert.match(dialogSource, /event\.key === "Escape"/);
  assert.match(dialogSource, /project\.deleteFilesSafe/);
  assert.match(dialogSource, /project\.deleteSharedRoots/);
});

test("delete is exposed through the host RPC, preload API and proxy", () => {
  assert.match(
    protocolSource,
    /projectGroupDeletePreview:\s*"pi-desktop\/project-group\/deletePreview"/,
  );
  assert.match(
    protocolSource,
    /projectGroupDelete:\s*"pi-desktop\/project-group\/delete"/,
  );
  assert.match(apiSource, /previewProjectGroupDelete: \(groupId: string\)/);
  assert.match(apiSource, /deleteProjectGroup: \(groupId: string\)/);
  assert.match(hostSource, /"project\.group\.deletePreview"/);
  assert.match(hostSource, /"project\.group\.delete"/);
  assert.match(hostSource, /PROJECT_HAS_RUNNING_SESSIONS/);
});

test("the host owner rules delete conversations but never touch project files", () => {
  // Sessions are removed by ownership, never by deleting the project folder.
  assert.match(deleteModuleSource, /fn owned_sessions/);
  assert.match(deleteModuleSource, /claimants == 1/);
  assert.match(deleteModuleSource, /DELETE FROM \{table\} WHERE id IN/);
  // Workspace files are only referenced for cleanup of app-data artefacts.
  assert.match(deleteModuleSource, /remove_session_files/);
  assert.match(deleteModuleSource, /scratch::remove_session_dir/);
  assert.doesNotMatch(deleteModuleSource, /remove_dir_all\(&target\.primary_path\)/);
  // A crash between row delete and file delete must not resurrect sessions.
  assert.match(sessionsSource, /SESSION_PURGE_NAMESPACE/);
  assert.match(sessionsSource, /session_is_purged\(db, session_id\)/);
  assert.match(sessionsSource, /if session_is_purged\(db, &session_id\)\?/);
});

test("the store action forgets sessions and project metadata after deletion", () => {
  assert.match(appStateSource, /deleteProject: \(groupId: string\) => Promise<void>/);
  assert.match(projectSliceSource, /deleteProject: async \(groupId\)/);
  assert.match(projectSliceSource, /const \{ deleted \} = await api\.deleteProjectGroup\(groupId\)/);
  assert.match(projectSliceSource, /forgetSessions\(state, deleted\.sessionIds, withoutRecordKey\)/);
  assert.match(projectSliceSource, /omitProjectPaths\(state\.projectMeta, deletedPaths\)/);
  assert.match(projectSliceSource, /removeRecentProject\(path\)/);
});

test("delete-project labels are present in en and zh-CN", () => {
  for (const [locale, source] of [
    ["en", enSource],
    ["zh-CN", zhSource],
  ]) {
    for (const key of [
      "deleteProject",
      "deleteTitle",
      "deleteDescription",
      "deleteSummary_one",
      "deleteTasks_one",
      "deleteMemoryIncluded",
      "deleteSharedRoots",
      "deleteRunningBlocked",
      "deleteFilesSafe",
      "deleteConfirm",
    ]) {
      assert.match(
        source,
        new RegExp(`(?:\\b${key}|"${key}"):`),
        `${locale} is missing ${key}`,
      );
    }
  }
});

function deleteHarness() {
  const deletedIds = ["s1", "s2"];
  let state = {
    sessionMeta: { s1: {}, s2: {}, s3: {} },
    sessions: [{ id: "s1" }, { id: "s2" }, { id: "s3" }],
    runningSessions: { s1: true },
    agentStatuses: {},
    sessionOutcomes: {},
    queuedPrompts: {},
    workPanelContexts: {},
    pendingPermissions: {},
    pendingAsks: {},
    latestTurnResults: {},
    planningStates: {},
    pendingPlans: {},
    planCheckpoints: {},
    sessionCompactions: {},
    sessionHistory: {},
    activeSessionId: "s1",
    selectingSessionId: undefined,
    messages: [{ id: "m1" }],
    isRunning: true,
    navStack: [{ page: "chat", sessionId: "s1" }, { page: "chat", sessionId: "s3" }],
    navIndex: 1,
    retainedSessionIds: [],
    retainedTranscripts: {},
    projectMeta: { "/p1": { pinned: false } },
    projectCollapsed: { "/p1": true },
    openProjectPaths: ["/p1", "/p2"],
    openProjects: [{ path: "/p1" }, { path: "/p2" }],
    activeProjectPath: "/p1",
    workspace: { path: "/p1" },
  };
  const get = () => state;
  const set = (update) => {
    const patch = typeof update === "function" ? update(state) : update;
    state = { ...state, ...patch };
  };
  const slice = createProjectSlice({
    get,
    set,
    runtime: {
      beginNavigationIntent: () => 1,
      navigationIntentIsCurrent: () => true,
      pendingSessionConfigurations: new Map(),
      sessionTranscriptCache: new Map(),
      sessionHistoryCache: new Map(),
      liveSessionTranscripts: new Map(),
      sessionOlderLoads: new Map(),
    },
    manualSessionTitles: new Set(),
    withoutRecordKey: (record, key) => {
      const next = { ...record };
      delete next[key];
      return next;
    },
    withProjectDisplayName: (workspace) => workspace,
    promoteProjectPath: (paths) => paths,
    removeProjectPath: (paths) => paths,
    upsertWorkspace: (projects) => projects,
    persistCurrentSidebar: () => {},
  });
  state = {
    ...state,
    ...slice,
    refreshSessions: async () => {},
    refreshProjectGroupRoots: async () => {},
    resetWorkPanelContext: () => {},
    activateProject: async (path) => {
      state = { ...state, activeProjectPath: path, workspace: { path } };
    },
    clearProject: async () => {
      state = { ...state, activeProjectPath: undefined, workspace: null };
    },
  };
  return {
    slice,
    get state() {
      return state;
    },
    deletedIds,
  };
}

test("deleteProject removes owned sessions and falls back to another project", async (t) => {
  const harness = deleteHarness();
  t.mock.method(api, "deleteProjectGroup", async () => ({
    deleted: {
      groupId: "g1",
      primaryPath: "/p1",
      sessionIds: harness.deletedIds,
      projectPaths: ["/p1"],
      retainedProjectPaths: [],
      scheduledTaskIds: [],
      workspaceCleared: true,
    },
  }));

  await harness.slice.deleteProject("g1");

  assert.equal(api.deleteProjectGroup.mock.calls.length, 1);
  assert.deepEqual(harness.state.sessions.map((session) => session.id), ["s3"]);
  assert.equal(harness.state.sessionMeta.s1, undefined);
  assert.equal(harness.state.sessionMeta.s3 !== undefined, true);
  assert.equal(harness.state.activeSessionId, undefined);
  assert.equal(harness.state.isRunning, false);
  assert.equal(harness.state.projectMeta["/p1"], undefined);
  assert.equal(harness.state.projectCollapsed["/p1"], undefined);
  assert.deepEqual(harness.state.openProjectPaths, ["/p2"]);
  assert.deepEqual(harness.state.openProjects, [{ path: "/p2" }]);
  assert.equal(harness.state.activeProjectPath, "/p2");
  assert.deepEqual(
    harness.state.navStack.map((entry) => entry.sessionId),
    ["s3"],
  );
});