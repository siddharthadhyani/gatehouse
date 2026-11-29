package proxy

import (
	"bytes"
	"io"
	"net/http"
)

// bodySnapshot holds a request body in a form that can be replayed.
//
// Small bodies are buffered so a retry can resend them. Large bodies are
// streamed exactly once: buffering an upload to make a retry possible would
// trade a rare 502 for a guaranteed memory problem.
type bodySnapshot struct {
	buf        []byte
	stream     io.ReadCloser
	size       int64
	replayable bool
}

func snapshotBody(r *http.Request) bodySnapshot {
	if r.Body == nil || r.Body == http.NoBody {
		return bodySnapshot{size: 0, replayable: true}
	}
	// Known-oversized body: keep streaming, forbid retries.
	if r.ContentLength > maxReplayBody {
		return bodySnapshot{stream: r.Body, size: r.ContentLength, replayable: false}
	}

	buf, err := io.ReadAll(io.LimitReader(r.Body, maxReplayBody+1))
	if err != nil {
		// Partial read: the stream cannot be replayed, but the bytes already
		// consumed must still reach the upstream once.
		return bodySnapshot{
			stream: struct {
				io.Reader
				io.Closer
			}{io.MultiReader(bytes.NewReader(buf), r.Body), r.Body},
			size:       r.ContentLength,
			replayable: false,
		}
	}
	if int64(len(buf)) > maxReplayBody {
		// Crossed the cap while reading: put the consumed bytes back in front
		// of the remainder so this attempt still sees the full body.
		return bodySnapshot{
			stream: struct {
				io.Reader
				io.Closer
			}{io.MultiReader(bytes.NewReader(buf), r.Body), r.Body},
			size:       r.ContentLength,
			replayable: false,
		}
	}
	_ = r.Body.Close()
	return bodySnapshot{buf: buf, size: int64(len(buf)), replayable: true}
}

// apply installs the body on an outgoing attempt.
func (b *bodySnapshot) apply(req *http.Request) {
	if b == nil {
		return
	}
	switch {
	case b.buf != nil || b.size == 0 && b.stream == nil:
		if b.buf == nil && b.size == 0 {
			req.Body = http.NoBody
			req.GetBody = func() (io.ReadCloser, error) { return http.NoBody, nil }
			req.ContentLength = 0
			return
		}
		req.Body = io.NopCloser(bytes.NewReader(b.buf))
		req.GetBody = func() (io.ReadCloser, error) {
			return io.NopCloser(bytes.NewReader(b.buf)), nil
		}
		req.ContentLength = int64(len(b.buf))
	case b.stream != nil:
		req.Body = b.stream
		req.GetBody = nil
		req.ContentLength = b.size
	}
}

func (b *bodySnapshot) close() {
	if b != nil && b.stream != nil {
		_ = b.stream.Close()
	}
}
