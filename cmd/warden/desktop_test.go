package main

import (
	"os"
	"strings"
	"testing"

	"github.com/palsforge/warden/internal/desktop"
)

func TestDesktopStartMenuShortcutReplacesInstallOne(t *testing.T) {
	t.Setenv("ProgramData", `C:\ProgramData`)
	for _, name := range []string{"", "pvp"} {
		want := strings.ReplaceAll(shortcutPath(name), "/", `\`) // filepath.Join uses / when tests run on Linux
		if got := desktop.ShortcutPaths(os.Getenv, name).StartMenu; got != want {
			t.Errorf("%q: install-desktop must write the same Start-menu entry as install: %s vs %s", name, got, want)
		}
		if desktop.Title(name) != taskNameFor(name) {
			t.Errorf("%q: the window's title matches the task and Start-menu name", name)
		}
	}
}

func TestDesktopArgs(t *testing.T) {
	args := []string{"-elevated", "-name", "pvp", "-account", "moss", "-sid", "S-1-5-18", "-report", "x.txt"}
	if !hasFlag(args, "elevated") || hasFlag(args, "no-tray") {
		t.Fatal("hasFlag")
	}
	if got := strings.Join(passOn(args), " "); got != "-name pvp -account moss" {
		t.Fatalf("only the user's own flags go to the elevated copy: %s", got)
	}
	name, data, arg, err := desktopTarget([]string{"-name", "pvp"})
	if err != nil || name != "pvp" || data != instanceData("pvp") || arg != "" {
		t.Fatalf("named instance: %s %s %s %v", name, data, arg, err)
	}
	if _, _, _, err := desktopTarget([]string{"-name", "../x"}); err == nil {
		t.Fatal("a bad instance name is refused")
	}
	if desktopCommand(nil) {
		t.Fatal("no arguments is not a desktop command")
	}
}
