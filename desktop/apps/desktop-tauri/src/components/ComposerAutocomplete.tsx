import { useEffect, useRef } from "react";
import { useTranslation } from "react-i18next";
import type { ComposerCommand } from "@pi-desktop/shared";
import type { AutocompleteItem, useComposerAutocomplete } from "../hooks/use-composer-autocomplete";
import {
  IconBookOpen,
  IconChevronRight,
  IconFileText,
  IconFolder,
  IconPlug,
  IconSlash,
  IconSparkles,
} from "./icons";
import { AnchoredMenu } from "./settings/AnchoredMenu";

/**
 * Composer autocomplete panel (D123–D125, spec 08 §11.8): full composer
 * width above the input, focus stays in the textarea — rows accept on
 * mousedown so the caret never leaves the draft.
 */

function Highlighted({
  text,
  ranges,
}: {
  text: string;
  ranges: Array<[number, number]>;
}) {
  if (ranges.length === 0) return <>{text}</>;
  const parts: React.ReactNode[] = [];
  let at = 0;
  for (const [start, end] of ranges) {
    if (start > at) parts.push(<span key={`t${at}`}>{text.slice(at, start)}</span>);
    parts.push(
      <span key={`h${start}`} className="composer-ac-hl">
        {text.slice(start, end)}
      </span>,
    );
    at = end;
  }
  if (at < text.length) parts.push(<span key={`t${at}`}>{text.slice(at)}</span>);
  return <>{parts}</>;
}

const GROUP_KEYS: Record<ComposerCommand["kind"], string> = {
  template: "chat.slashGroupTemplates",
  builtin: "chat.slashGroupApp",
  plugin: "chat.slashGroupPlugins",
  extension: "chat.slashGroupExtensions",
  skill: "chat.slashGroupSkills",
};

function CommandIcon({ kind }: { kind: ComposerCommand["kind"] }) {
  if (kind === "template") return <IconSlash size={14} />;
  if (kind === "skill") return <IconBookOpen size={14} />;
  if (kind === "plugin" || kind === "extension") return <IconPlug size={14} />;
  return <IconSparkles size={14} />;
}

export function ComposerAutocomplete({
  anchorRef,
  ac,
  onAccept,
}: {
  anchorRef: React.RefObject<HTMLElement | null>;
  ac: ReturnType<typeof useComposerAutocomplete>;
  onAccept: (index: number) => void;
}) {
  const { t } = useTranslation();
  const listRef = useRef<HTMLDivElement>(null);

  useEffect(() => {
    if (!ac.open) return;
    listRef.current
      ?.querySelector(`[data-ac-index="${ac.highlight}"]`)
      ?.scrollIntoView({ block: "nearest" });
  }, [ac.open, ac.highlight]);

  if (!ac.open) return null;

  const renderRow = (item: AutocompleteItem, index: number) => {
    const active = index === ac.highlight;
    const rowClass = `composer-plus-item composer-ac-item ${active ? "kb-active" : ""}`;
    const commonProps = {
      key:
        item.kind === "command"
          ? `c:${item.command.kind}:${item.command.name}`
          : item.kind === "group"
            ? `g:${item.key}`
            : `p:${item.entry.path}`,
      type: "button" as const,
      role: "option" as const,
      "aria-selected": active,
      "data-ac-index": index,
      className: rowClass,
      // Mousedown keeps focus in the textarea (input-retained overlay).
      onMouseDown: (e: React.MouseEvent) => {
        e.preventDefault();
        onAccept(index);
      },
      onMouseMove: () => ac.setHighlight(index),
    };
    if (item.kind === "group") {
      // A namespace header is a real row in the flat index: Enter / click
      // toggles it instead of inserting a (non-existent) command.
      return (
        <button
          {...commonProps}
          className={`${rowClass} composer-ac-group`}
          aria-expanded={item.expanded}
          aria-label={`${item.path}/ — ${t("chat.slashGroupItems", { n: item.count })}`}
          data-ac-depth={item.depth}
          style={{ "--ac-depth": item.depth } as React.CSSProperties}
          title={item.path}
          onMouseDown={(e: React.MouseEvent) => {
            e.preventDefault();
            ac.toggleGroup(index);
          }}
        >
          <span className="composer-ac-icon composer-ac-chevron">
            <IconChevronRight size={14} />
          </span>
          <span className="composer-ac-name" title={item.path}>
            / {item.path}/
          </span>
          <span className="composer-ac-hint">
            {t("chat.slashGroupItems", { n: item.count })}
          </span>
        </button>
      );
    }
    if (item.kind === "command") {
      const nested = item.depth > 0;
      return (
        <button
          {...commonProps}
          data-ac-depth={item.depth}
          style={{ "--ac-depth": item.depth } as React.CSSProperties}
        >
          <span className="composer-ac-icon">
            <CommandIcon kind={item.command.kind} />
          </span>
          <span className="composer-ac-name" title={item.command.name}>
            {nested ? null : "/ "}
            <Highlighted text={item.label} ranges={item.labelRanges} />
          </span>
          {item.command.kind === "skill" &&
          item.command.title !== item.command.name &&
          !nested ? (
            <span className="composer-ac-hint" title={item.command.title}>
              {item.command.title}
            </span>
          ) : null}
          {item.command.argumentHint ? (
            <span className="composer-ac-hint" title={item.command.argumentHint}>
              {item.command.argumentHint}
            </span>
          ) : null}
          {item.command.description ? (
            // The row keeps one line; a hover tip carries the full text when
            // the description is longer than its share of the row.
            <span className="composer-ac-desc" title={item.command.description}>
              {item.command.description}
            </span>
          ) : null}
        </button>
      );
    }
    const isDir = item.entry.kind === "dir";
    const name = item.entry.path.split("/").pop() ?? item.entry.path;
    const displayName = `${name}${isDir ? "/" : ""}`;
    return (
      <button
        {...commonProps}
        aria-label={`${displayName} — ${item.entry.path}`}
        title={item.entry.path}
        // Rows indent by nesting level so the workspace reads as a tree; the
        // hook supplies the depth, the sheet owns the pixel rhythm.
        data-ac-depth={item.depth}
        data-ac-context={item.matched ? undefined : "true"}
        style={{ "--ac-depth": item.depth } as React.CSSProperties}
      >
        <span className="composer-ac-icon">
          {isDir ? <IconFolder size={14} /> : <IconFileText size={14} />}
        </span>
        <span className="composer-ac-name">{displayName}</span>
      </button>
    );
  };

  const rows: React.ReactNode[] = [];
  let lastGroup: string | null = null;
  ac.items.forEach((item, index) => {
    // Group headers follow the command kind; namespace headers carry the kind
    // of their children so a collapsed group still sits under "技能".
    const group =
      item.kind === "command"
        ? item.command.kind
        : item.kind === "group"
          ? item.commandKind
          : null;
    if (group && group !== lastGroup) {
      lastGroup = group;
      rows.push(
        <div key={`g:${group}`} className="composer-model-group-label">
          {t(GROUP_KEYS[group])}
        </div>,
      );
    }
    rows.push(renderRow(item, index));
  });

  const emptyKey =
    ac.mode === "file"
      ? ac.noWorkspace
        ? "chat.fileNoWorkspace"
        : "chat.fileEmpty"
      : "chat.slashEmpty";

  return (
    <AnchoredMenu
      className="composer-autocomplete-anchor"
      open={ac.open}
      onClose={ac.close}
      anchorRef={anchorRef}
      menuClassName="composer-autocomplete"
      label={t(ac.mode === "file" ? "chat.fileMenu" : "chat.slashMenu")}
      role="listbox"
      side="top"
      matchAnchorWidth
      initialFocus="none"
      trigger={() => null}
    >
      <div className="composer-ac-list" ref={listRef}>
        {rows.length > 0 ? (
          rows
        ) : (
          <div className="composer-model-empty">{t(emptyKey)}</div>
        )}
      </div>
      <div className="composer-ac-footer">
        <span>{t("chat.acHint")}</span>
        {ac.truncated ? (
          <span className="composer-ac-truncated">{t("chat.fileTruncated")}</span>
        ) : null}
      </div>
    </AnchoredMenu>
  );
}
