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
const [sidebarSource, projectsSource, dialogSource, apiSource, protocolSource, hostSource, enSource, zhSource, trSource, projectSliceSource, appStoreSource] =
  await Promise.all([
    read("../src/components/Sidebar.tsx"),
    read("../src/pages/ProjectsPage.tsx"),
    read("../src/components/ProjectEditDialog.tsx"),
    read("../src/lib/api.ts"),
    read("../../../packages/shared/src/protocol.ts"),
    read("../../../crates/host-core/src/rpc/mod.rs"),
    read("../../../packages/i18n/src/locales/en/index.ts"),
    read("../../../packages/i18n/src/locales/zh-CN/index.ts"),
    read("../../../packages/i18n/src/locales/tr/index.ts"),
    read("../src/stores/slices/project-slice.ts"),
    read("../src/stores/app-store.ts"),
  ]);

test("project rows expose an edit action in both project surfaces", () => {
  assert.match(sidebarSource, /data-action="edit-project"/);
  // The sidebar resolves the durable group first, so the dialog receives the
  // group's primary path together with its folder roots (not just the row).
  assert.match(
    sidebarSource,
    /setEditProjectFor\(\{\s*path: group\?\.primaryPath \?\? entry\.path,/,
  );
  assert.match(sidebarSource, /roots: group\?\.roots/);
  assert.match(sidebarSource, /ProjectEditDialog/);
  assert.match(projectsSource, /data-action="edit-project"/);
  assert.match(projectsSource, /setEditProjectFor\(\{\s*path: project\.path/);
  assert.match(projectsSource, /roots: project\.roots/);
  assert.match(projectsSource, /ProjectEditDialog/);
});

test("project edit dialog updates names and adjusts folder roots", () => {
  assert.match(dialogSource, /export function ProjectEditDialog/);
  assert.match(dialogSource, /listProjectGroups\(\)/);
  assert.match(dialogSource, /api\.updateProjectGroup\(group\.id, trimmedName, folders\)/);
  assert.match(dialogSource, /api\.pickProjectFolders\(\)/);
  assert.match(dialogSource, /setFolders\(\(current\) =>[\s\S]*?current\.filter/);
  assert.match(dialogSource, /busy \|\| primary/);
  assert.match(dialogSource, /project\.editPrimaryLocked/);
  assert.match(dialogSource, /aria-modal="true"/);
  assert.match(dialogSource, /event\.key === "Escape"/);
});

test("project group update is available through the host RPC and preload API", () => {
  assert.match(protocolSource, /projectGroupUpdate:\s*"pi-desktop\/project-group\/update"/);
  assert.match(apiSource, /updateProjectGroup: \(groupId: string, name: string, folders: string\[\]\)/);
  assert.match(hostSource, /"project\.group\.update"/);
  assert.match(hostSource, /update_project_group\(group_id, name, &folders\)/);
});

test("project group roots load after workspace restoration and clear with it", () => {
  assert.match(
    appStoreSource,
    /workspace: currentWorkspace,[\s\S]*?if \(currentWorkspace\?\.path\) \{\s*void get\(\)\.refreshProjectGroupRoots\(\);/,
  );
  assert.match(
    projectSliceSource,
    /clearProject: async[\s\S]*?set\(\{\s*workspace: null,\s*activeProjectPath: undefined,\s*projectGroupRoots: \[\],/,
  );
});

test("project group roots clear on switches and ignore stale async responses", () => {
  assert.match(
    projectSliceSource,
    /switchesVisibleProject\s*\?\s*\{\s*projectGroupRoots: \[\]\s*\}/,
  );
  const refreshStart = projectSliceSource.indexOf("refreshProjectGroupRoots: async");
  const refreshEnd = projectSliceSource.indexOf("refreshProject: async", refreshStart);
  assert.ok(refreshStart >= 0 && refreshEnd > refreshStart);
  const refresh = projectSliceSource.slice(refreshStart, refreshEnd);
  assert.match(
    refresh,
    /const key = normalizeProjectPath\(workspacePath\);[\s\S]*?await api\.listProjectGroups\(\)/,
  );
  assert.equal(
    (refresh.match(/normalizeProjectPath\(get\(\)\.workspace\?\.path\) !== key/g) ?? []).length,
    2,
    "both success and failure must verify the captured workspace",
  );
});

function projectHarness() {
  let state = {
    workspace: { path: "/projects/one" },
    projectGroupRoots: [],
  };
  const slice = createProjectSlice({
    get: () => state,
    set: (update) => {
      const patch = typeof update === "function" ? update(state) : update;
      state = { ...state, ...patch };
    },
    runtime: {},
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
  return {
    slice,
    get state() {
      return state;
    },
    setWorkspace: (path) => {
      state = { ...state, workspace: { path } };
    },
  };
}

test("a stale project-group response cannot overwrite the new project roots", async (t) => {
  let release;
  const response = new Promise((resolve) => {
    release = resolve;
  });
  t.mock.method(api, "listProjectGroups", () => response);
  const harness = projectHarness();
  const pending = harness.slice.refreshProjectGroupRoots();

  harness.setWorkspace("/projects/two");
  release({ groups: [{ roots: [{ path: "/projects/one" }] }] });
  await pending;

  assert.deepEqual(harness.state.projectGroupRoots, []);
});

test("project-group roots load for the workspace that requested them", async (t) => {
  t.mock.method(api, "listProjectGroups", async () => ({
    groups: [
      { roots: [{ path: "/projects/other" }] },
      { roots: [{ path: "/projects/one" }, { path: "/projects/one-docs" }] },
    ],
  }));
  const harness = projectHarness();
  await harness.slice.refreshProjectGroupRoots();
  assert.deepEqual(harness.state.projectGroupRoots, [
    "/projects/one",
    "/projects/one-docs",
  ]);
});

for (const [locale, source] of [["en", enSource], ["zh-CN", zhSource], ["tr", trSource]]) {
  test(`project edit labels are present in ${locale}`, () => {
    for (const key of [
      "edit",
      "editTitle",
      "editDescription",
      "editAction",
      "editSaving",
      "editCancel",
      "editPrimaryLocked",
    ]) {
      assert.match(source, new RegExp(`(?:\\b${key}|"${key}"):`));
    }
  });
}
