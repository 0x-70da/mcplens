# Contributing

Thanks for helping build mcplens. The roadmap and architecture live in
[PLAN.md](PLAN.md); work proceeds one MVP at a time.

## Setup

- Go 1.26 or newer (latest two releases supported). No other global installs
  are required: tools are pinned in `go.mod` (`tool` directives) or by version
  in `Taskfile.yml`.
- Install the git hooks once: `go tool task hooks:install`

## Workflow

1. Branch from `main` (`mvp-N-...`, `feat/...`, `fix/...`). Never commit
   directly to `main`.
2. Write tests with your change; a bug fix starts with a failing test.
3. Run the full gate before pushing:

   ```bash
   go tool task check
   ```

   (plus `go tool task e2e` when the dashboard changes).
4. Use conventional commits (`feat:`, `fix:`, `test:`, `docs:`, `chore:`,
   `ci:`) — the changelog is generated from them.
5. Open a PR. CI (`ci-success`) must be green on Linux, macOS and Windows
   before merging.

## Rules worth knowing

- The forwarding path is sacred: capture/detection/storage never block
  traffic, and forwarded bytes are never modified unless a policy says so.
- Generated code (templ, sqlc, Tailwind CSS) is committed; never hand-edit
  it — run `go tool task generate`.
- No CGO. Dependencies must be maintained, permissively licensed and pure Go,
  with a one-line justification in the PR.
- Never commit secrets. Test fixtures use obviously fake keys.
- AI agents: read [AGENTS.md](AGENTS.md) first; skills are in `.agents/skills/`.
