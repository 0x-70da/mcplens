# FAQ

**Do I give mcplens my API keys?** No. Keys stay in your agent/client,
are forwarded upstream, and are never stored.

**What happens if I forget to run `mcplens up`?** In temporary mode
(default) nothing stays rewritten, so clients work normally, just
unrecorded. In permanent mode remote servers fail to connect until
`up --permanent` runs or you `mcplens setup all --undo`. Local wrapped
servers always work.

**Why are OAuth servers (GitHub, Notion, ...) skipped by setup?**
Their auth discovery is tied to the server URL; rewriting it to
localhost breaks login. They keep working, just unrecorded.

**Does mcplens change my traffic?** No, unless a policy blocks a tool
call or `detect_mode: block` stops a secret. Forwarding is
byte-faithful otherwise.

**Where is data stored?** SQLite in the OS data dir
(`mcplens.db`), config in the OS config dir (`remotes.json`,
optional `policy.yaml`, `pricing.yaml`, `config.yaml`).

**How do I uninstall?** `mcplens setup all --undo`,
`mcplens autostart --remove`, delete the binary and the data/config
dirs.
