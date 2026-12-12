# Security policy

mcplens captures AI traffic, which routinely contains secrets and private
data. Its security model:

- Captured traffic stays **local**. No telemetry, and no network calls except
  the proxied traffic itself.
- `Authorization`, `x-api-key`, cookies and similar headers are never stored.
- Database and log files are created `0600`; data directories `0700`.
- The dashboard binds `127.0.0.1` by default, validates the `Host` header
  (DNS-rebinding protection), uses a per-run token with a `SameSite=Strict`
  cookie and a strict CSP, and serves no external assets. Binding to a
  non-local address requires an explicit `--auth-token`.
- Release artifacts are signed and published with checksums, an SBOM and
  provenance attestation (from the first release, MVP 3).

## Reporting a vulnerability

Please report vulnerabilities privately via GitHub Security Advisories on this
repository ("Report a vulnerability" under the Security tab) instead of
opening a public issue. Include reproduction steps and the mcplens version
(`mcplens version`).
