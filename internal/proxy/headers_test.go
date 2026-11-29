package proxy

import (
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestStripHopByHopRemovesConnectionNominatedHeaders(t *testing.T) {
	req := httptest.NewRequest("GET", "http://gateway.local/x", nil)
	req.Header.Set("Connection", "keep-alive, X-Internal-Secret")
	req.Header.Set("X-Internal-Secret", "leak-me")
	req.Header.Set("Keep-Alive", "timeout=5")
	req.Header.Set("X-Keep-Me", "yes")

	out := outgoingRequest(req, mustUpstream(t, "http://127.0.0.1:9001", 1), "10.0.0.1", false)

	if got := out.Header.Get("X-Internal-Secret"); got != "" {
		t.Fatalf("header nominated in Connection was forwarded: %q", got)
	}
	if got := out.Header.Get("Keep-Alive"); got != "" {
		t.Fatalf("Keep-Alive was forwarded: %q", got)
	}
	if got := out.Header.Get("Connection"); got != "" {
		t.Fatalf("Connection was forwarded: %q", got)
	}
	if got := out.Header.Get("X-Keep-Me"); got != "yes" {
		t.Fatalf("end-to-end header was dropped: %q", got)
	}
}

func TestForwardedChainIsExtendedOnlyForTrustedPeers(t *testing.T) {
	req := httptest.NewRequest("GET", "http://gateway.local/", nil)
	req.Header.Set("X-Forwarded-For", "203.0.113.9")

	up := mustUpstream(t, "http://127.0.0.1:9001", 1)

	trusted := outgoingRequest(req, up, "10.0.0.1", true)
	if got, want := trusted.Header.Get("X-Forwarded-For"), "203.0.113.9, 10.0.0.1"; got != want {
		t.Fatalf("trusted XFF = %q, want %q", got, want)
	}

	untrusted := outgoingRequest(req, up, "198.51.100.7", false)
	if got, want := untrusted.Header.Get("X-Forwarded-For"), "198.51.100.7"; got != want {
		t.Fatalf("untrusted XFF = %q, want %q (forged chain must be replaced)", got, want)
	}
	if got := untrusted.Header.Get("X-Real-IP"); got != "198.51.100.7" {
		t.Fatalf("X-Real-IP = %q", got)
	}
}

func TestOutgoingRequestKeepsPathAndAppliesBasePath(t *testing.T) {
	req := httptest.NewRequest("GET", "http://gateway.local/users/42?tab=settings", nil)

	plain := outgoingRequest(req, mustUpstream(t, "http://127.0.0.1:9001", 1), "10.0.0.1", false)
	if got, want := plain.URL.String(), "http://127.0.0.1:9001/users/42?tab=settings"; got != want {
		t.Fatalf("url = %q, want %q", got, want)
	}

	withBase := outgoingRequest(req, mustUpstream(t, "http://127.0.0.1:9001/api/v2/", 1), "10.0.0.1", false)
	if got, want := withBase.URL.String(), "http://127.0.0.1:9001/api/v2/users/42?tab=settings"; got != want {
		t.Fatalf("url with base path = %q, want %q", got, want)
	}
}

func TestOutgoingRequestDoesNotMutateInbound(t *testing.T) {
	req := httptest.NewRequest("GET", "http://gateway.local/original", nil)
	req.Header.Set("Keep-Alive", "timeout=5")

	_ = outgoingRequest(req, mustUpstream(t, "http://127.0.0.1:9001/api", 1), "10.0.0.1", true)

	if got, want := req.URL.Path, "/original"; got != want {
		t.Fatalf("inbound path mutated to %q", got)
	}
	if got := req.Header.Get("Keep-Alive"); got != "timeout=5" {
		t.Fatalf("inbound headers mutated: %q", got)
	}
}

func TestForwardedProtoReflectsInboundTLS(t *testing.T) {
	req := httptest.NewRequest("GET", "http://gateway.local/", nil)
	out := outgoingRequest(req, mustUpstream(t, "http://127.0.0.1:9001", 1), "10.0.0.1", false)
	if got, want := out.Header.Get("X-Forwarded-Proto"), "http"; got != want {
		t.Fatalf("proto = %q, want %q", got, want)
	}
	if got, want := out.Header.Get("X-Forwarded-Host"), "gateway.local"; got != want {
		t.Fatalf("host = %q, want %q", got, want)
	}
}

// mustUpstream builds an upstream that never touches the network; header tests
// only inspect the request that would have been sent.
func mustUpstream(t *testing.T, rawURL string, weight int) *Upstream {
	t.Helper()
	u, err := NewUpstream("test", rawURL, weight, failingTransport{})
	if err != nil {
		t.Fatalf("NewUpstream(%q): %v", rawURL, err)
	}
	return u
}

type failingTransport struct{}

func (failingTransport) RoundTrip(*http.Request) (*http.Response, error) {
	return nil, errors.New("test transport: no network")
}
