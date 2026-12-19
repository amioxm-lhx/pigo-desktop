//! Cross-surface contract assertions.
//!
//! The fixtures in `contracts/` (repository root) are the single source of truth
//! shared with the Go surfaces: the root CLI module and the sidecar assert their
//! own definitions against the same files. A change on either side that is not
//! mirrored turns a test red instead of drifting silently (audit R1/R5).
//!
//! `UPDATE_CONTRACTS=1 cargo test -p host-core contract` regenerates the
//! host-derived parts of `tool-schemas.json` and `budgets.json`. The generator
//! only rewrites `properties`/`required` and the `host` values; hand-maintained
//! keys (`cliExtras`, `difference`, `sidecarOwned`, `allowedExtra`) are preserved
//! verbatim. CI only verifies.

use std::collections::BTreeSet;
use std::path::{Path, PathBuf};

use serde_json::{json, Value};

use crate::permissions::PermissionManager;
use crate::tools::{
    builtin_tool_defs, BUDGET_SEARCH, BUDGET_SHELL, DEFAULT_BASH_TIMEOUT_MS, DEFAULT_READ_LINES,
    GREP_DEFAULT_HEAD_LIMIT, MAX_BASH_TIMEOUT_MS, MAX_LINE_CHARS, MIN_BASH_TIMEOUT_MS,
    SPILL_MAX_BYTES,
};
use crate::user_skills::{
    MAX_DESCRIPTION_CHARS, MAX_NAME_CHARS, MAX_SKILLS, MAX_SKILL_BYTES,
    MAX_SKILL_DESCRIPTION_BYTES, MAX_SKILL_NAME_BYTES,
};

const TOOL_SCHEMAS: &str = "tool-schemas.json";
const BUDGETS: &str = "budgets.json";
const MODE_TOOLS: &str = "mode-tools.json";
const COMPACTION_RECORD: &str = "compaction-record.json";
const SKILL_LIMITS: &str = "skill-limits.json";

fn fixture_path(name: &str) -> PathBuf {
    // host-core -> crates -> desktop -> repository root.
    Path::new(env!("CARGO_MANIFEST_DIR"))
        .join("../../../contracts")
        .join(name)
}

fn update_contracts() -> bool {
    std::env::var("UPDATE_CONTRACTS").is_ok_and(|value| value == "1")
}

/// Verification reads the compile-time copy so a fixture edit is a build input;
/// update mode reads the file so a run sees what the previous write produced.
fn load_fixture(name: &str) -> Value {
    let raw = if update_contracts() {
        let path = fixture_path(name);
        std::fs::read_to_string(&path)
            .unwrap_or_else(|error| panic!("read {}: {error}", path.display()))
    } else {
        match name {
            TOOL_SCHEMAS => include_str!("../../../../contracts/tool-schemas.json").to_string(),
            BUDGETS => include_str!("../../../../contracts/budgets.json").to_string(),
            MODE_TOOLS => include_str!("../../../../contracts/mode-tools.json").to_string(),
            COMPACTION_RECORD => {
                include_str!("../../../../contracts/compaction-record.json").to_string()
            }
            SKILL_LIMITS => include_str!("../../../../contracts/skill-limits.json").to_string(),
            other => panic!("unknown contract fixture {other}"),
        }
    };
    serde_json::from_str(&raw).unwrap_or_else(|error| panic!("parse contracts/{name}: {error}"))
}

/// Serializes regeneration: several tests read the same fixture, and two
/// concurrent write-backs of the same file could interleave.
static UPDATE_LOCK: std::sync::Mutex<()> = std::sync::Mutex::new(());

fn load_and_maybe_update(name: &str) -> Value {
    if !update_contracts() {
        return load_fixture(name);
    }
    let _guard = UPDATE_LOCK.lock().expect("contract update lock");
    let mut contract = load_fixture(name);
    match name {
        TOOL_SCHEMAS => {
            sync_tool_schemas(&mut contract);
            write_fixture(name, &contract);
        }
        BUDGETS => {
            sync_budgets(&mut contract);
            write_fixture(name, &contract);
        }
        _ => {}
    }
    contract
}

fn write_fixture(name: &str, contract: &Value) {
    let path = fixture_path(name);
    let mut text = serde_json::to_string_pretty(contract).expect("serialize contract");
    text.push('\n');
    std::fs::write(&path, text).unwrap_or_else(|error| panic!("write {}: {error}", path.display()));
}

fn sorted_strings(value: &Value) -> Vec<String> {
    let mut values: Vec<String> = value
        .as_array()
        .unwrap_or_else(|| panic!("expected an array, got {value}"))
        .iter()
        .map(|entry| entry.as_str().expect("string entry").to_string())
        .collect();
    values.sort();
    values
}

fn tool_surface(def: &Value) -> (BTreeSet<String>, BTreeSet<String>) {
    let parameters = &def["parameters"];
    let properties = parameters["properties"]
        .as_object()
        .unwrap_or_else(|| panic!("tool {def} has no properties"))
        .keys()
        .cloned()
        .collect();
    let required = parameters["required"]
        .as_array()
        .map(|values| {
            values
                .iter()
                .filter_map(|value| value.as_str().map(str::to_string))
                .collect()
        })
        .unwrap_or_default();
    (properties, required)
}

fn builtin_def(name: &str) -> Value {
    builtin_tool_defs()
        .as_array()
        .expect("builtin_tool_defs returns an array")
        .iter()
        .find(|def| def["name"] == json!(name))
        .unwrap_or_else(|| panic!("builtin_tool_defs has no tool {name}"))
        .clone()
}

fn sync_tool_schemas(contract: &mut Value) {
    let pairs = contract["pairs"]
        .as_array_mut()
        .expect("contracts/tool-schemas.json has no pairs");
    for pair in pairs {
        if pair["incompatible"].as_bool().unwrap_or(false) {
            continue;
        }
        let host = pair["host"].as_str().expect("pair host").to_string();
        let (properties, required) = tool_surface(&builtin_def(&host));
        pair["properties"] = json!(properties.into_iter().collect::<Vec<_>>());
        pair["required"] = json!(required.into_iter().collect::<Vec<_>>());
    }
}

fn budget_host_values() -> Vec<(&'static str, &'static str, Value)> {
    vec![
        ("read", "defaultWindowLines", json!(DEFAULT_READ_LINES)),
        ("read", "maxLines", json!(BUDGET_SEARCH.max_lines)),
        ("read", "maxLineChars", json!(MAX_LINE_CHARS)),
        ("grep", "defaultHeadLimit", json!(GREP_DEFAULT_HEAD_LIMIT)),
        ("grep", "maxHeadLimit", json!(BUDGET_SEARCH.max_lines)),
        ("grep", "searchMaxBytes", json!(BUDGET_SEARCH.max_bytes)),
        ("bash", "minTimeoutMs", json!(MIN_BASH_TIMEOUT_MS)),
        ("bash", "defaultTimeoutMs", json!(DEFAULT_BASH_TIMEOUT_MS)),
        ("bash", "maxTimeoutMs", json!(MAX_BASH_TIMEOUT_MS)),
        ("bash", "maxOutputBytes", json!(BUDGET_SHELL.max_bytes)),
        ("bash", "spillMaxBytes", json!(SPILL_MAX_BYTES)),
    ]
}

fn sync_budgets(contract: &mut Value) {
    for (group, field, value) in budget_host_values() {
        contract[group][field]["host"] = value;
    }
}

#[test]
fn tool_schemas_match_the_fixture() {
    let contract = load_and_maybe_update(TOOL_SCHEMAS);
    let pairs = contract["pairs"].as_array().expect("pairs array");
    assert!(!pairs.is_empty(), "tool-schemas.json declares no pairs");
    for pair in pairs {
        let host = pair["host"].as_str().expect("pair host");
        if pair["incompatible"].as_bool().unwrap_or(false) {
            for key in ["reason", "decision"] {
                assert!(
                    pair["difference"][key]
                        .as_str()
                        .is_some_and(|v| !v.is_empty()),
                    "{host} is marked incompatible without a difference.{key}"
                );
            }
            continue;
        }
        let want_properties = sorted_strings(&pair["properties"]);
        let want_required = sorted_strings(&pair["required"]);
        let (got_properties, got_required) = tool_surface(&builtin_def(host));
        let got_properties: Vec<String> = got_properties.into_iter().collect();
        let got_required: Vec<String> = got_required.into_iter().collect();
        assert_eq!(got_properties, want_properties, "{host} properties drifted");
        assert_eq!(got_required, want_required, "{host} required drifted");
    }
}

#[test]
fn budgets_match_the_host_constants() {
    let contract = load_and_maybe_update(BUDGETS);
    for (group, field, want) in budget_host_values() {
        let got = &contract[group][field]["host"];
        assert_eq!(got, &want, "{group}.{field}.host drifted from the constant");
    }
}

#[test]
fn budget_differences_are_declared() {
    let contract = load_and_maybe_update(BUDGETS);
    let groups = contract.as_object().expect("budgets object");
    for (group, fields) in groups {
        if group.starts_with('$') {
            continue;
        }
        for (field, entry) in fields.as_object().expect("field map") {
            if entry["host"] == entry["cli"] {
                continue;
            }
            for key in ["reason", "decision"] {
                assert!(
                    entry["difference"][key]
                        .as_str()
                        .is_some_and(|v| !v.is_empty()),
                    "{group}.{field} differs between host and CLI without difference.{key}"
                );
            }
        }
    }
}

#[test]
fn contract_mode_tool_sets_match_the_fixture() {
    let contract = load_and_maybe_update(MODE_TOOLS);
    let mut builtin_names: Vec<String> = builtin_tool_defs()
        .as_array()
        .expect("builtin_tool_defs returns an array")
        .iter()
        .map(|def| def["name"].as_str().expect("tool name").to_string())
        .collect();
    builtin_names.sort();
    assert_eq!(
        builtin_names,
        sorted_strings(&contract["agent"]),
        "agent mode must expose exactly the builtin tool set"
    );

    let mut candidates: BTreeSet<String> = builtin_names.iter().cloned().collect();
    for mode in ["plan", "goal"] {
        candidates.extend(sorted_strings(&contract[mode]));
        candidates.extend(sorted_strings(&contract["allowedExtra"][mode]));
    }
    candidates.extend([
        "Write".to_string(),
        "Edit".to_string(),
        "plugin_demo".to_string(),
        "mcp_demo".to_string(),
    ]);

    for mode in ["plan", "goal"] {
        let mut want: Vec<String> = sorted_strings(&contract[mode]);
        want.extend(sorted_strings(&contract["allowedExtra"][mode]));
        want.sort();
        want.dedup();
        let got: Vec<String> = candidates
            .iter()
            .filter(|name| PermissionManager::contract_mode_allows(mode, name))
            .cloned()
            .collect();
        assert_eq!(got, want, "{mode} mode tool set drifted");
    }
}

#[test]
fn compaction_record_matches_the_fixture() {
    let contract = load_and_maybe_update(COMPACTION_RECORD);
    let mut want = sorted_strings(&contract["fields"]);
    want.sort();
    assert!(!want.is_empty(), "compaction-record.json has no fields");
    for key in sorted_strings(&contract["hostOnly"]) {
        assert!(want.contains(&key), "hostOnly field {key} is not in fields");
    }

    // Every Option is filled: skip_serializing_if would otherwise drop fields
    // and the key-set assertion would depend on the sample.
    let record = crate::transcripts::CompactionRecord {
        id: "c1".to_string(),
        summary: "summary".to_string(),
        first_kept_message_id: Some("m2".to_string()),
        through_message_id: "m1".to_string(),
        tokens_before: 42,
        usage: Some(json!({ "input": 1, "output": 2 })),
        retained_tail: Some(json!([])),
        details: Some(json!({ "strategy": "summary" })),
        provider_id: Some("provider-1".to_string()),
        model_id: Some("model-1".to_string()),
        created_at: "2026-12-12T00:00:00Z".to_string(),
    };
    let value = serde_json::to_value(&record).expect("serialize CompactionRecord");
    let mut got: Vec<String> = value
        .as_object()
        .expect("CompactionRecord serializes to an object")
        .keys()
        .cloned()
        .collect();
    got.sort();
    assert_eq!(
        got, want,
        "CompactionRecord fields drifted (camelCase rename?)"
    );
}

#[test]
fn skill_limits_match_the_host_constants() {
    let contract = load_and_maybe_update(SKILL_LIMITS);
    let fields = &contract["fields"];
    for (name, want) in [
        ("nameMax", MAX_NAME_CHARS),
        ("descriptionMax", MAX_DESCRIPTION_CHARS),
        ("maxSkills", MAX_SKILLS),
        ("maxBytes", MAX_SKILL_BYTES),
    ] {
        assert_eq!(
            &fields[name]["host"],
            &json!(want),
            "skill limit {name}.host drifted from the constant"
        );
    }
    for name in ["namePattern", "nameHyphenRules"] {
        assert!(
            fields[name]["host"].is_null(),
            "skill limit {name}.host must stay null: the desktop has no such rule"
        );
    }
    assert_eq!(
        fields["descriptionRequired"]["host"],
        json!(false),
        "the desktop treats the description as optional"
    );
    // The CLI column is the shared agentskills.io rule the import path
    // normalizes to, so the byte bounds must match the constants it uses.
    assert_eq!(fields["nameMax"]["cli"], json!(MAX_SKILL_NAME_BYTES));
    assert_eq!(
        fields["descriptionMax"]["cli"],
        json!(MAX_SKILL_DESCRIPTION_BYTES)
    );
}
