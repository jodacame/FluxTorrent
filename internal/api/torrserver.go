package api

// TorrServer compatibility layer.
//
// This module exposes a subset of the TorrServer (MatriX) HTTP API mapped onto
// the FluxTorrent engine, so existing TorrServer clients (LumoraTV, TorrServe,
// Lampa, TorrServe-ktor, etc.) can point at FluxTorrent unchanged. It is kept
// in its own file so the native `/api/*` surface stays clean and the mapping is
// easy to audit or extend for other servers.
//
// Implemented endpoints:
//   GET  /echo                         → version probe (clients use it to detect the server)
//   POST /torrents  {action,...}       → list | add | get | rem | drop | set
//   GET  /stream/{name}?link&index&play→ stream a file (link = hash or magnet)
//   GET  /stream?link&index&play       → same, nameless variant
//   GET  /play/{hash}/{index}          → stream shortcut
//   POST /settings  {action,sets}      → get | set (best-effort field mapping)
//   GET  /playlist[/{name}]?hash        → M3U of one torrent's playable files
//   GET  /playlistall/all.m3u          → M3U of every active torrent's playlist
//
// Compatibility notes:
//   • TorrServer file indexes are 1-based (file_stats[].id); FluxTorrent is
//     0-based. The mapping is handled here (engineIndex = tsIndex - 1).
//   • These routes stay open (no bearer token), matching TorrServer's default
//     and keeping saved player URLs working without credentials.

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"mime"
	"net/http"
	"net/url"
	"path"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/jodacame/fluxtorrent/internal/config"
	"github.com/jodacame/fluxtorrent/internal/engine"
)

// registerTorrServer wires the compatibility routes onto the mux.
func (s *Server) registerTorrServer(mux *http.ServeMux) {
	mux.HandleFunc("GET /echo", s.tsEcho)
	mux.HandleFunc("POST /torrents", s.tsTorrents)
	mux.HandleFunc("GET /stream/{name}", s.tsStream)
	mux.HandleFunc("GET /stream", s.tsStream)
	mux.HandleFunc("GET /play/{hash}/{index}", s.tsPlay)
	mux.HandleFunc("POST /settings", s.tsSettings)
	mux.HandleFunc("GET /playlist", s.tsPlaylistRoute)
	mux.HandleFunc("GET /playlist/{name}", s.tsPlaylistRoute)
	mux.HandleFunc("GET /playlistall/all.m3u", s.tsPlaylistAll)
}

// GET /echo — version string used by clients to detect the server.
func (s *Server) tsEcho(w http.ResponseWriter, _ *http.Request) {
	w.Header().Set("Content-Type", "text/plain; charset=utf-8")
	_, _ = fmt.Fprintf(w, "FluxTorrent %s (TorrServer-compatible)", Version)
}

// tsTorrentRequest is the TorrServer /torrents control body.
type tsTorrentRequest struct {
	Action string `json:"action"`
	Link   string `json:"link"`
	Hash   string `json:"hash"`
	Title  string `json:"title"`
}

// POST /torrents — the main TorrServer control endpoint.
func (s *Server) tsTorrents(w http.ResponseWriter, r *http.Request) {
	var req tsTorrentRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeErr(w, http.StatusBadRequest, "invalid body")
		return
	}
	switch req.Action {
	case "list":
		out := make([]map[string]any, 0)
		for _, info := range s.eng.List() {
			out = append(out, tsObject(info))
		}
		writeJSON(w, http.StatusOK, out)

	case "add":
		ctx, cancel := context.WithTimeout(r.Context(), 90*time.Second)
		defer cancel()
		res, err := s.eng.Add(ctx, req.Link)
		if err != nil {
			log.Printf("torrserver add failed: link=%s err=%v", redactedLink(req.Link), err)
			writeErr(w, http.StatusBadGateway, err.Error())
			return
		}
		log.Printf("torrserver add: hash=%s name=%q files=%d", res.Hash, res.Name, len(res.Files))
		if info, ok := s.eng.Get(res.Hash); ok {
			writeJSON(w, http.StatusOK, tsObject(*info))
			return
		}
		writeJSON(w, http.StatusOK, tsAddResult(res))

	case "get":
		info, ok := s.eng.Get(req.Hash)
		if !ok {
			writeErr(w, http.StatusNotFound, "torrent not found")
			return
		}
		writeJSON(w, http.StatusOK, tsObject(*info))

	case "rem":
		// Destructive: never needed to play, so it requires credentials when auth
		// is on (a bare player only does add/get/drop).
		if !s.requireAuth(w, r) {
			return
		}
		// Torrents under a seeding obligation (private auto-seed or a keepSeed
		// rule) have their own ratio/time targets — a client "remove" must not
		// delete them; the seed enforcer drops them once the target is met.
		// Everything else is removed as asked.
		if s.isSeedProtected(req.Hash) {
			log.Printf("torrserver rem ignored: %s is seed-protected (keeps seeding)", req.Hash)
			w.WriteHeader(http.StatusOK)
			return
		}
		// Retire (not a bare drop) so the files are cleaned on the normal
		// schedule instead of being left on disk untracked (SPEC §6.1).
		s.eng.Retire(req.Hash)
		w.WriteHeader(http.StatusOK)

	case "drop":
		if s.isSeedProtected(req.Hash) {
			log.Printf("torrserver drop ignored: %s is seed-protected (keeps seeding)", req.Hash)
			w.WriteHeader(http.StatusOK)
			return
		}
		_ = s.eng.Drop(req.Hash)
		w.WriteHeader(http.StatusOK)

	case "set":
		// Server-state change: gated behind auth. Title/category edits are
		// cosmetic in FluxTorrent, so this stays a no-op once authorized.
		if !s.requireAuth(w, r) {
			return
		}
		w.WriteHeader(http.StatusOK)

	default:
		writeErr(w, http.StatusBadRequest, "unknown action: "+req.Action)
	}
}

// redactedLink makes a torrent link safe to log. Indexer download URLs carry
// apikeys in the query and magnet tracker params can embed passkeys, so only
// the identifying part is kept: scheme://host/path for URLs, the btih for
// magnets, and plain hashes as-is.
func redactedLink(link string) string {
	if strings.HasPrefix(link, "magnet:") {
		if m := btihRe.FindString(link); m != "" {
			return "magnet:?xt=" + m
		}
		return "magnet:?REDACTED"
	}
	if u, err := url.Parse(link); err == nil && u.Scheme != "" {
		u.RawQuery, u.Fragment, u.User = "", "", nil
		return u.String()
	}
	return link // bare infohash
}

var btihRe = regexp.MustCompile(`urn:btih:[0-9a-zA-Z]+`)

// isSeedProtected reports whether the hash is an active torrent under a seeding
// obligation — private auto-seed OR a `keepSeed` rule (both set KeepSeed). Such
// torrents must survive a client drop/remove; the seed enforcer drops them only
// once their configured ratio/time target is met. Share back is the owner's
// choice, not an obligation: a client drop still ends it, as before.
func (s *Server) isSeedProtected(hash string) bool {
	info, ok := s.eng.Get(hash)
	return ok && info.KeepSeed && !info.ShareBack
}

// GET /stream/{name}?link={hash|magnet}&index={1-based}&play
func (s *Server) tsStream(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	link := q.Get("link")
	if link == "" {
		writeErr(w, http.StatusBadRequest, "missing link parameter")
		return
	}
	idx := tsIndex(q.Get("index"))

	// Resolve the hash: a bare infohash goes through the shared resolver (wake
	// from the stored record, else add by hash); a magnet or URL is added
	// (idempotent when already active).
	ctx, cancel := context.WithTimeout(r.Context(), s.resolveTimeout(r))
	defer cancel()
	var hash string
	if isInfoHash(link) {
		h, err := s.ensureActive(ctx, link)
		if err != nil {
			writeErr(w, http.StatusBadGateway, err.Error())
			return
		}
		hash = h
	} else {
		res, err := s.eng.Add(ctx, link)
		if err != nil {
			writeErr(w, http.StatusBadGateway, err.Error())
			return
		}
		hash = res.Hash
	}

	// ?stat → JSON torrent object; ?m3u → playlist; otherwise stream bytes.
	if q.Has("stat") {
		if info, ok := s.eng.Get(hash); ok {
			writeJSON(w, http.StatusOK, tsObject(*info))
			return
		}
		writeErr(w, http.StatusNotFound, "torrent not found")
		return
	}
	if q.Has("m3u") {
		s.tsPlaylist(w, r, hash)
		return
	}

	s.serveStream(w, r, hash, idx)
}

// GET /play/{hash}/{index} — streaming shortcut (1-based index).
func (s *Server) tsPlay(w http.ResponseWriter, r *http.Request) {
	idx := tsIndex(r.PathValue("index"))
	hash := r.PathValue("hash")
	if !isInfoHash(hash) {
		writeErr(w, http.StatusNotFound, "torrent not found")
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), s.resolveTimeout(r))
	defer cancel()
	hash, err := s.ensureActive(ctx, hash)
	if err != nil {
		writeErr(w, http.StatusBadGateway, err.Error())
		return
	}
	s.serveStream(w, r, hash, idx)
}

// GET /playlist[/{name}]?hash={infohash} — M3U of one torrent's playable files,
// the list TorrServe hands to external players ("play all", Kodi). It only
// wakes a torrent FluxTorrent already knows: an unknown hash is 404, as in
// TorrServer, instead of a slow add by bare hash. `fromlast` is accepted and
// ignored — it needs watched marks, which FluxTorrent does not keep.
func (s *Server) tsPlaylistRoute(w http.ResponseWriter, r *http.Request) {
	hash := r.URL.Query().Get("hash")
	if !isInfoHash(hash) {
		writeErr(w, http.StatusBadRequest, "missing or invalid hash parameter")
		return
	}
	hash = strings.ToLower(hash)
	if _, ok := s.eng.Get(hash); !ok {
		ctx, cancel := context.WithTimeout(r.Context(), s.resolveTimeout(r))
		defer cancel()
		if _, err := s.eng.Ensure(ctx, hash); err != nil {
			if errors.Is(err, engine.ErrUnknownTorrent) {
				writeErr(w, http.StatusNotFound, "torrent not found")
				return
			}
			writeErr(w, http.StatusBadGateway, err.Error())
			return
		}
	}
	s.tsPlaylist(w, r, hash)
}

// GET /playlistall/all.m3u — one entry per active torrent, each pointing at
// that torrent's own playlist (players open it as a nested list).
func (s *Server) tsPlaylistAll(w http.ResponseWriter, r *http.Request) {
	base, auth := playlistBase(r)
	var b strings.Builder
	b.WriteString("#EXTM3U\n")
	for _, info := range s.eng.List() {
		name := m3uTitle(info.Name)
		fmt.Fprintf(&b, "#EXTINF:0 type=\"playlist\",%s\n", name)
		fmt.Fprintf(&b, "%splaylist/%s.m3u?hash=%s%s\n", base, url.PathEscape(info.Name), info.Hash, auth)
	}
	writeM3U(w, "all.m3u", b.String())
}

// tsPlaylist returns an M3U playlist of the playable files of an active
// torrent (also served by /stream?link=…&m3u).
func (s *Server) tsPlaylist(w http.ResponseWriter, r *http.Request, hash string) {
	info, ok := s.eng.Get(hash)
	if !ok {
		writeErr(w, http.StatusNotFound, "torrent not found")
		return
	}
	base, auth := playlistBase(r)
	writeM3U(w, info.Name+".m3u", m3uFiles(*info, base, auth))
}

// m3uFiles lists the playable files as TorrServer does: the file name as the
// title and a /stream link with the 1-based index.
func m3uFiles(info engine.Info, base, auth string) string {
	var b strings.Builder
	b.WriteString("#EXTM3U\n")
	for _, f := range info.Files {
		if !f.Playable {
			continue
		}
		name := path.Base(f.Path)
		fmt.Fprintf(&b, "#EXTINF:0,%s\n", m3uTitle(name))
		fmt.Fprintf(&b, "%sstream/%s?link=%s&index=%d&play%s\n",
			base, url.PathEscape(name), info.Hash, f.Index+1, auth)
	}
	return b.String()
}

// playlistBase returns the base URL for links in a playlist and the query
// suffix that keeps them playable: links follow the scheme, host and /k/<key>
// prefix the client used, and carry its ?token= when it sent one, because the
// external player that opens the list sends no credentials of its own.
func playlistBase(r *http.Request) (base, auth string) {
	if tok := r.URL.Query().Get("token"); tok != "" {
		auth = "&token=" + url.QueryEscape(tok)
	}
	return requestBaseURL(r), auth
}

// m3uTitle keeps a torrent or file name on its own #EXTINF line: a line break
// in a name would otherwise start a new playlist entry.
func m3uTitle(name string) string {
	return strings.NewReplacer("\r", " ", "\n", " ").Replace(name)
}

func writeM3U(w http.ResponseWriter, filename, body string) {
	w.Header().Set("Content-Type", "audio/x-mpegurl")
	cd := mime.FormatMediaType("attachment", map[string]string{"filename": filename})
	if cd == "" { // a name mime cannot encode (e.g. control characters)
		cd = `attachment; filename="playlist.m3u"`
	}
	w.Header().Set("Content-Disposition", cd)
	_, _ = io.WriteString(w, body)
}

// POST /settings — get/set in TorrServer field names (best-effort mapping).
func (s *Server) tsSettings(w http.ResponseWriter, r *http.Request) {
	raw, err := io.ReadAll(io.LimitReader(r.Body, maxSettingsBody))
	if err != nil {
		writeErr(w, http.StatusBadRequest, "invalid body")
		return
	}
	var keys map[string]json.RawMessage
	if err := json.Unmarshal(raw, &keys); err != nil {
		writeErr(w, http.StatusBadRequest, "invalid body")
		return
	}
	// The Stremio app posts its own settings object here (no "action", always
	// "btMaxConnections") and expects {"success":true}. It is acknowledged
	// without changing anything: players must not change server settings, and
	// FluxTorrent's UI is where they live. Every TorrServer body has "action".
	_, hasAction := keys["action"]
	_, isStremio := keys["btMaxConnections"]
	if !hasAction && isStremio {
		writeJSON(w, http.StatusOK, map[string]bool{"success": true})
		return
	}
	var req struct {
		Action string         `json:"action"`
		Sets   map[string]any `json:"sets"`
	}
	if err := json.Unmarshal(raw, &req); err != nil {
		writeErr(w, http.StatusBadRequest, "invalid body")
		return
	}
	cfg := s.store.Get()
	if req.Action == "set" && req.Sets != nil {
		// Changing server settings requires credentials when auth is on; players
		// only ever read settings (action "get").
		if !s.requireAuth(w, r) {
			return
		}
		if v, ok := req.Sets["CacheSize"]; ok {
			if mb, ok := toInt(v); ok && mb > 0 {
				cfg.Cache.SizeMB = mb / (1 << 20) // TorrServer CacheSize is bytes
				if cfg.Cache.SizeMB < 64 {
					cfg.Cache.SizeMB = mb // tolerate clients that send MB
				}
			}
		}
		if v, ok := req.Sets["ReaderReadAHead"]; ok {
			if pct, ok := toInt(v); ok && pct > 0 {
				cfg.Cache.ReadaheadMB = pct
			}
		}
		_ = s.store.Put(cfg)
		cfg = s.store.Get()
	}
	writeJSON(w, http.StatusOK, tsSettingsObject(cfg))
}

// maxSettingsBody bounds a /settings request body; real ones are a few hundred
// bytes.
const maxSettingsBody = 64 << 10

// --- mapping helpers ---

// tsObject maps a FluxTorrent Info to a TorrServer torrent object.
func tsObject(info engine.Info) map[string]any {
	files := make([]map[string]any, 0, len(info.Files))
	for _, f := range info.Files {
		files = append(files, map[string]any{
			"id":     f.Index + 1, // TorrServer is 1-based
			"path":   f.Path,
			"length": f.SizeB,
		})
	}
	stat, statStr := tsStat(info.Stats.State)
	return map[string]any{
		"title":        info.Name,
		"name":         info.Name,
		"poster":       "",
		"hash":         info.Hash,
		"stat":         stat,
		"stat_string":  statStr,
		"torrent_size": info.SizeB,
		"file_stats":   files,
		// extra live fields some clients surface
		"download_speed":    info.Stats.DownKbps * 1000 / 8,
		"upload_speed":      info.Stats.UpKbps * 1000 / 8,
		"active_peers":      info.Stats.Peers,
		"total_peers":       info.Stats.Peers,
		"connected_seeders": info.Stats.Seeders,
		"preloaded_bytes":   int64(info.Stats.Progress * float64(info.SizeB)),
	}
}

// tsAddResult maps an AddResult (when not yet listed) to a minimal TS object.
func tsAddResult(res *engine.AddResult) map[string]any {
	files := make([]map[string]any, 0, len(res.Files))
	for _, f := range res.Files {
		files = append(files, map[string]any{"id": f.Index + 1, "path": f.Path, "length": f.SizeB})
	}
	return map[string]any{
		"title": res.Name, "name": res.Name, "hash": res.Hash,
		"stat": 4, "stat_string": "Torrent working", "file_stats": files,
	}
}

// tsStat maps an engine state to TorrServer's numeric stat + string.
// TorrServer enum: 1 added, 2 getting info, 3 preload, 4 working, 5 closed.
func tsStat(state string) (int, string) {
	switch state {
	case "fetching":
		return 2, "Torrent getting info"
	case "searching":
		return 3, "Torrent preload"
	default: // downloading/playing/ready/seeding
		return 4, "Torrent working"
	}
}

func tsSettingsObject(cfg config.Settings) map[string]any {
	return map[string]any{
		"CacheSize":       cfg.Cache.SizeMB * (1 << 20),
		"ReaderReadAHead": cfg.Cache.ReadaheadMB,
		"PreloadBuffer":   false,
		"EnableDebug":     false,
	}
}

// tsIndex parses a 1-based TorrServer index into a 0-based engine index.
func tsIndex(s string) int {
	n, err := strconv.Atoi(s)
	if err != nil || n < 1 {
		return 0
	}
	return n - 1
}

func toInt(v any) (int, bool) {
	switch n := v.(type) {
	case float64:
		return int(n), true
	case int:
		return n, true
	case string:
		i, err := strconv.Atoi(n)
		return i, err == nil
	}
	return 0, false
}
