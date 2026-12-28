package charmove

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/palsforge/warden/internal/backup"
	"github.com/palsforge/warden/internal/palsave"
	pt "github.com/palsforge/warden/internal/palsave/palsavetest"
)

const worldID = "0123456789ABCDEF0123456789ABCDEF"

type fake struct {
	running bool
	stuck   bool
	log     []string
}

func (f *fake) Announce(context.Context, string) error { f.log = append(f.log, "announce"); return nil }
func (f *fake) Save(context.Context) error             { f.log = append(f.log, "save"); return nil }
func (f *fake) Shutdown(context.Context, int, string) error {
	f.log = append(f.log, "shutdown")
	if !f.stuck {
		f.running = false
	}
	return nil
}
func (f *fake) PlanStop(context.Context) error                  { f.log = append(f.log, "planstop"); return nil }
func (f *fake) WaitStopped(context.Context, time.Duration) bool { return !f.running }
func (f *fake) ForceStop(context.Context) error                 { f.log = append(f.log, "forcestop"); return nil }
func (f *fake) Start(context.Context) error {
	f.log = append(f.log, "start")
	f.running = true
	return nil
}
func (f *fake) Running() bool { return f.running }

type rig struct {
	e        *Engine
	f        *fake
	dir      string
	world    string
	players  []pt.Player
	w        pt.World
	backupOK bool
	done     []Record
}

func (r *rig) pfile(uid palsave.Guid, suffix string) string {
	return filepath.Join(r.world, "Players", uid.String()+suffix+".sav")
}

func (r *rig) levelNames(t *testing.T) *palsave.World {
	t.Helper()
	b, err := os.ReadFile(filepath.Join(r.world, "Level.sav"))
	if err != nil {
		t.Fatal(err)
	}
	g, _, err := palsave.Unpack(b)
	if err != nil {
		t.Fatal(err)
	}
	w, err := palsave.OpenWorld(g)
	if err != nil {
		t.Fatal(err)
	}
	return w
}

func newRig(t *testing.T) *rig {
	dir := t.TempDir()
	r := &rig{dir: dir, f: &fake{running: true}, backupOK: true}
	r.w, r.players = pt.Sample()
	cfg := filepath.Join(dir, "Pal", "Saved", "Config", "LinuxServer")
	os.MkdirAll(cfg, 0o755)
	os.WriteFile(filepath.Join(cfg, "GameUserSettings.ini"), []byte("[/Script/Pal.PalGameLocalSettings]\nDedicatedServerName="+worldID+"\n"), 0o644)
	r.world = filepath.Join(dir, "Pal", "Saved", "SaveGames", "0", worldID)
	os.MkdirAll(filepath.Join(r.world, "Players"), 0o755)
	os.WriteFile(filepath.Join(r.world, "Level.sav"), palsave.Pack(r.w.Level()), 0o644)
	for _, p := range r.players {
		os.WriteFile(r.pfile(p.UID, ""), palsave.Pack(p.PlayerFile()), 0o644)
		os.WriteFile(r.pfile(p.UID, "_dps"), []byte("dimensional pal storage of "+p.Name), 0o644)
	}
	bdir := filepath.Join(t.TempDir(), "backups")
	n := 0
	r.e = &Engine{
		ServerDir: dir, SettingsPath: filepath.Join(cfg, "PalWorldSettings.ini"), DataDir: t.TempDir(),
		Game: r.f, Host: r.f, Settle: -1,
		Backup: func(ctx context.Context) (string, string, error) {
			r.f.log = append(r.f.log, "backup")
			if !r.backupOK {
				return "", "", errors.New("disk full")
			}
			n++
			a, err := backup.Make(bdir, "test-data-2026112"+string(rune('0'+n))+"-120000.zip", dir, []string{"Pal/Saved"}, nil)
			if err != nil {
				return "", "", err
			}
			return a.Name, a.Path, backup.Verify(*a)
		},
		OnDone: func(rec Record) { r.done = append(r.done, rec) },
	}
	return r
}

func exists(p string) bool { _, err := os.Stat(p); return err == nil }

func snapshot(t *testing.T, dir string) map[string]string {
	t.Helper()
	out := map[string]string{}
	filepath.Walk(dir, func(p string, i os.FileInfo, err error) error {
		if err == nil && !i.IsDir() {
			b, _ := os.ReadFile(p)
			rel, _ := filepath.Rel(dir, p)
			out[rel] = string(b)
		}
		return nil
	})
	return out
}

func same(t *testing.T, a, b map[string]string) {
	t.Helper()
	if len(a) != len(b) {
		t.Fatalf("file count %d != %d", len(a), len(b))
	}
	for k, v := range a {
		if bv, ok := b[k]; !ok || bv != v {
			t.Fatalf("%s differs", k)
		}
	}
}

func newUID() palsave.Guid { return pt.G(99, true) }

func TestMoveToANewLogin(t *testing.T) {
	r := newRig(t)
	alice := r.players[0]
	to := newUID()
	before := snapshot(t, r.world)
	rec, err := r.e.Run(context.Background(), Request{FromUID: alice.UID.String(), ToUID: to.String(), Confirm: alice.Name, By: "owner"})
	if err != nil {
		t.Fatal(err)
	}
	if !rec.OK || rec.State != "done" || rec.Swap || rec.Backup == "" {
		t.Fatalf("record %+v", rec)
	}
	w := r.levelNames(t)
	if got := w.PlayerName(to); got != alice.Name {
		t.Fatalf("new login's character is %q, want %q", got, alice.Name)
	}
	if got := w.PlayerName(alice.UID); got != "" {
		t.Fatalf("old login still has %q", got)
	}
	// her own file now names the new login; the old file names are gone; the sidecar moved
	pb, err := os.ReadFile(r.pfile(to, ""))
	if err != nil {
		t.Fatal(err)
	}
	refs, err := palsave.ReadPlayerFile(pb)
	if err != nil || refs.UID != to {
		t.Fatalf("player file: %v %v", refs.UID, err)
	}
	if exists(r.pfile(alice.UID, "")) || exists(r.pfile(alice.UID, "_dps")) {
		t.Fatal("old files remain")
	}
	if b, _ := os.ReadFile(r.pfile(to, "_dps")); !strings.Contains(string(b), "Alice") {
		t.Fatalf("sidecar %q", b)
	}
	// others untouched
	bob := r.players[1]
	if got := w.PlayerName(bob.UID); got != bob.Name {
		t.Fatalf("Bob is %q", got)
	}
	// the server was stopped around it and started again
	order(t, r.f.log, "planstop", "announce", "shutdown", "backup", "start")
	if len(r.done) != 1 {
		t.Fatalf("audit hook ran %d times", len(r.done))
	}
	// undo puts it all back, and removes what the move created
	urec, err := r.e.Undo(context.Background(), rec.ID, "owner")
	if err != nil || !urec.OK || urec.State != "undone" {
		t.Fatalf("undo: %v %+v", err, urec)
	}
	same(t, before, snapshot(t, r.world))
	_ = before
}

func TestMoveTradesWithARealCharacter(t *testing.T) {
	r := newRig(t)
	alice, bob := r.players[0], r.players[1]
	rec, err := r.e.Run(context.Background(), Request{FromUID: alice.UID.String(), ToUID: bob.UID.String(), Confirm: alice.Name, By: "owner"})
	if err != nil {
		t.Fatal(err)
	}
	if !rec.OK || !rec.Swap || rec.ToName != bob.Name {
		t.Fatalf("record %+v", rec)
	}
	w := r.levelNames(t)
	if w.PlayerName(bob.UID) != alice.Name || w.PlayerName(alice.UID) != bob.Name {
		t.Fatalf("names: bob's login %q, alice's login %q", w.PlayerName(bob.UID), w.PlayerName(alice.UID))
	}
	for _, c := range []struct {
		uid  palsave.Guid
		name string
	}{{bob.UID, "Alice"}, {alice.UID, "Bob"}} {
		b, _ := os.ReadFile(r.pfile(c.uid, "_dps"))
		if !strings.Contains(string(b), c.name) {
			t.Fatalf("sidecar for %s: %q", c.uid, b)
		}
	}
}

func TestPreview(t *testing.T) {
	r := newRig(t)
	alice, bob := r.players[0], r.players[1]
	p, err := r.e.Preview(alice.UID.String(), newUID().String())
	if err != nil || p.Swap || p.From.Name != alice.Name || p.Confirm != alice.Name || !p.Running {
		t.Fatalf("%+v %v", p, err)
	}
	p, err = r.e.Preview(alice.UID.String(), bob.UID.String())
	if err != nil || !p.Swap || p.To.Name != bob.Name {
		t.Fatalf("%+v %v", p, err)
	}
	if _, err := r.e.Preview(alice.UID.String(), alice.UID.String()); err == nil {
		t.Fatal("same ID accepted")
	}
	if _, err := r.e.Preview(newUID().String(), alice.UID.String()); err == nil {
		t.Fatal("an ID with no character accepted as the old one")
	}
	if _, err := r.e.Preview("nonsense", alice.UID.String()); err == nil {
		t.Fatal("nonsense ID accepted")
	}
}

func TestNothingChangesWhenItCannotBeSafe(t *testing.T) {
	alice := func(r *rig) Request {
		return Request{FromUID: r.players[0].UID.String(), ToUID: newUID().String(), Confirm: r.players[0].Name, By: "owner"}
	}
	t.Run("wrong confirmation", func(t *testing.T) {
		r := newRig(t)
		before := snapshot(t, r.world)
		req := alice(r)
		req.Confirm = "someone else"
		if _, err := r.e.Run(context.Background(), req); err == nil {
			t.Fatal("accepted")
		}
		same(t, before, snapshot(t, r.world))
		if len(r.f.log) != 0 {
			t.Fatalf("server touched: %v", r.f.log)
		}
	})
	t.Run("server won't stop", func(t *testing.T) {
		r := newRig(t)
		r.f.stuck = true
		before := snapshot(t, r.world)
		rec, err := r.e.Run(context.Background(), alice(r))
		if err != nil || rec.OK || rec.State != "failed" {
			t.Fatalf("%v %+v", err, rec)
		}
		same(t, before, snapshot(t, r.world))
	})
	t.Run("backup fails", func(t *testing.T) {
		r := newRig(t)
		r.backupOK = false
		before := snapshot(t, r.world)
		rec, err := r.e.Run(context.Background(), alice(r))
		if err != nil || rec.OK || rec.State != "failed" {
			t.Fatalf("%v %+v", err, rec)
		}
		same(t, before, snapshot(t, r.world))
		if !r.f.running {
			t.Fatal("server not started again after a failed backup")
		}
	})
	t.Run("busy server", func(t *testing.T) {
		r := newRig(t)
		r.e.Begin = func(string) (func(), error) { return nil, errors.New("busy") }
		if _, err := r.e.Run(context.Background(), alice(r)); err == nil {
			t.Fatal("ran while the server was claimed")
		}
	})
}

func TestRecordsAndUndoGuards(t *testing.T) {
	r := newRig(t)
	rec, err := r.e.Run(context.Background(), Request{FromUID: r.players[0].UID.String(), ToUID: newUID().String(), Confirm: "Alice", By: "owner"})
	if err != nil || !rec.OK {
		t.Fatal(err)
	}
	if got := r.e.Records(); len(got) != 1 || got[0].ID != rec.ID || len(got[0].Steps) == 0 {
		t.Fatalf("records %+v", got)
	}
	if _, err := r.e.Undo(context.Background(), "nope", "x"); err == nil {
		t.Fatal("undid a move that doesn't exist")
	}
	if _, err := r.e.Undo(context.Background(), rec.ID, "owner"); err != nil {
		t.Fatal(err)
	}
	if _, err := r.e.Undo(context.Background(), rec.ID, "owner"); err == nil {
		t.Fatal("undid twice")
	}
}

func order(t *testing.T, log []string, want ...string) {
	t.Helper()
	i := 0
	for _, l := range log {
		if i < len(want) && l == want[i] {
			i++
		}
	}
	if i != len(want) {
		t.Fatalf("steps %v, want in order %v", log, want)
	}
}

// TestRealWorldCopy moves a character in a COPY of a real world folder (Level.sav and Players/),
// never committed and never the server's own folder:
//
//	CHARMOVE_REAL_WORLD=/tmp/copy/<world id> CHARMOVE_FROM=<id> CHARMOVE_TO=<id> go test -run RealWorld
//
// It copies the folder again into a temporary server, so even the given copy is left as it is.
func TestRealWorldCopy(t *testing.T) {
	src, from, to := os.Getenv("CHARMOVE_REAL_WORLD"), os.Getenv("CHARMOVE_FROM"), os.Getenv("CHARMOVE_TO")
	if src == "" || from == "" || to == "" {
		t.Skip("set CHARMOVE_REAL_WORLD, CHARMOVE_FROM and CHARMOVE_TO to run")
	}
	r := newRig(t)
	os.RemoveAll(r.world)
	if err := copyDir(src, r.world); err != nil {
		t.Fatal(err)
	}
	before := snapshot(t, r.world)
	pv, err := r.e.Preview(from, to)
	if err != nil {
		t.Fatal(err)
	}
	t.Logf("preview: from %+v to %+v swap %v notes %v", pv.From, pv.To, pv.Swap, pv.Notes)
	rec, err := r.e.Run(context.Background(), Request{FromUID: from, ToUID: to, Confirm: pv.Confirm, By: "test"})
	if err != nil {
		t.Fatal(err)
	}
	for _, s := range rec.Steps {
		t.Logf("step %-16s ok=%v %s", s.Name, s.OK, s.Detail)
	}
	if !rec.OK {
		t.Fatalf("move failed: %s", rec.Error)
	}
	w := r.levelNames(t)
	fg, _ := palsave.ParseGuid(from)
	tg, _ := palsave.ParseGuid(to)
	if w.PlayerName(tg) != pv.From.Name || w.PlayerName(fg) != pv.To.Name {
		t.Fatalf("after: new login %q, old login %q", w.PlayerName(tg), w.PlayerName(fg))
	}
	t.Logf("after: new login has %q, old login has %q; files %v added %v", w.PlayerName(tg), w.PlayerName(fg), rec.Files, rec.Added)
	if _, err := r.e.Undo(context.Background(), rec.ID, "test"); err != nil {
		t.Fatal(err)
	}
	same(t, before, snapshot(t, r.world))
}

func copyDir(src, dst string) error {
	return filepath.Walk(src, func(p string, i os.FileInfo, err error) error {
		if err != nil {
			return err
		}
		rel, _ := filepath.Rel(src, p)
		out := filepath.Join(dst, rel)
		if i.IsDir() {
			return os.MkdirAll(out, 0o755)
		}
		b, err := os.ReadFile(p)
		if err != nil {
			return err
		}
		return os.WriteFile(out, b, 0o644)
	})
}
