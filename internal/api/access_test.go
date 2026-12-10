package api

import (
	"encoding/base64"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"github.com/jodacame/fluxtorrent/internal/access"
	"github.com/jodacame/fluxtorrent/internal/config"
)

const testPlayerKey = "player-key-0123456789"

// accessHarness is a Server wired with only what access control needs, behind
// the real middleware chain, in front of a handler that records the result.
type accessHarness struct {
	s       *Server
	handler http.Handler
}

func newAccessHarness(t *testing.T, password, apiToken string) *accessHarness {
	t.Helper()
	store, err := config.Open(filepath.Join(t.TempDir(), "test.db"))
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	t.Cleanup(func() { _ = store.Close() })
	cfg := store.Get()
	cfg.APIToken = apiToken
	if err := store.Put(cfg); err != nil {
		t.Fatalf("put settings: %v", err)
	}
	s := &Server{store: store, auth: newTestAuth(password)}

	mux := http.NewServeMux()
	mux.HandleFunc("GET /api/security", s.getSecurity)
	mux.HandleFunc("PUT /api/security", s.putSecurity)
	mux.HandleFunc("POST /api/security/player-key", s.rotatePlayerKey)
	mux.HandleFunc("DELETE /api/security/player-key", s.deletePlayerKey)
	mux.HandleFunc("PUT /api/settings", s.putSettings)
	mux.HandleFunc("GET /api/restart", s.getRestart)
	mux.HandleFunc("POST /api/restart", s.postRestart)
	mux.HandleFunc("POST /torrents", func(w http.ResponseWriter, r *http.Request) {
		var body struct{ Action string }
		_ = json.NewDecoder(r.Body).Decode(&body)
		if body.Action == "rem" && !s.requireAuth(w, r) {
			return
		}
		w.WriteHeader(http.StatusOK)
	})
	mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte("ok " + r.URL.Path))
	})
	return &accessHarness{s: s, handler: s.withCORS(s.withAccess(mux))}
}

type reqOpt func(*http.Request)

func fromIP(addr string) reqOpt { return func(r *http.Request) { r.RemoteAddr = addr } }
func bearer(tok string) reqOpt {
	return func(r *http.Request) { r.Header.Set("Authorization", "Bearer "+tok) }
}
func xff(v string) reqOpt { return func(r *http.Request) { r.Header.Set("X-Forwarded-For", v) } }
func basic(user, pass string) reqOpt {
	return func(r *http.Request) {
		r.Header.Set("Authorization", "Basic "+base64.StdEncoding.EncodeToString([]byte(user+":"+pass)))
	}
}

func (h *accessHarness) do(method, target, body string, opts ...reqOpt) *httptest.ResponseRecorder {
	r := httptest.NewRequest(method, target, strings.NewReader(body))
	r.RemoteAddr = "203.0.113.7:5000"
	for _, o := range opts {
		o(r)
	}
	w := httptest.NewRecorder()
	h.handler.ServeHTTP(w, r)
	return w
}

func (h *accessHarness) setSecurity(t *testing.T, sec config.Security) {
	t.Helper()
	if _, err := h.s.store.PutSecurity(sec); err != nil {
		t.Fatalf("put security: %v", err)
	}
}

func expectStatus(t *testing.T, name string, w *httptest.ResponseRecorder, want int) {
	t.Helper()
	if w.Code != want {
		t.Errorf("%s: status %d, want %d (body %q)", name, w.Code, want, w.Body.String())
	}
}

// The default install must behave exactly as before access control existed.
func TestAccessDefaultInstallUnchanged(t *testing.T) {
	h := newAccessHarness(t, "", "")
	for _, p := range []string{"/stream/abc/0", "/play/abc/1", "/echo", "/status", "/stats.json",
		"/dd8255ecdc7ca55fb0bbf81323d87062db1f6d1c/0", "/api/torrents", "/", "/assets/app.js"} {
		expectStatus(t, "open "+p, h.do("GET", p, ""), http.StatusOK)
	}
	expectStatus(t, "rem open without auth", h.do("POST", "/torrents", `{"action":"rem"}`), http.StatusOK)
}

func TestAccessAuthConfiguredNotStrict(t *testing.T) {
	h := newAccessHarness(t, "pw", "admintok")
	expectStatus(t, "api needs auth", h.do("GET", "/api/torrents", ""), http.StatusUnauthorized)
	expectStatus(t, "api with token", h.do("GET", "/api/torrents", "", bearer("admintok")), http.StatusOK)
	expectStatus(t, "health open", h.do("GET", "/api/health", ""), http.StatusOK)
	expectStatus(t, "stream still open", h.do("GET", "/stream/abc/0", ""), http.StatusOK)
	expectStatus(t, "rem needs auth", h.do("POST", "/torrents", `{"action":"rem"}`), http.StatusUnauthorized)
	expectStatus(t, "add stays open", h.do("POST", "/torrents", `{"action":"add"}`), http.StatusOK)

	h.setSecurity(t, config.Security{PlayerKey: testPlayerKey})
	expectStatus(t, "player key is not admin", h.do("GET", "/api/torrents", "", bearer(testPlayerKey)), http.StatusUnauthorized)
	expectStatus(t, "player key cannot rem", h.do("POST", "/torrents", `{"action":"rem"}`, bearer(testPlayerKey)), http.StatusUnauthorized)
}

func TestAccessStrictMode(t *testing.T) {
	h := newAccessHarness(t, "pw", "admintok")
	h.setSecurity(t, config.Security{Strict: true, PlayerKey: testPlayerKey, TrustedNetworks: []string{"192.168.1.0/24"}})

	w := h.do("GET", "/stream/abc/0", "")
	expectStatus(t, "stream needs key", w, http.StatusUnauthorized)
	if !strings.HasPrefix(w.Header().Get("WWW-Authenticate"), "Basic") {
		t.Error("player routes must offer Basic auth in strict mode")
	}
	cases := []struct {
		name   string
		target string
		opts   []reqOpt
		want   int
	}{
		{"bearer player key", "/stream/abc/0", []reqOpt{bearer(testPlayerKey)}, 200},
		{"query player key", "/stream/abc/0?token=" + testPlayerKey, nil, 200},
		{"wrong query key", "/stream/abc/0?token=nope", nil, 401},
		{"basic player key", "/stream/abc/0", []reqOpt{basic("any", testPlayerKey)}, 200},
		{"basic UI password", "/api/torrents", []reqOpt{basic("admin", "pw")}, 200},
		{"admin token in query is never admin", "/api/torrents?token=admintok", nil, 401},
		{"admin token on player route", "/stream/abc/0", []reqOpt{bearer("admintok")}, 200},
		{"trusted network needs no key", "/stream/abc/0", []reqOpt{fromIP("192.168.1.30:4000")}, 200},
		{"trusted network is not admin", "/api/torrents", []reqOpt{fromIP("192.168.1.30:4000")}, 401},
		{"stremio route gated", "/dd8255ecdc7ca55fb0bbf81323d87062db1f6d1c/create", nil, 401},
		{"torrent2http gated", "/status", nil, 401},
		{"echo stays public", "/echo", nil, 200},
		{"UI bundle stays public", "/assets/app.js", nil, 200},
		{"health stays public", "/api/health", nil, 200},
	}
	for _, c := range cases {
		expectStatus(t, c.name, h.do("GET", c.target, "", c.opts...), c.want)
	}
}

func TestAccessPathKeyPrefix(t *testing.T) {
	h := newAccessHarness(t, "pw", "admintok")
	h.setSecurity(t, config.Security{Strict: true, PlayerKey: testPlayerKey})

	w := h.do("GET", "/k/"+testPlayerKey+"/dd8255ecdc7ca55fb0bbf81323d87062db1f6d1c/0", "")
	expectStatus(t, "path key", w, http.StatusOK)
	if got := w.Body.String(); got != "ok /dd8255ecdc7ca55fb0bbf81323d87062db1f6d1c/0" {
		t.Errorf("prefix must be stripped before routing, handler saw %q", got)
	}
	expectStatus(t, "wrong path key", h.do("GET", "/k/wrong/stream/abc/0", ""), http.StatusUnauthorized)
	expectStatus(t, "path key is not admin", h.do("GET", "/k/"+testPlayerKey+"/api/torrents", ""), http.StatusUnauthorized)

	// With no key configured the prefix means nothing: /k/... is routed as an
	// ordinary path, and a player route under it is still gated by strict mode.
	h.setSecurity(t, config.Security{Strict: true})
	expectStatus(t, "no key configured", h.do("GET", "/k/x/stream/abc/0", ""), http.StatusOK)
}

func TestAccessAllowedNetworks(t *testing.T) {
	h := newAccessHarness(t, "", "")
	h.setSecurity(t, config.Security{AllowedNetworks: []string{"10.8.0.0/24"}})
	expectStatus(t, "outside", h.do("GET", "/stream/abc/0", ""), http.StatusForbidden)
	expectStatus(t, "outside, even public", h.do("GET", "/echo", ""), http.StatusForbidden)
	expectStatus(t, "inside", h.do("GET", "/stream/abc/0", "", fromIP("10.8.0.9:1")), http.StatusOK)
	expectStatus(t, "loopback health", h.do("GET", "/api/health", "", fromIP("127.0.0.1:1")), http.StatusOK)
	// A public client cannot claim an allowed address.
	expectStatus(t, "spoofed XFF", h.do("GET", "/echo", "", xff("10.8.0.9")), http.StatusForbidden)
	// Through a trusted (private) proxy the forwarded address counts.
	expectStatus(t, "via proxy", h.do("GET", "/echo", "", fromIP("172.18.0.2:1"), xff("10.8.0.9")), http.StatusOK)
}

func TestBasicFailuresAreThrottled(t *testing.T) {
	h := newAccessHarness(t, "pw", "")
	for i := 0; i < maxLoginFails; i++ {
		expectStatus(t, "wrong basic", h.do("GET", "/api/torrents", "", basic("u", "guess")), http.StatusUnauthorized)
	}
	w := h.do("GET", "/api/torrents", "", basic("u", "pw"))
	expectStatus(t, "locked even with the right password", w, http.StatusTooManyRequests)
	if w.Header().Get("Retry-After") == "" {
		t.Error("429 must carry Retry-After")
	}
	// A spoofed X-Forwarded-For from a public peer does not escape the lock-out.
	expectStatus(t, "spoofed XFF still locked", h.do("GET", "/api/torrents", "", basic("u", "pw"), xff("198.51.100.1")), http.StatusTooManyRequests)
}

func TestCORSPreflightBeforeAuth(t *testing.T) {
	h := newAccessHarness(t, "pw", "admintok")
	h.setSecurity(t, config.Security{Strict: true, PlayerKey: testPlayerKey})
	expectStatus(t, "preflight", h.do("OPTIONS", "/stream/abc/0", ""), http.StatusNoContent)
}

func TestSecurityEndpoints(t *testing.T) {
	h := newAccessHarness(t, "", "")
	admin := []reqOpt{}

	// Strict mode needs an admin credential first.
	expectStatus(t, "strict without auth", h.do("PUT", "/api/security", `{"strict":true}`, admin...), http.StatusConflict)
	expectStatus(t, "invalid network", h.do("PUT", "/api/security", `{"trustedNetworks":["nope"]}`, admin...), http.StatusBadRequest)
	expectStatus(t, "self lock-out", h.do("PUT", "/api/security", `{"allowedNetworks":["10.0.0.0/8"]}`, admin...), http.StatusConflict)

	w := h.do("PUT", "/api/security", `{"trustedNetworks":[" 192.168.1.7/24 "],"allowedNetworks":["203.0.113.0/24"]}`, admin...)
	expectStatus(t, "valid update", w, http.StatusOK)
	var v securityView
	if err := json.Unmarshal(w.Body.Bytes(), &v); err != nil {
		t.Fatal(err)
	}
	if v.TrustedNetworks[0] != "192.168.1.0/24" || v.YourIP != "203.0.113.7" || v.Strict {
		t.Errorf("unexpected view: %+v", v)
	}

	// A partial update keeps the other fields.
	expectStatus(t, "partial", h.do("PUT", "/api/security", `{"trustedProxies":["10.1.1.1"]}`), http.StatusOK)
	if got := h.s.store.Security(); len(got.TrustedNetworks) != 1 || len(got.AllowedNetworks) != 1 {
		t.Errorf("partial update dropped fields: %+v", got.Security)
	}

	// Player key rotation.
	w = h.do("POST", "/api/security/player-key", "")
	expectStatus(t, "rotate", w, http.StatusOK)
	_ = json.Unmarshal(w.Body.Bytes(), &v)
	if len(v.PlayerKey) != 64 {
		t.Errorf("player key should be 64 hex chars, got %q", v.PlayerKey)
	}
	first := v.PlayerKey
	_ = json.Unmarshal(h.do("POST", "/api/security/player-key", "").Body.Bytes(), &v)
	if v.PlayerKey == first {
		t.Error("rotation must change the key")
	}
	_ = json.Unmarshal(h.do("DELETE", "/api/security/player-key", "").Body.Bytes(), &v)
	if v.PlayerKey != "" {
		t.Error("delete must clear the key")
	}
}

func TestStrictKeepsAnAdminCredential(t *testing.T) {
	h := newAccessHarness(t, "", "admintok")
	h.setSecurity(t, config.Security{Strict: true})
	expectStatus(t, "clearing the last admin credential", h.do("PUT", "/api/settings", `{"apiToken":""}`, bearer("admintok")), http.StatusConflict)
	if h.s.store.Get().APIToken != "admintok" {
		t.Error("the API token must survive the refused update")
	}
}

func TestClassify(t *testing.T) {
	cases := map[string]access.Class{
		"/api/health": access.ClassPublic, "/api/login": access.ClassPublic, "/api/logout": access.ClassPublic,
		"/api/auth": access.ClassPublic, "/echo": access.ClassPublic, "/": access.ClassPublic,
		"/assets/index.js": access.ClassPublic, "/api": access.ClassPublic,
		"/api/torrents": access.ClassAdmin, "/api/settings": access.ClassAdmin, "/api/events": access.ClassAdmin,
		"/api/security": access.ClassAdmin,
		"/stream":       access.ClassPlayer, "/stream/x.mkv": access.ClassPlayer, "/play/h/1": access.ClassPlayer,
		"/torrents": access.ClassPlayer, "/settings": access.ClassPlayer, "/status": access.ClassPlayer,
		"/ls": access.ClassPlayer, "/files/a": access.ClassPlayer, "/get/0": access.ClassPlayer,
		"/stats.json": access.ClassPlayer, "/dd8255ecdc7ca55fb0bbf81323d87062db1f6d1c/0": access.ClassPlayer,
		"/network-info": access.ClassPlayer, "/device-info": access.ClassPlayer, "/casting": access.ClassPlayer,
		"/hlsv2/probe": access.ClassPlayer, "/opensubHash": access.ClassPlayer, "/subtitles.vtt": access.ClassPlayer,
		"/playlist": access.ClassPlayer, "/playlist/x.m3u": access.ClassPlayer, "/playlistall/all.m3u": access.ClassPlayer,
		"/playlistx": access.ClassPublic,
		"/hlsv2x":    access.ClassPublic, "/proxy": access.ClassPublic,
	}
	for p, want := range cases {
		r := httptest.NewRequest("GET", p, nil)
		if got := classify(r); got != want {
			t.Errorf("classify(%s) = %v, want %v", p, got, want)
		}
	}
}

func TestRedactKeyPath(t *testing.T) {
	if got := redactKeyPath("/k/secret/stream/x"); got != "/k/REDACTED/stream/x" {
		t.Errorf("got %q", got)
	}
	if got := redactKeyPath("/stream/x"); got != "/stream/x" {
		t.Errorf("got %q", got)
	}
}

// A player that sends credentials of its own must keep working on an install
// where the route is open: no 401, no lock-out (code-auditor, blocking).
func TestOpenRoutesIgnoreUnknownCredentials(t *testing.T) {
	for _, password := range []string{"", "pw"} {
		h := newAccessHarness(t, password, "")
		for i := 0; i < maxLoginFails+2; i++ {
			expectStatus(t, "basic on open stream", h.do("GET", "/stream/abc/0", "", basic("user", "theirs")), http.StatusOK)
			expectStatus(t, "bearer on open stream", h.do("GET", "/stream/abc/0", "", bearer("theirs")), http.StatusOK)
		}
		if password != "" {
			// The failures above were never counted, so the real password works.
			expectStatus(t, "not locked", h.do("GET", "/api/torrents", "", basic("u", password)), http.StatusOK)
		}
	}
}

// Without a player key, /k/... is an ordinary path, as before.
func TestKeyPrefixInactiveWithoutKey(t *testing.T) {
	h := newAccessHarness(t, "", "")
	w := h.do("GET", "/k/anything/stream/abc/0", "")
	expectStatus(t, "default /k/ path", w, http.StatusOK)
	if got := w.Body.String(); got != "ok /k/anything/stream/abc/0" {
		t.Errorf("path must reach the router unchanged, got %q", got)
	}
}

// A proxy that adds its own X-Forwarded-For line must not let the client's line
// decide the address (code-auditor).
func TestMultiLineForwardedFor(t *testing.T) {
	h := newAccessHarness(t, "", "")
	h.setSecurity(t, config.Security{AllowedNetworks: []string{"10.8.0.0/24"}})
	r := httptest.NewRequest("GET", "/echo", nil)
	r.RemoteAddr = "172.18.0.2:1"                  // trusted proxy
	r.Header.Add("X-Forwarded-For", "10.8.0.9")    // written by the client
	r.Header.Add("X-Forwarded-For", "203.0.113.7") // appended by the proxy
	w := httptest.NewRecorder()
	h.handler.ServeHTTP(w, r)
	expectStatus(t, "spoofed first line", w, http.StatusForbidden)
}

func TestAdminActionOnPlayerRouteStillReadsCredentials(t *testing.T) {
	h := newAccessHarness(t, "pw", "admintok")
	expectStatus(t, "rem with admin token", h.do("POST", "/torrents", `{"action":"rem"}`, bearer("admintok")), http.StatusOK)
	expectStatus(t, "rem with basic password", h.do("POST", "/torrents", `{"action":"rem"}`, basic("u", "pw")), http.StatusOK)
}

func TestFailTableIsBounded(t *testing.T) {
	a := newTestAuth("pw")
	for i := 0; i < maxFailRecords+50; i++ {
		a.recordFail("ip-" + strconv.Itoa(i))
	}
	if n := len(a.fails); n > maxFailRecords {
		t.Fatalf("throttle table grew to %d (max %d)", n, maxFailRecords)
	}
}

// The real router: every route class answers 401 in strict mode without a key
// and is let through with one, so classify() cannot drift from the routes.
func TestStrictModeOnRealRoutes(t *testing.T) {
	s := newEngineServer(t)
	cfg := s.store.Get()
	cfg.APIToken = "admintok"
	if err := s.store.Put(cfg); err != nil {
		t.Fatal(err)
	}
	if _, err := s.store.PutSecurity(config.Security{Strict: true, PlayerKey: testPlayerKey}); err != nil {
		t.Fatal(err)
	}
	h := s.Handler()
	call := func(method, target, body string, opts ...reqOpt) int {
		r := httptest.NewRequest(method, target, strings.NewReader(body))
		r.RemoteAddr = "203.0.113.7:5000"
		for _, o := range opts {
			o(r)
		}
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		return w.Code
	}
	const hash = "dd8255ecdc7ca55fb0bbf81323d87062db1f6d1c"
	player := []struct{ method, target, body string }{
		{"GET", "/stream/" + hash + "/0", ""},
		{"POST", "/torrents", `{"action":"list"}`},
		{"POST", "/settings", `{"action":"get"}`},
		{"GET", "/status", ""},
		{"GET", "/ls", ""},
		{"GET", "/stats.json", ""},
		{"GET", "/" + hash + "/stats.json", ""},
		{"GET", "/settings", ""},
		{"POST", "/settings", `{"btMaxConnections":55}`},
		{"GET", "/network-info", ""},
		{"GET", "/device-info", ""},
		{"GET", "/casting", ""},
		{"GET", "/playlist?hash=" + hash, ""},
		{"GET", "/playlist/x.m3u?hash=" + hash, ""},
		{"GET", "/playlistall/all.m3u", ""},
	}
	for _, c := range player {
		if got := call(c.method, c.target, c.body); got != http.StatusUnauthorized {
			t.Errorf("%s %s without key: %d, want 401", c.method, c.target, got)
		}
		if got := call(c.method, c.target, c.body, bearer(testPlayerKey)); got == http.StatusUnauthorized {
			t.Errorf("%s %s with the player key: 401", c.method, c.target)
		}
	}
	for _, p := range []string{"/api/torrents", "/api/settings", "/api/security", "/api/rules", "/api/disk"} {
		if got := call("GET", p, "", bearer(testPlayerKey)); got != http.StatusUnauthorized {
			t.Errorf("%s with the player key: %d, want 401", p, got)
		}
		if got := call("GET", p, "", bearer("admintok")); got == http.StatusUnauthorized {
			t.Errorf("%s with the admin token: 401", p)
		}
	}
	for _, p := range []string{"/api/health", "/echo"} {
		if got := call("GET", p, ""); got == http.StatusUnauthorized {
			t.Errorf("%s must stay public, got 401", p)
		}
	}
}
