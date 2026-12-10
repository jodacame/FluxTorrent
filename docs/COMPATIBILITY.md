# Drop-in compatibility

FluxTorrent speaks the APIs of several popular torrent-streaming servers, so an
existing client can point at FluxTorrent's host/port **unchanged**. Each layer is
a self-contained, documented module:

| Server | Module | Transparency |
|---|---|---|
| **TorrServer** (MatriX) | [`torrserver.go`](../internal/api/torrserver.go) | Drop-in for adding and playback (see [Tested apps](#tested-apps) for the extras not served) |
| **Stremio** (streaming server) | [`stremio.go`](../internal/api/stremio.go) | Drop-in for playback (no transcoding or subtitle helpers) |
| **torrent2http** (Kodi/Quasar) | [`torrent2http.go`](../internal/api/torrent2http.go) | Best-effort (single-torrent API) |

**HEAD on every stream route** returns the same headers as GET (type, ETag, `Content-Length`,
`Range` → `206` + `Content-Range`) as soon as the torrent's metadata is known. It reads no data and
does not show up as a player, so it answers at once even when nobody is sharing the file yet; "no
sources" is reported by the GET that follows. The metadata wait is capped by the source timeout
(Settings → Playback).

---

## TorrServer (MatriX)

If a client already speaks to TorrServer, just point it at FluxTorrent's host
and port — **no client changes, no reconfiguration of stream URLs**. The same
endpoints, request bodies and response shapes are served.

## How to migrate

1. Stop TorrServer.
2. Run FluxTorrent on the same host/port the client used (default `7001`; set
   `FT_LISTEN_PORT` to match your old TorrServer port if it differs, e.g. `8090`).
3. Done. The client keeps working; saved stream URLs resolve unchanged.

```bash
# example: replace a TorrServer that ran on :8090
docker run -d -p 8090:8090 -e FT_LISTEN_PORT=8090 \
  -v ./config:/config fluxtorrent:latest
```

## Supported TorrServer endpoints

| Endpoint | Purpose | Notes |
|---|---|---|
| `GET /echo` | Server probe / version | Clients use it to detect availability |
| `POST /torrents` | Control | actions: `list`, `add`, `get`, `rem`, `drop`, `set` |
| `GET /stream/{name}?link=&index=&play` | Stream a file | `link` = infohash **or** magnet; `index` is **1-based**. A bare infohash is woken from its saved record, or added by hash if FluxTorrent has never seen it (turn on **Settings → Network → Auto-add trackers to public torrents** so such a hash finds peers fast instead of waiting on DHT) |
| `GET /stream?link=&index=&play` | Stream (nameless) | same semantics |
| `GET /play/{hash}/{index}` | Stream shortcut | 1-based index; same infohash handling as `/stream` |
| `GET /stream/...?m3u` | M3U playlist | playable files only |
| `GET /playlist[/{name}.m3u]?hash=` | M3U playlist of one torrent | Used by TorrServe's "play all", "play from last" and Kodi player. Playable files only; links keep the scheme, host and `/k/<key>` prefix the client used, and its `?token=`. Wakes a dropped torrent from its saved record; an unknown hash is `404`. `fromlast` is accepted but plays from the first file (FluxTorrent keeps no watched marks) |
| `GET /playlistall/all.m3u` | M3U of every active torrent | one nested entry per torrent, pointing at its `/playlist` |
| `GET /stream/...?stat` | Torrent JSON | live stats object |
| `POST /settings` | Get/set settings | TorrServer field names (`CacheSize`, `ReaderReadAHead`) |

### Behavioural mapping

- **File indexes** — TorrServer `file_stats[].id` is 1-based; FluxTorrent's native
  API is 0-based. The compat layer converts automatically, so clients keep using
  the indexes they already store.
- **`add` by magnet or hash** — if the client streams a `link` that isn't added
  yet, FluxTorrent adds it on demand (auto-start), so the old TorrServer "add then
  stream" and "stream a magnet directly" flows both work.
- **`stat`** — engine states map to TorrServer's numeric `stat`
  (2 getting-info, 3 preload, 4 working).
- **Range / seeking** — every stream route is HTTP Range-capable (`206`), so
  seeking in mpv/VLC/Infuse/web players behaves exactly as before.

## Tested apps

Only apps checked against a real FluxTorrent build are listed. "Replayed" means the app's own
requests, taken from its source code, were sent to FluxTorrent one by one; "Live" means the app
itself ran against FluxTorrent.

| App | Talks to FluxTorrent as | How it was tested | Result |
|---|---|---|---|
| **Stremio** (web app) | Stremio streaming server | Live: official web app built from source, Docker | Works: server shows Online, playback and seeking. No transcoding or subtitle helpers (see [Stremio](#stremio-streaming-server)). |
| **Moisa** add-on (for Stremio, Nuvio) | TorrServer | Live: Moisa 1.2.0 in Docker with real Torrentio results | Works: direct stream URLs, also with strict mode and a player key (`/k/<key>/`). Turn on **Auto-add trackers to public torrents**: Moisa sends a bare hash. |
| **Nuvio** | — (through an add-on) | Source review | Nuvio plays torrents with its own built-in engine and has no streaming-server setting. Use it with an add-on that returns FluxTorrent URLs, such as Moisa (above). |
| **LumoraTV** (the companion app, Apple TV) | TorrServer | Replayed: its requests, in RAM mode and in disk mode with a password | Works: add, stats, wake, play, seek, drop. |
| **Lampa** | TorrServer | Replayed: every TorrServer request in its source, with login and password | Works: connect, add, file list, play, preload, drop, remove. Not served: watched marks (`/viewed`), the playback info panel (`/ffp`, `/cache`), and the title, poster and movie data Lampa saves with a torrent (its "My torrents" list shows file names only). |
| **TorrServe** (Android) | TorrServer | Replayed: same requests as Lampa, plus its source review | Works: add, list, play in an external player, playlists (`/playlist/…m3u`: "play all", its Kodi player; "play from last" starts at the first file). Not served: watched marks (`/viewed`), the media info (`/ffp`), torrent search (`/search`, `/torznab`), remote shutdown. |
| **Custom scripts** | TorrServer | Replayed: `/echo`, `/torrents` add/get/drop, `/stream` with Range | Works. |

## Stremio (streaming server)

Set FluxTorrent's address as the **Streaming server URL** in Stremio's settings
(`http://host:7001/`, or `https://host/k/<player key>/` in strict mode). The app
shows it as online and plays torrents through it.

Stremio's streaming server serves torrents from **root-level paths**
(`GET /{infoHash}/{fileIdx}`, 0-based). FluxTorrent matches these inside its root
handler, so they coexist with the embedded UI without collisions.

| Endpoint | Purpose |
|---|---|
| `GET /{infoHash}/{fileIdx}` | Stream a file (0-based, Range-capable). A known torrent is woken from its saved link (trackers, rules and seeding kept); an unknown one is added by infohash (DHT). |
| `GET\|POST /{infoHash}/create` | Ensure the torrent is added; returns its stats |
| `GET /{infoHash}/stats.json` | Torrent stats, in the official server's shape (`files`, peers, speeds) |
| `GET /{infoHash}/{fileIdx}/stats.json` | The same plus `streamName`, `streamLen`, `streamProgress` for one file |
| `GET /stats.json` | Global stats JSON |
| `GET /settings` | Server settings the app reads to treat the server as online; `baseUrl` is the address the client used |
| `POST /settings` | Stremio's settings save is acknowledged **without changing anything**: settings live in FluxTorrent's UI |
| `GET /network-info`, `/device-info`, `/casting` | Empty answers: no remote-HTTPS interfaces, no hardware transcoding, no cast devices |

Behaviour that matches the official server:

- Stats for a torrent that is not loaded answer `200 null` (Stremio reads it as
  "fully loaded"), never an error.
- After the player stops, the torrent stays loaded for a while
  (Settings → Playback), so seeks and reconnects are instant.

Not supported: transcoding (`/hlsv2`), subtitle conversion and hashing
(`/subtitles.vtt`, `/opensubHash`, `/subtitleSignature`) and `/proxy`. They
answer `501` JSON, which the web player handles by playing the file directly. The
desktop, Android and TV apps play the stream with their own player and do not
use them. FluxTorrent never transcodes; the player handles codecs.

`POST /settings` is shared with TorrServer: a body with `"action"` is a
TorrServer request and keeps its behaviour.

## torrent2http (Kodi / Quasar)

torrent2http is a **single-torrent-per-process** bridge: its requests carry no
torrent identifier. In a persistent multi-torrent service that can't be perfectly
transparent, so this layer operates on a **selected** torrent — the `?hash=` query
if given, otherwise the most recently added active torrent.

| Endpoint | Purpose |
|---|---|
| `GET /status` | Session/torrent status JSON |
| `GET /ls` | File list JSON (each file carries a `/get/<index>` URL) |
| `GET /files/{path}` | Stream a file by its path |
| `GET /get/{index}` | Stream a file by 0-based index |

> For multiple concurrent torrents through the torrent2http layer, pass
> `?hash=<infohash>` so the right one is targeted.

## Other servers / generic clients

For clients that aren't covered above, the **generic link-based stream** is the
lowest-common-denominator contract most torrent-streaming players understand:

```
GET /stream/<anything>?link=<magnet-or-infohash>&index=<1-based>&play
```

Paste a magnet, get a seekable HTTP URL.

## Native API

New integrations should prefer the native, documented API (`/api/*`,
0-based indexes, WebSocket stats) described in the [README](../README.md#api). The
compatibility layer exists so you never *have* to migrate a client to adopt
FluxTorrent.
