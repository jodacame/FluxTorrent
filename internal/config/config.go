// Package config holds FluxTorrent settings + rules and persists them in bbolt.
package config

import (
	"encoding/json"
	"net/url"
	"os"
	"strconv"
	"strings"
	"sync"

	bolt "go.etcd.io/bbolt"
)

// Cache settings (SPEC §6.1).
type Cache struct {
	Mode        string `json:"mode"`        // "ram" | "disk"
	SizeMB      int    `json:"sizeMB"`      // RAM ring-buffer cap
	Path        string `json:"path"`        // disk storage root
	ReadaheadMB int    `json:"readaheadMB"` // bytes prioritized ahead of read head
}

// Seed settings (SPEC §6.2).
type Seed struct {
	Enabled           bool    `json:"enabled"`
	DropAfterPlayback bool    `json:"dropAfterPlayback"`
	MaxRatio          float64 `json:"maxRatio"`   // 0 = ∞
	MaxMinutes        int     `json:"maxMinutes"` // 0 = ∞

	// Smart private-tracker seeding (SPEC §6.2): torrents flagged "private"
	// (BEP27) come from private trackers that enforce ratio/time. When enabled,
	// FluxTorrent auto-seeds them to these targets (OR semantics) without needing
	// an explicit rule, and forces disk storage so they can be shared.
	PrivateAuto       bool    `json:"privateAuto"`
	PrivateMaxRatio   float64 `json:"privateMaxRatio"`
	PrivateMaxMinutes int     `json:"privateMaxMinutes"`
	// PrivateDownloadAll makes an auto-seeded private torrent download the
	// whole content once idle, so it can be shared and watched later. Off, it
	// shares only the pieces it already has (decision 0001).
	PrivateDownloadAll bool `json:"privateDownloadAll"`
}

// Net settings (SPEC §6.3). The lower block is "advanced" — sensible defaults,
// rarely touched; some are client-level and apply on restart.
type Net struct {
	ListenHost string `json:"listenHost"`
	ListenPort int    `json:"listenPort"`
	BTPort     int    `json:"btPort"`
	DHT        bool   `json:"dht"`
	MaxConns   int    `json:"maxConns"`
	DownKbps   int    `json:"downKbps"`
	UpKbps     int    `json:"upKbps"`

	// Advanced (SPEC §6.3)
	EncryptHeaders       bool `json:"encryptHeaders"`       // force header obfuscation/encryption
	IPv6                 bool `json:"ipv6"`                 // allow IPv6 peers
	UTP                  bool `json:"utp"`                  // allow µTP transport
	DisconnectTimeoutSec int  `json:"disconnectTimeoutSec"` // drop an idle, non-seeding torrent after N s (0 = off)
}

// Trackers settings: public trackers that help a public torrent find peers.
// A bare infohash (Moisa and other TorrServer clients send one) otherwise
// depends on DHT alone, which often never answers. Off by default.
type Trackers struct {
	// AutoAdd adds List to public torrents: up front to a link with no tracker
	// of its own (removed again if the torrent turns out private), and to any
	// other link once its metadata says it is public.
	AutoAdd bool `json:"autoAdd"`
	// List is the trackers to add. Empty = none.
	List []string `json:"list"`
}

// Limits settings (SPEC §6.3).
type Limits struct {
	MaxActiveTorrents int `json:"maxActiveTorrents"`
	// CountSeeding makes torrents that only seed count toward
	// MaxActiveTorrents. Off (default), the limit is for playback only
	// (decision 0001).
	CountSeeding bool `json:"countSeeding,omitempty"`
}

// Compressed-release handling (SPEC §6.5).
type Compressed struct {
	Reject bool `json:"reject"`
}

// Disk retention: auto-free space in disk mode by removing content once it is no
// longer needed, and cap the disk-cache directory so it can never fill up.
type Disk struct {
	MaxGB               int  `json:"maxGB"`               // hard cap for the disk-cache dir; 0 = no cap
	GraceMinutes        int  `json:"graceMinutes"`        // safety window before deleting public content (0 = immediate)
	DeleteAfterSeed     bool `json:"deleteAfterSeed"`     // delete files once a seed ratio/time target is met
	DeleteAfterPlayback bool `json:"deleteAfterPlayback"` // disk mode: delete leftover files after playback / idle timeout
}

// Settings is the full config object persisted in bbolt.
type Settings struct {
	Cache             Cache      `json:"cache"`
	Seed              Seed       `json:"seed"`
	Net               Net        `json:"net"`
	Trackers          Trackers   `json:"trackers"`
	Limits            Limits     `json:"limits"`
	Compressed        Compressed `json:"compressed"`
	Disk              Disk       `json:"disk"`
	NoPeersTimeoutSec int        `json:"noPeersTimeoutSec"`
	// ReleaseDelaySec keeps a torrent loaded for N s after its last stream
	// closes before drop-after-playback / delete-after-playback act on it.
	// Players close and reopen connections on every seek; releasing at once
	// threw the cache and peers away each time (0 = release at once).
	ReleaseDelaySec int    `json:"releaseDelaySec"`
	APIToken        string `json:"apiToken"`
}

// SeedTarget overrides global seed limits for a keepSeed rule.
type SeedTarget struct {
	MaxRatio   float64 `json:"maxRatio"`
	MaxMinutes int     `json:"maxMinutes"`
	// DownloadAll: nil or true downloads the whole content to seed it (the
	// keepSeed default); false shares only the pieces already downloaded.
	DownloadAll *bool `json:"downloadAll,omitempty"`
}

// Rule is a single match→action entry (SPEC §6.4).
type Rule struct {
	Match struct {
		Field string `json:"field"` // indexer|tracker|name
		Op    string `json:"op"`    // equals|contains|regex
		Value string `json:"value"`
	} `json:"match"`
	Action   string      `json:"action"` // reject|prefer|forceDisk|forceRam|keepSeed
	Seed     *SeedTarget `json:"seed,omitempty"`
	MaxConns int         `json:"maxConns,omitempty"` // per-torrent connection cap override (0 = inherit)
	Note     string      `json:"note"`
}

// maxReleaseDelaySec caps ReleaseDelaySec: an hour is far past any seek or
// reconnect, and a longer hold only keeps idle torrents connected to peers.
const maxReleaseDelaySec = 3600

// DefaultTrackers are well-known, long-lived open trackers.
var DefaultTrackers = []string{
	"udp://tracker.opentrackr.org:1337/announce",
	"udp://open.demonii.com:1337/announce",
	"udp://open.stealth.si:80/announce",
	"udp://tracker.torrent.eu.org:451/announce",
	"udp://exodus.desync.com:6969/announce",
	"udp://explodie.org:6969/announce",
	"udp://open.tracker.cl:1337/announce",
	"udp://tracker.dler.org:6969/announce",
}

// Bounds of Trackers.List: generous for any real list, small enough that a bad
// PUT cannot bloat the settings document or every torrent's announce list.
const (
	maxTrackers      = 50
	maxTrackerURLLen = 512
)

// Defaults returns the SPEC default settings.
func Defaults() Settings {
	return Settings{
		Cache:             Cache{Mode: "ram", SizeMB: 1024, Path: "/downloads", ReadaheadMB: 64},
		Seed:              Seed{Enabled: false, DropAfterPlayback: true, MaxRatio: 0, MaxMinutes: 0, PrivateAuto: true, PrivateMaxRatio: 1.0, PrivateMaxMinutes: 4320, PrivateDownloadAll: true},
		Net:               Net{ListenHost: "0.0.0.0", ListenPort: 7001, BTPort: 42069, DHT: true, MaxConns: 200, DownKbps: 0, UpKbps: 0, EncryptHeaders: false, IPv6: true, UTP: true, DisconnectTimeoutSec: 0},
		Trackers:          Trackers{List: append([]string(nil), DefaultTrackers...)},
		Limits:            Limits{MaxActiveTorrents: 8},
		Compressed:        Compressed{Reject: true},
		Disk:              Disk{MaxGB: 0, GraceMinutes: 60, DeleteAfterSeed: true, DeleteAfterPlayback: true},
		NoPeersTimeoutSec: 60,
		ReleaseDelaySec:   60,
		APIToken:          "",
	}
}

var (
	bSettings = []byte("settings")
	bRules    = []byte("rules")
	bTorrents = []byte("torrents")
	kSettings = []byte("current")
	kRules    = []byte("current")
)

// TorrentRecord is the persisted resume/seed state (SPEC §8).
type TorrentRecord struct {
	Hash             string  `json:"hash"`
	Link             string  `json:"link"`
	Name             string  `json:"name"`
	AddedAt          int64   `json:"addedAt"`
	LastPlayedAt     int64   `json:"lastPlayedAt"`
	StorageMode      string  `json:"storageMode"`
	BytesUp          int64   `json:"bytesUp"`
	BytesDown        int64   `json:"bytesDown"`
	SeedUntilRatio   float64 `json:"seedUntilRatio"`
	SeedUntilMinutes int     `json:"seedUntilMinutes"`
	SeedStartedAt    int64   `json:"seedStartedAt"`
	// PendingDeleteAt marks public disk content slated for deletion once the
	// grace window elapses (unix seconds; 0 = not pending). Re-adding the torrent
	// clears it (the returning viewer resumes from the retained files).
	PendingDeleteAt int64 `json:"pendingDeleteAt"`
	// Seeding marks a torrent that keeps sharing after playback (keepSeed
	// rule, private auto-seed or Share back): it is resumed on start whatever
	// its targets, including unlimited ones. Older records rely on the targets.
	Seeding bool `json:"seeding,omitempty"`
	// ShareBack marks a torrent shared by Settings -> Sharing -> Share back
	// rather than by a rule or the private auto-seed (decision 0001).
	ShareBack bool `json:"shareBack,omitempty"`
}

// Store is the bbolt-backed config + state store. Safe for concurrent use.
type Store struct {
	db  *bolt.DB
	mu  sync.RWMutex
	cur Settings
	sec SecurityPolicy
}

// Open opens (or creates) the bbolt database at path and loads settings,
// applying env-var overrides and persisting the result.
func Open(path string) (*Store, error) {
	db, err := bolt.Open(path, 0o600, nil)
	if err != nil {
		return nil, err
	}
	s := &Store{db: db}
	if err := db.Update(func(tx *bolt.Tx) error {
		for _, b := range [][]byte{bSettings, bRules, bTorrents} {
			if _, err := tx.CreateBucketIfNotExists(b); err != nil {
				return err
			}
		}
		raw := tx.Bucket(bSettings).Get(kSettings)
		cfg := Defaults()
		if raw != nil {
			_ = json.Unmarshal(raw, &cfg)
		}
		applyEnv(&cfg)
		s.cur = cfg
		out, _ := json.Marshal(cfg)
		if err := tx.Bucket(bSettings).Put(kSettings, out); err != nil {
			return err
		}
		sec, err := loadSecurity(tx)
		if err != nil {
			return err
		}
		s.sec = sec
		return nil
	}); err != nil {
		_ = db.Close()
		return nil, err
	}
	return s, nil
}

// Close flushes and closes the database.
func (s *Store) Close() error { return s.db.Close() }

// Get returns a copy of the current settings.
func (s *Store) Get() Settings {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.cur
}

// Put validates, persists and hot-swaps the settings.
func (s *Store) Put(cfg Settings) error {
	normalize(&cfg)
	out, err := json.Marshal(cfg)
	if err != nil {
		return err
	}
	if err := s.db.Update(func(tx *bolt.Tx) error {
		return tx.Bucket(bSettings).Put(kSettings, out)
	}); err != nil {
		return err
	}
	s.mu.Lock()
	s.cur = cfg
	s.mu.Unlock()
	return nil
}

// Rules returns the persisted ordered rule list.
func (s *Store) Rules() ([]Rule, error) {
	var rules []Rule
	err := s.db.View(func(tx *bolt.Tx) error {
		raw := tx.Bucket(bRules).Get(kRules)
		if raw == nil {
			return nil
		}
		return json.Unmarshal(raw, &rules)
	})
	if rules == nil {
		rules = []Rule{}
	}
	return rules, err
}

// PutRules persists the ordered rule list.
func (s *Store) PutRules(rules []Rule) error {
	out, err := json.Marshal(rules)
	if err != nil {
		return err
	}
	return s.db.Update(func(tx *bolt.Tx) error {
		return tx.Bucket(bRules).Put(kRules, out)
	})
}

// Torrents returns all persisted torrent records.
func (s *Store) Torrents() ([]TorrentRecord, error) {
	var recs []TorrentRecord
	err := s.db.View(func(tx *bolt.Tx) error {
		return tx.Bucket(bTorrents).ForEach(func(_, v []byte) error {
			var r TorrentRecord
			if err := json.Unmarshal(v, &r); err != nil {
				return nil // skip corrupt entries
			}
			recs = append(recs, r)
			return nil
		})
	})
	return recs, err
}

// SaveTorrent upserts a torrent record.
func (s *Store) SaveTorrent(r TorrentRecord) error {
	out, err := json.Marshal(r)
	if err != nil {
		return err
	}
	return s.db.Update(func(tx *bolt.Tx) error {
		return tx.Bucket(bTorrents).Put([]byte(r.Hash), out)
	})
}

// GetTorrent returns a persisted record by hash (ok=false if absent).
func (s *Store) GetTorrent(hash string) (TorrentRecord, bool) {
	var r TorrentRecord
	found := false
	_ = s.db.View(func(tx *bolt.Tx) error {
		raw := tx.Bucket(bTorrents).Get([]byte(hash))
		if raw == nil {
			return nil
		}
		if json.Unmarshal(raw, &r) == nil {
			found = true
		}
		return nil
	})
	return r, found
}

// UpdateTorrent applies fn to the stored record of hash inside one write
// transaction, so concurrent updates of different fields do not overwrite each
// other. It reports false, changing nothing, when there is no such record.
func (s *Store) UpdateTorrent(hash string, fn func(*TorrentRecord)) (bool, error) {
	found := false
	err := s.db.Update(func(tx *bolt.Tx) error {
		b := tx.Bucket(bTorrents)
		raw := b.Get([]byte(hash))
		if raw == nil {
			return nil
		}
		var r TorrentRecord
		if err := json.Unmarshal(raw, &r); err != nil {
			return err
		}
		fn(&r)
		out, err := json.Marshal(r)
		if err != nil {
			return err
		}
		found = true
		return b.Put([]byte(hash), out)
	})
	return found && err == nil, err
}

// DeleteTorrent removes a torrent record.
func (s *Store) DeleteTorrent(hash string) error {
	return s.db.Update(func(tx *bolt.Tx) error {
		return tx.Bucket(bTorrents).Delete([]byte(hash))
	})
}

func normalize(cfg *Settings) {
	if cfg.Cache.Mode != "disk" {
		cfg.Cache.Mode = "ram"
	}
	if cfg.Cache.SizeMB < 64 {
		cfg.Cache.SizeMB = 64
	}
	if cfg.Cache.ReadaheadMB < 1 {
		cfg.Cache.ReadaheadMB = 1
	}
	if cfg.Cache.Path == "" {
		cfg.Cache.Path = "/downloads"
	}
	if cfg.Net.ListenHost == "" {
		cfg.Net.ListenHost = "0.0.0.0"
	}
	if cfg.Net.ListenPort == 0 {
		cfg.Net.ListenPort = 7001
	}
	if cfg.Net.BTPort == 0 {
		cfg.Net.BTPort = 42069
	}
	if cfg.Net.MaxConns < 1 {
		cfg.Net.MaxConns = 200
	}
	if cfg.Limits.MaxActiveTorrents < 1 {
		cfg.Limits.MaxActiveTorrents = 8
	}
	if cfg.NoPeersTimeoutSec < 1 {
		cfg.NoPeersTimeoutSec = 60
	}
	if cfg.ReleaseDelaySec < 0 {
		cfg.ReleaseDelaySec = 60
	}
	if cfg.ReleaseDelaySec > maxReleaseDelaySec {
		cfg.ReleaseDelaySec = maxReleaseDelaySec
	}
	cfg.Trackers.List = normalizeTrackers(cfg.Trackers.List)
	if cfg.Disk.MaxGB < 0 {
		cfg.Disk.MaxGB = 0
	}
	if cfg.Disk.GraceMinutes < 0 {
		cfg.Disk.GraceMinutes = 0
	}
}

// normalizeTrackers keeps the valid, distinct tracker URLs (udp, http, https,
// with a host), trimmed, up to maxTrackers. A missing list (settings saved
// before it existed, or a client sending null) gets DefaultTrackers; an empty
// one stays empty, because that is how a user turns the list off.
func normalizeTrackers(in []string) []string {
	if in == nil {
		return append([]string(nil), DefaultTrackers...)
	}
	out := make([]string, 0, len(in))
	seen := make(map[string]bool, len(in))
	for _, raw := range in {
		u := strings.TrimSpace(raw)
		if u == "" || len(u) > maxTrackerURLLen || seen[u] || !validTrackerURL(u) {
			continue
		}
		seen[u] = true
		out = append(out, u)
		if len(out) == maxTrackers {
			break
		}
	}
	return out
}

func validTrackerURL(raw string) bool {
	u, err := url.Parse(raw)
	if err != nil || u.Host == "" || u.Hostname() == "" {
		return false
	}
	switch u.Scheme {
	case "udp", "http", "https":
		return true
	}
	return false
}

// envOverride is one FT_* variable of the boot-time overlay: the settings
// field it overrides (as its JSON path) and how it is applied. A variable that
// is unset, empty or unparsable does nothing.
type envOverride struct {
	env    string
	field  string
	apply  func(cfg *Settings, raw string) bool
	secret bool // its value is never reported (EnvLocks)
}

func envString(set func(*Settings, string)) func(*Settings, string) bool {
	return func(cfg *Settings, raw string) bool { set(cfg, raw); return true }
}

func envNumber(set func(*Settings, int)) func(*Settings, string) bool {
	return func(cfg *Settings, raw string) bool {
		n, err := strconv.Atoi(raw)
		if err != nil || n == 0 {
			return false
		}
		set(cfg, n)
		return true
	}
}

// envOverrides is the single list of FT_* variables that override settings.
var envOverrides = []envOverride{
	{"FT_LISTEN_HOST", "net.listenHost", envString(func(c *Settings, v string) { c.Net.ListenHost = v }), false},
	{"FT_LISTEN_PORT", "net.listenPort", envNumber(func(c *Settings, v int) { c.Net.ListenPort = v }), false},
	{"FT_BT_PORT", "net.btPort", envNumber(func(c *Settings, v int) { c.Net.BTPort = v }), false},
	{"FT_CACHE_MODE", "cache.mode", envString(func(c *Settings, v string) { c.Cache.Mode = v }), false},
	{"FT_CACHE_SIZE_MB", "cache.sizeMB", envNumber(func(c *Settings, v int) { c.Cache.SizeMB = v }), false},
	{"FT_CACHE_PATH", "cache.path", envString(func(c *Settings, v string) { c.Cache.Path = v }), false},
	{"FT_READAHEAD_MB", "cache.readaheadMB", envNumber(func(c *Settings, v int) { c.Cache.ReadaheadMB = v }), false},
	{"FT_API_TOKEN", "apiToken", envString(func(c *Settings, v string) { c.APIToken = v }), true},
}

// EnvLock reports a setting that an FT_* variable overrides at every boot: it
// can still be changed at runtime, but the variable wins again on restart.
type EnvLock struct {
	Field string `json:"field"` // JSON path in Settings, e.g. "net.btPort"
	Env   string `json:"env"`
	// Value the variable sets, as written; empty for secrets (FT_API_TOKEN).
	Value string `json:"value,omitempty"`
}

// EnvLocks lists the settings the environment of this process overrides.
func EnvLocks() []EnvLock {
	locks := []EnvLock{}
	var probe Settings
	for _, o := range envOverrides {
		if raw := os.Getenv(o.env); raw != "" && o.apply(&probe, raw) {
			lock := EnvLock{Field: o.field, Env: o.env}
			if !o.secret {
				lock.Value = raw
			}
			locks = append(locks, lock)
		}
	}
	return locks
}

// applyEnv overlays FT_* environment variables onto the config (boot only).
func applyEnv(cfg *Settings) {
	for _, o := range envOverrides {
		if raw := os.Getenv(o.env); raw != "" {
			o.apply(cfg, raw)
		}
	}
	normalize(cfg)
}
