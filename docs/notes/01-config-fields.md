# Configuration field reference

The gateway reads one JSON document. There are no includes, no environment
substitution and no hidden defaults sprinkled through the code: every value that
changes behaviour is reviewable in a single diff, and an omitted key falls back
to `config.Defaults()` instead of becoming a zero value that disables a
protection.

This note is the field-by-field companion to `config/gatehouse.json`. The
numbers are explained where they matter; the operational consequences live in
the runbook.

## Top level

| Key | Type | Default | Meaning |
| --- | --- | --- | --- |
| `listen` | string | `":8080"` | Public listener that clients connect to. |
| `admin_listen` | string | `"127.0.0.1:9090"` | Private listener for probes, `/status`, `/metrics` and `/reload`. |

The two addresses must differ. A shared address would publish the operator
surface, and validation refuses the configuration rather than warning about it.

## `server`

Transport limits. None of them may be zero; the validator treats `<= 0` as a
mistake, not as "use the default".

| Key | Type | Default | Meaning |
| --- | --- | --- | --- |
| `shutdown_grace_seconds` | int | `15` | How long in-flight requests may finish after `SIGTERM`. |
| `read_header_timeout_seconds` | int | `10` | Slowloris guard: header read deadline. |
| `idle_timeout_seconds` | int | `60` | Keep-alive connection idle lifetime. |
| `max_header_bytes` | int | `1048576` | Request header size cap, within `[4096, 1048576]`. |
| `trusted_proxies` | []string | `[]` | CIDRs (or bare IPs) whose forwarding headers are believed. |
