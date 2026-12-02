/**
 * Visual unit graph for Repo Wiki (P2).
 *
 * Pure SVG + deterministic layout — no chart library, no canvas, no worker.
 * Nodes are directory units laid out by their path depth (x) and root/group
 * order (y), so even a build with zero resolved import edges still renders a
 * readable project tree. Backend edges (`imports` / `shared_file`) are drawn
 * as curves; parent/child directory relations are derived locally as light
 * dashed guides and can be toggled off.
 */
import { useMemo, useState } from "react";
import type { RepoWikiGraph, RepoWikiGraphNode } from "../../lib/repowiki";
import { cx } from "../ui";

type Placed = {
  node: RepoWikiGraphNode;
  x: number;
  y: number;
  rootIndex: number;
};

type DrawnEdge = {
  key: string;
  from: Placed;
  to: Placed;
  kind: "imports" | "shared_file" | "tree";
};

const MAX_NODES = 120;
const NODE_W = 138;
const NODE_H = 26;
const COL_GAP = 54;
const ROW_GAP = 12;
const PAD = 16;
const ROW_H = NODE_H + ROW_GAP;
const COL_W = NODE_W + COL_GAP;

/** Depth of a `dir:a/b/c` unit id; `dir:.` is the root. */
function unitDepth(unitId: string): number {
  const path = unitId.replace(/^dir:/, "");
  if (!path || path === ".") return 0;
  return path.split("/").filter(Boolean).length;
}

/** Parent unit id, or null when this is already the root unit. */
function parentUnitId(unitId: string): string | null {
  const path = unitId.replace(/^dir:/, "");
  if (!path || path === ".") return null;
  const parts = path.split("/").filter(Boolean);
  parts.pop();
  return "dir:" + (parts.length ? parts.join("/") : ".");
}

function shortLabel(node: RepoWikiGraphNode): string {
  const label = node.title || node.unitId;
  return label.length > 18 ? label.slice(0, 17) + "…" : label;
}

function layout(graph: RepoWikiGraph): {
  nodes: Placed[];
  edges: DrawnEdge[];
  width: number;
  height: number;
  truncated: number;
  rootLabels: string[];
} {
  const all = graph.nodes ?? [];
  const visible = all.slice(0, MAX_NODES);
  const truncated = Math.max(0, all.length - visible.length);

  // Stable roots order and index for colour classes.
  const rootLabels: string[] = [];
  const rootIndexOf = new Map<string, number>();
  for (const node of visible) {
    if (!rootIndexOf.has(node.root)) {
      rootIndexOf.set(node.root, rootLabels.length);
      rootLabels.push(node.root);
    }
  }

  // One horizontal band per root; within a band, nodes are placed by depth
  // (column) and their order in that depth (row). This is deterministic and
  // never produces overlapping boxes.
  const byRoot = new Map<string, RepoWikiGraphNode[]>();
  for (const node of visible) {
    const list = byRoot.get(node.root) ?? [];
    list.push(node);
    byRoot.set(node.root, list);
  }

  const placed = new Map<string, Placed>();
  let rowCursor = 0;
  let maxLayer = 0;
  for (const [root, list] of byRoot) {
    const rootIndex = rootIndexOf.get(root) ?? 0;
    const sorted = [...list].sort((a, b) => {
      const dl = unitDepth(a.unitId) - unitDepth(b.unitId);
      return dl !== 0 ? dl : a.unitId.localeCompare(b.unitId);
    });
    const perLayer = new Map<number, number>();
    for (const node of sorted) {
      const layer = unitDepth(node.unitId);
      maxLayer = Math.max(maxLayer, layer);
      const row = rowCursor + (perLayer.get(layer) ?? 0);
      perLayer.set(layer, (perLayer.get(layer) ?? 0) + 1);
      placed.set(node.id, {
        node,
        x: PAD + layer * COL_W,
        y: PAD + row * ROW_H,
        rootIndex,
      });
    }
    const tallest = Math.max(0, ...perLayer.values());
    rowCursor += tallest + 1; // one blank row between roots
  }

  const width = PAD * 2 + (maxLayer + 1) * COL_W;
  const height = PAD * 2 + Math.max(1, rowCursor) * ROW_H;

  const edges: DrawnEdge[] = [];
  const seen = new Set<string>();
  for (const edge of graph.edges ?? []) {
    const from = placed.get(edge.from);
    const to = placed.get(edge.to);
    if (!from || !to || from === to) continue;
    const key = `${edge.from}=>${edge.to}:${edge.type}`;
    if (seen.has(key)) continue;
    seen.add(key);
    edges.push({
      key,
      from,
      to,
      kind: edge.type === "shared_file" ? "shared_file" : "imports",
    });
  }

  // Directory containment is derived from the unit ids themselves, so the
  // graph stays meaningful when exact Go imports were unavailable at build
  // time (degraded / offline builds).
  for (const p of placed.values()) {
    const parent = parentUnitId(p.node.unitId);
    if (!parent) continue;
    // Node ids are "<root hash>::<unit id>", not the canonical root path.
    // Resolve the parent by unitId within the same root band instead.
    let from: Placed | undefined;
    for (const candidate of placed.values()) {
      if (
        candidate.rootIndex === p.rootIndex &&
        candidate.node.unitId === parent
      ) {
        from = candidate;
        break;
      }
    }
    if (!from) continue;
    const key = `${from.node.id}=>${p.node.id}:tree`;
    if (seen.has(key)) continue;
    seen.add(key);
    edges.push({ key, from, to: p, kind: "tree" });
  }

  return { nodes: [...placed.values()], edges, width, height, truncated, rootLabels };
}

function edgePath(edge: DrawnEdge): string {
  const x1 = edge.from.x + NODE_W;
  const y1 = edge.from.y + NODE_H / 2;
  const x2 = edge.to.x;
  const y2 = edge.to.y + NODE_H / 2;
  const bend = Math.max(24, Math.abs(x2 - x1) * 0.45);
  // Back-edges (right-to-left) get a wider arc so they stay visible.
  const c1 = x1 + (x2 >= x1 ? bend : bend + 30);
  const c2 = x2 - (x2 >= x1 ? bend : bend + 30);
  return `M ${x1} ${y1} C ${c1} ${y1}, ${c2} ${y2}, ${x2} ${y2}`;
}

export function RepoWikiGraphView({
  graph,
  onSelectUnit,
}: {
  graph: RepoWikiGraph | null;
  onSelectUnit?: (unitId: string) => void;
}) {
  const [scale, setScale] = useState(1);
  const [showTree, setShowTree] = useState(true);
  const [hovered, setHovered] = useState("");
  const [selected, setSelected] = useState("");

  const model = useMemo(() => (graph ? layout(graph) : null), [graph]);

  if (!graph || !model || model.nodes.length === 0) {
    return (
      <div className="rwg-empty repo-wiki-empty">
        No unit graph yet. Build the index, then reload.
      </div>
    );
  }

  const visibleEdges = model.edges.filter(
    (edge) => showTree || edge.kind !== "tree",
  );
  const importCount = model.edges.filter((e) => e.kind === "imports").length;
  const sharedCount = model.edges.filter((e) => e.kind === "shared_file").length;
  const treeCount = model.edges.filter((e) => e.kind === "tree").length;

  return (
    <div className="rwg">
      <div className="rwg-toolbar">
        <span className="rwg-count">
          {model.nodes.length} units · {importCount} imports · {sharedCount}{" "}
          shared · {treeCount} directories
          {model.truncated > 0
            ? ` · showing first ${MAX_NODES} of ${model.nodes.length + model.truncated}`
            : ""}
        </span>
        <div className="rwg-controls">
          <label className="rwg-toggle">
            <input
              type="checkbox"
              checked={showTree}
              onChange={(event) => setShowTree(event.target.checked)}
            />
            tree
          </label>
          <button
            type="button"
            className="repo-wiki-btn"
            onClick={() => setScale((value) => Math.max(0.5, +(value - 0.25).toFixed(2)))}
            title="Zoom out"
          >
            −
          </button>
          <span className="rwg-scale">{Math.round(scale * 100)}%</span>
          <button
            type="button"
            className="repo-wiki-btn"
            onClick={() => setScale((value) => Math.min(2, +(value + 0.25).toFixed(2)))}
            title="Zoom in"
          >
            +
          </button>
        </div>
      </div>

      <div className="rwg-legend">
        <span className="rwg-legend-item">
          <i className="rwg-line is-imports" /> imports
        </span>
        <span className="rwg-legend-item">
          <i className="rwg-line is-shared" /> shared file (cross-root)
        </span>
        <span className="rwg-legend-item">
          <i className="rwg-line is-tree" /> directory
        </span>
        {model.rootLabels.length > 1 ? (
          <span className="rwg-legend-item">colour = root</span>
        ) : null}
      </div>

      <div className="rwg-canvas">
        <svg
          width={model.width * scale}
          height={model.height * scale}
          viewBox={`0 0 ${model.width} ${model.height}`}
          role="img"
          aria-label="Repo Wiki unit dependency graph"
        >
          {visibleEdges.map((edge) => {
            const active =
              hovered === edge.from.node.id || hovered === edge.to.node.id;
            return (
              <path
                key={edge.key}
                d={edgePath(edge)}
                className={cx(
                  "rwg-edge",
                  `is-${edge.kind}`,
                  active && "is-active",
                )}
              />
            );
          })}
          {model.nodes.map((p) => (
            <g
              key={p.node.id}
              className={cx(
                "rwg-node",
                `rwg-root-${p.rootIndex % 4}`,
                hovered === p.node.id && "is-hovered",
                selected === p.node.id && "is-selected",
              )}
              onMouseEnter={() => setHovered(p.node.id)}
              onMouseLeave={() => setHovered("")}
              onClick={() => {
                setSelected(p.node.id);
                onSelectUnit?.(p.node.unitId);
              }}
            >
              <title>{`${p.node.unitId}\n${p.node.title}\n${p.node.root}`}</title>
              <rect
                x={p.x}
                y={p.y}
                width={NODE_W}
                height={NODE_H}
                rx={5}
                ry={5}
              />
              <text x={p.x + 8} y={p.y + NODE_H / 2 + 3.5}>
                {shortLabel(p.node)}
              </text>
            </g>
          ))}
        </svg>
      </div>
      <div className="rwg-hint">
        Click a unit to open its structure card. Hover to highlight its edges.
      </div>
    </div>
  );
}
