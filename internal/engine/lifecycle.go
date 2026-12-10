package engine

// Torrent lifecycle safety.
//
// anacrolix hands out the *same* *torrent.Torrent for an infohash the client
// already knows, and its Drop() panics with "already closed" when the torrent
// was disposed of before ("it's always safe to do this" only holds for the
// first call). Two things follow, and this file provides both:
//
//   - Add, Drop and Delete must be serialized per infohash. Drop removes the
//     entry from e.managed, releases e.mu and only then closes the torrent; an
//     Add for that hash landing inside that window finds nothing in the map,
//     calls AddTorrentSpec, and gets back the very torrent that is about to be
//     closed — registering a dead torrent in e.managed, which panics the next
//     time anything sweeps it (the active-torrent limit, shutdown, a later
//     drop). Clients that add, drop and stream the same hash within seconds hit
//     this routinely, since streaming re-adds through Ensure.
//   - Every disposal must be idempotent, so the paths that legitimately race
//     (drop-after-playback, the seed enforcer, the active-torrent limit,
//     shutdown) can never call Drop twice on one torrent.

import "context"

// markDropped reports whether this call is the first to dispose of the torrent,
// so only one caller ever reaches torrent.Drop().
func (m *managed) markDropped() bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.dropped {
		return false
	}
	m.dropped = true
	return true
}

// gone reports whether this session was dropped or is being released, so it
// must not take new readers.
func (m *managed) gone() bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.dropped || m.releasing
}

// dropManaged releases a managed torrent's peers and cache exactly once.
func (e *Engine) dropManaged(m *managed) {
	if m.markDropped() {
		m.t.Drop()
	}
}

// lockHash serializes lifecycle operations (add/drop/delete) for one infohash
// and returns the release function. Locks are reference-counted so the map does
// not grow with every torrent ever seen.
//
// Ordering: take this before e.mu, never the reverse. Callers already holding
// e.mu (enforceActiveLimitLocked, Close) must not take it — they rely on
// dropManaged's idempotency instead.
func (e *Engine) lockHash(hash string) func() {
	e.hashMu.Lock()
	l, ok := e.hashLocks[hash]
	if !ok {
		l = &hashLock{sem: make(chan struct{}, 1)}
		e.hashLocks[hash] = l
	}
	l.refs++
	e.hashMu.Unlock()

	l.sem <- struct{}{}
	return func() {
		<-l.sem
		e.hashMu.Lock()
		if l.refs--; l.refs == 0 {
			delete(e.hashLocks, hash)
		}
		e.hashMu.Unlock()
	}
}

// hashLock is a per-infohash mutex with a waiter count. It is a one-slot
// channel rather than a sync.Mutex so a reader can wait for it with a deadline
// (waitHashIdle).
type hashLock struct {
	sem  chan struct{}
	refs int
}

// waitHashIdle waits, within ctx, until no add/drop/delete of hash is running.
// It reports whether one was running (and has finished): an Add registers its
// torrent only once the metadata is in, so a stream request arriving during it
// must wait for it instead of answering "unknown torrent".
func (e *Engine) waitHashIdle(ctx context.Context, hash string) (waited bool, err error) {
	e.hashMu.Lock()
	l, ok := e.hashLocks[hash]
	if ok {
		l.refs++ // keep the entry alive while we wait on it
	}
	e.hashMu.Unlock()
	if !ok {
		return false, nil
	}
	defer func() {
		e.hashMu.Lock()
		if l.refs--; l.refs == 0 {
			delete(e.hashLocks, hash)
		}
		e.hashMu.Unlock()
	}()
	select {
	case l.sem <- struct{}{}:
		<-l.sem
		return true, nil
	case <-ctx.Done():
		return true, ctx.Err()
	}
}
