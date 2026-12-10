package config

import (
	"path/filepath"
	"testing"
)

func TestEnvLocksMatchTheOverlay(t *testing.T) {
	t.Setenv("FT_BT_PORT", "51413")
	t.Setenv("FT_CACHE_PATH", "/media")
	t.Setenv("FT_CACHE_SIZE_MB", "not-a-number") // ignored by the overlay → not locked
	t.Setenv("FT_READAHEAD_MB", "0")              // 0 means unset → not locked

	got := map[string]string{}
	for _, l := range EnvLocks() {
		got[l.Field] = l.Env
	}
	want := map[string]string{"net.btPort": "FT_BT_PORT", "cache.path": "FT_CACHE_PATH"}
	if len(got) != len(want) {
		t.Fatalf("locks = %v, want %v", got, want)
	}
	for f, env := range want {
		if got[f] != env {
			t.Errorf("lock %s = %q, want %q", f, got[f], env)
		}
	}

	// The overlay itself applies exactly the locked values.
	s, err := Open(filepath.Join(t.TempDir(), "test.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	cfg := s.Get()
	if cfg.Net.BTPort != 51413 || cfg.Cache.Path != "/media" {
		t.Errorf("overlay not applied: btPort=%d path=%q", cfg.Net.BTPort, cfg.Cache.Path)
	}
}

func TestEnvLocksEmptyIsNotNil(t *testing.T) {
	for _, o := range envOverrides {
		t.Setenv(o.env, "")
	}
	if l := EnvLocks(); l == nil || len(l) != 0 {
		t.Errorf("want an empty list (JSON []), got %#v", l)
	}
}
