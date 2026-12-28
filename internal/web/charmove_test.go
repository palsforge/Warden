package web

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/palsforge/warden/internal/auth"
	pt "github.com/palsforge/warden/internal/palsave/palsavetest"
)

func waitMove(t *testing.T, c *client, id, want string) map[string]any {
	t.Helper()
	for i := 0; i < 200; i++ {
		_, rec := c.do("GET", "/api/players/move/action?id="+id, nil, false)
		if s, _ := rec["state"].(string); s == want {
			return rec
		} else if s == "failed" {
			t.Fatalf("move failed: %v", rec)
		}
		time.Sleep(50 * time.Millisecond)
	}
	t.Fatalf("move %s never reached %s", id, want)
	return nil
}

func TestMoveCharacter(t *testing.T) {
	c, au, st, wdir, players := dangerSetup(t)
	alice, bob := players[0], players[1]
	from, to := alice.UID.String(), pt.G(99, true).String()
	file := func(uid string) string { return filepath.Join(wdir, "Players", uid+".sav") }

	signIn(t, c, "moderator1")
	if code, _ := c.do("GET", "/api/players/move?from="+from+"&to="+to, nil, false); code != 403 {
		t.Fatalf("moderator preview: %d", code)
	}
	signIn(t, c, "admin1")
	code, out := c.do("GET", "/api/players/move?from="+from+"&to="+to, nil, false)
	p, _ := out["preview"].(map[string]any)
	if code != 200 || p == nil || p["confirm"] != "Alice" || p["swap"] != false {
		t.Fatalf("preview: %d %v", code, out)
	}
	body := map[string]any{"fromUid": from, "toUid": to, "confirm": "Alice"}
	if code, _ := c.do("POST", "/api/players/move", body, false); code != 403 {
		t.Fatalf("without CSRF: %d", code)
	}
	if code, _ := c.do("POST", "/api/players/move", map[string]any{"fromUid": from, "toUid": to, "confirm": "Bob"}, true); code != 409 {
		t.Fatalf("wrong name: %d", code)
	}
	key, _ := au.NewKey("site", auth.Admin, "owner1")
	if code, _ := c.bearer("GET", "/api/players/move?from="+from+"&to="+to, key, ""); code != 403 {
		t.Fatalf("API key: %d", code)
	}
	// Trading places with a real character is the owner's.
	swap := map[string]any{"fromUid": from, "toUid": bob.UID.String(), "confirm": "Alice"}
	if code, _ := c.do("POST", "/api/players/move", swap, true); code != 403 {
		t.Fatalf("admin swap: %d", code)
	}
	if _, err := os.Stat(file(from)); err != nil {
		t.Fatal("a refused request changed the files")
	}

	code, out = c.do("POST", "/api/players/move", body, true)
	if code != 202 {
		t.Fatalf("move: %d %v", code, out)
	}
	rec := waitMove(t, c, out["id"].(string), "done")
	if _, err := os.Stat(file(to)); err != nil {
		t.Fatal("the new login has no player file")
	}
	if _, err := os.Stat(file(from)); !os.IsNotExist(err) {
		t.Fatal("the old file is still there")
	}
	if rec["backup"] == "" {
		t.Fatal("no backup named")
	}
	if code, out := c.do("GET", "/api/players/move?from="+from, nil, false); code != 200 || len(out["moves"].([]any)) != 1 {
		t.Fatalf("history: %d %v", code, out)
	}
	code, out = postWhenFree(c, "/api/players/move/undo", map[string]any{"id": rec["id"]})
	if code != 202 {
		t.Fatalf("undo: %d %v", code, out)
	}
	waitMove(t, c, rec["id"].(string), "undone")
	if _, err := os.Stat(file(from)); err != nil {
		t.Fatal("undo didn't bring the old file back")
	}
	if _, err := os.Stat(file(to)); !os.IsNotExist(err) {
		t.Fatal("undo left the new login's file")
	}

	signIn(t, c, "owner1")
	code, out = postWhenFree(c, "/api/players/move", swap)
	if code != 202 {
		t.Fatalf("owner swap: %d %v", code, out)
	}
	waitMove(t, c, out["id"].(string), "done")
	log, _ := st.RecentAudit(20)
	seen := map[string]bool{}
	for _, e := range log {
		if e.OK {
			seen[e.Action] = true
		}
	}
	for _, a := range []string{"move character", "undo move character"} {
		if !seen[a] {
			t.Fatalf("audit lacks %q: %+v", a, log)
		}
	}
}
