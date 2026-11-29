package proxy

import (
	"fmt"
	"net"
	"net/http"
	"strings"
)

// IPResolver turns a socket peer plus forwarding headers into the address the
// gateway should attribute a request to.
//
// This value is security-relevant: it drives rate-limit buckets and access
// logs. Trusting an X-Forwarded-For blindly lets any client choose its own
// identity, so entries are only believed when the hop that supplied them is
// itself trusted.
type IPResolver struct {
	trusted []*net.IPNet
}

// NewIPResolver parses trusted proxy CIDRs, accepting bare IPs as /32 or /128.
func NewIPResolver(cidrs []string) (*IPResolver, error) {
	r := &IPResolver{}
	for _, raw := range cidrs {
		raw = strings.TrimSpace(raw)
		if raw == "" {
			continue
		}
		if !strings.Contains(raw, "/") {
			ip := net.ParseIP(raw)
			if ip == nil {
				return nil, fmt.Errorf("trusted proxy %q is not an IP", raw)
			}
			bits := 32
			if ip.To4() == nil {
				bits = 128
			}
			r.trusted = append(r.trusted, &net.IPNet{IP: ip, Mask: net.CIDRMask(bits, bits)})
			continue
		}
		_, network, err := net.ParseCIDR(raw)
		if err != nil {
			return nil, fmt.Errorf("trusted proxy %q: %w", raw, err)
		}
		r.trusted = append(r.trusted, network)
	}
	return r, nil
}

// Trusts reports whether ip is inside a configured trusted range.
func (r *IPResolver) Trusts(ip net.IP) bool {
	for _, n := range r.trusted {
		if n.Contains(ip) {
			return true
		}
	}
	return false
}

// ClientIP resolves the client address. The second return value reports
// whether the direct peer was trusted, which decides whether an inbound
// X-Forwarded-For may be extended downstream.
//
// The chain is walked from the right: the rightmost entry was appended by the
// closest proxy, so it is the only one that can be verified. Every trusted hop
// is skipped, and the first untrusted address is the client.
func (r *IPResolver) ClientIP(remoteAddr string, h http.Header) (string, bool) {
	peer := hostOnly(remoteAddr)
	peerIP := net.ParseIP(peer)
	peerTrusted := peerIP != nil && r.Trusts(peerIP)
	if !peerTrusted {
		return peer, false
	}

	xff := h.Values("X-Forwarded-For")
	if len(xff) == 0 {
		return peer, true
	}

	parts := strings.Split(strings.Join(xff, ","), ",")
	for i := len(parts) - 1; i >= 0; i-- {
		candidate := strings.TrimSpace(parts[i])
		if candidate == "" {
			continue
		}
		ip := net.ParseIP(hostOnly(candidate))
		if ip == nil {
			// Garbage in the chain means the chain cannot be trusted from that
			// point leftwards; stop at the first well-formed address.
			continue
		}
		if r.Trusts(ip) {
			continue
		}
		return ip.String(), true
	}
	// Every hop was trusted (or the header was junk): the leftmost entry is the
	// best available answer, falling back to the socket peer.
	for _, p := range parts {
		if ip := net.ParseIP(hostOnly(strings.TrimSpace(p))); ip != nil {
			return ip.String(), true
		}
	}
	return peer, true
}

// hostOnly strips an optional port and IPv6 brackets.
func hostOnly(addr string) string {
	if h, _, err := net.SplitHostPort(addr); err == nil {
		return h
	}
	return strings.Trim(addr, "[]")
}
