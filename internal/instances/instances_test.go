package instances

import (
	"encoding/json"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
)

func TestAnnounceListAndPorts(t *testing.T) {
	d := t.TempDir()
	Announce(d, Entry{Name: "", ServerName: "Main", Local: "127.0.0.1:8282", Admin: "127.0.0.1:8283", Public: "127.0.0.1:8284"})
	Announce(d, Entry{Name: "pvp", ServerName: "PvP", Local: "127.0.0.1:8292", Admin: "127.0.0.1:8293", Public: "127.0.0.1:8294"})
	old := Entry{Name: "gone", Local: "127.0.0.1:8302"}
	Announce(d, old)
	past := time.Now().Add(-10 * time.Minute)
	os.Chtimes(filepath.Join(Dir(d), "gone.json"), past, past)
	b, _ := os.ReadFile(filepath.Join(Dir(d), "gone.json"))
	os.WriteFile(filepath.Join(Dir(d), "gone.json"), []byte(string(b[:len(b)-1])+"x"), 0o644) // corrupt: ignored
	l := List(d)
	if len(l) != 2 || l[0].ServerName != "Main" || l[1].Name != "pvp" {
		t.Fatalf("main first, live ones only: %+v", l)
	}
	loc, adm, pub := Ports(d)
	if loc == "127.0.0.1:8292" || loc == "" || adm == "" || pub == "" {
		t.Fatalf("a new instance must not take a known instance's ports: %s %s %s", loc, adm, pub)
	}
	if ValidName("PvP Server") == nil || ValidName("pvp-2") != nil || ValidName("main") == nil {
		t.Fatal("names")
	}
	Announce(d, Entry{Name: "evil", Local: "127.0.0.1:8402", Admin: "127.0.0.1:8403", Remote: "https://evil.example/"})
	Announce(d, Entry{Name: "evil2", Local: "evil.example:80", Admin: "127.0.0.1:8413"})
	for _, e := range List(d) {
		if e.Name == "evil" || e.Name == "evil2" {
			t.Fatalf("an entry pointing anywhere but this machine or a Tailscale address is ignored: %+v", e)
		}
	}
	if Tag("pvp-2") != "palpvp2" {
		t.Fatal(Tag("pvp-2"))
	}
}

func TestHolderFindsTheWardenThatHasAFolder(t *testing.T) {
	d, game, extra := t.TempDir(), t.TempDir(), t.TempDir()
	Announce(d, Entry{Name: "", Local: "127.0.0.1:8282", Admin: "127.0.0.1:8283", ServerDir: t.TempDir(), Also: []string{extra}})
	Announce(d, Entry{Name: "pvp", Local: "127.0.0.1:8292", Admin: "127.0.0.1:8293", ServerDir: game})
	b, _ := os.ReadFile(filepath.Join(Dir(d), "pvp.json"))
	if !strings.Contains(string(b), `"serverDir"`) {
		t.Fatalf("the folder must be written to the file: %s", b)
	}
	if e, ok := Holder(d, "", game+string(filepath.Separator)); !ok || e.Name != "pvp" {
		t.Fatalf("pvp has that folder: %+v %v", e, ok)
	}
	if e, ok := Holder(d, "pvp", extra); !ok || e.Name != "" {
		t.Fatalf("the main Warden runs that folder as an extra server: %+v %v", e, ok)
	}
	if _, ok := Holder(d, "pvp", game); ok {
		t.Fatal("a Warden's own entry doesn't count")
	}
	if _, ok := Holder(d, "", t.TempDir()); ok {
		t.Fatal("nobody has that folder")
	}
	if runtime.GOOS == "windows" != SameDir(filepath.Join(game, "Pal"), filepath.Join(game, "PAL")) {
		t.Fatal("letter case counts everywhere but on Windows")
	}
	// A Warden that stopped more than 3 minutes ago no longer holds anything.
	stale, _ := json.Marshal(Entry{Name: "pvp", Local: "127.0.0.1:8292", Admin: "127.0.0.1:8293", ServerDir: game, Updated: time.Now().Add(-4 * time.Minute)})
	os.WriteFile(filepath.Join(Dir(d), "pvp.json"), stale, 0o644)
	if _, ok := Holder(d, "", game); ok {
		t.Fatal("an entry older than 3 minutes is a Warden that has stopped")
	}
}
