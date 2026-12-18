//! AOCI (https://github.com/aoci-spec/aoci-code) thin adapter.
//!
//! The cognition index itself stays upstream: installing, `init`/`scan`,
//! maintenance and the panel are the official binary's job. This module only
//! wires a discovered binary into pigo — it registers the official MCP server
//! for the open project (project scope, stdio) so the agent can read the
//! index, and opens the official panel on request. Nothing is bundled,
//! downloaded or reimplemented: a missing binary costs the entry, never a
//! launch. Design and decision gate: docs/desktop-aoci-cognition-index-plan.md.
//!
//! License note: AOCI-CODE is FSL-1.1-MIT (source-available). pigo never ships
//! the binary; users install and upgrade it themselves.
//!
//! The one manual value (where the binary lives) is a shell-owned setting in
//! `<data>/aoci.json`, edited from Settings → Agent → Cognition index.

use std::collections::HashMap;
use std::path::{Path, PathBuf};
use std::process::Stdio;
use std::sync::{Arc, Mutex, OnceLock};
use std::time::Duration;

use serde::{Deserialize, Serialize};
use serde_json::{json, Value};
use tauri::AppHandle;

use crate::native;
use crate::state::AppState;

/// The only MCP record this module writes or removes. Project-scoped records
/// with other `aoci-*` ids belong to the user and are never touched.
pub const SERVER_ID: &str = "aoci-mcp";
/// Prefix shared by our records; `mcp.rs` keys the read-only risk table and the
/// stderr log off it.
pub const SERVER_ID_PREFIX: &str = "aoci-";
const SERVER_LABEL: &str = "AOCI";
/// `aoci init` writes this at the project root; its presence is the "this
/// project has an index" signal, exactly as the official tooling treats it.
const MARKER_FILE: &str = "aoci.txt";
/// Shell-owned settings file, next to the channel settings. The MCP record
/// itself lives in the project, not here.
const CONFIG_FILE: &str = "aoci.json";
/// Version floor from the integration contract: `aoci version` must report
/// 0.2.0 or newer.
const MIN_VERSION: (u64, u64, u64) = (0, 2, 0);
const INSTALL_HINT: &str = "AOCI-CODE is not installed. Install it from https://github.com/aoci-spec/aoci-code, then pick its binary from Settings → Agent → Cognition index.";
const VERSION_TIMEOUT: Duration = Duration::from_secs(5);
const PANEL_TIMEOUT: Duration = Duration::from_secs(25);
/// `aoci status` reads the index and the governance facts; it never hashes the
/// whole tree (that is `--deep`, and `--deep` is a Legacy-layout command), so a
/// normal answer costs a second on a large repository.
const STATUS_TIMEOUT: Duration = Duration::from_secs(15);
/// `init` walks the tree for its scope proposal and `scan` fingerprints every
/// managed file. Both are seconds on a normal repository and minutes on a huge
/// one; the panel's own timeout is smaller because it only starts a page.
const STEP_TIMEOUT: Duration = Duration::from_secs(300);
/// Step output is shown in the dialog tail; the head of a long log says less
/// than the end where the failure is.
const STEP_OUTPUT_LIMIT: usize = 8 * 1024;
const MAX_FINDINGS: usize = 20;

/// What the settings page persists. Only the path and the index language are
/// user decisions; every other value is derived and therefore never stored.
#[derive(Clone, Debug, Default, Serialize, Deserialize)]
#[serde(rename_all = "camelCase", default)]
struct Settings {
    /// Absolute path the user picked. Empty means auto-detect.
    binary_path: String,
    /// `zh-CN`, `en-US`, or empty to follow the interface language. The index
    /// text is committed to Git, so the choice belongs to the person rather
    /// than to a per-session default.
    locale: String,
}

/// What `status` reports and `sync` reconciles against.
struct Probe {
    configured: String,
    source: &'static str,
    bin: Option<PathBuf>,
    version: Option<String>,
    version_ok: bool,
    project_path: Option<String>,
    project_enabled: bool,
    registered: bool,
    detail: Option<String>,
    /// Stored index language; empty means "follow the interface".
    locale: String,
    /// The project record as host-core reports it, for the read-only block in
    /// Settings. Filled by `status` only.
    record: Option<Value>,
    /// Filled by `status` only. `sync` runs on every prompt second-hand and
    /// must not pay for a second child process just to look richer.
    index: Option<IndexState>,
}

/// The index's own facts, taken from `aoci status --json`. We never derive
/// them from the filesystem: the official tooling owns what "aligned",
/// "missing" and "next action" mean, and re-deriving them here would drift.
#[derive(Clone, Debug, Default)]
struct IndexState {
    entries: u64,
    baseline_exists: bool,
    baseline_files: u64,
    baseline_updated: Option<String>,
    aligned: Option<bool>,
    next_action: Option<String>,
    missing: u64,
    stale: u64,
    orphan: u64,
    unbaselined: u64,
    /// `code` / `meta` / `database` → `present` / `absent` / …
    volumes: Value,
}

impl IndexState {
    fn from_status(value: &Value) -> Self {
        let count = |source: Option<&Value>| source.and_then(Value::as_u64).unwrap_or(0);
        let governance = value.get("governance");
        let field = |key: &str| governance.and_then(|facts| facts.get(key));
        Self {
            entries: count(value.get("index_entries")),
            baseline_exists: value
                .get("baseline_exists")
                .and_then(Value::as_bool)
                .unwrap_or(false),
            baseline_files: count(value.get("baseline_files")),
            baseline_updated: value
                .get("baseline_updated")
                .and_then(Value::as_str)
                .map(str::to_string),
            aligned: field("aligned").and_then(Value::as_bool),
            next_action: field("next_action")
                .and_then(Value::as_str)
                .map(str::to_string),
            missing: count(field("missing")),
            stale: count(field("stale")),
            orphan: count(field("orphan")),
            unbaselined: count(field("unbaselined")),
            volumes: value.get("volume_states").cloned().unwrap_or(Value::Null),
        }
    }

    fn to_json(&self) -> Value {
        json!({
            "entries": self.entries,
            "baselineExists": self.baseline_exists,
            "baselineFiles": self.baseline_files,
            "baselineUpdated": self.baseline_updated,
            "aligned": self.aligned,
            "nextAction": self.next_action,
            "pending": {
                "missing": self.missing,
                "stale": self.stale,
                "orphan": self.orphan,
                "unbaselined": self.unbaselined,
            },
            "volumes": self.volumes,
        })
    }
}

/// One CLI invocation the dialog renders verbatim. `ok` is the step's own
/// verdict, not a translation of its exit code: `verify` and `check` exit 1
/// for an unaligned index, which is a state and not a failure.
#[derive(Clone, Debug, Serialize)]
#[serde(rename_all = "camelCase")]
struct StepResult {
    name: String,
    code: Option<i32>,
    ok: bool,
    stdout: String,
    stderr: String,
    duration_ms: u64,
}

impl StepResult {
    fn to_json(&self) -> Value {
        json!({
            "name": self.name,
            "code": self.code,
            "ok": self.ok,
            "stdout": self.stdout,
            "stderr": self.stderr,
            "durationMs": self.duration_ms,
        })
    }
}

impl Probe {
    fn to_json(&self) -> Value {
        json!({
            "installed": self.bin.is_some(),
            "bin": self.bin.as_ref().map(|path| path.to_string_lossy().to_string()),
            "configuredPath": self.configured,
            "source": self.source,
            "version": self.version,
            "versionOk": self.version_ok,
            "projectPath": self.project_path,
            "projectEnabled": self.project_enabled,
            "registered": self.registered,
            "detail": self.detail,
            "locale": self.locale,
            "record": self.record,
            "index": self.index.as_ref().map(IndexState::to_json),
        })
    }
}

/// Read-only view of the installation and the open project's index state. It
/// writes nothing, but it does report whether the project's MCP record is in
/// place so a diagnostic caller sees the same truth `sync` would act on.
pub async fn status(state: &Arc<AppState>, project_path: Option<&str>) -> Value {
    let mut probe = probe(state, project_path).await;
    if let Some(root) = project_path {
        let record = project_record(state, root).await;
        probe.registered = record.is_some();
        probe.record = record;
        // Only the index-owning project has anything to ask about, and only a
        // usable binary can answer. A failure stays quiet: the install state
        // above already explains what is missing.
        if probe.project_enabled {
            if let Some(bin) = probe.bin.clone() {
                probe.index = index_state(&bin, root).await;
            }
        }
    }
    probe.to_json()
}

/// `aoci status --json` is the single source of truth for entry counts,
/// baseline state and the machine's own next action. It exits non-zero when
/// the index is not aligned, which is a state and not a failure, so the JSON
/// body decides — not the exit code.
async fn index_state(bin: &Path, root: &str) -> Option<IndexState> {
    let output = run(bin, &["--repo", root, "status", "--json"], STATUS_TIMEOUT)
        .await
        .ok()?;
    let stdout = String::from_utf8_lossy(&output.stdout);
    let value: Value = serde_json::from_str(stdout.trim()).ok()?;
    Some(IndexState::from_status(&value))
}

/// Create the index skeleton and its baseline. This is the whole CLI half of
/// "generate the index": the entries themselves can only be authored by the
/// model through the official MCP tools, so the dialog pairs this with a
/// conversation instead of pretending one button finishes the job.
///
/// `scan` is never re-run over an existing baseline. The official command
/// refuses it (and refuses even `--force` under Managed Scope) because
/// replacing a baseline erases unresolved drift, so the guard answers the same
/// thing here before spending a process on it.
pub async fn initialize(
    state: &Arc<AppState>,
    project_path: Option<&str>,
    locale: &str,
) -> Result<Value, String> {
    let root =
        project_path.ok_or_else(|| "Open a project before initializing its index".to_string())?;
    let probe = probe(state, Some(root)).await;
    let bin = probe.bin.clone().ok_or_else(|| INSTALL_HINT.to_string())?;
    if !probe.version_ok {
        return Err(probe
            .detail
            .clone()
            .unwrap_or_else(|| "The aoci binary cannot be used".to_string()));
    }
    if index_state(&bin, root)
        .await
        .is_some_and(|index| index.baseline_exists)
    {
        return Ok(json!({
            "ok": false,
            "blocked": "baseline",
            "steps": [],
            "status": status(state, Some(root)).await,
        }));
    }
    let locale = normalize_locale(locale);
    let mut steps: Vec<StepResult> = Vec::new();
    if !probe.project_enabled {
        let step = run_step(
            &bin,
            "init",
            &["--repo", root, "init", "--agent", "pi", "--locale", locale],
        )
        .await;
        let ok = step.ok;
        steps.push(step);
        if !ok {
            return Ok(initialized(state, root, ok, steps, None).await);
        }
    }
    let scan = run_step(&bin, "scan", &["--repo", root, "scan", "--json"]).await;
    // `scan --json` states how much work the model faces; the dialog relays it
    // rather than estimating a duration of its own.
    let estimate = serde_json::from_str::<Value>(scan.stdout.trim())
        .ok()
        .and_then(|body| body.get("authoring_estimate").cloned());
    let ok = scan.ok;
    steps.push(scan);
    Ok(initialized(state, root, ok, steps, estimate).await)
}

/// `verify` and `check` answer "is the index still true to the source". Both
/// exit 1 for an unaligned index, which is a state, so the JSON bodies decide.
pub async fn verify(state: &Arc<AppState>, project_path: Option<&str>) -> Result<Value, String> {
    let root =
        project_path.ok_or_else(|| "Open a project before verifying its index".to_string())?;
    let probe = probe(state, Some(root)).await;
    let bin = probe.bin.clone().ok_or_else(|| INSTALL_HINT.to_string())?;
    if !probe.project_enabled {
        return Err("This project has no AOCI index yet".to_string());
    }
    let verify = run_step(&bin, "verify", &["--repo", root, "verify", "--json"]).await;
    let check = run_step(&bin, "check", &["--repo", root, "check", "--json"]).await;
    let verify_body = parse_json(&verify.stdout);
    let check_body = parse_json(&check.stdout);
    let structure_valid = verify_body
        .as_ref()
        .and_then(|body| body.get("structure_valid"))
        .and_then(Value::as_bool)
        .unwrap_or(false);
    let aligned = check_body
        .as_ref()
        .and_then(|body| body.get("ok"))
        .and_then(Value::as_bool)
        .unwrap_or(false);
    let findings = check_body
        .as_ref()
        .and_then(|body| body.get("findings"))
        .and_then(Value::as_array)
        .map(|items| {
            items
                .iter()
                .take(MAX_FINDINGS)
                .map(|item| {
                    json!({
                        "code": item.get("code").and_then(Value::as_str).unwrap_or(""),
                        "domain": item.get("domain").and_then(Value::as_str),
                        "target": item.get("target").and_then(Value::as_str),
                    })
                })
                .collect::<Vec<_>>()
        })
        .unwrap_or_default();
    let next_action = check_body
        .as_ref()
        .and_then(|body| body.get("next_action"))
        .and_then(Value::as_str)
        .map(str::to_string);
    Ok(json!({
        "ok": aligned,
        "structureValid": structure_valid,
        "aligned": aligned,
        "findings": findings,
        "nextAction": next_action,
        "steps": [verify.to_json(), check.to_json()],
        "status": status(state, Some(root)).await,
    }))
}

/// Reconcile the MCP record (the index may have just appeared) and read the
/// new state back, so the dialog never has to guess what changed.
async fn initialized(
    state: &Arc<AppState>,
    root: &str,
    ok: bool,
    steps: Vec<StepResult>,
    estimate: Option<Value>,
) -> Value {
    sync(state, Some(root), false).await;
    json!({
        "ok": ok,
        "steps": steps.iter().map(StepResult::to_json).collect::<Vec<_>>(),
        "estimate": estimate,
        "status": status(state, Some(root)).await,
    })
}

async fn run_step(bin: &Path, name: &str, args: &[&str]) -> StepResult {
    let started = std::time::Instant::now();
    let outcome = run(bin, args, STEP_TIMEOUT).await;
    let duration_ms = started.elapsed().as_millis() as u64;
    match outcome {
        Ok(output) => StepResult {
            name: name.to_string(),
            code: output.status.code(),
            ok: output.status.success(),
            stdout: tail_text(&String::from_utf8_lossy(&output.stdout), STEP_OUTPUT_LIMIT),
            stderr: tail_text(&String::from_utf8_lossy(&output.stderr), STEP_OUTPUT_LIMIT),
            duration_ms,
        },
        Err(message) => StepResult {
            name: name.to_string(),
            code: None,
            ok: false,
            stdout: String::new(),
            stderr: message,
            duration_ms,
        },
    }
}

/// Keep the end of a stream: a failure's last lines say more than its first,
/// and `init` prints its own next-step advice at the bottom.
fn tail_text(text: &str, limit: usize) -> String {
    if text.len() <= limit {
        return text.to_string();
    }
    let mut start = text.len() - limit;
    while start < text.len() && !text.is_char_boundary(start) {
        start += 1;
    }
    text[start..].to_string()
}

fn parse_json(text: &str) -> Option<Value> {
    serde_json::from_str(text.trim()).ok()
}

/// The two locales the official `init` accepts. Anything else falls back to
/// the upstream default instead of failing an otherwise valid initialization.
fn normalize_locale(raw: &str) -> &'static str {
    if raw.trim().to_ascii_lowercase().starts_with("zh") {
        "zh-CN"
    } else {
        "en-US"
    }
}

/// Register or withdraw the project's AOCI MCP server so the next prompt
/// carries its tools. Called on project open/switch, right before a launch and
/// from the settings page; it never fails the caller — a missing binary only
/// yields a status detail. `recheck` drops the cached `aoci version` result so
/// an upgrade is visible without restarting the app.
pub async fn sync(state: &Arc<AppState>, project_path: Option<&str>, recheck: bool) -> Value {
    if recheck {
        forget_versions();
        // `aoci mcp` binds the repository it was started with, so a global
        // record would hand every other project this repository's tools. A
        // project record shadows a global one by id, but that only protects
        // the project it belongs to — clear any same-id global leftover when
        // the user asks for an explicit recheck.
        let _ = state
            .host
            .call("mcp.remove", json!({ "id": SERVER_ID, "level": "global" }))
            .await;
    }
    let mut probe = probe(state, project_path).await;
    let Some(root) = project_path else {
        return probe.to_json();
    };
    let existing = project_record(state, root).await;
    let should_register = probe.version_ok && probe.project_enabled;
    if !should_register {
        // The index (or the binary) is gone: keeping the record would advertise
        // tools that cannot answer. Only our own id is ever removed.
        if existing.is_some() {
            let _ = state
                .host
                .call(
                    "mcp.remove",
                    json!({ "id": SERVER_ID, "level": "project", "projectPath": root }),
                )
                .await;
        }
        return probe.to_json();
    }
    let Some(bin) = probe.bin.clone() else {
        return probe.to_json();
    };
    let command = bin.to_string_lossy().to_string();
    if record_matches(&existing, &command, root) {
        probe.registered = true;
        return probe.to_json();
    }
    let input = json!({
        "id": SERVER_ID,
        "label": SERVER_LABEL,
        "description": "AOCI cognition index for this project (managed by pigo while aoci.txt is present).",
        "level": "project",
        "projectPath": root,
        "transport": "stdio",
        "command": command,
        // The official stdio contract: `aoci --repo <abs-repo> mcp`.
        "args": ["--repo", root, "mcp"],
        "enabled": true,
    });
    match state
        .host
        .call("mcp.upsert", json!({ "server": input }))
        .await
    {
        Ok(_) => probe.registered = true,
        Err(error) => {
            probe.detail = Some(format!("could not register the AOCI MCP server: {error}"))
        }
    }
    probe.to_json()
}

/// Persist the binary the user picked (or clear it back to auto-detect) and
/// immediately reconcile the project the caller is looking at, so the dialog
/// and the next prompt agree without a restart. The path itself is machine
/// wide; the record it drives is project scoped.
pub async fn set_path(
    state: &Arc<AppState>,
    raw: &str,
    project_path: Option<&str>,
) -> Result<Value, String> {
    let trimmed = raw.trim();
    let stored = if trimmed.is_empty() {
        String::new()
    } else {
        let expanded = expand_home(trimmed);
        if !Path::new(&expanded).is_file() {
            return Err(format!("{expanded} is not a file"));
        }
        expanded
    };
    let mut settings = load_settings(state);
    settings.binary_path = stored;
    store_settings(state, &settings)?;
    forget_versions();
    Ok(sync(state, project_path, false).await)
}

/// Persist the index language. An unsupported value is refused rather than
/// silently downgraded: `init` writes the locale into the committed index
/// header, so a wrong choice costs a rebuild of the index files.
pub async fn set_locale(
    state: &Arc<AppState>,
    raw: &str,
    project_path: Option<&str>,
) -> Result<Value, String> {
    let value = match raw.trim() {
        "" => String::new(),
        "zh-CN" => "zh-CN".to_string(),
        "en-US" => "en-US".to_string(),
        other => return Err(format!("unsupported locale: {other}")),
    };
    let mut settings = load_settings(state);
    settings.locale = value;
    store_settings(state, &settings)?;
    Ok(status(state, project_path).await)
}

/// The binary picker. The page saves the answer through `set_path`, so a
/// canceled dialog leaves the stored value alone.
pub fn pick_binary(app: &AppHandle) -> Value {
    match native::pick_file(app, "aoci", &[]) {
        Some(path) => json!({ "canceled": false, "path": path.to_string_lossy() }),
        None => json!({ "canceled": true }),
    }
}

/// Open the official panel (`aoci ui --detach --json`) for one project and
/// hand its URL to the system browser. Returns the URL so the renderer can
/// report what opened.
pub async fn open_panel(
    app: &AppHandle,
    state: &Arc<AppState>,
    project_path: Option<&str>,
) -> Result<String, String> {
    let root = project_path
        .map(str::to_string)
        .ok_or_else(|| "Open a project before opening the AOCI panel".to_string())?;
    let bin = resolve_binary(state).ok_or_else(|| INSTALL_HINT.to_string())?;
    if !Path::new(&root).join(MARKER_FILE).is_file() {
        return Err(format!(
            "This project has no AOCI index yet: run `aoci init` and `aoci scan` in {root}"
        ));
    }
    let output = run(
        &bin,
        &["--repo", &root, "ui", "--detach", "--json"],
        PANEL_TIMEOUT,
    )
    .await?;
    if !output.status.success() {
        return Err(format!(
            "`aoci ui` exited with {}: {}",
            output.status,
            first_line(&String::from_utf8_lossy(&output.stderr))
        ));
    }
    let stdout = String::from_utf8_lossy(&output.stdout);
    let url = extract_url(&stdout)
        .or_else(|| extract_url(&String::from_utf8_lossy(&output.stderr)))
        .ok_or_else(|| {
            format!(
                "`aoci ui` did not report a panel URL: {}",
                first_line(&stdout)
            )
        })?;
    native::open_url(app, &url)?;
    Ok(url)
}

fn resolve_binary(state: &Arc<AppState>) -> Option<PathBuf> {
    let settings = load_settings(state);
    discover(settings.binary_path.trim()).map(|(path, _)| path)
}

fn settings_path(state: &Arc<AppState>) -> PathBuf {
    state.data_dir.join(CONFIG_FILE)
}

fn load_settings(state: &Arc<AppState>) -> Settings {
    std::fs::read(settings_path(state))
        .ok()
        .and_then(|bytes| serde_json::from_slice(&bytes).ok())
        .unwrap_or_default()
}

fn store_settings(state: &Arc<AppState>, settings: &Settings) -> Result<(), String> {
    let body = serde_json::to_vec_pretty(settings).map_err(|error| error.to_string())?;
    let path = settings_path(state);
    std::fs::write(&path, body).map_err(|error| format!("write {}: {error}", path.display()))
}

/// Locate the binary. A configured path is authoritative — falling back to
/// auto-detect would run a different binary than the one the page shows. Then
/// the environment override, `PATH`, and the usual install directories, which
/// a GUI launch does not necessarily inherit.
fn discover(configured: &str) -> Option<(PathBuf, &'static str)> {
    let configured = configured.trim();
    if !configured.is_empty() {
        let path = PathBuf::from(expand_home(configured));
        return path.is_file().then_some((path, "settings"));
    }
    if let Some(explicit) = std::env::var_os("PI_DESKTOP_AOCI_BIN") {
        let path = PathBuf::from(explicit);
        if path.is_file() {
            return Some((path, "env"));
        }
    }
    let name = if cfg!(windows) { "aoci.exe" } else { "aoci" };
    if let Some(path_var) = std::env::var_os("PATH") {
        for dir in std::env::split_paths(&path_var) {
            let candidate = dir.join(name);
            if candidate.is_file() {
                return Some((candidate, "path"));
            }
        }
    }
    install_dirs()
        .into_iter()
        .map(|dir| dir.join(name))
        .find(|candidate| candidate.is_file())
        .map(|path| (path, "path"))
}

fn install_dirs() -> Vec<PathBuf> {
    let mut dirs = Vec::new();
    if let Some(home) = home_dir() {
        dirs.push(home.join(".local/bin"));
        dirs.push(home.join("bin"));
        dirs.push(home.join(".aoci/bin"));
    }
    if cfg!(windows) {
        if let Some(local) = std::env::var_os("LOCALAPPDATA") {
            let local = PathBuf::from(local);
            dirs.push(local.join("Programs").join("aoci"));
            dirs.push(local.join("aoci"));
        }
    } else {
        dirs.push(PathBuf::from("/usr/local/bin"));
        dirs.push(PathBuf::from("/opt/homebrew/bin"));
    }
    dirs
}

fn home_dir() -> Option<PathBuf> {
    std::env::var_os("HOME")
        .or_else(|| std::env::var_os("USERPROFILE"))
        .map(PathBuf::from)
}

/// `~/bin/aoci` is what people type; the dialog returns an absolute path and
/// the input field accepts either.
fn expand_home(value: &str) -> String {
    let value = value.trim();
    if value == "~" {
        return home_dir()
            .map(|home| home.to_string_lossy().to_string())
            .unwrap_or_else(|| value.to_string());
    }
    match value
        .strip_prefix("~/")
        .or_else(|| value.strip_prefix("~\\"))
    {
        Some(rest) => home_dir()
            .map(|home| home.join(rest).to_string_lossy().to_string())
            .unwrap_or_else(|| value.to_string()),
        None => value.to_string(),
    }
}

async fn probe(state: &Arc<AppState>, project_path: Option<&str>) -> Probe {
    let settings = load_settings(state);
    let configured = settings.binary_path.trim().to_string();
    let found = discover(&configured);
    let (source, bin) = match &found {
        Some((path, source)) => (*source, Some(path.clone())),
        None => ("none", None),
    };
    let (version, version_ok, mut detail) = match &bin {
        None => {
            let detail = if configured.is_empty() {
                INSTALL_HINT.to_string()
            } else {
                format!("The configured aoci path does not exist: {configured}")
            };
            (None, false, Some(detail))
        }
        Some(path) => match version_of(path).await {
            Ok(text) => {
                let ok = parse_semver(&text).is_some_and(|value| value >= MIN_VERSION);
                let detail = if ok {
                    None
                } else {
                    Some(format!(
                        "`aoci --version` reported \"{text}\"; {} or newer is required",
                        version_text(MIN_VERSION)
                    ))
                };
                (Some(text), ok, detail)
            }
            Err(message) => (None, false, Some(message)),
        },
    };
    let project_enabled = project_path
        .map(|root| Path::new(root).join(MARKER_FILE).is_file())
        .unwrap_or(false);
    if version_ok && project_path.is_some() && !project_enabled && detail.is_none() {
        detail = Some(format!(
            "This project has no AOCI index yet: run `aoci init` and `aoci scan` (`{MARKER_FILE}` is missing)."
        ));
    }
    Probe {
        configured,
        source,
        bin,
        version,
        version_ok,
        project_path: project_path.map(str::to_string),
        project_enabled,
        registered: false,
        detail,
        locale: settings.locale,
        record: None,
        index: None,
    }
}

async fn project_record(state: &Arc<AppState>, root: &str) -> Option<Value> {
    let reply = state
        .host
        .call(
            "mcp.list",
            json!({ "level": "project", "projectPath": root }),
        )
        .await
        .ok()?;
    reply
        .get("servers")
        .and_then(Value::as_array)?
        .iter()
        .find(|record| record.get("id").and_then(Value::as_str) == Some(SERVER_ID))
        .cloned()
}

/// Whether the stored record already points at this binary and project, so a
/// repeated sync does not rewrite the file on every project open.
fn record_matches(record: &Option<Value>, command: &str, root: &str) -> bool {
    let Some(record) = record else {
        return false;
    };
    let args = ["--repo", root, "mcp"];
    let stored: Vec<&str> = record
        .get("args")
        .and_then(Value::as_array)
        .map(|values| values.iter().filter_map(Value::as_str).collect())
        .unwrap_or_default();
    record.get("command").and_then(Value::as_str) == Some(command)
        && stored == args
        && record
            .get("enabled")
            .and_then(Value::as_bool)
            .unwrap_or(true)
}

/// One probe per binary path per process: project open, project switch and
/// every launch each sync, and only the first call should pay for a spawn.
/// Upgrading aoci in place is picked up by `sync(.., recheck = true)` from the
/// settings page instead of a restart.
type VersionCache = Mutex<HashMap<PathBuf, Result<String, String>>>;

fn version_cache() -> &'static VersionCache {
    static CACHE: OnceLock<VersionCache> = OnceLock::new();
    CACHE.get_or_init(|| Mutex::new(HashMap::new()))
}

fn forget_versions() {
    if let Ok(mut cache) = version_cache().lock() {
        cache.clear();
    }
}

async fn version_of(bin: &Path) -> Result<String, String> {
    if let Some(cached) = version_cache()
        .lock()
        .ok()
        .and_then(|cache| cache.get(bin).cloned())
    {
        return cached;
    }
    let result = probe_version(bin).await;
    if let Ok(mut cache) = version_cache().lock() {
        cache.insert(bin.to_path_buf(), result.clone());
    }
    result
}

async fn probe_version(bin: &Path) -> Result<String, String> {
    // `aoci version` is not a subcommand (it exits 1 with "unknown command");
    // the flag form prints `aoci version 0.2.0 (commit …, built …)`.
    let output = run(bin, &["--version"], VERSION_TIMEOUT).await?;
    if !output.status.success() {
        // Carry the child's own words: "unknown command", "permission denied"
        // and "not a Mach-O" are only distinguishable here.
        let stderr = first_line(&String::from_utf8_lossy(&output.stderr));
        let stdout = first_line(&String::from_utf8_lossy(&output.stdout));
        let detail = if !stderr.is_empty() {
            stderr
        } else if !stdout.is_empty() {
            stdout
        } else {
            "no output".to_string()
        };
        return Err(format!(
            "`{} --version` exited with {}: {detail}",
            bin.display(),
            output.status
        ));
    }
    let text = String::from_utf8_lossy(&output.stdout).trim().to_string();
    let line = first_line(&text);
    if line.is_empty() {
        return Err(format!("`{} --version` printed nothing", bin.display()));
    }
    Ok(line)
}

async fn run(bin: &Path, args: &[&str], timeout: Duration) -> Result<std::process::Output, String> {
    let mut command = tokio::process::Command::new(bin);
    command
        .args(args)
        .stdin(Stdio::null())
        .stdout(Stdio::piped())
        .stderr(Stdio::piped())
        .kill_on_drop(true);
    // A GUI app has no console to inherit; without this the panel command
    // flashes a terminal window on Windows.
    #[cfg(windows)]
    {
        use std::os::windows::process::CommandExt as _;
        command.creation_flags(0x0800_0000); // CREATE_NO_WINDOW
    }
    let child = command
        .spawn()
        .map_err(|error| format!("could not run {}: {error}", bin.display()))?;
    match tokio::time::timeout(timeout, child.wait_with_output()).await {
        Err(_) => Err(format!("`{}` timed out", bin.display())),
        Ok(Err(error)) => Err(format!("`{}` failed: {error}", bin.display())),
        Ok(Ok(output)) => Ok(output),
    }
}

/// First dotted triple in the text. `aoci version` prints `aoci version 0.2.0`;
/// a `v` prefix and a pre-release suffix are tolerated.
fn parse_semver(text: &str) -> Option<(u64, u64, u64)> {
    let number = |part: &str| -> Option<u64> {
        part.trim_end_matches(|c: char| c.is_ascii_alphabetic())
            .parse::<u64>()
            .ok()
    };
    for token in text.split_whitespace() {
        let token = token.trim_start_matches('v');
        let mut parts = token.split('.');
        let (Some(major), Some(minor)) = (parts.next(), parts.next()) else {
            continue;
        };
        let patch = parts.next().unwrap_or("0");
        if let (Some(major), Some(minor), Some(patch)) =
            (number(major), number(minor), number(patch))
        {
            return Some((major, minor, patch));
        }
    }
    None
}

fn version_text(version: (u64, u64, u64)) -> String {
    format!("{}.{}.{}", version.0, version.1, version.2)
}

fn first_line(text: &str) -> String {
    text.lines().next().unwrap_or("").trim().to_string()
}

/// The panel URL out of `aoci ui --detach --json`. Structured output is
/// preferred; a plain-text install prints the URL on its own.
fn extract_url(output: &str) -> Option<String> {
    if let Ok(value) = serde_json::from_str::<Value>(output.trim()) {
        if let Some(url) = http_url_in(&value) {
            return Some(url);
        }
    }
    output
        .split_whitespace()
        .map(|token| token.trim_matches(|c: char| c.is_ascii_punctuation() && c != ':' && c != '/'))
        .find(|token| token.starts_with("http://") || token.starts_with("https://"))
        .map(str::to_string)
}

fn http_url_in(value: &Value) -> Option<String> {
    match value {
        Value::String(text) => {
            let trimmed = text.trim();
            (trimmed.starts_with("http://") || trimmed.starts_with("https://"))
                .then(|| trimmed.to_string())
        }
        Value::Array(items) => items.iter().find_map(http_url_in),
        Value::Object(map) => map.values().find_map(http_url_in),
        _ => None,
    }
}

#[cfg(test)]
mod tests {
    use super::{
        discover, expand_home, extract_url, parse_semver, record_matches, IndexState, MIN_VERSION,
    };
    use serde_json::json;

    #[test]
    fn reads_index_facts_from_the_official_status_shape() {
        // Trimmed to the fields we consume; the real command adds more.
        let value = json!({
            "index_entries": 42,
            "baseline_exists": true,
            "baseline_files": 7,
            "baseline_updated": "2026-12-18T13:15:48Z",
            "volume_states": { "code": "present", "database": "absent", "meta": "present" },
            "governance": {
                "result": "authoring_required",
                "aligned": false,
                "next_action": "call_no_argument_aoci_maintain_for_current_machine_batch",
                "missing": 4,
                "stale": 1,
                "orphan": 0,
                "unbaselined": 2
            }
        });
        let state = IndexState::from_status(&value);
        assert_eq!(state.entries, 42);
        assert!(state.baseline_exists);
        assert_eq!(state.baseline_files, 7);
        assert_eq!(state.aligned, Some(false));
        assert_eq!(
            state.next_action.as_deref(),
            Some("call_no_argument_aoci_maintain_for_current_machine_batch")
        );
        assert_eq!(
            (state.missing, state.stale, state.orphan, state.unbaselined),
            (4, 1, 0, 2)
        );
        assert_eq!(state.volumes["database"], "absent");

        let shape = state.to_json();
        assert_eq!(shape["pending"]["missing"], 4);
        assert_eq!(shape["baselineFiles"], 7);
    }

    #[test]
    fn a_skeleton_without_a_baseline_stays_representable() {
        let value = json!({ "index_entries": 0, "baseline_exists": false });
        let state = IndexState::from_status(&value);
        assert_eq!(state.entries, 0);
        assert!(!state.baseline_exists);
        assert_eq!(state.aligned, None);
        assert_eq!(state.next_action, None);
        assert_eq!(state.missing, 0);
    }

    #[test]
    fn parses_the_official_version_line() {
        assert_eq!(parse_semver("aoci version 0.2.0"), Some((0, 2, 0)));
        assert_eq!(parse_semver("0.3.1"), Some((0, 3, 1)));
        assert_eq!(parse_semver("v1.0"), Some((1, 0, 0)));
        assert_eq!(parse_semver("no digits here"), None);
        // The floor is inclusive: 0.2.0 is the first contract version.
        assert!(parse_semver("0.2.0").is_some_and(|value| value >= MIN_VERSION));
        assert!(parse_semver("0.1.9").is_some_and(|value| value < MIN_VERSION));
    }

    #[test]
    fn finds_the_panel_url_in_both_output_shapes() {
        assert_eq!(
            extract_url(r#"{"url":"http://127.0.0.1:3456/","detached":true}"#).as_deref(),
            Some("http://127.0.0.1:3456/")
        );
        assert_eq!(
            extract_url("panel ready: http://127.0.0.1:3456/\n").as_deref(),
            Some("http://127.0.0.1:3456/")
        );
        assert_eq!(extract_url("nothing to see"), None);
    }

    #[test]
    fn only_a_matching_record_skips_the_rewrite() {
        let record = json!({
            "id": "aoci-mcp",
            "command": "/opt/homebrew/bin/aoci",
            "args": ["--repo", "/work/demo", "mcp"],
            "enabled": true,
        });
        assert!(record_matches(
            &Some(record.clone()),
            "/opt/homebrew/bin/aoci",
            "/work/demo"
        ));
        assert!(!record_matches(
            &Some(record.clone()),
            "/usr/local/bin/aoci",
            "/work/demo"
        ));
        assert!(!record_matches(
            &Some(record),
            "/opt/homebrew/bin/aoci",
            "/work/other"
        ));
        assert!(!record_matches(
            &None,
            "/opt/homebrew/bin/aoci",
            "/work/demo"
        ));
    }

    #[test]
    fn a_configured_path_is_authoritative() {
        let dir = std::env::temp_dir().join("pigo-aoci-test");
        std::fs::create_dir_all(&dir).unwrap();
        let bin = dir.join(if cfg!(windows) { "aoci.exe" } else { "aoci" });
        std::fs::write(&bin, b"#!/bin/sh\nexit 0\n").unwrap();

        let (found, source) = discover(&bin.to_string_lossy()).expect("configured binary");
        assert_eq!(found, bin);
        assert_eq!(source, "settings");
        // A path that no longer exists must not silently fall back to PATH:
        // the page would show one binary and the runner would use another.
        assert!(discover(&dir.join("gone").to_string_lossy()).is_none());

        let _ = std::fs::remove_dir_all(&dir);
    }

    #[test]
    fn expands_a_leading_tilde() {
        let home = std::env::var("HOME")
            .or_else(|_| std::env::var("USERPROFILE"))
            .unwrap_or_default();
        if home.is_empty() {
            return;
        }
        assert_eq!(
            expand_home("~/.local/bin/aoci"),
            format!("{home}/.local/bin/aoci")
        );
        assert_eq!(expand_home("/usr/bin/aoci"), "/usr/bin/aoci");
    }
}
