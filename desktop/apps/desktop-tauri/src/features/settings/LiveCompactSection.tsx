import { useCallback, useEffect, useState } from "react";
import { useTranslation } from "react-i18next";
import type { AppSettings, LiveCompactSettings } from "@pi-desktop/shared";
import { api } from "../../lib/api";
import { cx } from "../../components/ui";
import { SettingsCard, SettingsRow } from "./primitives";

type LiveCompactStats = {
  sessions: number;
  cuts: number;
  savedTokens: number;
  backupBytes: number;
  lastCutAt: string | null;
};

function formatBytes(bytes: number): string {
  if (bytes < 1024) return `${bytes} B`;
  if (bytes < 1024 * 1024) return `${(bytes / 1024).toFixed(1)} KB`;
  return `${(bytes / (1024 * 1024)).toFixed(1)} MB`;
}

/**
 * Optional, default-off Live Compact card on the AI settings page (ADR 0260).
 * It deliberately does not expose the auto-compaction budget knobs that D200 /
 * ADR 0061 removed.
 */
export function LiveCompactSection({
  settings,
  saveSettings,
}: {
  settings: AppSettings;
  saveSettings: (patch: Partial<AppSettings>) => Promise<void>;
}) {
  const { t } = useTranslation();
  const [stats, setStats] = useState<LiveCompactStats | null>(null);

  const loadStats = useCallback(() => {
    void api
      .liveCompactStats()
      .then(setStats)
      .catch(() => setStats(null));
  }, []);
  useEffect(() => {
    loadStats();
  }, [loadStats]);

  const live: LiveCompactSettings = settings.liveCompact ?? {};
  const enabled = live.enabled ?? false;
  const recall = live.recallTool ?? false;
  const patch = (next: LiveCompactSettings) => {
    void saveSettings({ liveCompact: { ...live, ...next } }).then(loadStats);
  };
  const statsText =
    stats && stats.cuts > 0
      ? t("settings.liveCompactStats", {
          cuts: stats.cuts,
          tokens: stats.savedTokens,
          bytes: formatBytes(stats.backupBytes),
        })
      : t("settings.liveCompactStatsEmpty");

  return (
    <SettingsCard title={t("settings.liveCompactTitle")}>
      <SettingsRow
        title={t("settings.liveCompactEnabled")}
        description={t("settings.liveCompactEnabledDesc")}
      >
        <button
          type="button"
          className={cx("settings-toggle", enabled && "on")}
          role="switch"
          aria-checked={enabled}
          aria-label={t("settings.liveCompactEnabled")}
          onClick={() => patch({ enabled: !enabled })}
        >
          <span className="settings-toggle-thumb" />
        </button>
      </SettingsRow>
      <SettingsRow
        title={t("settings.liveCompactRecall")}
        description={t("settings.liveCompactRecallDesc")}
      >
        <button
          type="button"
          className={cx("settings-toggle", recall && "on")}
          role="switch"
          aria-checked={recall}
          aria-label={t("settings.liveCompactRecall")}
          disabled={!enabled}
          onClick={() => patch({ recallTool: !recall })}
        >
          <span className="settings-toggle-thumb" />
        </button>
      </SettingsRow>
      <SettingsRow title={t("settings.liveCompactStatsTitle")}>
        <span aria-live="polite">{statsText}</span>
      </SettingsRow>
    </SettingsCard>
  );
}
