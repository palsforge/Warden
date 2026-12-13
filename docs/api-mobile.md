# Warden mobile API (api_version 1)

The contract between Warden and the Warden phone app. The app uses the same JSON API as the
panel, with a phone token instead of a browser session. Everything here comes from the code
(`internal/web/mobile.go`, `server.go`, `control.go`, `internal/auth/mobile.go`); if this file
and the code disagree, the code is right and this file has a bug.

## 1. Reaching Warden

- Warden listens on `127.0.0.1` only. A phone reaches it **only over Tailscale**: the owner runs
  `warden remote on`, which publishes the administration port with `tailscale serve` at
  `https://<machine>.<tailnet>.ts.net:<port>` (8443 for the first Warden on a machine, 8444,
  8445... for more). The phone must be on the same tailnet. There is no internet exposure and the
  app must never offer one.
- The **base URL** is that address, with no trailing slash, e.g.
  `https://box.example-tailnet.ts.net:8443`. Every path below is appended to it.
- Requests addressed to any other host name than a `*.ts.net` name or loopback are refused with
  `421` (plain text), so the app must use the Tailscale name, not an IP address.
- HTTPS is Tailscale's certificate; normal system trust works (no pinning needed).

## 2. Pairing

### 2.1 Getting a code (done by a person, not the app)

- **Panel:** Phones → Pair a phone. Shows the code (e.g. `7KQ2-M9XD`), a countdown and a QR
  code. Needs the admin or owner role. The phone will act as **the account that made the code**.
- **Command line, on the server machine:** `warden pair` (phone acts as the owner) or
  `warden pair -user <name>` (as that account, any role). Prints the code, the address, the link
  and a QR code in the terminal. `-name <instance>` / `-data <folder>` pick another Warden.
- A code is 8 characters of Crockford base32 (`0-9 A-Z` without I, L, O, U), shown as
  `XXXX-XXXX`. It works **once**, for **10 minutes**. Making a new code for the same account
  cancels the previous unused one. Warden accepts it in any case, with or without the dash, and
  reads O as 0 and I/L as 1.

### 2.2 The QR code / link

```
warden://pair?u=<base URL, URL-encoded>&c=<code>
```

Example: `warden://pair?u=https%3A%2F%2Fbox.example-tailnet.ts.net%3A8443&c=7KQ2-M9XD`

The app registers the `warden` URL scheme, reads `u` and `c`, shows the address for the person to
confirm, and calls `POST /api/mobile/pair`. When remote access isn't on, the panel shows the
code without a link or QR code; the person types the address and code into the app.

### 2.3 `POST /api/mobile/pair`

No token, no cookie. `Content-Type: application/json` is required.

Request:
```json
{"code": "7KQ2-M9XD", "device_name": "Moss's iPhone"}
```
`device_name` is shown in the panel's Phones list and the activity log: send the device's
user-visible name. Control characters are removed, it is cut to 40 characters, empty becomes
`"Phone"`.

`200`:
```json
{"token": "wm_0123456789abcdef_<43 characters>", "server_name": "My Palworld Server",
 "user": "moss", "role": "admin", "api_version": 1}
```

| Field | Meaning |
|---|---|
| `token` | The phone's token. Shown this once; Warden keeps only a hash. Store it in the Keychain (`kSecAttrAccessibleAfterFirstUnlockThisDeviceOnly`), never in UserDefaults, logs or analytics. |
| `server_name` | The game server's name from its REST API, or `"Palworld server"` when it's offline. |
| `user` | The account the phone acts as. `"owner (on the server)"` when the code came from the server machine without an account (`warden pair`, or the panel on the server itself). |
| `role` | `"moderator"`, `"admin"` or `"owner"` at pairing time. It can change later: read `/api/mobile/info`. |
| `api_version` | This document's version (integer). See §6. |

Errors:

| Status | Body | Meaning |
|---|---|---|
| `400` | `{"error":"bad request"}` | Not JSON, or a browser `Origin` that doesn't match the host. |
| `400` | `{"error":"that pairing code is wrong, already used or expired; make a new one in the panel"}` | Wrong, used or expired code, or the account was removed meanwhile. Every one is in the activity log. |
| `429` | `{"error":"too many wrong pairing codes; wait a few minutes and make a new code"}` | 5 wrong codes from one address lock that address for 1 minute; 20 wrong codes from anywhere within 10 minutes lock all pairing for 10 minutes. |
| `500` | `{"error":"pairing failed"}` | Warden's database failed. |

## 3. Authentication

Every other call sends:

```
Authorization: Bearer wm_0123456789abcdef_<43 characters>
```

- No cookie and **no CSRF header** are needed with a phone token (CSRF still applies to browser
  sessions; the app never uses those).
- The token acts as its account **with that account's role at the moment of the request**. A role
  change applies at once.
- Tokens don't expire. They stop working when the phone is revoked in the panel, unpairs itself
  (`POST /api/mobile/unpair`), or its account is removed. That takes effect on the next request.
- Everything a phone changes is in the activity log as `<user> (phone: <device_name>)`.
- Send `Content-Type: application/json` on every POST that has a body, and keep bodies under
  16 KiB.

### 3.1 Errors (every endpoint)

Errors are JSON: `{"error": "<a sentence for a person>"}`. Show the sentence as it is.

| Status | Meaning | What the app does |
|---|---|---|
| `401` | `{"error":"this phone isn't paired any more (revoked, or its account was removed); pair it again","pair":true}` | Delete the stored token for this server and show "Pair again". `pair` is `true` exactly in this case. |
| `403` | The role can't do it (`"your role can't do that"`), or phones can't use that route at all (`"the phone app can't use this part of the panel; open the panel in a browser"`). | Show the message; hide the control. Use `features` (§4.1) to avoid this. |
| `400` | A bad or missing field; the message says which. | Show it. |
| `404` | The route doesn't exist on this server (e.g. Warden only watches a server it doesn't run, so there's no server control), or the thing asked for doesn't. | Treat as "not available here". |
| `409` | Warden is busy (a backup, the nightly routine, a restore...): `"busy with ..."` or similar. | Show it; try again later. |
| `421` | Wrong host name (plain text, not JSON). | Use the `*.ts.net` address. |
| `502` | The game server or PalDefender refused or didn't answer; the message is theirs. | Show it. |
| `500` | Warden itself failed. | Show it. |

Network errors (no route, TLS failure, timeout) usually mean Tailscale is off on the phone or the
machine: say so; don't delete the token.

## 4. Endpoints

Roles, weakest first: `moderator` < `admin` < `owner`. "Min role" is the least role that may call
it. Timestamps are either **unix seconds** (integer) or **RFC 3339 strings** (Go `time.Time`,
e.g. `"2026-11-26T04:00:12.5-06:00"`; a zero time is `"0001-01-01T00:00:00Z"`): each field says
which.

"Feature" is the name in `/api/mobile/info`'s `features` list. "Needs" says what the server must
have: **control** = Warden runs the game server (not watch-only); **mods** = control with mod
management; **PalDefender** = PalDefender connected.

| Method and path | Min role | Feature | Needs |
|---|---|---|---|
| `GET /api/mobile/info` | moderator | | |
| `POST /api/mobile/unpair` | moderator | | |
| `GET /api/status` | moderator | `status` | |
| `GET /api/history` | moderator | `history` | |
| `GET /api/audit` | moderator | `activity` | |
| `GET /api/roster` | moderator | `players` | |
| `POST /api/action/announce` | moderator | `announce` | |
| `POST /api/action/kick` | moderator | `kick` | |
| `POST /api/action/message` | moderator | `message` | PalDefender |
| `POST /api/action/ban` | admin | `ban` | |
| `POST /api/action/unban` | admin | `unban` | |
| `POST /api/action/save` | admin | `save` | |
| `POST /api/action/shutdown` | admin | `shutdown` | |
| `GET /api/server` | moderator | `server` | control |
| `GET /api/events` | moderator | `events` | control |
| `GET /api/bans` | moderator | `bans` | control |
| `GET /api/backups` | moderator | `backups` | control |
| `POST /api/backups/now` | admin | `backups.now` | control |
| `POST /api/server/start` | admin | `server.start` | control |
| `POST /api/server/stop` | admin | `server.stop` | control |
| `POST /api/server/restart` | admin | `server.restart` | control |
| `GET /api/logs` | admin | `logs` | control |
| `GET /api/game-settings` | admin | `gameSettings` | control |
| `POST /api/game-settings/plan` | admin | `gameSettings.change` | control |
| `POST /api/game-settings/apply` | admin | `gameSettings.change` | control |
| `GET /api/mods` | admin | `mods` | mods |

**Not available to phones** (403 whatever the role): accounts, two-step sign-in, API keys,
pairing codes and the Phones list, Warden's own settings (`/api/settings`: it holds integration
secrets and saving restarts Warden), the file manager, backup download/restore/unpin, worlds,
guild base deletion, player reset and full wipe (and their undo), give/progress/technology actions, mods install/toggle, the allow-list,
notes, update approval, the routine, PalDefender connection. Those stay in the panel.

### 4.1 `GET /api/mobile/info`

Call it on every app launch and when returning to the foreground: it checks the token and gives
the current role and features.

```json
{"server_name": "My Palworld Server", "warden_version": "1.0.0", "api_version": 1,
 "user": "moss", "role": "admin", "device": "Moss's iPhone",
 "features": ["status", "history", "activity", "players", "announce", "kick", "ban", "unban",
              "save", "shutdown", "server", "events", "bans", "backups", "backups.now",
              "server.start", "server.stop", "server.restart", "logs", "gameSettings",
              "gameSettings.change", "mods"]}
```

`features` lists what **this role** may do **on this server right now** (order not meaningful).
Show only controls whose feature is listed. `message` appears only while PalDefender is
connected. `warden_version` is a string such as `"1.0.0"`, `"1.0.0-rc.4"` or `"0.0.1-dev"` (a build from source).

### 4.2 `POST /api/mobile/unpair`

Body `{}`. The phone revokes its own token (the app's "Remove server"). `200 {"ok":true}`. The
token is dead afterwards; delete it.

### 4.3 `GET /api/status`

The dashboard. Cached by Warden for 3 seconds; poll every 10 seconds at most while visible.

```json
{"online": true, "paused": false, "stopped": false, "error": "",
 "server": {"version": "v0.6.1", "servername": "My Palworld Server", "description": "",
            "worldguid": "..."},
 "metrics": {"serverfps": 60, "currentplayernum": 3, "serverframetime": 16.6,
             "maxplayernum": 32, "uptime": 86400, "days": 120, "basecampnum": 14},
 "players": [{"name": "Moss", "level": 31, "ping": 42.5, "platform": "Steam",
              "userId": "steam_76561198000000000", "guild": "Fern Hollow",
              "mapX": -120, "mapY": 355}],
 "warden": "1.0.0", "checked": "2026-11-26T03:12:00Z"}
```

| Field | Type | Notes |
|---|---|---|
| `online` | bool | The game's REST API answered. |
| `paused` | bool, omitted when false | Stopped by auto-pause; starts when someone tries to join. |
| `stopped` | bool, omitted when false | Stopped on purpose (an admin or the routine). |
| `error` | string, omitted when empty | Why the game didn't answer. |
| `server` | object, omitted when offline | The game's `/info`. |
| `metrics` | object, omitted when offline | `uptime` seconds; `days` in-game day; `serverframetime` ms. |
| `players` | array, always present | Online players. `platform` is `"Steam"`, `"Xbox"`, `"PlayStation"`, `"Mac"` or `"Other"`; `guild` omitted without PalDefender; `mapX`/`mapY` in-game map coordinates. No IP addresses, ever. |
| `warden` | string | Warden's version. |
| `checked` | RFC 3339 | When Warden asked the game. |

### 4.4 `GET /api/history?range=day|week`

`range` defaults to `day` (24 h); `week` is 7 days. One point per minute, oldest first:

```json
[{"ts": 1795660800, "online": true, "players": 3, "fps": 59.8, "frametime": 16.7,
  "cpu": 23.5, "mem": 61.2, "netIn": 12.4, "netOut": 80.1}]
```
`ts` unix seconds; `cpu`/`mem` the machine's use in %; `netIn`/`netOut` KB/s.

### 4.5 `GET /api/audit`

The newest 200 activity-log entries, newest first:
```json
[{"ts": 1795660800, "who": "moss (phone: Moss's iPhone)", "action": "announce",
  "target": "", "detail": "Restart in 5 minutes", "ok": true}]
```

### 4.6 `GET /api/roster`

Everyone who has played, most recently seen first:
```json
[{"userId": "steam_76561198000000000", "name": "Moss", "platform": "Steam", "level": 31,
  "firstSeen": 1795000000, "lastSeen": 1795660800, "seconds": 360000, "banned": false,
  "note": "", "playerUid": "0123456789ABCDEF0123456789ABCDEF", "guild": "Fern Hollow",
  "inWorld": true, "unseen": false}]
```
`firstSeen`/`lastSeen` unix seconds (0 = unknown); `seconds` time played as Warden saw it.
`playerUid`, `guild`, `inWorld`, `unseen` are omitted when empty/false. `unseen: true` means
the game has a save for them but Warden never saw them online (`userId` is then `""`).

### 4.7 Game actions: `POST /api/action/<name>`

All take the same body; send only the fields the action uses:
```json
{"userId": "steam_76561198000000000", "name": "Moss", "message": "text", "seconds": 60, "ip": false}
```
`message` is cleaned (control characters removed) and cut to 200 characters. `name` is only for
the activity log. Success is `200 {"ok":true}`; a refusal by the game is `502`; a missing field
is `502` with a sentence (e.g. `"which player?"`, `"write a message first"`).

| Action | Min role | Fields |
|---|---|---|
| `announce` | moderator | `message` (required) |
| `kick` | moderator | `userId` (required), `message` (reason, optional) |
| `message` | moderator | `userId`, `message` (both required); needs PalDefender |
| `ban` | admin | `userId` (required), `message` (reason), `ip` (true = also the IP address; needs PalDefender) |
| `unban` | admin | `userId` (required) |
| `save` | admin | none (`{}`) |
| `shutdown` | admin | `seconds` 10–3600 (required), `message` (default "The server is shutting down."). Stays off: Warden won't restart it. |

### 4.8 `GET /api/server` (control)

```json
{"host": {"mode": "supervise", "running": true, "wanted": true,
          "started": "2026-11-26T04:00:30-06:00", "crashes24h": 0,
          "pausedTill": "0001-01-01T00:00:00Z"},
 "build": "17643214", "routineRunning": false, "memory": 12884901888,
 "machine": {"cpuPercent": 23.5, "memUsed": 20000000000, "memTotal": 34359738368,
             "netIn": 12000, "netOut": 80000},
 "disk": {"free": 400000000000, "total": 1000000000000},
 "health": {"restartFrozenMinutes": 5, "memoryLimitGB": 0, "pauseEmptyMinutes": 0},
 "proof": {"name": "...zip", "at": "2026-11-26T04:05:00-06:00", "ok": true, "world": "..."},
 "nightly": {"enabled": true, "time": "04:00", "warnMinutes": [15, 5, 1]},
 "update": true, "offsite": 1,
 "nextRun": "2026-11-27T04:00:00-06:00",
 "lastRun": {"id": 41, "kind": "nightly", "started": 1795660800, "ok": true, "report": {}},
 "lastBackup": {"name": "...zip", "when": "2026-11-26T04:03:00-06:00"}}
```
- `host.mode` `"supervise"` (Warden runs the server) or `"external"`. `running` the process is
  up; `wanted` it should be (false after a planned stop). `started`, `pausedTill` RFC 3339.
- `memory` the server process's bytes; `machine.memUsed/memTotal` bytes; `machine.netIn/netOut`
  bytes per second; `disk` bytes of the drive holding the server.
- `proof` the last proven restore test, or `null`. `nextRun` only when `nightly.enabled`.
  `lastRun`, `lastBackup` only when there is one. `lastRun.report` is kind-specific: treat it as
  opaque (`kind` is `"nightly"`, `"manual"`, `"restore"`, `"world switch"`...).

### 4.9 `GET /api/events` (control)

Newest 200 server events (crashes, restarts, updates, settings), newest first:
`[{"ts": 1795660800, "kind": "crash", "text": "..."}]` (`ts` unix seconds).

### 4.10 `GET /api/bans` (control)

Every ban from every list:
```json
[{"source": "palworld", "id": "steam_76561198000000000", "name": "Moss", "reason": "", "ip": false}]
```
`source` is `"palworld"` or `"paldefender"`. `name`, `reason`, `ip` omitted when empty/false.
IP bans appear as `{"source":"paldefender","id":"(an IP address)","ip":true}`: never the address.
To lift one, use `POST /api/action/unban` with the `id` (lifting PalDefender bans is panel-only).

### 4.11 `GET /api/backups` (control)

```json
{"places": [{"dir": "D:\\WardenBackups", "error": "",
             "archives": [{"name": "myserver-data-20261126-040300.zip", "kind": "data",
                           "tag": "myserver", "pinned": "", "size": 123456789,
                           "sha256": "...", "when": "2026-11-26T04:03:00-06:00"}]}],
 "remotes": [{"name": "s3:bucket", "at": "2026-11-26T04:06:00-06:00", "ok": true, "error": ""}]}
```
`places[0]` is this machine; others are second copies. `archives` newest first, never null.
`kind` `"data"` (the world and settings) or `"server"` (the whole install). `pinned` (why it's
kept) and `error` omitted when empty. `remotes` is `null` when there are none.

### 4.12 `POST /api/backups/now` (control, admin)

Body `{}`. Saves the world, backs up and copies to the second places; **it answers only when
done: allow up to 30 minutes** (use a long timeout or a background URLSession task, and show
"Backing up..."). `200 {"ok":true,"made":["<archive name>", ...]}`; `409` busy; `502` failed.

### 4.13 Server power (control, admin)

| Call | Body | Answer |
|---|---|---|
| `POST /api/server/start` | `{}` | `200 {"ok":true}` once started. |
| `POST /api/server/stop` | `{}` | Warns players 10 s, saves, stops; force-stops after 2 minutes. `200 {"ok":true}` when stopped: **allow 5 minutes**. Stays off until started. |
| `POST /api/server/restart` | `{"minutes": 0-60}` | In-game warnings at 30/15/10/5/1 minutes up to `minutes` (and at `minutes`), then save, stop, start. `202 {"started":true}` at once; it runs in the background (watch `/api/status`). `400` outside 0–60. |

All three: `409` while Warden is busy (`"busy with ..."`), `502` on failure.

### 4.14 `GET /api/logs` (control, admin)

- `GET /api/logs` → `{"sources": [{"id": "warden", "label": "Warden"}, ...]}`. `sources` is
  `null` when there are no log files. Ids: `warden`, `console`, `game`, `paldefender`, `cheats`,
  `pdnetwork` (only those that exist).
- `GET /api/logs?source=<id>&lines=<1-2000, default 300>&q=<filter, at most 100 characters>` →
  `{"sources": [...], "lines": ["...", "..."]}`, oldest line first. Public IP addresses and anything that
  looks like a password are already masked. `404 {"error":"no such log"}` for an unknown id.

### 4.15 Game settings (control, admin)

`GET /api/game-settings`:
```json
{"catalog": [{"key": "ExpRate", "group": "Rates", "label": "Experience rate", "help": "...",
              "type": "float", "default": "1.000000", "min": 0.1, "max": 20,
              "choices": ["..."], "locked": false}],
 "values": {"ExpRate": "1.000000"}, "secretsSet": {"AdminPassword": true},
 "unknown": ["SomeNewKey"], "path": "...PalWorldSettings.ini",
 "pending": {"ExpRate": "2.000000"}, "presets": [{"name": "Casual", "about": "...", "values": {}}],
 "notInEffect": [{"key": "...", "label": "...", "file": "...", "running": "..."}],
 "fileProblems": ["..."], "worldOption": false, "worldOptionQueued": false}
```
- `catalog[].type`: `float`, `int`, `bool` (`"True"`/`"False"`), `enum` (one of `choices`),
  `string`, `secret`. `min`/`max`/`choices`/`locked` omitted when unset. Don't offer editing for
  `locked` options.
- `values` are strings as written in the file, with pending changes already applied. Secrets are
  never sent: `secretsSet[key]` says whether one is set.
- `pending` changes waiting for the next stop (secrets shown as `"(changed)"`). `unknown`,
  `notInEffect`, `fileProblems` may be `null`. `worldOption: true` means the world's
  `WorldOption.sav` overrides most of the file (setting it aside is panel-only).

`POST /api/game-settings/plan` with `{"values": {"ExpRate": "2.0"}}` → what would change, without
changing anything: `{"changes": [{"key": "ExpRate", "old": "1.000000", "new": "2.000000",
"label": "Experience rate"}]}`. A secret shows `"old":"(hidden)"`, `"new":"(changed)"` or
`"(removed)"`. `400` with a sentence for a bad value.

`POST /api/game-settings/apply` with `{"values": {...}, "restart": "now"}` (`restart` optional):

```json
{"ok": true, "changes": [...], "when": "restarting now"}
```
Palworld rewrites its settings file when it stops, so changes are written only while it's
stopped. `when` is:
- `"now"` — the server was stopped; written already (`done`: a summary string).
- `"restarting now"` — `restart:"now"` while running: 1-minute warning, stop, write, start.
- `"next nightly stop"` — running and no `restart`: written at the next stop.
- `"next stop"` — Warden was busy; written at the next stop (`note` says why).

`400 {"error":"nothing changed"}` when the values are already in effect.

### 4.16 `GET /api/mods` (mods, admin)

```json
{"mods": [{"id": "pak/MyMod.pak", "name": "MyMod.pak", "kind": "pak", "enabled": true,
           "size": 1048576, "files": 1, "changed": "2026-11-20T10:00:00Z", "pending": ""}],
 "problems": [{"mod": "pak/MyMod.pak", "text": "..."}], "running": true}
```
`id` is `<kind>/<name>`; `pending` (`"enable"`/`"disable"`, waiting for a stop) and
`problems[].mod` omitted when empty. Arrays are never null. Read-only for phones.

## 5. Security rules for the app

- Talk only to the base URL the person confirmed at pairing; follow no redirects to other hosts.
- Keep the token in the Keychain, device-only; never log it, put it in a URL, crash report or
  analytics, or send it to any other host.
- Never call Warden over plain `http://`, a LAN address or the internet: only the `*.ts.net`
  HTTPS address.
- Destructive controls (ban, shutdown, stop, restart) ask for confirmation, as the panel does.
- On `401` with `pair: true`, delete the token at once.

## 6. Versioning

- `api_version` is an integer, now `1`. It is in the pair answer and `/api/mobile/info`.
- Warden may **add** endpoints, fields and features without changing `api_version`: the app must
  ignore unknown fields and unknown `features` entries, and must not rely on field order.
- A change that would break an app (a field removed or retyped, a meaning changed) raises
  `api_version`. An app that sees a higher `api_version` than it knows should keep working with
  what it understands and suggest updating; a lower one means an old Warden: hide features it
  doesn't list.
- Features come and go with roles and setup: always decide from `features`, not from
  `api_version` or the role name.
