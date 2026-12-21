/** Shared public types grouped by the owning application domain. */
import type { ActivationScope } from "../activation.js";
import type { SubagentThinkingLevel } from "./models.js";

/** The filesystem level that owns an agent capability. */
export type AgentCapabilityLevel = "global" | "project";

/** A settings-page query for one capability column. */
export type AgentCapabilityQuery = {
  level: AgentCapabilityLevel;
  projectPath?: string;
};

/** Transport of an MCP server the user configured themselves. */
export type McpTransport = "stdio" | "http";

/**
 * An MCP server the user added directly, without a plugin around it.
 *
 * The shape deliberately mirrors `contributes.mcpServers` (ADR 0038) so both
 * kinds go through one client implementation; what differs is ownership. A user
 * server has no plugin to grant permissions to, so its consent is the act of
 * typing the command or the URL, and its credentials come from `env`/`headers`
 * on the record instead of a plugin's settings.
 */
export type McpServerRecord = {
  id: string;
  label: string;
  /** Filesystem ownership, present for the Agent settings management page. */
  level?: AgentCapabilityLevel;
  /** Project root when `level === "project"`. */
  projectPath?: string;
  /** Absolute config path; never used for activation state. */
  path?: string;
  description?: string;
  transport: McpTransport;
  /** stdio: executable name or absolute path. */
  command?: string;
  args?: string[];
  env?: Record<string, string>;
  /** http: absolute endpoint; HTTP is allowed for local and LAN servers. */
  url?: string;
  headers?: Record<string, string>;
  enabled: boolean;
  scope?: ActivationScope;
  createdAt: string;
  updatedAt: string;
};

/** Fields accepted when creating or editing a user MCP server. */
export type McpServerInput = {
  id: string;
  label?: string;
  level?: AgentCapabilityLevel;
  projectPath?: string;
  description?: string;
  transport: McpTransport;
  command?: string;
  args?: string[];
  env?: Record<string, string>;
  url?: string;
  headers?: Record<string, string>;
  enabled?: boolean;
  scope?: ActivationScope;
};

export type McpConnectionState = "idle" | "connecting" | "ready" | "failed";

/** Live connection state of one user MCP server, as the Extensions page shows it. */
export type McpServerStatus = {
  serverId: string;
  state: McpConnectionState;
  /** Tools discovered by the last successful `tools/list`. */
  toolCount: number;
  toolNames?: string[];
  message?: string;
  updatedAt: number;
};

/** A user MCP server plus whatever the runtime knows about its connection. */
export type McpServerView = McpServerRecord & {
  status?: McpServerStatus;
};

/**
 * State of the external AOCI cognition index for the open project.
 *
 * AOCI-CODE is a source-available tool the user installs themselves; pigo only
 * discovers it, registers its MCP server for projects that carry `aoci.txt`,
 * and opens its panel. `detail` explains the first thing that is missing.
 */
/**
 * The index's own facts, from `aoci status --json`. Present only when the
 * project has an index and a usable binary; pigo never derives these itself.
 */
export type AociIndexState = {
  /** Indexed objects (one Entry per file or table). */
  entries: number;
  baselineExists: boolean;
  baselineFiles: number;
  baselineUpdated?: string;
  /** `undefined` when the machine did not state it. */
  aligned?: boolean;
  /** The machine's own next step, shown as advice rather than parsed. */
  nextAction?: string;
  pending: {
    missing: number;
    stale: number;
    orphan: number;
    unbaselined: number;
  };
  /** Volume id (`code` / `meta` / `database`) → `present` / `absent` / … */
  volumes?: Record<string, string>;
};

/** The project-scoped MCP record pigo maintains, as host-core reports it. */
export type AociRecord = {
  id: string;
  label?: string;
  level?: string;
  projectPath?: string;
  command?: string;
  args?: string[];
  enabled?: boolean;
};

export type AociStatus = {
  /** The binary was found on PATH, an install directory, or the env override. */
  installed: boolean;
  bin?: string;
  /** Path saved in Settings → Agent → Cognition index; empty means auto-detect. */
  configuredPath: string;
  /** Which of the four lookups produced `bin`; `none` when nothing resolved. */
  source: "settings" | "env" | "path" | "none";
  /** Whatever `aoci --version` printed, for diagnostics. */
  version?: string;
  /** The reported version meets the documented floor. */
  versionOk: boolean;
  projectPath?: string;
  /** `<project>/aoci.txt` exists, i.e. the project was initialized. */
  projectEnabled: boolean;
  /** The project-scoped MCP record pigo owns is in place. */
  registered: boolean;
  detail?: string;
  /** Stored index language; empty means "follow the interface language". */
  locale?: string;
  /** The project-scoped MCP record, for the read-only block in Settings. */
  record?: AociRecord;
  /** Absent on `sync` (the prompt path must stay cheap) and before `init`. */
  index?: AociIndexState;
};

/** One CLI invocation, rendered verbatim so a failure keeps the tool's words. */
export type AociStep = {
  name: string;
  code?: number | null;
  /** The step's own verdict; `verify`/`check` exit 1 for an unaligned index. */
  ok: boolean;
  stdout: string;
  stderr: string;
  durationMs: number;
};

/**
 * What `scan --json` estimates for the model's authoring work. The numbers are
 * the official ones, not a pigo estimate.
 */
export type AociEstimate = {
  targets?: number;
  rounds?: number;
  parallelBatches?: number;
  parallelRounds?: number;
  sourceLines?: number;
  batchLimit?: number;
};

export type AociInitializeResult = {
  ok: boolean;
  /** `baseline`: an existing baseline must be updated through the MCP tools. */
  blocked?: "baseline";
  steps: AociStep[];
  estimate?: AociEstimate;
  status: AociStatus;
};

export type AociFinding = {
  code: string;
  domain?: string;
  target?: string;
};

export type AociVerifyResult = {
  ok: boolean;
  structureValid: boolean;
  aligned: boolean;
  findings: AociFinding[];
  nextAction?: string;
  steps: AociStep[];
  status: AociStatus;
};

/**
 * A skill document the user owns, stored under `~/.agents/skills` or a
 * project's `.agents/skills` directory.
 *
 * Reaches the model through the same catalog-plus-`Skill`-tool path as built-in
 * and plugin skills (D174), so the three are indistinguishable once loaded.
 */
export type UserSkillRecord = {
  /** Slug used both as the directory name and as the id the model passes. */
  id: string;
  name: string;
  /** Filesystem ownership, present for the Agent settings management page. */
  level?: AgentCapabilityLevel;
  /** Project root when `level === "project"`. */
  projectPath?: string;
  description?: string;
  enabled: boolean;
  scope?: ActivationScope;
  /** `created` writes a template; `imported` copies an existing document. */
  source: "created" | "imported";
  /** Absolute path of the document, for opening it in the editor. */
  path: string;
  /** Bytes of the document, so the list can flag one that grew past the cap. */
  sizeBytes: number;
  createdAt: string;
  updatedAt: string;
};

export type UserSkillInput = {
  id?: string;
  name: string;
  level?: AgentCapabilityLevel;
  projectPath?: string;
  description?: string;
  body?: string;
  enabled?: boolean;
  scope?: ActivationScope;
};

/**
 * A global subagent definition the user owns, stored as `~/.agents/subagents/<id>.md`
 * (D202, ADR 0063). Project roots do not provide subagent definitions.
 *
 * `id` and `name` are deliberately the same string: the name
 * is the handle the model passes to `Task`, and keeping the document named after
 * it is what lets the UI tell which source won a name.
 */
export type UserSubagentRecord = {
  id: string;
  name: string;
  /** Subagents are global-only; the level is explicit for the settings API. */
  level?: "global";
  description: string;
  enabled: boolean;
  scope?: ActivationScope;
  /**
   * Resolved tool grant, never empty. May start with `inherit` when the
   * document opts into the parent session catalog (ADR 0246).
   */
  tools: string[];
  /** `<provider>/<model>` pin, resolved against providers at launch. */
  model?: string;
  thinkingLevel?: SubagentThinkingLevel;
  maxTurns?: number;
  /** Output-token cap for one delegate response; omitted follows the model. */
  maxTokens?: number;
  /** Absolute path of the document, for revealing it. */
  path: string;
  sizeBytes: number;
  createdAt: string;
  updatedAt: string;
};

export type UserSubagentInput = {
  id?: string;
  name?: string;
  description?: string;
  body?: string;
  tools?: string[];
  /** Empty string clears the pin; absent leaves it unchanged. */
  model?: string;
  thinkingLevel?: SubagentThinkingLevel | "";
  /** `0` clears the override; absent leaves it unchanged. */
  maxTurns?: number;
  /** `0` clears the cap; absent leaves it unchanged. */
  maxTokens?: number;
  enabled?: boolean;
  scope?: ActivationScope;
};
