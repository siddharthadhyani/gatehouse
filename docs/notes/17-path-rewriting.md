# Path rewriting

The gateway preserves the inbound request path and appends it to any base path
configured on the backend URL.

```text
backend url:    http://10.0.0.5:8080/api
request path:   /users/42
upstream path:  /api/users/42
```

`Upstream.basePath` trims a trailing slash from the backend URL's path, and
`outgoingRequest` concatenates it with `in.URL.Path`. `RawPath` is cleared so
the escaped form is recomputed from the final path; keeping a stale `RawPath`
would let an encoded segment describe a different path than the one actually
sent.

## What is preserved

| Part of the request | Behaviour |
| --- | --- |
| Path | Preserved, prefixed by the backend base path |
| Query string | Preserved exactly, including repeated keys and ordering |
| Method | Preserved |
| Headers | Cloned, then hop-by-hop fields stripped |
| `Host` header | Replaced with the upstream authority |
| Original host | Sent as `X-Forwarded-Host` |
| Scheme | Reflected in `X-Forwarded-Proto`; the upstream URL decides the actual scheme |

The query string is never parsed or re-encoded, so signatures computed over the
raw query remain valid. This is why the backend URL itself may not carry a query
string: config validation rejects it rather than trying to merge two queries in
an ambiguous order.

## What is not supported

- **Path rewriting rules.** There is no strip-prefix, rewrite-regex, or
  route-to-backend mapping. One process serves one backend pool.
- **Per-backend host headers.** The upstream authority always wins. A backend
  that needs a different virtual host must be addressed by that name in its URL.
- **Absolute-form requests.** The gateway is not a forward proxy; a request line
  containing a full URL is not rewritten into origin form.
- **`OPTIONS *`.** Asterisk-form requests have no meaningful base path to
  prefix. They are not a supported target for the proxy.

The first item is the largest gap between this and a general-purpose gateway,
and it is recorded in the README's limits section. Adding routing tables would
mean a per-route matcher in front of the balancer, with the same exclusion and
breaker semantics; it is not a small change.

## Why base paths instead of a rewrite option

A base path covers the common deployment where an upstream serves its API under
a prefix (`/api`, `/v1`) and the public route is the same shape. It is declared
in one place, visible in the backend URL, and requires no regex engine on the
hot path. A rewrite DSL would be more expressive and much easier to get subtly
wrong.

## Double slashes and empty paths

- The base path is trimmed, so `http://host/api/` and `http://host/api` produce
  the same upstream path.
- A backend URL with no path (`http://host`) leaves the inbound path untouched.
- An inbound path of `/` with a base path of `/api` produces `/api/`, not
  `/api`. That is the concatenation rule, and it is the correct one: the
  upstream sees the same trailing slash the client sent.

Tests `TestOutgoingRequestKeepsPathAndAppliesBasePath` and
`TestBareIPBecomesHostRoute` pin these cases.

## Interaction with redirects

The gateway does not follow redirects and does not rewrite `Location`. A
backend that redirects to an internal hostname will send that hostname to the
client, which is usually a backend configuration bug. Fixing it in the proxy
would mean parsing and rewriting arbitrary URLs, with no way to know the
externally correct scheme and host.
