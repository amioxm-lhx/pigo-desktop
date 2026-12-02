/**
 * P1/P2 extras for the Repo Wiki Work Panel: guide pages, cross-root graph,
 * build jobs and overlay editing.
 *
 * Kept in a separate component so the P0 panel (status/list/search/card/
 * evidence) stays unchanged. All channels are shell-owned `pigo repowiki`
 * invocations — no host-core proxy rows and no credentials reach the renderer.
 */
import { useCallback, useEffect, useState } from "react";
import { api } from "../../lib/api";
import type {
  RepoWikiGuidePage,
  RepoWikiGraph,
  RepoWikiJob,
  RepoWikiOverlay,
} from "../../lib/repowiki";
import { Markdown } from "../Markdown";
import { IconBookOpen, IconDownload, IconRefresh } from "../icons";
import { cx } from "../ui";
import { RepoWikiGraphView } from "./RepoWikiGraphView";

function messageOf(error: unknown): string {
  return error instanceof Error ? error.message : String(error);
}

type Props = {
  roots: string[];
  /** Bumped by the parent after a build so extras re-read the new generation. */
  revision: number;
  /** Selected unit id, used by the overlay editor. */
  activeUnit?: string;
  /** Clicking a graph node opens the matching structure card. */
  onSelectUnit?: (unitId: string) => void;
};

export function RepoWikiExtras({
  roots,
  revision,
  activeUnit,
  onSelectUnit,
}: Props) {
  const [pages, setPages] = useState<RepoWikiGuidePage[]>([]);
  const [guideSlug, setGuideSlug] = useState("");
  const [guideBody, setGuideBody] = useState("");
  const [graph, setGraph] = useState<RepoWikiGraph | null>(null);
  const [graphStats, setGraphStats] = useState("");
  const [jobs, setJobs] = useState<RepoWikiJob[]>([]);
  const [overlays, setOverlays] = useState<RepoWikiOverlay[]>([]);
  const [stale, setStale] = useState<string[]>([]);
  const [overlayText, setOverlayText] = useState("");
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState("");
  // Open by default: the visual graph and guides are the point of the tab, so
  // they must not hide behind an extra disclosure click.
  const [open, setOpen] = useState(true);

  const refresh = useCallback(async () => {
    if (roots.length === 0) return;
    setBusy(true);
    setError("");
    try {
      const [guideList, graphResult, jobList, overlayList, staleList] =
        await Promise.all([
          api.repowikiGuideList({ roots }).catch(() => ({ pages: [] })),
          api.repowikiGraph({ roots }).catch(() => null),
          api.repowikiJobs({ roots }).catch(() => ({ jobs: [] })),
          api.repowikiOverlays({ roots }).catch(() => ({ overlays: [] })),
          api.repowikiOverlayStale({ roots }).catch(() => ({ overlays: [], stale: [] })),
        ]);
      setPages(guideList.pages ?? []);
      setGraph(graphResult?.graph ?? null);
      setGraphStats(graphResult?.stats ?? (graphResult?.graph ? "" : ""));
      setJobs(jobList.jobs ?? []);
      setOverlays(overlayList.overlays ?? []);
      setStale(staleList.stale ?? []);
      if (!guideSlug && (guideList.pages?.length ?? 0) > 0) {
        setGuideSlug(guideList.pages[0].slug);
      }
    } catch (cause) {
      setError(messageOf(cause));
    } finally {
      setBusy(false);
    }
  }, [roots, guideSlug]);

  useEffect(() => {
    if (open) void refresh();
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [revision, open]);

  const loadGuide = useCallback(
    async (slug: string) => {
      if (!slug || roots.length === 0) return;
      try {
        setGuideBody((await api.repowikiGuide({ roots, slug })).body ?? "");
      } catch (cause) {
        setError(messageOf(cause));
      }
    },
    [roots],
  );

  useEffect(() => {
    if (open && guideSlug) void loadGuide(guideSlug);
  }, [open, guideSlug, loadGuide]);

  const exportGraph = async () => {
    const out = window.prompt("Export the unit graph to (absolute directory):");
    if (!out?.trim() || roots.length === 0) return;
    try {
      const result = await api.repowikiGraph({ roots, out: out.trim() });
      setGraphStats(result.stats ?? graphStats);
      setError("");
    } catch (cause) {
      setError(messageOf(cause));
    }
  };

  const saveOverlay = async () => {
    const unit = activeUnit?.trim();
    if (!unit || roots.length === 0) return;
    setBusy(true);
    try {
      await api.repowikiOverlaySet({ roots, unit, text: overlayText });
      setOverlayText("");
      await refresh();
    } catch (cause) {
      setError(messageOf(cause));
    } finally {
      setBusy(false);
    }
  };

  const deleteOverlay = async (unit: string) => {
    if (roots.length === 0) return;
    try {
      await api.repowikiOverlayDelete({ roots, unit });
      await refresh();
    } catch (cause) {
      setError(messageOf(cause));
    }
  };

  const staleSet = new Set(stale);

  return (
    <details
      className="repo-wiki-extras"
      open={open}
      onToggle={(event) => setOpen((event.currentTarget as HTMLDetailsElement).open)}
    >
      <summary className="repo-wiki-extras-summary">
        <IconBookOpen size={13} /> Guides, graph, jobs & overlays
        {stale.length > 0 ? (
          <span className="repo-wiki-badge is-warn">{stale.length} stale</span>
        ) : null}
      </summary>

      {error ? <div className="repo-wiki-error">{error}</div> : null}

      <div className="repo-wiki-extras-actions">
        <button
          type="button"
          className="repo-wiki-btn"
          disabled={busy || roots.length === 0}
          onClick={() => void refresh()}
          title="Reload guides, graph, jobs and overlays"
        >
          <IconRefresh size={12} /> Reload
        </button>
        <button
          type="button"
          className="repo-wiki-btn"
          disabled={roots.length === 0}
          onClick={() => void exportGraph()}
          title="Export graph.json to a directory"
        >
          <IconDownload size={12} /> Graph JSON
        </button>
        {graph ? (
          <span className="repo-wiki-row-meta">
            {graph.nodes.length} nodes · {graph.edges.length} edges
          </span>
        ) : null}
        {graphStats ? (
          <span className="repo-wiki-row-meta">{graphStats}</span>
        ) : null}
      </div>

      <div className="repo-wiki-extras-grid">
        <section className="repo-wiki-extras-block rwg-block">
          <h4>Unit dependency graph</h4>
          <RepoWikiGraphView graph={graph} onSelectUnit={onSelectUnit} />
        </section>

        <section className="repo-wiki-extras-block">
          <h4>Guide pages</h4>
          {pages.length === 0 ? (
            <div className="repo-wiki-empty">Build the index to generate guides.</div>
          ) : (
            <>
              <div className="repo-wiki-guide-tabs">
                {pages.map((page) => (
                  <button
                    key={page.slug}
                    type="button"
                    className={cx("repo-wiki-guide-tab", guideSlug === page.slug && "is-active")}
                    onClick={() => setGuideSlug(page.slug)}
                  >
                    {page.title}
                  </button>
                ))}
              </div>
              <div className="repo-wiki-guide-md">
                {guideBody ? (
                  <Markdown source={guideBody} renderDiagrams={false} />
                ) : (
                  <div className="repo-wiki-empty">Loading…</div>
                )}
              </div>
            </>
          )}
        </section>

        <section className="repo-wiki-extras-block">
          <h4>Build jobs</h4>
          {jobs.length === 0 ? (
            <div className="repo-wiki-empty">No jobs yet.</div>
          ) : (
            <div className="repo-wiki-job-list">
              {jobs.map((job) => (
                <div key={job.id} className="repo-wiki-job">
                  <span className="repo-wiki-row-title">{job.id}</span>
                  <span className="repo-wiki-row-meta">
                    {job.status} · {job.done}/{job.total} · {job.tokenUsed} tok
                  </span>
                </div>
              ))}
            </div>
          )}
        </section>

        <section className="repo-wiki-extras-block">
          <h4>Overlays</h4>
          <div className="repo-wiki-overlay-editor">
            <input
              type="text"
              value={overlayText}
              placeholder={
                activeUnit
                  ? `Markdown note for ${activeUnit}…`
                  : "Select a card to attach a note"
              }
              disabled={!activeUnit || roots.length === 0}
              onChange={(event) => setOverlayText(event.target.value)}
              aria-label="Overlay markdown"
            />
            <button
              type="button"
              className="repo-wiki-btn"
              disabled={!activeUnit || busy || !overlayText.trim()}
              onClick={() => void saveOverlay()}
            >
              Save
            </button>
          </div>
          {overlays.length === 0 ? (
            <div className="repo-wiki-empty">No overlays.</div>
          ) : (
            overlays.map((item) => (
              <div key={item.unitId} className="repo-wiki-job">
                <span className="repo-wiki-row-title">
                  {item.unitId}
                  {staleSet.has(item.unitId) ? (
                    <span className="repo-wiki-badge is-warn">stale</span>
                  ) : null}
                </span>
                <button
                  type="button"
                  className="repo-wiki-btn"
                  onClick={() => void deleteOverlay(item.unitId)}
                >
                  Delete
                </button>
              </div>
            ))
          )}
        </section>
      </div>
    </details>
  );
}
