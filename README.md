# mcplens

A local-first, single-binary **MCP gateway and AI traffic inspector** written in Go.

AI agents call dozens of MCP servers and LLM APIs, and nobody can see what is
really being sent — prompts, tool arguments, leaked secrets, token cost.
`mcplens` is a proxy you put in front of them: it records everything, shows it
in a local dashboard, warns about leaks, and can enforce rules.

Captured traffic contains secrets and private data, so it **stays local**:
no telemetry, and no network calls except the proxied traffic itself.

> Status: **MVP 0 (Foundation)** — repo, CLI skeleton, config, quality gates
> and CI. The stdio wrapper arrives in MVP 1; see [PLAN.md](PLAN.md) for the
> full roadmap.

## Planned usage

```bash
mcplens init                      # find Claude Desktop/Cursor/VS Code configs, offer to wrap servers
mcplens wrap -- npx some-mcp-server
mcplens ui                        # open the local dashboard (http://127.0.0.1:7777)
mcplens logs --follow             # terminal tail
mcplens stats --since 24h         # cost, calls, slowest tools, findings
mcplens policy check policy.yaml  # validate rules
```

Three ways to put it in the path of traffic: a **stdio wrapper** for local MCP
servers, an **HTTP reverse proxy** for remote MCP servers, and an **LLM API
proxy** via base-URL override. No TLS interception.

## Install (development)

Requires Go 1.26 or newer (the latest two Go releases are supported).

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
