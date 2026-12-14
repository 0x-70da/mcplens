# Security model

- **Local only.** Dashboard, gateway and LLM proxy bind `127.0.0.1` by
  default. Non-loopback dashboard requires an explicit `--auth-token`.
- **No telemetry.** No network calls except the proxied traffic itself
  (and the install script / your own update checks).
- **Auth headers are forwarded, never stored.** `Authorization`,
  `x-api-key` and cookies pass through the proxies and are not written
  to the database. API keys stay in your clients; mcplens never asks
  for them.
- **Dashboard protection.** Per-run token (SameSite=Strict HttpOnly
  cookie), Host-header validation against DNS rebinding, strict CSP
  (`default-src 'self'`).
- **File permissions.** Data/config dirs `0700`, database and registry
  files `0600` where the OS supports it.
- **Findings never store raw secrets** — only masked previews.
  `detect_mode: redact-in-logs` masks stored payloads;
  `detect_mode: block` blocks tool calls containing high-severity
  secrets.
- **Captured traffic is sensitive.** The SQLite history contains
  prompts, tool arguments and results. Treat `mcplens.db` like a
  credential file; use `mcplens purge --older-than` and
  `retention_days` to limit it.
- **Releases** are signed with cosign (keyless, Sigstore) and ship
  checksums + SBOMs. Install scripts verify the checksum before
  installing.
- **Dependencies** are pure Go (no CGO), permissively licensed, and
  audited in CI (`govulncheck`, gitleaks).
