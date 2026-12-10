// Package access holds the pure access-control rules: network lists, client IP
// resolution behind reverse proxies and the per-request authorization decision.
// It knows nothing about HTTP routing or storage, so every rule is unit-testable
// (contract: docs/contracts/api/access-control.md).
package access

import (
	"fmt"
	"net/netip"
	"strings"
)

// MaxNetworks caps every configured network list so a pasted blob cannot turn
// each request's membership check into a long scan.
const MaxNetworks = 64

// Networks is an immutable list of IP prefixes. The zero value matches nothing.
type Networks []netip.Prefix

// ParseNetworks parses CIDR entries ("10.0.0.0/8", "2001:db8::/32") or bare
// addresses ("192.168.1.5", "::1", taken as a single host). Blank entries are
// skipped. It fails on the first invalid entry, naming it, or when the list is
// longer than MaxNetworks.
func ParseNetworks(entries []string) (Networks, error) {
	out := make(Networks, 0, len(entries))
	for _, raw := range entries {
		e := strings.TrimSpace(raw)
		if e == "" {
			continue
		}
		p, err := parseEntry(e)
		if err != nil {
			return nil, fmt.Errorf("invalid network %q: use an address or CIDR, e.g. 192.168.1.0/24", e)
		}
		out = append(out, p)
	}
	if len(out) > MaxNetworks {
		return nil, fmt.Errorf("too many networks: %d (max %d)", len(out), MaxNetworks)
	}
	return out, nil
}

func parseEntry(e string) (netip.Prefix, error) {
	if strings.Contains(e, "/") {
		p, err := netip.ParsePrefix(e)
		if err != nil {
			return netip.Prefix{}, err
		}
		if p.Addr().Is4In6() && p.Bits() >= 96 {
			p = netip.PrefixFrom(p.Addr().Unmap(), p.Bits()-96)
		}
		return p.Masked(), nil
	}
	a, err := netip.ParseAddr(e)
	if err != nil {
		return netip.Prefix{}, err
	}
	a = normalize(a)
	return netip.PrefixFrom(a, a.BitLen()), nil
}

// normalize drops the IPv6 zone and turns IPv4-mapped IPv6 into plain IPv4, so
// "::ffff:192.168.1.5" and "192.168.1.5" are the same client everywhere.
func normalize(ip netip.Addr) netip.Addr {
	return ip.Unmap().WithZone("")
}

// Contains reports whether ip is inside any prefix.
func (n Networks) Contains(ip netip.Addr) bool {
	if !ip.IsValid() {
		return false
	}
	ip = normalize(ip)
	for _, p := range n {
		if p.Contains(ip) {
			return true
		}
	}
	return false
}

// Strings renders the list in canonical text form.
func (n Networks) Strings() []string {
	out := make([]string, len(n))
	for i, p := range n {
		out[i] = p.String()
	}
	return out
}

// DefaultTrustedProxies are the peers whose X-Forwarded-For is honoured when the
// owner has not configured a list: loopback and private ranges, where a reverse
// proxy normally lives. This keeps every existing proxied install working as
// before, while a client reaching FluxTorrent straight from the internet has a
// public address and therefore can never spoof its IP.
var DefaultTrustedProxies = mustNetworks(
	"127.0.0.0/8", "::1/128", // loopback
	"10.0.0.0/8", "172.16.0.0/12", "192.168.0.0/16", // RFC 1918
	"fc00::/7", // IPv6 unique local
)

func mustNetworks(entries ...string) Networks {
	n, err := ParseNetworks(entries)
	if err != nil {
		panic(err)
	}
	return n
}
