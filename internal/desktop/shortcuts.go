package desktop

import (
	"strings"
)

// Title is the window's and the shortcuts' name: "Palsforge Warden", or "Palsforge Warden (pvp)"
// for a named instance (the same name the startup task and Start-menu entry use).
func Title(name string) string {
	if name == "" {
		return "Palsforge Warden"
	}
	return "Palsforge Warden (" + name + ")"
}

// Shortcuts are where install-desktop puts its shortcuts (Windows paths).
type Shortcuts struct {
	StartMenu string // every user's Start menu: opens the desktop window
	Desktop   string // the shared (Public) desktop: opens the desktop window
	Startup   string // this user's Startup folder: starts the tray icon at sign-in
}

// winJoin joins Windows path parts with backslashes whatever system builds the path.
func winJoin(parts ...string) string {
	for i, p := range parts {
		if i > 0 {
			p = strings.Trim(p, `\/`)
		} else {
			p = strings.TrimRight(p, `\/`)
		}
		parts[i] = strings.ReplaceAll(p, "/", `\`)
	}
	return strings.Join(parts, `\`)
}

// ShortcutPaths works out the shortcut paths from the environment (getenv is os.Getenv; a test
// passes its own). The Start-menu one is the same file `warden install` makes, so the desktop
// window replaces the browser window there.
func ShortcutPaths(getenv func(string) string, name string) Shortcuts {
	pd := getenv("ProgramData")
	if pd == "" {
		pd = `C:\ProgramData`
	}
	pub := getenv("PUBLIC")
	if pub == "" {
		pub = `C:\Users\Public`
	}
	t := Title(name)
	s := Shortcuts{
		StartMenu: winJoin(pd, `Microsoft\Windows\Start Menu\Programs`, t+".lnk"),
		Desktop:   winJoin(pub, "Desktop", t+".lnk"),
	}
	if ad := getenv("APPDATA"); ad != "" {
		s.Startup = winJoin(ad, `Microsoft\Windows\Start Menu\Programs\Startup`, t+" tray.lnk")
	}
	return s
}

// AppArgs are warden.exe's arguments for a mode ("desktop" or "tray") of an instance.
func AppArgs(mode, name, dataDir string) []string {
	a := []string{mode}
	if name != "" {
		a = append(a, "-name", name)
	}
	if dataDir != "" {
		a = append(a, "-data", dataDir)
	}
	return a
}

// psQuote is a PowerShell single-quoted string.
func psQuote(s string) string { return "'" + strings.ReplaceAll(s, "'", "''") + "'" }

// cmdLine joins arguments for a shortcut's Arguments field (Windows command-line quoting).
func cmdLine(args []string) string {
	out := make([]string, len(args))
	for i, a := range args {
		if a == "" || strings.ContainsAny(a, " \t\"") {
			a = `"` + strings.ReplaceAll(a, `"`, `\"`) + `"`
		}
		out[i] = a
	}
	return strings.Join(out, " ")
}

// ShortcutScript is the PowerShell that writes one .lnk. minimized starts the program minimized:
// warden.exe is a console program, so its console would otherwise flash up before the window
// (the desktop modes let go of it at once).
func ShortcutScript(lnk, exe string, args []string, desc string, minimized bool) string {
	style := 1
	if minimized {
		style = 7
	}
	dir := exe
	if i := strings.LastIndexAny(exe, `\/`); i > 0 {
		dir = exe[:i]
	}
	return "$s=(New-Object -ComObject WScript.Shell).CreateShortcut(" + psQuote(lnk) + "); " +
		"$s.TargetPath=" + psQuote(exe) + "; " +
		"$s.Arguments=" + psQuote(cmdLine(args)) + "; " +
		"$s.WorkingDirectory=" + psQuote(dir) + "; " +
		"$s.IconLocation=" + psQuote(exe+",0") + "; " +
		"$s.Description=" + psQuote(desc) + "; " +
		"$s.WindowStyle=" + string(rune('0'+style)) + "; " +
		"$s.Save()"
}
