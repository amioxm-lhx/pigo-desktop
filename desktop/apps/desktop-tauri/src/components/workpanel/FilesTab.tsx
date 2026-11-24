import { useCallback, useEffect, useMemo, useRef, useState } from "react";
import { useTranslation } from "react-i18next";
import type { FsEntry } from "@pi-desktop/shared";
import { useAppStore } from "../../stores/app-store";
import { api } from "../../lib/api";
import { cx } from "../ui";
import { IconChevronRight, IconFileText, IconFolder } from "../icons";
import { WorkTabEmpty } from "./WorkTabEmpty";

type DirState = { entries: FsEntry[]; error?: boolean };

const FILE_TAB_PREFIX = "file:";

function trimRoot(path: string): string {
  return path.replaceAll("\\", "/").replace(/\/+$/, "");
}

function leafName(path: string): string {
  const parts = path.split("/");
  return parts[parts.length - 1] || path;
}

/**
 * The workspace folder tree.
 *
 * This tab never renders file contents: clicking a file opens (or focuses) a
 * `file:<path>` tab beside it, the way an editor opens a document. The tree is
 * therefore a pure navigator, and the panel keeps it mounted while another tab
 * is active so folder expansion and scroll position survive a detour into a
 * file.
 *
 * Multi-root projects get a root switcher above the tree: each member folder of
 * the logical project is its own subtree, because a session still has exactly
 * one working directory (the Primary root).
 */
export function FilesTab() {
  const { t } = useTranslation();
  const workspace = useAppStore((s) => s.workspace);
  const groupRoots = useAppStore((s) => s.projectGroupRoots);
  const activeTabId = useAppStore((s) => s.activeWorkPanelTabId);
  const openFileInWorkPanel = useAppStore((s) => s.openFileInWorkPanel);
  const workspaceRoot = trimRoot(workspace?.path ?? "");

  const roots = useMemo(() => {
    const list: { path: string; label: string }[] = [];
    for (const raw of groupRoots) {
      const path = trimRoot(raw);
      if (!path) continue;
      if (list.some((entry) => entry.path.toLowerCase() === path.toLowerCase())) {
        continue;
      }
      list.push({ path, label: leafName(path) });
    }
    if (list.length === 0 && workspaceRoot) {
      list.push({ path: workspaceRoot, label: leafName(workspaceRoot) });
    }
    return list;
  }, [groupRoots, workspaceRoot]);

  const [pickedRoot, setPickedRoot] = useState<string | null>(null);
  const root =
    roots.find((entry) => entry.path === pickedRoot)?.path ?? roots[0]?.path ?? null;
  const isPrimary = Boolean(root && workspaceRoot && root.toLowerCase() === workspaceRoot.toLowerCase());

  const selected =
    activeTabId?.startsWith(FILE_TAB_PREFIX)
      ? activeTabId.slice(FILE_TAB_PREFIX.length)
      : null;

  const [dirs, setDirs] = useState<Record<string, DirState>>({});
  const [expanded, setExpanded] = useState<Set<string>>(new Set());

  // Root switches reset all browsing state. Guarded so it only fires on an
  // actual root change: an unconditional [root] effect also runs on the
  // StrictMode remount, wiping a tree the user had already opened.
  const prevRoot = useRef(root);
  useEffect(() => {
    if (prevRoot.current === root) return;
    prevRoot.current = root;
    setDirs({});
    setExpanded(new Set());
  }, [root]);

  // Absolute paths are accepted by fs/list for every registered group root.
  const loadDir = useCallback(
    async (rel: string) => {
      if (!root) return;
      const target = rel ? `${root}/${rel}` : root;
      try {
        const res = await api.fsList(target);
        setDirs((prev) => ({ ...prev, [rel]: { entries: res.entries } }));
      } catch {
        setDirs((prev) => ({ ...prev, [rel]: { entries: [], error: true } }));
      }
    },
    [root],
  );

  useEffect(() => {
    if (root && !dirs[""]) void loadDir("");
  }, [root, dirs, loadDir]);

  const toggleDir = useCallback(
    (rel: string) => {
      setExpanded((prev) => {
        const next = new Set(prev);
        if (next.has(rel)) {
          next.delete(rel);
        } else {
          next.add(rel);
        }
        return next;
      });
      if (!dirs[rel]) void loadDir(rel);
    },
    [dirs, loadDir],
  );

  const renderDir = (rel: string, depth: number): React.ReactNode => {
    const state = dirs[rel];
    if (!state) {
      return (
        <div
          className="file-tree-note"
          style={{ paddingLeft: 12 + depth * 14 }}
          key={`${rel}:loading`}
        >
          {t("panel.files.loading")}
        </div>
      );
    }
    if (state.entries.length === 0) {
      return (
        <div
          className="file-tree-note"
          style={{ paddingLeft: 12 + depth * 14 }}
          key={`${rel}:empty`}
        >
          {state.error ? t("panel.files.error") : t("panel.files.empty")}
        </div>
      );
    }
    return state.entries.map((entry) => {
      const childRel = rel ? `${rel}/${entry.name}` : entry.name;
      if (entry.kind === "dir") {
        const open = expanded.has(childRel);
        return (
          <div key={childRel}>
            <button
              type="button"
              className="file-tree-row"
              style={{ paddingLeft: 12 + depth * 14 }}
              onClick={() => toggleDir(childRel)}
            >
              <span className={cx("file-tree-caret", open && "open")} aria-hidden>
                <IconChevronRight size={12} />
              </span>
              <IconFolder size={14} />
              <span className="file-tree-name">{entry.name}</span>
            </button>
            {open && renderDir(childRel, depth + 1)}
          </div>
        );
      }
      // The Primary root keeps compact workspace-relative tab ids; files from
      // sibling roots open by absolute path so the viewer stays unambiguous.
      const openPath = isPrimary ? childRel : `${root}/${childRel}`;
      return (
        <button
          key={childRel}
          type="button"
          className={cx(
            "file-tree-row",
            (selected === childRel || selected === openPath) && "active",
          )}
          style={{ paddingLeft: 12 + depth * 14 + 16 }}
          onClick={() => openFileInWorkPanel(openPath)}
          title={openPath}
        >
          <IconFileText size={14} />
          <span className="file-tree-name">{entry.name}</span>
        </button>
      );
    });
  };

  if (!root) {
    return (
      <WorkTabEmpty
        icon={IconFolder}
        title={t("panel.files.noWorkspace")}
        body={t("panel.files.noWorkspaceHint")}
      />
    );
  }

  return (
    <div className="file-tree">
      {roots.length > 1 ? (
        <div
          className="file-tree-roots"
          role="tablist"
          style={{ display: "flex", flexWrap: "wrap", gap: 4, padding: "6px 8px" }}
        >
          {roots.map((entry) => (
            <button
              key={entry.path}
              type="button"
              role="tab"
              aria-selected={entry.path === root}
              className={cx("file-tree-row", entry.path === root && "active")}
              style={{ padding: "2px 8px", width: "auto", flex: "0 0 auto" }}
              title={entry.path}
              onClick={() => setPickedRoot(entry.path)}
            >
              <IconFolder size={14} />
              <span className="file-tree-name">{entry.label}</span>
            </button>
          ))}
        </div>
      ) : null}
      {renderDir("", 0)}
    </div>
  );
}
