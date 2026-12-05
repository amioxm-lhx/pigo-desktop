import { useCallback, useEffect, useMemo, useRef, useState } from "react";
import {
  applyCompletion,
  compareMatches,
  detectTrigger,
  fileReferenceLabel,
  formatCommandInsert,
  formatFileInsert,
  fuzzyMatchCommand,
  fuzzyMatchPath,
  selectBestMatches,
  type ComposerCommand,
  type ComposerTrigger,
  type FsIndexEntry,
  type FuzzyMatch,
} from "@pi-desktop/shared";
import { api } from "../lib/api";
import { useAppStore } from "../stores/app-store";
import { buildCommandRows, type AutocompleteItem } from "./command-tree";

// Re-exported for the autocomplete panel and its consumers.
export type { AutocompleteItem } from "./command-tree";

/**
 * Composer autocomplete state machine (D123–D125): trigger detection over
 * draft+cursor, lazily fetched command/file sources, local fuzzy filtering,
 * and insert-on-accept. IME freezing and key routing live in the Composer;
 * this hook only refuses to update while `composing` is true.
 */

const MAX_FILE_ITEMS = 50;
const SOURCE_TTL_MS = 10_000;

// AutocompleteItem and the namespace tree live in ./command-tree so the
// grouping logic is unit-testable without a React renderer.

/** Module-level TTL caches so re-triggering stays IPC-free. */
let commandsCache: { key: string; at: number; commands: ComposerCommand[] } | null =
  null;
let filesCache: {
  key: string;
  at: number;
  entries: FsIndexEntry[];
  truncated: boolean;
} | null = null;

const COMMAND_GROUP_ORDER = {
  template: 0,
  builtin: 1,
  plugin: 2,
  extension: 3,
  skill: 4,
} as const;

function filterCommands(
  commands: ComposerCommand[],
  query: string,
): AutocompleteItem[] {
  const matched: Array<{
    command: ComposerCommand;
    match: FuzzyMatch;
    sortText: string;
  }> = [];
  for (const command of commands) {
    const byName = fuzzyMatchCommand(query, command.name);
    if (byName) {
      matched.push({ command, match: byName, sortText: command.name });
      continue;
    }
    // Title/description hits keep the row findable, without name highlights.
    const byTitle =
      fuzzyMatchCommand(query, command.title) ??
      (command.description
        ? fuzzyMatchCommand(query, command.description)
        : null);
    if (byTitle) {
      matched.push({
        command,
        match: { score: Math.max(0, byTitle.score - 20), ranges: [] },
        sortText: command.name,
      });
    }
  }
  matched.sort((a, b) => {
    const groupDelta =
      COMMAND_GROUP_ORDER[a.command.kind] - COMMAND_GROUP_ORDER[b.command.kind];
    if (groupDelta !== 0) return groupDelta;
    return compareMatches(
      { score: a.match.score, text: a.sortText },
      { score: b.match.score, text: b.sortText },
    );
  });
  return matched.map(({ command, match }) => ({
    kind: "command",
    command,
    match,
    label: command.name,
    labelRanges: match.ranges,
    depth: 0,
  }));
}

// Namespace grouping lives in ./command-tree.ts (pure, unit-tested).

/**
 * File mode paints the workspace as a directory tree instead of one flat list.
 * A query without "/" fuzzy-matches every path and keeps each hit's ancestor
 * directories as context rows, so two identically named leaves stay
 * distinguishable by nesting. A query with "/" scopes to the typed directory
 * (accepting a directory inserts `@dir/`), and only that level's direct
 * children are listed — drilling down instead of dumping the whole subtree.
 */
type FileRow = {
  kind: "path";
  /** Original entry: `path` is root-relative, `root` is the absolute root. */
  entry: FsIndexEntry;
  /** Root-prefixed navigation path, so sibling roots never collide. */
  display: string;
  match: FuzzyMatch;
  depth: number;
  matched: boolean;
};

function trimRoot(path: string): string {
  return path.replace(/\\/g, "/").replace(/\/+$/, "");
}

/** Root identity key: one distinct root is one absolute path, never a label. */
function rootKey(root: string): string {
  return trimRoot(root).toLowerCase();
}

/** Leaf folder name, the default root prefix in the menu ("demo2"). */
function rootLabel(root: string): string {
  const normalized = trimRoot(root);
  const at = normalized.lastIndexOf("/");
  return at < 0 ? normalized : normalized.slice(at + 1) || normalized;
}

/** Last `count` path segments, or the whole path when it is shorter. */
function tailSegments(path: string, count: number): string {
  const normalized = trimRoot(path);
  const segments = normalized.split("/");
  return count >= segments.length ? normalized : segments.slice(-count).join("/");
}

/**
 * One display label per registered root, keyed by the full root path.
 *
 * The leaf folder name is the default prefix, but two roots can end with the
 * same name (`a/src` and `b/src`). Deduping roots on that label would silently
 * merge two distinct roots, so colliding roots grow a parent segment
 * ("b/src") until every label is unique. Root identity itself is always the
 * full normalized path.
 */
function buildRootLabels(roots: Iterable<string>): Map<string, string> {
  const paths = new Map<string, string>();
  for (const root of roots) {
    const key = rootKey(root);
    if (key) paths.set(key, trimRoot(root));
  }
  const labels = new Map<string, string>();
  const maxDepth = Math.max(
    1,
    ...[...paths.values()].map((path) => path.split("/").length),
  );
  let pending = [...paths.entries()];
  for (let depth = 1; depth <= maxDepth && pending.length > 0; depth += 1) {
    const buckets = new Map<string, Array<[string, string]>>();
    for (const [key, path] of pending) {
      const candidate = tailSegments(path, depth);
      const bucket = buckets.get(candidate.toLowerCase());
      if (bucket) bucket.push([key, path]);
      else buckets.set(candidate.toLowerCase(), [[key, path]]);
    }
    const next: Array<[string, string]> = [];
    for (const members of buckets.values()) {
      if (members.length === 1) {
        const [key, path] = members[0];
        labels.set(key, tailSegments(path, depth));
        continue;
      }
      next.push(...members);
    }
    pending = next;
  }
  // Anything still pending differs only by spelling; the full path stays
  // unique, so use it rather than dropping a root.
  for (const [key, path] of pending) labels.set(key, path);
  return labels;
}

/** None of the menu's paths may carry native separators or a leading slash. */
function normalizeRelPath(path: string): string {
  return path.replace(/\\/g, "/").replace(/^\/+/, "");
}

/**
 * What the menu shows and navigates by: "<root label>/<root-relative path>".
 * A logical project's roots are separate directories, so without the prefix a
 * file reachable from two roots would render as one indistinguishable row.
 */
function displayPath(entry: FsIndexEntry, labels: Map<string, string>): string {
  const label = labels.get(rootKey(entry.root)) ?? rootLabel(entry.root);
  const path = normalizeRelPath(entry.path);
  return path ? `${label}/${path}` : label;
}

function parentPath(path: string): string {
  const at = path.lastIndexOf("/");
  return at < 0 ? "" : path.slice(0, at);
}

function leafPath(path: string): string {
  return path.slice(path.lastIndexOf("/") + 1);
}

/** Tree preorder: parent before child, directories before files, then A→Z. */
function compareFileRows(left: FileRow, right: FileRow): number {
  const leftParent = parentPath(left.display).toLowerCase();
  const rightParent = parentPath(right.display).toLowerCase();
  if (leftParent !== rightParent) return leftParent < rightParent ? -1 : 1;
  if (left.entry.kind !== right.entry.kind) {
    return left.entry.kind === "dir" ? -1 : 1;
  }
  const leftLeaf = leafPath(left.display).toLowerCase();
  const rightLeaf = leafPath(right.display).toLowerCase();
  return leftLeaf < rightLeaf ? -1 : leftLeaf > rightLeaf ? 1 : 0;
}

function selectScopedRows(
  entries: FsIndexEntry[],
  scope: string,
  filter: string,
  labels: Map<string, string>,
): FileRow[] {
  const lowered = scope.toLowerCase();
  const rows: FileRow[] = [];
  for (const entry of entries) {
    const display = displayPath(entry, labels);
    if (!display.toLowerCase().startsWith(lowered)) continue;
    // Direct children only: everything below this level comes from drilling.
    if (display.slice(scope.length).includes("/")) continue;
    const match = fuzzyMatchPath(filter, display, entry.kind);
    if (!match) continue;
    rows.push({
      kind: "path",
      entry,
      display,
      match,
      depth: display.split("/").length - 1,
      matched: true,
    });
  }
  return rows.sort(compareFileRows).slice(0, MAX_FILE_ITEMS);
}

/**
 * A bare "@" opens on the registered roots themselves. The index holds file
 * entries, not the roots, so these rows are synthesized from `entry.root`;
 * accepting one types `@<label>/` and drills into that root.
 *
 * Roots are deduped by their full path, so two roots sharing a folder name
 * stay two rows with distinct labels.
 */
function selectRootRows(entries: FsIndexEntry[]): FileRow[] {
  const seen = new Map<string, FsIndexEntry>();
  for (const entry of entries) {
    const key = rootKey(entry.root);
    if (key && !seen.has(key)) {
      seen.set(key, { path: "", root: entry.root, kind: "dir" });
    }
  }
  const roots = [...seen.values()];
  const labels = buildRootLabels(roots.map((entry) => entry.root));
  return roots
    .sort((left, right) =>
      left.root < right.root ? -1 : left.root > right.root ? 1 : 0,
    )
    .map((entry) => ({
      kind: "path" as const,
      entry,
      display: labels.get(rootKey(entry.root)) ?? rootLabel(entry.root),
      match: { score: 0, ranges: [] },
      depth: 0,
      matched: true,
    }));
}

function selectGlobalRows(
  entries: FsIndexEntry[],
  query: string,
  labels: Map<string, string>,
): FileRow[] {
  const matched: Array<{
    entry: FsIndexEntry;
    display: string;
    match: FuzzyMatch;
  }> = [];
  for (const entry of entries) {
    const display = displayPath(entry, labels);
    const match = fuzzyMatchPath(query, display, entry.kind);
    if (match) matched.push({ entry, display, match });
  }
  // The index can hold thousands of entries while the menu shows at most
  // MAX_FILE_ITEMS, so only the bounded top slice is ever ordered.
  const best = selectBestMatches(
    matched,
    MAX_FILE_ITEMS,
    ({ display, match }) => ({ score: match.score, text: display }),
  );

  const rows = new Map<string, FileRow>();
  for (const { entry, display, match } of best) {
    const segments = display.split("/");
    for (let index = 1; index < segments.length; index += 1) {
      const ancestor = segments.slice(0, index).join("/");
      if (rows.has(ancestor)) continue;
      rows.set(ancestor, {
        kind: "path",
        entry: { path: "", root: entry.root, kind: "dir" },
        display: ancestor,
        match: { score: 0, ranges: [] },
        depth: index - 1,
        matched: false,
      });
    }
    // A matched directory replaces the context row an earlier hit created.
    rows.set(display, {
      kind: "path",
      entry,
      display,
      match,
      depth: segments.length - 1,
      matched: true,
    });
  }
  return [...rows.values()].sort(compareFileRows);
}

function selectFileRows(entries: FsIndexEntry[], query: string): AutocompleteItem[] {
  const normalized = query.replace(/\\/g, "/").replace(/^\/+/, "");
  const slash = normalized.lastIndexOf("/");
  // One label table per render keeps sibling roots distinguishable and is
  // shared by every branch below, so a root always renders the same prefix.
  const labels = buildRootLabels(entries.map((entry) => entry.root));
  if (slash >= 0) {
    return selectScopedRows(
      entries,
      normalized.slice(0, slash + 1),
      normalized.slice(slash + 1),
      labels,
    );
  }
  // A bare "@" opens on the registered roots, not on every indexed file.
  if (normalized === "") return selectRootRows(entries);
  return selectGlobalRows(entries, normalized, labels);
}

/**
 * The prompt-facing path for an accepted file.
 *
 * Relative references resolve against the session's primary root only, so a
 * file under any other registered root must be named by absolute path —
 * otherwise the agent would look for it inside the primary root and miss.
 */
function referencePath(entry: FsIndexEntry, primaryRoot: string): string {
  const path = normalizeRelPath(entry.path);
  if (rootKey(entry.root) === rootKey(primaryRoot)) return path;
  return `${trimRoot(entry.root)}/${path}`;
}

/**
 * Resolve a typed "/name" against the merged command and skill list at send
 * time (builtin/plugin dispatch and skill validation); templates and unknown
 * names return as-is/null and stay on the prompt path. Reuses the menu's TTL
 * cache when warm.
 */
export async function resolveComposerCommand(
  name: string,
): Promise<ComposerCommand | null> {
  const key = useAppStore.getState().workspace?.path ?? "";
  if (
    !commandsCache ||
    commandsCache.key !== key ||
    Date.now() - commandsCache.at > SOURCE_TTL_MS
  ) {
    try {
      const res = await api.composerCommands();
      commandsCache = { key, at: Date.now(), commands: res.commands };
    } catch {
      return null;
    }
  }
  return commandsCache.commands.find((c) => c.name === name) ?? null;
}

export function useComposerAutocomplete({
  value,
  cursor,
  composing,
  enabled,
}: {
  value: string;
  cursor: number;
  composing: boolean;
  enabled: boolean;
}) {
  const workspaceKey = useAppStore((s) => s.workspace?.path ?? "");
  const hasWorkspace = workspaceKey !== "";
  const [commands, setCommands] = useState<ComposerCommand[] | null>(null);
  const [files, setFiles] = useState<{
    entries: FsIndexEntry[];
    truncated: boolean;
  } | null>(null);
  const [highlight, setHighlight] = useState(0);
  const [dismissedKey, setDismissedKey] = useState<string | null>(null);
  /** Manual expand/collapse choices, keyed by "<kind>:<namespace>". */
  const [groupOverrides, setGroupOverrides] = useState<Record<string, boolean>>({});
  const frozenRef = useRef<ComposerTrigger | null>(null);

  const liveTrigger = useMemo(
    () => (enabled ? detectTrigger(value, cursor) : null),
    [enabled, value, cursor],
  );
  // During IME composition the menu freezes: no opening, closing, or
  // re-filtering until compositionend re-evaluates (D125).
  const trigger = composing ? frozenRef.current : liveTrigger;
  useEffect(() => {
    if (!composing) frozenRef.current = liveTrigger;
  }, [composing, liveTrigger]);

  const triggerKey = trigger ? `${trigger.mode}:${trigger.tokenStart}` : null;
  const dismissed = triggerKey !== null && triggerKey === dismissedKey;

  // Escape-dismissal clears once the trigger token goes away.
  useEffect(() => {
    if (dismissedKey && triggerKey !== dismissedKey) setDismissedKey(null);
  }, [triggerKey, dismissedKey]);

  // Lazy source fetch with a short TTL, keyed by workspace.
  useEffect(() => {
    if (!trigger || dismissed) return;
    const now = Date.now();
    if (trigger.mode === "slash") {
      if (
        commandsCache &&
        commandsCache.key === workspaceKey &&
        now - commandsCache.at < SOURCE_TTL_MS
      ) {
        setCommands(commandsCache.commands);
        return;
      }
      let cancelled = false;
      void api
        .composerCommands()
        .then((res) => {
          commandsCache = { key: workspaceKey, at: Date.now(), commands: res.commands };
          if (!cancelled) setCommands(res.commands);
        })
        .catch(() => {
          if (!cancelled) setCommands([]);
        });
      return () => {
        cancelled = true;
      };
    }
    if (!hasWorkspace) {
      setFiles({ entries: [], truncated: false });
      return;
    }
    if (
      filesCache &&
      filesCache.key === workspaceKey &&
      now - filesCache.at < SOURCE_TTL_MS
    ) {
      setFiles({ entries: filesCache.entries, truncated: filesCache.truncated });
      return;
    }
    let cancelled = false;
    void api
      .fsIndex()
      .then((res) => {
        filesCache = {
          key: workspaceKey,
          at: Date.now(),
          entries: res.entries,
          truncated: res.truncated,
        };
        if (!cancelled) setFiles({ entries: res.entries, truncated: res.truncated });
      })
      .catch(() => {
        if (!cancelled) setFiles({ entries: [], truncated: false });
      });
    return () => {
      cancelled = true;
    };
  }, [trigger?.mode, dismissed, workspaceKey, hasWorkspace]);

  const items = useMemo<AutocompleteItem[]>(() => {
    if (!trigger || dismissed) return [];
    if (trigger.mode === "slash") {
      const base = commands ? filterCommands(commands, trigger.query) : [];
      return buildCommandRows(base, trigger.query, groupOverrides);
    }
    return files ? selectFileRows(files.entries, trigger.query) : [];
  }, [trigger, dismissed, commands, files, groupOverrides]);

  const sourceReady =
    !!trigger &&
    (trigger.mode === "slash" ? commands !== null : files !== null);
  const open = !!trigger && !dismissed && sourceReady;

  // New query, mode or freshly loaded source restarts keyboard navigation at
  // the top hit — never on a context ancestor or a namespace header that
  // exists only to paint the tree. Expanding/collapsing a group deliberately
  // does NOT reset the highlight: the group row keeps its index.
  const itemsRef = useRef(items);
  itemsRef.current = items;
  const itemsKey = trigger ? `${trigger.mode}:${trigger.query}` : "";
  useEffect(() => {
    const current = itemsRef.current;
    const firstHit = current.findIndex(
      (item) => item.kind === "command" || item.matched,
    );
    setHighlight(firstHit < 0 ? 0 : firstHit);
    // A new query starts a fresh tree; forget manual expand/collapse choices.
    setGroupOverrides((prev) => (Object.keys(prev).length > 0 ? {} : prev));
  }, [itemsKey, sourceReady]);

  const close = useCallback(() => {
    if (triggerKey) setDismissedKey(triggerKey);
  }, [triggerKey]);

  const accept = useCallback(
    (
      index: number,
    ):
      | {
          value: string;
          cursor: number;
          fileReference?: { path: string; name: string };
        }
      | null => {
      if (!trigger) return null;
      const item = items[index];
      if (!item || item.kind === "group") return null;
      if (item.kind === "path" && item.entry.kind === "file") {
        return {
          ...applyCompletion(value, trigger, ""),
          fileReference: {
            path: referencePath(item.entry, workspaceKey),
            name: fileReferenceLabel(item.display),
          },
        };
      }
      const insert =
        item.kind === "command"
          ? formatCommandInsert(item.command.name)
          : formatFileInsert(item.display, item.entry.kind);
      return applyCompletion(value, trigger, insert);
    },
    [trigger, items, value, workspaceKey],
  );

  /** Enter / click on a namespace header expands or collapses it in place. */
  const toggleGroup = useCallback(
    (index: number) => {
      const item = items[index];
      if (!item || item.kind !== "group") return;
      setHighlight(index);
      setGroupOverrides((prev) => ({ ...prev, [item.key]: !item.expanded }));
    },
    [items],
  );

  /** ArrowRight / ArrowLeft drive the tree. Returns true when consumed. */
  const handleTreeKey = useCallback(
    (key: "ArrowLeft" | "ArrowRight"): boolean => {
      const item = items[highlight];
      if (!item) return false;
      if (key === "ArrowRight") {
        if (item.kind !== "group") return false;
        if (!item.expanded) {
          setGroupOverrides((prev) => ({ ...prev, [item.key]: true }));
          return true;
        }
        if (items[highlight + 1]?.kind === "command") {
          setHighlight(highlight + 1);
          return true;
        }
        return false;
      }
      if (item.kind === "group" && item.expanded) {
        setGroupOverrides((prev) => ({ ...prev, [item.key]: false }));
        return true;
      }
      if (item.kind === "command" && item.depth > 0) {
        // Walk back to the namespace header and collapse it.
        for (let i = highlight - 1; i >= 0; i -= 1) {
          const parent = items[i];
          if (parent?.kind === "group") {
            setGroupOverrides((prev) => ({ ...prev, [parent.key]: false }));
            setHighlight(i);
            return true;
          }
        }
      }
      return false;
    },
    [items, highlight],
  );

  const highlightIsGroup = open && items[highlight]?.kind === "group";

  return {
    open,
    mode: open && trigger ? trigger.mode : null,
    query: open && trigger ? trigger.query : "",
    items: open ? items : [],
    hasItems: open && items.length > 0,
    highlight,
    highlightIsGroup,
    setHighlight,
    truncated: open && trigger?.mode === "file" ? (files?.truncated ?? false) : false,
    noWorkspace: open && trigger?.mode === "file" && !hasWorkspace,
    close,
    accept,
    toggleGroup,
    handleTreeKey,
  };
}
