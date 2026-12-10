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
)

// A stream must deliver every byte across piece boundaries, fetched from a real
// peer. Guards the reader-context regression of the anacrolix upgrade, where a
// response was cut at the end of the first piece.
func TestStreamReadsAcrossPiecesFromAPeer(t *testing.T) {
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

	// Seeder: a second client holding the complete file.
	sc := torrent.NewDefaultClientConfig()
	sc.Seed, sc.NoDHT, sc.ListenPort = true, true, 0
	sc.DefaultStorage = storage.NewFile(seedDir)
	seeder, err := torrent.NewClient(sc)
	if err != nil {
		t.Fatal(err)
	}
	defer seeder.Close()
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
	defer srv.Close()

	eng := newTestEngine(t)
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	res, err := eng.Add(ctx, srv.URL)
	if err != nil {
		t.Fatalf("add: %v", err)
	}
	eng.mu.Lock()
	m := eng.managed[res.Hash]
	eng.mu.Unlock()
	m.t.AddClientPeer(seeder)

	sr, err := eng.OpenStream(ctx, res.Hash, 0, 0, StreamClient{Addr: "test"})
	if err != nil {
		t.Fatalf("open stream: %v", err)
	}
	defer sr.Close()
	got, err := io.ReadAll(sr)
	if err != nil {
		t.Fatalf("read: %v (got %d of %d bytes)", err, len(got), len(payload))
	}
	if !bytes.Equal(got, payload) {
		t.Fatalf("got %d bytes, want %d identical bytes", len(got), len(payload))
	}
}
