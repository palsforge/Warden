package web

import (
	"context"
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
	"github.com/palsforge/warden/internal/host"
	"github.com/palsforge/warden/internal/nightly"
	"github.com/palsforge/warden/internal/palsave"
	pt "github.com/palsforge/warden/internal/palsave/palsavetest"
	"github.com/palsforge/warden/internal/store"
)

type stoppedGame struct{}

func (stoppedGame) Announce(context.Context, string) error      { return nil }
func (stoppedGame) Save(context.Context) error                  { return nil }
func (stoppedGame) Shutdown(context.Context, int, string) error { return nil }
func (stoppedGame) Alive(context.Context) bool                  { return false }

// A server with control and a synthetic world; the game server itself is stopped (no process),
// so the actions run without starting anything.
func dangerSetup(t *testing.T) (*client, *auth.Auth, *store.Store, string, []pt.Player) {
	serverDir, dataDir := t.TempDir(), t.TempDir()
	world := "0123456789ABCDEF0123456789ABCDEF"
	cfgDir := filepath.Dir(config.SettingsPath(serverDir))
	os.MkdirAll(cfgDir, 0o755)
	os.WriteFile(filepath.Join(cfgDir, "GameUserSettings.ini"), []byte("[/Script/Pal.PalGameLocalSettings]\nDedicatedServerName="+world+"\n"), 0o644)
	wdir := filepath.Join(serverDir, "Pal", "Saved", "SaveGames", "0", world)
	os.MkdirAll(filepath.Join(wdir, "Players"), 0o755)
	w, players := pt.Sample()
	os.WriteFile(filepath.Join(wdir, "Level.sav"), palsave.Pack(w.Level()), 0o644)
	for _, p := range players {
		os.WriteFile(filepath.Join(wdir, "Players", p.UID.String()+".sav"), palsave.Pack(p.PlayerFile()), 0o644)
	}
	cfg := config.Warden{ServerDir: serverDir, Control: config.Control{Mode: "supervise", Exe: "no-such-server"}, Backups: config.Backups{Tag: "test", Image: "off"}}
	st, err := store.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	au, _ := auth.New(st.DB)
	h := host.New(cfg, dataDir)
	run := &nightly.Runner{Cfg: cfg, Game: stoppedGame{}, Host: h, Backups: &nightly.Backups{Cfg: cfg, DataDir: dataDir}, Store: st}
	s := &Server{Game: (&fakeGame{}).start(t), Store: st, Auth: au, Version: "test", Control: &Control{Cfg: cfg, Host: h, Runner: run}}
	ts := httptest.NewServer(s.Handler())
	t.Cleanup(ts.Close)
	jar, _ := cookiejar.New(nil)
	for _, role := range []string{auth.Owner, auth.Admin, auth.Moderator} {
		au.AddUser(role+"1", "correct horse battery", role)
	}
	return &client{t: t, base: ts.URL, http: &http.Client{Jar: jar}}, au, st, wdir, players
}

func waitAction(t *testing.T, c *client, id string, want string) map[string]any {
	t.Helper()
	for i := 0; i < 200; i++ {
		_, rec := c.do("GET", "/api/players/danger/action?id="+id, nil, false)
		if s, _ := rec["state"].(string); s == want {
			return rec
		} else if s == "failed" {
			t.Fatalf("action failed: %v", rec)
		}
		time.Sleep(50 * time.Millisecond)
	}
	t.Fatalf("action %s never reached %s", id, want)
	return nil
}

func TestDangerZone(t *testing.T) {
	c, au, st, wdir, players := dangerSetup(t)
	alice := players[0]
	uid := alice.UID.String()
	pfile := filepath.Join(wdir, "Players", uid+".sav")

	signIn(t, c, "moderator1")
	if code, _ := c.do("GET", "/api/players/danger?uid="+uid, nil, false); code != 403 {
		t.Fatalf("moderator preview: %d", code)
	}
	if code, _ := c.do("POST", "/api/players/danger", map[string]any{"kind": "reset", "playerUid": uid, "confirm": "Alice"}, true); code != 403 {
		t.Fatalf("moderator reset: %d", code)
	}

	signIn(t, c, "admin1")
	code, out := c.do("GET", "/api/players/danger?uid="+uid, nil, false)
	p, _ := out["preview"].(map[string]any)
	if code != 200 || p["name"] != "Alice" || p["wipeAvailable"] != true {
		t.Fatalf("preview: %d %v", code, out)
	}
	if code, _ := c.do("POST", "/api/players/danger", map[string]any{"kind": "reset", "playerUid": uid, "confirm": "Alice"}, false); code != 403 {
		t.Fatalf("without CSRF: %d", code)
	}
	if code, _ := c.do("POST", "/api/players/danger", map[string]any{"kind": "reset", "playerUid": uid, "confirm": "Bob"}, true); code != 409 {
		t.Fatalf("wrong name: %d", code)
	}
	// An admin API key can't reach it, whatever its role.
	key, _ := au.NewKey("site", auth.Admin, "owner1")
	if code, _ := c.bearer("GET", "/api/players/danger?uid="+uid, key, ""); code != 403 {
		t.Fatalf("API key: %d", code)
	}
	if _, err := os.Stat(pfile); err != nil {
		t.Fatal("a refused request removed the file")
	}

	code, out = c.do("POST", "/api/players/danger", map[string]any{"kind": "reset", "playerUid": uid, "confirm": "alice"}, true)
	if code != 202 {
		t.Fatalf("reset: %d %v", code, out)
	}
	rec := waitAction(t, c, out["id"].(string), "done")
	if _, err := os.Stat(pfile); !os.IsNotExist(err) {
		t.Fatal("the player file is still there")
	}
	if rec["backup"] == "" {
		t.Fatal("no backup named")
	}
	// The page still lists the action (for its undo) with the character gone.
	if code, out := c.do("GET", "/api/players/danger?uid="+uid, nil, false); code != 200 || out["preview"] != nil || len(out["actions"].([]any)) != 1 {
		t.Fatalf("after reset: %d %v", code, out)
	}
	code, out = postWhenFree(c, "/api/players/danger/undo", map[string]any{"id": rec["id"]})
	if code != 202 {
		t.Fatalf("undo: %d %v", code, out)
	}
	waitAction(t, c, rec["id"].(string), "undone")
	if _, err := os.Stat(pfile); err != nil {
		t.Fatal("undo didn't bring the file back")
	}

	// Full wipe of Bob (shared guild), then the audit log.
	bob := players[1]
	code, out = c.do("POST", "/api/players/danger", map[string]any{"kind": "wipe", "playerUid": bob.UID.String(), "confirm": "Bob"}, true)
	if code != 202 {
		t.Fatalf("wipe: %d %v", code, out)
	}
	rec = waitAction(t, c, out["id"].(string), "done")
	if r, _ := rec["report"].(map[string]any); r["left_guild"] != true {
		t.Fatalf("report: %v", rec["report"])
	}
	log, _ := st.RecentAudit(20)
	seen := map[string]bool{}
	for _, e := range log {
		if e.OK {
			seen[e.Action] = true
		}
	}
	for _, a := range []string{"reset character", "undo reset character", "full wipe"} {
		if !seen[a] {
			t.Fatalf("audit lacks %q: %+v", a, log)
		}
	}
}

// postWhenFree posts, retrying for a moment while the server is still claimed: an action's record
// says "done" a moment before the action lets go of the server.
func postWhenFree(c *client, path string, body map[string]any) (int, map[string]any) {
	for i := 0; ; i++ {
		code, out := c.do("POST", path, body, true)
		if e, _ := out["error"].(string); code != 409 || !strings.HasPrefix(e, "busy") || i == 40 {
			return code, out
		}
		time.Sleep(50 * time.Millisecond)
	}
}
