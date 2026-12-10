package api

// Per-request access control (contract: docs/contracts/api/access-control.md).
//
// Every request is resolved once, before routing: the real client IP (behind
// trusted proxies only), the network allow-list, the credential it carries and
// the class of the route it targets. The decision itself lives in the pure
// internal/access package; this file only translates HTTP into its inputs.

import (
	"context"
	"crypto/subtle"
	"net/http"
	"net/netip"
	"strconv"
	"strings"
	"time"

	"github.com/jodacame/fluxtorrent/internal/access"
	"github.com/jodacame/fluxtorrent/internal/config"
)

// keyPrefix carries the player key in the path, for clients that only accept a
// base URL (e.g. https://host/k/<key>) and build every route below it.
const keyPrefix = "/k/"

type accessCtxKey struct{}

// requestAccess is what the middleware learned about a request.
type requestAccess struct {
	ip    netip.Addr
	level access.Level
}

// withAccess applies the access-control contract to every request.
func (s *Server) withAccess(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		sec := s.store.Security()
		ip := s.resolveIP(r, sec)
		pol := s.policy(sec)

		if !pol.NetworkAllowed(ip) {
			writeErr(w, http.StatusForbidden, "access from this network is not allowed")
			return
		}

		level := access.LevelNone
		if key, rest, ok := splitKeyPrefix(r.URL.Path); ok {
			if !secretEqual(key, sec.PlayerKey) {
				writeErr(w, http.StatusUnauthorized, "authentication required")
				return
			}
			level = access.LevelPlayer
			r = withPath(r, rest)
		}

		class := classify(r)
		if class != access.ClassPublic {
			got, lockedFor := s.credentialLevel(r, ip, sec)
			if lockedFor > 0 {
				w.Header().Set("Retry-After", strconv.Itoa(int(lockedFor.Seconds())+1))
				writeErr(w, http.StatusTooManyRequests, "too many attempts, try again later")
				return
			}
			if got > level {
				level = got
			}
		}

		switch pol.Authorize(class, level, ip) {
		case access.Allow:
		case access.Forbidden:
			writeErr(w, http.StatusForbidden, "access from this network is not allowed")
			return
		default:
			if class == access.ClassPlayer {
				// Lets a player or a browser prompt for the key (TorrServer clients do).
				w.Header().Set("WWW-Authenticate", `Basic realm="FluxTorrent", charset="UTF-8"`)
			}
			writeErr(w, http.StatusUnauthorized, "authentication required")
			return
		}

		ctx := context.WithValue(r.Context(), accessCtxKey{}, requestAccess{ip: ip, level: level})
		next.ServeHTTP(w, r.WithContext(ctx))
	})
}

// requireAuth gates the admin-only actions that share a route with player
// actions (TorrServer rem/set, settings set): no player needs them, so they
// require an admin credential whenever authentication is configured.
func (s *Server) requireAuth(w http.ResponseWriter, r *http.Request) bool {
	ra := s.accessOf(r)
	if s.policy(s.store.Security()).Authorize(access.ClassAdmin, ra.level, ra.ip) == access.Allow {
		return true
	}
	writeErr(w, http.StatusUnauthorized, "authentication required")
	return false
}

// accessOf returns what withAccess resolved, or resolves it now for a handler
// invoked without the middleware (tests).
func (s *Server) accessOf(r *http.Request) requestAccess {
	if ra, ok := r.Context().Value(accessCtxKey{}).(requestAccess); ok {
		return ra
	}
	sec := s.store.Security()
	ip := s.resolveIP(r, sec)
	level, _ := s.credentialLevel(r, ip, sec)
	return requestAccess{ip: ip, level: level}
}

func (s *Server) policy(sec config.SecurityPolicy) access.Policy {
	return access.Policy{
		Strict:          sec.Strict,
		AuthConfigured:  s.authConfigured(),
		TrustedNetworks: sec.Trusted,
		AllowedNetworks: sec.Allowed,
	}
}

func (s *Server) resolveIP(r *http.Request, sec config.SecurityPolicy) netip.Addr {
	ip, _, _ := access.ClientIP(r.RemoteAddr, r.Header.Get("X-Forwarded-For"), sec.TrustedProxies)
	return ip
}

// clientIP is the real client address of r (see access.ClientIP).
func (s *Server) clientIP(r *http.Request) netip.Addr {
	return s.resolveIP(r, s.store.Security())
}

// clientAddr is the address shown in logs and in the UI's stream clients: the
// TCP peer with its port, or the forwarded client IP when a trusted proxy sent it.
func (s *Server) clientAddr(r *http.Request) string {
	ip, forwarded, ok := access.ClientIP(r.RemoteAddr, r.Header.Get("X-Forwarded-For"), s.store.Security().TrustedProxies)
	if ok && forwarded {
		return ip.String()
	}
	return r.RemoteAddr
}

// credentialLevel returns the level granted by the credential r carries. A
// non-zero lockedFor means this IP is locked out after too many failed password
// attempts and the request must be refused with 429.
func (s *Server) credentialLevel(r *http.Request, ip netip.Addr, sec config.SecurityPolicy) (level access.Level, lockedFor time.Duration) {
	if s.auth.validSession(r) {
		return access.LevelAdmin, 0
	}
	apiToken := s.store.Get().APIToken

	if user, pass, ok := r.BasicAuth(); ok {
		_ = user // any user name: TorrServer clients send one, only the secret counts
		key := ip.String()
		if locked, retry := s.auth.throttle(key); locked {
			return access.LevelNone, retry
		}
		switch {
		case secretEqual(pass, s.auth.password), secretEqual(pass, apiToken):
			return access.LevelAdmin, 0
		case secretEqual(pass, sec.PlayerKey):
			return access.LevelPlayer, 0
		}
		// Basic can carry the UI password: count failures like a login.
		s.auth.recordFail(key)
		return access.LevelNone, 0
	}

	if tok, ok := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer "); ok {
		switch {
		case secretEqual(tok, apiToken):
			return access.LevelAdmin, 0
		case secretEqual(tok, sec.PlayerKey):
			return access.LevelPlayer, 0
		}
	}

	// Query credentials end up in URLs and logs: player key only, never admin.
	if tok := r.URL.Query().Get("token"); tok != "" && secretEqual(tok, sec.PlayerKey) {
		return access.LevelPlayer, 0
	}
	return access.LevelNone, 0
}

// secretEqual compares in constant time; an empty secret never matches.
func secretEqual(got, want string) bool {
	if got == "" || want == "" {
		return false
	}
	return subtle.ConstantTimeCompare([]byte(got), []byte(want)) == 1
}

// classify maps a request to the access its route requires.
func classify(r *http.Request) access.Class {
	p := r.URL.Path
	switch p {
	case "/api/health", "/api/auth", "/api/login", "/api/logout", "/echo":
		return access.ClassPublic
	case "/stream", "/torrents", "/settings", "/status", "/ls":
		return access.ClassPlayer
	}
	switch {
	case strings.HasPrefix(p, "/api/"):
		return access.ClassAdmin
	case strings.HasPrefix(p, "/stream/"), strings.HasPrefix(p, "/play/"),
		strings.HasPrefix(p, "/files/"), strings.HasPrefix(p, "/get/"):
		return access.ClassPlayer
	case isStremioPath(p):
		return access.ClassPlayer
	}
	return access.ClassPublic // the embedded UI bundle and its client-side routes
}

// isStremioPath mirrors the routes tryStremio serves.
func isStremioPath(p string) bool {
	p = strings.Trim(p, "/")
	if p == "stats.json" {
		return true
	}
	first, _, _ := strings.Cut(p, "/")
	return isInfoHash(first)
}

// splitKeyPrefix splits "/k/<key>/rest" into the key and "/rest".
func splitKeyPrefix(p string) (key, rest string, ok bool) {
	tail, ok := strings.CutPrefix(p, keyPrefix)
	if !ok {
		return "", "", false
	}
	key, rest, found := strings.Cut(tail, "/")
	if !found {
		return key, "/", true
	}
	return key, "/" + rest, true
}

// withPath returns a shallow copy of r routed to path.
func withPath(r *http.Request, path string) *http.Request {
	r2 := r.Clone(r.Context())
	r2.URL.Path = path
	r2.URL.RawPath = ""
	r2.RequestURI = path
	if r.URL.RawQuery != "" {
		r2.RequestURI += "?" + r.URL.RawQuery
	}
	return r2
}

// redactKeyPath hides the player key of a /k/<key>/... path in logs.
func redactKeyPath(p string) string {
	_, rest, ok := splitKeyPrefix(p)
	if !ok {
		return p
	}
	return keyPrefix + "REDACTED" + rest
}
