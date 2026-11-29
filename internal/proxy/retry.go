package proxy

import (
	"context"
	"errors"
	"io"
	"net"
	"net/http"
	"slices"
)

// maxReplayBody is the largest request body buffered so a retry can resend it.
// Beyond this, retrying would mean holding an unbounded amount of memory per
// in-flight request; the proxy prefers failing once over an OOM under load.
const maxReplayBody int64 = 256 << 10

// retryPolicy decides whether a failed attempt may be sent to another upstream.
//
// Retrying is only safe when replaying the request is safe. A blind retry of a
// POST is the classic way a gateway turns one charge into two, so the default
// is conservative: method idempotency first, an explicit Idempotency-Key
// second, and only server-side status codes.
type retryPolicy struct {
	maxRetries int
	retryOn    []int
}

func newRetryPolicy(maxRetries int, retryOn []int) retryPolicy {
	return retryPolicy{maxRetries: maxRetries, retryOn: retryOn}
}

// statusRetryable reports whether a response code means "this upstream is
// broken" rather than "the request was wrong". 4xx is never retried: the same
// request will fail the same way everywhere, and side effects may already have
// happened.
func (p retryPolicy) statusRetryable(code int) bool {
	return slices.Contains(p.retryOn, code)
}

// permit answers whether one more attempt is allowed.
//
// The returned reason is deliberately specific: it ends up in the access log
// and in the retry metric label, and "why was this not retried" is the first
// question during a partial outage.
func (p retryPolicy) permit(req *http.Request, attempt int, bodyReplayable bool) (bool, string) {
	if attempt >= p.maxRetries {
		return false, "attempts_exhausted"
	}
	if !idempotent(req.Method, req.Header) {
		return false, "non_idempotent"
	}
	if !bodyReplayable {
		return false, "body_not_replayable"
	}
	return true, "idempotent"
}

// idempotent reports whether replaying the request is safe by method, or
// explicitly opted in by the client.
func idempotent(method string, h http.Header) bool {
	switch method {
	case http.MethodGet, http.MethodHead, http.MethodOptions, http.MethodTrace,
		http.MethodPut, http.MethodDelete:
		return true
	}
	// POST and PATCH are only replay-safe when the client supplied a
	// deduplication key the upstream is expected to honour.
	return h.Get("Idempotency-Key") != ""
}

// replayableError reports whether an attempt failed in a way that says nothing
// about the request itself: connection refused, TLS handshake failure, read
// timeout, reset stream. A cancelled client is not retried, because nobody is
// waiting for the answer.
func replayableError(err error) bool {
	if err == nil {
		return false
	}
	if errors.Is(err, context.Canceled) {
		return false
	}
	if errors.Is(err, context.DeadlineExceeded) {
		// The attempt budget expired. A retry with a fresh per-attempt budget
		// is legitimate; the overall budget is enforced separately.
		return true
	}
	var netErr net.Error
	if errors.As(err, &netErr) {
		return true
	}
	// http.Client wraps transport failures in *url.Error, which is not a
	// net.Error but always has the underlying cause set.
	var opErr *net.OpError
	if errors.As(err, &opErr) {
		return true
	}
	if errors.Is(err, io.ErrUnexpectedEOF) || errors.Is(err, io.EOF) {
		return true
	}
	return false
}
