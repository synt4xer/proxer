# CLI & Configuration Reference

Reference for Proxer's installation, root/database resolution, CLI commands, JSON schemas, `.proxer.json`, and limitations. Proxer acts as the local **discovery and bounded retrieval** layer alongside **LSP** (semantic precision) and **native harness edit tools** (mutations; Proxer's `edit` and `--tools=full` MCP profile target minimal harnesses). For Agent Skill and MCP server setup, see [INTEGRATION.md](INTEGRATION.md).

---

## 1. Build & Install

```bash
make test
make build
make install DEST=/path/to/your-project
```

- `make build` produces a static CGO-free binary (`./bin/proxer`) using `modernc.org/sqlite`.
- `make install DEST=...` copies `SKILL.md` and the binary into `<DEST>/.agents/skills/proxer/` without modifying `.gitignore` or project configs. Add `.proxer.db*` and `.proxer.lock` to `.gitignore` or `.git/info/exclude` if desired.
- For a user-level install shared across repos, run `make install DEST=$HOME`.

---

## 2. Root & Database Resolution

Every command resolves the project root in this order:

```
--root <path>  →  PROXER_ROOT  →  working directory
```

Database location (`--db` / `PROXER_DB`) resolves by install mode:
1. **Override:** `--db <path>` or `PROXER_DB` if set.
2. **Project mode:** `<root>/.proxer.db` when `.agents/skills/proxer/` or `.proxer.db` exists in `<root>` (or for standalone CLI invocations).
3. **Harness mode:** `<skillDir>/database/<repo>-<hash12>.db` when invoked from a user-level skill directory (`~/.agents/skills/proxer/`, `PROXER_SKILL_DIR`) or `proxer mcp` without a project-local DB.

All `-f` file paths resolve relative to `<root>`. Paths escaping `<root>` (including via symlinks) are rejected.

---

## 3. CLI Commands

All commands print JSON to stdout and write errors to stderr with a non-zero exit code. Global flags: `--root <path>`, `--db <path>`, `--version`.

| Command | Summary |
| --- | --- |
| `index` | Incrementally update the index (new, changed, deleted files; skips minified blobs, `.gitignore` matches, and sensitive files by default). |
| `search -k <query> [-n 1..50] [--kind all\|code\|test\|docs] [--max-per-file 1..5] [--mode fts\|literal\|regex] [-i] [--path <prefix>] [--glob <pattern>] [--lang <lang>] [--no-refresh]` | Auto-refresh the index (in `fts` mode), then return up to `limit` distinct files (default `5`) ranked `code` → `test` → `docs` → `assets`. |
| `files [--path <prefix>] [--glob <pattern>] [--lang <lang>] [--kind all\|code\|test\|docs] [--max-depth N] [-n 1..1000]` | Discover eligible project files sorted lexicographically (default `100` paths, `32 KB` cap; zero SQLite access). |
| `outline -f <file>` | Extract structural symbols with line ranges and `name_line`/`name_column` LSP coordinates (`64 KB` cap; zero SQLite access). |
| `read -f <file> ([-s 1] [-e 60] \| --symbol <name>) [-n\|--numbered]` | Return an inclusive line range or symbol body (4,096-char line cap, 64 KB response cap) plus whole-file SHA-256 `hash`. |
| `batch-read [--targets-file <path\|->]` | Read multiple file ranges or symbols under one shared `64 KB` budget (`omitted_targets` lists unread targets; zero SQLite access). |
| `map [--path <prefix>] [--glob <pattern>] [--lang <lang>] [--max-bytes 1..16384] [--max-depth N]` | Build a token-budgeted polyglot repository map (`4 KB` default, `16 KB` ceiling; zero SQLite access). |
| `edit -f <file> (-s <start> -e <end> --hash <sha256> \| --old <text> [--occurrence N] \| --edits <json\|-> \| --edits-file <path>) [--hash <sha256>]` | Replace a line range, exact anchor block, or multiple disjoint blocks atomically, returning `edits_applied`, a 2 KB-capped diff, and new `hash`. |
| `status` (alias `doctor`) `[--vacuum] [--prune]` | Inspect index metadata, DB size/permissions, ignore sources, and optional maintenance (`--vacuum`, `--prune` orphaned harness DBs). |
| `mcp [--tools retrieval\|full]` | Serve Proxer over MCP stdio (`retrieval` default: 8 tools; `full` or `PROXER_TOOLS=full`: adds `edit`). |

### `index`

```bash
proxer index
```

Incremental by default: files matching cached size + mtime are skipped; unchanged hashes are only re-stamped; deleted paths are removed. You do not need to run `index` before `search` unless you want to pay the initial build cost up front.

### `search`

```bash
proxer search -k "verifySignatureToken7722"
proxer search -k "auth session" -n 10 --kind code --max-per-file 2
proxer search -k "http.StatusUnauthorized" --mode literal --path internal --lang go
proxer search -k "func\s+New[A-Z]\w*" --mode regex --glob "**/*.go" -i
```

Example response:

```json
{
  "root": "/path/to/repo",
  "indexed_at": "<RFC3339 timestamp>",
  "refreshed": {"added": 0, "changed": 0, "removed": 0, "skipped": 0},
  "total": 1,
  "truncated": false,
  "results": [
    {
      "root": "/path/to/repo",
      "filepath": "pkg_077/file_007722.go",
      "chunk": "1-58",
      "line": 5,
      "snippet": "func <b>verifySignatureToken7722</b>(ctx context.Context, value string) string {",
      "match": "content",
      "role": "definition",
      "symbol": "verifySignatureToken7722",
      "hash": "ffa74c66..."
    }
  ]
}
```

Key behavior:
- **Modes & scoping:** Default `--mode fts` uses SQLite FTS5 with token-prefix matching (`auth` → `AuthMiddleware`), `camelCase`/`PascalCase` tail indexing (3+ chars on code/config, so `Signature` → `verifySignatureToken7722`), `AND`-first with `OR` fallback, 5× path weight, automatic FTS5 punctuation sanitization, and declared-symbol / exact-literal ranking boosts. Switch to `--mode literal` (exact substring) or `--mode regex` (RE2) with optional `-i`/`--ignore-case` for punctuation-heavy or pattern queries. Narrow any mode with `--path`, `--glob` (supports `**`), `--lang` (canonical name or alias like `go`, `ts`, `python`), `--kind` (`all|code|test|docs`), and `--max-per-file` (`1..5`, default `1`).
- **Fields:** `chunk` is the 60-line window (`15`-line overlap); `line` is the matched line number when available; `match` is `path`, `content`, or `both`; `role` and `symbol` appear when structural hints match; `results` is always an array (`[]` when empty).
- **Read-only / pinned queries:** Pass `--no-refresh` or set `PROXER_NO_REFRESH=1` to skip the pre-search refresh (`refreshed` is omitted). If the DB is read-only on disk, `search` falls back to read-only mode and sets `"stale": true`.

### `files`

```bash
proxer files --path internal --glob "**/*.go" --lang go --kind code --max-depth 3 -n 100
```

- Discovers eligible project files under `<root>` sorted lexicographically without opening SQLite.
- Respects `.gitignore`, built-in ignored directories, `.proxer.json`, and sensitive-file policy.
- Bounded by `-n`/`--limit` (`1..1000`, default `100`) and a `32 KB` JSON payload cap, returning `root`, `total`, `truncated`, `ignored_dirs`, and `files`.

### `outline`

```bash
proxer outline -f "internal/tools/search.go"
```

- Extracts a structural symbol outline for a single file using `go/ast`, embedded tree-sitter grammars, structured Markdown/JSON extractors, or heuristic fallback — with zero SQLite access.
- Returns `root`, `filepath`, `language`, `total_lines`, `engine`, `approximate`, `partial_parse`, `truncated`, full-file SHA-256 `hash`, and `symbols[]` (`name`, `qualified_name`, `kind`, `signature`, `start_line`, `end_line`, plus `name_line` and `name_column` for direct LSP handoff), capped at `64 KB`.

### `read`

```bash
proxer read -f "pkg_077/file_007722.go" -s 1 -e 10 --numbered
proxer read -f "internal/tools/search.go" --symbol "PerformSearch" --numbered
```

Returns:

```json
{
  "root": "/path/to/repo",
  "filepath": "pkg_077/file_007722.go",
  "start_line": 1,
  "end_line": 10,
  "total_lines": 376,
  "truncated": false,
  "next_start": 11,
  "content": "...",
  "hash": "ffa74c66..."
}
```

Pass `--symbol <name>` (bare or qualified name, mutually exclusive with `-s`/`-e`) to resolve and read one symbol body via `outline` (adds `approximate`/`partial_parse` when applicable). Lines >4,096 chars are capped with ` [truncated]`, and total output is capped at `64 KB` (setting `truncated: true` and `next_start`). `hash` always covers the full file on disk. Zero SQLite access.

### `batch-read`

```bash
proxer batch-read <<'EOF'
[
  {"filepath": "internal/tools/read.go", "symbol": "PerformRead"},
  {"filepath": "internal/tools/map.go", "start_line": 1, "end_line": 40, "numbered": true}
]
EOF
```

- Reads an ordered JSON array of targets (`stdin`, `--targets-file <path>`, or MCP `targets`).
- Enforces **one shared `64 KB` (`config.MaxReadBytes`) budget** across all targets, truncating cleanly on a whole-line boundary with `next_start` and listing unread targets in `omitted_targets`. Zero SQLite access.

### `map`

```bash
proxer map --path internal/tools --glob "*.go" --lang go --max-bytes 4096 --max-depth 3
```

- Builds a token-budgeted polyglot repository map combining `files` discovery with `outline` top-level/exported symbols (`--max-bytes` default `4096`, ceiling `16384`), reporting `files_shown`, `files_total`, and `truncated`. Zero SQLite access.

### `edit`

Line-range mode:

```bash
proxer edit -f "internal/auth.go" -s 52 -e 58 --hash "1f0c..." <<'EOF'
func AuthMiddleware(next http.Handler) http.Handler {
	return requireSession(next)
}
EOF
```

Anchor mode (mutually exclusive with `-s`/`-e`):

```bash
proxer edit -f "internal/auth.go" --old "return oldHandler(next)" --hash "1f0c..." <<'EOF'
return requireSession(next)
EOF
```

Multi-edit mode (mutually exclusive with `-s`/`-e` and `--old`; applies all disjoint edits atomically or fails all-or-nothing):

```bash
proxer edit -f "internal/auth.go" --edits '[{"old":"oldA","new":"newA"},{"old":"oldB","new":"newB","occurrence":2}]'
# or from stdin / file:
proxer edit -f "internal/auth.go" --edits - <<'EOF'
[{"old":"oldA","new":"newA"}]
EOF
proxer edit -f "internal/auth.go" --edits-file edits.json
```

- Writes atomically via temp file + rename and reindexes **only** the edited file.
- `--hash` is **required** in line-range mode (`-s`/`-e`) and **optional** (verified when supplied) in `--old` and `--edits` modes.
- On 0 anchor matches, fails without modifying disk and returns bounded read-only mismatch diagnostics (up to 3 candidate line ranges, mismatch reason, and a <=512 B excerpt).
- Refuses edits targeting truncated lines (>4,096 chars) or containing ` [truncated]`.
- Concurrent writers are serialized by an advisory lock on `<root>/.proxer.lock`, held for the whole read-verify-write-reindex cycle. A second writer waits up to 10 s and then fails with `failed to acquire write lock`; without the lock the hash check would be a check-then-write race and both writers could believe they were current. The file is harmless residue and can be deleted when no edit is running.
- Returns `{"status": "...", "message": "...", "hash": "<new-sha256>", "edits_applied": [...], "diff": "...", "diff_truncated": false}`.

> The lock covers a single machine and a local filesystem. On NFS/SMB, or between containers sharing a mount, `flock` is not reliable, so two agents editing the same file can still lose one update; point each agent at a distinct working copy in that case.

### `status` (`doctor`)

```bash
proxer status
proxer status --vacuum
proxer status --prune
```

Reports `db_path`, `db_size_bytes`, `db_mode`, `schema_version`, `indexed_at`, `files_indexed`, `chunks_indexed`, `ignore_sources`, `install_mode`, and any `orphan_databases`. `--vacuum` runs FTS5 optimize, `VACUUM`, and WAL checkpoint; `--prune` removes orphaned harness DBs whose project root no longer exists.

---

## 4. Configuration (`.proxer.json` & Environment)

Optional `<root>/.proxer.json` (strictly decoded; malformed JSON or invalid entries fail fast):

```json
{
  "ignored_dirs": ["third_party", "generated"],
  "index_sensitive": false,
  "extensions": {".templ": "code", ".wiki": "docs"},
  "exact_names": {"Brewfile": "code"}
}
```

- `ignored_dirs`: Single directory names or base-name globs (e.g. `*.egg-info`) merged with `config.DefaultIgnoredDirs` and `.gitignore`.
- `index_sensitive`: Defaults to `false` (skips `.env`, keys, certs, and secret files). Set to `true` only if you intentionally want sensitive files indexed.
- `extensions`: Custom lowercase file extensions (starting with `.`) mapped to `"code"` or `"docs"`, merged into the built-in extension registry.
- `exact_names`: Custom bare filenames (no path separators) mapped to `"code"` or `"docs"`, merged into the built-in exact-name registry.

Environment variables:

| Variable | Effect |
| --- | --- |
| `PROXER_ROOT` | Project root fallback when `--root` is omitted |
| `PROXER_DB` | Explicit DB path override when `--db` is omitted |
| `PROXER_NO_REFRESH` | Truthy value (`1`, `true`, `yes`) disables pre-search refresh |
| `PROXER_SKILL_DIR` | Override user-level skill directory for harness DB routing |
| `PROXER_TOOLS` | MCP tool profile fallback when `--tools` is omitted (`retrieval` default or `full`) |

---

## 5. Limitations

- **Project scope:** `read`, `batch-read`, `outline`, and `edit` reject paths resolving outside `<root>` (including symlinks).
- **Bounded search scope:** `search` defaults to FTS5 token-prefix + `camelCase` tail indexing, and supports bounded `--mode literal` / `--mode regex` (RE2) and `--glob` over eligible files; it caps results per query (`1..50`) and does not run unbounded repo-wide sweeps over binary or non-allowlisted files.
- **Stat-gated refresh:** Same-size writes within the same filesystem mtime tick are skipped until another change occurs.
- **Indexed allowlist:** Files outside `config.AllowedExtensions` / `config.AllowedExactNames` (plus any custom `.proxer.json` `extensions`/`exact_names`) or >1 MB are not searchable (`read`, `outline`, and `edit` still work on them).
- **Existing files only:** `edit` modifies existing files; creating/deleting files is out of scope. Prefer native harness edit tools when available, and reserve Proxer's `edit` (and `--tools=full` MCP profile) for minimal harnesses without reliable native edit tools.
- **Not a semantic analyzer:** Pair with an LSP (`gopls`, `tsserver`, `pyright`, `rust-analyzer`) for type checking, go-to-definition, find-all-references, diagnostics, and semantic rename—feeding it Proxer's `filepath:line` results.

---

## 6. Release Gate Checklist

Every release tag (`v*`, enforced by `.github/workflows/ci.yml` and published by `.github/workflows/release.yml` via GoReleaser) must pass:

1. `test -z "$(gofmt -l .)"`
2. `go vet ./...`
3. `CGO_ENABLED=0 go build ./...`
4. `CGO_ENABLED=0 go test ./...` and `go test -race ./...`
5. Fresh benchmark run on a fresh binary + fresh `.proxer.db` (see [BENCHMARKS.md](BENCHMARKS.md) §6)
6. Verify CLI, MCP stdio, and Agent Skill flows (see [INTEGRATION.md](INTEGRATION.md) §4)
7. Bump `config.Version` (`internal/config/config.go`) per semver, optionally dry-run locally with `goreleaser release --snapshot --clean`, then tag and push (`git tag vX.Y.Z && git push origin vX.Y.Z`) to publish Windows, Linux, and macOS archives to GitHub Releases
