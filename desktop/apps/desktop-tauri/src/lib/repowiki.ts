/**
 * Repo Wiki renderer-side types and the evidence-jump bridge (plan §9).
 *
 * The shell emits `pi-desktop/files/event/openAtLine` when an evidence row is
 * clicked. That event is a process-wide notification, so it is installed once
 * from the app root rather than from the Repo Wiki tab (which unmounts as soon
 * as the file tab takes focus).
 */
import { IPC } from "@pi-desktop/shared";
import { useSyncExternalStore } from "react";
import { useAppStore } from "../stores/app-store";
import { normalizeWorkPanelFilePath } from "./work-panel-tabs";

export type RepoWikiEvidence = {
  path: string;
  symbolKey?: string;
  start_line: number;
  end_line: number;
  quote?: string;
};

export type RepoWikiCardBody = {
  responsibilities?: string[];
  entrypoints?: string[];
  dependencies?: string[];
  constraints?: string[];
  sources?: string[];
  evidence?: RepoWikiEvidence[];
};

/** `pigo repowiki card --json` returns a persisted model.Card. */
export type RepoWikiCard = {
  id: string;
  unitId?: string;
  type: string;
  title: string;
  summary: string;
  bodyJson?: string;
  confidence?: string;
  engine?: string;
  evidence?: RepoWikiEvidence[];
  /** P1 user-authored overlay, merged by GetCard. */
  overlay?: string;
  overlayStale?: boolean;
};

export type RepoWikiStatus = {
  root?: string;
  built: boolean;
  buildId?: number;
  confidence?: string;
  capability?: string;
  coverage?: number;
  units?: number;
  cards?: number;
  stale?: number;
  schemaVer?: number;
};

export type RepoWikiCardSummary = {
  id: string;
  /** Search hits carry cardId; list rows do not. */
  cardId?: string;
  unitId: string;
  title: string;
  type: string;
  confidence: string;
};

export type RepoWikiListResult = {
  items: RepoWikiCardSummary[];
  total: number;
};

export type RepoWikiSearchHit = RepoWikiCardSummary & {
  cardId?: string;
  summary?: string;
  score?: number;
};

export type RepoWikiSearchResult = {
  hits: RepoWikiSearchHit[];
  total: number;
};

export type RepoWikiBuildResult = { ok: boolean; events: unknown[] };

export type RepoWikiBriefResult = { brief: string; bytes?: number };
export type RepoWikiExportResult = { files: number; out: string };

/** P1 guide pages (`pigo repowiki guide --json`). */
export type RepoWikiGuidePage = { slug: string; title: string };
export type RepoWikiGuideList = { pages: RepoWikiGuidePage[] };
export type RepoWikiGuideBody = { slug?: string; body: string; bytes?: number };

/** P2 cross-root unit graph (`pigo repowiki graph --json`). */
export type RepoWikiGraphNode = {
  id: string;
  root: string;
  unitId: string;
  title: string;
};
export type RepoWikiGraphEdge = { from: string; to: string; type: string };
export type RepoWikiGraph = {
  roots: string[];
  nodes: RepoWikiGraphNode[];
  edges: RepoWikiGraphEdge[];
  stats: string;
};
export type RepoWikiGraphResult = {
  graph?: RepoWikiGraph;
  file?: string;
  stats?: string;
};

/** P1 overlay / jobs. */
export type RepoWikiOverlay = {
  unitId: string;
  path: string;
  sourceHash: string;
  updatedAt: string;
};
export type RepoWikiOverlayList = { overlays: RepoWikiOverlay[]; stale?: string[] };
export type RepoWikiJob = {
  id: string;
  type: string;
  status: string;
  total: number;
  done: number;
  tokenUsed: number;
};
export type RepoWikiJobsResult = { jobs: RepoWikiJob[] };

/** Parse the card's schema-shaped body, tolerating a missing/legacy body. */
export function cardBody(card: RepoWikiCard | null): RepoWikiCardBody {
  if (!card?.bodyJson) return {};
  try {
    const parsed = JSON.parse(card.bodyJson) as RepoWikiCardBody;
    return parsed && typeof parsed === "object" ? parsed : {};
  } catch {
    return {};
  }
}

/**
 * FileViewer reveal ranges. A module-level store keeps this out of the
 * persisted app-store slice: the range is ephemeral navigation state, and a
 * nonce forces a fresh scroll even when the same evidence is clicked twice.
 */
export type RevealRange = { startLine: number; endLine: number; nonce: number };

const revealRanges = new Map<string, RevealRange>();
const revealListeners = new Set<() => void>();

export function setRevealRange(
  path: string,
  startLine: number,
  endLine: number,
): void {
  const key = normalizeWorkPanelFilePath(path);
  revealRanges.set(key, {
    startLine: Math.max(1, Math.floor(startLine) || 1),
    endLine: Math.max(1, Math.floor(endLine) || Math.floor(startLine) || 1),
    nonce: Date.now() + Math.random(),
  });
  revealListeners.forEach((listener) => listener());
}

export function useRevealRange(path: string): RevealRange | undefined {
  return useSyncExternalStore(
    (listener) => {
      revealListeners.add(listener);
      return () => {
        revealListeners.delete(listener);
      };
    },
    () => revealRanges.get(normalizeWorkPanelFilePath(path)),
  );
}

function isAbsoluteFsPath(path: string): boolean {
  return /^(?:[A-Za-z]:[\\/]|\/)/.test(path);
}

/**
 * Install the shell → renderer evidence bridge. Returns an unsubscribe
 * function so React StrictMode remounts never stack listeners.
 */
export function installRepoWikiBridge(): () => void {
  if (!window.piDesktop?.on) return () => undefined;
  return window.piDesktop.on(IPC.event.filesOpenAtLine, (payload) => {
    const event = (payload ?? {}) as {
      path?: string;
      root?: string;
      startLine?: number;
      endLine?: number;
    };
    if (!event.path) return;
    const root = (event.root ?? "").replaceAll("\\", "/").replace(/\/+$/, "");
    const path = event.path.replaceAll("\\", "/");
    const full = !isAbsoluteFsPath(path) && root ? `${root}/${path}` : path;
    const key = normalizeWorkPanelFilePath(full);
    setRevealRange(
      key,
      Number(event.startLine) || 1,
      Number(event.endLine) || Number(event.startLine) || 1,
    );
    useAppStore.getState().openFileInWorkPanel(key);
  });
}
