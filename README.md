# fusion

A local-first, terminal-native, read-only research engine that gathers authorized public results from web search, Reddit, X, and Google Trends, preserves their provenance with stable source IDs, and synthesizes a concise, strictly cited report using local inference by default.

**v0.3 Go Port:** Built as a single static Go binary (`github.com/mayankdev-oss/fusion`) with pure-Go SQLite and no CGO. *(Repository: `https://github.com/mayankdev-oss/fusion`.)*

> **Status:** All 9 Go packages build cleanly (`CGO_ENABLED=0`) and pass unit tests, and offline `--demo` CLI smoke checks pass. **Final TUI interface design is paused awaiting a visual reference** — `internal/ui/` holds only the controller contract/stub. Live provider smoke tests, Gate 0 authorization checks, and the 30-query human evaluation are still pending.
>
> *Note:* [new_prd.md](./new_prd.md) and [new_trd.md](./new_trd.md) retain the original working name `SIGNAL` for traceability.

---

## v0.3 Local-First Principles

- **$0.00 default, no accounts required:** Web search runs via self-hosted SearXNG, inference runs locally (`llama.cpp` / Ollama, `gemma3:4b` default), and zero platform accounts or recurring fees are required.
- **No Apify, no paid fallbacks, no mandatory cloud inference:** Groq is strictly opt-in for re-synthesizing an already-retrieved evidence snapshot after explicit user confirmation. It is never a retrieval fallback or automatic retry.
- **Evidence & citations first:** Browse normalized source records without waiting for AI. Every substantive report claim cites a real source ID from the frozen snapshot; unknown citations are rejected (at most 1 bounded repair call).
- **Honest availability & degraded-mode transparency:** Every source carries an availability class (`reliable` or `best_effort`). Degraded, failed, unsupported, or circuit-open providers are listed in `degraded_providers`, report `limitations`, and CLI/UI status output — no silent partial results.
- **Blast-radius containment (BR-1 to BR-12):** Pluggable adapter registry, daily smoke tests, per-adapter circuit breakers (default 30 min cooldown), bounded retries, and always-available offline fixtures (`--demo`).
- **Authorized access only:** *No API key and self-hosting do not grant rights.* Independently verify rights to collect, display, cache, synthesize, and export each provider's content before enabling live adapters.

---

## Honest Provider Availability

| Source | Default Adapter / Backend | Availability Class | Notes |
|---|---|---|---|
| **Web search** | SearXNG (`http://127.0.0.1:8888`) | `reliable` | Subject to upstream engine IP throttling. No paid fallback. |
| **Reddit** | `reddrix` (`stealth=adaptive`, optional helper) | `best_effort` | Intermittent 403 / anti-bot / init failures. Circuit breaker opens on repeated blocks. |
| **X (single tweet)** | `fxtwitter` (via FxTwitter API) | `reliable` | Subject to User-Agent rules and shared rate limits. |
| **X (search / threads)** | Self-hosted Nitter (opt-in) | `best_effort` / `unsupported_by_config` | Disabled by default (`x_browser_fallback = false`). Requires `X_NITTER_URL`. |
| **Google Trends (Trending Now)** | RSS feed | `reliable` | Sub-second, no browser, 1h cache, max 10 items. |
| **Google Trends (Keyword Explore)** | `trendspyg` (optional helper) | `best_effort` | Slower (~10–15s), rate-limited; relative 0–100 only (unknown ≠ zero). |
| **Synthesis (default)** | Local `llama.cpp` / Ollama (`gemma3:4b`) | `reliable` | `$0.00` local. Quality limited by model size; `gpt-oss:20b` optional. |
| **Synthesis (optional)** | Groq API | `optional` | Disabled by default; explicit opt-in re-synthesis of existing snapshot only. |
| **Demo fixtures** | Built-in synthetic fixtures | `reliable` | Always available offline (`--demo`, zero network). |

---

## Quick Start

```powershell
# Build single static binary (pure-Go, no CGO)
CGO_ENABLED=0 go build -o bin/fusion.exe ./cmd/fusion

# Verify code and run tests
go vet ./...
go test -count=1 ./...

# Offline synthetic demos (no network, no local services needed)
.\bin\fusion.exe doctor --local --demo
.\bin\fusion.exe search --demo "Go TUI frameworks"
.\bin\fusion.exe trends --demo

# Headless live search (status/degraded banners to stderr, permitted report to stdout)
.\bin\fusion.exe search "Go TUI frameworks" --mode quick --source google --no-ai
.\bin\fusion.exe search "local LLM tooling" --mode deep --format markdown
```

> Note: Running `.\bin\fusion.exe` (with no args, `--tui`, or `--demo`) prints the TUI-pending notice and command hints. Use `doctor --local --demo`, `search --demo`, or `trends --demo` for offline demo runs.

### CLI Commands

| Command | Purpose |
|---|---|
| `doctor [--local] [--demo] [--config path] [--json]` | Check local services, adapters, manifest versions, and smoke-test health |
| `search <query> [flags]` | Run Quick/Deep search (`--mode`, `--source`, `--geo`, `--time`, `--trend-keyword`, `--no-ai`, `--demo`, `--demo-scenario`, `--format text\|markdown\|json`, opt-in `--groq --confirm-groq`) |
| `trends [--geo IN] [--limit 10] [--demo] [--format text\|json]` | Fetch Trending Now (60m SQLite cache; discovery-only, never auto-runs search) |
| `history [--limit 20] [--json]` | List saved searches from SQLite |
| `export <search-id> [--format markdown\|json] [--out path]` | Export permitted report/sources |
| `resynth <search-id> --groq --confirm-groq [--format markdown\|json]` | Opt-in Groq re-synthesis of an existing frozen snapshot only (zero re-fetch) |
| `health [--json]` | Show adapter health, circuit states, failure alerts, manifest, and recent smoke tests |
| `cache <purge\|clear\|clear-history>` | Purge expired rows, clear trend cache, or clear search history |
| `version` | Print `fusion (v0.3 core)` |

*(On Unix/macOS, build to `bin/fusion` and use `./bin/fusion` instead of `.\bin\fusion.exe`.)*

### Environment Configuration

All settings have safe local-first defaults. To override local service URLs or database path, copy [.env.example](./.env.example) to `.env` (git-ignored) or export variables directly:

- `SEARXNG_URL` — default `http://127.0.0.1:8888`
- `OLLAMA_URL` — default `http://127.0.0.1:11434`
- `X_NITTER_URL` — blank by default (needed only if enabling Nitter for X search)
- `FUSION_DB_PATH` — optional SQLite path override
- `GROQ_API_KEY` — **blank by default**; opt-in re-synthesis only (never committed or written to config/logs)

---

## Architecture Overview

```text
cmd/fusion         CLI binary entrypoint
internal/model     v0.3 domain types, MicroUSD currency, Adapter interface & caps
internal/config    TOML config (TRD §10), defaults, validation, env overrides
internal/security  Terminal sanitization, URL validation, tracking strip, secret redaction, policy
internal/storage   Pure-Go SQLite: history, cache, spend ledger, health, manifest, smoke runs
internal/providers Adapter registry, fixtures, SearXNG, Reddit, X, Google Trends adapters
internal/research  Planner, orchestrator, normalization, ranking, snapshot, synthesis & citation validator
internal/cli       Shared CLI commands (demo, doctor, headless search/export)
internal/ui        Controller contract / stub (final TUI paused awaiting visual reference)
```

---

## Documentation

- [new_prd.md](./new_prd.md) — Product Requirements Document (v0.3)
- [new_trd.md](./new_trd.md) — Technical Requirements Document (v0.3)
- [.env.example](./.env.example) — Optional v0.3 environment variable template
