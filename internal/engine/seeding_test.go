package engine

import (
	"context"
	"os"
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
	m.mu.Lock()
	asked := m.downloadAllSet
	m.mu.Unlock()
	if asked {
		t.Fatal("the enforcer asked for the whole content with downloadAll off")
	}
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

// shareBack is the Settings -> Sharing -> Share back setup in disk mode.
func shareBack(maxRatio float64, maxMinutes int) func(*config.Settings) {
	return func(c *config.Settings) {
		c.Cache.Mode = "disk"
		c.ReleaseDelaySec = 0
		c.Disk.DeleteAfterPlayback = true
		c.Seed.Enabled, c.Seed.MaxRatio, c.Seed.MaxMinutes = true, maxRatio, maxMinutes
	}
}

// restart closes the engine and starts a new one on the same store, as a
// process restart does, resuming what was seeding.
func (s *seeded) restart(t *testing.T) {
	t.Helper()
	s.eng.Close()
	eng, err := New(s.eng.store)
	if err != nil {
		t.Fatalf("restart: %v", err)
	}
	t.Cleanup(eng.Close)
	s.eng = eng
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	eng.ResumeKeepSeed(ctx)
}

// When playback ends, Share back keeps the torrent sharing what it has, with
// the configured limits, and records it so a restart resumes it.
func TestShareBackStartsWhenPlaybackEnds(t *testing.T) {
	s := newSeeded(t, shareBack(0, 60))
	s.play(t)
	eventually(t, 5*time.Second, "share back recorded", func() bool {
		rec, ok := s.eng.store.GetTorrent(s.hash)
		return ok && rec.Seeding && rec.ShareBack && rec.LastPlayedAt > 0
	})
	m := s.managed(t, s.hash)
	m.mu.Lock()
	keep, sb, all, mins := m.keepSeed, m.shareBack, m.downloadAll, m.sMinutes
	m.mu.Unlock()
	if !keep || !sb || all || mins != 60 {
		t.Fatalf("keepSeed=%v shareBack=%v downloadAll=%v minutes=%d", keep, sb, all, mins)
	}
}

// Share back ends once the time since the last playback is reached, and the
// files then follow the normal grace window instead of seeding again.
func TestShareBackEndsAfterTheTimeSinceLastPlayback(t *testing.T) {
	s := newSeeded(t, shareBack(0, 60))
	s.play(t)
	m := s.managed(t, s.hash)
	eventually(t, 5*time.Second, "share back started", func() bool {
		m.mu.Lock()
		defer m.mu.Unlock()
		return m.shareBack
	})
	m.mu.Lock()
	m.played = time.Now().Add(-61 * time.Minute)
	m.mu.Unlock()
	s.eng.enforceSeeding()
	if s.active() {
		t.Fatal("still sharing 61 min after the last playback with a 60 min limit")
	}
	rec, _ := s.eng.store.GetTorrent(s.hash)
	if rec.PendingDeleteAt == 0 || rec.Seeding || rec.ShareBack {
		t.Fatalf("record after the end: %+v", rec)
	}
}

// Share back survives a restart, with its clock still counting from the last
// playback before it.
func TestShareBackResumesAfterARestart(t *testing.T) {
	s := newSeeded(t, shareBack(0, 0))
	s.play(t)
	eventually(t, 5*time.Second, "share back recorded", func() bool {
		rec, ok := s.eng.store.GetTorrent(s.hash)
		return ok && rec.ShareBack
	})
	rec, _ := s.eng.store.GetTorrent(s.hash)
	s.restart(t)
	m := s.managed(t, s.hash)
	m.mu.Lock()
	defer m.mu.Unlock()
	if !m.shareBack || m.downloadAll || m.played.Unix() != rec.LastPlayedAt {
		t.Fatalf("resumed shareBack=%v downloadAll=%v played=%d want %d", m.shareBack, m.downloadAll, m.played.Unix(), rec.LastPlayedAt)
	}
}

// A keepSeed torrent with unlimited targets (0/0) is resumed after a restart;
// it used to be mistaken for a torrent that does not seed.
func TestUnlimitedKeepSeedResumesAfterARestart(t *testing.T) {
	s := newKeepSeed(t, &config.SeedTarget{})
	s.restart(t)
	if !s.active() {
		t.Fatal("an unlimited keepSeed torrent was not resumed after a restart")
	}
}

// A torrent dropped by the active-torrent limit in disk mode gets the normal
// clean-up (grace window) instead of staying on disk with nothing to delete it.
func TestActiveLimitEvictionSchedulesDiskCleanup(t *testing.T) {
	s := newSeeded(t, func(c *config.Settings) {
		c.Cache.Mode = "disk"
		c.Disk.DeleteAfterPlayback = true
		c.Limits.MaxActiveTorrents = 1
	})
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	if _, err := s.eng.Add(ctx, serveTorrent(t)); err != nil {
		t.Fatalf("add a second torrent: %v", err)
	}
	if s.active() {
		t.Fatal("the oldest idle torrent was not evicted")
	}
	eventually(t, 5*time.Second, "evicted torrent scheduled for deletion", func() bool {
		rec, ok := s.eng.store.GetTorrent(s.hash)
		return ok && rec.PendingDeleteAt > 0
	})
}

// Share back is the owner's choice, not a tracker obligation: a client drop
// ends it for good, so a restart does not bring the torrent back.
func TestDroppedShareBackIsNotResumed(t *testing.T) {
	for _, c := range []struct {
		name    string
		minutes int
	}{{"no limit", 0}, {"with a time limit", 60}} {
		t.Run(c.name, func(t *testing.T) { testDroppedShareBackIsNotResumed(t, c.minutes) })
	}
}

func testDroppedShareBackIsNotResumed(t *testing.T, minutes int) {
	s := newSeeded(t, shareBack(0, minutes))
	s.play(t)
	eventually(t, 5*time.Second, "share back started", func() bool {
		info, ok := s.eng.Get(s.hash)
		return ok && info.ShareBack && info.KeepSeed
	})
	if err := s.eng.Drop(s.hash); err != nil {
		t.Fatal(err)
	}
	if rec, _ := s.eng.store.GetTorrent(s.hash); rec.Seeding || rec.ShareBack {
		t.Fatalf("record still sharing after a drop: %+v", rec)
	}
	s.restart(t)
	if s.active() {
		t.Fatal("a dropped Share back torrent came back after a restart")
	}
}

// The Share back time counts from the END of the playback: a film longer than
// the limit must not be retired the moment it is closed.
func TestShareBackClockStartsWhenPlaybackEnds(t *testing.T) {
	s := newSeeded(t, shareBack(0, 60))
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	sr, err := s.eng.OpenStream(ctx, s.hash, 0, 0, StreamClient{Addr: "test"})
	if err != nil {
		t.Fatalf("open stream: %v", err)
	}
	m := s.managed(t, s.hash)
	m.mu.Lock()
	m.played = time.Now().Add(-2 * time.Hour) // a two-hour film, opened long ago
	m.mu.Unlock()
	_ = sr.Close()

	eventually(t, 5*time.Second, "share back started", func() bool {
		m.mu.Lock()
		defer m.mu.Unlock()
		return m.shareBack
	})
	s.eng.enforceSeeding()
	if !s.active() {
		t.Fatal("retired right after a playback longer than the 60 min limit")
	}
}

// addServed adds a served torrent named name and returns its hash.
func addServed(t *testing.T, eng *Engine, name string, private bool) string {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	res, err := eng.Add(ctx, serveTorrentAs(t, name, private))
	if err != nil {
		t.Fatalf("add %s: %v", name, err)
	}
	return res.Hash
}

func isActive(eng *Engine, hash string) bool {
	_, ok := eng.Get(hash)
	return ok
}

// A private torrent dropped by the active-torrent limit is deleted at once,
// record and files, as a private release is (its tracker served the window).
func TestActiveLimitEvictionDeletesPrivateContent(t *testing.T) {
	eng := newTestEngine(t)
	cfg := eng.store.Get()
	cfg.Cache.Mode = "disk"
	cfg.Disk.DeleteAfterPlayback = true
	cfg.Limits.MaxActiveTorrents = 1
	cfg.Seed.PrivateAuto = false // no keepSeed: the private torrent is evictable
	if err := eng.store.Put(cfg); err != nil {
		t.Fatal(err)
	}
	private := addServed(t, eng, "private.mkv", true)
	path, ok := eng.safeDataPath("private.mkv")
	if !ok {
		t.Fatal("no data path for the private torrent")
	}
	if err := os.WriteFile(path, []byte("data"), 0o600); err != nil {
		t.Fatal(err)
	}

	addServed(t, eng, "public.mkv", false)
	if isActive(eng, private) {
		t.Fatal("the oldest idle torrent was not evicted")
	}
	eventually(t, 5*time.Second, "private record and files deleted", func() bool {
		_, rec := eng.store.GetTorrent(private)
		_, err := os.Stat(path)
		return !rec && os.IsNotExist(err)
	})
}

// The active-torrent limit is for playback: a torrent that only seeds (by a
// keepSeed rule or by Share back) takes no slot and is never evicted, while
// idle playback torrents still are (decision 0001).
func TestSeedOnlyTorrentsTakeNoActiveSlot(t *testing.T) {
	limit := func(c *config.Settings) { c.Limits.MaxActiveTorrents = 1 }
	t.Run("keepSeed rule", func(t *testing.T) {
		var r config.Rule
		r.Match.Field, r.Match.Op, r.Match.Value = "name", "contains", "movie"
		r.Action, r.Seed = "keepSeed", &config.SeedTarget{MaxRatio: 5}
		s := newSeededWithRules(t, []config.Rule{r}, func(c *config.Settings) {
			c.Cache.Mode = "disk"
			limit(c)
		})
		testSeedOnlyTakesNoSlot(t, s)
	})
	t.Run("share back", func(t *testing.T) {
		s := newSeeded(t, func(c *config.Settings) {
			shareBack(0, 60)(c)
			limit(c)
		})
		s.play(t)
		m := s.managed(t, s.hash)
		eventually(t, 5*time.Second, "share back started", func() bool {
			m.mu.Lock()
			defer m.mu.Unlock()
			return m.shareBack
		})
		testSeedOnlyTakesNoSlot(t, s)
	})
}

func testSeedOnlyTakesNoSlot(t *testing.T, s *seeded) {
	t.Helper()
	first := addServed(t, s.eng, "first.mkv", false)
	if !s.active() || !isActive(s.eng, first) {
		t.Fatal("a seeding torrent took the only playback slot")
	}
	second := addServed(t, s.eng, "second.mkv", false)
	if !s.active() {
		t.Fatal("the active-torrent limit evicted a seeding torrent")
	}
	if isActive(s.eng, first) || !isActive(s.eng, second) {
		t.Fatal("the limit did not evict the oldest idle playback torrent")
	}
}

// With "count sharing torrents" on, a torrent that only seeds takes a slot.
// Past the limit idle playback torrents go first, then Share back ones; a
// torrent seeding by a rule (or as a private one) is never evicted, and the
// torrent being added never evicts itself.
func TestCountSeedingMakesSharingTorrentsTakeASlot(t *testing.T) {
	counting := func(c *config.Settings) {
		c.Limits.MaxActiveTorrents, c.Limits.CountSeeding = 1, true
	}
	t.Run("share back is evicted after playback torrents", func(t *testing.T) {
		s := newSeeded(t, func(c *config.Settings) {
			shareBack(0, 60)(c)
			counting(c)
			c.Limits.MaxActiveTorrents = 2
		})
		s.play(t)
		m := s.managed(t, s.hash)
		eventually(t, 5*time.Second, "share back started", func() bool {
			m.mu.Lock()
			defer m.mu.Unlock()
			return m.shareBack
		})
		first := addServed(t, s.eng, "first.mkv", false)
		if !s.active() || !isActive(s.eng, first) {
			t.Fatal("two torrents evicted under a limit of two")
		}
		second := addServed(t, s.eng, "second.mkv", false)
		if !s.active() || isActive(s.eng, first) || !isActive(s.eng, second) {
			t.Fatal("the idle playback torrent must go before the Share back one")
		}
		// Down to one slot: the playback torrent goes, then Share back.
		cfg := s.eng.store.Get()
		cfg.Limits.MaxActiveTorrents = 1
		if err := s.eng.store.Put(cfg); err != nil {
			t.Fatal(err)
		}
		third := addServed(t, s.eng, "third.mkv", false)
		if s.active() || isActive(s.eng, second) || !isActive(s.eng, third) {
			t.Fatalf("share back active=%v second=%v third=%v",
				s.active(), isActive(s.eng, second), isActive(s.eng, third))
		}
	})
	t.Run("keepSeed rule is never evicted and the new torrent stays", func(t *testing.T) {
		var r config.Rule
		r.Match.Field, r.Match.Op, r.Match.Value = "name", "contains", "movie"
		r.Action, r.Seed = "keepSeed", &config.SeedTarget{MaxRatio: 5}
		s := newSeededWithRules(t, []config.Rule{r}, func(c *config.Settings) {
			c.Cache.Mode = "disk"
			counting(c)
		})
		first := addServed(t, s.eng, "first.mkv", false)
		if !s.active() {
			t.Fatal("the limit evicted a torrent seeding by a rule")
		}
		if !isActive(s.eng, first) {
			t.Fatal("the torrent being added evicted itself")
		}
		second := addServed(t, s.eng, "second.mkv", false)
		if !s.active() || isActive(s.eng, first) || !isActive(s.eng, second) {
			t.Fatal("the limit did not evict the oldest idle playback torrent")
		}
	})
}
