# SIGNAL — Product Requirements Document
**Version:** 0.3 · **Status:** Revised local-first MVP specification · **Date:** 25 December 2026
**Working name:** SIGNAL (subject to naming/trademark review)
**Supersedes:** v0.2 where conflicting

## 0. Revision summary (v0.3)

This revision removes Apify and makes local inference the default. SIGNAL is now a **download-and-run, no-account, no-recurring-cost** research tool: web search via self-hosted SearXNG, Reddit via `reddrix`, X via `x-tweet-fetcher` (single-tweet reliable; search best-effort), Google Trends via `trendspyg`, and synthesis via local `llama.cpp`. Groq is retained as an **explicit, opt-in re-synthesis path** only. Adds **blast-radius controls** and honest **availability labeling** for Reddit and X. The evidence contracts, citation validation, and partial-result honesty mechanisms from v0.2 are preserved.

## 1. Product thesis

SIGNAL is a terminal-native, read-only research engine that collects authorized public search results, retains their provenance, and turns them into a concise cited answer. It combines Reddit's community experiences, X's timely conversations, web search's references, and Google Trends' discovery feed and query-specific search interest. It is a research workspace, not a social network client or an authoritative fact-checker.

**Positioning (v0.3):** For developers and indie hackers who need to investigate an unfamiliar topic quickly, SIGNAL replaces manual cross-platform tab switching with one keyboard-driven workflow — **without accounts, without subscriptions, and without sending data to a cloud unless the user explicitly opts in.**

**Problem (unchanged):** Search and discussion platforms answer different parts of the same question. Users must find, compare, and synthesize results by hand. AI-only responses may hide what was retrieved, omit dissent, or be hard to verify.

**Hypothesis (unchanged):** Showing independently sourced evidence alongside a short, transparent synthesis can reduce time to useful understanding without concealing limitations. Validate against manual research.

### Core differentiator

A cited report combines what people experienced (Reddit posts/comments), what is being discussed (X events and replies), what published documents say (search result snippets), and what search interest indicates (Trends). These signals answer different questions; none is a standalone proxy for truth, market size, or consensus.

**New differentiator (v0.3): honest availability.** The product explicitly tells the user when a source is reliable, best-effort, degraded, or unavailable — rather than silently returning partial results.

### Jobs to be done

- When choosing a tool or library, find real user experiences and corroborating technical references.
- When assessing a startup idea, surface different reported pain points and objections rather than infer market size.
- When seeing a trending topic, investigate what it means, what is confirmed, and what remains unclear.
- When preparing a brief, export cited findings and reopen the original sources.

## 2. Personas and launch focus

| Persona | Need | Priority |
|---|---|---|
| Developer / indie hacker | Compare developer tools, investigate bugs, understand product feedback | Primary |
| Founder / builder | Discover customer language and objections | Secondary |
| Researcher / writer | Review public viewpoints and references | Secondary |
| Creator | Discover trending topics and then research them | Secondary |

## 3. Scope and principles

1. **Evidence first:** The user can inspect source records before and without AI.
2. **Citations first:** Findings and conclusion reference real, stable source IDs.
3. **Terminal-native:** Keyboard navigation, no mandatory browser workflow.
4. **Fast feedback:** Results appear from each provider independently; AI waits for a bounded evidence snapshot.
5. **Honest uncertainty:** Show anecdote, snippet-only evidence, missing results, conflicting findings, **degraded/unsupported providers**, and provider status.
6. **Cost-aware and local-first (v0.3):** **Local inference is the default. No account is required. No recurring cost is required.** Cloud inference is explicit opt-in only. No shared backend and no automatic paid expansion.
7. **Authorized access only:** Provider access, display, caching, onward transmission to inference, and exports each require authorization. **No API key and self-hosting do not grant rights.**
8. **Honest availability (v0.3):** Reddit and X retrieval are best-effort; the product labels them as such and degrades gracefully.

## 4. MVP features and acceptance criteria

### P0 research modes (caps unchanged from v0.2)

| Limit per search (targets, not guarantees) | Quick Search (default) | Deep Research |
|---|---:|---:|
| Distinct Reddit posts | 10 | 25 |
| Reddit comments | Up to 20 (2 per post) | Up to 50 (10 each from 5 posts) |
| Reddit reply depth | 2 | 3 |
| X items, including replies | 25 | 50 |
| Web organic results (SearXNG) | 20 | 20 |
| Keyword Trends | 1 term × 1 region | 1 term × 1 region |
| Evidence selected for AI | Up to 18 items/groups | Up to 24 items/groups, bounded by token budget |
| **Estimated recurring cost (v0.3)** | **$0.00 local** | **$0.00 local** |
| Optional Groq re-synthesis | explicit opt-in | explicit opt-in |

### Selected providers (v0.3 — replaces v0.2 table)

| Platform | Local adapter | Role | Availability class |
|---|---|---|---|
| Web search | **SearXNG** (self-hosted, 70+ engines) | Primary organic results | reliable, subject to upstream throttling |
| Reddit | **reddrix** (`stealth=adaptive` default) | Posts, comments, nested replies | **best_effort** |
| X | **x-tweet-fetcher** (`fxtwitter` default; Nitter only if self-hosted) | Single tweet reliable; search/threads best-effort | **best_effort** (search/threads), reliable (single tweet) |
| Google Trends | **trendspyg** (RSS + Explore) | Trending Now and interest-over-time | reliable (RSS), best_effort (Explore) |
| Inference | **llama.cpp** (`gemma3:4b` default, `gpt-oss:20b` optional) | Local synthesis | reliable (quality limited by model size) |
| Inference (optional) | **Groq** | Explicit re-synthesis of existing evidence | optional |

**Removed:** all Apify actors, Google primary/fallback actors, Trends actor, and the mandatory Groq path.

| ID | Priority | Requirement | Acceptance criteria |
|---|---|---|---|
| P-01 | P0 | Unified query and modes | Nonempty query up to 500 chars; choose Quick or Deep, permitted platforms, region, date, language. Show mode and **that cost is $0.00** (or the optional Groq cost) before submit. |
| P-02 | P0 | Parallel search | Run authorized Reddit, X, SearXNG, and keyword Trends concurrently, subject to caps. Every provider has independent status; **one failure does not erase others**. |
| P-03 | P0 | Reddit discussions | Search posts and retrieve bounded comments, including nested replies if available. Preserve parent/root post links, depth, subreddit. Quick: relevant-ranked posts with 2 comments each. Deep: rank posts first, then fetch comments for only 5 eligible posts in a bounded second stage. **`stealth=adaptive` by default.** |
| P-04 | P0 | X conversations | Retrieve search results with posts/replies, retain conversation IDs and parent relationships. **Single-tweet via `fxtwitter` is the reliable path. Search and conversation expansion are best-effort and require a configured self-hosted Nitter; otherwise show `unsupported_by_config`.** |
| P-05 | P0 | Web search | Parse SearXNG output into organic results with rank, title, snippet, URL, and **engine attribution**. If fewer than 5 valid results or timeout, continue with other providers; **no paid fallback**. |
| P-06 | P0 | Evidence browser | Filter and inspect posts, comments, replies, SERP snippets, and trends; display stable source IDs, publication time, original links, engagement where supplied, **availability class**, and evidence type. No fake URLs or full-page claims. |
| P-07 | P0 | AI report | Summarize only allowed evidence; 1–3 sentence direct answer, 3–5 findings where available, disagreements, query-specific trend context, limitations, concise conclusion. All substantive claims have verified IDs. If evidence weak, say so. **Limitations must list degraded/unsupported providers.** |
| P-08 | P0 | Citation navigation | Every emitted citation resolves to evidence in the frozen report snapshot. Selecting a citation highlights the original post/comment/reply, result, or trend report. Unknown IDs reject report. |
| P-09 | P0 | Trending Now dashboard | Fetch top 10 current trends for selected country on startup when enabled, permitted, and stale; refresh no more than once an hour while open. Show search-volume metric, growth %, related news (if provided), freshness. Selecting a trend fills query; never auto-runs research. |
| P-10 | P0 | Query Trends panel | Fetch one explicit topic/keyword and one region over selected time window; show relative interest-over-time sparkline and related/rising queries if returned. Distinguish unavailable/low-volume from zero; label timeframe/region/normalization. Treat unrelated or ambiguous data as not relevant. |
| P-11 | P0 | Failure, cancel and no-AI mode | Retain available permitted sources; retry failed provider only after bounded retry policy; cancel tasks. Show no-report state if AI fails. No automatic ambiguous retries. |
| P-12 | P0 | Settings and budgets | Provider toggles, local service URLs, adapter backend selection, configurable caps, **optional Groq toggle with cost display**, cost estimates and reconciliation; block unknown cost until approved. Dashboard refresh has separate budget. |
| P-13 | P0 | History and export | Local query history, optional authorized cache, purge, Markdown/JSON export only for permitted content and derived outputs. Include dates, coverage, adapter labels, availability class, and source references. |
| P-14 | P0 | Safe operation | Read-only; no posting, private access, mass monitoring, or user profiling; sanitize and validate all inputs/outputs. |
| **P-15** | **P0 (new)** | **Degraded-mode honesty** | UI banner and report limitations must show which providers are degraded, unsupported, or circuit-open, and why (e.g., "Reddit: circuit open after 403s"). **No silent partial results.** |
| **P-16** | **P0 (new)** | **Adapter health and circuit breaker** | Daily smoke test per adapter; alert after 3 consecutive failures; circuit opens on repeated blocks and auto-probes after cooldown. `signal doctor --local` reports status. |
| **P-17** | **P0 (new)** | **One-time setup** | `signal doctor --local` verifies SearXNG, local inference runtime, and installed adapters. No platform account required. Demo mode works with no network. |
| P-18 | P1 | Full-page enrichment and follow-up | Fetch permitted selected article content with explicit consent; follow-up against frozen snapshot or explicit new search. |
| P-19 | P2 | Advanced comparisons and monitoring | Compare several trend keywords on a shared scale; scheduled research and trend alerts under fresh authorization and budget controls. |

## 5. User journey

1. Install and start SIGNAL. Run `signal doctor --local` (or let first-launch guide do it) to verify SearXNG and the local inference runtime. **No platform account, no API key.** Demo mode uses synthetic fixtures and no network.
2. Home screen shows the search bar, Quick/Deep selector, provider toggles, country, cached/refreshing Trending Now feed, adapter health indicator, help, and recent queries.
3. Type a natural-language question or keyword search. Use filters and confirm a separate keyword if the question is poorly suited to Trends. Review the mode and confirm. **Cost is $0.00 unless optional Groq is enabled.**
4. Research screen shows arriving posts, comments/replies, search results, and keyword Trends; optional enrichment has its own progress. Browse evidence without waiting for AI. **Degraded providers appear as labeled status.**
5. Report view shows the concise answer, key findings with inline citations, opposing evidence, relevant Trends context, limitations (including degraded providers), conclusion, and source coverage.
6. Press Enter on a citation to locate evidence, open the original URL, or export a permitted report.
7. Optionally, if the user has enabled Groq and judges the local report insufficient, they may **explicitly re-synthesize the same snapshot** with Groq after confirming cost. No re-fetch occurs.
8. Refine the query or return home; previously fetched results remain visible subject to retention rules.

## 6. Experience specification

### Desktop terminal layout (illustrative; synthetic result counts)

```text
┌─ SIGNAL ───────────────────────────────────────────────────────┐
│ Search: Which TUI framework should I use?                       │
│ [Quick ▼] Reddit ✓  X ✓  Web ✓  Trends ✓ | Est. $0.00  Local   │
│ ⚠ Reddit: circuit open (403) · X search: best-effort            │
├─ SOURCES ───────────────────────┬─ REPORT ──────────────────────┤
│ Reddit posts      10 ✓ (adaptive)│ Short answer [R1,W2]          │
│ Reddit comments   18 ✓          │ Key findings [C2,X3]          │
│ X posts/replies   0  unsupported│ Differing views [C5,X7]        │
│ Web organic       20 ✓          │ Trends context [T1]            │
│ Topic Trends       1 ✓          │ Caveats / conclusion           │
│ [C2] Comment ↳ [R1]             │                               │
│ [W2] Web result (snippet)       │ Query interest (IN, 30d)       │
│                                 │ ▁▂▄▃▅▆▅▇  Relative 0–100      │
├─ TRENDING NOW (IN) ─────────────┴──────────────────────────────┤
│ Trend A    Trend B    Trend C        Updated: 7 min ago         │
├────────────────────────────────────────────────────────────────┤
│ / Search  Tab Panels  ↑↓ Navigate  Enter Inspect  o Open  q     │
└────────────────────────────────────────────────────────────────┘
```

Wide view: split evidence/report, collapsible topic trends and Trending Now panels. Narrow view: tabs with one focused panel. Color-independent status text, keyboard help, safe focus. Trend charts label keyword, geography, interval, and 0–100 normalized scale; don't turn a missing value into zero. **Degraded-provider banner is always visible when any provider is degraded or unsupported.**

| Key | Action |
|---|---|
| / | Focus search |
| Tab / Shift-Tab | Cycle focus |
| j/k or arrows | Move through focused list when not editing |
| Enter | Submit query / inspect selected item |
| o | Open selected original HTTP(S) URL |
| r | Retry/refresh with confirmation if needed |
| m | Toggle Quick/Deep preset outside text input |
| e | Export permitted report |
| g | Toggle optional Groq re-synthesis (only if enabled) |
| Esc | Cancel search or close focused overlay |
| ? | Help |
| q | Quit outside editing; confirm if work is running |

## 7. Report contract

- Direct answer: 1–3 sentences.
- Key findings: 3–5 bullets when enough evidence exists; each bullet has citations.
- Trend context: relative search interest over the specified term, geography, and time window, plus related queries when meaningful; cite the trend report. No trend data means explicitly unavailable. Do not infer sentiment, absolute popularity, customer counts, or causation.
- Alternative views: material disagreement or "no disagreement observed in the retrieved sample"; do not equate silence with consensus.
- **Evidence limits (v0.3):** provider failures, **degraded or unsupported providers**, date filters, sample counts, snippet-only sources, unsupported assertions, missing data, **local-model synthesis notice when applicable**.
- Conclusion: what is reasonable to infer or do next, supported with citations; otherwise explicit insufficient evidence.
- Target ≤350 words for standard mode, excluding source list. No unsupported vote/share counts, population-level sentiment, or invented citations.
- Source list: app-generated ID, title, provider, **adapter/backend**, **availability class**, original URL, retrieval time, evidence type, parent/root IDs for discussion evidence. Trends citations link to provider-supplied or app-constructed Google Trends Explore page using the actual term/region/window. Only permitted content is exported.
- Evidence labels: official/first-party, independent reporting, community anecdote (post/comment/reply), search snippet, normalized trend metric; labels are provenance hints, not automatic truth ratings.

## 8. Metrics and validation

No baseline collected yet. These are initial test targets, not promises.

| Metric | MVP target |
|---|---|
| Time to first usable source | Median ≤15 seconds for authorized live queries under normal conditions; cache hits faster |
| Time to concise report | Quick median ≤45 seconds; Deep median ≤80 seconds; collect p95, partial results, and timeouts separately. **Local inference model load may add time on first call; report separately.** |
| Traceable citations | 100% resolve to the input evidence snapshot in automated validation |
| Supported claims | ≥90% on human review of at least 30 representative queries; no claims accepted simply because they have citations |
| **Recurring cost** | **$0.00 for the default local-only path** |
| **Degraded-mode transparency** | 100% of degraded/unsupported providers appear in report limitations and UI banner |
| **Adapter health** | Smoke test runs at least daily; circuit-breaker state recorded and visible |
| **Availability (new, informational)** | Track per-adapter success rate on the eval set; **do not promise a floor for Reddit/X** |
| Workflow usefulness | ≥70% of 10 pilot users prefer SIGNAL over their normal process for at least one task |
| Time saved | ≥40% median on timed tasks versus manual cross-platform workflow |
| Cost predictability | 100% of started optional Groq jobs respect preflight policy and record provider-reported spend or unknown status |

Evaluation set: technology comparisons, bug symptoms, recent announcements, customer complaints, no-result queries, contradictory evidence, nested replies, missing parents, duplicate conversations, **Reddit 403/degraded cases**, **X unsupported-search cases**, low-volume trends, and snippet-only/single-provider cases. Record qualitative trust and failure-recovery feedback. No telemetry by default; opt-in user testing.

## 9. Launch plan

- **Gate 0:** Verify provider authorization and retention/AI-processing conditions; run capped smoke tests on SearXNG, `reddrix` (adaptive/false), `x-tweet-fetcher` (`fxtwitter`, and Nitter if self-hosted), and `trendspyg` (RSS + Explore). Develop against synthetic fixtures until approved. **Record actual failure rates for Reddit and X.**
- **Week 1:** Runnable TUI with search mode presets, local adapters, status, source/thread viewer, adapter health; demo mode first.
- **Week 2:** Bounded thread enrichment, deduplication, ranking, local `llama.cpp` synthesis, validated report and citation navigation; optional Groq path behind explicit toggle.
- **Week 3:** Both Trends modes, local settings/history/cache, export, adapter health/circuit breakers, degraded-mode UI, pilot testing.
- **Release:** Installable local CLI/TUI; documented limitations; compliance gate passed; no secret leakage; test suite and 30-query eval completed.

Schedule assumes one developer, available provider rights, and no production backend. It is an estimate.

## 10. Non-goals

No full social timeline, social posting, accounts, chat rooms, private DMs, user tracking, autonomous web browsing, embeddings/vector DB, web server, agent swarm, streaming model tokens, enterprise billing, unbounded thread harvesting, or multi-keyword trend comparisons in v0.3. **No Apify actors. No mandatory cloud inference. No browser required on the normal path. No promise of complete Reddit or X retrieval.**

## 11. Main risks and decisions

- **Platform restrictions:** Reddit requires permission for certain data access and AI uses; commercial products require permission/contract. X usage must comply with content access, redistribution, and processing conditions. **Self-hosting and no API key do not grant rights.** Enable only authorized integrations; if blocked, use approved sources or synthetic fixtures rather than circumventing restrictions.
- **Reddit availability (v0.3, explicit):** `reddrix` with `stealth=adaptive` **works most of the time but fails intermittently** (403, init failure, timeout). Login-free `.json`/RSS paths are effectively dead. Reddit actively changes anti-bot behavior; **without adapter updates, failure probability approaches 100%.** Mitigations: adapter registry (BR-1), availability labeling (BR-2), smoke tests (BR-3), circuit breaker (BR-4), adaptive default (BR-5).
- **X availability (v0.3, explicit):** **single-tweet via FxTwitter is reasonably reliable** (subject to UA and rate limits). **X search, timelines, and reply-thread expansion are effectively unavailable without a self-hosted Nitter**, which needs an X account and carries ban risk — conflicting with the no-account goal. Mitigations: browser fallback off by default (BR-6), honest labeling (BR-7), best-effort reporting (BR-11).
- **Web search availability:** SearXNG aggregates upstream engines that can rate-limit the instance's IP. **Zero cost does not mean unlimited volume.** Mitigations: multi-engine diversity, bounded results, no paid fallback.
- **Trends availability:** RSS is fast and reliable; Explore is slower and rate-limited. Unknown is not zero. Stale cache must show timestamp.
- **Local model quality:** A 4B–20B model is weaker than frontier cloud models on complex multi-hop synthesis. Expect more repair calls and more "insufficient evidence" outputs. Mitigations: citation validation, insufficiency handling, optional explicit Groq re-synthesis (BR-10), local-model notice in report.
- **AI may hallucinate or overgeneralize:** evidence snapshot, ID validation, and pilot review. Valid IDs are not proof of entailment.
- **Naming and monetization:** validate final name. Proposed open-source local-first BYOK MVP; monetization out of scope pending rights and demand.
- **Blast-radius principle (v0.3):** *Do not hunt for a never-breaking replacement. Build a replaceable adapter layer, detect breakage quickly, contain it, and keep the rest of the product working.*

## 12. References

- SearXNG: https://docs.searxng.org/
- reddrix: repository link pinned after smoke test
- x-tweet-fetcher: https://github.com/303562915/x-tweet-fetcher
- FxTwitter API: https://api.fxtwitter.com/
- Nitter (self-host only): https://github.com/zedeus/nitter
- trendspyg: repository link pinned after smoke test
- trendzeist-mcp: optional alternative, repository link pinned after smoke test
- llama.cpp / llama-cpp-python: https://github.com/abetlen/llama-cpp-python
- Ollama: https://ollama.com/
- Groq structured outputs: https://console.groq.com/docs/structured-outputs
- Reddit Responsible Builder Policy: https://support.reddithelp.com/hc/en-us/articles/42728983564564-Responsible-Builder-Policy
- Reddit data access: https://support.reddithelp.com/hc/en-us/articles/14945211791892-Developer-Platform-Accessing-Reddit-Data
- X policy: https://docs.x.com/developer-terms/policy
- X agreement: https://docs.x.com/developer-terms/agreement

---

## Summary of what changed

**Removed:** Apify actors, Google primary/fallback, Trends actor, mandatory Groq, per-item cost modeling, actor IDs, browser-dependent scraping on the default path.

**Added / changed:**

- **Local-only default stack:** SearXNG, `reddrix` (adaptive default), `x-tweet-fetcher` (`fxtwitter` default), `trendspyg` (RSS + Explore), `llama.cpp` (`gemma3:4b` default).
- **Groq optional**, explicit toggle, re-synthesis of the existing snapshot only.
- **Availability classes** (`reliable` / `best_effort`) on every source and status.
- **Degraded-provider honesty:** `degraded_providers` in snapshot, mandatory in report limitations, UI banner.
- **Blast-radius controls BR-1 to BR-12:** adapter registry, availability labels, daily smoke tests, circuit breakers, adaptive Reddit default, browser fallback off by default, X search labeling, bounded retries, fixtures always available, Groq explicit only, degraded reporting, pinned adapter versions.
- **New P0 requirements:** P-15 degraded-mode honesty, P-16 adapter health/circuit breaker, P-17 one-time setup.
- **Cost baseline: $0.00**, with optional Groq daily soft limit only.
- **Explicit risk statements** for Reddit and X failure probabilities, so the product does not overpromise.

The evidence contracts, citation validation, report schema, partial-result handling, and security/authorization gates are **preserved** — they are what make the honest, lightweight stack viable.