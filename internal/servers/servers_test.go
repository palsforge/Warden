package servers

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/palsforge/warden/internal/config"
	"github.com/palsforge/warden/internal/instances"
)

// serverDir makes a folder that looks like a Palworld server with its REST API on port.
func serverDir(t *testing.T, port int, opts string) string {
	t.Helper()
	dir := t.TempDir()
	p := config.SettingsPath(dir)
	os.MkdirAll(filepath.Dir(p), 0o755)
	if opts == "" {
		opts = `RESTAPIEnabled=True,AdminPassword="pw"`
	}
	body := fmt.Sprintf("[/Script/Pal.PalGameWorldSettings]\nOptionSettings=(ServerName=\"T\",RESTAPIPort=%d,%s)\n", port, opts)
	if err := os.WriteFile(p, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
	return dir
}

func TestAddChecksTheServerAndTheList(t *testing.T) {
	data := t.TempDir()
	mainDir := serverDir(t, 8212, "")
	a := serverDir(t, 8213, "")
	if _, err := Add(data, mainDir, Entry{Name: " pvp ", ServerDir: a}); err != nil {
		t.Fatalf("a good server must be added: %v", err)
	}
	bad := func(what string, e Entry, want string) {
		t.Helper()
		_, err := Add(data, mainDir, e)
		if err == nil || !strings.Contains(err.Error(), want) {
			t.Fatalf("%s: want an error mentioning %q, got %v", what, want, err)
		}
	}
	bad("a name already used", Entry{Name: "pvp", ServerDir: serverDir(t, 8214, "")}, "already has a server named pvp")
	bad("a name with capitals", Entry{Name: "PvP", ServerDir: serverDir(t, 8214, "")}, "lowercase")
	bad("a name that leaves the folder", Entry{Name: "../x", ServerDir: serverDir(t, 8214, "")}, "lowercase")
	bad("an empty name", Entry{Name: "", ServerDir: serverDir(t, 8214, "")}, "lowercase")
	bad("the first server's name", Entry{Name: "main", ServerDir: serverDir(t, 8214, "")}, "main")
	bad("the first server's REST port", Entry{Name: "b", ServerDir: serverDir(t, 8212, "")}, "port 8212, the same as Warden's first server")
	bad("another server's REST port", Entry{Name: "b", ServerDir: serverDir(t, 8213, "")}, "port 8213, the same as the server named pvp")
	bad("the same folder again", Entry{Name: "b", ServerDir: a}, "already in Warden")
	bad("the first server's folder", Entry{Name: "b", ServerDir: mainDir}, "already in Warden")
	bad("a folder that isn't a server", Entry{Name: "b", ServerDir: t.TempDir()}, "doesn't look like a Palworld server")
	bad("a folder that doesn't exist", Entry{Name: "b", ServerDir: filepath.Join(t.TempDir(), "gone")}, "no folder")
	bad("no folder given", Entry{Name: "b"}, "which folder")
	bad("REST API off", Entry{Name: "b", ServerDir: serverDir(t, 8215, `RESTAPIEnabled=False,AdminPassword="pw"`)}, "REST API is off")
	bad("no admin password", Entry{Name: "b", ServerDir: serverDir(t, 8215, `RESTAPIEnabled=True,AdminPassword=""`)}, "REST API is off")

	list, err := Load(data)
	if err != nil || len(list) != 1 || list[0].Name != "pvp" || list[0].ServerDir != a {
		t.Fatalf("only the good server is on the list: %v %v", list, err)
	}
	if _, err := Add(data, mainDir, Entry{Name: "b", ServerDir: serverDir(t, 8216, "")}); err != nil {
		t.Fatal(err)
	}
	if err := Remove(data, "nope"); err == nil {
		t.Fatal("removing a server that isn't listed must say so")
	}
	if err := Remove(data, "pvp"); err != nil {
		t.Fatal(err)
	}
	if list, _ := Load(data); len(list) != 1 || list[0].Name != "b" {
		t.Fatalf("after removing pvp: %v", list)
	}
	if _, err := os.Stat(a); err != nil {
		t.Fatal("removing a server never touches its folder")
	}
}

func TestLoadSkipsWhatAddWouldRefuse(t *testing.T) {
	data := t.TempDir()
	if list, err := Load(data); err != nil || len(list) != 0 {
		t.Fatalf("no file is an empty list: %v %v", list, err)
	}
	os.WriteFile(File(data), []byte(`[{"name":"ok","serverDir":"/x"},{"name":"../up","serverDir":"/y"},{"name":"ok","serverDir":"/z"},{"name":"main","serverDir":"/m"}]`), 0o600)
	list, err := Load(data)
	if err != nil || len(list) != 1 || list[0].ServerDir != "/x" {
		t.Fatalf("bad and repeated names are left out: %v %v", list, err)
	}
	os.WriteFile(File(data), []byte(`{not json`), 0o600)
	if _, err := Load(data); err == nil {
		t.Fatal("a broken file is an error, not an empty list")
	}
}

func TestClashesFindsSharedPorts(t *testing.T) {
	mainDir := serverDir(t, 8212, "")
	list := []Entry{{"a", serverDir(t, 8213, "")}, {"b", serverDir(t, 8212, "")}, {"c", serverDir(t, 8213, "")}, {"d", filepath.Join(t.TempDir(), "gone")}}
	c := Clashes(mainDir, list)
	if len(c) != 2 || c["b"] == nil || c["c"] == nil {
		t.Fatalf("b shares the first server's port and c shares a's: %v", c)
	}
}

func TestHeldByOtherNamesTheWardenAndHowToStopIt(t *testing.T) {
	shared, game := t.TempDir(), serverDir(t, 8219, "")
	if err := HeldByOther(shared, "", Entry{Name: "pvp", ServerDir: game}); err != nil {
		t.Fatalf("no other Warden is running: %v", err)
	}
	instances.Announce(shared, instances.Entry{Name: "old", Local: "127.0.0.1:8292", Admin: "127.0.0.1:8293", ServerDir: game})
	err := HeldByOther(shared, "", Entry{Name: "pvp", ServerDir: game})
	if err == nil || !strings.Contains(err.Error(), "the separate Warden named old") || !strings.Contains(err.Error(), "http://127.0.0.1:8292/") || !strings.Contains(err.Error(), "warden uninstall -name old") {
		t.Fatalf("it must say which Warden has the folder and how to stop it: %v", err)
	}
	if err := HeldByOther(shared, "old", Entry{Name: "pvp", ServerDir: game}); err != nil {
		t.Fatalf("a Warden's own entry doesn't count: %v", err)
	}
	// A Warden from before the folder was written down, with the same name: refused too.
	instances.Announce(shared, instances.Entry{Name: "pvp", Local: "127.0.0.1:8302", Admin: "127.0.0.1:8303"})
	err = HeldByOther(shared, "", Entry{Name: "pvp", ServerDir: serverDir(t, 8220, "")})
	if err == nil || !strings.Contains(err.Error(), "doesn't say which folder") || !strings.Contains(err.Error(), "warden uninstall -name pvp") {
		t.Fatalf("an old Warden with the same name: %v", err)
	}
	if err := HeldByOther(shared, "", Entry{Name: "other", ServerDir: serverDir(t, 8221, "")}); err != nil {
		t.Fatalf("another name and another folder is free: %v", err)
	}
}
