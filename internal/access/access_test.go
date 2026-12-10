package access

import (
	"net/netip"
	"testing"
)

func mustParse(t *testing.T, entries ...string) Networks {
	t.Helper()
	n, err := ParseNetworks(entries)
	if err != nil {
		t.Fatalf("ParseNetworks(%v): %v", entries, err)
	}
	return n
}

func TestParseNetworks(t *testing.T) {
	cases := []struct {
		in      []string
		want    []string
		wantErr bool
	}{
		{in: nil, want: []string{}},
		{in: []string{" ", ""}, want: []string{}},
		{in: []string{"192.168.1.0/24"}, want: []string{"192.168.1.0/24"}},
		{in: []string{"192.168.1.77/24"}, want: []string{"192.168.1.0/24"}}, // masked
		{in: []string{"10.0.0.5"}, want: []string{"10.0.0.5/32"}},
		{in: []string{"::1"}, want: []string{"::1/128"}},
		{in: []string{"::ffff:10.1.2.3"}, want: []string{"10.1.2.3/32"}},
		{in: []string{"::ffff:10.0.0.0/104"}, want: []string{"10.0.0.0/8"}},
		{in: []string{"2001:db8::/32"}, want: []string{"2001:db8::/32"}},
		{in: []string{"not-an-ip"}, wantErr: true},
		{in: []string{"10.0.0.0/33"}, wantErr: true},
		{in: []string{"10.0.0.0/8; rm -rf"}, wantErr: true},
	}
	for _, c := range cases {
		got, err := ParseNetworks(c.in)
		if c.wantErr {
			if err == nil {
				t.Errorf("ParseNetworks(%v) = %v, want error", c.in, got)
			}
			continue
		}
		if err != nil {
			t.Errorf("ParseNetworks(%v): %v", c.in, err)
			continue
		}
		s := got.Strings()
		if len(s) != len(c.want) {
			t.Errorf("ParseNetworks(%v) = %v, want %v", c.in, s, c.want)
			continue
		}
		for i := range s {
			if s[i] != c.want[i] {
				t.Errorf("ParseNetworks(%v) = %v, want %v", c.in, s, c.want)
			}
		}
	}
}

func TestParseNetworksLimit(t *testing.T) {
	entries := make([]string, MaxNetworks+1)
	for i := range entries {
		entries[i] = "10.0.0.1"
	}
	if _, err := ParseNetworks(entries); err == nil {
		t.Fatal("expected an error above MaxNetworks")
	}
	if _, err := ParseNetworks(entries[:MaxNetworks]); err != nil {
		t.Fatalf("MaxNetworks entries must be accepted: %v", err)
	}
}

func TestNetworksContains(t *testing.T) {
	n := mustParse(t, "192.168.1.0/24", "2001:db8::/32")
	cases := map[string]bool{
		"192.168.1.10":        true,
		"::ffff:192.168.1.10": true,
		"192.168.2.10":        false,
		"2001:db8::1":         true,
		"2001:db9::1":         false,
	}
	for ip, want := range cases {
		if got := n.Contains(netip.MustParseAddr(ip)); got != want {
			t.Errorf("Contains(%s) = %v, want %v", ip, got, want)
		}
	}
	if n.Contains(netip.Addr{}) {
		t.Error("an invalid address must never match")
	}
	if (Networks{}).Contains(netip.MustParseAddr("10.0.0.1")) {
		t.Error("an empty list must match nothing")
	}
}

func TestClientIP(t *testing.T) {
	trusted := DefaultTrustedProxies
	cases := []struct {
		name, remote, xff string
		want              string
		forwarded         bool
	}{
		{"no header", "203.0.113.7:5555", "", "203.0.113.7", false},
		{"public peer cannot spoof", "203.0.113.7:5555", "192.168.1.10", "203.0.113.7", false},
		{"trusted proxy, public client", "172.18.0.2:4000", "198.51.100.9", "198.51.100.9", true},
		{"spoofed left-most hop is ignored", "172.18.0.2:4000", "1.2.3.4, 198.51.100.9", "198.51.100.9", true},
		{"chain of trusted proxies", "127.0.0.1:1", "198.51.100.9, 10.0.0.2", "198.51.100.9", true},
		{"LAN client behind LAN proxy", "172.18.0.2:4000", "192.168.1.50", "192.168.1.50", true},
		{"malformed hop stops the walk", "172.18.0.2:4000", "198.51.100.9, garbage", "172.18.0.2", false},
		{"ipv4-mapped peer", "[::ffff:203.0.113.7]:80", "", "203.0.113.7", false},
		{"ipv6 peer", "[2001:db8::5]:80", "1.2.3.4", "2001:db8::5", false},
	}
	for _, c := range cases {
		ip, fwd, ok := ClientIP(c.remote, c.xff, trusted)
		if !ok || ip.String() != c.want || fwd != c.forwarded {
			t.Errorf("%s: ClientIP = %v forwarded=%v ok=%v, want %s forwarded=%v", c.name, ip, fwd, ok, c.want, c.forwarded)
		}
	}
	if _, _, ok := ClientIP("not-an-addr", "", trusted); ok {
		t.Error("an unparseable remote address must report ok=false")
	}
	// An explicit list replaces the default: a private peer outside it is not trusted.
	only := mustParse(t, "10.9.9.9")
	if ip, _, _ := ClientIP("172.18.0.2:4000", "198.51.100.9", only); ip.String() != "172.18.0.2" {
		t.Errorf("untrusted private peer: got %s, want the peer itself", ip)
	}
}

func TestPolicyAuthorize(t *testing.T) {
	lan := netip.MustParseAddr("192.168.1.20")
	wan := netip.MustParseAddr("203.0.113.7")
	trusted := mustParse(t, "192.168.1.0/24")

	cases := []struct {
		name    string
		p       Policy
		class   Class
		granted Level
		ip      netip.Addr
		want    Decision
	}{
		// Default install: nothing changes.
		{"default: player route open", Policy{}, ClassPlayer, LevelNone, wan, Allow},
		{"default: admin route open without auth", Policy{}, ClassAdmin, LevelNone, wan, Allow},
		{"auth: admin route needs admin", Policy{AuthConfigured: true}, ClassAdmin, LevelNone, wan, Unauthorized},
		{"auth: player key is not admin", Policy{AuthConfigured: true}, ClassAdmin, LevelPlayer, wan, Unauthorized},
		{"auth: admin ok", Policy{AuthConfigured: true}, ClassAdmin, LevelAdmin, wan, Allow},
		{"auth: player route still open", Policy{AuthConfigured: true}, ClassPlayer, LevelNone, wan, Allow},
		// Strict mode.
		{"strict: player route needs key", Policy{Strict: true, AuthConfigured: true}, ClassPlayer, LevelNone, wan, Unauthorized},
		{"strict: player key ok", Policy{Strict: true, AuthConfigured: true}, ClassPlayer, LevelPlayer, wan, Allow},
		{"strict: admin ok on player route", Policy{Strict: true, AuthConfigured: true}, ClassPlayer, LevelAdmin, wan, Allow},
		{"strict: trusted network ok", Policy{Strict: true, AuthConfigured: true, TrustedNetworks: trusted}, ClassPlayer, LevelNone, lan, Allow},
		{"strict: trusted network is not admin", Policy{Strict: true, AuthConfigured: true, TrustedNetworks: trusted}, ClassAdmin, LevelNone, lan, Unauthorized},
		{"strict: public stays open", Policy{Strict: true, AuthConfigured: true}, ClassPublic, LevelNone, wan, Allow},
		{"unknown class fails closed", Policy{}, Class(99), LevelAdmin, wan, Unauthorized},
	}
	for _, c := range cases {
		if got := c.p.Authorize(c.class, c.granted, c.ip); got != c.want {
			t.Errorf("%s: got %v, want %v", c.name, got, c.want)
		}
	}
}

func TestPolicyNetworkAllowed(t *testing.T) {
	p := Policy{AllowedNetworks: mustParse(t, "10.8.0.0/24")}
	cases := map[string]bool{
		"10.8.0.4":    true,
		"10.9.0.4":    false,
		"127.0.0.1":   true, // health check
		"::1":         true,
		"203.0.113.7": false,
	}
	for ip, want := range cases {
		if got := p.NetworkAllowed(netip.MustParseAddr(ip)); got != want {
			t.Errorf("NetworkAllowed(%s) = %v, want %v", ip, got, want)
		}
	}
	if !(Policy{}).NetworkAllowed(netip.MustParseAddr("203.0.113.7")) {
		t.Error("an empty allow-list must allow everyone")
	}
}

func TestClientIPHopWithPort(t *testing.T) {
	ip, fwd, _ := ClientIP("172.18.0.2:1", "198.51.100.9:5678", DefaultTrustedProxies)
	if ip.String() != "198.51.100.9" || !fwd {
		t.Errorf("hop with a port: got %s forwarded=%v", ip, fwd)
	}
	ip, _, _ = ClientIP("172.18.0.2:1", "[2001:db8::9]:443", DefaultTrustedProxies)
	if ip.String() != "2001:db8::9" {
		t.Errorf("bracketed IPv6 hop: got %s", ip)
	}
}
