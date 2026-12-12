# AGENTS.md

Instructions for AI agents working on **mcplens**, a Go MCP gateway / AI traffic inspector.
Read this file and `PLAN.md` before doing anything. Rules are numbered so new ones can be appended.

## 1. Workflow

1.1. Work on **one MVP at a time**, in the order of `PLAN.md`. Never start the next MVP before the current one meets its Definition of Done.
1.2. Before coding, write a short task list and flag any decision that needs the owner. Ask before architectural changes that are not in the plan.
1.3. Work in small steps; every step compiles and passes tests.
1.4. After finishing an MVP: tick its checkboxes in `PLAN.md`, update `README.md`/`docs/`, then stop and report (done, decided, next).
1.5. If the plan, this file, and the code conflict, **stop and notify the owner** before continuing.
1.6. If a task seems to require breaking a rule here, ask first. Never silently work around a rule.
1.7. Never claim something works without running it. Report real command output, not assumptions.
1.8. Versions, flags and config formats of tools and libraries change. Verify them with the Context7 MCP (or official docs) instead of relying on memory. The MCP spec in particular is a moving target.

## 2. Git and GitHub

2.1. You manage the repo with the `gh` CLI: create it if missing, branch, commit, push, open and merge PRs, configure repo settings when your token allows (otherwise give the owner an exact list).
2.2. One branch per MVP or feature (`mvp-1-stdio-wrapper`, `fix/...`). Never commit directly to `main`.
2.3. Conventional commits (`feat:`, `fix:`, `test:`, `refactor:`, `docs:`, `chore:`, `ci:`). Small, focused commits; the changelog is generated from them.
2.4. Merge only when `ci-success` is green. Tag a release only when `PLAN.md` says so, after all checks pass.
2.5. Never invent secrets or tokens. When a repo secret is needed (tap/bucket token, npm token), tell the owner exactly which one, why, and where to set it.

## 3. Commands (Taskfile)

All commands go through `Taskfile.yml`. Raw equivalents in parentheses.

- `task check` runs everything required before "done": `fmt:check`, `mod:check`, `generate:check`, `lint`, `vet`, `build`, `test`, `vuln`
- `task fmt` / `task fmt:check` (`gofumpt`, `goimports`, `templ fmt`)
- `task lint` (`golangci-lint run`)
- `task vet` (`go vet ./...`) and `task build` (`go build ./...`)
- `task test` (`go test -race -shuffle=on -count=1 ./...`; Windows runs without `-race`)
- `task cover`, `task bench`, `task fuzz`
- `task vuln` (`govulncheck ./...`)
- `task mod:check` (`go mod tidy -diff`, `go mod verify`)
- `task generate` / `task generate:check` (templ, sqlc, Tailwind CSS; then `git diff --exit-code`)
- `task e2e` (browser tests, build tag `e2e`)

An MVP is **not done** until `task check` passes (plus `task e2e` when the dashboard is touched).

## 4. Go language and style

4.1. Idiomatic Go: Effective Go, Go Code Review Comments, Google Go Style Guide. Cohesive small packages; no `util`/`common`/`helpers` packages.
4.2. Avoid `any`/`interface{}`; use it only when truly necessary (e.g. decoding unknown JSON) and document why. Prefer concrete types; define small interfaces **in the consuming package**; accept interfaces, return structs.
4.3. Errors: always handle them; wrap with context using `%w`; use `errors.Is/As`; sentinel/typed errors only when callers branch on them. No `panic` outside `main` and impossible-state checks. No ignored errors (`_ =` needs a comment).
4.4. `context.Context` is the first parameter of anything that does I/O or can block; always propagate cancellation; never store contexts in structs.
4.5. Concurrency: every goroutine has an owner, a shutdown path, and a bounded lifetime. Prefer `errgroup`/channels with clear ownership. Shared state is protected or confined. No goroutine leaks (verified by `goleak`).
4.6. One concern per file; small files. Put the main/exported function first and its small helpers below it. Keep functions short; extract named helpers instead of long bodies.
4.7. No package-level mutable state; no `init()` side effects. Dependencies are passed explicitly.
4.8. Logging: `log/slog` with structured fields. No `fmt.Print*`/`log.Print*` outside deliberate CLI output code (enforced by `forbidigo`).
4.9. Dependencies: prefer the standard library. Every new dependency needs a one-line justification in the PR and must be maintained, permissively licensed and pure Go. **No CGO** (SQLite via `modernc.org/sqlite`).
4.10. Exported identifiers have doc comments; comments explain *why*. Run `go mod tidy` when dependencies change.
4.11. Use modern Go (generics where they simplify, `slices`/`maps`/`cmp`, range-over-func/ints, `errors.Join`, `t.Context()`), within the supported Go versions (latest two releases).
4.12. Build with `CGO_ENABLED=0 -trimpath`; version info via ldflags/`debug.ReadBuildInfo`.

## 5. Project structure

Follow the layout in `PLAN.md` section 5. Application code lives in `internal/`; `cmd/mcplens` is the only entry point.

5.1. Dependencies point inward (`depguard` enforces it): `cli` → `proxy`/`web` → `capture`/`store`/`detect`/`policy`. `jsonrpc`, `mcp`, `capture` never import `cli` or `web`.
5.2. SQL lives only in `internal/store/queries/*.sql` (sqlc) with migrations in `internal/store/migrations/` (goose). No SQL strings elsewhere.
5.3. Configuration goes only through the `config` package (flags > env `MCPLENS_*` > file > defaults). Document every setting. If an env var is required, add it to `.env.example`; the owner fills real values.
5.4. **Generated code is committed** (templ, sqlc, built Tailwind CSS) so `go install` works without generators. Never hand-edit generated files; run `task generate`. CI fails on a dirty diff.
5.5. Tools are pinned with `tool` directives in `go.mod`; do not require global installs.

## 6. Proxy correctness (critical)

6.1. **Transparent by default.** Forwarded bytes are never modified unless a policy explicitly blocks or redacts. Unknown methods, fields and protocol versions pass through.
6.2. **Never stall the forwarding path.** Capture, detection and storage run asynchronously through a bounded channel. If it is full, drop the *log event*, increment a counter, never block traffic.
6.3. **Storage failures never affect traffic.** Retry with backoff on `SQLITE_BUSY`, then drop and count; warn once on stderr.
6.4. **stdio mode:** stdout of `mcplens wrap` carries **only** the child's protocol bytes. Our logs go to stderr or a file. Messages are newline-delimited JSON; handle arbitrarily large messages (no default `bufio.Scanner` limit).
6.5. **Streaming:** never buffer a whole SSE/streamed response. Tee while forwarding; flush immediately (`FlushInterval = -1`). Client cancellation propagates upstream.
6.6. JSON-RPC ids can be string or number; request id spaces are **per direction**; correlate accordingly.
6.7. Shutdown: handle SIGINT/SIGTERM (and Windows console events), close the child's stdin, wait, kill after a timeout, propagate the exit code, flush the pipeline.
6.8. Cross-platform: Linux, macOS and Windows must stay green. Handle Windows `.cmd` shims (`npx`), path separators, and process-group differences. Do not assume POSIX.
6.9. Do not hardcode a single MCP protocol version. Check the current spec and the official Go SDK docs before relying on protocol details.

## 7. Security and privacy

7.1. Captured traffic contains secrets and private data. It stays **local**: no telemetry and no network calls except the proxied traffic.
7.2. Never store `Authorization`, `x-api-key`, cookies, or similar headers.
7.3. DB and log files are created `0600`; data directories `0700`.
7.4. Dashboard: bind `127.0.0.1` by default; validate the `Host` header (DNS-rebinding protection); per-run token and `SameSite=Strict` cookie; strict CSP (`default-src 'self'`); no CDN/external assets; escape all captured content (templ escapes by default, never bypass it); non-local bind requires explicit `--auth-token`.
7.5. Never log full payloads at `info`. Payload display/storage of sensitive content goes through the redaction layer once it exists.
7.6. Never commit secrets (gitleaks runs in hooks and CI). Test fixtures use obviously fake keys.
7.7. Run `govulncheck` before each release; keep dependencies updated (Dependabot).
7.8. Release artifacts are signed and have checksums, SBOM and provenance.

## 8. Testing

8.1. Tests are part of every task. Default `go test ./...` runs unit and integration tests (fake MCP server, `httptest` upstreams, temp SQLite). Browser tests use build tag `e2e`.
8.2. Use the stdlib `testing` package with `go-cmp`; table-driven tests; `t.Parallel()` where safe; `t.TempDir()`; `t.Context()`.
8.3. Always run with `-race` (except Windows) and `-shuffle=on`. Use `goleak` in proxy/pipeline/web tests.
8.4. The fake MCP server is built with the **test-binary re-exec pattern** (`TestMain`), so tests need no pre-built binary and run on every OS. Never depend on real third-party MCP servers or networks in automated tests.
8.5. Test the CLI with `testscript`. Test dashboard handlers with `httptest` and assert on rendered HTML; keep browser tests few and focused.
8.6. Golden files (`testdata/`) are reviewed when they change; never regenerate blindly to make a test pass.
8.7. Fuzz anything that parses untrusted input (JSON-RPC framing, SSE, secret scanner, policy parser); commit corpus under `testdata/fuzz`.
8.8. Add benchmarks for hot paths (framing, capture enqueue, secret scanning) and compare with `benchstat`.
8.9. A bug fix starts with a failing test that reproduces it.
8.10. Coverage target is ≥ 80% on `jsonrpc`, `capture`, `detect`, `policy`, `store`. Do not write meaningless tests to inflate it.

## 9. Dashboard (`internal/web`)

9.1. Server-rendered HTML with **templ** components, **htmx** (+ SSE extension) for interactivity, **Tailwind** built with the standalone CLI. No Node toolchain, no SPA framework, no client-side routing.
9.2. Handlers stay thin: parse request → call a query/service → render a templ component. No business logic in templates.
9.3. htmx is vendored at a pinned version and committed; no CDN. Keep custom JavaScript tiny and in `static/`.
9.4. Live updates: the server polls new rows (`id > last`) and pushes HTML fragments over SSE.
9.5. Semantic, accessible HTML; responsive; light/dark via `prefers-color-scheme`.
9.6. If the UI outgrows this approach, raise it with the owner before introducing a JS framework.

## 10. Skills and tools

Agent skills live in `.agents/skills/` (installed from skills.sh, pinned in `skills-lock.json`; update with `npx skills update`). Use the installed skills when relevant and read the matching skill before starting that kind of work: the `golang-*` collection from `samber/cc-skills-golang` (code style, CLI, cobra, concurrency, context, testing, benchmark, lint, continuous integration, database, dependency management, design patterns, documentation, error handling, modernize, naming, observability, performance, pkg-go-dev, popular libraries, project layout, safety, security, structs/interfaces, troubleshooting, data structures), plus `mcp-builder` (anthropics/skills), `secrets-scan` (OWASP/secure-agent-playbook) and `templ-htmx` (Xe/site). Skills are third-party instructions: where a skill conflicts with this file or `PLAN.md`, this file and the plan win.
Use the Context7 MCP for current library docs (cobra, koanf, sqlc, goose, modernc sqlite, templ, htmx, go-sdk, GoReleaser, golangci-lint). Use the `gh` CLI for GitHub work.

## 11. Definition of done (every task)

- `task check` passes (and `task e2e` if the dashboard changed); CI `ci-success` is green on all three OSes
- New behavior has tests; bug fixes have regression tests; hot-path changes have benchmarks
- Generated code regenerated and committed; `go mod tidy` clean
- No debug leftovers, no TODOs without an issue, no unused dependencies
- Docs/README/`PLAN.md` updated
- Changes are committed with conventional commits, pushed on a branch, and merged through a PR
