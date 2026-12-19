# Cross-surface contract fixtures

These JSON files pin the contracts the Rust host (`desktop/crates/host-core`) and
the Go surfaces (root CLI module, `desktop/sidecar`) must agree on. They are read
by tests on both sides: a change on one side that is not mirrored in the other
turns that side's test red.

| File | Authority | Pinned by |
|---|---|---|
| `tool-schemas.json` | `host-core/src/tools/mod.rs::builtin_tool_defs` | `internal/agenttool/contract_test.go`, `host-core/src/contract_tests.rs` |
| `budgets.json` | host budgets; the `cli` column records the CLI | `internal/agenttool/budget_contract_test.go`, `host-core/src/contract_tests.rs` |
| `mode-tools.json` | `host-core/src/permissions.rs` + `builtin_tool_defs` | `sidecar/internal/runtime/tools_contract_test.go`, `host-core/src/contract_tests.rs` |
| `compaction-record.json` | `host-core/src/transcripts.rs::CompactionRecord` | `sidecar/internal/runtime/compaction_record_test.go`, `host-core/src/contract_tests.rs` |
| `skill-limits.json` | `internal/runtime/skills.go::validateSkillName` | `internal/runtime/skills_contract_test.go`, `host-core/src/contract_tests.rs` |

## Rules

1. **Authority direction is fixed.** For tool schemas and budgets the host is the
   reference; the CLI aligns to it. `skill-limits.json` is the exception: its
   authority is the agentskills.io rules implemented by the CLI.
2. **Every difference must be declared.** Any field where `host != cli` carries
   `difference: {reason, decision}`; a missing declaration fails the test. The
   `decision` string names the `decisions-log` entry; the machine check asserts
   the entry title exists, line numbers are locators only.
3. **The generator only owns host-derived fields.** `UPDATE_CONTRACTS=1 cargo test
   -p host-core contract` refreshes `properties`/`required` in
   `tool-schemas.json` and the `host` values in `budgets.json`. Hand-maintained
   keys (`cliExtras`, `difference`, `sidecarOwned`, `allowedExtra`) are preserved
   verbatim; the generator must never rewrite the whole file. CI only verifies.
4. **Test-only loading.** The Go loader lives in `internal/contractspec` and must
   only be imported from `_test.go` files. Packaged binaries (the CLI and the
   sidecar shipped in the app) run outside the repository and have no `contracts/`
   directory; set `CONTRACTS_DIR` if a fixture ever needs to travel with a
   package.

## Compile-time dependency on the repository root

`desktop/crates/host-core/src/contract_tests.rs` embeds these files with
`include_str!("../../../../contracts/<name>.json")`, which resolves four levels
up from `src/` to the repository root. The entire monorepo must therefore be
checked out: **`desktop/` cannot be built or tested as a standalone tree.**
`desktop/sidecar/go.mod` already depends on the repository root to the same
degree (`replace github.com/smallnest/pigo => ../..`), so the fixture adds no new
direction of dependency.
