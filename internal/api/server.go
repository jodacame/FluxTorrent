// Package api exposes the REST + WebSocket surface and serves the embedded UI
// (SPEC §7). One process, one port.
package api

import (
	"context"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"io/fs"
	"log"
	"mime"
	"net/http"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/jodacame/fluxtorrent/internal/config"
	"github.com/jodacame/fluxtorrent/internal/engine"
)

// Server wires the engine, store and UI assets into an http.Handler.
type Server struct {
	eng   *engine.Engine
	store *config.Store
	ui    fs.FS
	hub   *hub
	auth  *authState
	start time.Time

	// restart, when set, asks the process to restart itself (EnableRestart).
	restart func()
	// bootNet is the network config the BitTorrent client started with: the
	// client-level options only change on restart (restartPending).
	bootNet config.Net

	// secMu serializes read-modify-write updates of the security settings
	// (PUT /api/security and key rotation) so neither loses the other's change.
	secMu sync.Mutex
}

// New builds the API server. ui is the embedded web/dist filesystem (may be nil).
func New(eng *engine.Engine, store *config.Store, ui fs.FS) *Server {
	s := &Server{eng: eng, store: store, ui: ui, hub: newHub(), auth: newAuthState(), start: time.Now(), bootNet: store.Get().Net}
	go s.hub.run()
	go s.broadcastLoop()
	return s
}

// Handler returns the root http.Handler with routing + auth.
func (s *Server) Handler() http.Handler {
	mux := http.NewServeMux()

	mux.HandleFunc("POST /api/torrents", s.addTorrent)
	mux.HandleFunc("GET /api/torrents", s.listTorrents)
	mux.HandleFunc("GET /api/torrents/{hash}", s.getTorrent)
	mux.HandleFunc("POST /api/torrents/{hash}/drop", s.dropTorrent)
	mux.HandleFunc("DELETE /api/torrents/{hash}", s.deleteTorrent)

	mux.HandleFunc("GET /stream/{hash}/{index}", s.stream)

	mux.HandleFunc("GET /api/settings", s.getSettings)
	mux.HandleFunc("GET /api/settings/env", s.getSettingsEnv)
	mux.HandleFunc("GET /api/restart", s.getRestart)
	mux.HandleFunc("POST /api/restart", s.postRestart)
	mux.HandleFunc("PUT /api/settings", s.putSettings)
	mux.HandleFunc("GET /api/security", s.getSecurity)
	mux.HandleFunc("PUT /api/security", s.putSecurity)
	mux.HandleFunc("POST /api/security/player-key", s.rotatePlayerKey)
	mux.HandleFunc("DELETE /api/security/player-key", s.deletePlayerKey)
	mux.HandleFunc("GET /api/rules", s.getRules)
	mux.HandleFunc("PUT /api/rules", s.putRules)

	mux.HandleFunc("GET /api/events", s.hub.serveWS)
	mux.HandleFunc("GET /api/health", s.health)
	mux.HandleFunc("GET /api/disk", s.diskInfo)
	mux.HandleFunc("GET /api/disk/orphans", s.listOrphans)
	mux.HandleFunc("DELETE /api/disk/orphans", s.cleanOrphans)

	// Authentication (SPEC §7): single-password UI login → session cookie.
	mux.HandleFunc("GET /api/auth", s.handleAuthStatus)
	mux.HandleFunc("POST /api/login", s.handleLogin)
	mux.HandleFunc("POST /api/logout", s.handleLogout)

	// Drop-in compatibility for existing clients (point them here unchanged):
	s.registerTorrServer(mux)    // TorrServer (MatriX) — /echo, /torrents, /stream, /play
	s.registerTorrent2HTTP(mux)  // torrent2http (Kodi/Quasar) — /status, /ls, /files, /get
	s.registerStremioServer(mux) // Stremio server info — /settings (GET), /network-info, ...

	// Root handler: Stremio streaming-server compat (root-level paths) → SPA.
	mux.Handle("/", s.rootHandler())

	// CORS first so a browser preflight is answered before any credential is
	// asked for; access control then guards every real request.
	h := s.withCORS(s.withAccess(mux))
	if httpLogOn {
		h = s.withLogging(h) // FT_HTTP_LOG=1 — per-request logging for debugging clients
	}
	return h
}

// --- middleware ---
// withAccess lives in access.go.

func (s *Server) withCORS(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Access-Control-Allow-Origin", "*")
		w.Header().Set("Access-Control-Allow-Methods", "GET,POST,PUT,DELETE,OPTIONS")
		w.Header().Set("Access-Control-Allow-Headers", "Authorization,Content-Type")
		if r.Method == http.MethodOptions {
			w.WriteHeader(http.StatusNoContent)
			return
		}
		next.ServeHTTP(w, r)
	})
}

// --- torrent handlers ---

func (s *Server) addTorrent(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Link string `json:"link"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil || strings.TrimSpace(body.Link) == "" {
		writeErr(w, http.StatusBadRequest, "body must be { \"link\": \"magnet:...\" | infohash }")
		return
	}

	ctx, cancel := context.WithTimeout(r.Context(), 90*time.Second)
	defer cancel()

	res, err := s.eng.Add(ctx, body.Link)
	if err != nil {
		var rej *engine.ErrRejected
		if errors.As(err, &rej) {
			writeJSON(w, http.StatusUnprocessableEntity, map[string]any{
				"error": rej.Note, "warnings": rej.Warnings,
			})
			return
		}
		writeErr(w, http.StatusBadGateway, err.Error())
		return
	}
	s.hub.broadcast(event{Type: "added", Hash: res.Hash, Name: res.Name})
	writeJSON(w, http.StatusOK, res)
}

func (s *Server) listTorrents(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, s.eng.List())
}

func (s *Server) getTorrent(w http.ResponseWriter, r *http.Request) {
	info, ok := s.eng.Get(r.PathValue("hash"))
	if !ok {
		writeErr(w, http.StatusNotFound, "torrent not active")
		return
	}
	writeJSON(w, http.StatusOK, info)
}

func (s *Server) dropTorrent(w http.ResponseWriter, r *http.Request) {
	_ = s.eng.Drop(r.PathValue("hash"))
	s.hub.broadcast(event{Type: "dropped", Hash: r.PathValue("hash")})
	w.WriteHeader(http.StatusNoContent)
}

func (s *Server) deleteTorrent(w http.ResponseWriter, r *http.Request) {
	withFiles := r.URL.Query().Get("withFiles") == "true"
	_ = s.eng.Delete(r.PathValue("hash"), withFiles)
	s.hub.broadcast(event{Type: "dropped", Hash: r.PathValue("hash")})
	w.WriteHeader(http.StatusNoContent)
}

// --- stream handler (SPEC §7) ---

func (s *Server) stream(w http.ResponseWriter, r *http.Request) {
	index, err := strconv.Atoi(r.PathValue("index"))
	if err != nil {
		writeErr(w, http.StatusBadRequest, "index must be an integer")
		return
	}
	s.serveStream(w, r, r.PathValue("hash"), index)
}

// meterRW wraps a ResponseWriter to report bytes written to the engine, so the
// UI can show a live per-client send (upload-to-player) speed. Wrapping the
// writer forgoes the sendfile fast path, which is a fine trade for a LAN box.
type meterRW struct {
	http.ResponseWriter
	onWrite func(n int)
}

func (w *meterRW) Write(b []byte) (int, error) {
	n, err := w.ResponseWriter.Write(b)
	if n > 0 && w.onWrite != nil {
		w.onWrite(n)
	}
	return n, err
}

func (w *meterRW) Flush() {
	if f, ok := w.ResponseWriter.(http.Flusher); ok {
		f.Flush()
	}
}

// serveStream opens a Range-capable reader and streams file `index` (0-based) of
// `hash`. Shared by the native `/stream/{hash}/{index}` route and the
// TorrServer-compatible routes so streaming behaves identically everywhere.
func (s *Server) serveStream(w http.ResponseWriter, r *http.Request, hash string, index int) {
	reqStart := parseRangeStart(r.Header.Get("Range"))

	client := engine.StreamClient{Addr: s.clientAddr(r), Agent: r.UserAgent()}

	// Fully downloaded files go straight from disk via http.ServeFile (kernel
	// sendfile) — byte-identical to a plain static file server. The torrent
	// reader below only serves data still being downloaded.
	if path, onWrite, done, ok := s.eng.OpenDiskFile(r.Context(), hash, index, client); ok {
		defer done()
		if httpLogOn {
			log.Printf("stream: disk-serve %s idx=%d → %s", hash[:8], index, filepath.Base(path))
		}
		h := w.Header()
		if ct := mediaContentType(path); ct != "" {
			h.Set("Content-Type", ct)
		}
		h.Set("Connection", "close")
		h.Set("Server", "FluxTorrent")
		h.Set("transferMode.dlna.org", "Streaming")
		h.Set("ETag", `"`+hex.EncodeToString([]byte(hash+"/"+filepath.Base(path)))+`"`)
		http.ServeFile(&meterRW{ResponseWriter: w, onWrite: onWrite}, r, path)
		return
	}

	// HEAD only describes the file: it needs metadata, never data (headStream).
	if r.Method == http.MethodHead {
		s.headStream(w, r, hash, index)
		return
	}

	sr, err := s.eng.OpenStream(r.Context(), hash, index, reqStart, client)
	if err != nil {
		writeStreamErr(w, err)
		return
	}
	defer sr.Close()

	setStreamHeaders(w.Header(), hash, sr.Name)
	http.ServeContent(&meterRW{ResponseWriter: w, onWrite: sr.OnWrite}, r, sr.Name, sr.ModTime, sr.ReadSeeker)
}

// headStream answers HEAD with exactly the headers GET would send (type, ETag,
// Content-Length, Range → 206 + Content-Range) as soon as the metadata is
// known. It opens no reader and waits for no byte, so a player's probe neither
// stalls on peers nor shows up as a client. The metadata wait is bounded by the
// source timeout instead of the request, so a probe gets an answer.
func (s *Server) headStream(w http.ResponseWriter, r *http.Request, hash string, index int) {
	ctx, cancel := context.WithTimeout(r.Context(), headWait(s.store.Get()))
	defer cancel()
	meta, err := s.eng.FileInfo(ctx, hash, index)
	if err != nil {
		writeStreamErr(w, err)
		return
	}
	setStreamHeaders(w.Header(), hash, meta.Name)
	if w.Header().Get("Content-Type") == "" {
		// GET sniffs the first bytes; HEAD has none, so it names the type by
		// extension (only reached for non-media files).
		ct := mime.TypeByExtension(filepath.Ext(meta.Name))
		if ct == "" {
			ct = "application/octet-stream"
		}
		w.Header().Set("Content-Type", ct)
	}
	// ServeContent writes no body for HEAD; the zero reader only gives it the size.
	http.ServeContent(w, r, meta.Name, meta.ModTime, io.NewSectionReader(zeroReaderAt{}, 0, meta.Length))
}

// headWait bounds how long a HEAD waits for metadata: the source timeout, the
// same patience a GET gets before it reports that nobody is sharing.
func headWait(cfg config.Settings) time.Duration {
	return time.Duration(cfg.NoPeersTimeoutSec) * time.Second
}

type zeroReaderAt struct{}

func (zeroReaderAt) ReadAt(p []byte, _ int64) (int, error) {
	clear(p)
	return len(p), nil
}

// setStreamHeaders sets the headers every stream response shares.
func setStreamHeaders(h http.Header, hash, name string) {
	// Correct media MIME by extension before ServeContent (which only sniffs when
	// Content-Type is unset). Go's sniffer mislabels Matroska as `video/webm`,
	// making players reject non-WebM codecs (HEVC/x264 in MKV). TorrServer maps
	// explicitly too.
	if ct := mediaContentType(name); ct != "" {
		h.Set("Content-Type", ct)
	}
	// Match TorrServer's streaming response so the same players behave the same:
	// `Connection: close` gives each Range request a clean connection (ffmpeg/mpv
	// reuse a keep-alive mid-body connection badly when seeking); the DLNA/Server
	// hints mark it as a streaming source.
	h.Set("Connection", "close")
	h.Set("Server", "FluxTorrent")
	h.Set("transferMode.dlna.org", "Streaming")
	// Strong ETag (hash/path, hex) exactly like TorrServer — lets players that
	// correlate Range connections to one resource see the same identity.
	h.Set("ETag", `"`+hex.EncodeToString([]byte(hash+"/"+name))+`"`)
}

func writeStreamErr(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, engine.ErrNoPeers):
		writeErr(w, http.StatusGatewayTimeout, "Couldn't find anyone sharing this right now. Try again or pick a different source.")
	case errors.Is(err, engine.ErrNotFound):
		writeErr(w, http.StatusNotFound, err.Error())
	default:
		writeErr(w, http.StatusBadGateway, err.Error())
	}
}

// mediaContentType returns the MIME type for a media/subtitle file by extension,
// or "" to let net/http decide.
func mediaContentType(name string) string {
	switch strings.ToLower(filepath.Ext(name)) {
	case ".mkv":
		return "video/x-matroska"
	case ".mp4", ".m4v":
		return "video/mp4"
	case ".avi":
		return "video/x-msvideo"
	case ".mov":
		return "video/quicktime"
	case ".webm":
		return "video/webm"
	case ".ts", ".m2ts", ".mts":
		return "video/mp2t"
	case ".wmv":
		return "video/x-ms-wmv"
	case ".flv":
		return "video/x-flv"
	case ".mpg", ".mpeg":
		return "video/mpeg"
	case ".ogv":
		return "video/ogg"
	case ".srt":
		return "application/x-subrip"
	case ".ass", ".ssa":
		return "text/x-ssa"
	case ".vtt":
		return "text/vtt"
	case ".sub":
		return "text/plain; charset=utf-8"
	default:
		return ""
	}
}

// --- settings & rules ---

func (s *Server) getSettings(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, s.store.Get())
}

// EnableRestart turns on POST /api/restart; request is called (once per
// accepted request) after the response is written. Without it the endpoint
// answers 501.
func (s *Server) EnableRestart(request func()) { s.restart = request }

// postRestart restarts FluxTorrent so client-level settings (BitTorrent port,
// DHT, IPv6, µTP, encryption) take effect. It is refused on an install with no
// authentication: there any web page could trigger it with a simple cross-site
// POST, turning it into a denial of service.
func (s *Server) postRestart(w http.ResponseWriter, r *http.Request) {
	if !s.authConfigured() {
		writeErr(w, http.StatusForbidden, "restart from the UI needs a login password or an API token")
		return
	}
	if s.restart == nil {
		writeErr(w, http.StatusNotImplemented, "restart is not available on this platform")
		return
	}
	writeJSON(w, http.StatusAccepted, map[string]string{"status": "restarting"})
	if f, ok := w.(http.Flusher); ok {
		f.Flush()
	}
	s.restart()
}

// getRestart tells the UI whether it can offer a restart and which saved
// settings are waiting for one.
func (s *Server) getRestart(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, map[string]any{
		"available": s.restart != nil && s.authConfigured(),
		"pending":   restartPending(s.bootNet, s.store.Get().Net),
	})
}

// restartPending lists the client-level settings (as JSON paths) whose saved
// value differs from the one the running BitTorrent client started with.
func restartPending(boot, now config.Net) []string {
	pending := []string{}
	add := func(changed bool, field string) {
		if changed {
			pending = append(pending, field)
		}
	}
	add(boot.BTPort != now.BTPort, "net.btPort")
	add(boot.DHT != now.DHT, "net.dht")
	add(boot.EncryptHeaders != now.EncryptHeaders, "net.encryptHeaders")
	add(boot.UTP != now.UTP, "net.utp")
	add(boot.IPv6 != now.IPv6, "net.ipv6")
	return pending
}

// getSettingsEnv lists the settings that FT_* variables override at every boot.
// It is separate from GET /api/settings so that response keeps its exact shape,
// and PUT never sees (or stores) it.
func (s *Server) getSettingsEnv(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, map[string]any{"locked": config.EnvLocks()})
}

// decodeSettings reads a settings body onto the current settings, so a client
// that does not know a newer field (an older UI, a script) keeps its value
// instead of zeroing it.
func decodeSettings(body io.Reader, cur config.Settings) (config.Settings, error) {
	// cur shares its slices with the live settings: decode into a private copy
	// so a body never writes into them.
	cur.Trackers.List = append([]string(nil), cur.Trackers.List...)
	err := json.NewDecoder(body).Decode(&cur)
	return cur, err
}

func (s *Server) putSettings(w http.ResponseWriter, r *http.Request) {
	cfg, err := decodeSettings(r.Body, s.store.Get())
	if err != nil {
		writeErr(w, http.StatusBadRequest, "invalid settings body")
		return
	}
	// Strict mode must always keep an admin credential, or nobody could manage
	// the server any more (access-control contract, rule 4).
	if cfg.APIToken == "" && s.store.Get().APIToken != "" && !s.auth.loginEnabled() && s.store.Security().Strict {
		writeErr(w, http.StatusConflict, "strict mode is on and the API token is the only admin credential: turn strict mode off before removing it")
		return
	}
	if err := s.store.Put(cfg); err != nil {
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	s.eng.ApplyRateLimits(s.store.Get().Net) // hot-apply speed caps (SPEC §6.3)
	writeJSON(w, http.StatusOK, s.store.Get())
}

func (s *Server) getRules(w http.ResponseWriter, r *http.Request) {
	rl, _ := s.store.Rules()
	writeJSON(w, http.StatusOK, rl)
}

func (s *Server) putRules(w http.ResponseWriter, r *http.Request) {
	var rl []config.Rule
	if err := json.NewDecoder(r.Body).Decode(&rl); err != nil {
		writeErr(w, http.StatusBadRequest, "rules must be a JSON array")
		return
	}
	if err := s.store.PutRules(rl); err != nil {
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, rl)
}

func (s *Server) health(w http.ResponseWriter, r *http.Request) {
	cfg := s.store.Get()
	writeJSON(w, http.StatusOK, map[string]any{
		"version":        Version,
		"uptime":         int(time.Since(s.start).Seconds()),
		"activeTorrents": len(s.eng.List()),
		"cacheMode":      cfg.Cache.Mode,
	})
}

// --- stats broadcast loop (SPEC §7 ~1/s) ---

func (s *Server) broadcastLoop() {
	t := time.NewTicker(time.Second)
	defer t.Stop()
	for range t.C {
		if s.hub.count() == 0 {
			continue // stay idle when nobody's watching (SPEC §9 ultra-light idle)
		}
		s.hub.broadcast(event{Type: "stats", Torrents: s.eng.List()})
	}
}

// --- helpers ---

// Version is set at build time via -ldflags, defaults below.
var Version = "0.4.1"

func parseRangeStart(h string) int64 {
	if !strings.HasPrefix(h, "bytes=") {
		return 0
	}
	spec := strings.TrimPrefix(h, "bytes=")
	if i := strings.IndexByte(spec, '-'); i > 0 {
		if n, err := strconv.ParseInt(spec[:i], 10, 64); err == nil {
			return n
		}
	}
	return 0
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

func writeErr(w http.ResponseWriter, status int, msg string) {
	writeJSON(w, status, map[string]string{"error": msg})
}
