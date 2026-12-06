//! Provider model listing: cache path via host-core, live discovery over the
//! provider's /models endpoint (vendor-account rows read their account catalog
//! instead), and models.dev metadata decoration (ADR 0134).

use std::time::Duration;

use serde_json::{json, Value};

const DISCOVERY_TIMEOUT: Duration = Duration::from_secs(10);
const OAUTH_AUTH_KIND: &str = "oauth";

fn str_field<'a>(value: &'a Value, key: &str) -> Option<&'a str> {
    value
        .get(key)
        .and_then(|v| v.as_str())
        .filter(|s| !s.trim().is_empty())
}

/// One row returned by a provider `/models` probe. Endpoint-advertised limits
/// are optional because several published APIs only return ids.
#[derive(Debug, Clone, PartialEq, Eq)]
struct DiscoveredModelRow {
    id: String,
    display_name: String,
    source: String,
    context_window: Option<u64>,
    max_tokens: Option<u64>,
}

fn positive_u64(value: Option<&Value>) -> Option<u64> {
    let value = value?;
    if let Some(number) = value.as_u64() {
        return (number > 0).then_some(number);
    }
    if let Some(number) = value.as_i64() {
        return (number > 0).then(|| number as u64);
    }
    value
        .as_str()
        .and_then(|text| text.trim().parse::<u64>().ok())
        .filter(|number| *number > 0)
}

/// First positive integer found at any of the JSON pointers. Providers publish
/// the same concept under several names (`context_length`, `max_model_len`,
/// `inputTokenLimit`, …), so callers pass the accepted aliases in priority
/// order.
fn first_u64(value: &Value, pointers: &[&str]) -> Option<u64> {
    pointers
        .iter()
        .find_map(|pointer| positive_u64(value.pointer(pointer)))
}

fn discovered_limits(entry: &Value) -> (Option<u64>, Option<u64>) {
    let context_window = first_u64(
        entry,
        &[
            "/context_length",
            "/context_window",
            "/max_model_len",
            "/max_input_tokens",
            "/inputTokenLimit",
            "/limit/context",
            "/top_provider/context_length",
        ],
    );
    let max_tokens = first_u64(
        entry,
        &[
            "/max_output_tokens",
            "/max_completion_tokens",
            "/max_tokens",
            "/outputTokenLimit",
            "/limit/output",
            "/top_provider/max_completion_tokens",
        ],
    );
    (context_window, max_tokens)
}

fn ensure_limit_object(info: &mut Value) {
    if !info.get("limit").is_some_and(Value::is_object) {
        info["limit"] = json!({});
    }
}

/// Endpoint-advertised limits are the most specific published evidence, so
/// they replace models.dev / generic values. A missing field keeps the
/// catalog value rather than erasing it.
fn apply_discovered_limits(info: &mut Value, context_window: Option<u64>, max_tokens: Option<u64>) {
    if let Some(value) = context_window {
        info["contextWindow"] = json!(value);
        ensure_limit_object(info);
        info["limit"]["context"] = json!(value);
        info["limit"]["input"] = json!(value);
    }
    if let Some(value) = max_tokens {
        info["maxTokens"] = json!(value);
        ensure_limit_object(info);
        info["limit"]["output"] = json!(value);
    }
}

/// Generic metadata row when the catalog has no record for the model. A model
/// absent from models.dev stays runnable with conservative text defaults
/// (ADR 0134 §6).
fn generic_model_info(
    model_id: &str,
    display_name: &str,
    provider_id: &str,
    source: &str,
) -> Value {
    json!({
        "modelId": model_id,
        "displayName": if display_name.trim().is_empty() { model_id } else { display_name },
        "providerId": provider_id,
        "modalities": { "input": ["text"], "output": ["text"] },
        "reasoning": false,
        "capabilities": ["text"],
        "supportedThinkingLevels": [],
        "source": source,
        "limit": { "context": 128_000, "input": 128_000, "output": 8_192 },
        "contextWindow": 128_000,
        "maxTokens": 8_192,
    })
}

/// One ModelInfo row: published models.dev metadata when available, the
/// generic shape otherwise, with endpoint-advertised limits winning over both.
fn decorate(
    state: &crate::state::AppState,
    row: &DiscoveredModelRow,
    provider_id: &str,
    vendor_key: &str,
    base_url: &str,
) -> Value {
    let mut info = state
        .catalog
        .find_model(vendor_key, base_url, &row.id)
        .map(|model| model.to_model_info(provider_id, &row.source))
        .unwrap_or_else(|| {
            generic_model_info(&row.id, &row.display_name, provider_id, &row.source)
        });
    apply_discovered_limits(&mut info, row.context_window, row.max_tokens);
    info
}

/// `modelListRequest` port: endpoint + auth headers per wire API style.
fn model_list_request(
    base_url: &str,
    api_key: &str,
    api_style: &str,
    custom_headers: Option<&Value>,
) -> (String, Vec<(String, String)>) {
    let base = base_url.trim().trim_end_matches('/').to_string();
    let mut headers: Vec<(String, String)> = Vec::new();
    let url;
    match api_style {
        "google_generative_ai" => {
            url = format!("{base}/models?pageSize=1000{}", {
                if api_key.is_empty() {
                    String::new()
                } else {
                    format!("&key={api_key}")
                }
            });
        }
        "anthropic_messages" => {
            let root = if base.ends_with("/v1") {
                base.clone()
            } else {
                format!("{base}/v1")
            };
            url = format!("{root}/models?limit=1000");
            if !api_key.is_empty() {
                headers.push(("x-api-key".into(), api_key.to_string()));
            }
            headers.push(("anthropic-version".into(), "2023-06-01".into()));
        }
        _ => {
            url = format!("{base}/models");
            if !api_key.is_empty() {
                headers.push(("Authorization".into(), format!("Bearer {api_key}")));
            }
        }
    }
    if let Some(Value::Object(map)) = custom_headers {
        for (key, value) in map {
            if let Some(v) = value.as_str() {
                headers.push((key.clone(), v.to_string()));
            }
        }
    }
    (url, headers)
}

/// `normalizeModelList` port: google / openai-style {data:[…]} / bare array.
/// Only the endpoint's own limit fields are kept; models.dev decoration runs
/// later and must not erase values the API actually advertised.
fn normalize_model_list(api_style: &str, body: &Value) -> Vec<DiscoveredModelRow> {
    let mut out: Vec<DiscoveredModelRow> = Vec::new();
    let mut push = |entry: &Value, model_id: &str, display_name: &str| {
        if model_id.is_empty() {
            return;
        }
        if out.iter().any(|row| row.id == model_id) {
            return;
        }
        let display = if display_name.trim().is_empty() {
            model_id
        } else {
            display_name
        };
        let (context_window, max_tokens) = discovered_limits(entry);
        out.push(DiscoveredModelRow {
            id: model_id.to_string(),
            display_name: display.to_string(),
            source: "discovered".to_string(),
            context_window,
            max_tokens,
        });
    };
    if api_style == "google_generative_ai" {
        if let Some(models) = body.get("models").and_then(|m| m.as_array()) {
            for entry in models {
                let raw = str_field(entry, "name").unwrap_or("");
                let id = raw.strip_prefix("models/").unwrap_or(raw);
                push(entry, id, str_field(entry, "displayName").unwrap_or(""));
            }
        }
        return out;
    }
    let data = body
        .get("data")
        .and_then(|d| d.as_array())
        .or_else(|| body.as_array())
        .cloned()
        .unwrap_or_default();
    for entry in data {
        push(
            &entry,
            str_field(&entry, "id").unwrap_or(""),
            str_field(&entry, "display_name").unwrap_or(""),
        );
    }
    out
}

fn http_get(url: &str, headers: &[(String, String)]) -> Result<Value, String> {
    let agent = ureq::AgentBuilder::new().timeout(DISCOVERY_TIMEOUT).build();
    let mut request = agent.get(url);
    for (key, value) in headers {
        request = request.set(key, value);
    }
    let response = request
        .call()
        .map_err(|e| format!("model list request failed: {e}"))?;
    let text = response
        .into_string()
        .map_err(|e| format!("model list body read failed: {e}"))?;
    serde_json::from_str(&text).map_err(|e| format!("model list response parse failed: {e}"))
}

pub async fn list_models(state: &crate::state::AppState, params: &Value) -> Value {
    let host = &state.host;
    // Request shape: `string` providerId or an options object.
    let (req_provider_id, req_base_url, req_api_key, req_api_style, source) =
        if let Some(id) = params.as_str() {
            (
                id.to_string(),
                String::new(),
                String::new(),
                String::new(),
                String::new(),
            )
        } else {
            (
                str_field(params, "providerId").unwrap_or("").to_string(),
                str_field(params, "baseUrl").unwrap_or("").to_string(),
                str_field(params, "apiKey").unwrap_or("").to_string(),
                str_field(params, "apiStyle").unwrap_or("").to_string(),
                str_field(params, "source").unwrap_or("").to_string(),
            )
        };

    let providers = match host
        .call("providers.list", json!({ "includeDisabled": true }))
        .await
    {
        Ok(p) => p
            .get("providers")
            .and_then(|r| r.as_array())
            .cloned()
            .unwrap_or_default(),
        Err(e) => return crate::envelope::envelope_from_rpc("host", &e),
    };
    let provider = providers
        .iter()
        .find(|p| p.get("id").and_then(|v| v.as_str()) == Some(req_provider_id.as_str()));
    let provider_id = provider
        .and_then(|p| p.get("id"))
        .and_then(|v| v.as_str())
        .unwrap_or("")
        .to_string();
    let base_url = if !req_base_url.is_empty() {
        req_base_url.clone()
    } else {
        provider
            .and_then(|p| str_field(p, "baseUrl"))
            .unwrap_or("")
            .to_string()
    };
    let api_style = if !req_api_style.is_empty() {
        req_api_style.clone()
    } else {
        provider
            .and_then(|p| str_field(p, "apiStyle"))
            .unwrap_or("chat_completions")
            .to_string()
    };

    let vendor_key = provider
        .and_then(|p| str_field(p, "vendorKey"))
        .unwrap_or("custom")
        .to_string();
    let decorate_all = |rows: &[DiscoveredModelRow]| -> Vec<Value> {
        rows.iter()
            .map(|row| decorate(state, row, &provider_id, &vendor_key, &base_url))
            .collect()
    };

    // Configured bindings always stay visible (withConfiguredBindings port).
    // Their limits are used when the endpoint no longer advertises the model,
    // so a saved model keeps the numbers the user configured.
    let configured_rows: Vec<DiscoveredModelRow> = provider
        .and_then(|p| p.get("models").and_then(Value::as_array))
        .map(|models| {
            models
                .iter()
                .filter_map(|binding| {
                    let id = str_field(binding, "id")?.to_string();
                    Some(DiscoveredModelRow {
                        id: id.clone(),
                        display_name: id,
                        source: "user".to_string(),
                        context_window: positive_u64(binding.get("contextWindow")),
                        max_tokens: positive_u64(binding.get("maxTokens")),
                    })
                })
                .collect()
        })
        .unwrap_or_default();

    if source == "cache" {
        if provider.is_some() {
            let mut seen: Vec<DiscoveredModelRow> = Vec::new();
            if let Ok(cached) = host
                .call("providers.listModels", json!({ "providerId": provider_id }))
                .await
            {
                for model in cached
                    .get("models")
                    .and_then(|m| m.as_array())
                    .cloned()
                    .unwrap_or_default()
                {
                    let id = str_field(&model, "modelId").unwrap_or("").to_string();
                    let display = str_field(&model, "displayName").unwrap_or("").to_string();
                    let src = str_field(&model, "source")
                        .unwrap_or("discovered")
                        .to_string();
                    if !id.is_empty() && !seen.iter().any(|row| row.id == id) {
                        seen.push(DiscoveredModelRow {
                            id,
                            display_name: display,
                            source: src,
                            context_window: positive_u64(model.get("contextWindow")),
                            max_tokens: positive_u64(model.get("maxTokens")),
                        });
                    }
                }
            }
            for binding in &configured_rows {
                if !seen.iter().any(|row| row.id == binding.id) {
                    seen.push(binding.clone());
                }
            }
            if !seen.is_empty() {
                return crate::envelope::ok(json!({
                    "models": decorate_all(&seen),
                    "source": "cache",
                }));
            }
            let fallback = provider
                .and_then(|p| str_field(p, "defaultModelId"))
                .map(|id| {
                    configured_rows
                        .iter()
                        .find(|row| row.id == id)
                        .cloned()
                        .unwrap_or_else(|| DiscoveredModelRow {
                            id: id.to_string(),
                            display_name: id.to_string(),
                            source: "user".to_string(),
                            context_window: None,
                            max_tokens: None,
                        })
                })
                .into_iter()
                .collect::<Vec<_>>();
            return crate::envelope::ok(json!({
                "models": decorate_all(&fallback),
                "source": "fallback",
            }));
        }
        return crate::envelope::ok(json!({ "models": [], "source": "fallback" }));
    }

    // A vendor account has no API key to probe, so its model list comes from
    // the published catalog (an account-scoped endpoint could narrow it later)
    // plus any explicitly configured bindings.
    let is_vendor = provider
        .and_then(|p| str_field(p, "authKind"))
        .map(|k| k == OAUTH_AUTH_KIND)
        .unwrap_or(false);
    if is_vendor {
        // An account-scoped vendor catalog is narrower than models.dev: Copilot
        // lists what the subscription includes and Radius lists its gateway
        // models. A failed live read falls back to the published catalog.
        let account_ids = if provider_id.is_empty() {
            None
        } else {
            crate::oauth::account_model_ids(state, &provider_id, true).await
        };
        let mut seen: Vec<DiscoveredModelRow> = match account_ids.filter(|ids| !ids.is_empty()) {
            Some(ids) => ids
                .into_iter()
                .map(|id| DiscoveredModelRow {
                    display_name: id.clone(),
                    id,
                    source: "catalog".to_string(),
                    context_window: None,
                    max_tokens: None,
                })
                .collect(),
            None => state
                .catalog
                .models_for_provider(&vendor_key, &base_url)
                .into_iter()
                .map(|model| DiscoveredModelRow {
                    id: model.model_id().to_string(),
                    display_name: model.display_name(),
                    source: "bundled".to_string(),
                    context_window: None,
                    max_tokens: None,
                })
                .collect(),
        };
        for binding in &configured_rows {
            if !seen.iter().any(|row| row.id == binding.id) {
                seen.push(binding.clone());
            }
        }
        let discovered = !seen.is_empty();
        return crate::envelope::ok(json!({
            "models": decorate_all(&seen),
            "source": if discovered { "catalog" } else { "fallback" },
        }));
    }

    let mut api_key = req_api_key.clone();
    if api_key.is_empty() && provider.is_some() {
        match host
            .call("providers.getSecret", json!({ "id": provider_id }))
            .await
        {
            Ok(secret) => {
                api_key = str_field(&secret, "value").unwrap_or("").to_string();
            }
            Err(e) => return crate::envelope::envelope_from_rpc("host", &e),
        }
    }

    let custom_headers = params.get("headers").cloned();
    let (url, headers) =
        model_list_request(&base_url, &api_key, &api_style, custom_headers.as_ref());
    // Blocking HTTP off the async workers.
    let fetch = tauri::async_runtime::spawn_blocking(move || http_get(&url, &headers))
        .await
        .unwrap_or_else(|e| Err(format!("discovery task failed: {e}")));
    let body = match fetch {
        Ok(body) => body,
        Err(e) => return crate::envelope::err("NETWORK_ERROR", e),
    };

    let mut rows = normalize_model_list(&api_style, &body);
    for binding in &configured_rows {
        if !rows.iter().any(|row| row.id == binding.id) {
            rows.push(binding.clone());
        }
    }

    // Cache onto the provider row when the probed endpoint is the saved one.
    if provider.is_some() {
        let saved_base = provider
            .and_then(|p| str_field(p, "baseUrl"))
            .unwrap_or("")
            .trim_end_matches('/')
            .to_string();
        let saved_style = provider
            .and_then(|p| str_field(p, "apiStyle"))
            .unwrap_or("chat_completions");
        if base_url.trim_end_matches('/') == saved_base && api_style == saved_style {
            let plain: Vec<Value> = rows
                .iter()
                .map(|row| {
                    json!({
                        "modelId": row.id,
                        "displayName": row.display_name,
                        "source": row.source,
                        "contextWindow": row.context_window,
                    })
                })
                .collect();
            let _ = host
                .call(
                    "providers.cacheModels",
                    json!({ "providerId": provider_id, "models": plain }),
                )
                .await;
        }
    }

    crate::envelope::ok(json!({
        "models": decorate_all(&rows),
        "source": "remote",
    }))
}

#[cfg(test)]
mod tests {
    use super::{apply_discovered_limits, generic_model_info, normalize_model_list};
    use serde_json::json;

    #[test]
    fn endpoint_limits_are_read_from_openai_style_rows() {
        let body = json!({
            "data": [{
                "id": "deepseek-flash",
                "display_name": "DeepSeek Flash",
                "context_length": 1_000_000,
                "max_output_tokens": 384_000
            }]
        });
        let rows = normalize_model_list("chat_completions", &body);
        assert_eq!(rows.len(), 1);
        assert_eq!(rows[0].context_window, Some(1_000_000));
        assert_eq!(rows[0].max_tokens, Some(384_000));
    }

    #[test]
    fn endpoint_limits_are_read_from_google_style_rows() {
        let body = json!({
            "models": [{
                "name": "models/gemini-x",
                "displayName": "Gemini X",
                "inputTokenLimit": 2_000_000,
                "outputTokenLimit": 65_536
            }]
        });
        let rows = normalize_model_list("google_generative_ai", &body);
        assert_eq!(rows[0].id, "gemini-x");
        assert_eq!(rows[0].context_window, Some(2_000_000));
        assert_eq!(rows[0].max_tokens, Some(65_536));
    }

    #[test]
    fn advertised_limits_replace_generic_defaults() {
        let mut info = generic_model_info("m", "M", "p", "discovered");
        apply_discovered_limits(&mut info, Some(500_000), Some(32_000));
        assert_eq!(info["contextWindow"], json!(500_000));
        assert_eq!(info["limit"]["context"], json!(500_000));
        assert_eq!(info["limit"]["input"], json!(500_000));
        assert_eq!(info["maxTokens"], json!(32_000));
        assert_eq!(info["limit"]["output"], json!(32_000));
    }

    #[test]
    fn missing_endpoint_limits_keep_the_catalog_values() {
        let mut info = json!({
            "contextWindow": 256_000,
            "maxTokens": 16_000,
            "limit": { "context": 256_000, "input": 256_000, "output": 16_000 }
        });
        apply_discovered_limits(&mut info, None, None);
        assert_eq!(info["contextWindow"], json!(256_000));
        assert_eq!(info["maxTokens"], json!(16_000));
    }
}
