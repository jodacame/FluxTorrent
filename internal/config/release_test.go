package config

import (
	"encoding/json"
	"path/filepath"
	"testing"

	bolt "go.etcd.io/bbolt"
)

// Settings saved before ReleaseDelaySec existed must load with its default,
// so existing installs get the new behaviour without touching anything.
func TestReleaseDelayDefaultsForOldSettings(t *testing.T) {
	path := filepath.Join(t.TempDir(), "test.db")
	s, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	old := map[string]any{}
	raw, _ := json.Marshal(s.Get())
	_ = json.Unmarshal(raw, &old)
	delete(old, "releaseDelaySec")
	raw, _ = json.Marshal(old)
	if err := s.db.Update(func(tx *bolt.Tx) error {
		return tx.Bucket(bSettings).Put(kSettings, raw)
	}); err != nil {
		t.Fatal(err)
	}
	_ = s.Close()

	s, err = Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	if got := s.Get().ReleaseDelaySec; got != 60 {
		t.Fatalf("ReleaseDelaySec = %d for settings saved without it, want 60", got)
	}
}

func TestReleaseDelayIsNormalized(t *testing.T) {
	for _, tc := range []struct{ in, want int }{
		{0, 0}, // release at once is a valid choice
		{90, 90},
		{-5, 60},
		{maxReleaseDelaySec + 1, maxReleaseDelaySec},
	} {
		cfg := Defaults()
		cfg.ReleaseDelaySec = tc.in
		normalize(&cfg)
		if cfg.ReleaseDelaySec != tc.want {
			t.Errorf("ReleaseDelaySec %d normalized to %d, want %d", tc.in, cfg.ReleaseDelaySec, tc.want)
		}
	}
}
