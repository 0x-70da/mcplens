# mcplens

A local-first, single-binary **MCP gateway and AI traffic inspector** written in Go.

AI agents call dozens of MCP servers and LLM APIs, and nobody can see what is
really being sent — prompts, tool arguments, leaked secrets, token cost.
`mcplens` is a proxy you put in front of them: it records everything, shows it
in a local dashboard, warns about leaks, and can enforce rules.

Captured traffic contains secrets and private data, so it **stays local**:
no telemetry, and no network calls except the proxied traffic itself.

> Status: **v1.2.0**. `mcplens up` wires your MCP clients temporarily, runs the
> dashboard, MCP gateway and LLM proxy in one process, and
> `wrap`/`proxy`/`llm` record traffic into a shared local SQLite
> history with token/cost reporting, secret/PII findings and policy enforcement. See
> [PLAN.md](PLAN.md) for the full roadmap. Versions follow the MVP number:
> MVP n is `v0.n.0`, the final MVP 8 is `v1.0.0`.

## Quickstart

```bash
mcplens up            # temporary by default: wires OpenCode/Claude/Codex/
                      # Copilot configs, serves dashboard 7777 + MCP gateway
                      # 7778 + LLM proxy 7779, restores configs on Ctrl+C
mcplens setup all     # permanent alternative: wire configs once (shows
                      # changes, asks, keeps backups), then mcplens up --permanent
mcplens autostart     # run mcplens up --permanent automatically at login
```

Local servers are wrapped automatically; remote servers point at
`http://127.0.0.1:7778/mcp/<name>` and mcplens remembers the real upstream.
API keys stay in the client; mcplens never reads or stores them. For
T3 Code, `mcplens setup t3` prints the entries to add once in
Settings -> Tools -> MCP gateway (shared by all T3 providers/agents).
Individual clients: `mcplens setup opencode|claude|claude-desktop|cursor|vscode|codex|copilot|antigravity|t3`.

In permanent mode remote servers reach mcplens at 127.0.0.1:7778, so
`mcplens up --permanent` (or autostart) must be running or those servers
will fail to connect. `mcplens setup all --undo` restores the original
configs exactly; `--dry-run` previews without writing. OAuth remote
servers (e.g. GitHub) are skipped by setup, since their auth discovery
breaks via a gateway URL. Captured traffic stays in the dashboard
history after either mode ends.

## Tokens and cost

`mcplens stats` and the dashboard **Cost** page price every LLM
request that passed through mcplens (per model/day/session), show
tool-definition overhead per MCP server (~tokens added to every
request) and the largest tool results. Pricing is **built into the
binary** (dated Anthropic + OpenAI snapshot) — no file needed.
Optionally drop your own `pricing.yaml` in the config dir to override
rates or add models; unknown models show tokens with unknown cost.
Set `budget_monthly_usd` in config for a budget bar.

## Secret and PII detection

Captured payloads are scanned locally for cloud/API keys, private
keys, JWTs, connection strings, emails, phone numbers and cards.
Findings appear on the dashboard **Findings** page with masked
previews (raw values are never stored in findings). Set
`detect_mode` in config: `log-only` (default), `redact-in-logs`
(stored payloads masked), or `block` (blocks tool calls with high-severity secrets).

## Policies and tool pinning

Optional `policy.yaml` in the config dir (no file = allow everything):

```yaml
version: 1
finding_action: block-high   # allow | redact | block-high
tool_pinning: alert          # alert | block | off
servers:
  filesystem:
    deny: [write_file]
    require_approval: [delete_file]   # needs wrap --approve-sensitive
    arg_deny:
      read_file: ['/etc/']
    rate_limit_per_min: 60
  "*":
    deny: [exec]
```

Blocked `tools/call`s get a proper JSON-RPC error and are recorded.
`mcplens policy check` validates the file; `mcplens policy test`
dry-runs it against recorded calls. Each server's `tools/list` is
hashed: a changed tool definition (or injection-looking description)
raises a Findings alert. `detect_mode: block` now really blocks tool
calls containing high-severity secrets.

## Usage: wrap a stdio MCP server

Point your MCP client at `mcplens wrap` instead of the server directly.
For example, in a Claude Desktop / Cursor style config:

```json
{
  "mcpServers": {
    "filesystem": {
      "command": "mcplens",
      "args": ["wrap", "--name", "filesystem", "--",
               "npx", "-y", "@modelcontextprotocol/server-filesystem", "/data"]
    }
  }
}
```

`wrap` forwards newline-delimited JSON-RPC byte-faithfully (stdout carries
only protocol bytes; logs go to stderr) and records every message —
direction, kind, method, RPC id, latency, size and raw payload — to the
shared SQLite history at `<data-dir>/mcplens.db` (WAL, `0600`; `--out file`
writes JSONL instead). Capture
is asynchronous through a bounded pipeline: storage failures or a full
pipeline drop log events, never stall traffic. `--shutdown-timeout`
(default `5s`) bounds how long wrap waits for the server to exit after
stdin closes before killing its process group; the server's exit code is
propagated.

## Inspect the history

```bash
mcplens logs [--follow] [--server name] [--method tools/call] [--since 24h] [--json]
mcplens sessions                  # wrapped runs with event counts
mcplens show <event-id>           # one event with its full payload
mcplens stats --since 24h         # calls per method, error rate, p50/p95 latency
mcplens purge --older-than 30d    # delete old events (asks, or --yes)
```

Set `retention_days` in the config (or `MCPLENS_RETENTION_DAYS`) to purge
old events automatically on wrap startup; `0` (default) keeps everything.

## Dashboard

```bash
mcplens ui                        # http://127.0.0.1:7777, opens your browser
mcplens ui --port 8080 --no-open  # custom port, print the tokenized URL only
```

Live timeline (SSE), session and event detail, filters and search, stats.
Localhost-only by default with a per-run token cookie, Host validation and
strict CSP; a non-loopback `--addr` requires an explicit `--auth-token`.

## Remote MCP and LLM APIs

```bash
mcplens proxy --upstream https://mcp.example.com/mcp   # one remote MCP server on 7778
mcplens llm                       # LLM API proxy on 7779 via base-URL override
```

Point a client at the LLM proxy with `ANTHROPIC_BASE_URL=http://127.0.0.1:7779`
or `OPENAI_BASE_URL=http://127.0.0.1:7779/v1`. Auth headers are forwarded
upstream and never stored. Model, usage and stop reason are recorded.


Three ways to put it in the path of traffic: a **stdio wrapper** for local MCP
servers, an **HTTP reverse proxy** for remote MCP servers, and an **LLM API
proxy** via base-URL override. No TLS interception.

## Install

Linux/macOS:

```bash
curl -fsSL https://raw.githubusercontent.com/0x-70da/mcplens/main/install.sh | sh
```

Windows PowerShell:

```powershell
irm https://raw.githubusercontent.com/0x-70da/mcplens/main/install.ps1 | iex
```

Both verify the release checksum before installing. Or download a
binary from [GitHub Releases](https://github.com/0x-70da/mcplens/releases)
(checksums, SBOMs, cosign signature attached), or build from source
with Go 1.26+:

```bash
go install github.com/0x-70da/mcplens/cmd/mcplens@latest
mcplens version
```

Then: `mcplens up` (temporary, restores configs on Ctrl+C) or
`mcplens init` + `mcplens autostart` (permanent). Supported clients:
OpenCode, Claude Code, Claude Desktop, Cursor, VS Code, Codex, Antigravity,
Copilot, and T3 Code (via `mcplens setup t3`).

Docs: [security model](docs/security.md) · [FAQ](docs/faq.md) ·
[PLAN.md](PLAN.md)

## Configuration

Precedence: defaults < config file < `MCPLENS_*` environment < flags.

Config file: `<config dir>/config.yaml` (override with `--config` or
`MCPLENS_CONFIG`):

```yaml
log:
  level: info    # debug | info | warn | error
  format: text   # text | json
data_dir: /path/to/data
```

Environment overrides: `MCPLENS_LOG_LEVEL`, `MCPLENS_LOG_FORMAT`,
`MCPLENS_DATA_DIR`, `MCPLENS_CONFIG_DIR`, `MCPLENS_CACHE_DIR`.
Flags: `--config`, `--log-level`, `--log-format`, `--data-dir`.
Logs always go to stderr, never stdout.

## Development

All commands go through the Taskfile; no global tool installs are required
(tools are pinned in `go.mod` or by version in `Taskfile.yml`):

```bash
go tool task check   # fmt, mod, generate, lint, vet, build, test, vuln
go tool task test
go tool task hooks:install
```

If you have [go-task](https://taskfile.dev) installed, `task check` works too.

Read [AGENTS.md](AGENTS.md) before contributing with an AI agent, and
[CONTRIBUTING.md](CONTRIBUTING.md) for the human version. Agent skills live in
`.agents/skills/` (installed from skills.sh; see `skills-lock.json`).

## License

[MIT](LICENSE)
