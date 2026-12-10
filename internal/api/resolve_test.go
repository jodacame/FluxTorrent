package api

import (
	"context"
	"errors"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/anacrolix/torrent/bencode"
	"github.com/anacrolix/torrent/metainfo"

	"github.com/jodacame/fluxtorrent/internal/config"
	"github.com/jodacame/fluxtorrent/internal/engine"
)

// newEngineServer builds a Server over a real engine with networking off.
func newEngineServer(t *testing.T) *Server {
	t.Helper()
	store, err := config.Open(filepath.Join(t.TempDir(), "test.db"))
	if err != nil {
		t.Fatal(err)
	}
	cfg := store.Get()
	// Own BitTorrent port: test packages run in parallel and the default
	// (42069) would collide.
	cfg.Net.DHT, cfg.Net.BTPort = false, freeTCPPort(t)
	cfg.Cache.Mode, cfg.Cache.SizeMB, cfg.Cache.Path = "ram", 64, t.TempDir()
	cfg.Compressed.Reject = false
	if err := store.Put(cfg); err != nil {
		t.Fatal(err)
	}
	eng, err := engine.New(store)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { eng.Close(); _ = store.Close() })
	return &Server{eng: eng, store: store, auth: newTestAuth("")}
}

func freeTCPPort(t *testing.T) int {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	return ln.Addr().(*net.TCPAddr).Port
}

// serveTestTorrent serves a small .torrent over HTTP and returns its URL.
func serveTestTorrent(t *testing.T) string {
	t.Helper()
	payload := filepath.Join(t.TempDir(), "movie.mkv")
	if err := os.WriteFile(payload, make([]byte, 512<<10), 0o600); err != nil {
		t.Fatal(err)
	}
	info := metainfo.Info{PieceLength: 256 << 10}
	if err := info.BuildFromFilePath(payload); err != nil {
		t.Fatal(err)
	}
	infoBytes, err := bencode.Marshal(info)
	if err != nil {
		t.Fatal(err)
	}
	raw, err := bencode.Marshal(metainfo.MetaInfo{InfoBytes: infoBytes})
	if err != nil {
		t.Fatal(err)
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { _, _ = w.Write(raw) }))
	t.Cleanup(srv.Close)
	return srv.URL
}

func TestEnsureActiveWakesKnownTorrentFromItsRecord(t *testing.T) {
	s := newEngineServer(t)
	link := serveTestTorrent(t)
	ctx := context.Background()

	res, err := s.eng.Add(ctx, link)
	if err != nil {
		t.Fatal(err)
	}
	if err := s.eng.Drop(res.Hash); err != nil {
		t.Fatal(err)
	}

	// Upper-case, as some clients send it: resolved and lower-cased.
	hash, err := s.ensureActive(ctx, strings.ToUpper(res.Hash))
	if err != nil {
		t.Fatalf("known torrent must wake from its stored link: %v", err)
	}
	if hash != res.Hash {
		t.Errorf("hash = %q, want %q", hash, res.Hash)
	}
	if _, ok := s.eng.Get(hash); !ok {
		t.Error("torrent should be active again")
	}
	if rec, _ := s.store.GetTorrent(hash); rec.Link != link {
		t.Errorf("stored link changed to %q", rec.Link)
	}
}

func TestEnsureActiveUnknownHashIsAdded(t *testing.T) {
	s := newEngineServer(t)
	const hash = "dd8255ecdc7ca55fb0bbf81323d87062db1f6d1c"
	// No DHT here, so metadata never arrives: the call must try to add it and
	// fail on time, not report "unknown".
	ctx, cancel := context.WithTimeout(context.Background(), 300*time.Millisecond)
	defer cancel()
	_, err := s.ensureActive(ctx, hash)
	if err == nil || errors.Is(err, engine.ErrUnknownTorrent) {
		t.Fatalf("an unknown hash must be added by hash, got %v", err)
	}
	if !strings.Contains(err.Error(), "metadata") {
		t.Errorf("want a metadata timeout, got %v", err)
	}
}
