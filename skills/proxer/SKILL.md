---
name: proxer
description: Search and read a local codebase via a SQLite FTS5 index with bounded JSON payloads. Use Proxer for codebase search, bounded reading, structural orientation, and file discovery; pair with LSP for semantic precision and native harness edit tools for mutations (or use Proxer's hash-guarded edit on minimal harnesses). Available as a CLI binary and an MCP stdio server.
---

# Proxer

Proxer indexes a local codebase in SQLite FTS5 and returns bounded JSON payloads. Every command writes JSON to stdout; errors write to stderr and exit non-zero.

## Choosing MCP vs CLI

Prefer the `proxer` MCP server when connected — it avoids shell quoting, passes `edit` content as a JSON argument instead of stdin, and fixes the project root at startup. By default `proxer mcp` runs with `--tools=retrieval` (8 tools); pass `--tools=full` (or `PROXER_TOOLS=full`) to also expose `edit`:

- `mcp__proxer__index` — `{}`
- `mcp__proxer__search` — `{"keyword": "...", "limit": 5, "kind": "all", "max_per_file": 1, "path": "", "glob": "", "lang": "", "mode": "fts", "ignore_case": false}` (`limit` 1..50, `kind` `all|code|test|docs`, `max_per_file` 1..5, `mode` `fts|literal|regex`; 2s refresh cooldown)
- `mcp__proxer__files` — `{"path": "", "glob": "", "lang": "", "kind": "all", "max_depth": 0, "limit": 100}` (`limit` 1..1000, 32 KB cap)
- `mcp__proxer__outline` — `{"filepath": "..."}` (64 KB cap; returns `name_line`/`name_column` LSP hints)
- `mcp__proxer__read` — `{"filepath": "...", "start": 1, "end": 60, "numbered": false}` or `{"filepath": "...", "symbol": "...", "numbered": false}`
- `mcp__proxer__batch_read` — `{"targets": [{"filepath": "...", "symbol": "..."}, {"filepath": "...", "start_line": 1, "end_line": 40}]}` (shared 64 KB cap)
- `mcp__proxer__map` — `{"path": "", "glob": "", "lang": "", "max_bytes": 4096, "max_depth": 0}` (`max_bytes` 1..16384)
- `mcp__proxer__status` — `{"vacuum": false}`
- `mcp__proxer__edit` (`--tools=full` only) — `{"filepath": "...", ...}` using `"start"`/`"end"` + `"content"` (requires `"hash"`), `"old_content"` + `"content"` (+ optional `"occurrence"`), or `"edits": [{"old": "...", "new": "...", "occurrence": 0}]`

Use the CLI binary when no MCP server is connected or when targeting another root:

```bash
./.agents/skills/proxer/scripts/proxer <command>
```

Global flags:

- `--root <path>` — project root (precedence: `--root` → `PROXER_ROOT` → cwd). Relative `-f` paths resolve against this root.
- `--db <path>` — explicit SQLite index path (precedence: `--db` → `PROXER_DB` → project `.proxer.db` or harness `<skillDir>/database/<repo>-<hash12>.db`).

## Tool Routing: Proxer + LSP + Native Tools

- **Use Proxer** for codebase search (`fts`, `literal`, or `regex` with `--path`/`--glob`/`--lang`), bounded reads (`read`, `read --symbol`, `batch-read`), structural orientation (`map`, `outline`), and file discovery (`files`).
- **Use LSP** for type-aware go-to-definition, find-all-references, compiler diagnostics, and semantic rename (fed with Proxer's `filepath:line` or `outline`'s `name_line`/`name_column`).
- **Use native harness edit tools** (`Edit`/`MultiEdit`/`apply_patch`) when available. Use Proxer's hash-guarded `edit` (and the `--tools=full` MCP profile) only on minimal harnesses without reliable native edit tools.
- **Use `grep` / direct read** when the exact file path is already known or you need unbounded sweeps on an unindexed or non-allowlisted repo.

## Core workflow

1. **Orient / Discover** — use `search` (auto-refreshes the index), `files`, `map`, or `outline` to locate relevant files, chunks, and symbols.
2. **Read** — fetch exact line ranges or symbols via `read` (`-s`/`-e` or `--symbol`, add `-n`/`numbered: true` for line numbers) or `batch-read`, and note `filepath:line` and the full-file SHA-256 `hash`.
3. **Hand off or `edit`** — pass `filepath:line` (or `outline`'s `name_line`/`name_column`) to LSP for semantic queries or use native harness edit tools; on minimal harnesses without reliable native edit tools, run Proxer's `edit` with `--hash` / `hash` to write atomically and reindex only that file.

## Commands

### `index`

```bash
./.agents/skills/proxer/scripts/proxer index
```

Incrementally updates the index and reports `status`, `refreshed` (`added`, `changed`, `removed`, `skipped`, plus optional `ignored_dirs`, `skipped_by_reason`), and `db_size_bytes`. Optional because `search` runs the same incremental refresh before querying.

Skips `.gitignore` matches, built-in ignored directories (`node_modules`, `.git`, `.next`, `.agents`, `vendor`, `.venv`, etc.), extra `ignored_dirs` in `<root>/.proxer.json`, sensitive files (unless `index_sensitive: true` in `.proxer.json`), files over 1 MB, and minified/long-line blobs.

### `search`

```bash
./.agents/skills/proxer/scripts/proxer search -k "authMiddleware" [-n 5] [--kind all] [--max-per-file 1] [--mode fts|literal|regex] [-i] [--path dir] [--glob "*.go"] [--lang go] [--no-refresh]
```

- `-k, --keyword` (required): query terms (in `fts` mode), verbatim substring (in `literal` mode), or RE2 pattern (in `regex` mode). In default `fts` mode, matches token prefixes against both file paths and content, splits `camelCase`/`PascalCase` tail segments (3+ chars) on code/config files, runs `AND`-first with `OR` fallback, and strips punctuation and FTS5 operators.
- `-n, --limit`: max results, 1..50 (default `5`).
- `--kind`: `all` (default: production code → tests → docs → generated assets), `code`, `test`, or `docs`.
- `--max-per-file`: max non-overlapping chunks returned per file, 1..5 (default `1`).
- `--mode`: `fts` (default), `literal`, or `regex` (RE2). Add `-i, --ignore-case` for case-insensitive matching in `literal` and `regex` modes.
- `--path`, `--glob`, `--lang`: scope results to a root-relative prefix, path/basename glob (supports `**`), or canonical language/alias (e.g. `go`, `ts`, `python`).
- `--no-refresh`: skip pre-search refresh (also `PROXER_NO_REFRESH=1`).

Returns `root`, `indexed_at`, `refreshed` (omitted when refresh is skipped), `total`, `truncated`, optional `stale`/`stale_reason`, and `results`:

```json
{
  "root": "/abs/path",
  "indexed_at": "<rfc3339>",
  "refreshed": {"added": 0, "changed": 0, "removed": 0, "skipped": 0},
  "total": 12,
  "truncated": true,
  "results": [
    {"root": "/abs/path", "filepath": "internal/auth.go", "chunk": "40-99", "line": 52, "snippet": "...<b>hit</b>...", "match": "content", "role": "definition", "symbol": "AuthMiddleware", "hash": "<sha256>"}
  ]
}
```

Chunks are 60 lines with 15-line overlap. `chunk` is the chunk range; `line` is the 1-based matched line when available; `match` is `path`, `content`, or `both`; `role` and `symbol` appear when structural hints match.

### `files`

```bash
./.agents/skills/proxer/scripts/proxer files [--path dir] [--glob "*.go"] [--lang go] [--kind all] [--max-depth 0] [-n 100]
```

- Discovers eligible project files under root without touching the DB. Supports `--path`, `--glob` (with `**`), `--lang`, `--kind` (`all|code|test|docs`), `--max-depth`, and `-n, --limit` (1..1000, default `100`, 32 KB response cap).

### `outline`

```bash
./.agents/skills/proxer/scripts/proxer outline -f "internal/auth.go"
```

- Extracts a structural symbol outline for a file without touching the DB (64 KB response cap). Returns each symbol's `name`, `kind`, `start_line`, `end_line`, plus `name_line` and `name_column` for direct LSP handoff.

### `read`

```bash
./.agents/skills/proxer/scripts/proxer read -f "internal/auth.go" -s 40 -e 70 [-n]
./.agents/skills/proxer/scripts/proxer read -f "internal/auth.go" --symbol "AuthMiddleware" [-n]
```

- `-f, --filepath` (required), `-s, --start` (default `1`), `-e, --end` (default `60`), `-n, --numbered` (prefix each line with `N\t`).
- `--symbol`: read a bare or qualified symbol body directly (mutually exclusive with `-s`/`-e`).
- Returns `root`, `filepath`, `start_line`, `end_line`, `total_lines`, `truncated`, `next_start` (when more lines remain), `content`, and full-file SHA-256 `hash`.
- Lines over 4,096 characters are truncated with ` [truncated]`. Responses cap at 64 KB (`truncated: true`, continue from `next_start`).

### `batch-read`

```bash
./.agents/skills/proxer/scripts/proxer batch-read <<'EOF'
[{"filepath": "internal/auth.go", "symbol": "AuthMiddleware"}, {"filepath": "internal/repo.go", "start_line": 1, "end_line": 40}]
EOF
```

- Reads multiple file ranges or symbols under one shared 64 KB budget (`--targets-file` or `stdin`; MCP `batch_read`). Unread targets are reported in `omitted_targets`.

### `map`

```bash
./.agents/skills/proxer/scripts/proxer map [--path subdir] [--glob "*.go"] [--lang go] [--max-bytes 4096] [--max-depth 3]
```

- Emits a token-budgeted polyglot repo map (default `4096 B`, ceiling `16384 B`) with ranked files, hashes, and top-level symbol signatures.

### `edit`

Line-range mode (CLI reads replacement from stdin):

```bash
./.agents/skills/proxer/scripts/proxer edit -f "internal/auth.go" -s 52 -e 58 --hash "<sha256>" <<'EOF'
func AuthMiddleware(next http.Handler) http.Handler {
	return requireSession(next)
}
EOF
```

Anchor mode (mutually exclusive with `-s`/`-e`; replaces `--old` verbatim):

```bash
printf '%s' 'return requireSession(next)' | ./.agents/skills/proxer/scripts/proxer edit -f "internal/auth.go" --old "return oldHandler(next)" --hash "<sha256>"
```

Multi-edit mode (mutually exclusive with `-s`/`-e` and `--old`; applies all disjoint edits atomically; pass `--edits -` to read JSON from stdin or `--edits-file <path>`):

```bash
./.agents/skills/proxer/scripts/proxer edit -f "internal/auth.go" --edits '[{"old":"oldA","new":"newA"},{"old":"oldB","new":"newB"}]'
```

- Pass `--occurrence N` (1-based) when `--old` matches multiple times; default `0` requires a unique match.
- `--hash` is **required** for `-s`/`-e` line-range mode and **optional** (verified when supplied) for `--old` / `--edits` modes.
- Line-range mode trims trailing `\r\n` from the replacement (empty stdin leaves one blank line; to insert, include the replaced line plus new text). Anchor and multi-edit modes splice verbatim.
- Refuses edits targeting lines over 4,096 characters or containing ` [truncated]`.
- Returns `status`, `message`, `hash`, `edits_applied`, and a 2 KB-capped `diff` (plus `diff_truncated`, `reindex_failed`, `reindex_error` when applicable).

### `status` (alias `doctor`)

```bash
./.agents/skills/proxer/scripts/proxer status [--vacuum] [--prune]
```

Inspects database path, size, permissions/mode, schema version, indexed counts, ignore sources, and orphaned harness DBs without walking the workspace. `--vacuum` runs FTS5 optimize, `VACUUM`, and WAL checkpoint; `--prune` (CLI only) removes orphaned harness DBs.

## Limits & Rules

- **Root confinement**: `read`, `batch-read`, `outline`, and `edit` reject paths resolving outside the project root (including symlinks).
- **Existing files only**: `edit` cannot create or delete files.
- **Unindexed files**: files outside the extension/exact-name allowlist (extendable via `extensions`/`exact_names` in `.proxer.json`) or inside ignored directories are not searchable; `edit` modifies them without adding them to the index.
- **Strict config**: malformed `<root>/.proxer.json` aborts the command instead of falling back.
- **Freshness**: delta refresh checks file size and mtime, then verifies content hash before re-chunking.
