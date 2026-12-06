//! Deleting a logical project (`ProjectGroupRecord`).
//!
//! A project owns its conversations, its scheduled tasks and its memory. It
//! never owns the folders it points at: those contain the user's source and the
//! files conversations produced, so this module only ever removes rows under the
//! app data directory. The split matters because `sessions.project_id` is
//! `ON DELETE SET NULL`, so deleting a `projects` row alone silently orphans
//! conversations instead of removing them; ownership is resolved explicitly
//! here (ADR 0257).
//!
//! Ordering is deliberate:
//!
//! 1. resolve the exact group and every session it owns;
//! 2. refuse while any owned session is still running;
//! 3. one transaction: purge tombstones, sessions, tasks, group memory, then
//!    the now-unreferenced `projects` rows and `currentProjectId`;
//! 4. after commit, delete transcript/scratch/review files; a file that cannot
//!    be removed keeps its tombstone so the boot sweep never resurrects it.

use anyhow::{anyhow, Result};
use rusqlite::{params, params_from_iter, OptionalExtension};
use serde::Serialize;
use serde_json::Value;
use std::collections::HashSet;

use crate::db::{
    canonical_project_path, now_ms, Database, ProjectGroupRecord, GROUP_INSTRUCTIONS_NAMESPACE,
    GROUP_MEMORY_NAMESPACE, GROUP_NAMESPACE, PROJECT_MEMORY_NAMESPACE,
};
use crate::sessions::{self, SESSION_PURGE_NAMESPACE};
use crate::transcripts;
use crate::{review, scratch};

/// What the confirmation dialog needs to explain the delete before it happens.
#[derive(Debug, Clone, Serialize)]
#[serde(rename_all = "camelCase")]
pub struct ProjectDeletePreview {
    pub group_id: String,
    pub group_name: String,
    pub primary_path: String,
    pub legacy: bool,
    /// Every root of the project.
    pub project_paths: Vec<String>,
    /// Roots another project also claims; deleting this project leaves them.
    pub shared_roots: Vec<String>,
    pub session_count: usize,
    pub scheduled_task_count: usize,
    pub has_memory: bool,
    pub has_instructions: bool,
    /// Running turns or collaboration targets; the delete is blocked while set.
    pub running_session_ids: Vec<String>,
    /// Scheduled runs that are still in flight.
    pub running_task_run_ids: Vec<String>,
}

#[derive(Debug, Clone, Serialize)]
#[serde(rename_all = "camelCase")]
pub struct ProjectDeleteResult {
    pub group_id: String,
    pub primary_path: String,
    pub session_ids: Vec<String>,
    /// `projects` rows that no longer had an owner or a reference.
    pub project_paths: Vec<String>,
    /// Roots kept because another project claims them or rows still reference
    /// them.
    pub retained_project_paths: Vec<String>,
    pub scheduled_task_ids: Vec<String>,
    /// True when the active workspace row was deleted.
    pub workspace_cleared: bool,
}

struct SessionRow {
    id: String,
    group_id: Option<String>,
    project_path: Option<String>,
}

/// Resolve the group named by `{ groupId }` (which may be a `legacy:<path>`
/// projection id) or, for compatibility, by `{ path }`.
pub fn resolve_target(db: &Database, params: &Value) -> Result<ProjectGroupRecord> {
    let groups = db.list_project_groups()?;
    if let Some(raw) = params
        .get("groupId")
        .and_then(Value::as_str)
        .map(str::trim)
        .filter(|value| !value.is_empty())
    {
        if let Some(group) = groups.iter().find(|group| group.id == raw) {
            return Ok(group.clone());
        }
        if let Some(path) = raw.strip_prefix("legacy:") {
            if let Some(group) = groups
                .iter()
                .find(|group| group.legacy && same_path(&group.primary_path, path))
            {
                return Ok(group.clone());
            }
            if let Some(group) = db.project_group_for_session(None, Some(path))? {
                return Ok(group);
            }
        }
    }
    if let Some(path) = params
        .get("path")
        .and_then(Value::as_str)
        .map(str::trim)
        .filter(|value| !value.is_empty())
    {
        if let Some(group) = db.project_group_for_session(None, Some(path))? {
            return Ok(group);
        }
    }
    Err(anyhow!("PROJECT_NOT_FOUND: project not found"))
}

fn same_path(left: &str, right: &str) -> bool {
    match (canonical_project_path(left), canonical_project_path(right)) {
        (Some(left), Some(right)) => left == right,
        _ => left == right,
    }
}

fn canonical_or_self(path: &str) -> String {
    canonical_project_path(path).unwrap_or_else(|| path.to_string())
}

/// Every session the target project owns, using the ADR 0257 containment rules.
///
/// An explicit binding to another group always wins; an unbound or dangling
/// session belongs to the target only when its folder is the primary root or an
/// exclusive root of this project. A shared root with an unbound session is
/// ambiguous and is deliberately retained.
fn owned_sessions(
    db: &Database,
    target: &ProjectGroupRecord,
    groups: &[ProjectGroupRecord],
) -> Result<Vec<SessionRow>> {
    let existing: HashSet<&str> = groups.iter().map(|group| group.id.as_str()).collect();
    let roots: HashSet<String> = target.roots.iter().map(|root| root.path.clone()).collect();
    let primary = canonical_or_self(&target.primary_path);

    let mut stmt = db.conn().prepare_cached(
        "SELECT s.id, s.group_id, p.path
         FROM sessions s LEFT JOIN projects p ON p.id = s.project_id",
    )?;
    let rows = stmt.query_map([], |row| {
        Ok(SessionRow {
            id: row.get(0)?,
            group_id: row.get(1)?,
            project_path: row.get(2)?,
        })
    })?;

    let mut owned = Vec::new();
    for row in rows {
        let row = row?;
        let binding = row
            .group_id
            .as_deref()
            .map(str::trim)
            .filter(|value| !value.is_empty());
        let bound_to_target = match binding {
            Some(binding) if binding == target.id => true,
            Some(binding) if existing.contains(binding) => false,
            // Unbound or dangling: fall through to path-based containment.
            _ => {
                let Some(path) = row.project_path.as_deref() else {
                    continue;
                };
                let path = canonical_or_self(path);
                if path == primary {
                    true
                } else if roots.contains(&path) {
                    let claimants = groups
                        .iter()
                        .filter(|group| group.roots.iter().any(|root| root.path == path))
                        .count();
                    // Only an exclusive root is safe to attribute to this
                    // project; a folder shared with another project leaves the
                    // conversation ambiguous and it must be retained.
                    claimants == 1
                } else {
                    false
                }
            }
        };
        if bound_to_target {
            owned.push(row);
        }
    }
    Ok(owned)
}

fn project_row_id(conn: &rusqlite::Connection, path: &str) -> Result<Option<i64>> {
    Ok(conn
        .prepare_cached("SELECT id FROM projects WHERE path = ?1")?
        .query_row(params![path], |row| row.get(0))
        .optional()?)
}

fn project_tasks(conn: &rusqlite::Connection, path: &str) -> Result<Vec<String>> {
    let Some(project_id) = project_row_id(conn, path)? else {
        return Ok(Vec::new());
    };
    let mut stmt = conn.prepare_cached("SELECT id FROM scheduled_tasks WHERE project_id = ?1")?;
    let rows = stmt.query_map(params![project_id], |row| row.get::<_, String>(0))?;
    Ok(rows.collect::<rusqlite::Result<Vec<_>>>()?)
}

/// Sessions whose runtime is still live, and task runs that have not finished.
///
/// A project delete must not race a running agent: the runtime would keep
/// writing into a transcript whose row is gone, and the tombstone would reject
/// every append. The user has to stop the work first.
fn blockers(
    db: &Database,
    owned_ids: &[String],
    task_ids: &[String],
) -> Result<(Vec<String>, Vec<String>)> {
    let mut session_ids: Vec<String> = Vec::new();
    let mut task_run_ids: Vec<String> = Vec::new();
    for chunk in owned_ids.chunks(500) {
        let placeholders = placeholders(chunk.len());
        let sql = format!(
            "SELECT DISTINCT session_id FROM turns
             WHERE status = 'running' AND session_id IN ({placeholders})"
        );
        let mut stmt = db.conn().prepare(&sql)?;
        let rows = stmt.query_map(params_from_iter(chunk.iter().map(String::as_str)), |row| {
            row.get::<_, String>(0)
        })?;
        for row in rows {
            push_unique(&mut session_ids, row?);
        }

        let sql = format!(
            "SELECT DISTINCT target_session_id FROM session_collaboration_messages
             WHERE status IN ('queued', 'running') AND target_session_id IN ({placeholders})"
        );
        let mut stmt = db.conn().prepare(&sql)?;
        let rows = stmt.query_map(params_from_iter(chunk.iter().map(String::as_str)), |row| {
            row.get::<_, String>(0)
        })?;
        for row in rows {
            push_unique(&mut session_ids, row?);
        }
    }
    for chunk in task_ids.chunks(500) {
        let placeholders = placeholders(chunk.len());
        let sql = format!(
            "SELECT id, session_id FROM task_runs
             WHERE status = 'running' AND task_id IN ({placeholders})"
        );
        let mut stmt = db.conn().prepare(&sql)?;
        let rows = stmt.query_map(params_from_iter(chunk.iter().map(String::as_str)), |row| {
            Ok((row.get::<_, String>(0)?, row.get::<_, Option<String>>(1)?))
        })?;
        for row in rows {
            let (run_id, session_id) = row?;
            push_unique(&mut task_run_ids, run_id);
            if let Some(session_id) = session_id {
                push_unique(&mut session_ids, session_id);
            }
        }
    }
    Ok((session_ids, task_run_ids))
}

fn push_unique(list: &mut Vec<String>, value: String) {
    if !list.iter().any(|existing| existing == &value) {
        list.push(value);
    }
}

fn placeholders(count: usize) -> String {
    std::iter::repeat_n("?", count)
        .collect::<Vec<_>>()
        .join(",")
}

fn shared_roots(groups: &[ProjectGroupRecord], target: &ProjectGroupRecord) -> Vec<String> {
    target
        .roots
        .iter()
        .map(|root| root.path.clone())
        .filter(|path| {
            groups.iter().any(|group| {
                group.id != target.id && group.roots.iter().any(|root| root.path == *path)
            })
        })
        .collect()
}

fn owned_tasks(db: &Database, target: &ProjectGroupRecord) -> Result<Vec<String>> {
    project_tasks(db.conn(), &target.primary_path)
}

pub fn preview(db: &Database, params: &Value) -> Result<ProjectDeletePreview> {
    let target = resolve_target(db, params)?;
    let groups = db.list_project_groups()?;
    let owned = owned_sessions(db, &target, &groups)?;
    let owned_ids: Vec<String> = owned.iter().map(|row| row.id.clone()).collect();
    let task_ids = owned_tasks(db, &target)?;
    let (running_session_ids, running_task_run_ids) = blockers(db, &owned_ids, &task_ids)?;
    let group_memory = if target.legacy {
        db.get_project_memory(&target.primary_path)?
    } else {
        db.get_project_group_memory(&target.id)?
    };
    let instructions = if target.legacy {
        String::new()
    } else {
        db.get_project_group_instructions(&target.id)?
    };
    Ok(ProjectDeletePreview {
        group_id: target.id.clone(),
        group_name: target.name.clone(),
        primary_path: target.primary_path.clone(),
        legacy: target.legacy,
        project_paths: target.roots.iter().map(|root| root.path.clone()).collect(),
        shared_roots: shared_roots(&groups, &target),
        session_count: owned_ids.len(),
        scheduled_task_count: task_ids.len(),
        has_memory: !group_memory.content.trim().is_empty() || group_memory.entries.is_some(),
        has_instructions: !instructions.trim().is_empty(),
        running_session_ids,
        running_task_run_ids,
    })
}

fn delete_rows(tx: &rusqlite::Transaction<'_>, table: &str, ids: &[String]) -> Result<()> {
    for chunk in ids.chunks(500) {
        let sql = format!(
            "DELETE FROM {table} WHERE id IN ({})",
            placeholders(chunk.len())
        );
        tx.execute(&sql, params_from_iter(chunk.iter().map(String::as_str)))?;
    }
    Ok(())
}

fn delete_kv(tx: &rusqlite::Transaction<'_>, namespace: &str, key: &str) -> Result<()> {
    tx.execute(
        "DELETE FROM kv WHERE ns = ?1 AND key = ?2",
        params![namespace, key],
    )?;
    Ok(())
}

fn capture_tombstones(tx: &rusqlite::Transaction<'_>, ids: &[String], now: i64) -> Result<()> {
    let mut stmt = tx.prepare_cached(
        "INSERT INTO kv (ns, key, value_json, updated_at) VALUES (?1, ?2, 'true', ?3)
         ON CONFLICT(ns, key) DO UPDATE SET
           value_json = excluded.value_json, updated_at = excluded.updated_at",
    )?;
    for id in ids {
        stmt.execute(params![SESSION_PURGE_NAMESPACE, id, now])?;
    }
    Ok(())
}

fn current_project_id(tx: &rusqlite::Transaction<'_>) -> Result<Option<i64>> {
    let raw: Option<String> = tx
        .query_row(
            "SELECT value_json FROM kv WHERE ns = 'app' AND key = 'currentProjectId'",
            [],
            |row| row.get(0),
        )
        .optional()?;
    Ok(raw.and_then(|raw| {
        serde_json::from_str::<Value>(&raw).ok().and_then(|value| {
            value
                .as_i64()
                .or_else(|| value.as_str().and_then(|text| text.parse().ok()))
        })
    }))
}

/// Delete the resolved project. Blocked while any of its work is running.
pub fn delete(db: &Database, params: &Value) -> Result<ProjectDeleteResult> {
    let target = resolve_target(db, params)?;
    let groups = db.list_project_groups()?;
    let owned = owned_sessions(db, &target, &groups)?;
    let owned_ids: Vec<String> = owned.iter().map(|row| row.id.clone()).collect();
    let task_ids = owned_tasks(db, &target)?;

    let (running_session_ids, running_task_run_ids) = blockers(db, &owned_ids, &task_ids)?;
    if !running_session_ids.is_empty() || !running_task_run_ids.is_empty() {
        let mut parts: Vec<String> = Vec::new();
        if !running_session_ids.is_empty() {
            parts.push(format!("sessions: {}", running_session_ids.join(",")));
        }
        if !running_task_run_ids.is_empty() {
            parts.push(format!("taskRuns: {}", running_task_run_ids.join(",")));
        }
        return Err(anyhow!(
            "PROJECT_HAS_RUNNING_SESSIONS: {}",
            parts.join("; ")
        ));
    }

    // Roots another project also claims keep their `projects` row regardless of
    // this project's session count.
    let shared: HashSet<String> = shared_roots(&groups, &target).into_iter().collect();
    let project_rows: Vec<(String, i64)> = {
        let mut rows = Vec::new();
        for root in &target.roots {
            if let Some(id) = project_row_id(db.conn(), &root.path)? {
                rows.push((root.path.clone(), id));
            }
        }
        rows
    };

    let now = now_ms();
    let conn = db.conn();
    let tx = conn.unchecked_transaction()?;

    let current_pid = current_project_id(&tx)?;
    capture_tombstones(&tx, &owned_ids, now)?;
    delete_rows(&tx, "sessions", &owned_ids)?;
    delete_rows(&tx, "scheduled_tasks", &task_ids)?;

    // Group context belongs to the group; legacy groups have none stored.
    if !target.legacy {
        delete_kv(&tx, GROUP_NAMESPACE, &target.id)?;
        delete_kv(&tx, GROUP_MEMORY_NAMESPACE, &target.id)?;
        delete_kv(&tx, GROUP_INSTRUCTIONS_NAMESPACE, &target.id)?;
    }

    // Path-scoped memory survives on roots another project still claims.
    for root in &target.roots {
        if shared.contains(&root.path) {
            continue;
        }
        delete_kv(&tx, PROJECT_MEMORY_NAMESPACE, &root.path)?;
    }

    let mut deleted_project_paths = Vec::new();
    let mut retained_project_paths = Vec::new();
    let mut deleted_project_ids = Vec::new();
    for (path, id) in &project_rows {
        let referenced: bool = tx.query_row(
            "SELECT EXISTS(
                SELECT 1 FROM sessions WHERE project_id = ?1
                UNION ALL
                SELECT 1 FROM scheduled_tasks WHERE project_id = ?1
             )",
            params![id],
            |row| row.get(0),
        )?;
        if shared.contains(path) || referenced {
            retained_project_paths.push(path.clone());
            continue;
        }
        tx.execute("DELETE FROM projects WHERE id = ?1", params![id])?;
        deleted_project_paths.push(path.clone());
        deleted_project_ids.push(*id);
    }

    let workspace_cleared = current_pid.is_some_and(|pid| deleted_project_ids.contains(&pid));
    if workspace_cleared {
        tx.execute(
            "DELETE FROM kv WHERE ns = 'app' AND key = 'currentProjectId'",
            [],
        )?;
    }
    tx.commit()?;

    // The rows are durable now. File cleanup is best-effort; a leftover
    // transcript keeps its tombstone so the boot sweep skips it and retries.
    for id in &owned_ids {
        sessions::invalidate_transcript_layout(id);
        transcripts::remove_session_files(db.data_dir(), id);
        scratch::remove_session_dir(db.data_dir(), id);
        review::remove_session(db.data_dir(), id);
        let gone = transcripts::transcript_path(db.data_dir(), id)
            .map(|path| !path.exists())
            .unwrap_or(false);
        if gone {
            db.kv_delete(SESSION_PURGE_NAMESPACE, id)?;
        }
    }

    Ok(ProjectDeleteResult {
        group_id: target.id,
        primary_path: target.primary_path,
        session_ids: owned_ids,
        project_paths: deleted_project_paths,
        retained_project_paths,
        scheduled_task_ids: task_ids,
        workspace_cleared,
    })
}

#[cfg(test)]
mod tests {
    use super::*;
    use crate::db::Database;
    use crate::{scheduled, sessions};
    use serde_json::json;
    use std::path::Path;

    fn setup() -> (tempfile::TempDir, Database) {
        let dir = tempfile::tempdir().unwrap();
        let db = Database::open(&dir.path().join("pi.sqlite")).unwrap();
        (dir, db)
    }

    fn folder(dir: &Path, name: &str) -> String {
        let path = dir.join(name);
        std::fs::create_dir_all(&path).unwrap();
        crate::db::canonical_project_path(&path.to_string_lossy()).unwrap()
    }

    fn session_ids(db: &Database) -> Vec<String> {
        db.conn()
            .prepare("SELECT id FROM sessions ORDER BY id")
            .unwrap()
            .query_map([], |row| row.get::<_, String>(0))
            .unwrap()
            .collect::<rusqlite::Result<Vec<_>>>()
            .unwrap()
    }

    #[test]
    fn delete_removes_owned_sessions_tasks_and_memory_but_not_files() {
        let (dir, db) = setup();
        let primary = folder(dir.path(), "primary");
        let other = folder(dir.path(), "other");
        std::fs::write(Path::new(&primary).join("main.go"), "package main").unwrap();

        let project = db
            .create_project_group("Project", std::slice::from_ref(&primary))
            .unwrap();
        let other_project = db
            .create_project_group("Other", std::slice::from_ref(&other))
            .unwrap();

        let bound = sessions::create_session(
            &db,
            Some("bound".into()),
            Some("agent".into()),
            None,
            None,
            Some(primary.clone()),
        )
        .unwrap();
        sessions::bind_session_group(&db, &bound.id, &project.id).unwrap();
        let unbound = sessions::create_session(
            &db,
            Some("unbound".into()),
            Some("agent".into()),
            None,
            None,
            Some(primary.clone()),
        )
        .unwrap();
        let kept = sessions::create_session(
            &db,
            Some("kept".into()),
            Some("agent".into()),
            None,
            None,
            Some(other.clone()),
        )
        .unwrap();
        sessions::bind_session_group(&db, &kept.id, &other_project.id).unwrap();

        let task = scheduled::create_task(
            &db,
            &json!({ "title": "nightly", "prompt": "build", "projectPath": primary }),
        )
        .unwrap();
        db.set_project_group_memory(
            &project.id,
            &json!([{ "id": "stack", "title": "Stack", "content": "Rust" }]),
        )
        .unwrap();
        db.set_project_group_instructions(&project.id, "Be careful")
            .unwrap();
        db.kv_set(
            "app",
            "currentProjectId",
            &json!(db.ensure_project(&primary, false).unwrap()),
        )
        .unwrap();

        let preview = preview(&db, &json!({ "groupId": project.id })).unwrap();
        assert_eq!(preview.session_count, 2);
        assert_eq!(preview.scheduled_task_count, 1);
        assert!(preview.has_memory);
        assert!(preview.has_instructions);
        assert!(preview.running_session_ids.is_empty());

        let deleted = delete(&db, &json!({ "groupId": project.id })).unwrap();
        assert_eq!(deleted.session_ids.len(), 2);
        assert!(deleted.session_ids.contains(&bound.id));
        assert!(deleted.session_ids.contains(&unbound.id));
        assert_eq!(deleted.scheduled_task_ids, vec![task.id.clone()]);
        assert!(deleted.project_paths.contains(&primary));
        assert!(deleted.workspace_cleared);
        assert_eq!(session_ids(&db), vec![kept.id.clone()]);
        assert!(!db
            .list_project_groups()
            .unwrap()
            .iter()
            .any(|group| group.id == project.id));
        assert!(db
            .kv_get("projectGroupMemory", &project.id)
            .unwrap()
            .is_none());
        assert!(db
            .kv_get("projectGroupInstructions", &project.id)
            .unwrap()
            .is_none());
        assert!(db.kv_get("app", "currentProjectId").unwrap().is_none());
        assert!(scheduled::get_task(&db, &task.id).unwrap().is_none());

        // The user's folder and everything conversations wrote into it stay.
        assert!(Path::new(&primary).join("main.go").exists());
    }

    #[test]
    fn delete_keeps_shared_root_and_ambiguous_unbound_session() {
        let (dir, db) = setup();
        let primary = folder(dir.path(), "primary");
        let other_primary = folder(dir.path(), "other");
        let shared = folder(dir.path(), "shared");

        let project = db
            .create_project_group("Project", &[primary.clone(), shared.clone()])
            .unwrap();
        let other_project = db
            .create_project_group("Other", &[other_primary.clone(), shared.clone()])
            .unwrap();

        // Bound to this project: deleted even though the folder is shared.
        let bound = sessions::create_session(
            &db,
            Some("bound".into()),
            Some("agent".into()),
            None,
            None,
            Some(shared.clone()),
        )
        .unwrap();
        sessions::bind_session_group(&db, &bound.id, &project.id).unwrap();
        // Unbound on the shared folder: ambiguous, so retained.
        let ambiguous = sessions::create_session(
            &db,
            Some("ambiguous".into()),
            Some("agent".into()),
            None,
            None,
            Some(shared.clone()),
        )
        .unwrap();

        let preview = preview(&db, &json!({ "groupId": project.id })).unwrap();
        assert_eq!(preview.shared_roots, vec![shared.clone()]);
        assert_eq!(preview.session_count, 1);

        let deleted = delete(&db, &json!({ "groupId": project.id })).unwrap();
        assert_eq!(deleted.session_ids, vec![bound.id]);
        assert!(deleted.retained_project_paths.contains(&shared));
        assert_eq!(session_ids(&db), vec![ambiguous.id.clone()]);
        // The shared folder keeps a projects row because the other project owns it.
        assert!(db
            .list_projects()
            .unwrap()
            .iter()
            .any(|row| Path::new(&row.path) == Path::new(&shared)));
        assert!(db
            .list_project_groups()
            .unwrap()
            .iter()
            .any(|group| group.id == other_project.id));
    }

    #[test]
    fn delete_is_blocked_while_a_session_is_running() {
        let (dir, db) = setup();
        let primary = folder(dir.path(), "primary");
        let project = db
            .create_project_group("Project", std::slice::from_ref(&primary))
            .unwrap();
        let running = sessions::create_session(
            &db,
            Some("running".into()),
            Some("agent".into()),
            None,
            None,
            Some(primary),
        )
        .unwrap();
        sessions::bind_session_group(&db, &running.id, &project.id).unwrap();
        db.conn()
            .execute(
                "INSERT INTO turns (id, session_id, status, started_at) VALUES ('t1', ?1, 'running', 1)",
                params![running.id],
            )
            .unwrap();

        let preview = preview(&db, &json!({ "groupId": project.id })).unwrap();
        assert_eq!(preview.running_session_ids, vec![running.id.clone()]);

        let error = delete(&db, &json!({ "groupId": project.id })).unwrap_err();
        assert!(error
            .to_string()
            .starts_with("PROJECT_HAS_RUNNING_SESSIONS"));
        // Nothing was touched.
        assert_eq!(session_ids(&db), vec![running.id]);
        assert!(db
            .list_project_groups()
            .unwrap()
            .iter()
            .any(|group| group.id == project.id));
    }

    #[test]
    fn delete_accepts_a_legacy_path_and_removes_the_project_row() {
        let (dir, db) = setup();
        let primary = folder(dir.path(), "legacy");
        let session = sessions::create_session(
            &db,
            Some("chat".into()),
            Some("agent".into()),
            None,
            None,
            Some(primary.clone()),
        )
        .unwrap();
        let legacy = db
            .list_project_groups()
            .unwrap()
            .into_iter()
            .find(|group| group.legacy)
            .unwrap();

        let deleted = delete(&db, &json!({ "groupId": legacy.id })).unwrap();
        assert_eq!(deleted.session_ids, vec![session.id]);
        assert!(deleted.project_paths.contains(&primary));
        assert!(db.list_projects().unwrap().is_empty());
        assert!(db.list_project_groups().unwrap().is_empty());
    }

    #[test]
    fn tombstoned_sessions_are_not_restored_from_transcripts() {
        let (dir, db) = setup();
        let primary = folder(dir.path(), "primary");
        let project = db
            .create_project_group("Project", std::slice::from_ref(&primary))
            .unwrap();
        let session = sessions::create_session(
            &db,
            Some("chat".into()),
            Some("agent".into()),
            None,
            None,
            Some(primary),
        )
        .unwrap();
        sessions::bind_session_group(&db, &session.id, &project.id).unwrap();
        delete(&db, &json!({ "groupId": project.id })).unwrap();

        // Simulate a leftover transcript: the tombstone must keep the deleted
        // session from coming back on the next boot.
        db.kv_set(SESSION_PURGE_NAMESPACE, &session.id, &json!(true))
            .unwrap();
        assert!(!sessions::restore_orphaned_session(&db, &session.id).unwrap());
        assert!(session_ids(&db).is_empty());
    }
}
