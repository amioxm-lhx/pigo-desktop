import type {
  ComposerCommand,
  FsIndexEntry,
  FuzzyMatch,
} from "@pi-desktop/shared";

/**
 * One visible row of the composer autocomplete menu. This is the *flat,
 * visible* index: group headers occupy a real index so highlight,
 * data-ac-index and accept(index) never disagree after a fold/unfold.
 */
export type AutocompleteItem =
  | {
      kind: "command";
      command: ComposerCommand;
      match: FuzzyMatch;
      /** Visible label: the leaf name when nested under a namespace group. */
      label: string;
      /** Match ranges mapped onto `label` (full-name ranges are offset). */
      labelRanges: Array<[number, number]>;
      /** Tree depth: 0 at the root, 1 under a namespace group. */
      depth: number;
    }
  | {
      /** A collapsible namespace row for "<pluginId>/<skill>" style names. */
      kind: "group";
      /** Stable key "<kind>:<namespace>". */
      key: string;
      /** Namespace prefix without the trailing slash. */
      path: string;
      /** Number of commands under this namespace. */
      count: number;
      depth: number;
      expanded: boolean;
      commandKind: ComposerCommand["kind"];
      /** Groups carry hierarchy, they are never a direct keyboard hit. */
      matched: false;
    }
  | {
      kind: "path";
      entry: FsIndexEntry;
      /**
       * Display/navigation path: the root's leaf name followed by
       * `entry.path` ("demo2/src/foo.ts"). Tree building, fuzzy matching and
       * row labels all use this, so two identically named files under
       * different roots stay distinguishable. It is deliberately NOT the path
       * inserted into the prompt — accepting a file resolves `entry.root`.
       */
      display: string;
      match: FuzzyMatch;
      /** Nesting level in the workspace tree; the menu indents by this. */
      depth: number;
      /** False for ancestors kept only to carry directory hierarchy. */
      matched: boolean;
    };

/** A namespace is the part before the first "/" in a command name. */
export function namespaceOf(name: string): string | null {
  const at = name.indexOf("/");
  return at > 0 ? name.slice(0, at) : null;
}

/** Namespaces with at least this many members collapse into a tree row. */
export const COLLAPSE_THRESHOLD = 2;

type CommandRow = Extract<AutocompleteItem, { kind: "command" }>;

/**
 * Slash commands whose id is "<pluginId>/<skill>" (plugin skills) share a long
 * prefix and used to flood the menu with near-identical rows. Group them into
 * one collapsible namespace row: with an empty query every group is collapsed
 * so the panel stays short, while a non-empty query expands them so a search
 * hit is never hidden. The returned array is the *visible* flat list, so
 * highlight / data-ac-index / accept(index) all keep sharing one index space.
 */
export function buildCommandRows(
  items: AutocompleteItem[],
  query: string,
  overrides: Record<string, boolean>,
): AutocompleteItem[] {
  if (items.length === 0 || items.some((item) => item.kind === "path")) return items;
  const searchMode = query.trim() !== "";
  const rows: AutocompleteItem[] = [];
  let cursor = 0;
  // filterCommands already sorts by kind; keep each kind segment contiguous so
  // the "skills" / "app" group headers still appear exactly once.
  while (cursor < items.length) {
    const kind = (items[cursor] as CommandRow).command.kind;
    let end = cursor;
    while (end < items.length && (items[end] as CommandRow).command.kind === kind) {
      end += 1;
    }
    const segment = items.slice(cursor, end) as CommandRow[];
    const plain: CommandRow[] = [];
    const groups = new Map<string, CommandRow[]>();
    for (const item of segment) {
      const ns = namespaceOf(item.command.name);
      if (!ns) {
        plain.push(item);
        continue;
      }
      const key = `${kind}:${ns}`;
      const bucket = groups.get(key);
      if (bucket) bucket.push(item);
      else groups.set(key, [item]);
    }
    rows.push(...plain);
    for (const key of [...groups.keys()].sort()) {
      const bucket = groups.get(key)!;
      if (bucket.length < COLLAPSE_THRESHOLD) {
        rows.push(...bucket); // a lone command stays a normal row
        continue;
      }
      const ns = key.slice(kind.length + 1);
      const expanded = overrides[key] ?? searchMode;
      rows.push({
        kind: "group",
        key,
        path: ns,
        count: bucket.length,
        depth: 0,
        expanded,
        commandKind: kind,
        matched: false,
      });
      if (!expanded) continue;
      const offset = ns.length + 1; // "<ns>/"
      for (const item of bucket) {
        const label = item.command.name.slice(offset);
        const labelRanges = item.match.ranges
          .map(([start, stop]) => [start - offset, stop - offset] as [number, number])
          .filter(([start, stop]) => stop > 0 && start < label.length)
          .map(([start, stop]) => [
            Math.max(0, start),
            Math.min(label.length, stop),
          ] as [number, number])
          .filter(([start, stop]) => start < stop);
        rows.push({ ...item, label, labelRanges, depth: 1 });
      }
    }
    cursor = end;
  }
  return rows;
}
