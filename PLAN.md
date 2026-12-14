# PLAN.md — mcplens (working name)

> A local-first, single-binary **MCP gateway and AI traffic inspector** written in Go.
> It sits between an AI agent/client and the MCP servers + LLM APIs it talks to and gives you
> **visibility** (what was actually sent), **cost tracking**, **secret-leak detection**, and **policy control**.

Module path (change if the name changes): `github.com/0x-70da/mcplens`

---

## 1. Idea (2 lines)

AI agents call dozens of MCP servers and LLM APIs, and nobody can see what is really being sent
(prompts, tool arguments, leaked secrets, token cost). `mcplens` is a proxy you put in front of them:
it records everything, shows it in a local dashboard, warns about leaks, and can enforce rules.

## 2. What it is (form factor)

**One Go binary (`mcplens`) = CLI + proxies + embedded local web dashboard.**
Not a desktop app, not a hosted service (team/hosted mode is a later, optional step).

Three ways to put it in the path of traffic:

| Mode | Command | Used for |
|---|---|---|
| **stdio wrapper** | `mcplens wrap -- npx some-mcp-server` | Local MCP servers launched by Claude Desktop / Cursor / VS Code / Claude Code (the most common case) |
| **HTTP reverse proxy** | `mcplens proxy --listen 127.0.0.1:8080 --upstream https://mcp.example.com/mcp` | Remote MCP servers (Streamable HTTP / SSE) |
| **LLM API proxy** | `mcplens llm`, then set the client's base URL (e.g. `ANTHROPIC_BASE_URL=http://127.0.0.1:8787`) | Seeing prompts, token usage and cost of the model calls |

No TLS interception (MITM) in the MVPs. Base-URL override and config rewriting are simpler, safer, and need no CA install.

### Where the user sees the dashboard
- `mcplens ui` starts a local web server on **`http://127.0.0.1:7777`** and opens the user's default browser (`--no-open` to skip, `--port` to change).
- It is a normal browser tab. No Electron, no separate app.
- The first URL contains a random token; the server sets a cookie and redirects to a clean URL.
- Default bind is localhost only. Binding to a non-local address (Docker/team use) is refused unless an explicit `--auth-token` is provided.

### How people install it
- `go install github.com/0x-70da/mcplens/cmd/mcplens@latest` (works because generated code is committed, see section 6)
- GitHub Releases binaries (GoReleaser: linux/macOS/windows, amd64/arm64) with checksums and signatures
- Homebrew tap, Scoop bucket
- `npx mcplens` (tiny npm shim that downloads the right binary)
- Docker image on ghcr.io (distroless, non-root)
- `curl -fsSL .../install.sh | sh`

### How people use it (target UX)
```bash
mcplens init                      # find Claude Desktop/Cursor/VS Code configs, offer to wrap servers (diff + backup, --undo)
mcplens ui                        # open the dashboard
mcplens logs --follow             # terminal tail
mcplens stats --since 24h         # cost, calls, slowest tools, findings
mcplens policy check policy.yaml  # validate rules
```

## 3. Users, features, non-goals

Users: developers using AI agents/MCP servers daily; small teams wanting visibility; security-minded people.

Features by value:
1. See every MCP message (request/response/notification) with latency and errors
2. Live dashboard + terminal viewer
3. Remote MCP + LLM API proxying with streaming support
4. Token and cost tracking (including "how many tokens do my MCP tool definitions cost per request?")
5. Secret/PII leak detection and redaction
6. Policies (allow/deny tools, budgets, rate limits) and tool-description pinning (detect "rug pull" / tool poisoning)

Non-goals for now: multi-tenant SaaS, TLS interception, LLM-based classifiers, a desktop GUI app, a JS-heavy SPA.

## 4. Stack (chosen for Go and for this project)

| Area | Choice | Why |
|---|---|---|
| Language | Go (latest stable; support the latest two releases) | Static binary, great networking/concurrency, easy cross-compile |
| Build/tools pinning | `tool` directives in `go.mod` (templ, sqlc, goose, gofumpt, govulncheck); `golangci-lint` pinned in CI/Taskfile | Reproducible, no global installs |
| Task runner | `go-task` (`Taskfile.yml`) | Go-native, cross-platform |
| CLI | `spf13/cobra` | Standard for Go CLIs |
| Config | `knadh/koanf` (defaults < file < env `MCPLENS_*` < flags) | Small, explicit precedence |
| HTTP | stdlib `net/http`, `httputil.ReverseProxy`, Go 1.22+ `ServeMux` patterns | No router dependency needed |
| JSON-RPC/MCP | Own minimal framing on `encoding/json` + `json.RawMessage` (evaluate `tidwall/gjson` for envelope peeking via benchmark). Official `modelcontextprotocol/go-sdk` **only** in tests/conformance | The proxy must be transparent and tolerate unknown methods/versions |
| Storage | SQLite via `modernc.org/sqlite` (pure Go, no CGO), WAL; `sqlc` for typed queries; `pressly/goose` for migrations | Single file, zero setup, CGO-free cross-compile |
| IDs | integer autoincrement for events (cheap ordered polling), ULID (`oklog/ulid`) for sessions | |
| Logging | `log/slog` | Stdlib |
| Rate limiting | `golang.org/x/time/rate` | Standard |
| Secret detection | Own rule set (regex + entropy) in embedded TOML/YAML, gitleaks-style rule IDs | Full control, embeddable |
| Tokens/cost | Provider-reported `usage` fields (accurate); `tiktoken-go` only as fallback estimate; pricing table in embedded YAML | |
| Policy | YAML rules first; `google/cel-go` for expressions later | |
| **Dashboard** | **`html/template` + htmx (+ SSE extension) + hand-written CSS**, assets embedded with `go:embed` (decision 2026-12-12, replacing templ+Tailwind: fewer build steps, stdlib auto-escaping for untrusted payloads, ~4 pages don't need a component framework) | Server-rendered, no Node toolchain, no SPA build, one binary. If the UI ever outgrows it, templates are replaceable without touching store/capture |
| Dashboard assets | htmx vendored (pinned version, committed), no CDN | Offline, supply-chain safe |
| Testing | stdlib `testing` + `go-cmp`, `rogpeppe/go-internal/testscript` (CLI tests), `goleak`, fuzzing, `httptest`; browser tests with `playwright-community/playwright-go` (build tag `e2e`) | Idiomatic Go testing, no Node needed |
| Lint/format | `golangci-lint` v2 (with `gofumpt` + `goimports` formatters) | See quality gates |
| Git hooks | `lefthook` | Go-native, fast |
| Release | GoReleaser + GitHub Actions (cosign keyless signing, SBOM, provenance attestation) | Standard for Go CLIs |
| Dependency updates | Dependabot (`gomod`, `github-actions`, `docker`) | |
| Observability (later) | OpenTelemetry export | |

Only non-Go piece: a tiny `npm/` shim (MVP 8) that downloads the binary.

## 5. Architecture

```
 AI client ──► [ mcplens: wrap | proxy | llm ] ──► MCP server / LLM API
                       │
                       ▼ (async, never blocks forwarding)
              capture pipeline ─► detect ─► policy ─► SQLite (shared file, WAL)
                                                         │
                                  CLI viewer ◄───────────┤
                                  Dashboard (htmx + SSE) ◄┘  (polls new rows, pushes HTML fragments)
```

### Key decision: who owns the database?
Every `mcplens wrap` is a **separate OS process** (each MCP server entry in a client config spawns its own). So there is no central daemon in the MVPs:
- Each process writes **directly** to the shared SQLite file (WAL, `busy_timeout`, `synchronous=NORMAL`), through one batching writer goroutine per process.
- The dashboard process (`mcplens ui`) reads the same file and finds new rows with `WHERE id > ?` every ~300 ms, then pushes HTML fragments over SSE.
- **Storage failures never affect traffic**: on `SQLITE_BUSY`/errors, retry with backoff, then drop the event, count it, and warn once on stderr.
- A local daemon with a unix socket / named pipe is a possible later optimization, only if measurements justify it.

### Golden rules
- **Forwarding path is sacred**: capture/detect/store run off the hot path through a bounded channel. If it is full, drop the *log event* (and count it), never stall the traffic.
- **Transparent by default**: bytes are passed through untouched unless a policy explicitly blocks/redacts.
- The proxy parses only enough JSON-RPC to correlate and label; unknown methods and fields pass through.

Core event model (`internal/capture`):
```
Event { ID, SessionID, Time, Direction(c2s|s2c), Kind(request|response|notification),
        Method, RPCID, ServerName, LatencyMs, SizeBytes, Payload(json), Error, Tags[] }
```

Planned layout:
```
cmd/mcplens/main.go
internal/
  cli/            cobra commands
  config/
  jsonrpc/        message types + framing
  mcp/            MCP-aware helpers (method names, tools/list parsing)
  proxy/          stdio/, httpmcp/, llm/
  capture/        event model + async pipeline
  store/          migrations/, queries/ (sqlc input), sqlcgen/ (generated, committed)
  detect/         secrets/, injection/
  policy/
  pricing/
  web/            dashboard: handlers, templates/*.html, static/ (htmx, css)
  testutil/       fake MCP server (re-exec helper), fixtures, helpers
npm/              npm shim (MVP 8)
.agents/skills/   agent skills installed from skills.sh (pinned in skills-lock.json)
docs/
testdata/
.github/workflows/{ci,release,nightly}.yml  .github/dependabot.yml
.golangci.yml  .goreleaser.yaml  Taskfile.yml  lefthook.yml  .editorconfig
```

## 6. Generated code rule
`go install ...@latest` must work for anyone, without running generators. Therefore **generated files are committed** (sqlc output). CI regenerates and fails if `git diff` is not empty.

## 7. Quality gates

Everything required before anything is called "done" is one command: **`task check`**.

| Gate | Tool | Task |
|---|---|---|
| Format | `gofumpt` + `goimports` (via golangci-lint formatters) | `task fmt` / `task fmt:check` |
| Lint / static analysis | `golangci-lint` v2 (see below) | `task lint` |
| "Typecheck" | `go build ./...`, `go vet ./...`, and compile all tests (`go test -run '^$' ./...`) | `task build` / `task vet` |
| Tests | `go test -race -shuffle=on -count=1 ./...` (race on Linux/macOS; Windows without race because it needs CGO) | `task test` |
| Coverage | `-coverprofile`; target ≥ 80% on `jsonrpc`, `capture`, `detect`, `policy`, `store`; reported in CI, not gamed | `task cover` |
| Vulnerabilities | `govulncheck` | `task vuln` |
| Module hygiene | `go mod tidy -diff`, `go mod verify` | `task mod:check` |
| Generated code | `go generate ./...` + sqlc, then `git diff --exit-code` | `task generate:check` |
| SQL | `sqlc vet`, migrations apply cleanly on an empty DB (up and down) | part of `generate:check` / tests |
| Secrets in repo | `gitleaks` | CI + pre-commit |
| Workflows | `actionlint` | CI |
| Release config | `goreleaser check` + `goreleaser release --snapshot --clean` | CI |
| Fuzz | `go test -fuzz` short runs on parsers/scanners (corpus in `testdata/fuzz`) | nightly CI, `task fuzz` |
| Browser e2e | `playwright-go`, build tag `e2e` | `task e2e` |
| Benchmarks | `go test -bench` (hot path), compare with `benchstat`; not a blocking gate | `task bench` |

`task check` = `fmt:check` + `mod:check` + `generate:check` + `lint` + `vet` + `build` + `test` + `vuln`.

`golangci-lint` v2 baseline (configured in MVP 0, tune after seeing noise): `errcheck`, `govet`, `staticcheck`, `unused`, `ineffassign`, `revive`, `gosec`, `bodyclose`, `noctx`, `contextcheck`, `errorlint`, `gocritic`, `misspell`, `unconvert`, `unparam`, `nilerr`, `sqlclosecheck`, `rowserrcheck`, `exhaustive`, `copyloopvar`, `intrange`, `usestdlibvars`, `perfsprint`, `tparallel`, `forbidigo` (no `fmt.Print*`/`log.Print*` outside `cmd/` output code), `depguard` (enforce package layering), plus the `modernize` analyzer.

Git hooks (`lefthook`): pre-commit = format check on staged files + fast lint + gitleaks; pre-push = `task test`.

## 8. CI/CD

This is a CLI/library-style product, so **"CD" = building, signing and publishing releases**, not deploying a server.

**`ci.yml`** (on `pull_request` and push to `main`; the repo is public so Actions minutes are free)
- `lint`: golangci-lint, `fmt:check`, `mod:check`, `generate:check`, actionlint, gitleaks
- `test`: matrix `ubuntu`, `macos`, `windows` × Go `stable` and `oldstable`; `-race` on Linux/macOS; coverage uploaded as artifact
- `build`: cross-compile matrix (linux/mac/windows × amd64/arm64) with `CGO_ENABLED=0 -trimpath`
- `vuln`: govulncheck
- `e2e`: dashboard browser tests on Linux (playwright-go)
- `release-check`: `goreleaser check` + snapshot build
- `ci-success`: single gate job that depends on all required jobs (used for branch protection)

**`release.yml`** (on tag `v*`; permissions: contents write, packages write, id-token write, attestations write)
- Re-runs `task check`, then GoReleaser: archives + checksums + changelog from conventional commits → GitHub Release
- Signing with cosign (keyless/OIDC), SBOM, build provenance attestation
- MVP 3: binaries only. MVP 8 adds: Homebrew tap, Scoop bucket, Docker image (multi-arch, ghcr.io, distroless), npm shim publish (with provenance)
- Required repo secrets (owner creates them; the agent lists exactly which and why, never invents values): tap/bucket token, npm token

**`nightly.yml`** (schedule + manual): fuzz run per fuzz target (~60 s each), govulncheck, full e2e, optional benchmark run.

**Repo settings** (agent configures with `gh api` if its token allows, otherwise tells the owner): protect `main` (require PR and `ci-success`, linear history, no force-push), enable Dependabot alerts and secret scanning.

Release process: semver; the agent tags only when this plan says so, after all checks pass; `CHANGELOG` is generated by GoReleaser from conventional commits.

---

## 9. MVPs

Work strictly **one MVP at a time**. Tick checklist items as they are done. An MVP is finished only when its **Definition of Done** passes and `task check` is green.

### MVP 0 — Foundation
**Goal:** a clean repo where every later MVP lands safely.
- [x] Verify environment (Go, git, `gh` auth, Docker optional); report what is missing
- [x] Create the public GitHub repo (MIT license), module `github.com/0x-70da/mcplens`, layout from section 5, `.gitignore`, `.editorconfig`
- [x] `cmd/mcplens` + cobra root + `version` command (version/commit/date via `debug.ReadBuildInfo` and ldflags)
- [x] `config` package (koanf): defaults, `MCPLENS_*` env, flags; data/config/cache paths per OS (`os.UserConfigDir`, XDG data dir helper)
- [x] `slog` setup (text for humans, JSON option); logs never to stdout in wrap mode
- [x] Pin tools with `tool` directives in `go.mod`; `Taskfile.yml` with every task from section 7 (`check`, `fmt`, `lint`, `vet`, `build`, `test`, `cover`, `vuln`, `mod:check`, `generate`, `generate:check`, `e2e`, `fuzz`, `bench`)
- [x] `.golangci.yml` (v2) with the baseline in section 7 and `depguard` layering rules
- [x] `lefthook.yml` hooks
- [x] `testutil`: **fake MCP server** implemented via the test-binary **re-exec pattern** (`TestMain` re-executes the test binary as the child), so tests need no pre-built binary and work on all OSes; controllable latency/error/large-output modes
- [x] `testscript` harness for CLI tests
- [x] CI workflows `ci.yml`, `nightly.yml`, `dependabot.yml` (release workflow comes in MVP 3)
- [x] README skeleton (problem, planned usage), `docs/` stub, `SECURITY.md`, `CONTRIBUTING.md`
- [x] Repo protection settings (or a precise list for the owner) — precise list given in the MVP 0 PR; owner to apply (connector cannot change repo settings)

**DoD:** `task check` passes locally and `ci-success` is green on a PR; `mcplens version` works on Linux/macOS/Windows in CI.

### MVP 1 — stdio wrapper (the core trick)
**Goal:** `mcplens wrap -- <command>` is invisible to client/server but records every message.
- [x] `jsonrpc`: message types (request/response/notification; id as string|number), newline-delimited framing with a large-message-safe reader (no default `bufio.Scanner` limit)
- [x] Spawn the child; forward client stdin → child stdin and child stdout → our stdout byte-faithfully; child stderr → our stderr; our logs never touch stdout
- [x] Cross-platform process handling: `exec.LookPath` and Windows `.cmd` shims (`npx`), process groups, signal/console-event handling, exit-code propagation, clean shutdown (close stdin, wait, kill after timeout)
- [x] Capture pipeline: bounded async channel, drop counter, flush on exit
- [x] Correlate request ↔ response by id **per direction** (servers can send requests to clients too); latency; errors and timeouts
- [x] Session ID (ULID) per run; server name from `--name` or the command
- [x] Temporary sink: JSONL file (SQLite arrives in MVP 2)
- [x] Tests: fake server through the wrapper (golden JSONL), fuzz the framing/parser, >1 MB payloads, slow/killed child, `goleak`, `-race`
- [x] Benchmark: per-message overhead on the stdio path

**DoD:** a Claude Desktop/Cursor-style config using `mcplens wrap -- <fake-server>` works unchanged; golden tests pass on all three OSes; no goroutine leaks; median overhead < 1 ms.

### MVP 2 — Storage and terminal viewer
**Goal:** persistent history shared across processes, and a useful CLI.
- [x] SQLite store (WAL, `busy_timeout`, file perms `0600`), goose migrations, sqlc queries; tables `sessions`, `events`, `servers`
- [x] Batch inserts from the capture pipeline; resilient to `SQLITE_BUSY` (retry/backoff, then drop+count)
- [x] `mcplens logs [--follow] [--server] [--method] [--since]`, `sessions`, `show <event-id>`
- [x] `mcplens stats --since` (calls per tool, p50/p95 latency, error rate)
- [x] Retention setting and `mcplens purge`
- [x] Tests: store integration on temp DBs, **many concurrent writer processes**, migration up/down, `sqlc vet`

**DoD:** wrap two servers at once, use them, query combined history from the CLI; data survives restarts.

### MVP 3 — Dashboard and first release (v0.3.0)
**Goal:** see everything in a browser, and ship a first installable release.
- [x] `internal/web`: `net/http` handlers returning HTML (`html/template`), htmx for filters/pagination, htmx SSE extension for live rows; hand-written CSS (dark/light via `prefers-color-scheme`); htmx vendored and pinned; everything embedded with `go:embed`
- [x] Pages: live timeline, session detail, event detail (request/response side by side, pretty-printed collapsible JSON, copy button), filters, search
- [x] `mcplens ui` (`--port`, `--no-open`, `--addr`); opens the default browser at the tokenized URL; sets a cookie and redirects
- [x] Localhost security: bind `127.0.0.1`, **Host-header validation (DNS-rebinding protection)**, per-run token, `SameSite=Strict` cookie, strict CSP (`default-src 'self'`), no external assets; non-local bind requires explicit `--auth-token`
- [x] Dark/light via `prefers-color-scheme`, responsive, accessible semantic HTML
- [x] Tests: handler tests with `httptest` (assert on rendered HTML), SSE test, a few browser tests (`playwright-go`, tag `e2e`)
- [x] `release.yml` + `.goreleaser.yaml` (binaries, checksums, changelog, signing, SBOM); **tag v0.3.0**

**DoD:** `mcplens ui` shows live traffic from a wrapped server; e2e passes; the released binary installs and runs on a clean machine on all three OSes.

### MVP 4 — HTTP MCP proxy and LLM API proxy
**Goal:** cover remote MCP servers and the model calls themselves.
- [x] `mcplens proxy`: reverse proxy for Streamable HTTP (POST JSON or SSE response, GET SSE stream); preserve `Mcp-Session-Id` and `Mcp-Protocol-Version`; `FlushInterval = -1`; tee bodies **without buffering whole streams**
- [x] Tolerate newer protocol revisions (including the stateless 2026-07-28 revision): never reject unknown fields/methods
- [x] `mcplens llm`: OpenAI-compatible (`/v1/chat/completions`, `/v1/responses`) and Anthropic (`/v1/messages`) proxying with streaming pass-through; auth headers forwarded but **never stored** (always redact `Authorization`, `x-api-key`, cookies)
- [x] Incremental parsing of streamed responses to extract model, usage, stop reason
- [x] Client cancellation propagates upstream; configurable timeouts
- [x] Tests: `httptest` upstreams (JSON, SSE, slow, abrupt close), golden streams, `goleak`, `-race`

**DoD:** point an agent's base URL at `mcplens llm` and a remote MCP URL at `mcplens proxy`; both stream correctly and appear in the dashboard.

> Onboarding pulled forward (2026-12-13, user request): `mcplens setup
> [opencode|claude|codex|copilot|t3|all]` rewrites client MCP configs
> (wrap local, gateway URL for remote, backup + --undo) and `mcplens up`
> runs dashboard + MCP gateway (/mcp/<name>) + LLM proxy in one process,
> so any agent/tool (incl. T3 Code's MCP gateway) routes through mcplens
> after a one-time setup. API keys stay in the client.

### MVP 5 — Tokens and cost
- [x] Read `usage` (input/output/cache read/cache write tokens) from responses
- [x] Embedded pricing YAML (per model, versioned, user-overridable)
- [x] Cost per session/day/model/tool in dashboard and `mcplens stats`; budget view
- [x] **Tool-definition overhead report:** size of `tools/list` in tokens, "this server adds ~N tokens to every request"
- [x] Largest tool results report (what bloats context)
- [x] Tests with recorded provider responses in `testdata/`

**DoD:** dashboard shows cost per day/model/session; the overhead report works for the fake server and one real server.

### MVP 6 — Secret and PII detection
- [x] Rule engine: regex + entropy, allowlist/stopwords, rule IDs, severity
- [x] Rules for common cloud/API keys, private keys, JWTs, connection strings, emails, phone numbers
- [x] Scan outbound prompts, tool-call arguments, tool results
- [x] Modes: `log-only` (default) → `redact-in-logs` → `block` (wired in MVP 7)
- [x] Stored payloads are redacted when redaction is on; findings table (rule, location, masked preview); dashboard "Findings" page
- [x] Tests: true/false-positive corpus in `testdata/`, fuzz, benchmark (no noticeable latency)

**DoD:** a fake key placed in a prompt is flagged and masked in storage; benchmark within budget.

### MVP 7 — Policies and tool pinning
- [x] `policy.yaml` schema: allow/deny tools per server, argument constraints, rate limits, token/cost budgets, finding actions
- [x] Enforce on `tools/call`: return a proper JSON-RPC error when blocked; log the decision
- [x] **Tool pinning:** hash each server's `tools/list`; alert (or block) when a tool description/schema changes, plus basic prompt-injection heuristics on tool descriptions
- [x] `mcplens policy check`, `mcplens policy test` (dry-run against recorded events)
- [x] Optional human approval for sensitive tools (terminal/dashboard)
- [x] Tests: table-driven policy tests, replay tests from recorded sessions

**DoD:** a denied tool call is blocked and visible in the dashboard; a changed tool description triggers an alert.

### MVP 8 — Packaging, onboarding, docs (v1.0.0)
- [x] `mcplens init`: detect Claude Desktop / Cursor / VS Code / Claude Code configs, show a diff, back up, wrap selected servers; `init --undo`
- [x] Install scripts (`install.sh` curl|sh + `install.ps1`, checksum-verified). Homebrew tap, Scoop bucket, Docker image and npm shim cancelled for v1.0.0 by owner decision 2026-12-14; may be added later on request
- [x] Docs (`docs/`, optionally a Hugo site on GitHub Pages): quickstart, modes, policy reference, security model, FAQ; README with architecture diagram and demo GIF
- [x] Security review pass: file permissions, localhost binding, no telemetry, dependency audit
- [x] **Tag v1.0.0**

**DoD:** fresh machine → install → `mcplens init` → traffic visible in the dashboard, following only the README.

### MVP 9+ (optional)
Team/hosted mode (Postgres, auth, multi-user), OpenTelemetry/Prometheus export, CEL policies, webhooks/Slack alerts, session replay for MCP-server regression testing, opt-in TLS interception.

### Post-1.0 — Terminal UI (TUI)
- [ ] `mcplens tui` with Bubble Tea + Lip Gloss: live timeline, session/event
  detail, filters/search — another read-only consumer of `internal/store`
  query APIs (same surface as dashboard and CLI viewer). Planned after
  v1.0.0; keep store queries UI-agnostic so this stays a thin layer.

---

## 10. Cross-cutting requirements (every MVP)
- Tests are part of the MVP (unit + integration; browser tests when the dashboard changes); `task check` must be green
- Update `README.md`/`docs/` and this file's checkboxes at the end of each MVP
- No telemetry; captured traffic never leaves the machine
- Performance budget: proxy adds < 1 ms median per message on the stdio path (benchmarked)
- Cross-platform: Linux, macOS, Windows all stay green in CI

## 11. Reusable prompt: go to the next MVP

```
Read AGENTS.md and PLAN.md. Find the first MVP that is not fully checked off and work on it only.
Before coding, list the tasks you will do and any decision I need to make.
Implement, write the tests, and run `task check` (plus e2e if the dashboard is touched).
Tick the checklist in PLAN.md, update README/docs, commit with conventional commits on a branch,
open a PR, make sure CI is green, and merge. Tag a release only if PLAN.md says so.
Stop at the end of the MVP and give me a short report.
```
