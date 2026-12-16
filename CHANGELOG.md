# Changelog

All notable changes to FluxTorrent are listed here. The format follows
[Keep a Changelog](https://keepachangelog.com/en/1.1.0/) and the project uses
[Semantic Versioning](https://semver.org/).

Every new option is off by default: an existing install upgrades without any
change in behaviour until you turn something on.

## [Unreleased]

## [0.5.0] - 2026-12-16

### Added

- **Download complete to share** (Settings → Sharing → Private torrents, on by
  default) and the same switch on `keepSeed` rules. Off, a seeding torrent
  shares only what was already downloaded instead of fetching the rest when
  you stop watching, and its seed time counts from the last playback.
- **Share back limits**: "Share until ratio" and "Share for (days)" under
  Share back. Time counts from the last playback; 0 keeps today's behaviour
  (no end). Share back now continues after a restart.
- **Count sharing torrents in the limit** (Settings → Max active torrents, off
  by default): makes torrents that only share count toward the limit, so one
  cap covers everything. Share back ones are released after idle torrents for
  watching; torrents shared by a rule or a private tracker never are.
- The Docker image has a built-in healthcheck on `/api/health`, so
  `docker run`, compose and tools such as deunhealth see whether the server
  answers. It follows `FT_LISTEN_PORT` and keeps working with a password,
  strict mode and a network allow-list. The shipped `docker-compose.yml` no
  longer defines its own.

### Fixed

- A torrent dropped by the max active torrents limit left its files on disk
  with nothing to delete them; it now gets the normal clean-up (safety window
  for public torrents, immediate delete for private ones).
- A seeding torrent (keepSeed rule, private torrent or Share back) took a
  place in the max active torrents limit and could push out a torrent you
  were about to watch. Torrents that only share no longer count.
- A seeding torrent with unlimited ratio and time (0 and 0) was not resumed
  after a restart.
- The disconnect timeout help said seeding torrents were excluded; it now says
  which ones are.
- A torrent being added could be released at once when the limit was full of
  torrents that cannot be released (playing or seeding); the limit is now
  exceeded and logged instead.
- Saving settings from a client that does not know a newer option no longer
  resets that option.

## [0.4.1] - 2026-12-10

### Fixed

- Disk mode with the download folder on a CIFS/SMB share (e.g. a Samba NAS):
  every piece failed verification ("seeking to start of extent:
  input/output error") and streams never started. Regression in 0.4.0.

## [0.4.0] - 2026-12-10

### Security

- **Strict access control (opt-in).** Player and compatibility routes can be
  gated behind a player key (Bearer, HTTP Basic, `?token=` or a `/k/<key>/`
  URL prefix) or trusted networks, with an optional allow-list that refuses
  every other address. The player key can only play and add, never reach the
  admin API. `FT_ACCESS_RESET=1` recovers from a lock-out.
- **Password login for the UI (opt-in).** Set `FT_AUTH_PASSWORD` to protect
  the UI and `/api/*` with a session cookie; failed logins are throttled per
  IP. Destructive TorrServer actions (`rem`, `set`) require it when it is on.
- `X-Forwarded-For` is honoured only from trusted proxies, so a client can no
  longer fake its address.
- Updated Go (1.27), anacrolix/torrent (v1.66.0) and the base images, fixing
  23 known vulnerabilities reachable from FluxTorrent, including crashes on a
  crafted `.torrent` or peer message.

### Added

- **Stremio streaming server.** The Stremio app can use FluxTorrent as its
  "Streaming server URL": the server shows as online and torrents play
  through it, including in strict mode with the `/k/<key>` prefix.
- **Auto-add trackers to public torrents** (Settings → Network → Trackers,
  off by default). A bare infohash or a magnet without trackers finds peers
  in seconds instead of waiting on DHT. Private torrents never keep a public
  tracker.
- **TorrServer playlists.** `/playlist/{name}.m3u?hash=` and
  `/playlistall/all.m3u`, used by TorrServe's "play all" and its Kodi player.
- **Disk retention and a hard disk cap.** In disk mode, content no longer
  needed is removed after a grace window and the download folder never grows
  past the configured cap.
- **Orphan clean-up** (Settings → Disk cleanup): find and delete files on
  disk that no torrent tracks any more.
- **Restart from the UI** to apply restart-only network options (BitTorrent
  port, DHT, IPv6, µTP, encryption). The header shows when a restart is
  pending. Needs a password or API token.
- The BitTorrent port can be set from Settings.
- Settings shows which fields an `FT_*` variable overrides.
- New Settings layout: one section at a time, controls with units and clear
  "Off" / "Unlimited" values, one save bar for unsaved changes.
- A reload or back/forward keeps the current view and Settings section.

### Changed

- A torrent stays loaded for a while after its last stream closes
  (`releaseDelaySec`, default 60 s, Settings → Playback), so a pause, seek or
  reconnect resumes from the cache instead of starting over. An explicit drop
  still acts at once.
- `HEAD` on a stream answers from the torrent's metadata, without waiting for
  data, with the same headers as `GET`.
- Every compatibility layer resolves a bare infohash the same way: wake it
  from its saved record, or add it by hash if it was never seen (TorrServer
  `/stream` and `/play` used to answer 404).
- The shipped `docker-compose.yml` pulls the published image, applies the
  memory limit and has a health check.
- The compatibility guide lists only the apps tested against FluxTorrent and
  says what each one uses that is not served.

### Fixed

- RAM mode could be OOM-killed on fast, well-seeded torrents: the heap is now
  bounded so memory stays flat.
- A torrent dropped twice at the same time could panic and wedge the engine.
- A stream request arriving while the same torrent was still being added
  answered 404.
- torrent2http `/status`, `/ls` and `/files` could crash when a torrent was
  dropped during the request.
- Files could stay on disk with nothing tracking them after a failed removal.
- A player reconnecting at the exact end of the release delay could land on a
  torrent being dropped.
- The TorrServer `?m3u` playlist used `http://` behind HTTPS and lost the
  `/k/<key>` prefix.

## Earlier versions

See the [GitHub releases](https://github.com/jodacame/FluxTorrent/releases)
for v0.3.0 and before.

[Unreleased]: https://github.com/jodacame/FluxTorrent/compare/v0.5.0...HEAD
[0.5.0]: https://github.com/jodacame/FluxTorrent/compare/v0.4.1...v0.5.0
[0.4.1]: https://github.com/jodacame/FluxTorrent/compare/v0.4.0...v0.4.1
[0.4.0]: https://github.com/jodacame/FluxTorrent/compare/v0.3.0...v0.4.0
