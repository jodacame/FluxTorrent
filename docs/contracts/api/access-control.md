---
type: contract
kit: 2
domain: api
title: Access control
status: active
summary: Who may call which route: route classes, credentials, strict mode, player key, network rules and client IP resolution.
owner: jodacame
updated: 2026-12-10
area: access-control
paths: internal/access/**, internal/api/auth.go, internal/api/access.go, internal/api/security.go, internal/config/security.go
version: 1.3
consumers: web UI, TorrServer clients, Stremio-compatible clients, torrent2http clients, scripts using the REST API
enforced_by: internal/access/*_test.go, internal/api/access_test.go, internal/api/auth_test.go
tags: security, auth, api
---

# Access control

## Types and shapes

**Access levels** granted by a credential: `none` < `player` < `admin`.

**Route classes** (decided from method + path, before routing):

| Class | Routes |
|---|---|
| `public` | `/api/health`, `/api/auth`, `/api/login`, `/api/logout`, `/echo`, the UI bundle (any root path that is not a Stremio route) |
| `player` | `/stream/...`, `/play/...`, `/playlist[/...]`, `/playlistall/...`, `POST /torrents`, `GET\|POST /settings`, torrent2http (`/status`, `/ls`, `/files/...`, `/get/...`), Stremio (`/stats.json`, `/{infohash}/...`, `/network-info`, `/device-info`, `/casting`, and the unsupported `/hlsv2/...`, `/proxy/...`, `/opensubHash`, `/subtitleSignature`, `/subtitles.vtt`) |
| `admin` | every other `/api/*` route; the TorrServer actions `rem` and `set`, and `POST /settings` with `action: set` (checked inside their handlers) |

**Security settings** (bbolt bucket `security`, separate from the general settings):

```json
{
  "strict": false,
  "playerKey": "",
  "trustedNetworks": [],
  "allowedNetworks": [],
  "trustedProxies": []
}
```

- `trustedNetworks` — clients from these networks get `player` level without a credential.
- `allowedNetworks` — when non-empty, any other client IP is refused (loopback is always allowed,
  so the container health check keeps working).
- `trustedProxies` — peers whose `X-Forwarded-For` is honoured. Empty means the default: loopback
  and private ranges (`127.0.0.0/8`, `::1`, `10/8`, `172.16/12`, `192.168/16`, `fc00::/7`).
- Each list: addresses or CIDRs, at most 64 entries, stored in canonical form.

## Interfaces

- `GET /api/security` (admin) → the security settings plus `yourIP` (the client IP as resolved
  for this request), `authConfigured` and `defaultTrustedProxies`.
- `PUT /api/security` (admin) ← `{strict, trustedNetworks, allowedNetworks, trustedProxies}`.
  `playerKey` in the body is ignored. Returns the new state (same shape as `GET`).
- `POST /api/security/player-key` (admin) → generates a new random player key (256 bits,
  hex) and returns the new state. The previous key stops working at once.
- `DELETE /api/security/player-key` (admin) → removes the player key.
- `PUT /api/settings` never reads or writes security settings.
- `GET /api/settings/env` (admin) → `{locked: [{field, env, value?}]}`: settings an `FT_*`
  variable overrides at every boot (`value` is never sent for `FT_API_TOKEN`).
- `GET /api/restart` (admin) → `{available, pending}`; `POST /api/restart` (admin) → `202`,
  then the process restarts in place. Refused with `403` when no admin credential is
  configured (password or API token): on an open install any web page could otherwise
  trigger it with a simple cross-site POST.
- Boot-time env: `FT_ACCESS_RESET=1` turns strict mode off and clears `allowedNetworks`
  (break-glass after a lock-out). It is logged and persisted. A stored security record that
  cannot be read or validated **fails the boot** (fail closed); `FT_ACCESS_RESET=1` replaces it
  with the defaults.

**Credentials** and the level they grant:

| Transport | Matches | Level |
|---|---|---|
| Session cookie `ft_session` | valid login session | admin |
| `Authorization: Bearer <t>` | API token / player key | admin / player |
| `Authorization: Basic` (any user) | UI password or API token / player key | admin / player |
| `?token=<key>` | player key only | player |
| Path prefix `/k/<key>/...` | player key only | player (prefix is stripped before routing; only active once a player key exists; URLs handed back to the client, such as Stremio's `baseUrl`, keep it) |

## Rules and invariants

1. **Default install is unchanged.** With strict mode off and empty network lists, every route
   behaves exactly as before this contract: `player` and `public` routes are open, `admin` routes
   need a credential only when a UI password or API token is configured.
2. `allowedNetworks` is checked first, on every request, independent of strict mode.
3. Strict mode: `player` routes need `player` level (a credential, or a client IP inside
   `trustedNetworks`); `admin` routes need `admin` level. `public` routes stay open.
4. Strict mode can only be turned on while an admin credential exists (UI password or API token),
   and the API token cannot be cleared through `PUT /api/settings` while strict mode depends on it.
5. Saving an `allowedNetworks` list that does not contain the caller's own IP is refused, unless
   the caller is on loopback.
6. Query and path credentials never grant `admin`: an admin secret must not end up in URLs.
7. `trustedNetworks` grants `player` only, never `admin`.
8. The client IP is the TCP peer, unless the peer is a trusted proxy (see `ClientIP`: join every
   `X-Forwarded-For` line, walk right to left, skipping trusted proxies; `ip:port` hops accepted).
   A client cannot spoof its IP from outside the trusted proxy ranges. Limits the owner must
   know: with the default list any LAN/container peer is a trusted proxy, and a local reverse
   proxy that does not send `X-Forwarded-For` makes every client look like the proxy (often
   loopback, which the allow-list always admits). Exposed installs should set
   `trustedProxies` to the proxy's address and make the proxy send `X-Forwarded-For`.
9. All secret comparisons are constant-time; empty secrets never match.
10. Credentials are read only when they can change the outcome: a request that its route
    allows without one is never refused (401 or 429) because of a header it carries. Failed
    HTTP Basic attempts on a route that needs a credential count towards the per-IP login
    lock-out (Basic can carry the UI password). The lock-out table is bounded (4096 entries).
11. Security settings apply to the next request (no restart).
12. The session cookie is `SameSite=Strict`, so a cross-site link cannot ride the admin session.
13. Intentional changes for every install (not gated by strict mode): CORS preflights are answered
    before access control (an `OPTIONS` to `/api/*` is `204`, error responses carry the CORS
    header), the cookie is `SameSite=Strict`, and `X-Forwarded-For` from a public peer is ignored.

## Errors

| Status | When |
|---|---|
| `401` `authentication required` | missing or wrong credential for the route class |
| `403` `access from this network is not allowed` | client IP outside `allowedNetworks` |
| `403` | `POST /api/restart` on an install with no admin credential configured |
| `501` | `POST /api/restart` where the process cannot restart itself |
| `429` | too many failed login / Basic attempts from this IP (`Retry-After` set) |
| `400` | invalid network entry or too many entries (message names the entry) |
| `409` | strict mode without an admin credential; allow-list that excludes the caller; clearing the API token while strict mode needs it |
