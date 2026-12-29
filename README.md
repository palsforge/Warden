# Palsforge Warden

A free, open-source admin panel for **Palworld dedicated servers**, from the people behind the
[Palsforge](https://palsforge.com) community server.

> **Status: 1.1.** Windows builds aren't code-signed (see below). What's new in 1.1:
> [CHANGELOG.md](CHANGELOG.md).

![The dashboard of a live server](docs/img/dashboard.png)

One program on the machine that runs your Palworld server. Use it **locally** in its own window,
or **remotely** as a web page over your own **Tailscale** network. Nothing is opened to the
internet, and Palworld's admin password never leaves the server.

## Warden and PalDefender

[PalDefender](https://zvendson.github.io/PalDefender/) is a separate anti-cheat and admin plugin for
Palworld servers, made by someone else. Warden doesn't include it and doesn't replace it. Warden is a
complete admin tool without it, and turns on more when it finds it.

| | On its own | With PalDefender |
|---|---|---|
| **Runs on** | Windows, Linux and Docker | Windows servers (PalDefender is a Windows plugin) |
| **Server** | Restarts, game updates, crash recovery, nightly routine | Same |
| **Backups and settings** | Checked backups, one-click restore, every setting explained | Same |
| **Players** | Who has joined, time played, notes, kick, ban, allow-list | Plus each player's inventory, Pals and progression, gifts |
| **Map and guilds** | Where players are | Plus guilds and their bases |
| **Discord** | Alerts, commands, news, weekly events | Plus in-game chat in both directions |

On Linux and Docker the PalDefender extras stay off and everything in the "On its own" column keeps working.

## What it does

- **The server at a glance:** online or not, players, FPS, uptime, game day, bases, and graphs of
  the last 24 hours or 7 days.
- **Players:** who is on (level, platform, ping), everyone who has ever played (first and last
  seen, time played), kick, ban and unban with a reason, announcements.
- **A fresh start for a player:** reset their character (the game makes a new one when they next
  join), or wipe them from the world entirely (their character, Pals, inventory, and their guild
  if they were alone in it). The server is stopped safely and backed up first, the result is
  checked, an optional ban keeps them out, and Undo puts everything back.
- **Move a character to another login:** for a player who changed platform (Steam to PlayStation, or
  back). An admin picks the new login and checks a preview; Warden stops the server safely, backs up,
  moves the character, checks the result and starts the server again. Undo puts it back.
  The uncovered map (fog of war) can't be moved: the game keeps it on the player's own PC or console,
  not on the server, so the map shows only what that device had already uncovered. Fast travel
  points are kept by the server and do move.
- **A nightly routine that can't strand your players:** in-game warnings, save, stop, back up,
  update through SteamCMD, start, and a health check. Whatever fails, the server is started again,
  and the run's report says what happened.
- **Backups you can trust:** every night a backup of the world, settings and mods (and a whole-server
  image weekly or nightly). Each is checksummed, copied to a second place (another disk or a NAS
  share) and checked there. Keeps the newest 14 plus one a week for 8 weeks.
- **Backups on another machine over SFTP:** `warden sftp-setup sftp://user@host/folder` makes a key
  and prints the host key to pin; each backup is uploaded, read back and checksum-matched there,
  and the other machine keeps what this one keeps.
- **Backups in S3-compatible storage** (Amazon S3, Backblaze B2, Wasabi, Cloudflare R2) **or on a
  WebDAV server** (Nextcloud, ownCloud, many NAS boxes): each copy is read back and checked, and
  retention there is applied to what's there (a lost local folder never wipes the off-site copies).
- **Warden's own data is backed up too:** with each nightly backup, a small `-state-` archive of
  Warden's data folder (accounts, players, audit log, settings, records) goes to the same places.
  To bring it back on a new machine, stop Warden and unpack it into Warden's data folder. The SFTP
  private key is left out on purpose: run `warden sftp-setup` again after a restore.
- **Safe restore:** preview what's in a backup, then restore it. Warden checks the backup first,
  makes a safety backup of the world as it is now, keeps the old folders aside, and rolls back if
  anything goes wrong.
- **Runs the server for you, or works alongside what you have:** Warden can start the server
  itself and restart it after a crash, or work with an existing service, scheduled task or
  watchdog script.
- **Community and moderation:** server messages and a private welcome, weekly events (double XP
  weekends switch on and off by themselves), an allow-list, one list of every ban (game and
  PalDefender), player notes; with PalDefender: inventories, Pals, guilds, bases on the map, and
  giving items or Pals. Discord or ntfy alerts, a live status message in Discord, and Discord slash commands
  (/status, /players, /kick, /ban, /restart, …) checked against Warden's roles.
- **Keeps a stuck server going:** restarts a frozen server, optionally restarts when memory grows
  too large (with warnings), keeps the last backup before a crash, and stops after 3 automatic
  restarts in 6 hours so a broken server isn't restarted forever.
- **Game settings in plain words**, with presets, import/export, and changes written only while
  the server is stopped (Palworld rewrites its settings when it shuts down).
- **Night mode by default:** the panel is dark unless you pick Light or Follow system (top bar);
  each browser remembers its choice.
- **On your phone:** the panel works in your phone's browser over Tailscale (tables turn into
  cards, graphs stay readable) and can be added to the home screen (Share → Add to Home Screen on
  an iPhone, menu → Install app on Android) so it opens full-screen with its own icon.
- **API keys for bots and websites:** `Authorization: Bearer wk_…` on the administration port; a
  key is a moderator or admin (never the owner), revocable at once, and in the activity log.
- **Several worlds:** name them, switch between them, or start a fresh one (a new season) while
  keeping the old: the current world is backed up first and Warden only switches if that worked.
- **A public status page** (optional): name, online, player count, on its own read-only port;
  `warden remote public on` publishes only that page through Tailscale Funnel.
- **New server from nothing:** `warden install-server C:\PalServer` (or type NEW in setup) gets
  SteamCMD and the server and writes first settings Warden can use.
- **A real Windows app:** the panel in its own window (no browser, no address bar), a tray icon
  with the server's state, players online, Back up now and Restart, and no password for you at
  the server machine. Closing the window never stops Warden. See [docs/desktop.md](docs/desktop.md).
- **No sign-in on the server, accounts for remote admins:** at the machine you're the owner; for
  others you create moderator, admin or owner accounts that sign in over Tailscale, with optional
  two-step sign-in (authenticator app). Every action is in the audit log.

## Getting started in five minutes (Windows)

1. Download `warden.exe` from the latest release and put it in a folder such as `C:\Warden`.
2. Double-click it. It finds your server (or offers to install one), asks Windows for permission
   once, and opens the panel. You're the owner; there's no account to make on the server itself.
3. Follow the yellow **Finish setting up** banner: it lists what's left (a second place for
   backups, the nightly routine, notifications) and **Can players get in?** on the Server page
   checks your port, firewall and listing.
4. To let friends help from their own devices, add accounts under **Accounts** and run
   `warden remote on` (needs Tailscale).

| Backups you can trust | Game settings in plain words | On a phone |
|---|---|---|
| ![Backups](docs/img/backups.png) | ![Game settings](docs/img/game-settings.png) | ![Phone](docs/img/phone.png) |

## Install (Windows)

1. Turn on Palworld's REST API: in `Pal\Saved\Config\WindowsServer\PalWorldSettings.ini` set
   `RESTAPIEnabled=True` and an `AdminPassword`, then restart the server.
2. Put `warden.exe` anywhere (for example `C:\Warden`) and **double-click it**. It finds your
   server (or asks where it is), asks Windows for permission once, sets itself to start with
   Windows, and opens the panel. (From a terminal: `warden install -server C:\PalServer`.)
   Warden's data, logs and backups live in `C:\ProgramData\Warden`.
3. Open Warden from the Start menu or the desktop (**Palsforge Warden**): it opens in its own
   window, and Warden's icon sits in the tray. (From a terminal: `C:\Warden\warden.exe desktop`.)
   On the server machine there's no account or password: whoever is at the machine is the owner.
4. In **Settings**, choose a second place for backups, the nightly time, and SteamCMD's location,
   then turn the nightly routine on. (It's off until you've looked at the settings.)

**Remote admins:** in **Accounts**, add an account for each person (moderator, admin or owner).
Install [Tailscale](https://tailscale.com) on the server and on their devices, then run
`warden remote on`: the administration port (sign-in required) appears on your Tailscale network
only, at port 8443. The no-sign-in local panel is never published. `warden remote off` takes it
away again. With remote access on, open the panel from your phone's browser the same way (the
phone must be on your Tailscale network too).

**Forgotten password?** On the server machine, run `warden passwd <name>` and type a new one
(add `-no-2fa` if the authenticator app is lost too). It's recorded in Activity.

**Already have a watchdog script or service?** In Settings choose "Another program runs it", give
the command that starts it, and (if your script stops when a file exists) that file. Warden then
stops the server with warnings and starts it again with your command.

**Several servers on one machine:** one Warden looks after all of them. Add each extra server in
Settings ("Add a server": a short name such as `pvp`, and the server's folder). It starts being
looked after at once. You can also add it with `warden servers add -name pvp -server C:\PalServer2`
and restart Warden. A server picker appears at the top of the panel, and each extra server's
panel is under `/s/<name>/` on the same ports.

- Each server keeps its own data, backups, schedule and settings, so one server's problems never
  touch another's.
- You sign in once for all of them, with the same accounts.
- There is one Discord bot: set it up in the first server's settings. Its commands get a `server`
  choice, and each server can have its own game-chat channel.
- The game servers need different ports: give each its own game port and `RESTAPIPort` in its
  `PalWorldSettings.ini`. Warden refuses a server whose REST port another one already uses.
- Pin each server to its own cores in its Settings ("CPU cores", e.g. `8-11`).
- `warden servers` lists them. `warden servers remove pvp` takes one off the list and keeps its
  data folder.

The older way, one Warden per server (`warden install -server C:\PalServer2 -name pvp`), still
works, but it is no longer the recommended one. To move such a server into the one Warden:

1. Stop its old Warden: `warden uninstall -name pvp`. Warden will not add a server while
   another Warden is still looking after it (allow up to 3 minutes after stopping it).
2. If you want to keep its history and settings, copy its data folder from `instances\pvp` to
   `servers\pvp`. Both are in Warden's data folder (`%ProgramData%\Warden` on Windows,
   `/var/lib/warden` on Linux). Do this before the next step, so the server starts with its old
   data.
3. Add the server under the same name, in Settings or with `warden servers add`.

## The desktop app (Windows)

`warden.exe` is also the desktop app. The background service (the startup task) does the work:
the nightly routine, backups, the crash watch. The app is a window onto it, for whoever is signed
in to Windows, and closing it changes nothing.

- `warden desktop` opens the panel in a native window (Microsoft Edge WebView2, part of Windows
  10 and 11). It remembers its size and place. If the service isn't running it offers to start it.
- `warden tray` puts Warden in the tray: green when the server is up, amber while it restarts or
  is paused, red when it's down, grey when Warden itself isn't answering; the tooltip says how many
  players are on. Its menu: Open Warden, Back up now, Restart server (asks first; players get a
  1-minute warning), Quit tray (Warden keeps running).
- `warden install` sets both up (Start menu and desktop shortcuts to the window, the tray at
  sign-in). `warden install-desktop` does it again or for another Windows user;
  `warden uninstall-desktop` removes them.
- **No password at the server:** with an owner account (or `-account <name>` for an admin or one
  of several owners), `install-desktop` links your Windows user to it, and the window signs you in
  with a one-time ticket only your Windows user can read, valid once for 60 seconds and only from
  this machine. It's in the activity log as "signed in from the desktop app". Remote sign-in is
  unchanged. How it works and why it's safe: [docs/desktop.md](docs/desktop.md).

## Install (Linux)

Build or download `warden-linux-amd64`, then run `warden install -server /path/to/PalServer`:
it prints a systemd unit to install. Everything else is the same.

## Docker

A `Dockerfile` builds Warden as a sidecar for a Palworld server container; see
[docs/docker.md](docs/docker.md) (compose example with a Tailscale sidecar, and
`warden adduser` for accounts without a browser).

## Build from source

Go 1.27 or newer, no C compiler needed:
```
go build -o warden ./cmd/warden                                   # this machine
GOOS=windows GOARCH=amd64 go build -o warden.exe ./cmd/warden    # Windows
```

## Principles

- **Free and open:** MIT licence, no accounts, no telemetry, no update check.
- **Safe by default:** the panel listens on 127.0.0.1 only. Remote use goes through your own
  Tailscale network. Every change needs a signed-in admin, is protected against forged requests,
  and is written to the audit log. Player IP addresses never reach the browser.
- **Plain words:** errors say what's wrong and what to do about it.

See [docs/design.md](docs/design.md) for the design and its status, and
[docs/feature-survey.md](docs/feature-survey.md) for how Warden compares with 16 other tools.

## Signing and privacy

Windows builds are not code-signed: SignPath Foundation's free programme asks for an
established project first, and we don't qualify yet (see [the code signing policy](docs/code-signing-policy.md)).
Until that changes, Windows SmartScreen shows a warning ("More info" → "Run anyway"), and Smart App
Control, where it's turned on, blocks the program. Every release lists SHA-256 checksums of its
files and, from the first release built after they were added, a build provenance attestation from
GitHub. [Check your download](docs/verify-download.md) shows how to verify both. Warden sends nothing anywhere unless you configure it to. (With "update soon" on, it reads
Steam's public news feed for Palworld and asks Steam for the newest server build; no identifiers
are sent.)

Palworld is a trademark of Pocketpair, Inc. Palsforge Warden is an unofficial fan project and is
not affiliated with or endorsed by Pocketpair.

## Licence

[MIT](LICENSE). The save-file decoder in `internal/oodle` is a Go port of
[lztans](https://github.com/patodois/lztans) (MIT OR Apache-2.0, used under MIT; its notice is in
`internal/oodle/LICENSE-lztans`).
