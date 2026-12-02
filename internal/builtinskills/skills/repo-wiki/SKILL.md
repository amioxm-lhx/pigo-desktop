---
name: repo-wiki
description: Use the local Repo Wiki to understand a codebase before editing it. Invoke when the user asks "这个仓库是怎么组织的", "这个函数被谁调用", "改动会影响哪里", "repo wiki", "查一下知识库", or before a large refactor where you need the repository map. Reads the read-only MCP tools (repo_status / search_knowledge / get_unit_card / get_change_impact / get_guide / get_dependency_graph).
---

# repo-wiki

Repo Wiki is a locally built, read-only knowledge base for the current workspace.
It lives in app data (never in the working tree), so querying it never modifies
the repository.

## When to use

- Before explaining architecture or onboarding onto an unfamiliar repository.
- Before a refactor: find the affected units and cards.
- When a question is about "where is X defined / who calls X".

## Tools

The desktop registers these tools with an `mcp_<serverId>_` prefix. Use the
suffixed names you see in your tool list.

| Tool | Use |
|---|---|
| `repo_status` | Check whether a knowledge base exists, its coverage and capability level. |
| `search_knowledge` | Natural-language / symbol search over cards. Start here. |
| `get_unit_card` | Read one unit's full card, responsibilities, entrypoints and evidence. |
| `get_change_impact` | Given changed files, list affected units and cards. |
| `get_guide` | Read a human-facing guide page by slug (`overview` / `architecture` / `onboarding`). |
| `get_dependency_graph` | P2 cross-root unit graph: `imports` and `shared_file` relations. |

## Procedure

1. Call `repo_status` first. If it returns `not_built`, tell the user the
   knowledge base has not been built yet and suggest running the Repo Wiki
   build in the Work Panel — do NOT try to build it yourself or guess.
2. `search_knowledge` with the user's question, then `get_unit_card` on the top
   hits. Always follow the `evidence` entries: they point to real file paths and
   line ranges. Verify against the source before making claims.
3. For change questions, call `get_change_impact` with the changed file list;
   then read the returned cards.
4. If results are `overview` / `degraded`, say so explicitly — structural cards
   were built from syntax only and do not include cross-package resolution or
   semantic summaries. A `semantic` confidence card was enriched by an LLM but
   its evidence still comes from the structural pass; verify the source anyway.
5. If `partial: true` is returned, some roots were unavailable; report which
   ones rather than presenting the result as complete.
6. A card may carry an `overlay` — a user-authored note — and `overlayStale`.
   Treat a stale overlay as historical context, not current truth.
7. For cross-repository questions, call `get_dependency_graph`; `shared_file`
   edges connect units in different roots that mention the same relative path.

## Rules

- Never claim a fact that is not backed by an evidence path you have opened.
- Do not write to the repository on behalf of Repo Wiki; it is read-only.
- Keep the brief (≤4KB) in mind: it is already injected into your system prompt
  as "Repo Wiki workspace brief"; use the tools for anything deeper.
