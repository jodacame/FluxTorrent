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

// requestAccess is what the middleware learned about a request. Credentials are
// only looked at when they can change the outcome, so level is meaningful only
// when resolved is true.
type requestAccess struct {
	ip       netip.Addr
	level    access.Level
	resolved bool
	// basePath is the "/k/<key>" prefix the request came in under, if any:
	// URLs handed back to the client must keep it (requestBaseURL).
	basePath string
}

// withAccess applies the access-control contract to every request.
func (s *Server) withAccess(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		sec := s.store.Security()
		ra := requestAccess{ip: s.resolveIP(r, sec)}
		pol := s.policy(sec)

		if !pol.NetworkAllowed(ra.ip) {
			writeErr(w, http.StatusForbidden, "access from this network is not allowed")
			return
		}

		// The key-in-path prefix exists only once a player key does: without
		// one, /k/... is an ordinary path, exactly as before.
		if sec.PlayerKey != "" {
			if key, rest, ok := splitKeyPrefix(r.URL.Path); ok {
				if !secretEqual(key, sec.PlayerKey) {
					writeErr(w, http.StatusUnauthorized, "authentication required")
					return
				}
				ra.level, ra.resolved = access.LevelPlayer, true
				ra.basePath = keyPrefix + key
				r = withPath(r, rest)
			}
		}

		class := classify(r)
		decision, lockedFor := s.decide(r, &ra, sec, pol, class)
		switch {
		case lockedFor > 0:
			w.Header().Set("Retry-After", strconv.Itoa(int(lockedFor.Seconds())+1))
			writeErr(w, http.StatusTooManyRequests, "too many attempts, try again later")
			return
		case decision == access.Forbidden:
			writeErr(w, http.StatusForbidden, "access from this network is not allowed")
			return
		case decision != access.Allow:
			if class == access.ClassPlayer {
				// Lets a player or a browser prompt for the key (TorrServer clients do).
				w.Header().Set("WWW-Authenticate", `Basic realm="FluxTorrent", charset="UTF-8"`)
			}
			writeErr(w, http.StatusUnauthorized, "authentication required")
			return
		}

		ctx := context.WithValue(r.Context(), accessCtxKey{}, ra)
		next.ServeHTTP(w, r.WithContext(ctx))
	})
}

// decide authorizes class for the request. It first asks whether the request
// passes without any credential and only then reads the credential it carries:
// a route that is open must never answer 401 or 429 because of a header it
// would have ignored (e.g. a player sending its own Basic credentials).
func (s *Server) decide(r *http.Request, ra *requestAccess, sec config.SecurityPolicy, pol access.Policy, class access.Class) (access.Decision, time.Duration) {
	if d := pol.Authorize(class, ra.level, ra.ip); d == access.Allow || ra.resolved {
		return d, 0
	}
	level, lockedFor := s.credentialLevel(r, ra.ip, sec)
	if lockedFor > 0 {
		return access.Unauthorized, lockedFor
	}
	ra.level, ra.resolved = max(ra.level, level), true
	return pol.Authorize(class, ra.level, ra.ip), 0
}

// requireAuth gates the admin-only actions that share a route with player
// actions (TorrServer rem/set, settings set): no player needs them, so they
// require an admin credential whenever authentication is configured.
func (s *Server) requireAuth(w http.ResponseWriter, r *http.Request) bool {
	sec := s.store.Security()
	ra, ok := r.Context().Value(accessCtxKey{}).(requestAccess)
	if !ok { // handler invoked without the middleware (tests)
		ra = requestAccess{ip: s.resolveIP(r, sec)}
	}
	decision, lockedFor := s.decide(r, &ra, sec, s.policy(sec), access.ClassAdmin)
	if lockedFor > 0 {
		w.Header().Set("Retry-After", strconv.Itoa(int(lockedFor.Seconds())+1))
		writeErr(w, http.StatusTooManyRequests, "too many attempts, try again later")
		return false
	}
	if decision == access.Allow {
		return true
	}
	writeErr(w, http.StatusUnauthorized, "authentication required")
	return false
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
	ip, _, _ := access.ClientIP(r.RemoteAddr, forwardedFor(r), sec.TrustedProxies)
	return ip
}

// forwardedFor joins every X-Forwarded-For header line in order: a proxy may add
// its own line instead of extending the client's, and reading only the first
// line would hand the walk to the client-controlled value.
func forwardedFor(r *http.Request) string {
	return strings.Join(r.Header.Values("X-Forwarded-For"), ",")
}

// clientIP is the real client address of r (see access.ClientIP).
func (s *Server) clientIP(r *http.Request) netip.Addr {
	return s.resolveIP(r, s.store.Security())
}

// clientAddr is the address shown in logs and in the UI's stream clients: the
// TCP peer with its port, or the forwarded client IP when a trusted proxy sent it.
func (s *Server) clientAddr(r *http.Request) string {
	ip, forwarded, ok := access.ClientIP(r.RemoteAddr, forwardedFor(r), s.store.Security().TrustedProxies)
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
	case "/stream", "/torrents", "/settings", "/status", "/ls",
		"/network-info", "/device-info", "/casting", "/playlist":
		return access.ClassPlayer
	}
	switch {
	case strings.HasPrefix(p, "/api/"):
		return access.ClassAdmin
	case strings.HasPrefix(p, "/stream/"), strings.HasPrefix(p, "/play/"),
		strings.HasPrefix(p, "/files/"), strings.HasPrefix(p, "/get/"),
		strings.HasPrefix(p, "/playlist/"), strings.HasPrefix(p, "/playlistall/"):
		return access.ClassPlayer
	case isStremioPath(p):
		return access.ClassPlayer
	}
	for _, u := range stremioUnsupported {
		if p == u || (strings.HasSuffix(u, "/") && strings.HasPrefix(p, u)) {
			return access.ClassPlayer
		}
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

// requestBaseURL is the base URL the client used to reach us, with the /k/<key>
// prefix when it came in under one, ending in "/". Behind a TLS-terminating
// proxy the scheme follows X-Forwarded-Proto, as the session cookie does.
func requestBaseURL(r *http.Request) string {
	scheme := "http"
	if isHTTPS(r) {
		scheme = "https"
	}
	ra, _ := r.Context().Value(accessCtxKey{}).(requestAccess)
	return scheme + "://" + r.Host + ra.basePath + "/"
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
