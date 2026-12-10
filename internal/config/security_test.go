package config

import (
	"errors"
	"path/filepath"
	"testing"

	bolt "go.etcd.io/bbolt"
)

func TestSecurityPersistsAndResets(t *testing.T) {
	path := filepath.Join(t.TempDir(), "test.db")
	s, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	if got := s.Security(); got.Strict || len(got.Allowed) != 0 || len(got.TrustedProxies) == 0 {
		t.Fatalf("defaults must be off, with the default proxy list: %+v", got)
	}
	if _, err := s.PutSecurity(Security{Strict: true, PlayerKey: "k", AllowedNetworks: []string{"10.0.0.0/8"}}); err != nil {
		t.Fatal(err)
	}
	// The general settings PUT must not touch security.
	if err := s.Put(s.Get()); err != nil {
		t.Fatal(err)
	}
	_ = s.Close()

	s, err = Open(path)
	if err != nil {
		t.Fatal(err)
	}
	if got := s.Security(); !got.Strict || got.PlayerKey != "k" || len(got.Allowed) != 1 {
		t.Fatalf("security not persisted: %+v", got.Security)
	}
	_ = s.Close()

	t.Setenv("FT_ACCESS_RESET", "1")
	s, err = Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	if got := s.Security(); got.Strict || len(got.Allowed) != 0 || got.PlayerKey != "k" {
		t.Fatalf("FT_ACCESS_RESET must turn strict off and clear the allow-list only: %+v", got.Security)
	}
}

func TestPutSecurityRejectsInvalid(t *testing.T) {
	s, err := Open(filepath.Join(t.TempDir(), "test.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	_, err = s.PutSecurity(Security{TrustedNetworks: []string{"nope"}})
	if !errors.Is(err, ErrSecurityInvalid) {
		t.Fatalf("want ErrSecurityInvalid, got %v", err)
	}
	if len(s.Security().Trusted) != 0 {
		t.Error("a rejected update must change nothing")
	}
}

// A damaged security record must fail closed: refuse to boot instead of
// silently opening everything, until FT_ACCESS_RESET=1 is used.
func TestCorruptSecurityFailsClosed(t *testing.T) {
	path := filepath.Join(t.TempDir(), "test.db")
	s, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	if err := s.db.Update(func(tx *bolt.Tx) error {
		return tx.Bucket(bSecurity).Put(kSecurity, []byte("{not json"))
	}); err != nil {
		t.Fatal(err)
	}
	_ = s.Close()

	if s, err := Open(path); err == nil {
		_ = s.Close()
		t.Fatal("a corrupt security record must refuse to boot")
	}
	t.Setenv("FT_ACCESS_RESET", "1")
	s, err = Open(path)
	if err != nil {
		t.Fatalf("FT_ACCESS_RESET=1 must recover: %v", err)
	}
	defer s.Close()
	if s.Security().Strict {
		t.Error("recovered settings must be the defaults")
	}
}
