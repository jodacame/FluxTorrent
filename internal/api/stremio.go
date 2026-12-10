package api

// Stremio streaming-server compatibility layer.
//
// Stremio's local streaming server (default port 11470) serves torrents from
// root-level paths: `GET /{infoHash}/{fileIdx}` streams a file (fileIdx is
// 0-based, same as FluxTorrent's native index). Because those paths live at the
// root — where the embedded UI is served — they are matched here inside the root
// handler (tryStremio) rather than via the ServeMux, so they never collide with
// static assets or SPA routes.
//
// Implemented:
//   GET  /{infoHash}/{fileIdx}        → stream a file (Range-capable)
//   GET|POST /{infoHash}/create       → ensure the torrent is added (by infohash/DHT)
//   GET  /{infoHash}/stats.json       → torrent stats JSON
//   GET  /{infoHash}/{fileIdx}/stats.json → per-file stats JSON
//   GET  /stats.json                  → global stats JSON
//   GET  /settings, /network-info, /device-info, /casting
//                                     → server info the Stremio app reads to
//                                       decide the server is online
//   POST /settings (Stremio body)     → acknowledged; settings are not changed
//   /hlsv2/*, /proxy/*, /opensubHash, /subtitleSignature, /subtitles.vtt
//                                     → 501 JSON (not provided)
//
// A stats.json for a torrent that is not loaded answers 200 `null`, as the
// official server does: Stremio reads it as "fully loaded, keep the last
// stats", while an error status shows up as a failure in the player.
//
// Transcoding is intentionally unsupported — FluxTorrent never transcodes (the
// player handles codecs, SPEC §2).

import (
	"context"
	"net/http"
	"strconv"
	"strings"
	"time"
)

// rootHandler dispatches a root request to Stremio compat, then the SPA.
func (s *Server) rootHandler() http.Handler {
	var spa http.Handler
	if s.ui != nil {
		spa = s.spaHandler()
	}
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if s.tryStremio(w, r) {
			return
		}
		if spa != nil {
			spa.ServeHTTP(w, r)
			return
		}
		http.NotFound(w, r)
	})
}

// tryStremio handles a Stremio streaming-server request, returning true if it
// matched (and was served). Non-matching paths fall through to the UI.
func (s *Server) tryStremio(w http.ResponseWriter, r *http.Request) bool {
	path := strings.Trim(r.URL.Path, "/")
	if path == "" {
		return false
	}
	if path == "stats.json" {
		s.stremioGlobalStats(w)
		return true
	}
	parts := strings.Split(path, "/")
	if !isInfoHash(parts[0]) {
		return false
	}
	hash := strings.ToLower(parts[0])

	switch {
	case len(parts) == 2 && parts[1] == "create":
		s.stremioEnsure(w, r, hash)
		return true
	case len(parts) == 2 && parts[1] == "stats.json":
		s.stremioStats(w, hash, -1)
		return true
	case len(parts) == 3 && parts[2] == "stats.json" && isInt(parts[1]):
		idx, _ := strconv.Atoi(parts[1])
		s.stremioStats(w, hash, idx)
		return true
	case len(parts) == 2 && isInt(parts[1]):
		idx, _ := strconv.Atoi(parts[1])
		s.stremioStream(w, r, hash, idx)
		return true
	}
	return false
}

// stremioStream wakes or adds the torrent (ensureActive) and streams the
// 0-based file index.
func (s *Server) stremioStream(w http.ResponseWriter, r *http.Request, hash string, idx int) {
	ctx, cancel := context.WithTimeout(r.Context(), s.resolveTimeout(r))
	defer cancel()
	hash, err := s.ensureActive(ctx, hash)
	if err != nil {
		writeErr(w, http.StatusBadGateway, err.Error())
		return
	}
	s.serveStream(w, r, hash, idx)
}

// stremioEnsure wakes or adds the torrent (ensureActive) and returns its stats.
func (s *Server) stremioEnsure(w http.ResponseWriter, r *http.Request, hash string) {
	ctx, cancel := context.WithTimeout(r.Context(), 90*time.Second)
	defer cancel()
	hash, err := s.ensureActive(ctx, hash)
	if err != nil {
		writeErr(w, http.StatusBadGateway, err.Error())
		return
	}
	s.stremioStats(w, hash, -1)
}

// stremioStats answers a torrent's (idx < 0) or one file's stats in the shape
// of the official server. stremio-core decodes it into a struct where every
// field below is required: one missing field fails the whole object, and the
// player then shows no stats. The web player also reads the file name from
// it (streamName, or files[]) to ask subtitle add-ons for matching subtitles.
// Swarm internals FluxTorrent does not track are reported as zero.
func (s *Server) stremioStats(w http.ResponseWriter, hash string, idx int) {
	info, ok := s.eng.Get(hash)
	spans, hasMeta := s.eng.FileSpans(hash)
	if !ok || !hasMeta {
		writeJSON(w, http.StatusOK, nil)
		return
	}
	files := make([]map[string]any, len(spans))
	for i, f := range spans {
		files[i] = map[string]any{"name": f.Name, "path": f.Path, "length": f.Length, "offset": f.Offset}
	}
	peers := info.Stats.Peers
	out := map[string]any{
		"infoHash":          info.Hash,
		"name":              info.Name,
		"files":             files,
		"sources":           []any{},
		"opts":              stremioEngineOpts(info.Hash),
		"downloadSpeed":     float64(info.Stats.DownKbps) * 1000 / 8,
		"uploadSpeed":       float64(info.Stats.UpKbps) * 1000 / 8,
		"downloaded":        int64(info.Stats.Progress * float64(info.SizeB)),
		"uploaded":          info.Stats.UploadedBytes,
		"unchoked":          peers,
		"peers":             peers,
		"queued":            0,
		"unique":            peers,
		"connectionTries":   0,
		"peerSearchRunning": false,
		"swarmConnections":  peers,
		"swarmPaused":       false,
		"swarmSize":         peers,
		"streamLen":         nil,
		"streamName":        nil,
		"streamProgress":    nil,
		// FluxTorrent's own fields, kept for existing clients.
		"seeds":    info.Stats.Seeders,
		"progress": info.Stats.Progress,
	}
	if idx >= 0 && idx < len(spans) {
		f := spans[idx]
		out["streamLen"], out["streamName"] = f.Length, f.Name
		if done, ok := s.eng.FileCompleted(hash, idx); ok && f.Length > 0 {
			out["streamProgress"] = float64(done) / float64(f.Length)
		}
	} else if idx < 0 {
		out["streamLen"] = info.SizeB // the whole torrent, as before
	}
	writeJSON(w, http.StatusOK, out)
}

// stremioEngineOpts is the engine-options object stremio-core requires in
// stats. FluxTorrent configures its engine itself; these are neutral values.
func stremioEngineOpts(hash string) map[string]any {
	return map[string]any{
		"connections":      nil,
		"dht":              true,
		"growler":          map[string]any{"flood": 0, "pulse": nil},
		"handshakeTimeout": nil,
		"path":             "",
		"peerSearch":       map[string]any{"max": 0, "min": 0, "sources": []string{"dht:" + hash}},
		"swarmCap":         map[string]any{"maxSpeed": nil, "minPeers": nil},
		"timeout":          nil,
		"tracker":          true,
	}
}

// registerStremioServer adds the server-info routes of the Stremio streaming
// server. They are plain paths, so they go through the ServeMux.
func (s *Server) registerStremioServer(mux *http.ServeMux) {
	mux.HandleFunc("GET /settings", s.stremioSettings)
	mux.HandleFunc("GET /network-info", func(w http.ResponseWriter, _ *http.Request) {
		// Interfaces are offered for Stremio's remote-HTTPS feature, which
		// FluxTorrent does not provide: none, and no LAN addresses disclosed.
		writeJSON(w, http.StatusOK, map[string]any{"availableInterfaces": []string{}})
	})
	mux.HandleFunc("GET /device-info", func(w http.ResponseWriter, _ *http.Request) {
		// FluxTorrent never transcodes, so it has no hardware acceleration.
		writeJSON(w, http.StatusOK, map[string]any{"availableHardwareAccelerations": []string{}})
	})
	mux.HandleFunc("GET /casting", func(w http.ResponseWriter, _ *http.Request) {
		writeJSON(w, http.StatusOK, []any{})
	})
	// Player helpers of the official server that FluxTorrent does not provide
	// (transcoding, subtitle conversion and hashing, proxying). A JSON error
	// lets the web player fall back cleanly; the UI's HTML made it fail to
	// parse. The native apps never call these.
	for _, p := range stremioUnsupported {
		mux.HandleFunc("GET "+p, func(w http.ResponseWriter, _ *http.Request) {
			writeErr(w, http.StatusNotImplemented, "not supported by FluxTorrent")
		})
	}
}

// stremioUnsupported are official-server routes answered with 501 (a trailing
// slash covers the whole subtree).
var stremioUnsupported = []string{"/hlsv2/", "/proxy/", "/opensubHash", "/subtitleSignature", "/subtitles.vtt"}

// stremioSettings is the server-settings object the Stremio app loads to treat
// the server as online. Values reflect FluxTorrent's settings where one maps;
// the rest are the official server's defaults. options is empty: FluxTorrent's
// own UI is where settings change, so Stremio shows none to edit.
func (s *Server) stremioSettings(w http.ResponseWriter, r *http.Request) {
	cfg := s.store.Get()
	writeJSON(w, http.StatusOK, map[string]any{
		"baseUrl": requestBaseURL(r),
		"values": map[string]any{
			"serverVersion":            "FluxTorrent " + Version,
			"appPath":                  "",
			"cacheRoot":                "",
			"cacheSize":                float64(cfg.Cache.SizeMB) * (1 << 20),
			"btMaxConnections":         cfg.Net.MaxConns,
			"btHandshakeTimeout":       20000,
			"btRequestTimeout":         4000,
			"btDownloadSpeedSoftLimit": 2621440,
			"btDownloadSpeedHardLimit": 3670016,
			"btMinPeersForStable":      5,
			"remoteHttps":              "",
			"localAddonEnabled":        false,
			"transcodeProfile":         nil,
			"proxyStreamsEnabled":      false,
		},
		"options": []any{},
	})
}

func (s *Server) stremioGlobalStats(w http.ResponseWriter) {
	list := s.eng.List()
	writeJSON(w, http.StatusOK, map[string]any{
		"all":               len(list),
		"peerSearchRunning": false,
	})
}

// --- helpers ---

func isInfoHash(s string) bool {
	if len(s) != 40 {
		return false
	}
	for _, c := range s {
		if !((c >= '0' && c <= '9') || (c >= 'a' && c <= 'f') || (c >= 'A' && c <= 'F')) {
			return false
		}
	}
	return true
}

func isInt(s string) bool {
	if s == "" {
		return false
	}
	for _, c := range s {
		if c < '0' || c > '9' {
			return false
		}
	}
	return true
}
