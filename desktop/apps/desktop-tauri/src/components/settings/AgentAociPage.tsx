import { useCallback, useEffect, useState } from "react";
import { useTranslation } from "react-i18next";
import type { AociStatus } from "@pi-desktop/shared";
import { api } from "../../lib/api";
import { useAppStore } from "../../stores/app-store";
import { Button, Input, Select } from "../ui";
import { SettingsCard, SettingsRow } from "../../features/settings/primitives";

type Busy = null | "save" | "pick" | "sync" | "open" | "locale";

/**
 * Settings → Agent → Cognition index.
 *
 * This page owns configuration only: where the `aoci` binary lives and which
 * language the index files are written in. Generating an index belongs to the
 * project menu — the entries are authored per repository through the
 * project-scoped MCP server whose record this page only reports.
 */
export function AgentAociPage() {
  const { t } = useTranslation();
  const showToast = useAppStore((state) => state.showToast);
  const projectPath = useAppStore((state) => state.activeProjectPath);
  const [status, setStatus] = useState<AociStatus | null>(null);
  const [draft, setDraft] = useState("");
  const [dirty, setDirty] = useState(false);
  const [busy, setBusy] = useState<Busy>(null);
  const [error, setError] = useState<string | null>(null);

  const apply = useCallback((next: AociStatus) => {
    setStatus(next);
    setDraft(next.configuredPath ?? "");
    setDirty(false);
  }, []);

  useEffect(() => {
    let cancelled = false;
    setError(null);
    void api
      .aociStatus(projectPath)
      .then((next) => {
        if (!cancelled) apply(next);
      })
      .catch((cause) => {
        if (!cancelled) setError((cause as Error).message);
      });
    return () => {
      cancelled = true;
    };
  }, [apply, projectPath]);

  const save = async () => {
    if (busy) return;
    setBusy("save");
    setError(null);
    try {
      apply(await api.setAociPath(draft.trim(), projectPath));
      setDirty(false);
      showToast(t("settings.aoci.saved"), { variant: "success" });
    } catch (cause) {
      setError((cause as Error).message);
    } finally {
      setBusy(null);
    }
  };

  const pick = async () => {
    if (busy) return;
    setBusy("pick");
    setError(null);
    try {
      const result = await api.pickAociBinary();
      if (result.canceled || !result.path) return;
      setDraft(result.path);
      setDirty(true);
    } catch (cause) {
      setError((cause as Error).message);
    } finally {
      setBusy(null);
    }
  };

  /** Clearing the stored path is how a machine goes back to auto-detection. */
  const useAuto = async () => {
    if (busy) return;
    setBusy("save");
    setError(null);
    try {
      apply(await api.setAociPath("", projectPath));
      showToast(t("settings.aoci.saved"), { variant: "success" });
    } catch (cause) {
      setError((cause as Error).message);
    } finally {
      setBusy(null);
    }
  };

  /** Re-probe the binary, drop the version cache and clear global leftovers. */
  const resync = async () => {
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

  const changeLocale = async (locale: string) => {
    if (busy) return;
    setBusy("locale");
    setError(null);
    try {
      apply(await api.setAociLocale(locale, projectPath));
    } catch (cause) {
      setError((cause as Error).message);
    } finally {
      setBusy(null);
    }
  };

  const installed = status?.installed ?? false;
  const stateKey = !installed
    ? "uninstalled"
    : status?.versionOk
      ? "ready"
      : "oldVersion";
  const record = status?.record;

  return (
    <>
      <SettingsCard title={t("settings.aoci.statusTitle")}>
        <div className="im-channel-status">
          <span
            className={`agent-capability-badge is-status is-${
              stateKey === "ready" ? "ready" : "connecting"
            }`}
          >
            <span className="agent-capability-status-dot" aria-hidden="true" />
            {t(`settings.aoci.state.${stateKey}`)}
          </span>
          <code className="im-channel-code" title={status?.bin ?? ""}>
            {status?.bin ?? t("settings.aoci.source.none")}
          </code>
          <div className="im-channel-actions">
            <Button disabled={busy !== null} onClick={() => void resync()}>
              {busy === "sync"
                ? t("settings.aoci.rechecking")
                : t("settings.aoci.recheck")}
            </Button>
            <Button disabled={busy !== null} onClick={() => void openPanel()}>
              {t("settings.aoci.openPanel")}
            </Button>
          </div>
        </div>

        <SettingsRow
          wide
          title={t("settings.aoci.binaryLabel")}
          description={t("settings.aoci.binaryHint", {
            source: t(`settings.aoci.source.${status?.source ?? "none"}`),
          })}
        >
          <div className="aoci-path">
            <Input
              value={draft}
              placeholder={t("settings.aoci.binaryPlaceholder")}
              onChange={(event) => {
                setDraft(event.target.value);
                setDirty(true);
              }}
              spellCheck={false}
              aria-label={t("settings.aoci.binaryLabel")}
            />
            <Button disabled={busy !== null} onClick={() => void pick()}>
              {t("settings.aoci.chooseBinary")}
            </Button>
            <Button
              variant="primary"
              disabled={busy !== null || !dirty}
              onClick={() => void save()}
            >
              {t("settings.aoci.save")}
            </Button>
            <Button
              disabled={busy !== null || !status?.configuredPath}
              onClick={() => void useAuto()}
            >
              {t("settings.aoci.useAuto")}
            </Button>
          </div>
        </SettingsRow>

        <SettingsRow title={t("settings.aoci.versionLabel")}>
          <code className="im-channel-code" title={status?.detail ?? ""}>
            {status?.version ?? status?.detail ?? "—"}
          </code>
        </SettingsRow>

        {error ? <p className="settings-row-desc is-error">{error}</p> : null}
      </SettingsCard>

      <SettingsCard title={t("settings.aoci.localeLabel")}>
        <SettingsRow
          title={t("settings.aoci.localeLabel")}
          description={t("settings.aoci.localeHint")}
        >
          <Select
            value={status?.locale ?? ""}
            disabled={busy !== null}
            aria-label={t("settings.aoci.localeLabel")}
            onChange={(event) => void changeLocale(event.target.value)}
          >
            <option value="">{t("settings.aoci.localeAuto")}</option>
            <option value="zh-CN">{t("settings.aoci.localeZh")}</option>
            <option value="en-US">{t("settings.aoci.localeEn")}</option>
          </Select>
        </SettingsRow>
      </SettingsCard>

      <SettingsCard title={t("settings.aoci.recordLabel")}>
        {!projectPath ? (
          <p className="settings-row-desc">{t("settings.aoci.noProject")}</p>
        ) : record ? (
          <>
            <SettingsRow title={t("settings.aoci.recordCommand")}>
              <code className="im-channel-code" title={record.command ?? ""}>
                {record.command ?? "—"}
              </code>
            </SettingsRow>
            <SettingsRow title={t("settings.aoci.recordArgs")}>
              <code
                className="im-channel-code"
                title={(record.args ?? []).join(" ")}
              >
                {(record.args ?? []).join(" ") || "—"}
              </code>
            </SettingsRow>
            <SettingsRow title={t("settings.aoci.recordLevel")}>
              <code className="im-channel-code">
                {record.level ?? "project"} · {projectPath}
              </code>
            </SettingsRow>
          </>
        ) : (
          <p className="settings-row-desc">{t("settings.aoci.notRegistered")}</p>
        )}
        <p className="settings-row-desc">{t("settings.aoci.toolsHint")}</p>
        <p className="settings-row-desc">{t("settings.aoci.projectScopeOnly")}</p>
        <p className="settings-row-desc">{t("settings.aoci.hostFilesNote")}</p>
      </SettingsCard>

      <SettingsCard>
        <p className="settings-row-desc">{t("settings.aoci.description")}</p>
      </SettingsCard>
    </>
  );
}