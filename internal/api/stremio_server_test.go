package api

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"

	"github.com/jodacame/fluxtorrent/internal/config"
)

func serve(t *testing.T, h http.Handler, method, target, body string, hdr map[string]string) *httptest.ResponseRecorder {
	t.Helper()
	r := httptest.NewRequest(method, target, strings.NewReader(body))
	r.RemoteAddr = "203.0.113.7:5000"
	for k, v := range hdr {
		r.Header.Set(k, v)
	}
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	return w
}

// decodeJSON fails the test unless the response is 200 JSON.
func decodeJSON(t *testing.T, w *httptest.ResponseRecorder, into any) {
	t.Helper()
	if w.Code != http.StatusOK {
		t.Fatalf("status %d, want 200 (body %q)", w.Code, w.Body.String())
	}
	if ct := w.Header().Get("Content-Type"); !strings.HasPrefix(ct, "application/json") {
		t.Fatalf("Content-Type %q, want JSON (the Stremio app cannot read the UI's HTML)", ct)
	}
	if err := json.Unmarshal(w.Body.Bytes(), into); err != nil {
		t.Fatalf("decode %q: %v", w.Body.String(), err)
	}
}

// The fields stremio-core requires to treat the server as online
// (SettingsResponse / Settings: a missing one fails the whole server).
type stremioSettings struct {
	BaseURL *string `json:"baseUrl"`
	Values  *struct {
		AppPath                  *string  `json:"appPath"`
		CacheRoot                *string  `json:"cacheRoot"`
		ServerVersion            *string  `json:"serverVersion"`
		RemoteHTTPS              *string  `json:"remoteHttps"`
		CacheSize                *float64 `json:"cacheSize"`
		BTMaxConnections         *uint64  `json:"btMaxConnections"`
		BTHandshakeTimeout       *uint64  `json:"btHandshakeTimeout"`
		BTRequestTimeout         *uint64  `json:"btRequestTimeout"`
		BTDownloadSpeedSoftLimit *float64 `json:"btDownloadSpeedSoftLimit"`
		BTDownloadSpeedHardLimit *float64 `json:"btDownloadSpeedHardLimit"`
		BTMinPeersForStable      *uint64  `json:"btMinPeersForStable"`
	} `json:"values"`
	Options []any `json:"options"`
}

func TestStremioSettingsHasEveryRequiredField(t *testing.T) {
	s := newEngineServer(t)
	var got stremioSettings
	decodeJSON(t, serve(t, s.Handler(), "GET", "http://media.example:7001/settings", "", nil), &got)
	if got.BaseURL == nil || got.Values == nil {
		t.Fatalf("missing baseUrl or values: %+v", got)
	}
	v := got.Values
	for name, missing := range map[string]bool{
		"appPath": v.AppPath == nil, "cacheRoot": v.CacheRoot == nil, "serverVersion": v.ServerVersion == nil,
		"remoteHttps": v.RemoteHTTPS == nil, "cacheSize": v.CacheSize == nil,
		"btMaxConnections": v.BTMaxConnections == nil, "btHandshakeTimeout": v.BTHandshakeTimeout == nil,
		"btRequestTimeout": v.BTRequestTimeout == nil, "btDownloadSpeedSoftLimit": v.BTDownloadSpeedSoftLimit == nil,
		"btDownloadSpeedHardLimit": v.BTDownloadSpeedHardLimit == nil, "btMinPeersForStable": v.BTMinPeersForStable == nil,
	} {
		if missing {
			t.Errorf("values.%s missing", name)
		}
	}
	if *got.BaseURL != "http://media.example:7001/" {
		t.Errorf("baseUrl = %q", *got.BaseURL)
	}
	if want := float64(s.store.Get().Cache.SizeMB) * (1 << 20); *v.CacheSize != want {
		t.Errorf("cacheSize = %v, want %v", *v.CacheSize, want)
	}
}

// The player builds its stream URLs from baseUrl, so it must be the address
// the client used: HTTPS behind a TLS proxy, and the /k/<key> prefix kept.
func TestStremioSettingsBaseURL(t *testing.T) {
	s := newEngineServer(t)
	if _, err := s.store.PutSecurity(config.Security{PlayerKey: testPlayerKey}); err != nil {
		t.Fatal(err)
	}
	h := s.Handler()
	for _, tc := range []struct {
		target string
		hdr    map[string]string
		want   string
	}{
		{"http://media.example/settings", nil, "http://media.example/"},
		{"http://media.example/settings", map[string]string{"X-Forwarded-Proto": "https"}, "https://media.example/"},
		{"http://media.example/k/" + testPlayerKey + "/settings", nil, "http://media.example/k/" + testPlayerKey + "/"},
	} {
		var got stremioSettings
		decodeJSON(t, serve(t, h, "GET", tc.target, "", tc.hdr), &got)
		if got.BaseURL == nil || *got.BaseURL != tc.want {
			t.Errorf("%s %v: baseUrl = %v, want %q", tc.target, tc.hdr, got.BaseURL, tc.want)
		}
	}
}

func TestStremioServerInfoRoutes(t *testing.T) {
	h := newEngineServer(t).Handler()
	var ni struct {
		AvailableInterfaces []string `json:"availableInterfaces"`
	}
	decodeJSON(t, serve(t, h, "GET", "/network-info", "", nil), &ni)
	if ni.AvailableInterfaces == nil || len(ni.AvailableInterfaces) != 0 {
		t.Errorf("network-info = %+v, want an empty list (no LAN addresses disclosed)", ni)
	}
	var di struct {
		Accel []string `json:"availableHardwareAccelerations"`
	}
	decodeJSON(t, serve(t, h, "GET", "/device-info", "", nil), &di)
	var devices []any
	decodeJSON(t, serve(t, h, "GET", "/casting", "", nil), &devices)
}

// Stremio's settings save is acknowledged without changing anything, while
// every TorrServer body keeps its old behaviour on the same route.
func TestPostSettingsStremioAndTorrServer(t *testing.T) {
	s := newEngineServer(t)
	h := s.Handler()
	before := s.store.Get()

	var ok struct {
		Success bool `json:"success"`
	}
	decodeJSON(t, serve(t, h, "POST", "/settings",
		`{"cacheSize":1073741824,"btMaxConnections":5,"btHandshakeTimeout":1,"btRequestTimeout":1,`+
			`"btDownloadSpeedSoftLimit":1,"btDownloadSpeedHardLimit":1,"btMinPeersForStable":1,`+
			`"remoteHttps":null,"proxyStreamsEnabled":false,"transcodeProfile":null}`, nil), &ok)
	if !ok.Success {
		t.Fatal(`Stremio settings save: want {"success":true}`)
	}
	if after := s.store.Get(); after.Net.MaxConns != before.Net.MaxConns || after.Cache.SizeMB != before.Cache.SizeMB {
		t.Fatal("a Stremio settings save changed FluxTorrent's settings")
	}

	var ts map[string]any
	decodeJSON(t, serve(t, h, "POST", "/settings", `{"action":"get"}`, nil), &ts)
	if _, has := ts["CacheSize"]; !has {
		t.Fatalf(`TorrServer {"action":"get"} lost its settings object: %v`, ts)
	}
	if w := serve(t, h, "POST", "/settings", `not json`, nil); w.Code != http.StatusBadRequest {
		t.Errorf("invalid body: %d, want 400", w.Code)
	}
}

// A torrent that is not loaded answers 200 null, as the official server does.
func TestStremioStatsOfUnloadedTorrentIsNull(t *testing.T) {
	h := newEngineServer(t).Handler()
	const hash = "dd8255ecdc7ca55fb0bbf81323d87062db1f6d1c"
	for _, p := range []string{"/" + hash + "/stats.json", "/" + hash + "/1/stats.json"} {
		w := serve(t, h, "GET", p, "", nil)
		if w.Code != http.StatusOK || strings.TrimSpace(w.Body.String()) != "null" {
			t.Errorf("%s = %d %q, want 200 null", p, w.Code, w.Body.String())
		}
	}
}

// Official-server helpers FluxTorrent does not provide answer a JSON error,
// never the UI's HTML (which the web player failed to parse).
func TestStremioUnsupportedRoutesAnswerJSON(t *testing.T) {
	h := newEngineServer(t).Handler()
	for _, p := range []string{
		"/hlsv2/probe?mediaURL=x", "/hlsv2/abc/video0.m3u8", "/proxy/d=x/a.mkv",
		"/opensubHash?videoUrl=x", "/subtitleSignature?videoUrl=x", "/subtitles.vtt?from=x",
	} {
		w := serve(t, h, "GET", p, "", nil)
		if w.Code != http.StatusNotImplemented || !strings.HasPrefix(w.Header().Get("Content-Type"), "application/json") {
			t.Errorf("%s = %d %s, want 501 JSON", p, w.Code, w.Header().Get("Content-Type"))
		}
	}
	// The UI keeps its own routes.
	if w := serve(t, h, "GET", "/", "", nil); w.Code == http.StatusNotImplemented {
		t.Error("the UI root answered 501")
	}
}

// Every field stremio-core's Statistics requires (one missing field fails the
// whole object, and the player shows no stats), plus the file name the web
// player needs to look up subtitles.
type stremioStatistics struct {
	Name     *string `json:"name"`
	InfoHash *string `json:"infoHash"`
	Files    []struct {
		Name   *string `json:"name"`
		Path   *string `json:"path"`
		Length *uint64 `json:"length"`
		Offset *uint64 `json:"offset"`
	} `json:"files"`
	Sources []any `json:"sources"`
	Opts    *struct {
		DHT        *bool                    `json:"dht"`
		Path       *string                  `json:"path"`
		Tracker    *bool                    `json:"tracker"`
		Growler    *struct{ Flood *uint64 } `json:"growler"`
		PeerSearch *struct {
			Max, Min *uint64
			Sources  []string
		} `json:"peerSearch"`
		SwarmCap *struct{} `json:"swarmCap"`
	} `json:"opts"`
	DownloadSpeed     *float64 `json:"downloadSpeed"`
	UploadSpeed       *float64 `json:"uploadSpeed"`
	Downloaded        *uint64  `json:"downloaded"`
	Uploaded          *uint64  `json:"uploaded"`
	Unchoked          *uint64  `json:"unchoked"`
	Peers             *uint64  `json:"peers"`
	Queued            *uint64  `json:"queued"`
	Unique            *uint64  `json:"unique"`
	ConnectionTries   *uint64  `json:"connectionTries"`
	PeerSearchRunning *bool    `json:"peerSearchRunning"`
	SwarmConnections  *uint64  `json:"swarmConnections"`
	SwarmPaused       *bool    `json:"swarmPaused"`
	SwarmSize         *uint64  `json:"swarmSize"`
	StreamLen         *uint64  `json:"streamLen"`
	StreamName        *string  `json:"streamName"`
	StreamProgress    *float64 `json:"streamProgress"`
}

func (st stremioStatistics) missing() []string {
	var out []string
	o := st.Opts
	for name, gone := range map[string]bool{
		"name": st.Name == nil, "infoHash": st.InfoHash == nil, "files": st.Files == nil, "sources": st.Sources == nil,
		"opts": o == nil, "downloadSpeed": st.DownloadSpeed == nil, "uploadSpeed": st.UploadSpeed == nil,
		"downloaded": st.Downloaded == nil, "uploaded": st.Uploaded == nil, "unchoked": st.Unchoked == nil,
		"peers": st.Peers == nil, "queued": st.Queued == nil, "unique": st.Unique == nil,
		"connectionTries": st.ConnectionTries == nil, "peerSearchRunning": st.PeerSearchRunning == nil,
		"swarmConnections": st.SwarmConnections == nil, "swarmPaused": st.SwarmPaused == nil, "swarmSize": st.SwarmSize == nil,
	} {
		if gone {
			out = append(out, name)
		}
	}
	if o != nil && (o.DHT == nil || o.Path == nil || o.Tracker == nil || o.Growler == nil || o.Growler.Flood == nil ||
		o.PeerSearch == nil || o.PeerSearch.Max == nil || o.PeerSearch.Min == nil || o.PeerSearch.Sources == nil || o.SwarmCap == nil) {
		out = append(out, "opts.*")
	}
	for i, f := range st.Files {
		if f.Name == nil || f.Path == nil || f.Length == nil || f.Offset == nil {
			out = append(out, "files["+strconv.Itoa(i)+"]")
		}
	}
	return out
}

func TestStremioStatsMatchTheClientContract(t *testing.T) {
	s := newEngineServer(t)
	res, err := s.eng.Add(context.Background(), serveTestTorrent(t))
	if err != nil {
		t.Fatal(err)
	}
	h := s.Handler()

	var torrent stremioStatistics
	decodeJSON(t, serve(t, h, "GET", "/"+res.Hash+"/stats.json", "", nil), &torrent)
	if m := torrent.missing(); len(m) > 0 {
		t.Fatalf("torrent stats miss required fields: %v", m)
	}
	if len(torrent.Files) != 1 || *torrent.Files[0].Name != "movie.mkv" || *torrent.Files[0].Offset != 0 {
		t.Fatalf("files = %+v", torrent.Files)
	}

	var file stremioStatistics
	decodeJSON(t, serve(t, h, "GET", "/"+res.Hash+"/0/stats.json", "", nil), &file)
	if m := file.missing(); len(m) > 0 {
		t.Fatalf("file stats miss required fields: %v", m)
	}
	if file.StreamName == nil || *file.StreamName != "movie.mkv" || file.StreamLen == nil || *file.StreamLen != 512<<10 {
		t.Fatalf("streamName/streamLen = %v/%v, want movie.mkv/%d", file.StreamName, file.StreamLen, 512<<10)
	}
	if file.StreamProgress == nil {
		t.Fatal("streamProgress missing")
	}
}
