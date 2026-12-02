package store

// schemaSQL is the full state.db schema (plan §6). Every table carries
// build_id so a failed/cancelled build can be dropped with a single cascade
// delete, and readers only ever consult meta.active_build_id.
//
// cards_fts is a contentless-by-convention FTS5 table: we rebuild it from the
// winning build inside the same transaction that flips active_build_id, so the
// index can never be half old / half new.
const schemaSQL = `
CREATE TABLE IF NOT EXISTS meta (
  key TEXT PRIMARY KEY,
  value TEXT NOT NULL
);

CREATE TABLE IF NOT EXISTS builds (
  id INTEGER PRIMARY KEY,
  tree_hash TEXT NOT NULL,
  status TEXT NOT NULL,
  engine_ver TEXT NOT NULL,
  prompt_ver TEXT NOT NULL,
  schema_ver INTEGER NOT NULL,
  stats_json TEXT,
  started_at TEXT NOT NULL,
  finished_at TEXT
);

CREATE TABLE IF NOT EXISTS files (
  build_id INTEGER NOT NULL REFERENCES builds(id) ON DELETE CASCADE,
  path TEXT NOT NULL,
  blob_hash TEXT NOT NULL,
  lang TEXT NOT NULL,
  kind TEXT NOT NULL,
  excluded INTEGER NOT NULL DEFAULT 0,
  PRIMARY KEY (build_id, path)
);

CREATE TABLE IF NOT EXISTS units (
  build_id INTEGER NOT NULL REFERENCES builds(id) ON DELETE CASCADE,
  id TEXT NOT NULL,
  kind TEXT NOT NULL,
  display_name TEXT,
  lang TEXT NOT NULL,
  engine TEXT NOT NULL,
  confidence TEXT NOT NULL,
  root_dir TEXT NOT NULL,
  input_hash TEXT NOT NULL DEFAULT '',
  PRIMARY KEY (build_id, id)
);

CREATE TABLE IF NOT EXISTS symbols (
  build_id INTEGER NOT NULL REFERENCES builds(id) ON DELETE CASCADE,
  id INTEGER NOT NULL,
  unit_id TEXT NOT NULL,
  file_path TEXT NOT NULL,
  symbol_key TEXT NOT NULL,
  name TEXT NOT NULL,
  kind TEXT NOT NULL,
  start_line INTEGER NOT NULL,
  end_line INTEGER NOT NULL,
  exported INTEGER NOT NULL DEFAULT 0,
  doc TEXT,
  PRIMARY KEY (build_id, id)
);
CREATE INDEX IF NOT EXISTS idx_symbols_key  ON symbols(build_id, symbol_key);
CREATE INDEX IF NOT EXISTS idx_symbols_file ON symbols(build_id, file_path);

CREATE TABLE IF NOT EXISTS edges (
  build_id INTEGER NOT NULL REFERENCES builds(id) ON DELETE CASCADE,
  src_symbol INTEGER NOT NULL,
  dst_symbol INTEGER NOT NULL,
  type TEXT NOT NULL,
  origin TEXT NOT NULL,
  confidence REAL NOT NULL DEFAULT 1.0,
  evidence_json TEXT,
  UNIQUE (build_id, src_symbol, dst_symbol, type)
);

CREATE TABLE IF NOT EXISTS cards (
  build_id INTEGER NOT NULL REFERENCES builds(id) ON DELETE CASCADE,
  id TEXT NOT NULL,
  unit_id TEXT,
  type TEXT NOT NULL,
  title TEXT NOT NULL,
  summary TEXT NOT NULL DEFAULT '',
  body_json TEXT NOT NULL,
  search_text TEXT NOT NULL,
  input_hash TEXT NOT NULL,
  prompt_ver TEXT NOT NULL,
  engine TEXT NOT NULL,
  confidence TEXT NOT NULL,
  updated_at TEXT NOT NULL,
  PRIMARY KEY (build_id, id)
);

CREATE TABLE IF NOT EXISTS card_snippets (
  build_id INTEGER NOT NULL REFERENCES builds(id) ON DELETE CASCADE,
  card_id TEXT NOT NULL,
  file_path TEXT NOT NULL,
  symbol_key TEXT NOT NULL DEFAULT '',
  start_line INTEGER NOT NULL DEFAULT 0,
  end_line INTEGER NOT NULL DEFAULT 0,
  frag_hash TEXT,
  PRIMARY KEY (build_id, card_id, file_path, symbol_key, start_line)
);
CREATE INDEX IF NOT EXISTS idx_snippets_file ON card_snippets(build_id, file_path);

CREATE TABLE IF NOT EXISTS overlay_meta (
  unit_id TEXT PRIMARY KEY,
  path TEXT NOT NULL,
  source_hash TEXT,
  updated_at TEXT
);

CREATE VIRTUAL TABLE IF NOT EXISTS cards_fts USING fts5(
  card_id UNINDEXED,
  search_text,
  tokenize='unicode61'
);

CREATE TABLE IF NOT EXISTS jobs (
  id TEXT PRIMARY KEY,
  type TEXT NOT NULL,
  build_id INTEGER,
  status TEXT NOT NULL,
  cursor TEXT,
  total INTEGER,
  done INTEGER,
  token_used INTEGER DEFAULT 0,
  token_budget INTEGER,
  error TEXT,
  created_at TEXT NOT NULL,
  updated_at TEXT NOT NULL
);

CREATE TABLE IF NOT EXISTS llm_calls (
  id INTEGER PRIMARY KEY,
  job_id TEXT,
  stage TEXT NOT NULL,
  model TEXT NOT NULL,
  endpoint TEXT NOT NULL,
  api_style TEXT NOT NULL,
  structured_mode TEXT NOT NULL,
  in_tokens INTEGER,
  out_tokens INTEGER,
  latency_ms INTEGER,
  cache_hit INTEGER NOT NULL DEFAULT 0,
  created_at TEXT NOT NULL
);

CREATE TABLE IF NOT EXISTS guides (
  build_id INTEGER NOT NULL REFERENCES builds(id) ON DELETE CASCADE,
  slug TEXT NOT NULL,
  title TEXT NOT NULL,
  body_md TEXT NOT NULL,
  PRIMARY KEY (build_id, slug)
);
`
