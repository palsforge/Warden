# The desktop app (Windows)

Warden on Windows is two things in one `warden.exe`:

- **The background service:** the startup task ("Palsforge Warden", run as SYSTEM at boot) that
  runs the panel's ports, the nightly routine, backups and the crash watch. It runs whether or not
  anyone is signed in to Windows.
- **The desktop app:** a window and a tray icon for the person at the server machine. Each is a
  separate, ordinary per-user process that talks to the service over its loopback ports. Closing
  the window or quitting the tray never stops the service, the game server or a backup.

```
 warden desktop  (window, per user) ─┐
                                     ├─ http://127.0.0.1:8282  local port   ─┐
 warden tray     (tray, per user)  ──┘   (this machine only, the owner)      │   warden.exe -server …
                                                                             ├─ (SYSTEM startup task:
 window with a desktop ticket ──────── http://127.0.0.1:8283  admin port  ───┘   routine, backups, monitor)
                                         (sign-in; what tailscale serve publishes)
```

## Commands

| Command | What it does |
|---|---|
| `warden desktop [-name N]` | Opens the panel in its own window (also `warden -desktop`). A second run brings the open window to the front. |
| `warden tray [-name N]` | Shows the tray icon. One per Windows user and instance. |
| `warden install-desktop [-name N] [-account A] [-no-tray]` | Start menu and desktop shortcuts (every user) to the window, the tray at sign-in for you, and password-free sign-in for your Windows user. Asks Windows for permission once. |
| `warden uninstall-desktop [-name N]` | Removes the shortcuts, the tray at sign-in and your link. The Start menu gets back the entry `warden install` makes. Warden keeps running. |

`warden install` (and the double-click setup) runs the `install-desktop` steps at the end, so a
fresh install already has the window, the shortcuts and the tray. `-data <folder>` works with
every command when the service uses a non-default data folder.

## The window

- A native window titled "Palsforge Warden" with Warden's icon, using **Microsoft Edge WebView2**,
  which is part of Windows 10 and 11. No browser, no address bar.
- It opens at 1280×860, centred, and remembers its size, position and whether it was maximized
  (per Windows user and instance, in `%LOCALAPPDATA%\Palsforge Warden\window.json`; a position on a
  screen that's no longer attached is ignored). WebView2's own data (cookies, cache) is in
  `%LOCALAPPDATA%\Palsforge Warden\WebView2`.
- If the service isn't answering, the window says so and runs the startup task. If Windows
  doesn't let this user run it, it asks first and then asks Windows for permission; if that's
  declined, the window explains how to start it.
- Its log is `%LOCALAPPDATA%\Palsforge Warden\desktop.log` (the tray's is `tray.log`).

**If WebView2 is missing or broken** (some trimmed or old Windows installations), the app says
so, offers Microsoft's download page (<https://go.microsoft.com/fwlink/p/?LinkId=2124703>, the
Evergreen runtime installer) and meanwhile opens the panel the way `warden open` always has: Edge
or Chrome in app mode, or the default browser.

`warden.exe` is a console program (the service and the commands print to a console). The
shortcuts start the desktop modes minimized and they let go of the console at once, so at most a
console button flickers in the taskbar for a moment.

## The tray icon

| Icon | Meaning |
|---|---|
| Green shield, tick | The server is online; the tooltip says e.g. "Palsforge: Online, 3/32 players" |
| Amber shield | Restarting (after Restart from the tray), or paused until someone joins |
| Red shield, cross | The server is down or stopped |
| Grey shield | The background service isn't answering |

Click the icon to open the window. Its menu:

- **Open Warden**
- **Back up now**: the same backup as the panel's button (world, settings and mods, then the
  second place if one is set up); a message says how it went.
- **Restart server…**: asks first. With players online they get a 1-minute warning in game. It
  goes through the panel's normal restart (the same checks: refused while a backup or the nightly
  routine is running, written to the activity log).
- **Quit tray**: hides the icon. Warden keeps running.

The tray reads `/api/status` on the local port every 10 seconds and sends its two actions to the
panel's API like the panel's own buttons (with the local session's CSRF token).

## Password-free sign-in at the server machine

The local port has always treated whoever is at the server machine as the owner, without an
account. That stays. The desktop app adds a way to sign the window in as **your own Warden
account** (an owner or admin), so the activity log shows your name instead of "owner (on the
server)", without typing a password.

How it works:

1. `install-desktop` (run as administrator) links your Windows user, by its SID, to a Warden
   account in `desktop.json` in Warden's data folder, which only SYSTEM and Administrators can
   read or change. It picks the only owner account, or the one you name with `-account`. With no
   accounts yet there's no link, and the window opens the local panel (the first-run experience,
   where you add accounts).
2. When the window opens it asks the service, on the local port, for a ticket for its own SID.
   The service checks the link and that the account still exists and is an owner or admin, then
   writes 32 random bytes to `desktop\<SID>\ticket` in its data folder. That folder is restricted
   to SYSTEM, Administrators and that one Windows user. The ticket is never in an HTTP response.
   (The service puts those rules back every two minutes: another Warden starting on the same
   machine resets the permissions under the shared data folder.)
3. The window reads the file and opens `/desktop/enter?t=<ticket>` on the administration port.
   The service accepts it only if:
   - it's a ticket it issued (it keeps only a SHA-256 of it, in memory), not used before, and
     less than 60 seconds old; a new ticket for the same user cancels the old one;
   - the connection is a direct loopback connection addressed to a loopback name, with none of
     the headers a proxy adds (`X-Forwarded-For`, `Tailscale-User-Login`, …). Requests that
     `tailscale serve` forwards from the tailnet always carry them, so a ticket can never be used
     remotely. A ticket presented that way is burned anyway, because it has leaked;
   - the linked account still exists and is still an owner or admin.
4. Then it makes an ordinary session for that account (the same cookie and lifetime as a normal
   sign-in) and writes "signed in from the desktop app" to the activity log. Refusals are logged
   too, with the reason. If anything fails, a window on this machine is sent to the local panel.

What it doesn't change: remote sign-in (password, two-step codes, rate limits), API keys and
phone tokens work exactly as before; the ticket routes add nothing reachable from the tailnet;
nothing listens on anything but 127.0.0.1. Two-step sign-in isn't asked for in the desktop window,
because the ticket proves the person is signed in to Windows on the server itself, which is what
the local port already trusts with full owner rights.

Who can get a ticket: only a process running as the linked Windows user (or an administrator, who
can already read all of Warden's data) can read the file. Another local user can ask for a ticket
for your SID but can't read it.

## Libraries

| Library | Licence | Why |
|---|---|---|
| [github.com/jchv/go-webview2](https://github.com/jchv/go-webview2) | MIT | WebView2 through COM in pure Go: no cgo, so Windows builds still cross-compile from Linux with `GOOS=windows go build`. It bundles Microsoft's small WebView2Loader.dll (from the WebView2 SDK, BSD-3-Clause; loaded from memory through [go-winloader](https://github.com/jchv/go-winloader), ISC), so there's no DLL to ship. Maintained (latest change February 2026). The alternatives: `webview/webview_go` needs cgo and a C++ compiler; `wailsapp/go-webview2` is the Wails fork of the same code, tied to Wails' release cycle; Tauri would be a second program in Rust. |
| [fyne.io/systray](https://github.com/fyne-io/systray) | Apache-2.0 | The tray icon. No cgo on Windows (it uses the Win32 API through golang.org/x/sys); actively maintained, unlike `getlantern/systray` (last release 2023), which it was forked from. |
| [github.com/tc-hib/go-winres](https://github.com/tc-hib/go-winres) | 0BSD | Build-time only: writes the icon, version information and manifest into `cmd/warden/rsrc_windows_amd64.syso`. Not part of the program. |

## The icon and the Windows resources

The icon is the shield and tick from the panel's header, drawn by `internal/desktop/icons/gen.go`
(standard library only): `cmd/warden/winres/warden.ico` for the program, and one tray icon per
state. The program's resources (icon, version information, and a manifest: run as invoker,
per-monitor DPI aware, Windows 10 or later, modern controls for message boxes) are in
`cmd/warden/rsrc_windows_amd64.syso`, generated and committed so a plain `go build` includes them.
To change them:

```
cd internal/desktop/icons && go run gen.go   # redraw the icons
cd cmd/warden && go generate                 # rebuild the .syso from winres/winres.json
```

The version in `winres/winres.json` should follow the release.

## Not done yet

- A separate GUI-subsystem build (no console at all) would remove the taskbar flicker; it needs a
  second program, so for now one `warden.exe` does both.
- Links opened from the panel in a new window open a second WebView2 window rather than the
  default browser.
