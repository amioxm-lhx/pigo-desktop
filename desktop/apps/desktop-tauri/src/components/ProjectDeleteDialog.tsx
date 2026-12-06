import { useEffect, useRef, useState } from "react";
import { useTranslation } from "react-i18next";
import type { ProjectDeletePreview } from "@pi-desktop/shared";
import { api } from "../lib/api";
import { useAppStore } from "../stores/app-store";
import { Button, TooltipButton } from "./ui";
import { IconClose } from "./icons";

export type ProjectDeleteTarget = {
  name: string;
  groupId: string;
};

/**
 * Confirmation for deleting a whole project. It opens on the host's preview so
 * the user can see exactly which rows go away while the copy states plainly
 * that the folder and its files are never touched.
 */
export function ProjectDeleteDialog({
  project,
  onClose,
  onDeleted,
  onError,
}: {
  project: ProjectDeleteTarget;
  onClose: () => void;
  onDeleted: () => void;
  onError: (error: unknown) => void;
}) {
  const { t } = useTranslation();
  const deleteProject = useAppStore((state) => state.deleteProject);
  const [preview, setPreview] = useState<ProjectDeletePreview | null>(null);
  const [loading, setLoading] = useState(true);
  const [busy, setBusy] = useState(false);
  const [failed, setFailed] = useState(false);
  const busyRef = useRef(false);

  useEffect(() => {
    let cancelled = false;
    setLoading(true);
    setFailed(false);
    void api
      .previewProjectGroupDelete(project.groupId)
      .then(({ preview: result }) => {
        if (!cancelled) setPreview(result);
      })
      .catch((error) => {
        if (cancelled) return;
        setFailed(true);
        onError(error);
      })
      .finally(() => {
        if (!cancelled) setLoading(false);
      });
    return () => {
      cancelled = true;
    };
  }, [onError, project.groupId]);

  useEffect(() => {
    const previouslyFocused = document.activeElement as HTMLElement | null;
    const previousOverflow = document.body.style.overflow;
    document.body.style.overflow = "hidden";
    const onKeyDown = (event: KeyboardEvent) => {
      if (event.key === "Escape") {
        event.preventDefault();
        if (!busyRef.current) onClose();
      }
    };
    window.addEventListener("keydown", onKeyDown);
    return () => {
      window.removeEventListener("keydown", onKeyDown);
      document.body.style.overflow = previousOverflow;
      if (previouslyFocused?.isConnected) previouslyFocused.focus();
    };
  }, [onClose]);

  const running =
    (preview?.runningSessionIds.length ?? 0) > 0 ||
    (preview?.runningTaskRunIds.length ?? 0) > 0;
  const canConfirm = Boolean(preview) && !loading && !busy && !failed && !running;

  const confirm = async () => {
    if (!preview || busyRef.current || running) return;
    busyRef.current = true;
    setBusy(true);
    try {
      await deleteProject(preview.groupId);
      onDeleted();
      onClose();
    } catch (error) {
      onError(error);
    } finally {
      busyRef.current = false;
      setBusy(false);
    }
  };

  return (
    <div
      className="overlay project-create-dialog-overlay"
      role="presentation"
      onClick={(event) => {
        if (event.target === event.currentTarget && !busyRef.current) onClose();
      }}
    >
      <div
        className="dialog project-create-dialog project-delete-dialog"
        role="dialog"
        aria-modal="true"
        aria-labelledby="project-delete-dialog-title"
        onClick={(event) => event.stopPropagation()}
      >
        <div className="project-create-dialog-head">
          <div className="project-create-dialog-heading">
            <h2
              id="project-delete-dialog-title"
              className="project-create-dialog-title"
            >
              {t("project.deleteTitle", { defaultValue: "Delete project" })}
            </h2>
            <p className="project-edit-dialog-description">{project.name}</p>
          </div>
          <TooltipButton
            type="button"
            className="project-create-dialog-close"
            tooltip={t("project.deleteCancelled", { defaultValue: "Cancel" })}
            ariaLabel={t("project.deleteCancelled", { defaultValue: "Cancel" })}
            disabled={busy}
            onClick={onClose}
          >
            <IconClose size={17} />
          </TooltipButton>
        </div>

        <div className="project-create-dialog-content project-delete-content">
          {loading ? (
            <p className="project-delete-loading">
              {t("project.deleteLoading", { defaultValue: "Loading…" })}
            </p>
          ) : failed || !preview ? (
            <p className="project-delete-warning">
              {t("project.deleteFailed", {
                defaultValue: "Could not load this project.",
              })}
            </p>
          ) : (
            <>
              <p className="project-edit-dialog-description">
                {t("project.deleteDescription", {
                  defaultValue:
                    "This removes the project, its conversations, scheduled tasks and memory from the app. The folder and every file in it stay untouched.",
                })}
              </p>
              <ul className="project-delete-summary">
                <li>
                  {t("project.deleteSummary", {
                    count: preview.sessionCount,
                    defaultValue:
                      preview.sessionCount === 1
                        ? "{{count}} conversation will be deleted"
                        : "{{count}} conversations will be deleted",
                  })}
                </li>
                {preview.scheduledTaskCount > 0 ? (
                  <li>
                    {t("project.deleteTasks", {
                      count: preview.scheduledTaskCount,
                      defaultValue:
                        preview.scheduledTaskCount === 1
                          ? "{{count}} scheduled task will be deleted"
                          : "{{count}} scheduled tasks will be deleted",
                    })}
                  </li>
                ) : null}
                {preview.hasMemory || preview.hasInstructions ? (
                  <li>
                    {t("project.deleteMemoryIncluded", {
                      defaultValue:
                        "Project memory and instructions will be deleted.",
                    })}
                  </li>
                ) : null}
              </ul>
              <p className="project-delete-safe">
                {t("project.deleteFilesSafe", {
                  defaultValue:
                    "No files in the project folder will be deleted.",
                })}
              </p>
              {preview.sharedRoots.length > 0 ? (
                <p className="project-delete-shared">
                  {t("project.deleteSharedRoots", {
                    paths: preview.sharedRoots.join(", "),
                    defaultValue:
                      "These folders are also used by other projects, so they stay: {{paths}}",
                  })}
                </p>
              ) : null}
              {running ? (
                <p className="project-delete-warning" role="alert">
                  {t("project.deleteRunningBlocked", {
                    defaultValue:
                      "Stop the running work in this project before deleting it.",
                  })}
                </p>
              ) : null}
            </>
          )}
        </div>

        <div className="project-create-dialog-actions">
          <Button variant="secondary" disabled={busy} onClick={onClose}>
            {t("project.deleteCancelled", { defaultValue: "Cancel" })}
          </Button>
          <Button
            variant="primary"
            className="project-delete-confirm"
            disabled={!canConfirm}
            onClick={() => void confirm()}
          >
            {busy
              ? t("project.deleteBusy", { defaultValue: "Deleting…" })
              : t("project.deleteConfirm", { defaultValue: "Delete project" })}
          </Button>
        </div>
      </div>
    </div>
  );
}