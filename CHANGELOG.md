# Changelog

## 1.1.0 (2026-12-28)

- **One Warden for several game servers.** Add each extra server in Settings ("Add a server") or
  with `warden servers add`; a picker at the top of the panel switches between them. Each server
  keeps its own data, backups, schedule and settings. You sign in once for all of them, and one
  Discord bot answers for all of them (its commands get a `server` choice). With one server,
  nothing changes. One Warden per server still works; the README says how to move over.
- **Player history is kept per world.** First joined, last seen and time played now belong to the
  world the server is running, so a fresh world starts a fresh history.
- **Move a character to another login.** For a player who changed platform (Steam to PlayStation,
  or back) or whose account ID changed: on the player page, an admin picks the new login, checks the
  preview and types the character's name. Warden stops the server the safe way, makes a verified
  backup, swaps the two player IDs in Level.sav and the players' own files, checks the result and
  starts the server again; Undo puts the files back from that backup. If the new login already has
  a character, the two trade places (the owner only). Panel only: never through an API key or the
  Discord bot, and not something players can ask for.
- **`warden passwd <name>`** sets a new password for an account from the machine's own command line,
  for an owner who has forgotten theirs (before, the only way back in was making a second owner
  account). `-no-2fa` also turns off the account's two-step sign-in, for a lost authenticator. It is
  written to the audit log. A sign-in already open in a browser lasts until it ends or you sign out.
- **"A backup is much smaller than usual."** When a new data backup comes out under half the
  typical size of the ones before it (the middle of the last seven), Warden says so on the Backups
  page and sends one alert, and keeps the last normal-sized backup from being pruned. That is
  expected after a fresh world or a wipe, and an admin dismisses it; if nothing like that happened,
  the world may have been lost. After a dismissal only newer backups set the usual size.
- **Warden's own data is backed up.** Each nightly backup now also makes a small
  `<tag>-state-<date>.zip` of Warden's data folder: its database (copied safely while Warden runs),
  settings and records. It goes to the same second places and follows the same retention. Left out:
  backups, logs, the desktop window's browser profile and the SFTP private key. The quick backups
  taken before a player reset or wipe don't include it.
- **Easier to trust an unsigned download.** Each GitHub release now carries a build provenance
  attestation (proof of which commit and workflow built each file) alongside the SHA-256 checksums,
  and the release notes say how to check them. New guide: [Check your download](docs/verify-download.md).
  The code signing policy and README now say plainly that Warden isn't signed and why.
- **Add Warden to your phone's home screen.** The panel now has an icon and opens full-screen
  (Share → Add to Home Screen on an iPhone, menu → Install app on Android).

## 1.0.0 (2026-12-12)

The first public release. The entries below include the changes made during development, newest first.

- **Discord to game chat: /chat.** Set a chat channel (Settings → Discord commands → Chat channel ID)
  and anyone there can use `/chat` to send a line into the game, shown as "[Discord] name: text"
  through PalDefender's broadcast. Up to 150 characters, one per person every 15 seconds (3
  seconds between anyone's), control characters and angle brackets removed. With PalDefender's
  own chat webhook pointed at the same channel, chat runs both ways.
- **Live status in its own channel.** The live server-status message can post through its own
  webhook (Settings → Notifications → Status channel webhook), so a public #server-status shows it
  while admin alerts stay in a private channel. Empty keeps the old behaviour (the alerts webhook).
  The webhook is kept like the other secrets.
- **News to Discord.** Warden can post new entries of a news feed (RSS or Atom, such as your
  website's news) to a Discord channel through its own webhook: title, summary, link and date,
  each post once, checked every 10 minutes, with an optional @everyone, @here or role ping.
  Turning it on posts only the newest entry, and only if it's from the last 3 days, so the
  archive isn't repeated. The webhook is kept like the other secrets. Settings → News to Discord.
- **Weekly events can multiply the normal rates.** Write `ExpRate=x2` to double whatever the server
  normally runs (2 becomes 4 on a 2x server, 30 becomes 50 on a 30x one, kept within the setting's
  range), instead of a fixed number that's only right for one set of rates. `x1.5`, `x5`, `x10`,
  `×2` and `*2` work too, up to x100; plain numbers still set a value exactly. Only number settings
  can be multiplied. When a multiplier would go past a setting's limit, the value is held at the
  limit and the server's events list (and the log) says so. The normal values still come back when
  the event ends.
- **Windows no longer stops Warden after 3 days.** Task Scheduler gives every task it creates a
  3-day run limit, and `schtasks /Create` can't change it, so Warden's startup task was ended
  exactly 72 hours after each boot: no crash, nothing in Warden's log ("terminated by request"),
  and the game kept running unwatched, with no crash watch or nightly routine. Found on the
  Palsforge server (5 Dec, down 20 hours). `warden install` now takes the limit off and has
  Task Scheduler restart Warden a minute after a failure; Warden also checks its own task when it
  starts and fixes older installs (logged once; it takes effect from Warden's next start).
- **The public `status.json` includes uptime.** A new `uptime` field gives the game server's uptime in
  seconds, so websites reading the feed (palsforge.com) can show it next to the player count.
- **Full wipe now takes loose builds too.** Chests, beds, walls, campfires and anything else the
  player placed outside a base are removed with what's stored in them and the crafting or repair
  work tied to them; builds inside a base stay with it. A wipe also works when only such builds
  are left (a character removed earlier). Found on the lab server, where a wiped player's 31
  builds stayed in the world.
- **Player danger zone: reset or fully wipe a player.** On a player's page (Players → Manage),
  admins and the owner can **reset their character** (their `Players/<id>.sav` and its
  `<id>_dps.sav` go; the game makes a new character when they next join; their bases, Pals and
  guild stay, unowned) or **fully wipe** them: also their entry in `Level.sav`, every Pal they own
  (or keep in their party or Pal box), their inventory and Pal box containers, and their guild
  membership. A guild they were alone in goes with its guild chest; its bases are removed through
  PalDefender first (owner only, as with base deletion). In a shared guild the others keep it and
  the next member leads it if they led it. Either way: type their name to confirm, optional ban,
  the server is stopped the safe way, a verified backup (pinned) is made and checked to hold the
  files, a wipe is checked by reading the new `Level.sav` back (the player and what they owned
  gone, every other player's Pals and guilds unchanged) before it replaces the old one, and the
  server starts again. **Undo** puts the files back from that backup the same way (for a wipe:
  the whole `Level.sav`, so world progress since is lost). Audited; panel only (no API keys,
  Discord bot or phones). Warden now reads Palworld's Oodle-compressed saves itself (a pure-Go
  decoder ported from the MIT-licensed lztans) and writes `Level.sav` back with uncompressed
  Oodle blocks, which the game compresses again at its next save. A wipe refuses rather than
  guesses when a guild's data has a layout it doesn't know (a reset still works then).
- **Night mode by default.** The panel (sign-in page included) is dark whatever the system
  setting; a switch in the top bar picks Dark, Light or Follow system, remembered per browser,
  with no flash of the other theme on load. Every colour is now a theme token, which also fixes
  a few light-only colours (failed tags, warnings, errors) that showed in dark mode. The public
  status page is dark too.
- **Discord commands**: a slash-command bot in your own Discord server. /status for everyone;
  /players, /announce and /kick for the roles you map to Moderator; /ban, /save, /backup,
  /restart, /start and /stop for Admin roles. Player names autocomplete; bans, restarts and stops
  ask "are you sure?" (only the asker can answer). Each command goes through the panel's own
  permission checks and is recorded in Activity as discord:<name>; the bot never gets owner
  powers. The token is kept like the other secrets. Settings → Discord commands.
- **Guilds: last played and base clean-up.** Each guild shows when its members last played
  (PalDefender's member list matched to Warden's records), with a filter for guilds idle 14–90+
  days. The owner can delete a base: Warden backs up first (a restore brings it back), then has
  PalDefender remove it, and records what went (buildings, Pals, items) in Activity. Checked
  against a live PalDefender 1.9.3, whose base IDs differ from its docs.
- **Files** (owner only): the server's config, mod, PalDefender and log folders. Edit text
  files in the browser (a file changed meanwhile isn't overwritten), upload, download, delete.
  Every save keeps the previous version (last 20 per file, viewable and restorable), deletes go
  to Warden's bin, and everything is in Activity. World saves stay with Backups; PalDefender's
  token folder is never shown; paths can't leave the folders, even through links.
- **Who has joined comes from the game.** The Players page counts everyone with a save in the
  running world (and names them, with their guild, through PalDefender); the first-join time is
  when the game created their save. Players who joined while Warden wasn't running are listed
  as "not seen by Warden" instead of missing. Warden's own records now carry the game's player
  ID, so the two always line up.
- **Progression and technology** (admins, with PalDefender): give experience, technology
  points, ancient technology points and any of the 13 relic types; see a player's unlocked
  technologies, learn or forget specific ones or all (forgetting all asks to type FORGET); give
  Pal eggs with a chosen Pal and level, and custom Pals from PalDefender's templates. The player
  page shows level, EXP, unspent points, bosses and captures in plain words. Everything is in
  Activity. Players must be online (PalDefender works through their live game): offline, the
  page says so and the buttons are off.
- Layout pass, graphs, the Inter font, side menu grouped Server / Players / Records / Admin.

## 1.0.0-rc.3 (2026-11-20)

- Linux tested with a real Palworld server in Docker (backups, settings with a restart, a full
  restore); three sidecar problems found and fixed; the Docker guide is the tested setup.
- Bring a world from co-op; crash hints; the settings file checked before every start.
- "Update soon" checks at start-up and watches Pocketpair's patch announcements on Steam.
- Status page: how to join, who can join, rules. Players: filter by recent or inactive.
- Backups page lists the off-site places with their last copy; on phones each backup is a card.
- Dashboard tells "paused", "stopped" and "not answering" apart.
- A fourth security review: 11 findings, none high, all fixed.

## 1.0.0-rc.2 (2026-11-20)

Everything in rc.1, plus what the needs research showed server owners struggle with most, and a
polish pass from screenshots of every page (phone and desktop, light and dark) and an
accessibility scan (no WCAG 2 A/AA violations).

**From the needs research (server owners' most common problems)**
- "Can players get in?": checks the game port, Windows Firewall (rules that really cover it),
  the community-list flag consoles depend on, crossplay, and gives the router/CGNAT hint, all on
  the machine, each problem with its exact fix.
- A world's WorldOption.sav silently overrides the settings file: Warden detects it, can set it
  aside, and shows any setting the running server isn't using.
- Update soon after a new game build (optional), so players aren't turned away as
  "incompatible version" until the night: checked 2 minutes after Warden starts and every 30
  minutes, and every 5 minutes for 6 hours after Pocketpair announces a patch on Steam. New
  patch announcements reach the admin (Discord/ntfy) with the link; the dashboard shows the
  latest Palworld news. (Only with this option on does Warden read Steam's public news feed.)
- REST API only: Pocketpair has deprecated RCON and says it will stop working.
- Bring a world from co-op: upload the world folder's zip; Warden adds it beside the current
  world (never replacing one), sets its WorldOption.sav aside, explains the host-character
  limit, and switches with a backup first.
- Crash hints: after a crash, the alert names what the crash report and logs point at (a mod,
  running out of memory, the game's error).
- The settings file is checked before every start (a broken file makes the game run on defaults).
- Linux: tested with a real server in Docker; the Docker guide is the tested setup.
- Phones: one-row section menu, readable graphs; the last-backup tile shows the newest backup.

## 1.0.0-rc.1 (2026-11-20)

The first release candidate. Warden has run a live Palworld community server on Windows since
19 November, with three test servers beside it for the multi-server features.

**Running the server**
- Supervise the server (crash restarts, CPU cores) or work alongside an existing watchdog or service.
- Nightly routine: in-game warnings, save, stop, back up, update through SteamCMD, start, health check.
  Whatever fails, the server is started again, and the run's report says what happened.
- Restarts a frozen server and (optionally) one using too much memory, at most 3 times in 6 hours.
- Holds game updates while mods are on until an admin allows the new build.
- Auto-pause when empty (private servers): the first connection attempt wakes it.
- Several servers on one machine (one Warden each, with a switcher) and several worlds per server.
- Install a server from nothing: `warden install-server`, or NEW in the double-click setup.

**Backups**
- World, settings and mods nightly; a whole-server image weekly or nightly; SHA-256 checksums.
- Second places: another folder or NAS, SFTP (pinned host key), S3-compatible storage, WebDAV.
  Every copy is read back and checked; retention there is decided from what's there.
- Restore with a preview, a safety backup and automatic rollback. Backups before a crash are kept.

**Players and community**
- Who's on, everyone who has played, kick / ban / unban (game and PalDefender lists), notes,
  allow-list, a fast-levelling flag, a map with bases and last known positions.
- With PalDefender: inventories, Pals, guilds, giving items or Pals, cheat logs.
- Server messages and welcomes, weekly events (e.g. double-XP weekends), join/leave alerts,
  a live Discord status message, a public read-only status page.

**Settings**
- The game's settings in plain words, with presets and import/export, written only while the
  server is stopped (Palworld rewrites its file on shutdown). Engine.ini and launch options.

**Access and safety**
- No sign-in at the server machine itself; accounts for remote admins on a separate port, shared
  only on your Tailscale network. Roles, two-step sign-in, API keys for bots, an audit log.
- Nothing listens beyond 127.0.0.1; secrets never reach the browser; player IP addresses are
  never shown; Warden's folders are restricted to SYSTEM and Administrators on Windows.
- Three independent security reviews; every finding fixed.

**Known limits**
- Windows builds are not code-signed yet: SmartScreen warns ("More info" → "Run anyway"), and
  Smart App Control, where it's on, blocks the program.
- No translations yet (planned for 1.1); no character / host-save migration (Palworld's saves use
  proprietary Oodle compression); no Discord command bot (API keys let existing bots use Warden; added in rc.4).
- Not yet tried by hand: the double-click setup's Windows permission prompt; the map's
  coordinates against in-game positions.
