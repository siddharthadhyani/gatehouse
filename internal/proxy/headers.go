package proxy

import (
	"net/http"
	"net/textproto"
	"strings"
)

// hopHeaders are connection-scoped and must never be forwarded. Forwarding
// Transfer-Encoding or Connection corrupts the stream between two independent
// connections; this list is from RFC 7230 section 6.1 plus the WebSocket
// upgrade headers Go adds.
var hopHeaders = []string{
	"Connection",
	"Proxy-Connection",
	"Keep-Alive",
	"Proxy-Authenticate",
	"Proxy-Authorization",
	"Te",
	"Trailer",
	"Transfer-Encoding",
	"Upgrade",
}

// stripHopByHop removes connection-scoped headers, including any header the
// client nominated in its own Connection header. Without the second part a
// client can smuggle a header it "owns" into the upstream request and confuse
// downstream caches.
func stripHopByHop(h http.Header) {
	for _, field := range h.Values("Connection") {
		for _, name := range strings.Split(field, ",") {
			if name = textproto.TrimString(name); name != "" {
				h.Del(name)
			}
		}
	}
	for _, name := range hopHeaders {
		h.Del(name)
	}
}

// setForwarded adds the headers that let the upstream see the original client.
//
// trustedPeer decides whether an inbound X-Forwarded-For may be extended.
// Appending to a chain supplied by an untrusted client would let that client
// forge an arbitrary origin address, so it is replaced instead. The value in
// clientIP has already been resolved against the trusted-proxy list.
func setForwarded(out, in http.Header, clientIP, proto, host string, trustedPeer bool) {
	if clientIP != "" {
		if prior := in.Get("X-Forwarded-For"); prior != "" && trustedPeer {
			out.Set("X-Forwarded-For", prior+", "+clientIP)
		} else {
			out.Set("X-Forwarded-For", clientIP)
		}
		// X-Real-IP is not standard but is what nginx and many apps read.
		out.Set("X-Real-IP", clientIP)
	}
	if proto != "" {
		out.Set("X-Forwarded-Proto", proto)
	}
	if host != "" {
		out.Set("X-Forwarded-Host", host)
	}
}

// outgoingRequest builds the upstream request for one attempt. It copies rather
// than mutates the inbound request so a retry starts from a clean slate.
func outgoingRequest(in *http.Request, u *Upstream, clientIP string, trustedPeer bool) *http.Request {
	out := in.Clone(in.Context())
	out.RequestURI = ""
	out.URL.Scheme = u.URL.Scheme
	out.URL.Host = u.URL.Host
	out.Host = u.URL.Host
	// Preserve the inbound path under any base path configured on the backend,
	// e.g. backend http://host/api + request /users -> /api/users.
	if base := u.basePath(); base != "" {
		out.URL.Path = base + in.URL.Path
		out.URL.RawPath = ""
	}
	out.Header = in.Header.Clone()
	stripHopByHop(out.Header)

	scheme := "http"
	if in.TLS != nil {
		scheme = "https"
	}
	setForwarded(out.Header, in.Header, clientIP, scheme, in.Host, trustedPeer)
	return out
}
