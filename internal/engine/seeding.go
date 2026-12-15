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
		idle := m.readers == 0 && (!m.keepSeed || m.shareBack) && last.Before(cutoff)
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

// startShareBack turns a torrent nobody watches any more into a Share back
// seeder (Settings -> Sharing -> Share back, disk mode): it keeps sharing what
// it has, never downloads the rest, until the ratio or the time since the last
// playback is reached (decision 0001). It starts when the last stream closes,
// so a client's explicit drop right after no longer ends the sharing.
func (e *Engine) startShareBack(m *managed) {
	cfg := e.store.Get()
	if !cfg.Seed.Enabled {
		return
	}
	m.mu.Lock()
	if m.keepSeed || m.mode != "disk" || m.dropped || m.releasing {
		m.mu.Unlock()
		return
	}
	m.keepSeed, m.shareBack, m.downloadAll = true, true, false
	m.sRatio, m.sMinutes = cfg.Seed.MaxRatio, cfg.Seed.MaxMinutes
	m.mu.Unlock()
	_, err := e.store.UpdateTorrent(m.hash, func(r *config.TorrentRecord) {
		r.Seeding, r.ShareBack = true, true
		r.SeedUntilRatio, r.SeedUntilMinutes = cfg.Seed.MaxRatio, cfg.Seed.MaxMinutes
	})
	if err != nil {
		log.Printf("share back %s: %v", shortHash(m.hash), err)
	}
	// A drop that raced this write already cleared the record (endShareBack
	// runs after the drop is marked): clear it again so a restart does not
	// bring back what the client dropped.
	m.mu.Lock()
	dropped := m.dropped
	m.mu.Unlock()
	if dropped {
		e.endShareBack(m)
	}
}

// endShareBack forgets that a dropped torrent was sharing by Share back, so a
// restart does not bring it back. Close keeps it: that is a restart.
func (e *Engine) endShareBack(m *managed) {
	m.mu.Lock()
	sb := m.shareBack
	m.mu.Unlock()
	if !sb {
		return
	}
	// The targets go too: records from before the Seeding flag resume by them.
	_, err := e.store.UpdateTorrent(m.hash, func(r *config.TorrentRecord) {
		r.Seeding, r.ShareBack = false, false
		r.SeedUntilRatio, r.SeedUntilMinutes = 0, 0
	})
	if err != nil {
		log.Printf("end share back %s: %v", shortHash(m.hash), err)
	}
}

// notePlayed persists the end of a playback: a torrent sharing only what was
// played counts its seed time from it, across restarts.
func (e *Engine) notePlayed(hash string, at time.Time) {
	if _, err := e.store.UpdateTorrent(hash, func(r *config.TorrentRecord) { r.LastPlayedAt = at.Unix() }); err != nil {
		log.Printf("record last playback of %s: %v", shortHash(hash), err)
	}
}

// updateSeedRecord persists the running ratio accounting for a torrent.
func (e *Engine) updateSeedRecord(hash string, up, down int64, started time.Time) {
	_, err := e.store.UpdateTorrent(hash, func(r *config.TorrentRecord) {
		r.BytesUp, r.BytesDown, r.SeedStartedAt = up, down, rec0(started)
	})
	if err != nil {
		log.Printf("seed accounting of %s: %v", shortHash(hash), err)
	}
}

// clearKeepSeed removes the seed target so a restart won't resume seeding it.
func (e *Engine) clearKeepSeed(hash string) {
	_, err := e.store.UpdateTorrent(hash, func(r *config.TorrentRecord) {
		r.SeedUntilRatio, r.SeedUntilMinutes = 0, 0
		r.Seeding, r.ShareBack = false, false
	})
	if err != nil {
		log.Printf("end seeding of %s: %v", shortHash(hash), err)
	}
}

// ResumeKeepSeed re-adds persisted keepSeed torrents on startup so sharing
// continues across restarts. Their disk data is re-verified and seeded.
func (e *Engine) ResumeKeepSeed(ctx context.Context) {
	recs, _ := e.store.Torrents()
	shareBackOn := e.store.Get().Seed.Enabled
	for _, r := range recs {
		// Records written before the Seeding flag carry only their targets.
		if !r.Seeding && r.SeedUntilRatio <= 0 && r.SeedUntilMinutes <= 0 {
			continue // not seeding
		}
		if r.PendingDeleteAt > 0 {
			continue // on its way out
		}
		if r.ShareBack && !shareBackOn {
			// Share back was turned off meanwhile: stop, and clean up as a
			// normal release would.
			e.markPendingDelete(r.Hash)
			continue
		}
		actx, cancel := context.WithTimeout(ctx, 120*time.Second)
		if _, err := e.Add(actx, r.Link); err != nil {
			log.Printf("resume keepSeed %s: %v", r.Hash, err)
		}
		cancel()
	}
}
