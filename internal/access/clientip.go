package access

import (
	"net"
	"net/netip"
	"strings"
)

// ClientIP returns the real client address of a request.
//
// remoteAddr is the direct TCP peer (http.Request.RemoteAddr, "ip:port"). Only
// when that peer is a trusted proxy is X-Forwarded-For consulted, walking it
// right to left (each proxy appends the address it saw) and returning the first
// entry that is not itself a trusted proxy. Left-most entries are whatever the
// client claimed and are never trusted on their own.
//
// forwarded reports whether the address came from X-Forwarded-For. ok is false
// only when remoteAddr cannot be parsed (never the case for a real listener).
func ClientIP(remoteAddr, xff string, trusted Networks) (ip netip.Addr, forwarded, ok bool) {
	peer, ok := parseHostPort(remoteAddr)
	if !ok {
		return netip.Addr{}, false, false
	}
	if strings.TrimSpace(xff) == "" || !trusted.Contains(peer) {
		return peer, false, true
	}
	hops := strings.Split(xff, ",")
	for i := len(hops) - 1; i >= 0; i-- {
		// Some proxies send "ip:port" or "[v6]:port"; both parse here.
		hop, ok := parseHostPort(strings.TrimSpace(hops[i]))
		if !ok {
			// A malformed hop hides who is behind it: stop at the last address
			// we could verify instead of trusting anything further left.
			break
		}
		peer, forwarded = hop, true
		if !trusted.Contains(peer) {
			return peer, true, true
		}
	}
	// Every verified hop is a trusted proxy (e.g. a LAN client behind a LAN
	// proxy): the left-most verified address is the best answer.
	return peer, forwarded, true
}

func parseHostPort(addr string) (netip.Addr, bool) {
	host := addr
	if h, _, err := net.SplitHostPort(addr); err == nil {
		host = h
	}
	ip, err := netip.ParseAddr(host)
	if err != nil {
		return netip.Addr{}, false
	}
	return normalize(ip), true
}
