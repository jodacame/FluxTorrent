package config

import (
	"encoding/json"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	bolt "go.etcd.io/bbolt"
)

// Settings saved before the tracker list existed load with the default list
// and auto-add off: existing installs behave as before.
func TestTrackersDefaultForOldSettings(t *testing.T) {
	path := filepath.Join(t.TempDir(), "test.db")
	s, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	old := map[string]any{}
	raw, _ := json.Marshal(s.Get())
	_ = json.Unmarshal(raw, &old)
	delete(old, "trackers")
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
	got := s.Get().Trackers
	if !slices.Equal(got.List, DefaultTrackers) || got.AutoAdd {
		t.Fatalf("trackers = %+v, want the default list with auto-add off", got)
	}
}

func TestTrackersAreNormalized(t *testing.T) {
	long := "udp://" + strings.Repeat("a", maxTrackerURLLen) + ":1/announce"
	many := make([]string, 0, maxTrackers+5)
	for i := 0; i < maxTrackers+5; i++ {
		many = append(many, "udp://t"+strings.Repeat("x", i)+".example:1/announce")
	}
	for name, tc := range map[string]struct{ in, want []string }{
		"missing gets the defaults": {nil, DefaultTrackers},
		"empty stays empty":         {[]string{}, []string{}},
		"trimmed, blank and duplicates dropped": {
			[]string{"  udp://a.example:1/announce ", "", "udp://a.example:1/announce"},
			[]string{"udp://a.example:1/announce"},
		},
		"only udp, http and https with a host": {
			[]string{"wss://a.example/x", "ftp://a.example/x", "udp://", "not a url", "http:///announce",
				"http://b.example/announce", "https://c.example/announce?passkey=x"},
			[]string{"http://b.example/announce", "https://c.example/announce?passkey=x"},
		},
		"too long dropped": {[]string{long}, []string{}},
		"capped":           {many, many[:maxTrackers]},
	} {
		cfg := Defaults()
		cfg.Trackers.List = tc.in
		normalize(&cfg)
		if !slices.Equal(cfg.Trackers.List, tc.want) || cfg.Trackers.List == nil {
			t.Errorf("%s: got %v, want %v", name, cfg.Trackers.List, tc.want)
		}
	}
}
