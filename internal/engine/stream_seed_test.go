package engine

import (
	"bytes"
	"context"
	"crypto/rand"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/anacrolix/torrent"
	"github.com/anacrolix/torrent/bencode"
	"github.com/anacrolix/torrent/metainfo"
	"github.com/anacrolix/torrent/storage"

	"github.com/jodacame/fluxtorrent/internal/config"
)

// seeded is an engine streaming from a real in-process seeder of one file.
type seeded struct {
	eng     *Engine
	hash    string
	payload []byte
	seeder  *torrent.Client
	link    string // .torrent URL, for re-adding after a drop
}

// newSeeded starts a seeder holding a random multi-piece file, publishes its
// .torrent over HTTP and adds it to a test engine. tune adjusts the engine's
// settings before the add.
func newSeeded(t *testing.T, tune func(*config.Settings)) *seeded {
	t.Helper()
	return newSeededWithRules(t, nil, tune)
}

// newSeededWithRules is newSeeded with rules stored before the add.
func newSeededWithRules(t *testing.T, rules []config.Rule, tune func(*config.Settings)) *seeded {
	t.Helper()
	const pieceLen = 32 << 10
	payload := make([]byte, 5*pieceLen+1234)
	if _, err := rand.Read(payload); err != nil {
		t.Fatal(err)
	}
	seedDir := t.TempDir()
	if err := os.WriteFile(filepath.Join(seedDir, "movie.mkv"), payload, 0o600); err != nil {
		t.Fatal(err)
	}
	info := metainfo.Info{PieceLength: pieceLen}
	if err := info.BuildFromFilePath(filepath.Join(seedDir, "movie.mkv")); err != nil {
		t.Fatal(err)
	}
	infoBytes, err := bencode.Marshal(info)
	if err != nil {
		t.Fatal(err)
	}
	mi := &metainfo.MetaInfo{InfoBytes: infoBytes}

	sc := torrent.NewDefaultClientConfig()
	sc.Seed, sc.NoDHT, sc.ListenPort = true, true, 0
	sc.DefaultStorage = storage.NewFile(seedDir)
	seeder, err := torrent.NewClient(sc)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { seeder.Close() })
	st, err := seeder.AddTorrent(mi)
	if err != nil {
		t.Fatal(err)
	}
	if err := st.VerifyDataContext(context.Background()); err != nil {
		t.Fatal(err)
	}

	raw, err := bencode.Marshal(mi)
	if err != nil {
		t.Fatal(err)
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { _, _ = w.Write(raw) }))
	t.Cleanup(srv.Close)

	eng := newTestEngine(t)
	if tune != nil {
		cfg := eng.store.Get()
		tune(&cfg)
		if err := eng.store.Put(cfg); err != nil {
			t.Fatal(err)
		}
	}
	if rules != nil {
		if err := eng.store.PutRules(rules); err != nil {
			t.Fatal(err)
		}
	}
	s := &seeded{eng: eng, payload: payload, seeder: seeder, link: srv.URL}
	s.hash = s.add(t)
	return s
}

// add (re-)adds the torrent and connects the seeder to it.
func (s *seeded) add(t *testing.T) string {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	res, err := s.eng.Add(ctx, s.link)
	if err != nil {
		t.Fatalf("add: %v", err)
	}
	s.managed(t, res.Hash).t.AddClientPeer(s.seeder)
	return res.Hash
}

func (s *seeded) managed(t *testing.T, hash string) *managed {
	t.Helper()
	s.eng.mu.Lock()
	defer s.eng.mu.Unlock()
	m := s.eng.managed[hash]
	if m == nil {
		t.Fatalf("torrent %s is not active", hash)
	}
	return m
}

func (s *seeded) active() bool {
	_, ok := s.eng.Get(s.hash)
	return ok
}

// play opens a stream, reads it whole and closes it, as a player does.
func (s *seeded) play(t *testing.T) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	sr, err := s.eng.OpenStream(ctx, s.hash, 0, 0, StreamClient{Addr: "test"})
	if err != nil {
		t.Fatalf("open stream: %v", err)
	}
	got, err := io.ReadAll(sr)
	_ = sr.Close()
	if err != nil {
		t.Fatalf("read: %v (got %d of %d bytes)", err, len(got), len(s.payload))
	}
	if !bytes.Equal(got, s.payload) {
		t.Fatalf("got %d bytes, want %d identical bytes", len(got), len(s.payload))
	}
}

// eventually polls cond until it holds or the deadline passes.
func eventually(t *testing.T, within time.Duration, what string, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(within)
	for !cond() {
		if time.Now().After(deadline) {
			t.Fatalf("timed out after %s waiting for: %s", within, what)
		}
		time.Sleep(20 * time.Millisecond)
	}
}

func releaseDelay(sec int) func(*config.Settings) {
	return func(c *config.Settings) { c.ReleaseDelaySec = sec }
}

// A stream must deliver every byte across piece boundaries, fetched from a real
// peer. Guards the reader-context regression of the anacrolix upgrade, where a
// response was cut at the end of the first piece.
func TestStreamReadsAcrossPiecesFromAPeer(t *testing.T) {
	s := newSeeded(t, nil)
	s.play(t)
}

func TestReleaseWaitsForTheDelay(t *testing.T) {
	s := newSeeded(t, releaseDelay(1))
	s.play(t)
	if !s.active() {
		t.Fatal("released as soon as the stream closed; want it kept for the delay")
	}
	eventually(t, 5*time.Second, "release after the delay", func() bool { return !s.active() })
}

func TestReturningReaderCancelsTheRelease(t *testing.T) {
	s := newSeeded(t, releaseDelay(1))
	m := s.managed(t, s.hash)
	s.play(t)
	s.play(t) // a seek: new connection inside the delay, same session
	if got := s.managed(t, s.hash); got != m {
		t.Fatal("the returning reader got a new session; want the cached one")
	}
	time.Sleep(700 * time.Millisecond) // past the first close's delay, not the second's
	if !s.active() {
		t.Fatal("the first close's release fired although a reader came back")
	}
	eventually(t, 5*time.Second, "release after the last close", func() bool { return !s.active() })
}

func TestZeroDelayReleasesAtOnce(t *testing.T) {
	s := newSeeded(t, releaseDelay(0))
	s.play(t)
	if s.active() {
		t.Fatal("still active with a zero delay; want the old release-at-once")
	}
}

// An explicit drop (TorrServer "drop", what a client sends when the viewer
// stops) must not wait for the delay, and the old pending release must not
// touch a later session of the same torrent.
func TestExplicitDropIsImmediateAndOldReleaseSparesANewSession(t *testing.T) {
	s := newSeeded(t, releaseDelay(1))
	s.play(t)
	if err := s.eng.Drop(s.hash); err != nil {
		t.Fatal(err)
	}
	if s.active() {
		t.Fatal("explicit drop waited for the release delay")
	}
	s.add(t)
	fresh := s.managed(t, s.hash)
	time.Sleep(1500 * time.Millisecond) // the first session's timer has fired
	if got, ok := s.eng.Get(s.hash); !ok || got == nil {
		t.Fatal("the old session's pending release dropped the new session")
	}
	if s.managed(t, s.hash) != fresh {
		t.Fatal("the new session was replaced")
	}
}

// A reader that got the session from Ensure just as its release committed is
// turned away and lands on a fresh session instead of a dropped torrent.
func TestReaderRacingACommittedReleaseGetsAFreshSession(t *testing.T) {
	s := newSeeded(t, releaseDelay(60))
	old := s.managed(t, s.hash)

	// Do what release does, holding the per-hash lock: commit, then drop.
	unlock := s.eng.lockHash(s.hash)
	old.mu.Lock()
	old.releasing = true
	old.mu.Unlock()
	go func() {
		time.Sleep(200 * time.Millisecond)
		s.eng.mu.Lock()
		delete(s.eng.managed, s.hash)
		s.eng.mu.Unlock()
		s.eng.dropManaged(old)
		unlock()
		// The fresh session has no tracker in this test: hand it the seeder.
		for i := 0; i < 500; i++ {
			s.eng.mu.Lock()
			m := s.eng.managed[s.hash]
			s.eng.mu.Unlock()
			if m != nil && m != old {
				m.t.AddClientPeer(s.seeder)
				return
			}
			time.Sleep(10 * time.Millisecond)
		}
	}()

	s.play(t)
	if s.managed(t, s.hash) == old {
		t.Fatal("the reader registered on the released session")
	}
}

// A TorrServer client stopping in disk mode: the player closes its connection, then the
// client sends an explicit drop. The drop is immediate and the files are still
// scheduled for deletion once the delay elapses, as when release was instant.
func TestExplicitDropInDiskModeStillSchedulesDeletion(t *testing.T) {
	s := newSeeded(t, func(c *config.Settings) {
		c.ReleaseDelaySec = 1
		c.Cache.Mode = "disk"
		c.Disk.DeleteAfterPlayback = true
	})
	s.play(t)
	if err := s.eng.Drop(s.hash); err != nil {
		t.Fatal(err)
	}
	if s.active() {
		t.Fatal("explicit drop waited for the release delay")
	}
	eventually(t, 5*time.Second, "deletion scheduled after the delay", func() bool {
		rec, ok := s.eng.store.GetTorrent(s.hash)
		return ok && rec.PendingDeleteAt > 0
	})
}

// A release still pending at shutdown does nothing afterwards.
func TestCloseWithAPendingReleaseIsQuiet(t *testing.T) {
	s := newSeeded(t, func(c *config.Settings) {
		c.ReleaseDelaySec = 1
		c.Cache.Mode = "disk"
		c.Disk.DeleteAfterPlayback = true
	})
	s.play(t)
	s.eng.Close()
	time.Sleep(1500 * time.Millisecond) // past the delay
	if rec, ok := s.eng.store.GetTorrent(s.hash); ok && rec.PendingDeleteAt > 0 {
		t.Fatal("a release ran after Close")
	}
}
