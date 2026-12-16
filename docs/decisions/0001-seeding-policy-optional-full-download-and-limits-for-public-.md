---
type: decision
kit: 2
title: Seeding policy: optional full download and limits for public sharing
status: active
summary: Whether a seeding torrent downloads the whole content becomes a choice (global for private torrents, per keepSeed rule), and "Share back" for public torrents gets its own ratio/time limit counted from the last playback, surviving restarts.
date: 2026-12-15
deciders: jodacame
supersedes:
superseded_by:
tags: seeding, retention, private-trackers, settings
---

# 0001. Seeding policy: optional full download and limits for public sharing

## Context

There are three ways a torrent keeps seeding after playback, and they mix two
separate questions: *does it download the rest of the content to seed it?* and
*when does sharing end?*

| Path | Downloads everything | Ends by ratio/time |
|---|---|---|
| Private auto-seed (`seed.privateAuto`) | always (`DownloadAll` once idle) | yes |
| `keepSeed` rule | always | yes (time counted from download completion) |
| "Share back" (`seed.enabled`, public) | no, only what was played | no, never |

Consequences seen by users:

- A viewer who abandons a private movie after five minutes gets the whole
  movie downloaded, filling the disk. Some owners want that ("ready to watch
  later"), others do not; on many private trackers downloading more also
  creates a seeding obligation that a short preview would not have.
- A viewer of public torrents who wants to give back by seeding only what was
  watched, for a set time after the last playback, has no setting for it
  (GitHub issue #13). The only workaround (Share back + Disconnect timeout)
  stops seeding at the next restart and can be evicted by the active-torrent
  limit without clean-up.

The vision says FluxTorrent is a streaming engine, not a download manager, a
good peer on private trackers, and that upgrades never change behaviour until
the owner turns an option on.

## Decision

Separate the two questions and reuse one seeding mechanism for every path:

1. **Full download is a choice.**
   - New global setting for private torrents: `seed.privateDownloadAll`
     ("Download complete to share"), default **on** (today's behaviour).
     Off: the torrent seeds only the pieces it already has.
   - `keepSeed` rules get an optional `downloadAll` field: unset means on
     (today's `keepSeed` behaviour); false shares only what was downloaded.
     A rule decides per source, the global switch covers private torrents
     that no rule matches.
   - A torrent that does not download everything counts its seed time from
     the last playback (it never completes); the last playback is persisted.
2. **Share back gets limits.** `seed.maxRatio` / `seed.maxMinutes` (already in
   the config, used today only as `keepSeed` defaults) also bound Share back,
   with time counted from the **last playback**. 0 keeps today's behaviour
   (no end). Share back never downloads the rest of the content.
3. **Seeding survives restarts and limits.** A seeding torrent (any path) is
   persisted with an explicit flag and resumed on start, including unlimited
   targets. Torrents that only seed do not take the active-torrent slots meant
   for playback, and every disposal goes through `retire()`. A switch
   (`limits.countSeeding`, off by default) makes them count for owners who want
   one cap on everything: idle playback torrents are released first, then
   Share back ones; a playing torrent, one seeding by a rule or as a private
   torrent, and the torrent being added are never released.
4. **Rules stay as they are** otherwise: evaluated before metadata, same
   fields and actions. Matching on public/private is out of scope.

All new options default to today's behaviour.

## Consequences

- One mental model in Settings → Sharing: *share or not*, *download complete
  or not*, *until which ratio/time*. The misleading "Disconnect timeout" help
  text is corrected.
- Partial seeding on a private tracker may not reach the tracker's ratio/time
  requirement (peers can only ask for pieces we have); the setting's help says
  so, and a rule can keep full download for trackers that need it.
- The seed record gains fields (explicit seeding flag, download-all choice,
  last playback); old records load with today's behaviour.
- LumoraTV and other clients are unaffected: no route or default changes.
