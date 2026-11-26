/**
 * Sidebar "My apps" section. Only the stock picker survives the app cleanup,
 * so this is the whole rail: one label, one row.
 */
import { useTranslation } from "react-i18next";
import { IconActivity } from "../../components/icons";
import { useAppStore } from "../../stores/app-store";

export function StockNavEntry() {
  const { t } = useTranslation();
  const page = useAppStore((s) => s.page);
  const setPage = useAppStore((s) => s.setPage);
  const active = page === "stocks";

  return (
    <div className="sidebar-apps no-drag">
      <div className="sidebar-apps-label">{t("stocks.navSection")}</div>
      <button
        type="button"
        className={"sidebar-app-row" + (active ? " on" : "")}
        data-nav="stocks"
        aria-current={active ? "page" : undefined}
        title={t("stocks.navHint")}
        onClick={() => setPage("stocks")}
      >
        <span className="sidebar-app-icon">
          <IconActivity size={13} aria-hidden />
        </span>
        <span className="sidebar-app-name">{t("stocks.nav")}</span>
        <span className="staff-dot" aria-hidden />
      </button>
    </div>
  );
}
