//! Read-only aggregate for the optional Live Compact capability (ADR 0260).
//!
//! The sidecar owns one `state.json` per session under
//! `<dataDir>/scratch/<sessionId>/live-compact/`. This module only reads the
//! stats block from those files; it never opens the backup outputs.

use serde_json::{json, Value};
use std::fs;
use std::path::Path;

/// Upper bound on scratch directories scanned for one stats call.
const MAX_SESSIONS: usize = 1000;

pub fn stats(data_dir: &Path) -> Value {
    let Ok(entries) = fs::read_dir(data_dir.join("scratch")) else {
        return summary(0, 0, 0, 0, None);
    };
    let mut sessions = 0_i64;
    let mut cuts = 0_i64;
    let mut saved_tokens = 0_i64;
    let mut backup_bytes = 0_i64;
    let mut last_cut_at: Option<String> = None;
    for entry in entries.take(MAX_SESSIONS).flatten() {
        let path = entry.path().join("live-compact").join("state.json");
        let Ok(bytes) = fs::read(&path) else { continue };
        // A damaged or foreign state file is skipped, not reported as an error.
        let Ok(state) = serde_json::from_slice::<Value>(&bytes) else {
            continue;
        };
        sessions += 1;
        let stats = state.get("stats");
        cuts += stats
            .and_then(|value| value.get("cuts"))
            .and_then(Value::as_i64)
            .or_else(|| {
                state
                    .get("cuts")
                    .and_then(Value::as_array)
                    .map(|cuts| cuts.len() as i64)
            })
            .unwrap_or(0);
        saved_tokens += stats
            .and_then(|value| value.get("savedTokens"))
            .and_then(Value::as_i64)
            .unwrap_or(0);
        backup_bytes += stats
            .and_then(|value| value.get("backupBytes"))
            .and_then(Value::as_i64)
            .unwrap_or(0);
        if let Some(at) = stats
            .and_then(|value| value.get("lastCutAt"))
            .and_then(Value::as_str)
        {
            if last_cut_at.as_deref().map_or(true, |current| at > current) {
                last_cut_at = Some(at.to_string());
            }
        }
    }
    summary(
        sessions,
        cuts,
        saved_tokens,
        backup_bytes,
        last_cut_at,
    )
}

fn summary(
    sessions: i64,
    cuts: i64,
    saved_tokens: i64,
    backup_bytes: i64,
    last_cut_at: Option<String>,
) -> Value {
    json!({
        "sessions": sessions,
        "cuts": cuts,
        "savedTokens": saved_tokens,
        "backupBytes": backup_bytes,
        "lastCutAt": last_cut_at,
    })
}

#[cfg(test)]
mod tests {
    use super::*;

    fn write_state(root: &Path, session: &str, cuts: i64, saved: i64, bytes: i64, at: &str) {
        let dir = root.join("scratch").join(session).join("live-compact");
        fs::create_dir_all(&dir).unwrap();
        fs::write(
            dir.join("state.json"),
            json!({
                "schemaVersion": 1,
                "sessionId": session,
                "cuts": [],
                "stats": {
                    "cuts": cuts,
                    "savedTokens": saved,
                    "backupBytes": bytes,
                    "lastCutAt": at,
                },
            })
            .to_string(),
        )
        .unwrap();
    }

    #[test]
    fn aggregates_two_sessions() {
        let root = std::env::temp_dir().join(format!("pigo-live-compact-stats-{}", std::process::id()));
        let _ = fs::remove_dir_all(&root);
        write_state(&root, "s1", 2, 1200, 5000, "2026-12-22T10:00:00Z");
        write_state(&root, "s2", 3, 800, 3000, "2026-12-23T09:00:00Z");
        let value = stats(&root);
        assert_eq!(value["sessions"], 2);
        assert_eq!(value["cuts"], 5);
        assert_eq!(value["savedTokens"], 2000);
        assert_eq!(value["backupBytes"], 8000);
        assert_eq!(value["lastCutAt"], "2026-12-23T09:00:00Z");
        fs::remove_dir_all(&root).unwrap();
    }

    #[test]
    fn missing_scratch_is_empty() {
        let root = std::env::temp_dir().join(format!("pigo-live-compact-empty-{}", std::process::id()));
        let _ = fs::remove_dir_all(&root);
        let value = stats(&root);
        assert_eq!(value["sessions"], 0);
        assert_eq!(value["cuts"], 0);
        assert!(value["lastCutAt"].is_null());
    }
}
