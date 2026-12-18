import { useCallback, useEffect, useState } from "react";
import { createPortal } from "react-dom";
import { useTranslation } from "react-i18next";
import type {
  AociInitializeResult,
  AociStatus,
  AociVerifyResult,
} from "@pi-desktop/shared";
import { api } from "../lib/api";
import { aociBuildPrompt } from "../lib/aoci-prompt";
import { useAppStore } from "../stores/app-store";
import { Button, Input, TooltipButton, cx } from "./ui";
import { IconClose } from "./icons";
import { CognitionRunResult } from "./CognitionRunResult";
import { SettingsCard, SettingsRow } from "../features/settings/primitives";

type Busy = null | "save" | "pick" | "sync" | "open" | "init" | "verify" | "build";

/** The last CLI run, so the dialog can show its steps and findings. */
type Run =
  | { kind: "initialize"; result: AociInitializeResult }
  | { kind: "verify"; result: AociVerifyResult }
  | null;

/** Which chip leads; each maps to one concrete next step. */
type Phase = "ready" | "uninstalled" | "oldVersion" | "noIndex";

function phaseOf(status: AociStatus): Phase {
  if (!status.installed) return "uninstalled";
  if (!status.versionOk) return "oldVersion";
  if (!status.projectEnabled) return "noIndex";
  return "ready";
}

/**
 * Project menu → Cognition index: the per-project entry for AOCI-CODE.
 *
 * The index is a property of one repository (its `aoci.txt` and `.aoci/`
 * live there), so the entry sits on the project row rather than in the app's
 * Settings. AOCI-CODE itself is user-installed tooling: this dialog never
 * installs, downloads or runs `init`/`scan`. It owns the one machine-wide
 * value (where the binary lives) and otherwise reports what the shell would
 * do for this project on the next launch.
 */
export function ProjectCognitionDialog({
  projectPath,
  projectName,
  onClose,
}: {
  projectPath: string;
  projectName: string;
  onClose: () => void;
}) {
  const { t, i18n } = useTranslation();
  const showToast = useAppStore((state) => state.showToast);
  const [status, setStatus] = useState<AociStatus | null>(null);
  const [draft, setDraft] = useState("");
  const [dirty, setDirty] = useState(false);
  const [busy, setBusy] = useState<Busy>(null);
  const [error, setError] = useState<string | null>(null);
  const [run, setRun] = useState<Run>(null);

  const apply = useCallback((next: AociStatus) => {
    setStatus(next);
    setDraft(next.configuredPath);
    setDirty(false);
  }, []);

  useEffect(() => {
    let cancelled = false;
    void api
      .aociStatus(projectPath)
      .then((next) => {
        if (!cancelled) apply(next);
      })
      .catch((cause: unknown) => {
        if (!cancelled) setError((cause as Error).message);
      });
    return () => {
      cancelled = true;
    };
  }, [apply, projectPath]);

  /** Save the field, or one explicit value (the picker and "auto" both do). */
  const save = useCallback(
    async (value?: string) => {
      if (busy) return;
      setBusy("save");
      setError(null);
      try {
        apply(await api.setAociPath(value ?? draft, projectPath));
        showToast(t("settings.aoci.saved"), { variant: "success" });
      } catch (cause) {
        setError((cause as Error).message);
      } finally {
        setBusy(null);
      }
    },
    [apply, busy, draft, projectPath, showToast, t],
  );

  const pick = async () => {
    if (busy) return;
    setBusy("pick");
    setError(null);
    try {
      const picked = await api.pickAociBinary();
      if (!picked.canceled && picked.path) await save(picked.path);
    } catch (cause) {
      setError((cause as Error).message);
    } finally {
      setBusy(null);
    }
  };

  // Re-probing is a separate action because the version answer is cached per
  // binary path for the process lifetime: after an upgrade the dialog must be
  // able to say "look again" without a restart.
  const recheck = async () => {
    if (busy) return;
    setBusy("sync");
    setError(null);
    try {
      apply(await api.syncAociIndex({ recheck: true, projectPath }));
    } catch (cause) {
      setError((cause as Error).message);
    } finally {
      setBusy(null);
    }
  };

  const openPanel = async () => {
    if (busy) return;
    setBusy("open");
    setError(null);
    try {
      await api.openAociPanel(projectPath);
    } catch (cause) {
      setError((cause as Error).message);
    } finally {
      setBusy(null);
    }
  };

  // The index text is written in the project's locale and lives in Git, so the
  // interface language is the closest honest default for a first `init`.
  const indexLocale = i18n.language?.toLowerCase().startsWith("zh")
    ? "zh-CN"
    : "en-US";

  /** The CLI half: skeleton and baseline. Entries are the model's job. */
  const initialize = async () => {
    if (busy) return;
    setBusy("init");
    setError(null);
    try {
      const result = await api.initializeAoci(projectPath, indexLocale);
      setRun({ kind: "initialize", result });
      apply(result.status);
      if (result.blocked === "baseline") {
        setError(t("settings.aoci.blockedBaseline"));
      }
    } catch (cause) {
      setError((cause as Error).message);
    } finally {
      setBusy(null);
    }
  };

  const verify = async () => {
    if (busy) return;
    setBusy("verify");
    setError(null);
    try {
      const result = await api.verifyAoci(projectPath);
      setRun({ kind: "verify", result });
      apply(result.status);
    } catch (cause) {
      setError((cause as Error).message);
    } finally {
      setBusy(null);
    }
  };

  /**
   * The conversation half. Entries are semantic, so only the model can author
   * them; a new session is opened with the instruction pre-filled but *not*
   * sent, so the person still decides when tokens start being spent.
   */
  const buildWithAssistant = async () => {
    if (busy) return;
    setBusy("build");
    setError(null);
    try {
      await useAppStore.getState().newSession({ projectPath });
      const sessionId = useAppStore.getState().activeSessionId;
      if (!sessionId) throw new Error(t("settings.aoci.assistantFailed"));
      useAppStore
        .getState()
        .prefillComposer(sessionId, aociBuildPrompt(i18n.language));
      onClose();
    } catch (cause) {
      setError((cause as Error).message);
      setBusy(null);
    }
  };

  const phase = status ? phaseOf(status) : "uninstalled";

  const dialog = (
    <div
      className="overlay project-create-dialog-overlay"
      role="presentation"
      onClick={(event) => {
        if (event.target === event.currentTarget && busy === null) onClose();
      }}
    >
      <div
        className="dialog project-create-dialog"
        role="dialog"
        aria-modal="true"
        aria-labelledby="project-cognition-dialog-title"
        onClick={(event) => event.stopPropagation()}
      >
        <div className="project-create-dialog-head">
          <div className="project-create-dialog-heading">
            <h2
              id="project-cognition-dialog-title"
              className="project-create-dialog-title"
            >
              {t("project.cognition")}
            </h2>
            <p className="project-edit-dialog-description">
              {projectName} · {projectPath}
            </p>
          </div>
          <TooltipButton
            type="button"
            className="project-create-dialog-close"
            tooltip={t("project.editCancel")}
            ariaLabel={t("project.editCancel")}
            onClick={onClose}
          >
            <IconClose size={17} />
          </TooltipButton>
        </div>

        <div className="project-create-dialog-content">
          {!status ? (
            <div className="im-channel-empty" role="status" aria-live="polite">
              {error ?? t("common.loading")}
            </div>
          ) : (
            <div className="settings-stack">
              <p className="settings-row-desc">{t("settings.aoci.description")}</p>

              <SettingsCard title={t("settings.aoci.statusTitle")}>
                <div className="im-channel-status">
                  <span
                    className={cx(
                      "agent-capability-badge is-status",
                      phase === "ready" && "is-ready",
                      phase === "noIndex" && "is-connecting",
                      (phase === "uninstalled" || phase === "oldVersion") &&
                        "is-failed",
                    )}
                  >
                    <span
                      className="agent-capability-status-dot"
                      aria-hidden="true"
                    />
                    {t(`settings.aoci.state.${phase}`)}
                  </span>
                  <span className="im-channel-actions">
                    <Button disabled={busy !== null} onClick={() => void recheck()}>
                      {t("settings.aoci.recheck")}
                    </Button>
                    <Button
                      variant="primary"
                      disabled={busy !== null || !status.installed}
                      onClick={() => void openPanel()}
                    >
                      {t("settings.aoci.openPanel")}
                    </Button>
                  </span>
                </div>

                <SettingsRow
                  wide
                  title={t("settings.aoci.generateTitle")}
                  description={t("settings.aoci.generateHint")}
                >
                  <div className="aoci-actions">
                    <Button
                      variant="primary"
                      disabled={
                        busy !== null ||
                        !status.installed ||
                        !status.versionOk ||
                        status.index?.baselineExists === true
                      }
                      onClick={() => void initialize()}
                    >
                      {busy === "init"
                        ? t("settings.aoci.initializing")
                        : t("settings.aoci.initialize")}
                    </Button>
                    <Button
                      disabled={busy !== null || !status.projectEnabled}
                      onClick={() => void verify()}
                    >
                      {busy === "verify"
                        ? t("settings.aoci.verifying")
                        : t("settings.aoci.verify")}
                    </Button>
                    <Button
                      disabled={busy !== null || !status.projectEnabled}
                      onClick={() => void buildWithAssistant()}
                    >
                      {t("settings.aoci.buildWithAssistant")}
                    </Button>
                  </div>
                </SettingsRow>

                {status.projectEnabled ? (
                  <p className="settings-row-desc">
                    {t("settings.aoci.buildHint")}
                  </p>
                ) : null}

                {status.index?.baselineExists ? (
                  <p className="settings-row-desc">
                    {t("settings.aoci.blockedBaseline")}
                  </p>
                ) : null}

                {busy === "init" ? (
                  <p className="settings-row-desc" role="status" aria-live="polite">
                    {t("settings.aoci.initializingHint")}
                  </p>
                ) : null}

                {run ? (
                  run.kind === "initialize" ? (
                    <CognitionRunResult
                      steps={run.result.steps}
                      estimate={run.result.estimate}
                    />
                  ) : (
                    <CognitionRunResult
                      steps={run.result.steps}
                      findings={run.result.findings}
                    />
                  )
                ) : null}

                <SettingsRow
                  wide
                  title={t("settings.aoci.binaryLabel")}
                  description={t("settings.aoci.binaryHint", {
                    source: t(`settings.aoci.source.${status.source}`),
                  })}
                >
                  <div className="aoci-path">
                    <Input
                      value={draft}
                      title={draft}
                      aria-label={t("settings.aoci.binaryLabel")}
                      placeholder={t("settings.aoci.binaryPlaceholder")}
                      onChange={(event) => {
                        setDraft(event.target.value);
                        setDirty(true);
                      }}
                    />
                    <Button disabled={busy !== null} onClick={() => void pick()}>
                      {t("settings.aoci.chooseBinary")}
                    </Button>
                    <Button
                      variant="primary"
                      disabled={busy !== null || !dirty}
                      onClick={() => void save()}
                    >
                      {t("common.save")}
                    </Button>
                    {status.configuredPath ? (
                      <Button
                        variant="ghost"
                        disabled={busy !== null}
                        onClick={() => void save("")}
                      >
                        {t("settings.aoci.useAuto")}
                      </Button>
                    ) : null}
                  </div>
                </SettingsRow>

                <SettingsRow title={t("settings.aoci.versionLabel")}>
                  <code className="im-channel-code" title={status.version ?? ""}>
                    {status.version ?? "—"}
                  </code>
                </SettingsRow>

                <SettingsRow
                  wide
                  title={t("settings.aoci.projectLabel")}
                  description={t("settings.aoci.projectHint")}
                >
                  <div className="aoci-path">
                    <code className="im-channel-code" title={projectPath}>
                      {projectPath}
                    </code>
                    <span
                      className={cx(
                        "agent-capability-badge is-status",
                        status.projectEnabled ? "is-ready" : "is-connecting",
                      )}
                    >
                      <span
                        className="agent-capability-status-dot"
                        aria-hidden="true"
                      />
                      {status.projectEnabled
                        ? t("settings.aoci.indexPresent")
                        : t("settings.aoci.indexMissing")}
                    </span>
                  </div>
                </SettingsRow>

                {status.index ? (
                  <>
                    <SettingsRow
                      wide
                      title={t("settings.aoci.indexFactsLabel")}
                      description={t("settings.aoci.indexFactsHint")}
                    >
                      <div className="aoci-facts">
                        <span className="agent-capability-badge">
                          {t("settings.aoci.entries", {
                            count: status.index.entries,
                          })}
                        </span>
                        <span
                          className={cx(
                            "agent-capability-badge",
                            status.index.baselineExists ? "is-quiet" : "is-connecting",
                          )}
                          title={status.index.baselineUpdated ?? ""}
                        >
                          {status.index.baselineExists
                            ? t("settings.aoci.baselinePresent", {
                                count: status.index.baselineFiles,
                              })
                            : t("settings.aoci.baselineMissing")}
                        </span>
                        {status.index.pending.missing > 0 ? (
                          <span className="agent-capability-badge is-connecting">
                            {t("settings.aoci.pendingMissing", {
                              count: status.index.pending.missing,
                            })}
                          </span>
                        ) : null}
                        {status.index.pending.stale > 0 ? (
                          <span className="agent-capability-badge is-connecting">
                            {t("settings.aoci.pendingStale", {
                              count: status.index.pending.stale,
                            })}
                          </span>
                        ) : null}
                        {status.index.pending.orphan > 0 ? (
                          <span className="agent-capability-badge is-connecting">
                            {t("settings.aoci.pendingOrphan", {
                              count: status.index.pending.orphan,
                            })}
                          </span>
                        ) : null}
                        {status.index.aligned !== undefined ? (
                          <span
                            className={cx(
                              "agent-capability-badge is-status",
                              status.index.aligned ? "is-ready" : "is-connecting",
                            )}
                          >
                            <span
                              className="agent-capability-status-dot"
                              aria-hidden="true"
                            />
                            {status.index.aligned
                              ? t("settings.aoci.aligned")
                              : t("settings.aoci.notAligned")}
                          </span>
                        ) : null}
                      </div>
                    </SettingsRow>

                    {status.index.nextAction ? (
                      <SettingsRow wide title={t("settings.aoci.nextActionLabel")}>
                        <code
                          className="im-channel-code"
                          title={status.index.nextAction}
                        >
                          {status.index.nextAction}
                        </code>
                      </SettingsRow>
                    ) : null}
                  </>
                ) : null}

                <SettingsRow
                  title={t("settings.aoci.recordLabel")}
                  description={t("settings.aoci.toolsHint")}
                >
                  <span
                    className={cx(
                      "agent-capability-badge is-status",
                      status.registered ? "is-ready" : "is-connecting",
                    )}
                  >
                    <span
                      className="agent-capability-status-dot"
                      aria-hidden="true"
                    />
                    {status.registered
                      ? t("settings.aoci.registered")
                      : t("settings.aoci.notRegistered")}
                  </span>
                </SettingsRow>

                {status.detail ? (
                  <ul className="im-channel-blockers">
                    <li>{status.detail}</li>
                  </ul>
                ) : null}

                {error ? (
                  <div className="im-channel-error" role="alert">
                    {error}
                  </div>
                ) : null}
              </SettingsCard>
            </div>
          )}
        </div>
      </div>
    </div>
  );

  return typeof document === "undefined"
    ? dialog
    : createPortal(dialog, document.body);
}
