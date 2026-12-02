//! Repo Wiki desktop integration (plan §2.3.1, §8.3, §8.4, §9).
//!
//! The Tauri shell owns every Repo Wiki child process: builds, read-only
//! queries, brief generation and MCP registration. `resolve_pigo_binary()`
//! locates the pigo CLI shipped next to pigo-desktop.exe — it deliberately
//! never falls back to PATH, which could pick a stale incompatible binary.

use std::{
    collections::{HashMap, HashSet},
    hash::{Hash, Hasher},
    path::PathBuf,
    process::Stdio,
    sync::{Arc, OnceLock, RwLock},
};

use serde_json::{json, Value};
use tauri::{AppHandle, Emitter};
use tokio::io::{AsyncBufReadExt, AsyncReadExt, AsyncWriteExt, BufReader};

use crate::state::AppState;

static BRIEFS: OnceLock<RwLock<HashMap<String, String>>> = OnceLock::new();

fn brief_slot() -> &'static RwLock<HashMap<String, String>> {
    BRIEFS.get_or_init(|| RwLock::new(HashMap::new()))
}

/// One canonical key per project root. Without this, a single global brief let
/// a build in project A inject its digest into project B's prompts.
fn brief_key(project: &str) -> String {
    let trimmed = project.trim().trim_end_matches(|c| c == '/' || c == '\\');
    if cfg!(windows) {
        trimmed.to_lowercase()
    } else {
        trimmed.to_string()
    }
}

/// The session-level workspaceBrief for `project`, re-sent on every
/// agent.prompt (plan §8.4). Missing entry means "no digest", never another
/// project's digest.
pub fn cached_brief_for(project: &str) -> String {
    let key = brief_key(project);
    if key.is_empty() {
        return String::new();
    }
    brief_slot()
        .read()
        .ok()
        .and_then(|map| map.get(&key).cloned())
        .unwrap_or_default()
}

/// Store the regenerated digest under every root in the project group, so a
/// session bound to any of those roots resolves it by its own project path.
pub fn set_brief(roots: &[String], value: String) {
    let Ok(mut map) = brief_slot().write() else {
        return;
    };
    for root in roots {
        let key = brief_key(root);
        if !key.is_empty() {
            map.insert(key, value.clone());
        }
    }
}

/// Drop a project's digest (explicit reset / project removed).
pub fn clear_brief(project: &str) {
    let key = brief_key(project);
    if key.is_empty() {
        return;
    }
    if let Ok(mut map) = brief_slot().write() {
        map.remove(&key);
    }
}

/// App-data directory for Repo Wiki state. The CLI receives this verbatim via
/// --data-dir, so the desktop and CLI never disagree (plan §2.4).
pub fn repowiki_data_dir() -> PathBuf {
    if let Ok(v) = std::env::var("PIGO_REPOWIKI_HOME") {
        if !v.trim().is_empty() {
            return PathBuf::from(v);
        }
    }
    crate::boot::resolve_data_dir().join("repowiki")
}

/// Resolve the bundled pigo CLI. Windows ships `pigo.exe` next to
/// pigo-desktop.exe (tauri.windows.conf.json resources); macOS/Linux ship
/// `pigo` in Contents/MacOS. A source checkout falls back to desktop/dist.
pub fn resolve_pigo_binary() -> Result<PathBuf, String> {
    let exe = std::env::current_exe()
        .map_err(|e| format!("cannot locate pigo-desktop executable: {e}"))?;
    let dir = exe
        .parent()
        .ok_or_else(|| "pigo-desktop has no parent directory".to_string())?;
    let name = if cfg!(windows) { "pigo.exe" } else { "pigo" };
    let sibling = dir.join(name);
    if sibling.exists() {
        return Ok(sibling);
    }
    let workspace = PathBuf::from(env!("CARGO_MANIFEST_DIR"))
        .join("..")
        .join("..")
        .join("..");
    for candidate in [
        workspace.join("dist").join(name),
        workspace.join("target").join("release").join(name),
    ] {
        if candidate.exists() {
            return Ok(candidate);
        }
    }
    Err(format!(
        "pigo CLI not found at {} (and no dev build); refusing to fall back to PATH",
        sibling.display()
    ))
}

// Running build processes, keyed by the first root's brief key. Cancel kills
// the whole tree so the Go-side OS lock is released by the kernel.
static BUILD_PIDS: OnceLock<RwLock<HashMap<String, u32>>> = OnceLock::new();
static BUILD_CANCELLED: OnceLock<RwLock<HashSet<String>>> = OnceLock::new();

fn pids_slot() -> &'static RwLock<HashMap<String, u32>> {
    BUILD_PIDS.get_or_init(|| RwLock::new(HashMap::new()))
}

fn cancelled_slot() -> &'static RwLock<HashSet<String>> {
    BUILD_CANCELLED.get_or_init(|| RwLock::new(HashSet::new()))
}

fn build_key(roots: &[String]) -> String {
    roots.first().map(|r| brief_key(r)).unwrap_or_default()
}

/// Cancel the build currently running for these roots. Returns true when a
/// process was signalled; the UI treats that as a normal stop, not a failure.
pub fn cancel_build(roots: &[String]) -> bool {
    let key = build_key(roots);
    if key.is_empty() {
        return false;
    }
    let pid = pids_slot().read().ok().and_then(|m| m.get(&key).copied());
    let Some(pid) = pid else {
        return false;
    };
    if let Ok(mut set) = cancelled_slot().write() {
        set.insert(key);
    }
    #[cfg(windows)]
    {
        use std::os::windows::process::CommandExt;
        const CREATE_NO_WINDOW: u32 = 0x0800_0000;
        let _ = std::process::Command::new("taskkill")
            .args(["/T", "/F", "/PID", &pid.to_string()])
            .creation_flags(CREATE_NO_WINDOW)
            .status();
    }
    #[cfg(not(windows))]
    {
        let _ = std::process::Command::new("kill")
            .args(["-TERM", &pid.to_string()])
            .status();
    }
    true
}

/// Launch `pigo repowiki ...` with a hidden window, optionally writing one
/// NDJSON build-input line to stdin. stdout is returned; stderr is diagnostic
/// only and never echoed into a protocol stream.
pub async fn run_pigo(args: Vec<String>, stdin_payload: Option<String>) -> Result<String, String> {
    let bin = resolve_pigo_binary()?;
    let mut cmd = tokio::process::Command::new(&bin);
    cmd.args(&args)
        .stdin(Stdio::piped())
        .stdout(Stdio::piped())
        .stderr(Stdio::piped());
    #[cfg(windows)]
    {
        use std::os::windows::process::CommandExt;
        const CREATE_NO_WINDOW: u32 = 0x0800_0000;
        cmd.as_std_mut().creation_flags(CREATE_NO_WINDOW);
    }
    let mut child = cmd
        .spawn()
        .map_err(|e| format!("start {}: {e}", bin.display()))?;
    if let Some(payload) = stdin_payload {
        if let Some(mut stdin) = child.stdin.take() {
            stdin
                .write_all(payload.as_bytes())
                .await
                .map_err(|e| format!("write build input: {e}"))?;
            stdin
                .shutdown()
                .await
                .map_err(|e| format!("close build stdin: {e}"))?;
        }
    }
    let output = child
        .wait_with_output()
        .await
        .map_err(|e| format!("wait pigo: {e}"))?;
    if !output.status.success() {
        return Err(format!(
            "pigo exited {:?}: {}",
            output.status.code(),
            String::from_utf8_lossy(&output.stderr).trim()
        ));
    }
    Ok(String::from_utf8_lossy(&output.stdout).to_string())
}

/// Resolve one configured provider into the neutral `providercfg.Config` JSON
/// the Repo Wiki build consumes. The renderer only passes ids; the API key is
/// read here and travels to the child through stdin, never through the webview
/// or argv (plan §3.5).
async fn resolve_provider_config(
    state: &Arc<AppState>,
    provider_id: &str,
    model_id: &str,
) -> Result<Value, String> {
    fn text<'a>(value: &'a Value, key: &str) -> Option<&'a str> {
        value
            .get(key)
            .and_then(Value::as_str)
            .map(str::trim)
            .filter(|s| !s.is_empty())
    }
    let listed = state
        .host
        .call("providers.list", json!({ "includeDisabled": false }))
        .await
        .map_err(|e| format!("providers.list: {e:?}"))?;
    let rows = listed
        .get("providers")
        .and_then(Value::as_array)
        .cloned()
        .unwrap_or_default();
    let usable = |row: &Value| {
        row.get("hasSecret")
            .and_then(Value::as_bool)
            .unwrap_or(false)
            || row
                .get("hasOauth")
                .and_then(Value::as_bool)
                .unwrap_or(false)
            || text(row, "authKind") == Some("none")
    };
    let provider = rows
        .iter()
        .find(|row| text(row, "id") == Some(provider_id))
        .or_else(|| rows.iter().find(|row| usable(row)))
        .or_else(|| rows.first())
        .ok_or_else(|| "No provider configured for semantic cards".to_string())?;

    let pid = text(provider, "id").unwrap_or("").to_string();
    let auth_kind = text(provider, "authKind").unwrap_or("").to_string();
    let is_oauth = provider
        .get("hasOauth")
        .and_then(Value::as_bool)
        .unwrap_or(false)
        || auth_kind == "oauth";
    let api_key = if is_oauth {
        crate::oauth::resolve_access_token(state, &pid)
            .await
            .map_err(|e| format!("oauth token: {e}"))?
    } else if auth_kind != "none" {
        let secret = state
            .host
            .call("providers.getSecret", json!({ "id": pid }))
            .await
            .map_err(|e| format!("providers.getSecret: {e:?}"))?;
        text(&secret, "value").unwrap_or("").to_string()
    } else {
        String::new()
    };
    if auth_kind != "none" && api_key.is_empty() {
        return Err("Provider API key is missing".into());
    }

    let mid = if model_id.trim().is_empty() {
        provider
            .get("models")
            .and_then(Value::as_array)
            .and_then(|models| models.first())
            .and_then(|model| text(model, "id"))
            .map(str::to_string)
            .or_else(|| text(provider, "defaultModelId").map(str::to_string))
            .ok_or_else(|| "No model selected for this provider".to_string())?
    } else {
        model_id.trim().to_string()
    };

    let base_url = text(provider, "baseUrl").unwrap_or("").to_string();
    let api_style = crate::launch::effective_api_style(provider, &mid);
    let vendor_key = text(provider, "vendorKey").unwrap_or("custom").to_string();
    let mut model_config = state
        .catalog
        .find_model(&vendor_key, &base_url, &mid)
        .map(|model| model.to_model_config(&base_url))
        .unwrap_or_else(|| crate::launch::generic_model_config(&mid, &base_url));
    if let Some(value) = provider.get("contextWindow").and_then(Value::as_u64) {
        model_config["contextWindow"] = json!(value);
        model_config["limit"]["context"] = json!(value);
        model_config["limit"]["input"] = json!(value);
    }
    if let Some(value) = provider.get("maxOutputTokens").and_then(Value::as_u64) {
        model_config["maxTokens"] = json!(value);
        model_config["limit"]["output"] = json!(value);
    }
    let supports_vision = crate::launch::effective_supports_vision(provider, &mid, &model_config);
    let supports_reasoning = provider
        .get("supportsReasoning")
        .and_then(Value::as_bool)
        .or_else(|| model_config.get("reasoning").and_then(Value::as_bool))
        .unwrap_or(false);
    let thinking_levels = provider
        .get("supportedThinkingLevels")
        .and_then(Value::as_array)
        .or_else(|| {
            model_config
                .get("supportedThinkingLevels")
                .and_then(Value::as_array)
        })
        .map(|levels| {
            levels
                .iter()
                .filter_map(|level| level.as_str().map(str::to_string))
                .collect::<Vec<_>>()
        })
        .unwrap_or_default();

    let mut config = json!({
        "id": pid,
        "name": text(provider, "name").unwrap_or(""),
        "vendorKey": vendor_key,
        "baseUrl": base_url,
        "modelId": mid,
        "apiKey": api_key,
        "authKind": auth_kind,
        "apiStyle": api_style,
        "supportsReasoning": supports_reasoning,
        "supportsVision": supports_vision,
        "supportedThinkingLevels": thinking_levels,
        "modelConfig": model_config,
    });
    if let Some(headers) = provider.get("headers").cloned().filter(|value| {
        value
            .as_object()
            .map(|map| !map.is_empty())
            .unwrap_or(false)
    }) {
        config["headers"] = headers;
    }
    Ok(config)
}

/// Build one or more roots, forwarding NDJSON events to the renderer, then
/// refresh the cached brief.
pub async fn build(
    app: &AppHandle,
    state: &Arc<AppState>,
    roots: &[String],
    semantic: bool,
    privacy_consent: bool,
    provider_id: &str,
    model_id: &str,
    max_tokens: i64,
) -> Result<Value, String> {
    if roots.is_empty() {
        return Err("--root is required".into());
    }
    if semantic && !privacy_consent {
        return Err("Semantic cards require explicit privacy consent".into());
    }
    let provider = if semantic {
        resolve_provider_config(state, provider_id, model_id).await?
    } else {
        json!({})
    };
    let data_dir = repowiki_data_dir();
    let mut args: Vec<String> = vec!["repowiki".into(), "build".into()];
    for r in roots {
        args.push("--root".into());
        args.push(r.clone());
    }
    args.push("--data-dir".into());
    args.push(data_dir.to_string_lossy().to_string());
    if !semantic {
        args.push("--no-llm".into());
    }
    // Exact mode is offline (`go list`, no x/tools, no credentials). It still
    // degrades to zero edges when the Go toolchain is unavailable.
    args.push("--exact".into());
    // provider.apiKey lives only in this stdin payload (plan §3.5).
    let mut budget = json!({ "privacyConsent": privacy_consent });
    if max_tokens > 0 {
        budget["maxTokens"] = json!(max_tokens);
    }
    let payload = json!({
        "roots": roots,
        "dataDir": data_dir.to_string_lossy(),
        "incremental": false,
        "provider": provider,
        "budget": budget
    })
    .to_string()
        + "\n";
    let bin = resolve_pigo_binary()?;
    let mut cmd = tokio::process::Command::new(&bin);
    cmd.args(&args)
        .stdin(Stdio::piped())
        .stdout(Stdio::piped())
        .stderr(Stdio::piped());
    #[cfg(windows)]
    {
        use std::os::windows::process::CommandExt;
        const CREATE_NO_WINDOW: u32 = 0x0800_0000;
        cmd.as_std_mut().creation_flags(CREATE_NO_WINDOW);
    }
    let mut child = cmd
        .spawn()
        .map_err(|e| format!("start {}: {e}", bin.display()))?;
    if let Some(mut stdin) = child.stdin.take() {
        stdin
            .write_all(payload.as_bytes())
            .await
            .map_err(|e| format!("write build input: {e}"))?;
        stdin
            .shutdown()
            .await
            .map_err(|e| format!("close build stdin: {e}"))?;
    }

    let key = build_key(roots);
    if let Some(pid) = child.id() {
        if !key.is_empty() {
            if let Ok(mut map) = pids_slot().write() {
                map.insert(key.clone(), pid);
            }
        }
    }
    let stderr_task = {
        let pipe = child.stderr.take();
        tokio::spawn(async move {
            let mut text = String::new();
            if let Some(mut err) = pipe {
                let _ = err.read_to_string(&mut text).await;
            }
            text
        })
    };

    // Stream NDJSON as it arrives instead of buffering the whole build, so the
    // Work Panel shows stage/progress/cost events live (plan §2.2, §9).
    let stdout = child
        .stdout
        .take()
        .ok_or_else(|| "pigo build stdout unavailable".to_string())?;
    let mut lines = BufReader::new(stdout).lines();
    let mut events = Vec::new();
    loop {
        match lines.next_line().await {
            Ok(Some(line)) => {
                if let Ok(v) = serde_json::from_str::<Value>(&line) {
                    let _ = app.emit("pi-desktop/repowiki/event/build", &v);
                    events.push(v);
                }
            }
            Ok(None) => break,
            Err(error) => return Err(format!("read build events: {error}")),
        }
    }
    let status = child.wait().await.map_err(|e| format!("wait pigo: {e}"))?;
    if !key.is_empty() {
        if let Ok(mut map) = pids_slot().write() {
            map.remove(&key);
        }
    }
    let cancelled = cancelled_slot()
        .write()
        .map(|mut set| set.remove(&key))
        .unwrap_or(false);
    let stderr_text = stderr_task.await.unwrap_or_default();
    if !status.success() {
        if cancelled {
            return Err("build cancelled".into());
        }
        return Err(format!(
            "pigo exited {:?}: {}",
            status.code(),
            stderr_text.trim()
        ));
    }
    let _ = refresh_brief(roots).await;
    Ok(json!({ "ok": true, "events": events }))
}

/// Regenerate and cache the session brief from the current roots.
pub async fn refresh_brief(roots: &[String]) -> Result<String, String> {
    if roots.is_empty() {
        return Ok(String::new());
    }
    let data_dir = repowiki_data_dir();
    let mut args: Vec<String> = vec!["repowiki".into(), "brief".into()];
    for r in roots {
        args.push("--root".into());
        args.push(r.clone());
    }
    args.push("--data-dir".into());
    args.push(data_dir.to_string_lossy().to_string());
    args.push("--max-bytes".into());
    args.push("4096".into());
    let out = run_pigo(args, None).await?;
    let brief: String = out.chars().take(4096).collect();
    set_brief(roots, brief.clone());
    Ok(brief)
}

/// Query every root and merge the results. `status` stays bound to the first
/// root (it drives one status bar), while list/search/card aggregate across
/// the whole project group (plan §4.2).
async fn query(roots: &[String], cmd: &str, params: &Value) -> Result<Value, String> {
    if roots.is_empty() {
        return Err("--root is required".into());
    }
    match cmd {
        "list" => {
            let mut items = Vec::new();
            let mut last = None;
            for root in roots {
                match query_one(root, cmd, params).await {
                    Ok(v) => {
                        if let Some(arr) = v.get("items").and_then(Value::as_array) {
                            items.extend(arr.iter().cloned());
                        }
                    }
                    Err(e) => last = Some(e),
                }
            }
            if items.is_empty() {
                if let Some(e) = last {
                    return Err(e);
                }
            }
            Ok(json!({ "items": items, "total": items.len() }))
        }
        "search" => {
            let mut hits = Vec::new();
            let mut last = None;
            for root in roots {
                match query_one(root, cmd, params).await {
                    Ok(v) => {
                        if let Some(arr) = v.get("hits").and_then(Value::as_array) {
                            hits.extend(arr.iter().cloned());
                        }
                    }
                    Err(e) => last = Some(e),
                }
            }
            if hits.is_empty() {
                if let Some(e) = last {
                    return Err(e);
                }
            }
            hits.sort_by(|a, b| {
                let sa = a.get("score").and_then(Value::as_f64).unwrap_or(0.0);
                let sb = b.get("score").and_then(Value::as_f64).unwrap_or(0.0);
                sb.partial_cmp(&sa).unwrap_or(std::cmp::Ordering::Equal)
            });
            Ok(json!({ "hits": hits, "total": hits.len() }))
        }
        "card" => {
            let mut last = String::from("card not found");
            for root in roots {
                match query_one(root, cmd, params).await {
                    Ok(v) => return Ok(v),
                    Err(e) => last = e,
                }
            }
            Err(last)
        }
        _ => query_one(&roots[0], cmd, params).await,
    }
}

async fn query_one(root: &str, cmd: &str, params: &Value) -> Result<Value, String> {
    let data_dir = repowiki_data_dir();
    let mut args: Vec<String> = vec![
        "repowiki".into(),
        cmd.to_string(),
        "--root".into(),
        root.to_string(),
        "--data-dir".into(),
        data_dir.to_string_lossy().to_string(),
        "--json".into(),
    ];
    match cmd {
        "search" => {
            args.push("--query".into());
            args.push(
                params
                    .get("query")
                    .and_then(Value::as_str)
                    .unwrap_or("")
                    .to_string(),
            );
        }
        "card" => {
            args.push("--unit".into());
            args.push(
                params
                    .get("unit")
                    .or_else(|| params.get("unitKey"))
                    .and_then(Value::as_str)
                    .unwrap_or("")
                    .to_string(),
            );
        }
        _ => {}
    }
    let out = run_pigo(args, None).await?;
    serde_json::from_str(out.trim()).map_err(|e| format!("invalid {cmd} JSON: {e}"))
}

/// Run a P1/P2 `pigo repowiki` subcommand over one or more roots and decode
/// its JSON stdout. Unlike `query`, this keeps every --root (graph is a
/// cross-root operation) and forwards arbitrary extra flags.
async fn run_command(roots: &[String], cmd: &str, extra: Vec<String>) -> Result<Value, String> {
    if roots.is_empty() {
        return Err("--root is required".into());
    }
    let data_dir = repowiki_data_dir();
    let mut args: Vec<String> = vec!["repowiki".into(), cmd.to_string()];
    for r in roots {
        args.push("--root".into());
        args.push(r.clone());
    }
    args.push("--data-dir".into());
    args.push(data_dir.to_string_lossy().to_string());
    args.push("--json".into());
    args.extend(extra);
    let out = run_pigo(args, None).await?;
    // `guide --slug ...` without --json prints raw Markdown; with --json it is
    // a single object. Both are valid results, so wrap non-JSON as text.
    let trimmed = out.trim();
    match serde_json::from_str::<Value>(trimmed) {
        Ok(v) => Ok(v),
        Err(_) => Ok(json!({ "body": trimmed.to_string() })),
    }
}

/// Register (or refresh) the Repo Wiki MCP record via host-core. Both remove
/// and upsert MUST carry level="project" + projectPath (plan §8.3).
pub async fn register_mcp(
    state: &Arc<AppState>,
    roots: &[String],
    project_path: &str,
) -> Result<Value, String> {
    if roots.is_empty() || project_path.is_empty() {
        return Err("roots and projectPath are required for MCP registration".into());
    }
    let bin = resolve_pigo_binary()?;
    let data_dir = repowiki_data_dir();
    let id = format!("repowiki-{}", group_hash(roots));
    let mut args: Vec<String> = vec!["repowiki".into(), "serve".into(), "--mcp".into()];
    for r in roots {
        args.push("--root".into());
        args.push(r.clone());
    }
    args.push("--data-dir".into());
    args.push(data_dir.to_string_lossy().to_string());

    let _ = state
        .host
        .call(
            "mcp.remove",
            json!({ "id": id, "level": "project", "projectPath": project_path }),
        )
        .await;
    // Drop any older repowiki record for this same project (its id changes when
    // the root set changes). Other projects' records are untouched.
    if let Ok(listed) = state
        .host
        .call(
            "mcp.list",
            json!({ "level": "project", "projectPath": project_path }),
        )
        .await
    {
        if let Some(servers) = listed.get("servers").and_then(Value::as_array) {
            for server in servers {
                let sid = server.get("id").and_then(Value::as_str).unwrap_or("");
                if sid != id && sid.starts_with("repowiki-") {
                    let _ = state
                        .host
                        .call(
                            "mcp.remove",
                            json!({ "id": sid, "level": "project", "projectPath": project_path }),
                        )
                        .await;
                }
            }
        }
    }
    let server = json!({
        "id": id,
        "label": "Repo Wiki",
        "level": "project",
        "projectPath": project_path,
        "transport": "stdio",
        "command": bin.to_string_lossy(),
        "args": args,
        "enabled": true
    });
    state
        .host
        .call("mcp.upsert", json!({ "server": server }))
        .await
        .map_err(|e| format!("mcp.upsert failed: {e:?}"))
}

fn group_hash(roots: &[String]) -> String {
    let mut sorted = roots.to_vec();
    sorted.sort();
    let mut h = std::collections::hash_map::DefaultHasher::new();
    for r in sorted {
        r.hash(&mut h);
    }
    format!("{:012x}", h.finish())
}

fn envelope(result: Result<Value, String>) -> Value {
    match result {
        Ok(v) => crate::envelope::ok(v),
        Err(e) => crate::envelope::err("REPOWIKI_FAILED", e),
    }
}

/// Shell-owned channels. Returns None so the existing router match continues
/// unchanged for every other channel.
pub async fn try_route(
    app: &AppHandle,
    state: &Arc<AppState>,
    channel: &str,
    params: &Value,
) -> Option<Value> {
    let roots = |p: &Value| -> Vec<String> {
        if let Some(arr) = p.get("roots").and_then(Value::as_array) {
            return arr
                .iter()
                .filter_map(|v| v.as_str().map(str::to_string))
                .collect();
        }
        p.get("root")
            .and_then(Value::as_str)
            .map(|s| vec![s.to_string()])
            .unwrap_or_default()
    };
    let r = roots(params);
    match channel {
        "pi-desktop/repowiki/build" | "repowiki/build" => {
            let semantic = params
                .get("semantic")
                .and_then(Value::as_bool)
                .unwrap_or(false);
            let consent = params
                .get("privacyConsent")
                .and_then(Value::as_bool)
                .unwrap_or(false);
            let provider_id = params
                .get("providerId")
                .and_then(Value::as_str)
                .unwrap_or("");
            let model_id = params.get("modelId").and_then(Value::as_str).unwrap_or("");
            let max_tokens = params.get("maxTokens").and_then(Value::as_i64).unwrap_or(0);
            Some(envelope(
                build(
                    app,
                    state,
                    &r,
                    semantic,
                    consent,
                    provider_id,
                    model_id,
                    max_tokens,
                )
                .await,
            ))
        }
        "pi-desktop/repowiki/status" | "repowiki/status" => {
            Some(envelope(query(&r, "status", params).await))
        }
        "pi-desktop/repowiki/list" | "repowiki/list" => {
            Some(envelope(query(&r, "list", params).await))
        }
        "pi-desktop/repowiki/search" | "repowiki/search" => {
            Some(envelope(query(&r, "search", params).await))
        }
        "pi-desktop/repowiki/card" | "repowiki/card" => {
            Some(envelope(query(&r, "card", params).await))
        }
        "pi-desktop/repowiki/brief" | "repowiki/brief" => Some(envelope(
            refresh_brief(&r).await.map(|b| json!({ "brief": b })),
        )),
        "pi-desktop/repowiki/refresh" | "repowiki/refresh" => {
            let brief = refresh_brief(&r).await;
            let project = params
                .get("projectPath")
                .and_then(Value::as_str)
                .unwrap_or("");
            let mcp = register_mcp(state, &r, project).await;
            Some(envelope(
                brief.map(|b| json!({ "brief": b, "mcp": mcp.ok() })),
            ))
        }
        "pi-desktop/repowiki/registerMcp" | "repowiki/registerMcp" => Some(envelope(
            register_mcp(
                state,
                &r,
                params
                    .get("projectPath")
                    .and_then(Value::as_str)
                    .unwrap_or(""),
            )
            .await,
        )),
        "pi-desktop/repowiki/export" | "repowiki/export" => {
            let out = params.get("out").and_then(Value::as_str).unwrap_or("");
            let mut args: Vec<String> = vec!["repowiki".into(), "export".into()];
            for root in &r {
                args.push("--root".into());
                args.push(root.clone());
            }
            args.push("--data-dir".into());
            args.push(repowiki_data_dir().to_string_lossy().to_string());
            args.push("--out".into());
            args.push(out.to_string());
            Some(envelope(run_pigo(args, None).await.and_then(|s| {
                serde_json::from_str(s.trim()).map_err(|e| e.to_string())
            })))
        }
        // ── P1/P2 additions ──────────────────────────────────────────────
        "pi-desktop/repowiki/guide" | "repowiki/guide" => {
            let mut extra = Vec::new();
            if let Some(slug) = params.get("slug").and_then(Value::as_str) {
                if !slug.is_empty() {
                    extra.push("--slug".into());
                    extra.push(slug.to_string());
                }
            }
            Some(envelope(run_command(&r, "guide", extra).await))
        }
        "pi-desktop/repowiki/graph" | "repowiki/graph" => {
            let mut extra = Vec::new();
            if let Some(out) = params
                .get("out")
                .and_then(Value::as_str)
                .filter(|s| !s.is_empty())
            {
                extra.push("--out".into());
                extra.push(out.to_string());
            }
            Some(envelope(run_command(&r, "graph", extra).await))
        }
        "pi-desktop/repowiki/overlay" | "repowiki/overlay" => {
            let op = params.get("op").and_then(Value::as_str).unwrap_or("list");
            let mut extra = vec!["--op".into(), op.to_string()];
            if let Some(unit) = params
                .get("unit")
                .and_then(Value::as_str)
                .filter(|s| !s.is_empty())
            {
                extra.push("--unit".into());
                extra.push(unit.to_string());
            }
            if let Some(text) = params.get("text").and_then(Value::as_str) {
                extra.push("--text".into());
                extra.push(text.to_string());
            }
            if let Some(hash) = params
                .get("sourceHash")
                .and_then(Value::as_str)
                .filter(|s| !s.is_empty())
            {
                extra.push("--source-hash".into());
                extra.push(hash.to_string());
            }
            Some(envelope(run_command(&r, "overlay", extra).await))
        }
        "pi-desktop/repowiki/jobs" | "repowiki/jobs" => {
            let mut extra = Vec::new();
            if let Some(job) = params
                .get("job")
                .and_then(Value::as_str)
                .filter(|s| !s.is_empty())
            {
                extra.push("--job".into());
                extra.push(job.to_string());
            }
            Some(envelope(run_command(&r, "jobs", extra).await))
        }
        "pi-desktop/repowiki/cancel" | "repowiki/cancel" => {
            Some(envelope(Ok(json!({ "cancelled": cancel_build(&r) }))))
        }
        // Evidence jump: the renderer switches to Files and reveals the range
        // (plan §9). This is a new front-end <-> Rust channel.
        "pi-desktop/files/openAtLine" | "files.openAtLine" => {
            let _ = app.emit("pi-desktop/files/event/openAtLine", params.clone());
            Some(crate::envelope::ok(json!({})))
        }
        _ => None,
    }
}
