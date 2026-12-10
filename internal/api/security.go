package api

// Security settings endpoints (admin only, under /api). Contract:
// docs/contracts/api/access-control.md.

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"net/http"

	"github.com/jodacame/fluxtorrent/internal/access"
	"github.com/jodacame/fluxtorrent/internal/config"
)

// securityView is the GET/PUT /api/security response.
type securityView struct {
	Strict                bool     `json:"strict"`
	PlayerKey             string   `json:"playerKey"`
	TrustedNetworks       []string `json:"trustedNetworks"`
	AllowedNetworks       []string `json:"allowedNetworks"`
	TrustedProxies        []string `json:"trustedProxies"`
	DefaultTrustedProxies []string `json:"defaultTrustedProxies"`
	YourIP                string   `json:"yourIP"`
	AuthConfigured        bool     `json:"authConfigured"`
}

// securityUpdate is the PUT /api/security body. Pointers keep a field the
// caller left out unchanged, so a partial update can never switch strict mode
// off by accident. The player key is managed by its own endpoints.
type securityUpdate struct {
	Strict          *bool     `json:"strict"`
	TrustedNetworks *[]string `json:"trustedNetworks"`
	AllowedNetworks *[]string `json:"allowedNetworks"`
	TrustedProxies  *[]string `json:"trustedProxies"`
}

func (s *Server) securityView(r *http.Request, pol config.SecurityPolicy) securityView {
	return securityView{
		Strict:                pol.Strict,
		PlayerKey:             pol.PlayerKey,
		TrustedNetworks:       nonNil(pol.TrustedNetworks),
		AllowedNetworks:       nonNil(pol.AllowedNetworks),
		TrustedProxies:        nonNil(pol.Security.TrustedProxies),
		DefaultTrustedProxies: access.DefaultTrustedProxies.Strings(),
		YourIP:                s.resolveIP(r, pol).String(),
		AuthConfigured:        s.authConfigured(),
	}
}

// GET /api/security
func (s *Server) getSecurity(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, s.securityView(r, s.store.Security()))
}

// PUT /api/security — validates the whole change before storing any of it.
func (s *Server) putSecurity(w http.ResponseWriter, r *http.Request) {
	var body securityUpdate
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 64<<10)).Decode(&body); err != nil {
		writeErr(w, http.StatusBadRequest, "invalid security body")
		return
	}
	s.secMu.Lock()
	defer s.secMu.Unlock()
	next := s.store.Security().Security
	if body.Strict != nil {
		next.Strict = *body.Strict
	}
	if body.TrustedNetworks != nil {
		next.TrustedNetworks = *body.TrustedNetworks
	}
	if body.AllowedNetworks != nil {
		next.AllowedNetworks = *body.AllowedNetworks
	}
	if body.TrustedProxies != nil {
		next.TrustedProxies = *body.TrustedProxies
	}

	pol, err := config.CompileSecurity(next)
	if err != nil {
		writeErr(w, http.StatusBadRequest, err.Error())
		return
	}
	if pol.Strict && !s.authConfigured() {
		writeErr(w, http.StatusConflict, "set a UI password (FT_AUTH_PASSWORD) or an API token before turning on strict mode")
		return
	}
	// Judge the caller with the new proxy list: that is how the next request
	// will see them.
	caller := s.resolveIP(r, pol)
	if len(pol.Allowed) > 0 && !caller.IsLoopback() && !pol.Allowed.Contains(caller) {
		writeErr(w, http.StatusConflict, "the allowed networks must include your own address ("+caller.String()+"), or you would lock yourself out")
		return
	}

	saved, err := s.store.PutSecurity(pol.Security)
	if err != nil {
		writeErr(w, statusForStoreErr(err), err.Error())
		return
	}
	writeJSON(w, http.StatusOK, s.securityView(r, saved))
}

// POST /api/security/player-key — issues a new key; the old one stops working.
func (s *Server) rotatePlayerKey(w http.ResponseWriter, r *http.Request) {
	key, err := newPlayerKey()
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "could not generate a key")
		return
	}
	s.setPlayerKey(w, r, key)
}

// DELETE /api/security/player-key
func (s *Server) deletePlayerKey(w http.ResponseWriter, r *http.Request) {
	s.setPlayerKey(w, r, "")
}

func (s *Server) setPlayerKey(w http.ResponseWriter, r *http.Request, key string) {
	s.secMu.Lock()
	defer s.secMu.Unlock()
	next := s.store.Security().Security
	next.PlayerKey = key
	saved, err := s.store.PutSecurity(next)
	if err != nil {
		writeErr(w, statusForStoreErr(err), err.Error())
		return
	}
	writeJSON(w, http.StatusOK, s.securityView(r, saved))
}

// newPlayerKey returns 256 random bits, hex encoded (URL and header safe).
func newPlayerKey() (string, error) {
	b := make([]byte, 32)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	return hex.EncodeToString(b), nil
}

func statusForStoreErr(err error) int {
	if errors.Is(err, config.ErrSecurityInvalid) {
		return http.StatusBadRequest
	}
	return http.StatusInternalServerError
}

func nonNil(v []string) []string {
	if v == nil {
		return []string{}
	}
	return v
}
