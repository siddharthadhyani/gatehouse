# Response writing rules

`Proxy.forward` is the only function that writes an upstream response, and it
follows a fixed order:

```go
copyHeader(w.Header(), resp.Header)
stripHopByHop(w.Header())
w.Header().Set("Via", "1.1 gatehouse")
w.WriteHeader(resp.StatusCode)
io.CopyBuffer(flushWriter{w}, resp.Body, buf)
```

Each step exists because skipping it breaks something specific.

## Copy, then strip

Headers are copied before being stripped because `stripHopByHop` needs to read
the upstream's `Connection` header to learn which additional fields it
nominated. Stripping first would leave the nominated fields in place.

Hop-by-hop headers are removed on the response as well as the request. A
`Transfer-Encoding: chunked` from the upstream describes the upstream
connection, not the client connection; Go's server chooses its own framing.

`Trailer` is stripped along with the other hop-by-hop fields, so upstream
trailers are not forwarded. Nobody has asked for them, and forwarding a
`Trailer` header without the matching trailer values is worse than dropping
both.

## `Via` is replaced, not appended

The gateway sets `Via: 1.1 gatehouse`, overwriting any `Via` the upstream
returned. RFC 7230 allows either appending or replacing; replacing keeps the
header bounded and keeps this proxy's identity unambiguous. The cost is that an
upstream's own proxy chain is not visible downstream. If that becomes useful,
the change is to append rather than set, and to cap the number of hops.

## Bodyless responses

`204 No Content`, `304 Not Modified`, and any response to a `HEAD` request skip
the body copy and close the upstream body immediately. Writing a body in those
cases is a protocol violation, and Go's server may log it; more importantly,
copying would consume upstream bandwidth for bytes the client will discard.

The status and headers are still forwarded, which is what makes `HEAD` useful as
a metadata probe.

## Streaming

`flushWriter` calls `Flush` after every successful write. Without it, a
server-sent-events stream or a slow chunked response would sit in the server's
buffer until the handler returned, turning a live stream into a batch delivered
at the end.

`statusRecorder` in the access-log middleware implements `Unwrap()`, which lets
`http.NewResponseController` find the real writer's `Flusher`. A wrapper without
`Unwrap` compiles and works for buffered responses but silently disables
flushing — the exact bug that is invisible until someone tries to stream.

## Errors after the status line

Once `WriteHeader` has been called, the gateway cannot change the status. If
`io.CopyBuffer` fails mid-body — client disconnect, upstream reset — the event
is logged at `warn` with the backend name, request ID, and error, and the handler
returns. The access log records the status that was sent and the number of bytes
that actually reached the client.

This is also why transport errors are handled before forwarding: there is no
recovery path after headers are on the wire.

## Content length and compression

`Content-Length` is copied as-is and the body is streamed unchanged. The gateway
does not recompress, decompress, or buffer to recompute length. The client's
`Accept-Encoding` is forwarded, so content coding is negotiated end to end; Go's
transport only decompresses automatically when it added the header itself, which
does not happen here.

## Buffers

Response copies borrow a 32 KiB slice from a `sync.Pool`. The slice is returned
in a `defer` after the copy. It is never retained by the writer, and it is never
resized: a larger response is copied in multiple passes rather than allocating a
buffer sized by the upstream.

## What the access log records

| Field | Meaning |
| --- | --- |
| `status` | The code passed to `WriteHeader`, defaulting to `200` |
| `bytes` | Bytes written by the handler, excluding headers |
| `duration_ms` | Time from the start of the chain to handler return |

A stream that is still running when the client disconnects is logged with the
bytes delivered so far. A `200` with a small byte count on a stream is a
disconnect, not an empty response.
