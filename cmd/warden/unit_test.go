package main

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log"
	"net/http"
	"net/http/cookiejar"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/palsforge/warden/internal/auth"
	"github.com/palsforge/warden/internal/config"
	"github.com/palsforge/warden/internal/servers"
	"github.com/palsforge/warden/internal/web"
)

// fakeGameDir starts a fake game (REST API, one player online) and makes a server folder whose
// PalWorldSettings.ini points at it.
func fakeGameDir(t *testing.T, root, serverName, player string) string {
	t.Helper()
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/v1/api/info":
			fmt.Fprintf(w, `{"version":"v1.0.5","servername":%q}`, serverName)
		case "/v1/api/metrics":
			fmt.Fprint(w, `{"serverfps":60,"currentplayernum":1,"maxplayernum":32}`)
		case "/v1/api/players":
			fmt.Fprintf(w, `{"players":[{"name":%q,"userId":"steam_%s","level":5}]}`, player, player)
		}
	}))
	t.Cleanup(ts.Close)
	var port int
	fmt.Sscanf(strings.TrimPrefix(ts.URL, "http://127.0.0.1:"), "%d", &port)
	dir := filepath.Join(root, "game-"+player)
	p := config.SettingsPath(dir)
	os.MkdirAll(filepath.Dir(p), 0o755)
	os.WriteFile(p, []byte(fmt.Sprintf("[/Script/Pal.PalGameWorldSettings]\nOptionSettings=(ServerName=%q,RESTAPIEnabled=True,RESTAPIPort=%d,AdminPassword=\"pw\")\n", serverName, port)), 0o644)
	return dir
}

// quietSettings writes a warden.json that never starts or stops a game: something else runs it.
func quietSettings(t *testing.T, dataDir, serverDir string) {
	t.Helper()
	w := config.Defaults(serverDir)
	w.Control.Mode, w.Control.StartCommand = "external", []string{"true"}
	w.Nightly.Enabled, w.Update.Enabled = false, false
	os.MkdirAll(dataDir, 0o700)
	if err := config.Save(dataDir, w); err != nil {
		t.Fatal(err)
	}
}

// One Warden, three game servers, built the way main() builds them: buildUnit for the first,
// the hub and extraUnit for the others, plus a listed server whose folder is missing.
func TestThreeServersInOneWarden(t *testing.T) {
	root, err := os.MkdirTemp("", "warden-units")
	if err != nil {
		t.Fatal(err)
	}
	ctx, stop := context.WithCancel(context.Background())
	t.Cleanup(func() { stop(); os.RemoveAll(root) }) // the units' routines outlive the test; best effort
	data := filepath.Join(root, "data")
	dirs := map[string]string{"": fakeGameDir(t, root, "Main world", "Moss"), "a": fakeGameDir(t, root, "World A", "Ash"), "b": fakeGameDir(t, root, "World B", "Birch")}
	quietSettings(t, data, dirs[""])
	for _, n := range []string{"a", "b"} {
		quietSettings(t, servers.DataDir(data, n), dirs[n])
		if _, err := servers.Add(data, dirs[""], servers.Entry{Name: n, ServerDir: dirs[n]}); err != nil {
			t.Fatal(err)
		}
	}
	gone := fakeGameDir(t, root, "Gone", "Nobody")
	if _, err := servers.Add(data, dirs[""], servers.Entry{Name: "gone", ServerDir: gone}); err != nil {
		t.Fatal(err)
	}
	os.RemoveAll(gone)

	u, err := buildUnit(ctx, unitOpts{ServerDir: dirs[""], DataDir: data, Version: "test"})
	if err != nil {
		t.Fatal(err)
	}
	if u.Tag != "pal" {
		t.Fatalf("the first server's backups keep the usual name, got %q", u.Tag)
	}
	built := map[string]*web.Server{}
	hub := &web.Hub{Main: u.Srv, MainData: data, MainServerDir: dirs[""]}
	hub.Build = func(e servers.Entry) (*web.Server, error) {
		s, err := extraUnit(ctx, e, data, u.Srv.Auth, "127.0.0.1:1", "127.0.0.1:2")
		built[e.Name] = s
		return s, err
	}
	list, err := servers.Load(data)
	if err != nil || len(list) != 3 {
		t.Fatalf("the list: %v %v", list, err)
	}
	for _, e := range list { // main() starts them side by side (StartAll); one by one here, to check each
		if err := hub.Start(e); (err != nil) != (e.Name == "gone") {
			t.Fatalf("starting %s: %v", e.Name, err)
		}
	}
	for _, n := range []string{"a", "b"} {
		if got := built[n].Control.Cfg.Backups.Tag; got != "pal"+n {
			t.Fatalf("server %s's backups must be named after it, got tag %q", n, got)
		}
		if built[n].Auth != u.Srv.Auth {
			t.Fatalf("server %s must use the first server's accounts", n)
		}
	}
	for _, p := range []string{"warden.db", "servers/a/warden.db", "servers/b/warden.db", "servers/a/warden.json", "servers.json"} {
		if _, err := os.Stat(filepath.Join(data, filepath.FromSlash(p))); err != nil {
			t.Fatalf("each server keeps its own data: %v", err)
		}
	}
	if _, err := os.Stat(servers.DataDir(data, "gone")); err == nil {
		t.Fatal("a server that never started has no data folder")
	}

	ts := httptest.NewServer(hub.Handler()) // the administration port: sign-in needed
	t.Cleanup(ts.Close)
	jar, _ := cookiejar.New(nil)
	hc := &http.Client{Jar: jar}
	get := func(path string) (int, string) {
		resp, err := hc.Get(ts.URL + path)
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		b, _ := io.ReadAll(resp.Body)
		return resp.StatusCode, string(b)
	}
	for _, p := range []string{"/api/roster", "/s/a/api/roster", "/s/b/api/roster"} {
		if code, _ := get(p); code != 401 {
			t.Fatalf("%s before signing in: %d", p, code)
		}
	}
	if err := u.Srv.Auth.AddUser("moss", "correct horse battery", auth.Owner); err != nil {
		t.Fatal(err)
	}
	resp, err := hc.Post(ts.URL+"/api/login", "application/json", strings.NewReader(`{"name":"moss","password":"correct horse battery"}`))
	if err != nil || resp.StatusCode != 200 {
		t.Fatalf("sign in: %v %v", resp, err)
	}
	resp.Body.Close()

	// Each unit's own monitor fills its own roster: wait for the first sample of each.
	want := map[string]string{"/api/roster": "Moss", "/s/a/api/roster": "Ash", "/s/b/api/roster": "Birch"}
	deadline := time.Now().Add(10 * time.Second)
	for path, name := range want {
		for {
			code, body := get(path)
			if code == 200 && strings.Contains(body, name) {
				for _, other := range want {
					if other != name && strings.Contains(body, other) {
						t.Fatalf("%s lists %s, a player of another server: %s", path, other, body)
					}
				}
				break
			}
			if time.Now().After(deadline) {
				t.Fatalf("%s never listed %s: %d %s", path, name, code, body)
			}
			time.Sleep(50 * time.Millisecond)
		}
	}
	// Settings are each server's own file.
	for path, file := range map[string]string{"/api/settings": filepath.Join(data, "warden.json"), "/s/a/api/settings": filepath.Join(data, "servers", "a", "warden.json")} {
		code, body := get(path)
		var out struct {
			Path     string
			Settings config.Warden
		}
		json.Unmarshal([]byte(body), &out)
		if code != 200 || out.Path != file {
			t.Fatalf("%s must be %s: %d %s", path, file, code, body)
		}
	}
	code, body := get("/s/b/api/servers")
	var infos []web.ServerInfo
	json.Unmarshal([]byte(body), &infos)
	if code != 200 || len(infos) != 4 || !infos[1].Online || infos[1].ServerName != "World A" || !infos[2].Self || !strings.HasPrefix(infos[3].Error, "not running: ") {
		t.Fatalf("the list of servers: %d %s", code, body)
	}
}

// The first server's log lines are written as they always were; an extra server's carry its name.
func TestUnitLogPrefix(t *testing.T) {
	var buf bytes.Buffer
	old, flags := log.Writer(), log.Flags()
	log.SetOutput(&buf)
	log.SetFlags(0)
	unitLog("")("server: %s", "started")
	unitLog("pvp")("server: %s", "started")
	log.SetOutput(old)
	log.SetFlags(flags)
	if got := buf.String(); !strings.Contains(got, "\nserver: started\n") && !strings.HasPrefix(got, "server: started\n") || !strings.Contains(got, "[pvp] server: started\n") {
		t.Fatalf("log lines: %q", got)
	}
}
