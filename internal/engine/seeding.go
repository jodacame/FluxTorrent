package engine

// keepSeed enforcement (SPEC §6.4).
//
// A `keepSeed` rule means: download the whole torrent, save it (disk mode), and
// keep sharing it until a ratio OR a time target is reached, then drop it. This
// file holds the background enforcer that:
//   - tracks uploaded/downloaded bytes (accumulated across restarts via bbolt),
//   - starts the seed timer when the torrent reaches 100%,
//   - drops the torrent once `maxRatio` OR `maxMinutes` is met (OR semantics),
//   - and resumes keepSeed torrents on startup so sharing survives restarts.
//
// Everything else (the default) streams in RAM and is dropped after playback —
// no rule needed for those, exactly as intended.

import (
	"context"
	"log"
	"time"

	"github.com/jodacame/fluxtorrent/internal/config"
)

const seedTickInterval = 20 * time.Second

// startSeedEnforcer launches the periodic keepSeed enforcement loop.
func (e *Engine) startSeedEnforcer() {
	go func() {
		t := time.NewTicker(seedTickInterval)
		defer t.Stop()
		for range t.C {
			e.enforceSeeding()
			e.reapIdle()
		}
	}()
}

// reapIdle drops torrents that have sat idle (no readers, not seeding) longer
// than the configured disconnect timeout (SPEC §6.3, 0 = off).
func (e *Engine) reapIdle() {
	timeout := e.store.Get().Net.DisconnectTimeoutSec
	if timeout <= 0 {
		return
	}
	cutoff := time.Now().Add(-time.Duration(timeout) * time.Second)
	deleteLeftovers := e.store.Get().Disk.DeleteAfterPlayback
	e.mu.Lock()
	type idleT struct {
		hash    string
		disk    bool
		private bool
	}
	var drop []idleT
	for h, m := range e.managed {
		m.mu.Lock()
		last := m.played
		if last.IsZero() {
			last = m.addedAt
		}
		idle := m.readers == 0 && !m.keepSeed && last.Before(cutoff)
		it := idleT{hash: h, disk: m.mode == "disk", private: m.private}
		m.mu.Unlock()
		if idle {
			drop = append(drop, it)
		}
	}
	e.mu.Unlock()
	for _, it := range drop {
		if it.disk && deleteLeftovers {
			log.Printf("disconnect-timeout: retiring idle torrent %s", it.hash)
			e.retire(it.hash, it.private)
		} else {
			log.Printf("disconnect-timeout: dropping idle torrent %s", it.hash)
			_ = e.Drop(it.hash)
		}
	}
}

// enforceSeeding checks every keepSeed torrent against its ratio/time target.
func (e *Engine) enforceSeeding() {
	e.mu.Lock()
	ms := make([]*managed, 0, len(e.managed))
	for _, m := range e.managed {
		if m.keepSeed {
			ms = append(ms, m)
		}
	}
	e.mu.Unlock()

	for _, m := range ms {
		if m.t.Info() == nil {
			continue
		}
		st := m.t.Stats()

		m.mu.Lock()
		// Complete the whole file for seeding ONLY while idle (no active stream).
		// During playback the reader must keep sequential, playhead-focused
		// priority so the player's buffer fills fast (DownloadAll would starve it).
		// Unless the torrent shares only what was played (decision 0001).
		if m.downloadAll && m.readers == 0 && !m.downloadAllSet {
			m.t.DownloadAll()
			m.downloadAllSet = true
		}
		totalDown := m.baseDown + st.ConnStats.BytesReadData.Int64()
		totalUp := m.baseUp + st.ConnStats.BytesWrittenData.Int64()
		complete := m.t.Length() > 0 && m.t.BytesCompleted() >= m.t.Length()
		if complete && m.seedStartedAt.IsZero() {
			m.seedStartedAt = time.Now() // sharing of the full content begins now
		}
		ratio := 0.0
		if totalDown > 0 {
			ratio = float64(totalUp) / float64(totalDown)
		}
		seedStarted := m.seedStartedAt
		clock := m.seedClockLocked()
		// A partial seeder never completes: its time counts from the last play.
		clockRunning := complete || !m.downloadAll
		sRatio, sMinutes := m.sRatio, m.sMinutes
		readers := m.readers
		m.mu.Unlock()

		// Persist accounting so ratio/time survive a restart (SPEC §8).
		e.updateSeedRecord(m.hash, totalUp, totalDown, seedStarted)

		met := false
		if sRatio > 0 && ratio >= sRatio {
			met = true
		}
		if sMinutes > 0 && clockRunning && time.Since(clock) >= time.Duration(sMinutes)*time.Minute {
			met = true
		}
		// Don't cut off an active viewer; act once the target is met and idle.
		if met && readers == 0 {
			if e.store.Get().Disk.DeleteAfterSeed {
				// Free the space: private → deleted now (it managed its own
				// window), public → kept for the grace window then removed.
				log.Printf("keepSeed target met for %s (ratio=%.2f) — cleaning up", m.hash, ratio)
				e.retire(m.hash, m.private)
			} else {
				log.Printf("keepSeed target met for %s (ratio=%.2f) — dropping", m.hash, ratio)
				e.clearKeepSeed(m.hash)
				_ = e.Drop(m.hash)
			}
		}
	}
}

// notePlayed persists the end of a playback: a torrent sharing only what was
// played counts its seed time from it, across restarts.
func (e *Engine) notePlayed(hash string) {
	now := time.Now().Unix()
	if _, err := e.store.UpdateTorrent(hash, func(r *config.TorrentRecord) { r.LastPlayedAt = now }); err != nil {
		log.Printf("record last playback of %s: %v", shortHash(hash), err)
	}
}

// updateSeedRecord persists the running ratio accounting for a torrent.
func (e *Engine) updateSeedRecord(hash string, up, down int64, started time.Time) {
	rec, ok := e.store.GetTorrent(hash)
	if !ok {
		return
	}
	rec.BytesUp, rec.BytesDown, rec.SeedStartedAt = up, down, rec0(started)
	_ = e.store.SaveTorrent(rec)
}

// clearKeepSeed removes the seed target so a restart won't resume seeding it.
func (e *Engine) clearKeepSeed(hash string) {
	rec, ok := e.store.GetTorrent(hash)
	if !ok {
		return
	}
	rec.SeedUntilRatio, rec.SeedUntilMinutes = 0, 0
	_ = e.store.SaveTorrent(rec)
}

// ResumeKeepSeed re-adds persisted keepSeed torrents on startup so sharing
// continues across restarts. Their disk data is re-verified and seeded.
func (e *Engine) ResumeKeepSeed(ctx context.Context) {
	recs, _ := e.store.Torrents()
	for _, r := range recs {
		if r.SeedUntilRatio <= 0 && r.SeedUntilMinutes <= 0 {
			continue // not a keepSeed torrent
		}
		actx, cancel := context.WithTimeout(ctx, 120*time.Second)
		if _, err := e.Add(actx, r.Link); err != nil {
			log.Printf("resume keepSeed %s: %v", r.Hash, err)
		}
		cancel()
	}
}
