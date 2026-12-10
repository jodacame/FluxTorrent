---
type: vision
kit: 2
title: Vision
status: active
summary: A self-hosted engine that turns a magnet or infohash into a seekable HTTP stream for any player, and gives back to the swarm.
owner: jodacame
updated: 2026-12-10
audience: maintainers, contributors
tags: product, scope
---

# Vision

## The problem

Media players and add-ons (Stremio, Nuvio, Lampa, Kodi…) want an HTTP URL they can seek in. Torrents
are not that. Existing bridges (TorrServer, Stremio's server) either buffer without limits, leave
zombie torrents behind, or only leech — and they break on private trackers.

## Who it is for

People who self-host their media stack, at home or exposed through a reverse proxy, and point one or
more players at a single streaming server.

## What it is

- A **streaming engine**: magnet / infohash / `.torrent` URL in, `206 Partial Content` out.
- **Bounded**: RAM cache with a hard cap, disk cache with a hard cap and grace windows.
- **Drop-in**: TorrServer, Stremio streaming-server and torrent2http compatible routes, so existing
  clients work unchanged.
- **A good peer**: private-tracker aware seeding to ratio / time targets.
- **One process, one port**, UI embedded.
- **Safe to expose when the owner chooses to**: access control is opt-in, so a home install stays
  zero-config while an internet-facing one can be locked down.

## What it is not

- Not a download manager or a library (no categories, no long-term storage by default).
- Not an indexer or a torrent search engine.
- Not a transcoder: the player handles codecs.
- Not a multi-user system: one owner, at most a few shared player keys.

## What success looks like

A player gets the first bytes in seconds and can seek anywhere; memory and disk stay within the
configured caps for weeks of uptime; an existing install upgrades without any change in behaviour
unless the owner turns a new option on.
