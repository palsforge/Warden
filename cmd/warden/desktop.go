package main

// The Windows desktop app: `warden desktop` (the panel in its own window), `warden tray` (the tray
// icon), and `warden install-desktop` / `warden uninstall-desktop` (shortcuts and the link
// between a Windows user and a Warden account). See docs/desktop.md and package desktop.
//
// The icon and manifest in warden.exe come from winres/ (rsrc_windows_amd64.syso is generated and
// committed, so a plain `go build` includes them):
//go:generate go run github.com/tc-hib/go-winres@v0.3.3 make --in winres/winres.json --out rsrc --arch amd64

import (
	"errors"
	"fmt"
	"log"
	"os"
	"os/exec"
	"runtime"
	"strings"
	"time"

	"github.com/palsforge/warden/internal/auth"
	"github.com/palsforge/warden/internal/desktop"
	"github.com/palsforge/warden/internal/instances"
	"github.com/palsforge/warden/internal/store"
	"github.com/palsforge/warden/internal/web"
)

const desktopUsage = `
Desktop app (Windows):
  warden desktop                     open the panel in its own window (the background service keeps running)
  warden tray                        show Warden in the tray: status, open, back up now, restart
  warden install-desktop             Start menu and desktop shortcuts to the window, the tray at sign-in,
                                     and password-free sign-in for you on this machine
                                     (-account <name> picks the Warden owner/admin account; -no-tray)
  warden uninstall-desktop           remove them again (Warden itself keeps running)
`

var errWindowsOnly = errors.New("the desktop app is for Windows; elsewhere, open the panel in a web browser")

// desktopCommand runs the desktop subcommands; false = not one of them.
func desktopCommand(args []string) bool {
	if len(args) == 0 {
		return false
	}
	var err error
	switch args[0] {
	case "desktop", "-desktop", "--desktop":
		err = runDesktop("desktop", args[1:])
	case "tray", "-tray", "--tray":
		err = runDesktop("tray", args[1:])
	case "install-desktop":
		err = installDesktop(args[1:])
	case "uninstall-desktop":
		err = uninstallDesktop(args[1:])
	case "help", "-h", "--help":
		fmt.Print(usage + desktopUsage)
		return true
	default:
		return false
	}
	if err != nil {
		if args[0] == "install-desktop" || args[0] == "uninstall-desktop" {
			fmt.Fprintln(os.Stderr, "warden:", err)
		} else {
			desktop.Alert(desktop.Title(flagValue(args[1:], "name")), err.Error())
		}
		os.Exit(1)
	}
	return true
}

// desktopTarget is which Warden the desktop commands are about: instance name, data folder, and
// the -data argument to pass on ("" when it's the default).
func desktopTarget(args []string) (name, dataDir, dataArg string, err error) {
	name = flagValue(args, "name")
	if name != "" {
		if err := instances.ValidName(name); err != nil {
			return "", "", "", err
		}
	}
	dataArg = flagValue(args, "data")
	return name, dataDirFor(name, dataArg), dataArg, nil
}

// dataDirFor is a Warden's data folder: -data when given, else the instance's default.
func dataDirFor(name, dataArg string) string {
	switch {
	case dataArg != "":
		return dataArg
	case name != "":
		return instanceData(name)
	}
	return store.DefaultDir()
}

// defaultEndpoint is where a Warden's ports are when its service hasn't said (the main Warden's
// defaults; a named instance's own ports when this process can read them).
func defaultEndpoint(name string) desktop.Endpoint {
	l, a := instanceAddrs(name)
	return desktop.Endpoint{Name: name, Local: l, Admin: a}
}

func runDesktop(mode string, args []string) error {
	desktop.LetGoOfConsole()
	name, dataDir, dataArg, err := desktopTarget(args)
	if err != nil {
		return err
	}
	exe, err := os.Executable()
	if err != nil {
		return err
	}
	sid, _, err := desktop.CurrentUser()
	if err != nil {
		return err
	}
	app := &desktop.App{Name: name, DataDir: dataDir, DataArg: dataArg, Default: defaultEndpoint(name),
		TaskName: taskNameFor(name), Exe: exe, SID: sid}
	if desktop.Discover(dataDir, sid, app.Default).Local == "" {
		return fmt.Errorf("Warden doesn't know this server's ports yet. Run once, as administrator:\n  warden install-desktop -name %s", name)
	}
	if mode == "tray" {
		return app.RunTray()
	}
	return app.RunWindow(openAppWindow)
}

// openAppWindow opens url in Edge or Chrome's app mode (no address bar), or the default browser:
// the fallback when WebView2 is missing, like `warden open`.
func openAppWindow(url string) error {
	for _, b := range []string{
		`C:\Program Files (x86)\Microsoft\Edge\Application\msedge.exe`,
		`C:\Program Files\Microsoft\Edge\Application\msedge.exe`,
		`C:\Program Files\Google\Chrome\Application\chrome.exe`,
	} {
		if fileExists(b) {
			return exec.Command(b, "--app="+url, "--window-size=1280,860").Start()
		}
	}
	return exec.Command("rundll32", "url.dll,FileProtocolHandler", url).Start()
}

// desktopTickets turns on the desktop app's password-free sign-in in the service (Windows only)
// and tells each linked Windows user's app where this Warden's ports are. It runs after the data
// folder's permissions are reset at startup, so each user's folder gets its own rules back.
func desktopTickets(dataDir, name, local, admin string, st *store.Store, au *auth.Auth) web.DesktopTickets {
	if runtime.GOOS != "windows" {
		return nil
	}
	write := func() {
		links, err := desktop.LoadLinks(dataDir)
		if err != nil {
			log.Printf("desktop app links: %v", err)
		}
		for _, l := range links.Links {
			if err := desktop.WriteEndpoint(dataDir, l.SID, desktop.Endpoint{Name: name, Local: local, Admin: admin}, desktop.ProtectUserDir); err != nil {
				log.Printf("desktop app endpoint: %v", err)
			}
		}
	}
	write()
	go func() {
		// Another Warden on this machine starting up resets the permissions under the shared data
		// folder (protectDir), which takes the users' read access away again: put it back.
		for {
			time.Sleep(2 * time.Minute)
			write()
		}
	}()
	return &desktop.Tickets{DataDir: dataDir, Account: au.CanUseDesktop, Audit: st.Audit, Protect: desktop.ProtectUserDir, Local: local}
}

// hasFlag says args contain -name (a flag without a value).
func hasFlag(args []string, name string) bool {
	for _, a := range args {
		if a == "-"+name || a == "--"+name {
			return true
		}
	}
	return false
}

// elevatedChild runs the administrator part of an (un)install-desktop in an elevated copy of
// warden.exe (Windows asks for permission once), passing this user's identity along and printing
// what it reports.
func elevatedChild(cmd string, args []string, sid, user string) error {
	exe, err := os.Executable()
	if err != nil {
		return err
	}
	rep, err := os.CreateTemp("", "warden-desktop-*.txt")
	if err != nil {
		return err
	}
	rep.Close()
	defer os.Remove(rep.Name())
	child := append([]string{cmd, "-elevated", "-sid", sid, "-user", user, "-report", rep.Name()}, passOn(args)...)
	runErr := desktop.RunElevated(exe, child)
	if b, err := os.ReadFile(rep.Name()); err == nil && len(b) > 0 {
		fmt.Print(string(b))
	}
	if runErr != nil {
		return fmt.Errorf("the administrator part didn't finish (did Windows ask for permission and was it given?): %v", runErr)
	}
	return nil
}

// passOn keeps the user's own flags for the elevated copy.
func passOn(args []string) []string {
	var out []string
	for _, f := range []string{"name", "data", "account"} {
		if v := flagValue(args, f); v != "" {
			out = append(out, "-"+f, v)
		}
	}
	return out
}

// reporter prints, and also writes to the -report file for the unelevated parent to show.
func reporter(args []string) func(format string, a ...any) {
	path := flagValue(args, "report")
	return func(format string, a ...any) {
		s := fmt.Sprintf(format, a...)
		fmt.Print(s)
		if path != "" {
			if f, err := os.OpenFile(path, os.O_APPEND|os.O_WRONLY, 0); err == nil {
				f.WriteString(s)
				f.Close()
			}
		}
	}
}

func installDesktop(args []string) error {
	if runtime.GOOS != "windows" {
		return errWindowsOnly
	}
	name, dataDir, dataArg, err := desktopTarget(args)
	if err != nil {
		return err
	}
	exe, err := os.Executable()
	if err != nil {
		return err
	}
	sid, user := flagValue(args, "sid"), flagValue(args, "user")
	if sid == "" {
		if sid, user, err = desktop.CurrentUser(); err != nil {
			return err
		}
	}
	if !desktop.ValidSID(sid) {
		return errors.New("not a Windows user ID: " + sid)
	}
	child := hasFlag(args, "elevated")
	say := reporter(args)
	if desktop.Elevated() {
		if err := installDesktopAdmin(say, exe, sid, user, name, dataDir, dataArg, flagValue(args, "account")); err != nil {
			if hasFlag(args, "elevated") {
				say("%v\n", err) // for the parent to show
			}
			return err
		}
	} else if err := elevatedChild("install-desktop", args, sid, user); err != nil {
		return err
	}
	if child {
		return nil // the parent does this user's own part
	}
	sc := desktop.ShortcutPaths(os.Getenv, name)
	if hasFlag(args, "no-tray") || sc.Startup == "" {
		return nil
	}
	if err := desktop.CreateShortcut(sc.Startup, exe, desktop.AppArgs("tray", name, dataArg), "Palsforge Warden in the tray", true); err != nil {
		return err
	}
	fmt.Println("The tray icon starts when you sign in to Windows.")
	if !desktop.Elevated() { // start it now (not from an administrator window: it would run elevated)
		if desktop.StartDetached(exe, desktop.AppArgs("tray", name, dataArg)) == nil {
			fmt.Println("It's in the tray now (bottom right; it may be under the ^ arrow).")
		}
	}
	return nil
}

// installDesktopAdmin is the part that needs administrator rights: every user's Start menu and
// the shared desktop, the account link in Warden's data folder, and this user's own folder there.
func installDesktopAdmin(say func(string, ...any), exe, sid, user, name, dataDir, dataArg, account string) error {
	account, why, err := pickDesktopAccount(dataDir, account)
	if err != nil {
		return err
	}
	links, err := desktop.LoadLinks(dataDir)
	if err != nil {
		return err
	}
	if account != "" {
		if err := links.Set(sid, user, account); err != nil {
			return err
		}
		say("On this computer, %s opens Warden signed in as %s (no password).\n", orName(user, sid), account)
	} else {
		links.Remove(sid)
		say("%s\n", why)
	}
	if err := links.Save(dataDir); err != nil {
		return fmt.Errorf("couldn't save %s: %v", desktop.LinksFile, err)
	}
	l, a := instanceAddrs(name)
	if l != "" {
		if err := desktop.WriteEndpoint(dataDir, sid, desktop.Endpoint{Name: name, Local: l, Admin: a}, desktop.ProtectUserDir); err != nil {
			return err
		}
	}
	sc := desktop.ShortcutPaths(os.Getenv, name)
	desc := "Palsforge Warden: the Palworld server panel"
	for _, p := range []string{sc.StartMenu, sc.Desktop} {
		if err := desktop.CreateShortcut(p, exe, desktop.AppArgs("desktop", name, dataArg), desc, true); err != nil {
			return err
		}
	}
	say("Added %q to the Start menu and the desktop.\n", desktop.Title(name))
	return nil
}

func orName(user, sid string) string {
	if user != "" {
		return user
	}
	return sid
}

// pickDesktopAccount chooses the Warden account the desktop app signs in as: the one asked for
// (it must be an owner or admin), or the only owner. "" with a reason when there's none to use.
func pickDesktopAccount(dataDir, want string) (string, string, error) {
	st, err := store.Open(dataDir)
	if err != nil {
		return "", "", fmt.Errorf("couldn't open Warden's data in %s: %v", dataDir, err)
	}
	defer st.DB.Close()
	au, err := auth.New(st.DB)
	if err != nil {
		return "", "", err
	}
	if want != "" {
		if !au.CanUseDesktop(want) {
			return "", "", fmt.Errorf("%q isn't an owner or admin account (see Accounts in the panel)", want)
		}
		return want, "", nil
	}
	users, err := au.Users()
	if err != nil {
		return "", "", err
	}
	var owners []string
	for _, u := range users {
		if u["role"] == auth.Owner {
			owners = append(owners, u["name"].(string))
		}
	}
	switch len(owners) {
	case 1:
		return owners[0], "", nil
	case 0:
		return "", "There are no Warden accounts yet, so the window opens the server machine's own panel (you're the owner there). Add accounts under Accounts, then run install-desktop again to sign in as yours.", nil
	}
	return "", "There's more than one owner account; to sign in as one, run: warden install-desktop -account <name> (" + strings.Join(owners, ", ") + "). Until then the window opens the server machine's own panel.", nil
}

func uninstallDesktop(args []string) error {
	if runtime.GOOS != "windows" {
		return errWindowsOnly
	}
	name, dataDir, _, err := desktopTarget(args)
	if err != nil {
		return err
	}
	sid, user := flagValue(args, "sid"), flagValue(args, "user")
	if sid == "" {
		if sid, user, err = desktop.CurrentUser(); err != nil {
			return err
		}
	}
	if !desktop.ValidSID(sid) {
		return errors.New("not a Windows user ID: " + sid)
	}
	say := reporter(args)
	if desktop.Elevated() {
		if err := uninstallDesktopAdmin(say, sid, name, dataDir); err != nil {
			if hasFlag(args, "elevated") {
				say("%v\n", err) // for the parent to show
			}
			return err
		}
	} else if err := elevatedChild("uninstall-desktop", args, sid, user); err != nil {
		return err
	}
	if hasFlag(args, "elevated") {
		return nil
	}
	if sc := desktop.ShortcutPaths(os.Getenv, name); sc.Startup != "" {
		if err := os.Remove(sc.Startup); err == nil {
			fmt.Println("The tray icon no longer starts at sign-in (if it's showing now, right-click it and choose Quit tray).")
		}
	}
	return nil
}

func uninstallDesktopAdmin(say func(string, ...any), sid, name, dataDir string) error {
	links, err := desktop.LoadLinks(dataDir)
	if err != nil {
		return err
	}
	if links.Remove(sid) {
		if err := links.Save(dataDir); err != nil {
			return err
		}
		say("Password-free sign-in from the desktop app is off for this Windows user.\n")
	}
	os.RemoveAll(desktop.UserDir(dataDir, sid))
	sc := desktop.ShortcutPaths(os.Getenv, name)
	os.Remove(sc.Desktop)
	os.Remove(sc.StartMenu)
	// Warden itself is still installed: the Start menu gets back the entry `warden install` made.
	if exec.Command("schtasks", "/Query", "/TN", taskNameFor(name)).Run() == nil {
		if exe, err := os.Executable(); err == nil {
			startMenuShortcut(exe, name)
		}
	}
	say("Removed the desktop shortcuts. Warden keeps running; %q in the Start menu opens it in a browser window again.\n", desktop.Title(name))
	return nil
}

// desktopAfterInstall is the end of `warden install` on Windows (already elevated): the Start menu
// and desktop open the desktop window, and the tray starts at sign-in for the user installing.
// Failures only print: the service is installed either way, and `warden open` still works.
func desktopAfterInstall(exe, name, dataArg string) {
	if runtime.GOOS != "windows" {
		return
	}
	sid, user, err := desktop.CurrentUser()
	if err != nil {
		return
	}
	dataDir := dataDirFor(name, dataArg)
	say := func(f string, a ...any) { fmt.Printf(f, a...) }
	if err := installDesktopAdmin(say, exe, sid, user, name, dataDir, dataArg, ""); err != nil {
		fmt.Println("The desktop shortcuts weren't made:", err, "(run warden install-desktop to try again)")
		return
	}
	if sc := desktop.ShortcutPaths(os.Getenv, name); sc.Startup != "" {
		desktop.CreateShortcut(sc.Startup, exe, desktop.AppArgs("tray", name, dataArg), "Palsforge Warden in the tray", true)
	}
}

// openDesktopOrPanel opens the main Warden's desktop window after first-run setup (or the browser
// window where there's no desktop app).
func openDesktopOrPanel(exe string) {
	if runtime.GOOS == "windows" && desktop.StartDetached(exe, []string{"desktop"}) == nil {
		desktop.StartDetached(exe, []string{"tray"})
		return
	}
	openPanel("127.0.0.1:8282")
}
