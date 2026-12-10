package api

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/jodacame/fluxtorrent/internal/config"
	"github.com/jodacame/fluxtorrent/internal/engine"
)

// The playlist TorrServe hands to external players: playable files only, the
// file name as the title, 1-based indexes and links that stay one line each.
func TestM3UFilesListsPlayableFiles(t *testing.T) {
	info := engine.Info{
		Hash: "abc",
		Files: []engine.File{
			{Index: 0, Path: "Show/S01E01 #1.mkv", Playable: true},
			{Index: 1, Path: "Show/notes.txt", Playable: false},
			{Index: 2, Path: "Show/bad\nname.mp4", Playable: true},
		},
	}
	got := m3uFiles(info, "https://host/k/key/", "&token=t%2B1")
	want := "#EXTM3U\n" +
		"#EXTINF:0,S01E01 #1.mkv\n" +
		"https://host/k/key/stream/S01E01%20%231.mkv?link=abc&index=1&play&token=t%2B1\n" +
		"#EXTINF:0,bad name.mp4\n" +
		"https://host/k/key/stream/bad%0Aname.mp4?link=abc&index=3&play&token=t%2B1\n"
	if got != want {
		t.Errorf("playlist:\n%s\nwant:\n%s", got, want)
	}
}

// Through the real router: the routes, the 404 for an unknown hash, the wake
// of a dropped torrent and the player key carried into every link.
func TestPlaylistRoutes(t *testing.T) {
	s := newEngineServer(t)
	res, err := s.eng.Add(context.Background(), serveTestTorrent(t))
	if err != nil {
		t.Fatal(err)
	}
	h := s.Handler()
	get := func(target string, opts ...reqOpt) *httptest.ResponseRecorder {
		r := httptest.NewRequest("GET", target, nil)
		r.RemoteAddr = "203.0.113.7:5000"
		for _, o := range opts {
			o(r)
		}
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		return w
	}

	w := get("/playlist/Movie.m3u?hash=" + strings.ToUpper(res.Hash))
	if w.Code != http.StatusOK {
		t.Fatalf("playlist: %d %s", w.Code, w.Body)
	}
	if ct := w.Header().Get("Content-Type"); ct != "audio/x-mpegurl" {
		t.Errorf("Content-Type = %q", ct)
	}
	if !strings.Contains(w.Body.String(), "http://example.com/stream/movie.mkv?link="+res.Hash+"&index=1&play\n") {
		t.Errorf("playlist body:\n%s", w.Body)
	}

	w = get("/playlistall/all.m3u")
	if w.Code != http.StatusOK || !strings.Contains(w.Body.String(), "/playlist/movie.mkv.m3u?hash="+res.Hash+"\n") {
		t.Errorf("all playlist: %d\n%s", w.Code, w.Body)
	}

	if w = get("/playlist?hash=dd8255ecdc7ca55fb0bbf81323d87062db1f6d1c"); w.Code != http.StatusNotFound {
		t.Errorf("unknown hash: %d, want 404", w.Code)
	}
	if w = get("/playlist?hash=nothex"); w.Code != http.StatusBadRequest {
		t.Errorf("invalid hash: %d, want 400", w.Code)
	}

	if err := s.eng.Drop(res.Hash); err != nil {
		t.Fatal(err)
	}
	if w = get("/playlist?hash=" + res.Hash); w.Code != http.StatusOK {
		t.Errorf("a dropped torrent must wake from its record: %d %s", w.Code, w.Body)
	}

	if _, err := s.store.PutSecurity(config.Security{Strict: true, PlayerKey: testPlayerKey}); err != nil {
		t.Fatal(err)
	}
	if w = get("/playlistall/all.m3u"); w.Code != http.StatusUnauthorized {
		t.Errorf("strict mode without key: %d, want 401", w.Code)
	}
	w = get("/k/" + testPlayerKey + "/playlist?hash=" + res.Hash)
	if !strings.Contains(w.Body.String(), "http://example.com/k/"+testPlayerKey+"/stream/") {
		t.Errorf("links must keep the key prefix: %d\n%s", w.Code, w.Body)
	}
	w = get("/playlist?hash=" + res.Hash + "&token=" + testPlayerKey)
	if !strings.Contains(w.Body.String(), "&play&token="+testPlayerKey+"\n") {
		t.Errorf("links must carry the caller's token: %d\n%s", w.Code, w.Body)
	}
}
