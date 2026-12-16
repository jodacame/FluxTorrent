---
type: architecture
kit: 2
title: Architecture
status: active
summary: One Go process: anacrolix torrent engine façade, bbolt settings store and an HTTP layer with native, compat and UI routes.
owner: jodacame
updated: 2026-12-16
scope: whole project
paths: cmd/**, internal/**, embed.go, web/src/**
tags: architecture, go, http
---

# Architecture

## Overview

```
player / add-on ──HTTP──▶ internal/api ──▶ internal/engine ──▶ anacrolix/torrent ──▶ swarm
       UI (web/) ──HTTP/WS─┘     │                 │
                                 └──▶ internal/config (bbolt: settings, rules, torrent records)
```

A request reaches `internal/api`, which authenticates it (access control, see
`docs/contracts/api/access-control.md`), maps the client's protocol (native, TorrServer, Stremio,
torrent2http) onto the engine, and serves bytes through one shared `serveStream`. The engine owns
torrent lifecycle, storage (bounded RAM LRU or disk) and three background loops (seed enforcer,
janitor, stats broadcast).

When the last stream of a torrent closes, its release (drop from RAM, or retire on disk) waits
`releaseDelaySec` (default 60 s): players reopen connections on every seek, and a reader that
returns within the delay cancels the release and keeps the cache and peers. Explicit drops and
deletes are not delayed; the disk clean-up of a dropped session still runs when its delay ends. The
release commits under the per-hash lock, so a reader arriving at that moment lands on a fresh
session, never on the dropped one.

A torrent that keeps sharing after playback (a `keepSeed` rule, a private torrent, or Share back
in disk mode) is persisted with an explicit `seeding` flag and resumed on start. Whether it
downloads the rest of the content is a choice (`downloadAll`); one that does not counts its seed
time from the end of the last playback. A torrent that only seeds takes no active-torrent slot
and is never evicted by that limit, which is for playback, unless `limits.countSeeding` is on
(then Share back is released after idle playback torrents); Share back still ends at the
disconnect timeout or a client drop. Every disposal goes through `retire()`
(decision 0001).

## Layers and modules

| Module | Responsibility |
|---|---|
| `cmd/fluxtorrent` | Wiring, memory limit, graceful shutdown, in-place restart (re-exec, same PID) |
| `internal/config` | bbolt store: settings, rules, torrent records; `FT_*` boot-time env overlay |
| `internal/engine` | Torrent façade, storage, streaming readers, janitor, seeding |
| `internal/rules` | Ordered match → action evaluation |
| `internal/classify` | Compressed release / playability detection |
| `internal/api` | REST + WebSocket, access control, compat layers, SPA |
| `web/` | React + Vite UI, i18n (es/en), embedded with `go:embed` |

Dependencies point inward: `api` → `engine` → `config`; `engine` never imports `api`.

## Decisions that shape it

- One streaming path (`serveStream`) for every client so behaviour is identical everywhere.
- Idempotent add; a saved stream URL always wakes its torrent from the persisted record.
- Public trackers are only ever auto-added (opt-in) to torrents confirmed or presumed public: a
  link with no tracker gets them up front and loses them once its metadata says private; a link
  with its own trackers gets them only after the metadata says public.
- Access control is opt-in and additive: a default install keeps the open, player-friendly
  behaviour; an exposed install turns on strict mode.

## Constraints

- Builds and tests can run in containers (`golang` and `node` images); see README → Building from source.
- `go:embed all:web/dist` needs `web/dist` to exist before any Go command.
- The UI keeps its location in the URL hash (`#/settings/network`), never in the path: top-level
  paths such as `/settings`, `/torrents` and `/{hash}/{idx}` belong to the compat layers.
- Settings changes are hot unless documented as restart-only (client-level network options).
- Existing installs must upgrade without behaviour changes; new options default to off / empty.
