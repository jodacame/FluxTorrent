package config

import (
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"os"

	bolt "go.etcd.io/bbolt"

	"github.com/jodacame/fluxtorrent/internal/access"
)

// Security holds the opt-in access-control settings (contract:
// docs/contracts/api/access-control.md). It lives in its own bucket, apart from
// Settings, so the general PUT /api/settings can never switch it off by omitting
// a field.
type Security struct {
	Strict          bool     `json:"strict"`
	PlayerKey       string   `json:"playerKey"`
	TrustedNetworks []string `json:"trustedNetworks"`
	AllowedNetworks []string `json:"allowedNetworks"`
	TrustedProxies  []string `json:"trustedProxies"`
}

// SecurityPolicy is Security with its network lists parsed, ready to use per
// request. Built once per change, never per request.
type SecurityPolicy struct {
	Security
	Trusted        access.Networks
	Allowed        access.Networks
	TrustedProxies access.Networks // the configured list, or the default when empty
}

var (
	bSecurity = []byte("security")
	kSecurity = []byte("current")
)

// ErrSecurityInvalid wraps validation failures of a Security value.
var ErrSecurityInvalid = errors.New("invalid security settings")

// CompileSecurity validates sec, canonicalizes its lists and parses them. Errors
// wrap ErrSecurityInvalid and name the offending entry.
func CompileSecurity(sec Security) (SecurityPolicy, error) {
	trusted, err := access.ParseNetworks(sec.TrustedNetworks)
	if err != nil {
		return SecurityPolicy{}, fmt.Errorf("%w: %v", ErrSecurityInvalid, err)
	}
	allowed, err := access.ParseNetworks(sec.AllowedNetworks)
	if err != nil {
		return SecurityPolicy{}, fmt.Errorf("%w: %v", ErrSecurityInvalid, err)
	}
	proxies, err := access.ParseNetworks(sec.TrustedProxies)
	if err != nil {
		return SecurityPolicy{}, fmt.Errorf("%w: %v", ErrSecurityInvalid, err)
	}
	sec.TrustedNetworks = trusted.Strings()
	sec.AllowedNetworks = allowed.Strings()
	sec.TrustedProxies = proxies.Strings()
	effective := proxies
	if len(effective) == 0 {
		effective = access.DefaultTrustedProxies
	}
	return SecurityPolicy{Security: sec, Trusted: trusted, Allowed: allowed, TrustedProxies: effective}, nil
}

// loadSecurity reads the persisted security settings inside an open bbolt
// transaction, applies the FT_ACCESS_RESET break-glass and persists the result.
//
// A stored record that cannot be read or validated fails the boot instead of
// silently falling back to "everything open": access control must fail closed.
// FT_ACCESS_RESET=1 is the documented way out — it then replaces the bad record
// with the defaults.
func loadSecurity(tx *bolt.Tx) (SecurityPolicy, error) {
	b, err := tx.CreateBucketIfNotExists(bSecurity)
	if err != nil {
		return SecurityPolicy{}, err
	}
	reset := os.Getenv("FT_ACCESS_RESET") == "1"

	var sec Security
	if raw := b.Get(kSecurity); raw != nil {
		if err := json.Unmarshal(raw, &sec); err != nil {
			if !reset {
				return SecurityPolicy{}, fmt.Errorf("security settings are unreadable (%v): start once with FT_ACCESS_RESET=1 to reset them", err)
			}
			log.Printf("security: stored settings unreadable (%v); FT_ACCESS_RESET=1 replaces them with the defaults", err)
			sec = Security{}
		}
	}
	if reset {
		log.Printf("security: FT_ACCESS_RESET=1 — strict mode turned off and allowed networks cleared")
		sec.Strict = false
		sec.AllowedNetworks = nil
	}
	pol, err := CompileSecurity(sec)
	if err != nil {
		if !reset {
			return SecurityPolicy{}, fmt.Errorf("%w: start once with FT_ACCESS_RESET=1 to reset them", err)
		}
		log.Printf("security: stored settings invalid (%v); FT_ACCESS_RESET=1 replaces them with the defaults", err)
		if pol, err = CompileSecurity(Security{}); err != nil {
			return SecurityPolicy{}, err
		}
	}
	out, err := json.Marshal(pol.Security)
	if err != nil {
		return SecurityPolicy{}, err
	}
	return pol, b.Put(kSecurity, out)
}

// Security returns the current access-control settings, parsed.
func (s *Store) Security() SecurityPolicy {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.sec
}

// PutSecurity validates, persists and hot-swaps the access-control settings.
// Invalid input returns an error wrapping ErrSecurityInvalid and changes nothing.
// Cross-field rules that depend on the request (strict needs an admin
// credential, the allow-list must include the caller) are the caller's job.
func (s *Store) PutSecurity(sec Security) (SecurityPolicy, error) {
	pol, err := CompileSecurity(sec)
	if err != nil {
		return SecurityPolicy{}, err
	}
	out, err := json.Marshal(pol.Security)
	if err != nil {
		return SecurityPolicy{}, err
	}
	if err := s.db.Update(func(tx *bolt.Tx) error {
		return tx.Bucket(bSecurity).Put(kSecurity, out)
	}); err != nil {
		return SecurityPolicy{}, err
	}
	s.mu.Lock()
	s.sec = pol
	s.mu.Unlock()
	return pol, nil
}
