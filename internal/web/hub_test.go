package web

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/palsforge/warden/internal/auth"
	"github.com/palsforge/warden/internal/config"
	"github.com/palsforge/warden/internal/monitor"
	"github.com/palsforge/warden/internal/palworld"
	"github.com/palsforge/warden/internal/servers"
	"github.com/palsforge/warden/internal/store"
)

// fakeServer is a fake game (its REST API, with one player online) and a server folder whose
// PalWorldSettings.ini points at it.
type fakeServer struct {
	dir  string
	port int
	game *palworld.Client
}

func newFakeServer(t *testing.T, serverName, player string) *fakeServer {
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
	f := &fakeServer{dir: t.TempDir()}
	fmt.Sscanf(strings.TrimPrefix(ts.URL, "http://127.0.0.1:"), "%d", &f.port)
	f.game = palworld.New("127.0.0.1", f.port, "pw")
	p := config.SettingsPath(f.dir)
	os.MkdirAll(filepath.Dir(p), 0o755)
	os.WriteFile(p, []byte(fmt.Sprintf("[/Script/Pal.PalGameWorldSettings]\nOptionSettings=(ServerName=%q,RESTAPIEnabled=True,RESTAPIPort=%d,AdminPassword=\"pw\")\n", serverName, f.port)), 0o644)
	return f
}

type hubFixture struct {
	hub            *Hub
	data           string // the main data folder
	games          map[string]*fakeServer
	stores         map[string]*store.Store
	admin, local   *client
	restarts, bldN int
}

// hubSetup is one Warden with three game servers: the main one, "a" and "b", each with its own
// fake game, server folder and database. The extra servers go through the same Add and Start
// the panel's "Add a server" uses.
func hubSetup(t *testing.T) *hubFixture {
	t.Helper()
	f := &hubFixture{data: t.TempDir(), games: map[string]*fakeServer{}, stores: map[string]*store.Store{}}
	f.games[""] = newFakeServer(t, "Main world", "Moss")
	f.games["a"] = newFakeServer(t, "World A", "Ash")
	f.games["b"] = newFakeServer(t, "World B", "Birch")
	mainStore, err := store.Open(f.data)
	if err != nil {
		t.Fatal(err)
	}
	au, _ := auth.New(mainStore.DB)
	f.stores[""] = mainStore
	main := &Server{Game: f.games[""].game, Store: mainStore, Auth: au, Version: "test"}
	f.hub = &Hub{Main: main, MainData: f.data, MainServerDir: f.games[""].dir, Restart: func() { f.restarts++ }}
	f.hub.Build = func(e servers.Entry) (*Server, error) {
		f.bldN++
		if e.Name == "boom" {
			panic("a fault while starting")
		}
		ini, err := config.ReadSettings(config.SettingsPath(e.ServerDir))
		if err != nil {
			return nil, err
		}
		st, err := store.Open(servers.DataDir(f.data, e.Name))
		if err != nil {
			return nil, err
		}
		f.stores[e.Name] = st
		// Deliberately its own accounts: the hub must still make sign-in the main one's.
		own, _ := auth.New(st.DB)
		return &Server{Game: palworld.New("127.0.0.1", ini.RESTPort, ini.AdminPassword), Store: st, Auth: own, Version: "test"}, nil
	}
	for _, n := range []string{"a", "b"} {
		e, err := servers.Add(f.data, f.hub.MainServerDir, servers.Entry{Name: n, ServerDir: f.games[n].dir})
		if err != nil {
			t.Fatal(err)
		}
		if err := f.hub.Start(e); err != nil {
			t.Fatal(err)
		}
	}
	ats := httptest.NewServer(f.hub.Handler())
	lts := httptest.NewServer(localOnly(f.hub.Handler()))
	t.Cleanup(ats.Close)
	t.Cleanup(lts.Close)
	noFollow := func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	f.admin = &client{t: t, base: ats.URL, http: &http.Client{Jar: newJar(), CheckRedirect: noFollow}}
	f.local = &client{t: t, base: lts.URL, http: &http.Client{Jar: newJar(), CheckRedirect: noFollow}}
	au.AddUser("moss", "correct horse battery", auth.Owner)
	au.AddUser("mod", "correct horse battery", auth.Moderator)
	return f
}

// raw is one request, returning the status, the body and the response (for headers).
func (c *client) raw(method, path, body string, csrf bool) (int, string, *http.Response) {
	c.t.Helper()
	req, _ := http.NewRequest(method, c.base+path, strings.NewReader(body))
	if body != "" {
		req.Header.Set("Content-Type", "application/json")
	}
	if csrf {
		req.Header.Set("X-CSRF", c.csrf)
	}
	resp, err := c.http.Do(req)
	if err != nil {
		c.t.Fatal(err)
	}
	defer resp.Body.Close()
	b, _ := io.ReadAll(resp.Body)
	return resp.StatusCode, string(b), resp
}

func (c *client) serverList(path string) []ServerInfo {
	c.t.Helper()
	code, body, _ := c.raw("GET", path, "", false)
	var out []ServerInfo
	if err := json.Unmarshal([]byte(body), &out); code != 200 || err != nil {
		c.t.Fatalf("GET %s: %d %s", path, code, body)
	}
	return out
}

func TestHubRoutesEachPrefixToItsServer(t *testing.T) {
	f := hubSetup(t)
	c := f.local // the local port: the owner, no sign-in
	for path, want := range map[string]string{"/api/status": "Main world", "/s/a/api/status": "World A", "/s/b/api/status": "World B"} {
		code, body, _ := c.raw("GET", path, "", false)
		if code != 200 || !strings.Contains(body, want) {
			t.Fatalf("%s must reach %s: %d %s", path, want, code, body)
		}
		for _, other := range []string{"Main world", "World A", "World B"} {
			if other != want && strings.Contains(body, other) {
				t.Fatalf("%s answered with %s's status: %s", path, other, body)
			}
		}
	}
	// The panel's own files are served under each prefix too, with the same security headers.
	for _, path := range []string{"/", "/s/a/", "/s/b/", "/s/a/app.js", "/app.js"} {
		code, body, resp := c.raw("GET", path, "", false)
		if code != 200 || len(body) < 100 || resp.Header.Get("Content-Security-Policy") == "" {
			t.Fatalf("GET %s: %d (%d bytes), CSP %q", path, code, len(body), resp.Header.Get("Content-Security-Policy"))
		}
	}
	// Redirects stay under the prefix: the missing slash, an untidy path, and the desktop entry.
	for path, want := range map[string]string{"/s/a": "/s/a/", "/s/a//api/status": "/s/a/api/status", "/s/b/index.html": "./", "/s/a/desktop/enter": "/s/a/", "/desktop/enter": "/"} {
		code, _, resp := c.raw("GET", path, "", false)
		if code < 300 || code > 399 || resp.Header.Get("Location") != want {
			t.Fatalf("GET %s: want a redirect to %s, got %d to %q", path, want, code, resp.Header.Get("Location"))
		}
	}
	for _, path := range []string{"/s/nope/", "/s/nope/api/status", "/s/", "/s/A/api/status"} {
		if code, _, _ := c.raw("GET", path, "", false); code != 404 {
			t.Fatalf("GET %s: no such server must be 404, got %d", path, code)
		}
	}
	// An action goes to the server it was sent to and into that server's own activity log.
	_, me := c.do("GET", "/s/a/api/me", nil, false)
	c.csrf = me["csrf"].(string)
	if code, out := c.do("POST", "/s/a/api/action/announce", map[string]string{"message": "hello A"}, true); code != 200 {
		t.Fatalf("announce on A: %d %v", code, out)
	}
	for n, st := range f.stores {
		a, _ := st.RecentAudit(50)
		if got := len(a) > 0 && a[0].Action == "announce"; got != (n == "a") {
			t.Fatalf("the announce on A must be in A's activity log only; server %q has %v", n, a)
		}
	}
}

func TestHubKeepsEachServersDataApart(t *testing.T) {
	f := hubSetup(t)
	files := map[string]bool{}
	for n, st := range f.stores {
		monitor.SampleOnce(context.Background(), f.games[n].game, st, nil) // what the monitor does every minute
		var seq int
		var name, file string
		if err := st.DB.QueryRow(`PRAGMA database_list`).Scan(&seq, &name, &file); err != nil {
			t.Fatal(err)
		}
		files[file] = true
	}
	if len(files) != 3 {
		t.Fatalf("three servers need three database files, got %v", files)
	}
	if _, err := os.Stat(filepath.Join(f.data, "servers", "a", "warden.db")); err != nil {
		t.Fatalf("an extra server's database lives under servers/<name>: %v", err)
	}
	for path, want := range map[string]string{"/api/roster": "Moss", "/s/a/api/roster": "Ash", "/s/b/api/roster": "Birch"} {
		code, body, _ := f.local.raw("GET", path, "", false)
		if code != 200 || !strings.Contains(body, want) {
			t.Fatalf("%s must list %s: %d %s", path, want, code, body)
		}
		for _, other := range []string{"Moss", "Ash", "Birch"} {
			if other != want && strings.Contains(body, other) {
				t.Fatalf("%s lists %s, a player of another server: %s", path, other, body)
			}
		}
	}
}

func TestHubOneSignInForEveryServer(t *testing.T) {
	f := hubSetup(t)
	c := f.admin
	// Not signed in: every server refuses, in the same words.
	_, wantBody, _ := c.raw("GET", "/api/status", "", false)
	for _, p := range []string{"", "/s/a", "/s/b"} {
		for _, path := range []string{"/api/status", "/api/roster", "/api/servers", "/api/audit"} {
			code, body, _ := c.raw("GET", p+path, "", false)
			if code != 401 || body != wantBody {
				t.Fatalf("GET %s%s without sign-in: want 401 %q, got %d %q", p, path, wantBody, code, body)
			}
		}
		if code, _ := c.do("POST", p+"/api/action/announce", map[string]string{"message": "x"}, false); code != 401 {
			t.Fatalf("POST %s/api/action/announce without sign-in: %d", p, code)
		}
		if code, _, _ := c.raw("POST", p+"/api/servers", `{"name":"x","serverDir":"/x"}`, false); code != 401 {
			t.Fatalf("POST %s/api/servers without sign-in: %d", p, code)
		}
		if code, _, _ := c.raw("DELETE", p+"/api/servers/a", "", false); code != 401 {
			t.Fatalf("DELETE %s/api/servers/a without sign-in: %d", p, code)
		}
	}
	// One sign-in, at an extra server's address, with an account that exists only in the main database.
	code, out := c.do("POST", "/s/b/api/login", map[string]string{"name": "moss", "password": "correct horse battery"}, false)
	if code != 200 || out["csrf"] == nil {
		t.Fatalf("sign in under a prefix: %d %v", code, out)
	}
	c.csrf = out["csrf"].(string)
	for path, want := range map[string]string{"/api/status": "Main world", "/s/a/api/status": "World A", "/s/b/api/status": "World B"} {
		code, body, _ := c.raw("GET", path, "", false)
		if code != 200 || !strings.Contains(body, want) {
			t.Fatalf("signed in once, %s must work: %d %s", path, code, body)
		}
		_, me := c.do("GET", strings.TrimSuffix(path, "status")+"me", nil, false)
		if u, _ := me["user"].(map[string]any); u == nil || u["name"] != "moss" || me["csrf"] != c.csrf {
			t.Fatalf("%s: the same session everywhere, got %v", path, me)
		}
	}
	// Changes still need the panel's token on every server.
	for _, p := range []string{"", "/s/a"} {
		if code, _ := c.do("POST", p+"/api/action/announce", map[string]string{"message": "x"}, false); code != 403 {
			t.Fatalf("POST %s/api/action/announce without the token: %d", p, code)
		}
		if code, _ := c.do("POST", p+"/api/action/announce", map[string]string{"message": "x"}, true); code != 200 {
			t.Fatalf("POST %s/api/action/announce with the token: %d", p, code)
		}
	}
	// Signing out anywhere signs out everywhere.
	if code, _ := c.do("POST", "/s/a/api/logout", map[string]string{}, true); code != 200 {
		t.Fatalf("sign out: %d", code)
	}
	for _, path := range []string{"/api/status", "/s/a/api/status", "/s/b/api/status"} {
		if code, _, _ := c.raw("GET", path, "", false); code != 401 {
			t.Fatalf("after signing out, %s: %d", path, code)
		}
	}
	// The local port is for this machine only under a prefix too.
	req, _ := http.NewRequest("GET", f.local.base+"/s/a/api/status", nil)
	req.Header.Set("X-Forwarded-For", "100.64.0.1")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != 403 {
		t.Fatalf("a forwarded request to the local port under a prefix: %d", resp.StatusCode)
	}
}

func TestHubListsServersAndABrokenOneDoesNotStopTheOthers(t *testing.T) {
	f := hubSetup(t)
	// Two entries that can't start: one whose folder is gone, one that panics while starting.
	gone := newFakeServer(t, "Gone", "Nobody")
	boom := newFakeServer(t, "Boom", "Nobody")
	for _, e := range []servers.Entry{{Name: "gone", ServerDir: gone.dir}, {Name: "boom", ServerDir: boom.dir}} {
		if _, err := servers.Add(f.data, f.hub.MainServerDir, e); err != nil {
			t.Fatal(err)
		}
	}
	os.RemoveAll(gone.dir)
	list, _ := servers.Load(f.data)
	for _, e := range list[2:] {
		if f.hub.Start(e) == nil {
			t.Fatalf("server %s can't have started", e.Name)
		}
	}
	for _, path := range []string{"/api/servers", "/s/a/api/servers", "/s/b/api/servers"} {
		got := f.local.serverList(path)
		if len(got) != 5 {
			t.Fatalf("%s: want 5 servers, got %+v", path, got)
		}
		self := strings.TrimSuffix(strings.TrimPrefix(strings.TrimSuffix(path, "api/servers"), "/s/"), "/")
		for i, want := range []ServerInfo{
			{Name: "", ServerName: "Main world", Path: "/", Online: true, Players: 1},
			{Name: "a", ServerName: "World A", Path: "/s/a/", Online: true, Players: 1},
			{Name: "b", ServerName: "World B", Path: "/s/b/", Online: true, Players: 1},
		} {
			g := got[i]
			if g.Name != want.Name || g.ServerName != want.ServerName || g.Path != want.Path || !g.Online || g.Players != 1 || g.Error != "" || g.Self != (g.Name == self) {
				t.Fatalf("%s entry %d: want %+v, got %+v", path, i, want, g)
			}
		}
		if g := got[3]; g.Name != "gone" || g.Online || !strings.HasPrefix(g.Error, "not running: ") || !strings.Contains(g.Error, "no folder") {
			t.Fatalf("the server whose folder is gone: %+v", g)
		}
		if g := got[4]; g.Name != "boom" || g.Online || !strings.Contains(g.Error, "failed while starting") {
			t.Fatalf("the server that panicked while starting: %+v", g)
		}
	}
	// Its address says why, and the others are untouched.
	if code, body, _ := f.local.raw("GET", "/s/gone/api/status", "", false); code != 503 || !strings.Contains(body, "not running in Warden") {
		t.Fatalf("a server that isn't running: %d %s", code, body)
	}
	if code, body, _ := f.local.raw("GET", "/s/gone/", "", false); code != 503 || !strings.Contains(body, "not running in Warden") {
		t.Fatalf("a server that isn't running, its page: %d %s", code, body)
	}
	if code, body, _ := f.local.raw("GET", "/s/a/api/status", "", false); code != 200 || !strings.Contains(body, "World A") {
		t.Fatalf("server A carries on: %d %s", code, body)
	}
	// Folders are for owners: a moderator sees the list without them.
	signIn(t, &client{t: t, base: f.admin.base + "/s/a", http: f.admin.http}, "mod")
	if got := f.admin.serverList("/api/servers"); got[1].ServerDir != "" || got[1].ServerName != "World A" {
		t.Fatalf("a moderator's list: %+v", got)
	}
	if got := f.local.serverList("/api/servers"); got[1].ServerDir != f.games["a"].dir {
		t.Fatalf("the owner's list has the folders: %+v", got)
	}
}

func TestHubAddAndRemoveAServer(t *testing.T) {
	f := hubSetup(t)
	c := f.local
	_, me := c.do("GET", "/api/me", nil, false)
	c.csrf = me["csrf"].(string)
	post := func(name, dir string) (int, map[string]any) {
		return c.do("POST", "/api/servers", map[string]string{"name": name, "serverDir": dir}, true)
	}
	cGame := newFakeServer(t, "World C", "Cedar")
	samePort := t.TempDir()
	p := config.SettingsPath(samePort)
	os.MkdirAll(filepath.Dir(p), 0o755)
	os.WriteFile(p, []byte(fmt.Sprintf("OptionSettings=(RESTAPIEnabled=True,RESTAPIPort=%d,AdminPassword=\"pw\")", f.games["a"].port)), 0o644)
	for what, tc := range map[string]struct{ name, dir, want string }{
		"a name already used":        {"a", cGame.dir, "already has a server named a"},
		"a bad name":                 {"Bad Name", cGame.dir, "lowercase"},
		"another server's REST port": {"c", samePort, "the same as the server named a"},
		"a folder that isn't a game": {"c", t.TempDir(), "doesn't look like a Palworld server"},
		"the first server's folder":  {"c", f.games[""].dir, "already in Warden"},
	} {
		code, out := post(tc.name, tc.dir)
		if code != 400 || !strings.Contains(fmt.Sprint(out["error"]), tc.want) {
			t.Fatalf("%s: want 400 mentioning %q, got %d %v", what, tc.want, code, out)
		}
	}
	built := f.bldN
	if code, _ := c.do("POST", "/api/servers", map[string]string{"name": "c", "serverDir": cGame.dir}, false); code != 403 {
		t.Fatalf("adding without the panel's token: %d", code)
	}
	code, out := post("c", cGame.dir)
	if code != 200 || out["path"] != "/s/c/" || out["running"] != true || out["restarting"] != false || f.bldN != built+1 {
		t.Fatalf("adding a good server starts it at once, without a restart: %d %v", code, out)
	}
	if code, body, _ := c.raw("GET", "/s/c/api/status", "", false); code != 200 || !strings.Contains(body, "World C") {
		t.Fatalf("the new server's panel: %d %s", code, body)
	}
	if list, _ := servers.Load(f.data); len(list) != 3 || list[2].Name != "c" {
		t.Fatalf("the list on disk: %v", list)
	}
	// Removing: owners only, with the panel's token; the data folder stays.
	if code, _, _ := c.raw("DELETE", "/api/servers/c", "", false); code != 403 {
		t.Fatalf("removing without the panel's token: %d", code)
	}
	if code, body, _ := c.raw("DELETE", "/api/servers/nope", "", true); code != 400 || !strings.Contains(body, "no server named nope") {
		t.Fatalf("removing a server that isn't there: %d %s", code, body)
	}
	code, body, _ := c.raw("DELETE", "/s/a/api/servers/c", "", true)
	if code != 403 {
		t.Fatalf("server A's panel has its own token on the local port; the main panel's must not pass: %d %s", code, body)
	}
	code, body, _ = c.raw("DELETE", "/api/servers/c", "", true)
	if code != 200 || !strings.Contains(body, "data folder is kept") || !strings.Contains(body, `"restarting":true`) {
		t.Fatalf("removing: %d %s", code, body)
	}
	if _, err := os.Stat(filepath.Join(f.data, "servers", "c", "warden.db")); err != nil {
		t.Fatalf("the removed server's data must still be there: %v", err)
	}
	if code, _, _ := c.raw("GET", "/s/c/api/status", "", false); code != 404 {
		t.Fatalf("a removed server's address: %d", code)
	}
	if list, _ := servers.Load(f.data); len(list) != 2 {
		t.Fatalf("the list on disk after removing: %v", list)
	}
	// Both actions are in the main server's activity log, and nowhere else.
	a, _ := f.stores[""].RecentAudit(50)
	var acts []string
	for _, e := range a {
		acts = append(acts, fmt.Sprintf("%s %s %v", e.Action, e.Target, e.OK))
	}
	all := strings.Join(acts, "; ")
	if !strings.Contains(all, "add a server c true") || !strings.Contains(all, "remove a server c true") || !strings.Contains(all, "add a server Bad Name false") {
		t.Fatalf("the main activity log: %s", all)
	}
	if a, _ := f.stores["a"].RecentAudit(50); len(a) != 0 {
		t.Fatalf("server A's activity log must not have them: %v", a)
	}
	// Admins (not owners) can't add or remove: the same rule as Warden's settings.
	f.hub.Main.Auth.AddUser("adm", "correct horse battery", auth.Admin)
	signIn(t, f.admin, "adm")
	if code, _ := f.admin.do("POST", "/api/servers", map[string]string{"name": "d", "serverDir": cGame.dir}, true); code != 403 {
		t.Fatalf("an admin adding a server: %d", code)
	}
	if code, _, _ := f.admin.raw("DELETE", "/s/a/api/servers/b", "", true); code != 403 {
		t.Fatalf("an admin removing a server: %d", code)
	}
	if code, _ := f.admin.do("GET", "/api/settings", nil, false); code != 403 && code != 404 {
		t.Fatalf("(the rule it copies) an admin reading Warden's settings: %d", code)
	}
}

// A machine with one server: the hub hands everything to the panel as it always was.
func TestHubWithOneServerChangesNothing(t *testing.T) {
	st, _ := store.Open(t.TempDir())
	au, _ := auth.New(st.DB)
	g := newFakeServer(t, "Only", "Moss")
	s := &Server{Game: g.game, Store: st, Auth: au, Version: "test"}
	plain := httptest.NewServer(localOnly(s.Handler()))
	defer plain.Close()
	s2 := &Server{Game: g.game, Store: st, Auth: au, Version: "test"}
	hubbed := httptest.NewServer(localOnly((&Hub{Main: s2, MainData: t.TempDir(), MainServerDir: g.dir}).Handler()))
	defer hubbed.Close()
	for _, path := range []string{"/", "/app.js", "/app.css", "/index.html", "/api/status", "/api/roster", "/api/instances", "/nope", "/api/nope", "/s", "/s/x/"} {
		a, err1 := http.Get(plain.URL + path)
		b, err2 := http.Get(hubbed.URL + path)
		if err1 != nil || err2 != nil {
			t.Fatal(err1, err2)
		}
		ab, _ := io.ReadAll(a.Body)
		bb, _ := io.ReadAll(b.Body)
		a.Body.Close()
		b.Body.Close()
		same := string(ab) == string(bb) || path == "/api/status" // status carries the time it was checked
		if a.StatusCode != b.StatusCode || !same || a.Header.Get("Content-Type") != b.Header.Get("Content-Type") {
			t.Fatalf("GET %s differs behind the hub: %d vs %d", path, a.StatusCode, b.StatusCode)
		}
	}
	if got := (&client{t: t, base: hubbed.URL, http: http.DefaultClient}).serverList("/api/servers"); len(got) != 1 || got[0].Path != "/" || got[0].ServerName != "Only" || !got[0].Self {
		t.Fatalf("one server: %+v", got)
	}
}

// The status page port: each server's page under its own prefix, only where the owner turned it on.
func TestHubStatusPages(t *testing.T) {
	f := hubSetup(t)
	b := f.hub.unit("b")
	b.srv.Public = &Public{ShowNames: true}
	f.hub.Serve(servers.Entry{Name: "b", ServerDir: b.serverDir}, b.srv)
	ts := httptest.NewServer(f.hub.PublicHandler())
	defer ts.Close()
	c := &client{t: t, base: ts.URL, http: f.admin.http}
	if code, body, _ := c.raw("GET", "/s/b/", "", false); code != 200 || !strings.Contains(body, "World B") || !strings.Contains(body, "Birch") || strings.Contains(body, "Moss") {
		t.Fatalf("server B's status page: %d %s", code, body)
	}
	if code, body, _ := c.raw("GET", "/s/b/status.json", "", false); code != 200 || !strings.Contains(body, "World B") {
		t.Fatalf("server B's status JSON: %d %s", code, body)
	}
	if code, _, resp := c.raw("GET", "/s/b", "", false); code != 307 || resp.Header.Get("Location") != "/s/b/" {
		t.Fatalf("the missing slash: %d %s", code, resp.Header.Get("Location"))
	}
	for _, path := range []string{"/", "/status.json", "/s/a/", "/s/b/api/status", "/s/nope/"} {
		if code, _, _ := c.raw("GET", path, "", false); code != 404 {
			t.Fatalf("GET %s on the status port: a page that is off, or the panel, must be 404; got %d", path, code)
		}
	}
}

// The panel's files must work from any folder (/ or /s/<name>/): nothing in them may ask for a
// path from the root, which would always be the first server's.
func TestPanelFilesUseRelativePaths(t *testing.T) {
	js, _ := staticFiles.ReadFile("static/app.js")
	page, _ := staticFiles.ReadFile("static/index.html")
	css, _ := staticFiles.ReadFile("static/app.css")
	for _, bad := range []string{"fetch(\"/", "fetch(`/", "fetch('/", "href = \"/api", "href = `/api", "src = \"/", "src = `/"} {
		if strings.Contains(string(js), bad) {
			t.Fatalf("app.js uses a path from the root (%s...): wrap it in at()", bad)
		}
	}
	if !strings.Contains(string(js), "fetch(at(path)") {
		t.Fatal("api() must send every request through at()")
	}
	for _, bad := range []string{`src="/`, `href="/`, `action="/`, `url("/`, `url(/`} {
		if strings.Contains(string(page), bad) || strings.Contains(string(css), bad) {
			t.Fatalf("index.html or app.css uses a path from the root (%s...)", bad)
		}
	}
	for _, id := range []string{`id="switcher"`, `id="srv-list"`, `id="srv-form"`, `id="srv-name"`, `id="srv-dir"`, `id="srv-msg"`} {
		if !strings.Contains(string(page), id) {
			t.Fatalf("index.html lost %s, which app.js fills", id)
		}
	}
}

// A game server another Warden on this machine is still running (set up the old way, with
// -name) is not added, and one already on the list is not started next to it.
func TestHubLeavesAServerAnotherWardenHas(t *testing.T) {
	f := hubSetup(t)
	cGame := newFakeServer(t, "World C", "Cedar")
	f.hub.Held = func(e servers.Entry) error {
		if e.ServerDir == cGame.dir {
			return fmt.Errorf("another Warden is already looking after that folder: the separate Warden named old")
		}
		return nil
	}
	c := f.local
	_, me := c.do("GET", "/api/me", nil, false)
	c.csrf = me["csrf"].(string)
	built := f.bldN
	code, out := c.do("POST", "/api/servers", map[string]string{"name": "c", "serverDir": cGame.dir}, true)
	if code != 400 || !strings.Contains(fmt.Sprint(out["error"]), "the separate Warden named old") {
		t.Fatalf("adding it must be refused with the reason: %d %v", code, out)
	}
	if list, _ := servers.Load(f.data); len(list) != 2 || f.bldN != built {
		t.Fatalf("a refused server is neither listed nor built: %v", list)
	}
	// Already on the list (added before the old Warden was started again): listed, not running.
	e := servers.Entry{Name: "c", ServerDir: cGame.dir}
	if err := f.hub.Start(e); err == nil || f.bldN != built {
		t.Fatalf("it must not be started: %v", err)
	}
	list := c.serverList("/api/servers")
	if len(list) != 4 || !strings.Contains(list[3].Error, "not running: another Warden is already looking after that folder") {
		t.Fatalf("the list says why: %+v", list)
	}
	if !list[1].Online || !list[2].Online {
		t.Fatalf("the others carry on: %+v", list)
	}
}

func bearerRaw(c *client, method, path, tok string) (int, string, error) {
	req, _ := http.NewRequest(method, c.base+path, nil)
	req.Header.Set("Authorization", "Bearer "+tok)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		c.t.Fatal(err)
	}
	defer resp.Body.Close()
	b, _ := io.ReadAll(resp.Body)
	return resp.StatusCode, string(b), nil
}
