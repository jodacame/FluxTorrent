package engine

import (
	"context"
	"errors"
	"io"
	"path"
	"time"

	"github.com/anacrolix/torrent"
)

// Streaming sentinel errors (mapped to HTTP status in the stream handler).
var (
	ErrNotFound = errors.New("torrent or file not found")
	ErrNoPeers  = errors.New("no peers found within the timeout")
	ErrNoMeta   = errors.New("torrent metadata not available")
	// ErrUnknownTorrent: the hash is neither active nor in the persisted records.
	ErrUnknownTorrent = errors.New("unknown torrent")
)

// StreamReader is a seekable, Range-friendly reader over one torrent file.
type StreamReader struct {
	io.ReadSeeker
	Name    string
	Length  int64
	ModTime time.Time
	OnWrite func(n int) // report bytes sent to the client (for live send-rate)
	closer  func()
}

// Close releases the reader and applies drop-after-playback policy.
func (s *StreamReader) Close() error { s.closer(); return nil }

// OpenStream returns a reader for file `index`, waking the torrent if idle.
// reqStart is the requested Range start, used for RAM single-reader gating
// (SPEC §6.1, §9). client identifies the consuming player (shown in the UI).
// It blocks until the first bytes are reachable or the no-peers timeout (504).
func (e *Engine) OpenStream(ctx context.Context, hash string, index int, reqStart int64, client StreamClient) (*StreamReader, error) {
	sr, err := e.openStream(ctx, hash, index, reqStart, client)
	if errors.Is(err, errSessionGone) {
		// The session was released between Ensure and registering the
		// reader; Ensure now waits for that release and wakes a fresh one.
		sr, err = e.openStream(ctx, hash, index, reqStart, client)
	}
	if errors.Is(err, errSessionGone) {
		err = ErrNotFound
	}
	return sr, err
}

// errSessionGone: the session Ensure returned was released before a reader
// could register on it.
var errSessionGone = errors.New("torrent session released")

func (e *Engine) openStream(ctx context.Context, hash string, index int, reqStart int64, client StreamClient) (*StreamReader, error) {
	m, err := e.Ensure(ctx, hash)
	if errors.Is(err, ErrNoMeta) {
		return nil, ErrNoMeta
	}
	if err != nil {
		return nil, ErrNotFound
	}
	if m.t.Info() == nil {
		select {
		case <-m.t.GotInfo():
		case <-ctx.Done():
			return nil, ErrNoMeta
		}
	}
	files := m.t.Files()
	if index < 0 || index >= len(files) {
		return nil, ErrNotFound
	}
	file := files[index]

	cfg := e.store.Get()
	readahead := int64(cfg.Cache.ReadaheadMB) << 20

	// Concurrent readers are allowed in every mode. Real players (AVPlayer, VLC,
	// Infuse…) routinely open several Range connections at once — e.g. one for the
	// MP4 `moov` atom at the tail and one for sequential playback at the head — so
	// rejecting the second reader would break playback (and TorrServer/Stremio
	// compatibility). The bounded RAM ring buffer still caps total memory; extra
	// distant read heads just cause LRU eviction churn, never a hard failure.
	m.mu.Lock()
	if m.dropped || m.releasing {
		m.mu.Unlock()
		return nil, errSessionGone
	}
	m.readers++
	m.cancelReleaseLocked()
	m.readHead = reqStart
	m.played = time.Now()
	m.mu.Unlock()

	// Register the consuming player (shown in the UI; SPEC §11b).
	client.FileIndex = index
	client.File = file.DisplayPath()
	client.Since = time.Now().Unix()
	clientID := m.addClient(client)

	r := file.NewReader()
	r.SetReadahead(readahead)
	if reqStart > 0 {
		if _, err := r.Seek(reqStart, io.SeekStart); err != nil {
			m.removeClient(clientID)
			e.closeReader(m, r)
			return nil, err
		}
	}

	// No-peers timeout (SPEC §9): wait for the first byte to be reachable.
	if err := e.waitFirstByte(ctx, m, r, reqStart, cfg.NoPeersTimeoutSec); err != nil {
		m.removeClient(clientID)
		e.closeReader(m, r)
		return nil, err
	}

	sr := &StreamReader{
		ReadSeeker: r,
		Name:       file.DisplayPath(),
		Length:     file.Length(),
		ModTime:    m.addedAt,
		OnWrite:    func(n int) { m.addSent(clientID, n) },
		closer: func() {
			m.removeClient(clientID)
			e.closeReader(m, r)
		},
	}
	return sr, nil
}

// FileSpan places one file inside its torrent's data.
type FileSpan struct {
	Name   string // base name
	Path   string // display path inside the torrent
	Length int64
	Offset int64 // byte offset of the file within the torrent
}

// FileSpans lists the files of an active torrent with their offsets. It never
// wakes a dropped torrent: ok is false when hash is not active or has no
// metadata yet.
func (e *Engine) FileSpans(hash string) (spans []FileSpan, ok bool) {
	m, ok := e.activeWithInfo(hash)
	if !ok {
		return nil, false
	}
	files := m.t.Files()
	spans = make([]FileSpan, len(files))
	for i, f := range files {
		spans[i] = FileSpan{Name: path.Base(f.DisplayPath()), Path: f.DisplayPath(), Length: f.Length(), Offset: f.Offset()}
	}
	return spans, true
}

// FileCompleted returns how many bytes of one file of an active torrent are
// verified. Like FileSpans it never wakes a dropped torrent.
func (e *Engine) FileCompleted(hash string, index int) (int64, bool) {
	m, ok := e.activeWithInfo(hash)
	if !ok {
		return 0, false
	}
	files := m.t.Files()
	if index < 0 || index >= len(files) {
		return 0, false
	}
	return files[index].BytesCompleted(), true
}

func (e *Engine) activeWithInfo(hash string) (*managed, bool) {
	e.mu.Lock()
	m, ok := e.managed[hash]
	e.mu.Unlock()
	if !ok || m.t.Info() == nil {
		return nil, false
	}
	return m, true
}

// FileMeta is what a HEAD request needs to describe a file: no data involved.
type FileMeta struct {
	Name    string
	Length  int64
	ModTime time.Time
}

// FileInfo describes one file of a torrent without opening a reader: it wakes
// the torrent if needed and waits (bounded by ctx) for its metadata only. It
// never registers a player, moves the read head or changes piece priorities,
// so a HEAD probe cannot disturb a playback in progress.
func (e *Engine) FileInfo(ctx context.Context, hash string, index int) (FileMeta, error) {
	m, err := e.Ensure(ctx, hash)
	if errors.Is(err, ErrNoMeta) {
		return FileMeta{}, ErrNoMeta
	}
	if err != nil {
		return FileMeta{}, ErrNotFound
	}
	if m.t.Info() == nil {
		select {
		case <-m.t.GotInfo():
		case <-ctx.Done():
			return FileMeta{}, ErrNoMeta
		}
	}
	files := m.t.Files()
	if index < 0 || index >= len(files) {
		return FileMeta{}, ErrNotFound
	}
	f := files[index]
	return FileMeta{Name: f.DisplayPath(), Length: f.Length(), ModTime: m.addedAt}, nil
}

// waitFirstByte blocks until the byte at reqStart is available or the no-peers
// timeout elapses with zero peers.
//
// The reader keeps the context of its last read for every later read (anacrolix
// ≥ 1.62), so the bounded probe context must never stay on it: whatever
// happens, the reader leaves here bound to ctx, the request's context. Leaving
// it on the cancelled probe context made every read that had to wait for the
// next piece fail at once, cutting responses at the first piece boundary.
func (e *Engine) waitFirstByte(ctx context.Context, m *managed, r torrent.Reader, _ int64, timeoutSec int) error {
	deadline := time.Now().Add(time.Duration(timeoutSec) * time.Second)
	rctx, cancel := context.WithDeadline(ctx, deadline)
	defer cancel()
	defer r.SetContext(ctx)

	r.SetContext(rctx)
	done := make(chan error, 1)
	go func() {
		buf := make([]byte, 1)
		_, err := r.Read(buf)
		if err == nil || errors.Is(err, io.EOF) {
			// rewind the one byte we peeked
			_, _ = r.Seek(-1, io.SeekCurrent)
		}
		done <- err
	}()

	select {
	case err := <-done:
		if err != nil && !errors.Is(err, io.EOF) {
			if m.t.Stats().TotalPeers == 0 {
				return ErrNoPeers
			}
			return err
		}
		return nil
	case <-rctx.Done():
		// The probe read ends promptly now that rctx is done; wait for it so the
		// reader (not safe for concurrent use) is never read from twice at once.
		<-done
		if m.t.Stats().TotalPeers == 0 {
			return ErrNoPeers
		}
		return nil // peers exist, let the stream proceed
	}
}

func (e *Engine) closeReader(m *managed, r torrent.Reader) {
	_ = r.Close()
	e.releaseReader(m)
}

// releaseReader undoes one reader registration: shared by torrent readers and
// the direct-from-disk path so drop-after-playback/keepSeed logic sees both.
//
// When the last reader leaves, the release waits Settings.ReleaseDelaySec:
// players close and reopen connections on every seek or reconnect, and
// releasing at once threw away the cache and the peers each time. A reader that
// comes back within the delay cancels it (cancelReleaseLocked).
func (e *Engine) releaseReader(m *managed) {
	delay := time.Duration(e.store.Get().ReleaseDelaySec) * time.Second
	m.mu.Lock()
	if m.readers > 0 {
		m.readers--
	}
	last := m.readers == 0
	var gen uint64
	var endedAt time.Time
	if last {
		// The playback ends now: Share back and partial seeding count their
		// time from here, not from when the stream opened (decision 0001).
		endedAt = time.Now()
		m.played = endedAt
		m.cancelReleaseLocked()
		gen = m.releaseGen
		if delay > 0 {
			m.releaseTimer = time.AfterFunc(delay, func() { e.release(m, gen) })
		}
	}
	m.mu.Unlock()
	if last {
		e.notePlayed(m.hash, endedAt)
		e.startShareBack(m)
	}
	if last && delay <= 0 {
		e.release(m, gen)
	}
}

// cancelReleaseLocked cancels a pending release. Caller holds m.mu.
func (m *managed) cancelReleaseLocked() {
	m.releaseGen++
	if m.releaseTimer != nil {
		m.releaseTimer.Stop()
		m.releaseTimer = nil
	}
}

// release applies drop-after-playback (RAM) or delete-after-playback (disk) to
// a session nobody reads any more. gen identifies the release: a reader that
// came back, or a newer release, makes it stale.
//
// It runs under the per-hash lock, and decides and commits (releasing) under
// m.mu, so no Add can adopt the session meanwhile and a reader that got it
// from Ensure just before is turned away (errSessionGone) and retries on a
// fresh one. A session already dropped by someone else (an explicit drop, the
// active-torrent limit) still gets its disk clean-up, unless the hash now
// belongs to a newer session of the torrent.
func (e *Engine) release(m *managed, gen uint64) {
	if e.closed.Load() {
		return
	}
	unlock := e.lockHash(m.hash)
	defer unlock()
	if e.closed.Load() {
		return
	}

	e.mu.Lock()
	cur, active := e.managed[m.hash]
	e.mu.Unlock()
	if active && cur != m {
		return // a newer session owns the hash
	}

	cfg := e.store.Get()
	m.mu.Lock()
	if m.readers > 0 || m.releaseGen != gen {
		m.mu.Unlock()
		return
	}
	m.releaseTimer = nil
	disk := m.mode == "disk"
	// keepSeed / global seeding retains it — the seed enforcer disposes of it
	// once its target is met.
	dispose := !m.keepSeed && !cfg.Seed.Enabled &&
		((disk && cfg.Disk.DeleteAfterPlayback) || (!disk && cfg.Seed.DropAfterPlayback))
	if dispose {
		m.releasing = true
	}
	m.mu.Unlock()
	if !dispose {
		return
	}

	if active {
		e.mu.Lock()
		delete(e.managed, m.hash)
		e.mu.Unlock()
		e.dropManaged(m)
	}
	if disk {
		// Disk leftover: public content keeps a grace window for a returning
		// viewer; private content is deleted at once (its tracker's ratio/time
		// already served as the window).
		if m.private {
			e.deleteLocked(m.hash, true)
		} else {
			e.markPendingDelete(m.hash)
		}
	}
}
