package config

import (
	"encoding/json"
	"path/filepath"
	"testing"

	bolt "go.etcd.io/bbolt"
)

// Settings saved before privateDownloadAll existed load with it on, so private
// torrents keep downloading everything to seed, as before (decision 0001).
func TestPrivateDownloadAllDefaultsOnForOldSettings(t *testing.T) {
	path := filepath.Join(t.TempDir(), "test.db")
	s, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	old := map[string]any{}
	raw, _ := json.Marshal(s.Get())
	_ = json.Unmarshal(raw, &old)
	seed := old["seed"].(map[string]any)
	delete(seed, "privateDownloadAll")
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
	if !s.Get().Seed.PrivateDownloadAll {
		t.Fatal("privateDownloadAll is off for settings saved without it, want on")
	}
}

// The settings JSON always carries countSeeding, also when off: a client that
// saved its settings and sends them back must be able to switch it off.
func TestSettingsJSONAlwaysCarriesCountSeeding(t *testing.T) {
	raw, err := json.Marshal(Defaults())
	if err != nil {
		t.Fatal(err)
	}
	var got struct {
		Limits map[string]any `json:"limits"`
	}
	if err := json.Unmarshal(raw, &got); err != nil {
		t.Fatal(err)
	}
	if v, ok := got.Limits["countSeeding"]; !ok || v != false {
		t.Fatalf("limits.countSeeding = %v (present %v), want false", v, ok)
	}
}
