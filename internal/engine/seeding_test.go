package engine

import (
	"testing"
	"time"

	"github.com/jodacame/fluxtorrent/internal/config"
)

// newKeepSeed adds the test torrent under a keepSeed rule matching every
// torrent, with the given seed target, in disk mode.
func newKeepSeed(t *testing.T, seed *config.SeedTarget) *seeded {
	t.Helper()
	var r config.Rule
	r.Match.Field, r.Match.Op, r.Match.Value = "name", "contains", ""
	r.Action, r.Seed = "keepSeed", seed
	return newSeededWithRules(t, []config.Rule{r}, func(c *config.Settings) { c.Cache.Mode = "disk" })
}

// By default a keepSeed torrent downloads the whole content once idle, so it
// can be shared and watched later (today's behaviour).
func TestKeepSeedDownloadsEverythingByDefault(t *testing.T) {
	s := newKeepSeed(t, &config.SeedTarget{MaxRatio: 5})
	s.eng.enforceSeeding()
	m := s.managed(t, s.hash)
	eventually(t, 10*time.Second, "the whole content downloaded", func() bool {
		return m.t.BytesCompleted() == m.t.Length()
	})
}

// With downloadAll off, an idle keepSeed torrent shares only what it has and
// never fetches the rest (decision 0001).
func TestKeepSeedWithoutDownloadAllFetchesNothingMore(t *testing.T) {
	no := false
	s := newKeepSeed(t, &config.SeedTarget{MaxRatio: 5, DownloadAll: &no})
	m := s.managed(t, s.hash)
	for i := 0; i < 3; i++ {
		s.eng.enforceSeeding()
	}
	time.Sleep(time.Second) // a download, if started, would be well under way
	if got := m.t.BytesCompleted(); got != 0 {
		t.Fatalf("downloaded %d bytes while idle with downloadAll off", got)
	}
}

// A torrent sharing only what was played counts its seed time from the last
// playback, not from a completion that never comes.
func TestPartialSeedTimeCountsFromLastPlayback(t *testing.T) {
	no := false
	s := newKeepSeed(t, &config.SeedTarget{MaxMinutes: 60, DownloadAll: &no})
	m := s.managed(t, s.hash)

	m.mu.Lock()
	m.played = time.Now().Add(-30 * time.Minute)
	m.mu.Unlock()
	s.eng.enforceSeeding()
	if !s.active() {
		t.Fatal("released after 30 min with a 60 min target")
	}

	m.mu.Lock()
	m.played = time.Now().Add(-61 * time.Minute)
	m.mu.Unlock()
	s.eng.enforceSeeding()
	if s.active() {
		t.Fatal("still sharing 61 min after the last playback with a 60 min target")
	}
}
