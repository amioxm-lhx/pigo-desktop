// Plugin-contributed skills (spec 07-plugins/16, ADR 0039).
//
// A plugin declares instruction documents under `contributes.skills`. They are
// catalogued here so `skills.active` can merge them with the user's own skills:
// only id/name/description/path travel to the agent, the body is read on demand
// through the `Skill` tool. A plugin contributes skills only while it is
// enabled, ready, granted `agent.prompt.inject`, and active for the session's
// project.

use super::*;

use crate::agent_capabilities::{
    capability_id, file_timestamp, parse_front_matter, path_stem_for_id, valid_capability_id,
};

/// Per-plugin cap, matching the desktop contract in ADR 0039 / spec 16.
pub(crate) const MAX_PLUGIN_SKILLS_PER_PLUGIN: usize = 32;
/// Cross-plugin cap so a catalog cannot grow without bound in the prompt.
pub(crate) const MAX_PLUGIN_SKILLS_TOTAL: usize = 128;
/// One skill document may be 128 KiB, same bound the user skill registry uses.
pub(crate) const MAX_PLUGIN_SKILL_BYTES: u64 = 128 * 1024;
/// Permission that activates `contributes.skills`.
pub(crate) const SKILL_INJECT_PERMISSION: &str = "agent.prompt.inject";

const MAX_NAME_CHARS: usize = 120;
const MAX_DESCRIPTION_CHARS: usize = 400;

/// One catalog entry resolved from a plugin manifest.
#[derive(Debug, Clone)]
pub(crate) struct PluginSkillEntry {
    /// `<pluginId>/<skillId>` — the exact id the `Skill` tool expects.
    pub id: String,
    pub name: String,
    pub description: Option<String>,
    /// Absolute on-disk path the `Skill` tool reads on demand.
    pub path: PathBuf,
    pub plugin_id: String,
    pub scope: ActivationScope,
    pub size_bytes: u64,
    pub updated_at: String,
}

fn clip(value: &str, max_chars: usize) -> String {
    let trimmed = value.trim();
    if trimmed.chars().count() <= max_chars {
        return trimmed.to_string();
    }
    trimmed.chars().take(max_chars).collect()
}

/// Resolve one manifest skill entry to its relative path and optional id.
fn skill_entry(entry: &Value) -> Option<(&str, Option<&str>)> {
    match entry {
        Value::String(path) => Some((path.as_str(), None)),
        Value::Object(map) => {
            let path = map.get("path").and_then(Value::as_str)?;
            let id = map.get("id").and_then(Value::as_str);
            Some((path, id))
        }
        _ => None,
    }
}

/// True when `file` really lives under `root` after canonicalization, which
/// closes the symlink-escape hole `safe_join` alone cannot see.
fn is_contained(root: &Path, file: &Path) -> bool {
    let Ok(root) = fs::canonicalize(root) else {
        return false;
    };
    let Ok(file) = fs::canonicalize(file) else {
        return false;
    };
    file.starts_with(root)
}

/// Parse `contributes.skills` for one plugin. Every failure is local: a broken
/// entry is skipped, never turned into an error for the caller.
pub(crate) fn collect_skill_entries(
    root: &Path,
    plugin_id: &str,
    manifest: &PluginManifest,
) -> Vec<PluginSkillEntry> {
    let Some(entries) = manifest
        .contributes
        .as_ref()
        .and_then(Value::as_object)
        .and_then(|map| map.get("skills"))
        .and_then(Value::as_array)
    else {
        return Vec::new();
    };

    let mut out: Vec<PluginSkillEntry> = Vec::new();
    let mut seen: std::collections::HashSet<String> = std::collections::HashSet::new();

    for entry in entries {
        if out.len() >= MAX_PLUGIN_SKILLS_PER_PLUGIN {
            tracing::warn!(
                plugin = plugin_id,
                limit = MAX_PLUGIN_SKILLS_PER_PLUGIN,
                "plugin declares more skills than the cap; the remainder is ignored"
            );
            break;
        }
        let Some((rel, explicit_id)) = skill_entry(entry) else {
            continue;
        };
        let Ok(path) = safe_join(root, rel) else {
            continue;
        };
        if !is_contained(root, &path) {
            tracing::warn!(plugin = plugin_id, path = %path.display(), "skill escapes the plugin root");
            continue;
        }
        let Ok(metadata) = fs::metadata(&path) else {
            continue;
        };
        if !metadata.is_file() {
            continue;
        }
        let is_markdown = path
            .extension()
            .and_then(|ext| ext.to_str())
            .is_some_and(|ext| ext.eq_ignore_ascii_case("md"));
        if !is_markdown {
            continue;
        }
        if metadata.len() > MAX_PLUGIN_SKILL_BYTES {
            tracing::warn!(
                plugin = plugin_id,
                path = %path.display(),
                "skill document exceeds the size cap"
            );
            continue;
        }
        let Ok(raw) = fs::read_to_string(&path) else {
            continue;
        };
        let (front, body) = parse_front_matter(&raw);
        if body.trim().is_empty() {
            continue;
        }
        let fallback = path_stem_for_id(&path);
        let name = clip(
            front.get("name").map(String::as_str).unwrap_or(&fallback),
            MAX_NAME_CHARS,
        );
        if name.is_empty() {
            continue;
        }
        let slug = explicit_id
            .map(sanitize_id)
            .filter(|id| valid_capability_id(id, 64))
            .unwrap_or_else(|| capability_id(&name, &path, 64));
        let id = format!("{plugin_id}/{slug}");
        if !seen.insert(id.clone()) {
            continue;
        }
        // Read the timestamp before `path` is moved into the entry below.
        let updated_at = file_timestamp(&path);
        out.push(PluginSkillEntry {
            id,
            name,
            description: front
                .get("description")
                .map(|value| clip(value, MAX_DESCRIPTION_CHARS))
                .filter(|value| !value.is_empty()),
            path,
            plugin_id: plugin_id.to_string(),
            scope: ActivationScope::default(),
            size_bytes: metadata.len(),
            updated_at,
        });
    }

    out.sort_by(|left, right| {
        left.name
            .to_lowercase()
            .cmp(&right.name.to_lowercase())
            .then(left.id.cmp(&right.id))
    });
    out
}

impl PluginManager {
    /// Effective plugin skill catalog for one session: enabled, ready, granted
    /// `agent.prompt.inject`, and active for `project`.
    pub(crate) fn active_skill_catalog(&self, project: Option<&str>) -> Vec<PluginSkillEntry> {
        let mut plugins: Vec<&PluginSummary> = self.runtime.iter().collect();
        plugins.sort_by(|left, right| left.id.cmp(&right.id));

        let mut out: Vec<PluginSkillEntry> = Vec::new();
        for plugin in plugins {
            if out.len() >= MAX_PLUGIN_SKILLS_TOTAL {
                tracing::warn!(
                    limit = MAX_PLUGIN_SKILLS_TOTAL,
                    "plugin skill catalog reached the cross-plugin cap"
                );
                break;
            }
            if !plugin.enabled
                || plugin.status != "ready"
                || !plugin
                    .permissions
                    .iter()
                    .any(|permission| permission == SKILL_INJECT_PERMISSION)
                || !plugin.scope.matches(project)
            {
                continue;
            }
            let Some(path) = plugin.path.as_deref() else {
                continue;
            };
            let root = Path::new(path);
            let manifest = match Self::read_manifest(root) {
                Ok(manifest) => manifest,
                Err(error) => {
                    tracing::warn!(
                        plugin = %plugin.id,
                        %error,
                        "plugin manifest is unreadable; its skills are skipped"
                    );
                    continue;
                }
            };
            let mut entries = collect_skill_entries(root, &plugin.id, &manifest);
            for entry in &mut entries {
                entry.scope = plugin.scope.clone();
            }
            for entry in entries {
                if out.len() >= MAX_PLUGIN_SKILLS_TOTAL {
                    break;
                }
                out.push(entry);
            }
        }
        out
    }
}

#[cfg(test)]
mod tests {
    use super::*;
    use tempfile::tempdir;

    fn manifest(id: &str, skills: Value) -> PluginManifest {
        PluginManifest {
            schema_version: 1,
            id: id.to_string(),
            name: "Plugin".into(),
            version: "1.0.0".into(),
            main: "main.js".into(),
            description: None,
            author: None,
            permissions: vec![SKILL_INJECT_PERMISSION.into()],
            contributes: Some(json!({ "skills": skills })),
            ui: None,
            fs: None,
            enabled_by_default: None,
        }
    }

    fn write_skill(root: &Path, rel: &str, body: &str) {
        let path = root.join(rel);
        if let Some(parent) = path.parent() {
            fs::create_dir_all(parent).unwrap();
        }
        fs::write(path, body).unwrap();
    }

    fn summary(id: &str, root: &Path, enabled: bool, permissions: Vec<&str>) -> PluginSummary {
        PluginSummary {
            id: id.to_string(),
            name: id.to_string(),
            version: "1.0.0".into(),
            enabled,
            scope: ActivationScope::default(),
            source: "installed".into(),
            bundled: false,
            status: "ready".into(),
            error_message: None,
            permissions: permissions.into_iter().map(str::to_string).collect(),
            path: Some(root.to_string_lossy().to_string()),
            capabilities: vec!["skills".into()],
            description: None,
            author: None,
            installed_at: None,
            updated_at: None,
            marketplace: None,
            auto_update: None,
            update_available: None,
            yanked: None,
            ui: None,
            fs: None,
            settings: Vec::new(),
        }
    }

    fn manager(runtime: Vec<PluginSummary>) -> PluginManager {
        PluginManager {
            data_dir: std::env::temp_dir(),
            runtime,
            bundled_ids: Default::default(),
            market_source: None,
        }
    }

    fn write_plugin(root: &Path, skills: Value) {
        fs::create_dir_all(root).unwrap();
        fs::write(root.join("main.js"), "module.exports = {};\n").unwrap();
        let raw = json!({
            "schemaVersion": 1,
            "id": "local.test",
            "name": "Test",
            "version": "1.0.0",
            "main": "main.js",
            "permissions": [SKILL_INJECT_PERMISSION],
            "contributes": { "skills": skills },
        });
        fs::write(root.join("manifest.json"), raw.to_string()).unwrap();
    }

    #[test]
    fn collect_accepts_string_and_object_forms() {
        let dir = tempdir().unwrap();
        let root = dir.path();
        write_skill(root, "skills/a.md", "# A\n");
        write_skill(root, "skills/b.md", "# B\n");
        let manifest = manifest(
            "p",
            json!(["skills/a.md", { "path": "skills/b.md", "id": "custom-b" }]),
        );
        let entries = collect_skill_entries(root, "p", &manifest);
        let ids: Vec<&str> = entries.iter().map(|entry| entry.id.as_str()).collect();
        assert_eq!(ids, vec!["p/a", "p/custom-b"]);
    }

    #[test]
    fn collect_rejects_traversal_and_missing() {
        let dir = tempdir().unwrap();
        let root = dir.path();
        let outside = root
            .join("..")
            .join(format!("pi-host-skills-escape-{}.md", std::process::id()));
        fs::write(&outside, "# escaped\n").unwrap();
        let rel = outside.file_name().unwrap().to_string_lossy().to_string();
        let manifest = manifest("p", json!([format!("../{rel}"), "skills/none.md"]));
        assert!(collect_skill_entries(root, "p", &manifest).is_empty());
        let _ = fs::remove_file(outside);
    }

    #[test]
    fn collect_caps_at_32_and_skips_oversize() {
        let dir = tempdir().unwrap();
        let root = dir.path();
        let mut declared = Vec::new();
        for index in 0..33 {
            let rel = format!("skills/s{index}.md");
            write_skill(root, &rel, "# Body\n");
            declared.push(Value::String(rel));
        }
        write_skill(
            root,
            "skills/huge.md",
            &"x".repeat(MAX_PLUGIN_SKILL_BYTES as usize + 1),
        );
        declared.push(Value::String("skills/huge.md".into()));
        let manifest = manifest("p", Value::Array(declared));
        let entries = collect_skill_entries(root, "p", &manifest);
        assert_eq!(entries.len(), MAX_PLUGIN_SKILLS_PER_PLUGIN);
        assert!(entries.iter().all(|entry| !entry.id.ends_with("/huge")));
    }

    #[test]
    fn collect_namespaces_ids_and_dedupes() {
        let dir = tempdir().unwrap();
        let root = dir.path();
        write_skill(root, "skills/one.md", "---\nname: implement\n---\n# One\n");
        write_skill(root, "skills/two.md", "---\nname: implement\n---\n# Two\n");
        let manifest = manifest("local.p", json!(["skills/one.md", "skills/two.md"]));
        let entries = collect_skill_entries(root, "local.p", &manifest);
        assert_eq!(entries.len(), 1);
        assert_eq!(entries[0].id, "local.p/implement");
    }

    #[test]
    fn collect_uses_frontmatter_name_and_description() {
        let dir = tempdir().unwrap();
        let root = dir.path();
        write_skill(
            root,
            "skills/a.md",
            "---\nname: Code Review\ndescription: Reviews changes\n---\n# Body\n",
        );
        let manifest = manifest("p", json!(["skills/a.md"]));
        let entries = collect_skill_entries(root, "p", &manifest);
        assert_eq!(entries.len(), 1);
        assert_eq!(entries[0].id, "p/code-review");
        assert_eq!(entries[0].name, "Code Review");
        assert_eq!(entries[0].description.as_deref(), Some("Reviews changes"));
    }

    #[test]
    fn catalog_filters_disabled_scope_and_permission() {
        let dir = tempdir().unwrap();
        let root = dir.path();
        write_plugin(root, json!(["skills/a.md"]));
        write_skill(root, "skills/a.md", "---\nname: Alpha\n---\n# Alpha\n");

        let ready = summary("a.ready", root, true, vec![SKILL_INJECT_PERMISSION]);
        let disabled = summary("b.disabled", root, false, vec![SKILL_INJECT_PERMISSION]);
        let denied = summary("c.denied", root, true, vec![]);
        let mut scoped = summary("d.scoped", root, true, vec![SKILL_INJECT_PERMISSION]);
        scoped.scope = ActivationScope {
            mode: crate::activation::ActivationMode::Projects,
            projects: vec!["C:/work/app".into()],
        };

        let mgr = manager(vec![ready, disabled, denied, scoped.clone()]);
        let global = mgr.active_skill_catalog(Some("C:/elsewhere"));
        let ids: Vec<&str> = global.iter().map(|entry| entry.id.as_str()).collect();
        assert_eq!(ids, vec!["a.ready/alpha"]);

        let matched = mgr.active_skill_catalog(Some("C:/work/app/pkg"));
        let ids: Vec<&str> = matched.iter().map(|entry| entry.id.as_str()).collect();
        assert_eq!(ids, vec!["a.ready/alpha", "d.scoped/alpha"]);
    }

    #[test]
    fn catalog_skips_broken_manifest() {
        let dir = tempdir().unwrap();
        let root = dir.path();
        // No manifest.json and no main.js.
        let mgr = manager(vec![summary(
            "local.broken",
            root,
            true,
            vec![SKILL_INJECT_PERMISSION],
        )]);
        assert!(mgr.active_skill_catalog(None).is_empty());
    }
}
