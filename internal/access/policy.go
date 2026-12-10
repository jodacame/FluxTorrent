package access

import "net/netip"

// Level is the access a request's credential grants.
type Level int

const (
	LevelNone   Level = iota // no or unknown credential
	LevelPlayer              // player key: stream and add only
	LevelAdmin               // session, API token or UI password: everything
)

// Class is the access a route requires.
type Class int

const (
	ClassPublic Class = iota // login flow, health, version probe, UI bundle
	ClassPlayer              // streaming and player-compat routes
	ClassAdmin               // management API and destructive compat actions
)

// Decision is the outcome of an authorization check.
type Decision int

const (
	Allow        Decision = iota
	Unauthorized          // 401: the route needs a (better) credential
	Forbidden             // 403: the client network is not allowed at all
)

// Policy is a snapshot of the access settings for one request.
type Policy struct {
	// Strict gates player routes; off keeps the historical open behaviour.
	Strict bool
	// AuthConfigured is true when an admin credential (UI password or API
	// token) exists. Without one, admin routes stay open, as they always were.
	AuthConfigured bool
	// TrustedNetworks grant player level without a credential (strict mode).
	TrustedNetworks Networks
	// AllowedNetworks, when non-empty, refuses every other client IP.
	AllowedNetworks Networks
}

// NetworkAllowed applies the allow-list. Loopback is always allowed so the
// container health check and local tooling keep working whatever the list says.
func (p Policy) NetworkAllowed(ip netip.Addr) bool {
	if len(p.AllowedNetworks) == 0 {
		return true
	}
	ip = normalize(ip)
	return ip.IsLoopback() || p.AllowedNetworks.Contains(ip)
}

// Authorize decides whether a request of the given class, carrying a credential
// of the given level, from client ip may proceed. It does not apply the
// allow-list: call NetworkAllowed first so a refused network gets a 403 before
// any credential is even looked at.
func (p Policy) Authorize(class Class, granted Level, ip netip.Addr) Decision {
	switch class {
	case ClassPublic:
		return Allow
	case ClassAdmin:
		if !p.AuthConfigured || granted >= LevelAdmin {
			return Allow
		}
		return Unauthorized
	case ClassPlayer:
		if !p.Strict || granted >= LevelPlayer || p.TrustedNetworks.Contains(ip) {
			return Allow
		}
		return Unauthorized
	}
	return Unauthorized // unknown class: fail closed
}
