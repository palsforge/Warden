package main

import (
	"bytes"
	"strings"
	"testing"

	"github.com/palsforge/warden/internal/instances"
	"github.com/palsforge/warden/internal/servers"
	"github.com/palsforge/warden/internal/store"
)

func TestServersCommand(t *testing.T) {
	root := t.TempDir()
	t.Setenv("ProgramData", root) // Warden's default data folder, for this test only
	data := store.DefaultDir()
	mainDir, a, b := fakeGameDir(t, root, "Main world", "Moss"), fakeGameDir(t, root, "World A", "Ash"), fakeGameDir(t, root, "World B", "Birch")
	quietSettings(t, data, mainDir)
	run := func(args ...string) (string, error) {
		var out bytes.Buffer
		err := serversCmd(args, &out)
		return out.String(), err
	}
	out, err := run()
	if err != nil || !strings.Contains(out, mainDir) || !strings.Contains(out, "No extra servers") {
		t.Fatalf("an empty list: %q %v", out, err)
	}
	for what, tc := range map[string]struct {
		args []string
		want string
	}{
		"no folder":                  {[]string{"add", "-name", "a"}, "use: warden servers"},
		"a bad name":                 {[]string{"add", "-name", "Bad Name", "-server", a}, "lowercase"},
		"the first server's folder":  {[]string{"add", "-name", "a", "-server", mainDir}, "already in Warden"},
		"a folder that isn't a game": {[]string{"add", "-name", "a", "-server", t.TempDir()}, "doesn't look like a Palworld server"},
		"a word it doesn't know":     {[]string{"start", "a"}, "use: warden servers"},
		"removing nothing":           {[]string{"remove"}, "use: warden servers"},
	} {
		if _, err := run(tc.args...); err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Fatalf("%s: want an error mentioning %q, got %v", what, tc.want, err)
		}
	}
	out, err = run("add", "-name", "a", "-server", a)
	if err != nil || !strings.Contains(out, "Added a") || !strings.Contains(out, "the next time Warden starts") || !strings.Contains(out, servers.DataDir(data, "a")) {
		t.Fatalf("add: %q %v", out, err)
	}
	if _, err := run("add", "-name=a", "-server="+b); err == nil || !strings.Contains(err.Error(), "already has a server named a") {
		t.Fatalf("the same name twice: %v", err)
	}
	// Another Warden (set up the old way) is still running server b: not added.
	instances.Announce(data, instances.Entry{Name: "old", Local: "127.0.0.1:8292", Admin: "127.0.0.1:8293", ServerDir: b})
	if _, err := run("add", "-name", "b", "-server", b); err == nil || !strings.Contains(err.Error(), "the separate Warden named old") || !strings.Contains(err.Error(), "warden uninstall -name old") {
		t.Fatalf("a folder another Warden has: %v", err)
	}
	out, _ = run()
	if list, _ := servers.Load(data); len(list) != 1 || list[0].Name != "a" || !strings.Contains(out, a) || strings.Contains(out, b) {
		t.Fatalf("the list: %v %q", list, out)
	}
	// Another data folder: its own list.
	other := t.TempDir()
	if out, err := run("add", "-data", other, "-name", "b2", "-server", a); err != nil || !strings.Contains(out, servers.DataDir(other, "b2")) {
		t.Fatalf("add with -data: %q %v", out, err)
	}
	if list, _ := servers.Load(data); len(list) != 1 {
		t.Fatalf("-data must not touch the default list: %v", list)
	}
	out, err = run("remove", "a")
	if err != nil || !strings.Contains(out, "data folder is kept") {
		t.Fatalf("remove: %q %v", out, err)
	}
	if list, _ := servers.Load(data); len(list) != 0 {
		t.Fatalf("after removing: %v", list)
	}
	if _, err := run("remove", "a"); err == nil || !strings.Contains(err.Error(), "no server named a") {
		t.Fatalf("removing it twice: %v", err)
	}
}
