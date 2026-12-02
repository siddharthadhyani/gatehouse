# Body replay boundaries

A retry needs the request body a second time. The gateway makes that possible
for small bodies and refuses it for large ones.

```go
const maxReplayBody int64 = 256 << 10 // 256 KiB
```

The snapshot is taken once, before the attempt loop, so every attempt sees the
same bytes and a retry never re-reads the client connection.

## Three cases

| Inbound body | Snapshot | Retryable |
| --- | --- | --- |
| None / `http.NoBody` | Empty, `replayable: true` | Yes |
| Known length ≤ 256 KiB | Fully buffered | Yes |
| Known length > 256 KiB | Streamed, not read | No |
| Unknown length, ends ≤ 256 KiB | Fully buffered | Yes |
| Unknown length, crosses 256 KiB | Prefix + remainder rewrapped | No |
| Read error part-way | Prefix + remainder rewrapped | No |

`Content-Length` is a hint, not a guarantee. A chunked request can be arbitrarily
large, so the reader is capped at `maxReplayBody+1` bytes. Crossing the cap is
how the code learns the body is too large without buffering all of it.

## The partial-read path

If `io.ReadAll` fails after consuming some bytes, those bytes are already gone
from the client connection. Dropping them would send a truncated body upstream.
The snapshot instead wraps a `MultiReader` of the consumed prefix and the
remaining stream:

```go
io.MultiReader(bytes.NewReader(buf), r.Body)
```

The same wrapper is used when the cap is crossed mid-read. The body is then
streamed exactly once and marked not replayable, so the retry policy refuses a
second attempt for a reason that can be reported (`body_not_replayable`) rather
than silently sending half a payload.

## Installing the body

`bodySnapshot.apply` sets `Body`, `GetBody`, and `ContentLength` for each
attempt:

- Buffered: a fresh `bytes.Reader` per attempt, plus a `GetBody` that produces
  another one. `ContentLength` is the buffer length, so a chunked inbound
  request becomes a fixed-length upstream request.
- Streamed: the single reader, `GetBody` nil, original `ContentLength`
  preserved (`-1` for chunked).
- Empty: `http.NoBody` with `GetBody` returning `http.NoBody`.

`GetBody` matters beyond retries: the transport uses it for redirects and for
`Expect: 100-continue` replay. Setting it correctly for buffered bodies is free;
leaving it set for a streamed body would invite a second read of a consumed
reader.

## Why 256 KiB

The cap trades a rare failure against a routine one:

- Buffering 256 KiB per in-flight request is bounded and predictable. At 1000
  concurrent uploads that is 256 MB, which is a lot but survivable with a
  documented limit.
- Buffering without a cap turns a single large upload into an OOM, and an
  attacker can send many.
- Streaming everything would make every retry impossible, including the common
  small `PUT`.

The number is a constant, not configuration. Making it configurable invites
setting it to 1 GiB and rediscovering the OOM.

## Consequences

- A `POST` with an `Idempotency-Key` and a 300 KiB body gets exactly one
  attempt. The gateway cannot honour the retry contract it advertises for that
  request.
- A client that sends `Transfer-Encoding: chunked` without a length gets retry
  protection only if it finishes within the cap.
- The body is closed after the snapshot is taken; `close` on a streamed
  snapshot closes the client connection's reader.

Tests `TestLargeBodyIsNotBufferedForReplay` and
`TestIdempotencyKeyAllowsPostReplayWithBody` cover the two sides of the
boundary.

## The alternative that was rejected

Spooling large bodies to disk would allow retries without unbounded memory. It
also adds a filesystem dependency, a cleanup path for abandoned uploads, and a
new failure mode (disk full) to a process that currently has none. For a
gateway whose retries are already opt-in by idempotency, the complexity is not
justified.
