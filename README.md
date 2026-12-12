# mcplens

A local-first, single-binary **MCP gateway and AI traffic inspector** written in Go.

AI agents call dozens of MCP servers and LLM APIs, and nobody can see what is
really being sent — prompts, tool arguments, leaked secrets, token cost.
`mcplens` is a proxy you put in front of them: it records everything, shows it
in a local dashboard, warns about leaks, and can enforce rules.

Captured traffic contains secrets and private data, so it **stays local**:
no telemetry, and no network calls except the proxied traffic itself.

> Status: **MVP 3 (dashboard and first release)** — `mcplens wrap` records
> stdio MCP traffic into a shared local SQLite history; `mcplens ui` opens
> the live dashboard, and `logs`, `sessions`, `show`, `stats` and `purge`
> query it from the terminal. See
> [PLAN.md](PLAN.md) for the full roadmap. Versions follow the MVP number:
> MVP n is `v0.n.0`, the final MVP 8 is `v1.0.0`.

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

## Planned usage

```bash
mcplens init                      # find Claude Desktop/Cursor/VS Code configs, offer to wrap servers
mcplens proxy --upstream https://mcp.example.com/mcp   # remote MCP servers
mcplens llm                       # LLM API proxy via base-URL override
mcplens policy check policy.yaml  # validate rules
```

Three ways to put it in the path of traffic: a **stdio wrapper** for local MCP
servers, an **HTTP reverse proxy** for remote MCP servers, and an **LLM API
proxy** via base-URL override. No TLS interception.

## Install

Download a binary for your OS from the
[GitHub Releases](https://github.com/0x-70da/mcplens/releases) page
(checksums, SBOMs and a cosign signature of the checksum file are attached),
or build from source with Go 1.26 or newer:

```bash
go install github.com/0x-70da/mcplens/cmd/mcplens@latest
mcplens version
```

Release binaries, Homebrew/Scoop, Docker and an npm shim arrive with later
MVPs (see PLAN.md).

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
