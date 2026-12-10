package engine

import (
	"context"
	"crypto/rand"
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"github.com/anacrolix/torrent"
	"github.com/anacrolix/torrent/bencode"
	"github.com/anacrolix/torrent/metainfo"
	"github.com/anacrolix/torrent/storage"

	"github.com/jodacame/fluxtorrent/internal/config"
)

// Closed local ports: the engine may try to announce, nothing answers.
var testTrackers = []string{"udp://127.0.0.1:1/announce", "http://127.0.0.1:1/announce"}

const ownTracker = "http://127.0.0.2:1/announce"

// trackerRig is a seeder of one small file (public or private) and an engine
// with testTrackers configured (auto-add on or off).
type trackerRig struct {
	eng    *Engine
	seeder *torrent.Client
	hash   string
}

func newTrackerRig(t *testing.T, private, autoAdd bool) *trackerRig {
	t.Helper()
	dir := t.TempDir()
	payload := make([]byte, 64<<10)
	if _, err := rand.Read(payload); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "movie.mkv"), payload, 0o600); err != nil {
		t.Fatal(err)
	}
	info := metainfo.Info{PieceLength: 16 << 10, Private: &private}
	if err := info.BuildFromFilePath(filepath.Join(dir, "movie.mkv")); err != nil {
		t.Fatal(err)
	}
	mi := &metainfo.MetaInfo{}
	var err error
	if mi.InfoBytes, err = bencode.Marshal(info); err != nil {
		t.Fatal(err)
	}
	sc := torrent.NewDefaultClientConfig()
	sc.Seed, sc.NoDHT, sc.ListenPort = true, true, 0
	sc.DefaultStorage = storage.NewFile(dir)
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

	eng := newTestEngine(t)
	cfg := eng.store.Get()
	cfg.Trackers = config.Trackers{AutoAdd: autoAdd, List: testTrackers}
	cfg.Seed.PrivateAuto = false // keep the private torrent in RAM: no re-add
	if err := eng.store.Put(cfg); err != nil {
		t.Fatal(err)
	}
	return &trackerRig{eng: eng, seeder: seeder, hash: mi.HashInfoBytes().HexString()}
}

// add adds link and hands the seeder to the torrent once the engine has it,
// standing in for the DHT/tracker that would find it in real life.
func (r *trackerRig) add(t *testing.T, link string) *torrent.Torrent {
	t.Helper()
	go func() {
		ih := metainfo.NewHashFromHex(r.hash)
		for i := 0; i < 500; i++ {
			if tt, ok := r.eng.cl.Torrent(ih); ok {
				tt.AddClientPeer(r.seeder)
				return
			}
			time.Sleep(10 * time.Millisecond)
		}
	}()
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	if _, err := r.eng.Add(ctx, link); err != nil {
		t.Fatalf("add %s: %v", link, err)
	}
	r.eng.mu.Lock()
	defer r.eng.mu.Unlock()
	return r.eng.managed[r.hash].t
}

func trackersOf(tt *torrent.Torrent) []string {
	var out []string
	for _, tier := range tt.Metainfo().AnnounceList {
		out = append(out, tier...)
	}
	slices.Sort(out)
	return out
}

func sorted(in ...string) []string {
	out := slices.Clone(in)
	slices.Sort(out)
	return out
}

func TestOffByDefaultAddsNothing(t *testing.T) {
	if config.Defaults().Trackers.AutoAdd {
		t.Fatal("auto-add trackers must be off by default")
	}
	r := newTrackerRig(t, false, false)
	if got := trackersOf(r.add(t, r.hash)); len(got) != 0 {
		t.Fatalf("trackers = %v with auto-add off", got)
	}
}

func TestBareHashGetsTheTrackers(t *testing.T) {
	r := newTrackerRig(t, false, true)
	if got, want := trackersOf(r.add(t, r.hash)), sorted(testTrackers...); !slices.Equal(got, want) {
		t.Fatalf("trackers = %v, want %v", got, want)
	}
}

func TestPublicTorrentWithTrackersGetsThemToo(t *testing.T) {
	r := newTrackerRig(t, false, true)
	tt := r.add(t, "magnet:?xt=urn:btih:"+r.hash+"&tr="+ownTracker)
	if got, want := trackersOf(tt), sorted(append([]string{ownTracker}, testTrackers...)...); !slices.Equal(got, want) {
		t.Fatalf("trackers = %v, want %v", got, want)
	}
}

// A bare hash needs the list to be found at all; once its metadata says the
// torrent is private, the public trackers must go.
func TestPrivateTorrentLosesTheTrackers(t *testing.T) {
	r := newTrackerRig(t, true, true)
	if got := trackersOf(r.add(t, r.hash)); len(got) != 0 {
		t.Fatalf("private torrent kept public trackers: %v", got)
	}
}

func TestPrivateTorrentWithTrackersGetsNothing(t *testing.T) {
	r := newTrackerRig(t, true, true)
	tt := r.add(t, "magnet:?xt=urn:btih:"+r.hash+"&tr="+ownTracker)
	if got := trackersOf(tt); !slices.Equal(got, []string{ownTracker}) {
		t.Fatalf("trackers = %v, want only its own", got)
	}
}

func TestEmptyListAddsNothing(t *testing.T) {
	r := newTrackerRig(t, false, true)
	cfg := r.eng.store.Get()
	cfg.Trackers.List = []string{}
	if err := r.eng.store.Put(cfg); err != nil {
		t.Fatal(err)
	}
	if got := trackersOf(r.add(t, r.hash)); len(got) != 0 {
		t.Fatalf("trackers = %v with an empty list", got)
	}
}
