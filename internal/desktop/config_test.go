package desktop

import (
	"os"
	"path/filepath"
	"testing"
)

func TestValidSID(t *testing.T) {
	for _, s := range []string{sid1, "S-1-5-18", "S-1-12-1-111-222-333-444"} {
		if !ValidSID(s) {
			t.Errorf("%q is a SID", s)
		}
	}
	for _, s := range []string{"", "S-1", "S-1-5", "s-1-5-18", "S-1-5-18\\..", "S-1-5-18/x", "S-1-5-18 ", "..", "C:\\Users"} {
		if ValidSID(s) {
			t.Errorf("%q is not a SID", s)
		}
	}
}

func TestLinks(t *testing.T) {
	data := t.TempDir()
	l, err := LoadLinks(data)
	if err != nil || len(l.Links) != 0 {
		t.Fatalf("no file is no links: %v %v", l, err)
	}
	l.Set(sid1, `PC\moss`, "moss")
	l.Set(sid1, `PC\moss`, "fern") // replaces
	l.Set(sid2, "", "moss")
	if err := l.Set("nope", "", "x"); err == nil {
		t.Fatal("a bad SID can't be linked")
	}
	if err := l.Save(data); err != nil {
		t.Fatal(err)
	}
	l2, _ := LoadLinks(data)
	if len(l2.Links) != 2 || l2.Account(sid1) != "fern" || l2.Account(sid2) != "moss" || l2.Account("S-1-5-18") != "" {
		t.Fatalf("round trip: %+v", l2)
	}
	if !l2.Remove(sid1) || l2.Remove(sid1) || l2.Account(sid1) != "" {
		t.Fatal("remove")
	}
	os.WriteFile(filepath.Join(data, LinksFile), []byte("{"), 0o600)
	if _, err := LoadLinks(data); err == nil {
		t.Fatal("a damaged file is an error, not silently no links")
	}
}

func TestDiscover(t *testing.T) {
	data := t.TempDir()
	def := Endpoint{Local: "127.0.0.1:8282", Admin: "127.0.0.1:8283"}
	if got := Discover(data, sid1, def); got != def {
		t.Fatalf("nothing written: the defaults, got %+v", got)
	}
	e := Endpoint{Local: "127.0.0.1:9000", Admin: "127.0.0.1:9001"}
	if err := WriteEndpoint(data, sid1, e, nil); err != nil {
		t.Fatal(err)
	}
	if got := Discover(data, sid1, def); got != e {
		t.Fatalf("the service's endpoint wins: %+v", got)
	}
	if got := Discover(data, sid2, def); got != def {
		t.Fatal("another user's endpoint isn't used")
	}
	if got := Discover(data, sid1, Endpoint{Name: "pvp"}); got.Local != "" {
		t.Fatal("an endpoint for another instance isn't used")
	}
	for _, bad := range []string{`{"local":"203.0.113.5:8282"}`, `{"local":"example.com:80"}`, `{"local":"127.0.0.1:8282","admin":"10.0.0.1:8283"}`, `{`} {
		os.WriteFile(filepath.Join(UserDir(data, sid1), EndpointFile), []byte(bad), 0o600)
		if got := Discover(data, sid1, def); got != def {
			t.Fatalf("%s: the app never follows an endpoint off this machine, got %+v", bad, got)
		}
	}
	if err := WriteEndpoint(data, "../x", e, nil); err == nil {
		t.Fatal("a bad SID never becomes a folder")
	}
}

func TestLoopback(t *testing.T) {
	for addr, want := range map[string]bool{"127.0.0.1:8282": true, "[::1]:8282": true, "127.0.0.1": false, "localhost:8282": false, "0.0.0.0:8282": false, "10.0.0.1:1": false} {
		if Loopback(addr) != want {
			t.Errorf("Loopback(%q) != %v", addr, want)
		}
	}
}

func TestPlacement(t *testing.T) {
	p := PlacementPath(t.TempDir(), "pvp")
	if filepath.Base(p) != "window-pvp.json" || filepath.Base(PlacementPath("x", "")) != "window.json" {
		t.Fatal("placement file names")
	}
	if _, ok := LoadPlacement(p); ok {
		t.Fatal("nothing saved yet")
	}
	want := Placement{X: 100, Y: 50, W: 1400, H: 900, Maximized: true}
	if err := SavePlacement(p, want); err != nil {
		t.Fatal(err)
	}
	if got, ok := LoadPlacement(p); !ok || got != want {
		t.Fatalf("round trip: %+v", got)
	}
	SavePlacement(p, Placement{X: -32000, Y: -32000, W: 160, H: 28}) // a minimized window: skipped
	if got, _ := LoadPlacement(p); got != want {
		t.Fatal("a minimized window's placement isn't saved over a good one")
	}
	os.WriteFile(p, []byte(`{"X":0,"Y":0,"W":10,"H":10}`), 0o600)
	if _, ok := LoadPlacement(p); ok {
		t.Fatal("a window too small to use isn't restored")
	}
}
