# Configuration validation

Validation runs on every load and on every reload. It returns *all* problems at
once (`errors.Join`), because fixing a configuration one error per restart is a
bad use of an outage.

The rules fall into two groups: things that cannot work, and things that would
work while quietly removing a protection. Both are rejected.

## Listener and server

- `listen` and `admin_listen` must be set and must differ.
- `shutdown_grace_seconds`, `read_header_timeout_seconds` and
  `idle_timeout_seconds` must be positive. A zero grace period would drop every
  in-flight request on a deploy.
- `max_header_bytes` must be within `[4096, 1048576]`: below 4 KiB legitimate
  headers start failing, above 1 MiB the slowloris guard stops mattering.
- Every `trusted_proxies` entry must parse as an IP or CIDR. A typo here is
  security-relevant, so it fails the load instead of disabling trust silently.
