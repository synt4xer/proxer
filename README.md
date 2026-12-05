# Proxer

[![codecov](https://codecov.io/gh/synt4xer/proxer/graph/badge.svg)](https://codecov.io/gh/synt4xer/proxer)
[![License: MIT](https://img.shields.io/badge/License-MIT-blue.svg)](LICENSE)

**A bounded-payload code radar for AI coding agents.**

Local-first code discovery, structural orientation, and targeted reads (plus opt-in hash-guarded `edit`) — shipped as a single CGO-free static Go binary with a CLI, [Agent Skill](https://agentskills.io/specification), and MCP stdio server.

---

## The Problem Proxer Solves

Shell tools like `grep`, `sed`, and ad-hoc `python3` scripts were built for human terminals, not LLM context windows. Put them inside an agent loop and four predictable things go wrong:

1. **Context floods.** Search for a common token (`func`, `if`) and `grep` gladly dumps tens of megabytes of unranked lines. Open a single-line minified bundle with `sed -n '1,5p'` and one line eats 143 KB of prompt budget.
2. **Missed intent.** Literal scanners return `0 hits` when an agent asks a natural multi-word query (`context value`) or searches a `camelCase` tail (`Signature` inside `verifySignatureToken7722`).
3. **Expensive orientation.** Without a fast file inventory, symbol outline, or repo map, an agent burns round-trips reading full files just to figure out where a function starts.
4. **Stale indexes & blind edits.** Static indexes go out of date the moment another tool touches a file, while shell edits (`sed -i`) overwrite blindly with no stale-file check.

Proxer fixes those four failure modes directly:

- **Hard payload caps on every command.** 60-line search chunks (15-line overlap), 5 distinct files per search by default (up to 50), 4,096-char line caps and 64 KB response caps on `read`/`batch-read`/`outline`, 32 KB on `files`, 4 KB default (16 KB max) on `map`, automatic skipping of minified blobs and files over 1 MB, and explicit `total` / `truncated` flags so the agent always knows when more exists.
- **Code-aware search — plus exact modes when you need them.** SQLite FTS5 with token-prefix matching, `camelCase`/`PascalCase` tail indexing, `AND`-first with `OR` fallback, 5× path weight, and production-code-first ranking (`code` → `test` → `docs` → `assets`) that boosts declared symbol names and exact literal matches. Need exact punctuation or regex? Switch to bounded `--mode literal` or `--mode regex` (RE2), narrowed by `--path`, `--glob` (`**`), `--lang`, or `--kind`.
- **Zero-SQLite structural orientation.** `files` lists filtered project paths, `outline` extracts symbol ranges with `name_line`/`name_column` LSP coordinates, `map` prints a token-budgeted repo summary, `read --symbol` fetches one symbol body, and `batch-read` packs multiple reads under one shared 64 KB budget.
- **Fresh by default, safe to edit.** `search` runs a stat-only delta refresh before querying (with a 2 s cooldown in MCP). Opt-in `edit` checks a SHA-256 `--hash` guard, supports line-range, `--old` anchor, and atomic `--edits` multi-edit writes via temp-file rename, and reindexes only the modified file.

---

## Measured Numbers (No Hand-Waving)

Every number below is measured on a fresh `CGO_ENABLED=0` build — no unmeasured token-savings claims.

### CLI End-to-End vs. `grep`, `sed`, and `python3`

Reproducible **8,000-file / 72,000-chunk Go fixture** (`73.11 MB` source) + 1 single-line minified JS file (`bundle.min.js`, `143.6 KB`). Measured on `macOS 26.5.1 arm64` (Apple M1), `Go 1.27.4`, `modernc.org/sqlite v1.62.0`, warm cache, median of 7 `[CLI end-to-end]` runs:

| Workload | `proxer` | `grep -rn` | `sed` / `python3` |
| --- | --- | --- | --- |
| **Rare symbol** (`verifySignatureToken7722`, 1 hit) | **519–579 B** · **11.4 / 64.6 ms** (`--no-refresh` / refreshed) | **120 B** · 1,612.9 ms | **120 B** (`python3`: 914.3 ms) |
| **`camelCase` tail** (`Signature`) | **519–579 B** · **11.5 / 62.8 ms** | **0 hits** (case-sensitive) | — |
| **Common term** (`func`, 656k occurrences) | **2.1 KB** (top 5 files) · **146.2 / 204.2 ms** | **54.88 MB** · 1,311.2 ms | — |
| **Multi-term** (`context value`) | **2.3 KB** (`AND`-first) · **271.1 / 327.4 ms** | **0 hits** · 1,641.7 ms | — |
| **Read 143.6 KB single-line file** (lines 1–5) | **4.3 KB** · **9.4 ms** (4,096-char cap + SHA-256 `hash`) | — | **143.6 KB** (`sed` 4.2 ms, `python3` 27.6 ms) |
| **Edit 6-line function** (`--hash` + single-file reindex) | **19.6 ms** (atomic write + hash guard + reindex) | — | **4.1 ms** (`sed -i`) / **27.0 ms** (`python3`, blind overwrite) |

### Indexing, Scale & Polyglot Retrieval

- **8,000-file Go fixture:** `5.43 s` cold build (`72,000` chunks, `1` minified file skipped), `63.5 ms` no-op refresh, `481.4 ms` for 100 changed files.
- **50,000-file polyglot fixture** (500 dirs, nested `.gitignore` negations): `6.043 s` cold build, `102.1 ms` CLI no-op refresh (`85.3 ms/op` in-process `computeDiff`).
- **CI Polyglot Eval (`TestPolyglotEvalBaseline`):** `26` queries across `13` language families (`go`, `rust`, `java`, `cpp`, `csharp`, `tsjs`, `python`, `ruby`, `php`, `elixir`, `sql`, `iac`, `markdown`) — **`Recall@5 = 1.0000`**, **`MRR = 1.0000`**.

Full methodology, trade-offs, and copy-paste reproduction scripts live in [docs/BENCHMARKS.md](docs/BENCHMARKS.md).

---

## Where Proxer Fits (and When to Use Something Else)

Proxer is a specialist for **discovery and bounded retrieval** — it pairs with LSP and native harness tools instead of competing with them:

- **Use Proxer** to orient (`map`, `files`, `outline`), search (`search` in `fts`, `literal`, or `regex` mode), and pull bounded slices (`read`, `read --symbol`, `batch-read`).
- **Hand off to LSP** when you need compiler-grade semantics (type-aware go-to-definition, find-all-references, diagnostics, semantic rename). Feed it the `filepath:line` from `search` or `name_line`/`name_column` from `outline`.
- **Use native harness tools** (`Edit`/`MultiEdit`/`apply_patch`, shell, Git) for mutations when your harness has them. Enable Proxer's hash-guarded `edit` (`--tools=full` in MCP) on minimal harnesses without reliable native editors.
- **Use `rg` / `grep` / built-in `Grep`** for a single one-off lookup on an unindexed repo (skips the initial cold index build) or unbounded sweeps over binary/non-allowlisted files.

---

## The Toolbox at a Glance

| Command | What it does | Built-in safety / budget |
| --- | --- | --- |
| `search` | Ranked FTS5, `literal`, or `regex` (RE2) search with `--path`, `--glob`, `--lang`, `--kind` | 5 distinct files default (max 50), 60-line chunks, auto-refresh |
| `files` | Filtered project file inventory (zero SQLite access) | Default 100 paths (max 1,000), 32 KB cap |
| `outline` | Polyglot symbol tree with line ranges & LSP `name_line`/`name_column` (zero SQLite) | 64 KB response cap |
| `map` | Compact repository map with top-level symbols & optional `--glob` (zero SQLite) | 4 KB default (16 KB ceiling) |
| `read` | Targeted line-range (`-s`..`-e`) or whole-symbol (`--symbol`) read + file SHA-256 `hash` | 4,096-char line cap, 64 KB response cap, root-confined |
| `batch-read` | Fetch multiple files/ranges/symbols in one round-trip | Single shared 64 KB budget |
| `edit` | Hash-guarded line-range, `--old` anchor, or atomic `--edits` multi-edit | Atomic temp-file rename, 2 KB diff cap, single-file reindex |
| `index` | Build or incrementally refresh the SQLite FTS5 index | Respects `.gitignore`, skips sensitive/minified/>1 MB files |
| `status` | Inspect index health, schema version, DB path, and file/chunk counts (`doctor` alias) | Read-only by default (optional `--vacuum` / `--prune`) |
| `mcp` | Serve Proxer over MCP stdio (`--tools=retrieval` default: 8 tools; `--tools=full`: adds `edit`) | 2 s search-refresh cooldown |

---

## Quick Start

### The Agent Loop in Practice

**macOS & Linux (`bash`/`zsh`):**

```bash
# 1. Orient or search (auto-refreshes the index)
./.agents/skills/proxer/scripts/proxer map --max-bytes 4096
./.agents/skills/proxer/scripts/proxer search -k "authMiddleware"

# 2. Inspect a file's structure or read just the symbol/lines you need
./.agents/skills/proxer/scripts/proxer outline -f "internal/auth.go"
./.agents/skills/proxer/scripts/proxer read -f "internal/auth.go" -s 52 -e 58 --numbered

# 3. Hand off to LSP / native Edit — or edit directly with a hash guard
./.agents/skills/proxer/scripts/proxer edit -f "internal/auth.go" -s 52 -e 58 --hash "1f0c..." <<'EOF'
func AuthMiddleware(next http.Handler) http.Handler {
	return requireSession(next)
}
EOF
```

**Windows (PowerShell):**

```powershell
# 1. Search (auto-refreshes the index)
.\.agents\skills\proxer\scripts\proxer.exe search -k "authMiddleware"

# 2. Read target lines and capture the file hash
.\.agents\skills\proxer\scripts\proxer.exe read -f "internal/auth.go" -s 52 -e 58 --numbered

# 3. Optional: edit with hash guard (pipe replacement content via stdin)
@'
func AuthMiddleware(next http.Handler) http.Handler {
	return requireSession(next)
}
'@ | .\.agents\skills\proxer\scripts\proxer.exe edit -f "internal/auth.go" -s 52 -e 58 --hash "1f0c..."
```

> Using a harness-level install instead of a project install? Invoke `"$HOME/.agents/skills/proxer/scripts/proxer"` (or `"$HOME\.agents\skills\proxer\scripts\proxer.exe"` on Windows) from inside any repo, or pass `--root <path>`.

### Enable the MCP Server

Drop Proxer into your harness MCP config (e.g., `.mcp.json`, `.pi/mcp.json`, Claude, or Cursor):

```json
{
  "mcpServers": {
    "proxer": {
      "command": ".agents/skills/proxer/scripts/proxer",
      "args": ["mcp", "--root", "."],
      "cwd": "."
    }
  }
}
```

- **Default (`--tools=retrieval`):** exposes the 8 read/discovery tools (`index`, `search`, `files`, `outline`, `read`, `batch_read`, `map`, `status`) so it won't fight your harness's native editor.
- **Full (`--tools=full` or `PROXER_TOOLS=full`):** adds `edit` (9 tools total) for minimal harnesses.
- **Windows:** set `"command": ".agents/skills/proxer/scripts/proxer.exe"`.

---

## Installation

Pre-built static binaries for **macOS**, **Linux**, and **Windows** (`amd64` and `arm64`) are published on [GitHub Releases](https://github.com/synt4xer/proxer/releases). Each archive bundles `proxer` (`proxer.exe` on Windows) and `skills/proxer/SKILL.md`.

Pick the install layout that matches your harness:

| Target | Directory | SQLite Index Routing |
| --- | --- | --- |
| **Project** | `<project>/.agents/skills/proxer/` | `<project>/.proxer.db` |
| **Harness (user-level)** | `~/.agents/skills/proxer/` (or `~/.claude/skills/proxer/`, `~/.cursor/skills/proxer/`) | `<skill-dir>/database/<repo>-<hash12>.db` (auto-detected) |
| **MCP-only** | Any directory (e.g. `~/.mcp/proxer/`), or reuse the project/harness binary | `<project>/.proxer.db` if present, else `~/.agents/skills/proxer/database/` |

### macOS & Linux

```bash
# Latest published GitHub Release tag (check Releases for newer tags)
VERSION=0.8.0
OS=$(uname -s | tr '[:upper:]' '[:lower:]')
ARCH=$(uname -m | sed -e 's/x86_64/amd64/' -e 's/aarch64/arm64/')

# Project install:  SKILL_DIR="/path/to/your-project/.agents/skills/proxer"
# Harness install:  SKILL_DIR="$HOME/.agents/skills/proxer" (or ~/.claude/skills/proxer, ~/.cursor/skills/proxer)
SKILL_DIR="/path/to/your-project/.agents/skills/proxer"

tmp=$(mktemp -d)
curl -sSL "https://github.com/synt4xer/proxer/releases/download/v${VERSION}/proxer_${VERSION}_${OS}_${ARCH}.tar.gz" | tar -xz -C "$tmp"
mkdir -p "$SKILL_DIR/scripts"
cp "$tmp/skills/proxer/SKILL.md" "$SKILL_DIR/SKILL.md"
cp "$tmp/proxer" "$SKILL_DIR/scripts/proxer"
chmod +x "$SKILL_DIR/scripts/proxer"
rm -rf "$tmp"

"$SKILL_DIR/scripts/proxer" --version
```

### Windows (PowerShell)

```powershell
# Latest published GitHub Release tag (check Releases for newer tags)
$Version = "0.8.0"
$Arch = if ($env:PROCESSOR_ARCHITECTURE -eq "ARM64") { "arm64" } else { "amd64" }
$Archive = "proxer_${Version}_windows_${Arch}.zip"

# Project install:  $SkillDir = "C:\path\to\your-project\.agents\skills\proxer"
# Harness install:  $SkillDir = "$HOME\.agents\skills\proxer" (or $HOME\.claude\skills\proxer, $HOME\.cursor\skills\proxer)
$SkillDir = "C:\path\to\your-project\.agents\skills\proxer"

Invoke-WebRequest -Uri "https://github.com/synt4xer/proxer/releases/download/v$Version/$Archive" -OutFile $Archive
Expand-Archive -Path $Archive -DestinationPath "$env:TEMP\proxer-extract" -Force
New-Item -ItemType Directory -Force -Path (Join-Path $SkillDir "scripts") | Out-Null
Copy-Item "$env:TEMP\proxer-extract\skills\proxer\SKILL.md" (Join-Path $SkillDir "SKILL.md") -Force
Copy-Item "$env:TEMP\proxer-extract\proxer.exe" (Join-Path $SkillDir "scripts\proxer.exe") -Force
Remove-Item -Recurse -Force "$env:TEMP\proxer-extract", $Archive

& (Join-Path $SkillDir "scripts\proxer.exe") --version
```

### Build from Source (Go 1.27+)

```bash
make build
# Project install (or DEST=$HOME for a user-level harness install):
make install DEST=/path/to/your-project
```

For SHA-256 checksum verification, MCP-only directory installs, and macOS Gatekeeper notes, see [docs/INTEGRATION.md](docs/INTEGRATION.md).

---

## Documentation

- [CLI & Configuration Reference](docs/REFERENCE.md) — commands, flags, JSON schemas, `.proxer.json`, DB routing, and limitations
- [Harness & MCP Integration](docs/INTEGRATION.md) — Agent Skill and MCP stdio server setup
- [Benchmarks & Performance](docs/BENCHMARKS.md) — full benchmark tables, polyglot eval metrics, trade-offs, and reproduction scripts
- [Agent Skill](skills/proxer/SKILL.md) — bundled prompt specification for coding agents

## License

Released under the [MIT License](LICENSE).
