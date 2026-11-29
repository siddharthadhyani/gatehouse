package proxy

import (
	"net/http/httptest"
	"testing"
)

func TestUntrustedPeerCannotSpoofItsAddress(t *testing.T) {
	r, err := NewIPResolver([]string{"10.0.0.0/8"})
	if err != nil {
		t.Fatalf("NewIPResolver: %v", err)
	}

	req := httptest.NewRequest("GET", "http://gateway.local/", nil)
	req.Header.Set("X-Forwarded-For", "1.2.3.4")

	ip, trusted := r.ClientIP("198.51.100.20:5555", req.Header)
	if ip != "198.51.100.20" {
		t.Fatalf("ip = %q, want the socket peer 198.51.100.20", ip)
	}
	if trusted {
		t.Fatal("peer outside the trusted range must not be marked trusted")
	}
}

func TestTrustedChainIsWalkedFromTheRight(t *testing.T) {
	r, err := NewIPResolver([]string{"10.0.0.0/8", "192.168.0.0/16"})
	if err != nil {
		t.Fatalf("NewIPResolver: %v", err)
	}

	req := httptest.NewRequest("GET", "http://gateway.local/", nil)
	// Client 203.0.113.5 -> edge 192.168.1.9 -> this gateway peer 10.0.0.2.
	req.Header.Set("X-Forwarded-For", "203.0.113.5, 192.168.1.9")

	ip, trusted := r.ClientIP("10.0.0.2:1234", req.Header)
	if ip != "203.0.113.5" {
		t.Fatalf("ip = %q, want 203.0.113.5", ip)
	}
	if !trusted {
		t.Fatal("peer inside the trusted range must be marked trusted")
	}
}

func TestSpoofedLeftEntryIsIgnoredWhenRightHopIsUntrusted(t *testing.T) {
	r, err := NewIPResolver([]string{"10.0.0.0/8"})
	if err != nil {
		t.Fatalf("NewIPResolver: %v", err)
	}

	req := httptest.NewRequest("GET", "http://gateway.local/", nil)
	// The client prepended 1.1.1.1 itself; the real client is 203.0.113.5.
	req.Header.Set("X-Forwarded-For", "1.1.1.1, 203.0.113.5")

	ip, _ := r.ClientIP("10.0.0.2:1234", req.Header)
	if ip != "203.0.113.5" {
		t.Fatalf("ip = %q, want the rightmost untrusted entry 203.0.113.5", ip)
	}
}

func TestEveryHopTrustedFallsBackToLeftmost(t *testing.T) {
	r, err := NewIPResolver([]string{"10.0.0.0/8"})
	if err != nil {
		t.Fatalf("NewIPResolver: %v", err)
	}

	req := httptest.NewRequest("GET", "http://gateway.local/", nil)
	req.Header.Set("X-Forwarded-For", "10.9.9.9, 10.8.8.8")

	ip, _ := r.ClientIP("10.0.0.2:1234", req.Header)
	if ip != "10.9.9.9" {
		t.Fatalf("ip = %q, want leftmost trusted 10.9.9.9", ip)
	}
}

func TestIPv6PeerWithoutPort(t *testing.T) {
	r, err := NewIPResolver(nil)
	if err != nil {
		t.Fatalf("NewIPResolver: %v", err)
	}
	ip, _ := r.ClientIP("2001:db8::1", nil)
	if ip != "2001:db8::1" {
		t.Fatalf("ip = %q, want 2001:db8::1", ip)
	}
}

func TestBareIPBecomesHostRoute(t *testing.T) {
	r, err := NewIPResolver([]string{"127.0.0.1"})
	if err != nil {
		t.Fatalf("NewIPResolver: %v", err)
	}
	req := httptest.NewRequest("GET", "http://gateway.local/", nil)
	req.Header.Set("X-Forwarded-For", "203.0.113.5")
	ip, trusted := r.ClientIP("127.0.0.1:9999", req.Header)
	if !trusted || ip != "203.0.113.5" {
		t.Fatalf("ip=%q trusted=%v, want 203.0.113.5/true", ip, trusted)
	}
}
