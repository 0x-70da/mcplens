# mcplens — Project Documentation

**Author:** Mahmoud AbdElnasser
**GitHub:** https://github.com/0x-70da/mcplens
**Version:** v1.2.1 · **License:** MIT · **Language:** Go

---

## 1. Overview

mcplens is a local-first, single-binary MCP gateway and AI traffic inspector.
AI agents call MCP servers and LLM APIs in the background, and users cannot see
what is actually sent: prompts, tool arguments, leaked secrets, or token cost.
mcplens sits in the middle as a proxy: it records the traffic, shows it in a
local dashboard, warns about secret/PII leaks, reports token cost, and can
enforce guard policies — without slowing the traffic down. Captured traffic
stays on the user's machine: no telemetry, and no network calls except the
proxied traffic itself.

## 2. Background: MCP

The Model Context Protocol (MCP) is a standard protocol between an AI
agent/client (OpenCode, Claude Code, Cursor, Codex, Copilot, Antigravity, …)
and tool servers. Messages are JSON-RPC 2.0: a request carries an `id`, a
`method` (e.g. `initialize`, `tools/list`, `tools/call`) and `params`; the
response carries the same `id` with a `result` or `error`; notifications have
no `id`. Local servers speak over stdio pipes; remote servers speak HTTP with
JSON or Server-Sent Events (SSE) responses.

## 3. How It Works

mcplens covers three traffic paths, all recording into one local SQLite history:

- **Local MCP servers (stdio wrap).** The client launches
  `mcplens wrap -- <original command>` instead of the server directly.
  mcplens starts the real server as a child process and pumps bytes in both
  directions through pipes, recording a copy of every message. Its own stdout
  is reserved for protocol bytes; logs go to stderr.
- **Remote MCP servers (HTTP gateway).** Client configs point at
  `http://127.0.0.1:7778/mcp/<name>`. mcplens records each request and forwards
  it to the real upstream, preserving path, headers (`Mcp-Session-Id`,
  `Mcp-Protocol-Version`) and streaming SSE responses through unchanged.
- **Model traffic (LLM proxy).** Client base URLs point at
  `http://127.0.0.1:7779`. Requests are routed by path to Anthropic
  (`/v1/messages`), OpenAI-compatible (`/v1/chat/completions`, `/v1/responses`),
  OpenCode Zen (`/zen/`) or OpenRouter (`/openrouter/`). Responses are teed:
  streamed to the client immediately while a copy is recorded, and model name,
  token usage and stop reason are extracted. Authorization headers are
  forwarded, never stored. mcplens does not break TLS or perform MITM; the
  client talks HTTP to it locally by configuration.

**Golden rule:** recording never stalls traffic. Capture is asynchronous over a
bounded channel; if the channel is full, the copy is dropped (and counted)
rather than delaying the message.

## 4. Quickstart

```bash
mcplens up            # temporary: wires clients, serves dashboard :7777,
                      # MCP gateway :7778, LLM proxy :7779,
                      # restores configs on Ctrl+C
mcplens setup all     # permanent alternative (shows changes, asks, backups)
mcplens autostart     # run at login
```

`up`/`setup`/`init` wire supported clients (OpenCode, Claude Code, Claude
Desktop, Cursor, VS Code, Codex, Copilot, Antigravity, plus T3 guidance) and
route model providers through the LLM proxy by default, including OpenCode Zen
and OpenRouter, Claude Code settings and Codex providers. Custom base URLs are
never overridden, API keys are never read or stored, and
`--exclude-llm` / `--exclude-wrap` / `--exclude-remote` opt out per layer.
`setup all --undo` restores original configs exactly; `--dry-run` previews.
OAuth remote servers are skipped, since their auth discovery breaks via a
gateway URL. Clients whose model traffic is vendor-locked (Copilot, Cursor,
Antigravity) are MCP-covered; their built-in tools become visible through model
traffic where routing is possible, because tool results enter the next prompt.

## 5. Commands

| Command | Purpose |
|---|---|
| `up` | Everything, temporary by default (`--permanent` serves only) |
| `init` / `setup [client\|all\|t3]` | Wire client configs permanently |
| `ui` | Local dashboard (127.0.0.1:7777, token-protected) |
| `logs` / `sessions` / `show` | Inspect recorded events and sessions |
| `stats` | Token/cost totals by day, model, session |
| `purge` | Delete by session, server, or all |
| `policy check` / `policy test` | Validate and dry-run guard rules |
| `wrap` / `proxy` / `llm` | The building blocks `up` combines |
| `autostart` | Run at login (Task Scheduler / LaunchAgent / systemd) |
| `completion` / `version` | Shell completions / version |

## 6. Dashboard

Session-based (a session is one MCP server run): Timeline with server/method/
session dropdown filters and live updates, Sessions with repeated failed
attempts grouped, Cost (spend per model/day/session plus tool-definition
overhead per server), and Findings with masked previews. Built with
`html/template` + htmx + hand-written CSS; loopback-only and token-protected.

## 7. Cost Tracking

Every model request through mcplens is priced from a pricing table embedded in
the binary (dated Anthropic + OpenAI snapshot; optional user override).
Unknown models show tokens with unknown cost — never guessed. The Cost page
also shows tool-definition overhead: the tokens each connected server adds to
every request even when unused (measured ~57k tokens/request on a real setup),
and the largest tool results.

## 8. Secret/PII Detection and Policies

Captured payloads are scanned locally (regex + entropy with a hint prefilter)
for cloud/API keys, private keys, JWTs, connection strings, emails, phone
numbers and payment cards. Base64 resource blobs and UTF-16LE Windows files are
decoded before scanning, since filesystem servers return files encoded.
Findings store masked previews only. Modes: `log-only` (default),
`redact-in-logs`, `block`.

Optional `policy.yaml` (no file = allow everything) supports per-server
allow/deny lists, approval-required tools, argument deny regexes, rate limits,
finding actions, and tool pinning (SHA-256 of tool definitions; changes raise
findings). Blocked calls never reach the server; the client receives a
JSON-RPC error (`-32001`) and the decision is recorded. Enforcement currently
covers wrapped stdio servers; the remote gateway records and scans.

## 9. Architecture

A Go module is the project; packages are folders with one job each, all under
`internal/`:

| Package | Responsibility |
|---|---|
| `cmd/mcplens` | Entry point |
| `internal/cli` | Commands and flags (Cobra) |
| `internal/config` | Config: file + env + flags (koanf) |
| `internal/jsonrpc` | JSON-RPC message model |
| `internal/proxy/stdio` | Local server wrap (pipes) |
| `internal/proxy/httpmcp`, `httpx` | Remote gateway, streaming forward |
| `internal/proxy/llm` | Model proxy and provider routing |
| `internal/capture` | Async pipeline, request/response correlation, latency |
| `internal/store` | SQLite (goose migrations, sqlc queries) |
| `internal/detect` | Secret/PII scanning |
| `internal/policy` | Guard rules and tool pinning |
| `internal/cost` | Token pricing and overhead |
| `internal/setup` | Client config rewriting, backups, undo |
| `internal/web` | Dashboard (templates + htmx) |

Libraries are few on purpose: Cobra (CLI), koanf (config), modernc.org/sqlite
(pure-Go SQLite, no CGO — one static binary for Windows/macOS/Linux), goose +
sqlc (migrations and type-safe SQL), ULID (sortable session ids), htmx (live
dashboard without a JS framework), yaml (policy/pricing). The rest is the Go
standard library (`net/http`, `os/exec`, `io`).

Request flow: client → proxy (forward immediately) → capture channel →
correlator (pair by JSON-RPC `id`, latency) → detection + cost → SQLite →
dashboard/CLI.

## 10. Privacy and Security

Loopback-only listeners (7777/7778/7779), token-protected dashboard, no
telemetry, API keys stay in the client and are never stored, findings are
masked, and captured data can be purged by session/server/all. Releases ship
signed assets with checksums and SBOMs, plus checksum-verified installers
(curl and PowerShell).

## 11. Testing and Releases

Unit tests per package, a detection corpus with fuzz tests, and CI on
Windows/macOS/Linux; merges require a green `ci-success`. Versions follow the
MVP scheme (MVP n = v0.n.0, MVP 8 = v1.0.0), then v1.1.0 (session-based UX),
v1.2.0 (LLM routing by default, Antigravity) and v1.2.1 (coverage fixes:
base64/UTF-16 detection, Zen/OpenRouter/Claude/Codex routing).

## 12. Known Limitations and Roadmap

Policy enforcement on the remote gateway, an aggregating gateway entry for T3,
a terminal UI (Bubble Tea), and additional distribution channels
(Homebrew/Scoop/Docker/npm) are planned post-1.2. Model traffic of
vendor-locked clients cannot be routed; their MCP traffic is fully covered.

---

*mcplens is open source under the MIT license. Source, releases and issues:
https://github.com/0x-70da/mcplens — Mahmoud AbdElnasser.*
