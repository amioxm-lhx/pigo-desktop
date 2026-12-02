import { useCallback, useEffect, useMemo, useRef, useState } from "react";
import type { ProviderPublic } from "@pi-desktop/shared";
import { api } from "../../lib/api";
import { useAppStore } from "../../stores/app-store";
import {
  cardBody,
  type RepoWikiCard,
  type RepoWikiCardSummary,
  type RepoWikiEvidence,
  type RepoWikiSearchHit,
  type RepoWikiStatus,
} from "../../lib/repowiki";
import {
  IconBookOpen,
  IconDatabase,
  IconDownload,
  IconPlay,
  IconRefresh,
  IconSearch,
} from "../icons";
import { cx } from "../ui";
import { RepoWikiExtras } from "./RepoWikiExtras";

type BuildEvent = {
  type?: string;
  root?: string;
  code?: string;
  message?: string;
  stage?: string;
  done?: number;
  total?: number;
};

function messageOf(error: unknown): string {
  return error instanceof Error ? error.message : String(error);
}

function confidenceLabel(value: string | undefined): string {
  if (!value) return "overview";
  return value;
}

/**
 * Minimal Repo Wiki panel (plan §12 P0-d): status, unit/card list, search,
 * card detail and evidence jumps. Deliberately read-only — builds and MCP
 * registration are explicit user actions.
 */
export function RepoWikiTab() {
  const workspace = useAppStore((s) => s.workspace);
  const groupRoots = useAppStore((s) => s.projectGroupRoots);

  const roots = useMemo(() => {
    const raw = groupRoots.length
      ? groupRoots
      : workspace?.path
        ? [workspace.path]
        : [];
    const normalized = raw
      .filter((value): value is string => typeof value === "string" && value.trim() !== "")
      .map((value) => value.replaceAll("\\", "/").replace(/\/+$/, ""));
    return [...new Set(normalized)];
  }, [groupRoots, workspace?.path]);

  const [status, setStatus] = useState<RepoWikiStatus | null>(null);
  const [items, setItems] = useState<RepoWikiCardSummary[]>([]);
  const [query, setQuery] = useState("");
  const [hits, setHits] = useState<RepoWikiSearchHit[]>([]);
  const [selected, setSelected] = useState<RepoWikiCard | null>(null);
  const [brief, setBrief] = useState("");
  const [events, setEvents] = useState<BuildEvent[]>([]);
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState("");
  // Semantic cards are strictly opt-in: provider + privacy consent + budget.
  const [providers, setProviders] = useState<ProviderPublic[]>([]);
  const [providerId, setProviderId] = useState("");
  const [modelId, setModelId] = useState("");
  const [semantic, setSemantic] = useState(false);
  const [consent, setConsent] = useState(false);
  const [maxTokens, setMaxTokens] = useState("20000");
  const chosenProvider = useMemo(
    () => providers.find((provider) => provider.id === providerId),
    [providers, providerId],
  );
  // Semantic cards send source snippets off-box, so the build stays blocked
  // until the user ticks consent — surface that up front instead of letting
  // the click fail with an error banner.
  const consentMissing = semantic && !consent;
  const providerMissing = semantic && !providerId;
  const semanticBlocked = consentMissing || providerMissing;
  // Bumped after a build so the P1/P2 extras re-read the new generation.
  const [revision, setRevision] = useState(0);
  const searchTimer = useRef<number | null>(null);

  const refresh = useCallback(async () => {
    if (roots.length === 0) {
      setError("Open a project first — Repo Wiki needs at least one root.");
      return;
    }
    setBusy(true);
    setError("");
    try {
      const [nextStatus, list, nextBrief] = await Promise.all([
        api.repowikiStatus({ roots }),
        api.repowikiList({ roots }).catch(() => ({ items: [], total: 0 })),
        api.repowikiBrief({ roots }).catch(() => null),
      ]);
      setStatus(nextStatus);
      setItems(list.items ?? []);
      setBrief(nextBrief?.brief ?? "");
    } catch (cause) {
      setError(messageOf(cause));
    } finally {
      setBusy(false);
    }
  }, [roots]);

  useEffect(() => {
    void refresh();
  }, [refresh]);

  useEffect(() => {
    void api
      .listProviders()
      .then(({ providers }) => {
        const usable = providers.filter(
          (provider) => provider.hasSecret || provider.hasOauth || provider.authKind === "none",
        );
        setProviders(usable);
        const first = usable[0];
        if (!first) return;
        setProviderId((current) => current || first.id);
        setModelId(
          (current) => current || first.models?.[0]?.id || first.defaultModelId || "",
        );
      })
      .catch(() => undefined);
  }, []);

  const chooseProvider = (id: string) => {
    setProviderId(id);
    const next = providers.find((provider) => provider.id === id);
    setModelId(next?.models?.[0]?.id ?? next?.defaultModelId ?? "");
  };

  useEffect(() => api.onRepoWikiBuild((event) => {
    setEvents((previous) => [...previous.slice(-49), (event ?? {}) as BuildEvent]);
  }), []);

  // Debounced search: one short-lived child process per settled keystroke
  // burst, never one per character (plan §13 "no per-keystroke process storm").
  useEffect(() => {
    if (searchTimer.current !== null) window.clearTimeout(searchTimer.current);
    const term = query.trim();
    if (!term || roots.length === 0) {
      setHits([]);
      return;
    }
    searchTimer.current = window.setTimeout(() => {
      void api
        .repowikiSearch({ roots, query: term })
        .then((result) => setHits(result.hits ?? []))
        .catch((cause) => setError(messageOf(cause)));
    }, 300);
    return () => {
      if (searchTimer.current !== null) window.clearTimeout(searchTimer.current);
    };
  }, [query, roots]);

  const openCard = useCallback(
    async (unit: string) => {
      if (!unit || roots.length === 0) return;
      try {
        setSelected(await api.repowikiCard({ roots, unit }));
      } catch (cause) {
        setError(messageOf(cause));
      }
    },
    [roots],
  );

  const build = async () => {
    if (roots.length === 0) return;
    if (semantic && !consent) {
      setError(
        "Semantic cards send bounded source snippets to the selected provider. Tick the consent box first.",
      );
      return;
    }
    if (semantic && !providerId) {
      setError("Configure a provider before enabling semantic cards.");
      return;
    }
    setBusy(true);
    setError("");
    try {
      await api.repowikiBuild({
        roots,
        semantic,
        privacyConsent: semantic && consent,
        providerId: semantic ? providerId : undefined,
        modelId: semantic ? modelId : undefined,
        maxTokens: semantic ? Number(maxTokens) || 0 : 0,
        noLLM: !semantic,
      });
      await api.repowikiRefresh({ roots, projectPath: roots[0] });
      setRevision((value) => value + 1);
      await refresh();
    } catch (cause) {
      const text = messageOf(cause);
      // A user-initiated cancel is a normal stop, not a build failure.
      if (!text.toLowerCase().includes("cancelled")) setError(text);
    } finally {
      setBusy(false);
    }
  };

  const cancelBuild = async () => {
    if (roots.length === 0) return;
    try {
      await api.repowikiCancel({ roots });
    } catch (cause) {
      setError(messageOf(cause));
    }
  };

  const registerMcp = async () => {
    if (roots.length === 0) return;
    setBusy(true);
    try {
      await api.repowikiRegisterMcp({ roots, projectPath: roots[0] });
    } catch (cause) {
      setError(messageOf(cause));
    } finally {
      setBusy(false);
    }
  };

  const exportCards = async () => {
    if (roots.length === 0) return;
    const out = window.prompt("Export Repo Wiki cards to (absolute directory):");
    if (!out?.trim()) return;
    setBusy(true);
    try {
      const result = await api.repowikiExport({ roots, out: out.trim() });
      setEvents((previous) => [
        ...previous.slice(-49),
        { type: "export", message: `wrote ${result.files} files to ${result.out}` },
      ]);
    } catch (cause) {
      setError(messageOf(cause));
    } finally {
      setBusy(false);
    }
  };

  const openEvidence = (evidence: RepoWikiEvidence) => {
    if (!evidence.path) return;
    void api
      .filesOpenAtLine({
        path: evidence.path,
        root: roots[0],
        startLine: evidence.start_line,
        endLine: evidence.end_line,
      })
      .catch((cause) => setError(messageOf(cause)));
  };

  const body = cardBody(selected);
  const evidence = selected?.evidence?.length
    ? selected.evidence
    : (body.evidence ?? []);
  const listed = query.trim() ? hits : items;

  return (
    <div className="repo-wiki">
      <header className="repo-wiki-header">
        <div className="repo-wiki-title">
          <IconBookOpen size={15} />
          <span>Repo Wiki</span>
          {status?.built ? (
            <span className={cx("repo-wiki-badge", "is-ok")}>
              build #{status.buildId ?? "?"} · {status.cards ?? 0} cards
            </span>
          ) : (
            <span className="repo-wiki-badge">not built</span>
          )}
        </div>
        <div className="repo-wiki-actions">
          <button
            type="button"
            className="repo-wiki-btn"
            disabled={busy || roots.length === 0 || semanticBlocked}
            onClick={() => void build()}
            title={
              consentMissing
                ? "Tick the consent box to build with semantic cards"
                : providerMissing
                  ? "Select a provider to build with semantic cards"
                  : semantic
                    ? "Build structure cards, then enrich them with the selected provider"
                    : "Build structure cards (no LLM)"
            }
          >
            <IconPlay size={13} /> Build
          </button>
          <button
            type="button"
            className="repo-wiki-btn"
            disabled={!busy || roots.length === 0}
            onClick={() => void cancelBuild()}
            title="Stop the running build (releases the root lock)"
          >
            Cancel
          </button>
          <button
            type="button"
            className="repo-wiki-btn"
            disabled={busy || roots.length === 0}
            onClick={() => void refresh()}
            title="Refresh status and brief"
          >
            <IconRefresh size={13} /> Refresh
          </button>
          <button
            type="button"
            className="repo-wiki-btn"
            disabled={busy || roots.length === 0}
            onClick={() => void registerMcp()}
            title="Register the Repo Wiki MCP server for this project"
          >
            <IconDatabase size={13} /> MCP
          </button>
          <button
            type="button"
            className="repo-wiki-btn"
            disabled={busy || roots.length === 0}
            onClick={() => void exportCards()}
            title="Export cards to a directory"
          >
            <IconDownload size={13} /> Export
          </button>
        </div>
        <div className="repo-wiki-semantic">
          <label className="repo-wiki-check">
            <input
              type="checkbox"
              checked={semantic}
              disabled={busy}
              onChange={(event) => setSemantic(event.target.checked)}
            />
            Semantic cards
          </label>
          {semantic && (
            <>
              <select
                value={providerId}
                disabled={busy || providers.length === 0}
                onChange={(event) => chooseProvider(event.target.value)}
                title="Provider used only for Repo Wiki semantic cards"
              >
                {providers.length === 0 && <option value="">No provider</option>}
                {providers.map((provider) => (
                  <option key={provider.id} value={provider.id}>
                    {provider.name}
                  </option>
                ))}
              </select>
              <select
                value={modelId}
                disabled={busy || !chosenProvider}
                onChange={(event) => setModelId(event.target.value)}
                title="Model used only for Repo Wiki semantic cards"
              >
                {(chosenProvider?.models ?? []).map((model) => (
                  <option key={model.id} value={model.id}>
                    {model.alias ?? model.id}
                  </option>
                ))}
              </select>
              <label className={cx("repo-wiki-check", consentMissing && "is-required")}>
                <input
                  type="checkbox"
                  checked={consent}
                  disabled={busy}
                  onChange={(event) => setConsent(event.target.checked)}
                />
                I consent to sending bounded snippets
              </label>
              {consentMissing || providerMissing ? (
                <span className="repo-wiki-semantic-hint" role="status">
                  {consentMissing
                    ? "Tick consent to enable Build"
                    : "Select a provider to enable Build"}
                </span>
              ) : null}
              <input
                type="number"
                min={0}
                step={1000}
                value={maxTokens}
                disabled={busy}
                onChange={(event) => setMaxTokens(event.target.value)}
                title="Token budget (0 = unlimited)"
              />
            </>
          )}
        </div>
      </header>

      <div className="repo-wiki-roots" title={roots.join("\n")}>
        {roots.length === 0
          ? "No project root"
          : roots.length === 1
            ? roots[0]
            : `${roots.length} roots · ${roots[0]} …`}
      </div>

      {status?.built ? (
        <div className="repo-wiki-stats">
          <span>units {status.units ?? 0}</span>
          <span>coverage {Math.round((status.coverage ?? 0) * 100)}%</span>
          <span>confidence {confidenceLabel(status.confidence)}</span>
          <span>stale {status.stale ?? 0}</span>
        </div>
      ) : null}

      <div className="repo-wiki-search">
        <IconSearch size={14} />
        <input
          type="search"
          value={query}
          placeholder="Search structure cards…"
          onChange={(event) => setQuery(event.target.value)}
          aria-label="Search Repo Wiki cards"
        />
      </div>

      {error ? <div className="repo-wiki-error">{error}</div> : null}

      <div className="repo-wiki-columns">
        <div className="repo-wiki-list" role="list">
          {listed.length === 0 ? (
            <div className="repo-wiki-empty">
              {query.trim()
                ? "No hits. Try a shorter Chinese phrase or a symbol name."
                : status?.built
                  ? "No cards yet."
                  : "Build the index to see structure cards."}
            </div>
          ) : (
            listed.map((row) => (
              <button
                key={row.id ?? row.cardId ?? row.unitId}
                type="button"
                role="listitem"
                className={cx(
                  "repo-wiki-row",
                  selected?.unitId === row.unitId && "is-active",
                )}
                onClick={() => void openCard(row.unitId || row.cardId || row.id)}
              >
                <span className="repo-wiki-row-title">{row.title}</span>
                <span className="repo-wiki-row-meta">
                  {row.type} · {confidenceLabel(row.confidence)}
                </span>
              </button>
            ))
          )}
        </div>

        <div className="repo-wiki-detail">
          {!selected ? (
            <div className="repo-wiki-empty">
              Select a card to see its summary, dependencies and evidence.
            </div>
          ) : (
            <>
              <div className="repo-wiki-card-head">
                <div className="repo-wiki-card-title">{selected.title}</div>
                <div className="repo-wiki-row-meta">
                  {selected.type} · {confidenceLabel(selected.confidence)} ·{" "}
                  {selected.engine || "go/ast"}
                </div>
              </div>
              {selected.summary ? (
                <p className="repo-wiki-summary">{selected.summary}</p>
              ) : null}
              {selected.overlay ? (
                <section className="repo-wiki-overlay">
                  <h4>
                    User overlay
                    {selected.overlayStale ? (
                      <span className="repo-wiki-badge is-warn">needs review</span>
                    ) : null}
                  </h4>
                  <pre>{selected.overlay}</pre>
                </section>
              ) : null}
              {body.responsibilities?.length ? (
                <section>
                  <h4>Responsibilities</h4>
                  <ul>
                    {body.responsibilities.map((line, index) => (
                      <li key={index}>{line}</li>
                    ))}
                  </ul>
                </section>
              ) : null}
              {body.dependencies?.length ? (
                <section>
                  <h4>Dependencies</h4>
                  <ul>
                    {body.dependencies.map((line, index) => (
                      <li key={index}>{line}</li>
                    ))}
                  </ul>
                </section>
              ) : null}
              <section>
                <h4>Evidence</h4>
                {evidence.length === 0 ? (
                  <div className="repo-wiki-empty">No evidence recorded.</div>
                ) : (
                  evidence.map((item, index) => (
                    <button
                      key={`${item.path}-${item.start_line}-${index}`}
                      type="button"
                      className="repo-wiki-evidence"
                      onClick={() => openEvidence(item)}
                      title="Open the file at this line"
                    >
                      <span className="repo-wiki-evidence-path">{item.path}</span>
                      <span className="repo-wiki-evidence-line">
                        L{item.start_line}
                        {item.end_line > item.start_line ? `-${item.end_line}` : ""}
                      </span>
                      {item.quote ? (
                        <span className="repo-wiki-evidence-quote">{item.quote}</span>
                      ) : null}
                    </button>
                  ))
                )}
              </section>
            </>
          )}
        </div>
      </div>

      {/* Lower zone has its own scrollbar so the card list and card detail
          above keep independent scroll positions. */}
      <div className="repo-wiki-lower">
        <RepoWikiExtras
          roots={roots}
          revision={revision}
          activeUnit={selected?.unitId}
          onSelectUnit={(unit) => void openCard(unit)}
        />

        {brief ? (
          <details className="repo-wiki-brief">
            <summary>Session brief (workspaceBrief)</summary>
            <pre>{brief}</pre>
          </details>
        ) : null}

        {events.length > 0 ? (
          <details className="repo-wiki-events">
            <summary>Build events ({events.length})</summary>
            <div className="repo-wiki-event-list">
              {events.map((event, index) => (
                <div key={index} className="repo-wiki-event">
                  <span className={cx("repo-wiki-event-type", `is-${event.type ?? "info"}`)}>
                    {event.type ?? "info"}
                  </span>
                  <span>
                    {event.stage ?? event.code ?? ""}{" "}
                    {event.message ?? ""}
                    {event.done !== undefined && event.total !== undefined
                      ? ` ${event.done}/${event.total}`
                      : ""}
                  </span>
                </div>
              ))}
            </div>
          </details>
        ) : null}
      </div>
    </div>
  );
}
