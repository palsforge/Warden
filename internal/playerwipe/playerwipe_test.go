package playerwipe

import (
	"bytes"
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
	t       *testing.T
	running bool
	stuck   bool // won't stop
	log     []string
	onSave  func()
}

func (f *fake) Announce(context.Context, string) error { f.log = append(f.log, "announce"); return nil }
func (f *fake) Save(context.Context) error {
	f.log = append(f.log, "save")
	if f.onSave != nil {
		f.onSave()
	}
	return nil
}
func (f *fake) Shutdown(context.Context, int, string) error {
	f.log = append(f.log, "shutdown")
	if !f.stuck {
		f.running = false
	}
	return nil
}
func (f *fake) PlanStop(context.Context) error { f.log = append(f.log, "planstop"); return nil }
func (f *fake) WaitStopped(context.Context, time.Duration) bool {
	return !f.running
}
func (f *fake) ForceStop(context.Context) error { f.log = append(f.log, "forcestop"); return nil }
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
	bans     []string
}

func (r *rig) pfile(p pt.Player, suffix string) string {
	return filepath.Join(r.world, "Players", p.UID.String()+suffix+".sav")
}

func (r *rig) writeWorld(t *testing.T) {
	t.Helper()
	if err := os.WriteFile(filepath.Join(r.world, "Level.sav"), palsave.Pack(r.w.Level()), 0o644); err != nil {
		t.Fatal(err)
	}
}

func newRig(t *testing.T, mutate func(*pt.World)) *rig {
	dir := t.TempDir()
	r := &rig{dir: dir, f: &fake{t: t, running: true}, backupOK: true}
	r.w, r.players = pt.Sample()
	if mutate != nil {
		mutate(&r.w)
	}
	cfg := filepath.Join(dir, "Pal", "Saved", "Config", "LinuxServer")
	os.MkdirAll(cfg, 0o755)
	os.WriteFile(filepath.Join(cfg, "GameUserSettings.ini"), []byte("[/Script/Pal.PalGameLocalSettings]\nDedicatedServerName="+worldID+"\n"), 0o644)
	r.world = filepath.Join(dir, "Pal", "Saved", "SaveGames", "0", worldID)
	os.MkdirAll(filepath.Join(r.world, "Players"), 0o755)
	r.writeWorld(t)
	for _, p := range r.players {
		os.WriteFile(r.pfile(p, ""), palsave.Pack(p.PlayerFile()), 0o644)
		os.WriteFile(r.pfile(p, "_dps"), []byte("dimensional pal storage of "+p.Name), 0o644)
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
		Ban: func(ctx context.Context, id, reason string) error {
			r.f.log = append(r.f.log, "ban")
			if !r.f.running {
				t.Error("ban while stopped")
			}
			r.bans = append(r.bans, id)
			return nil
		},
	}
	return r
}

func (r *rig) req(kind string, p pt.Player) Request {
	return Request{Kind: kind, UID: p.UID.String(), Confirm: p.Name, By: "owner"}
}

func exists(p string) bool { _, err := os.Stat(p); return err == nil }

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

func TestResetFlow(t *testing.T) {
	r := newRig(t, nil)
	level, _ := os.ReadFile(filepath.Join(r.world, "Level.sav"))
	alice := r.players[0]
	rec, err := r.e.Run(context.Background(), r.req(Reset, alice))
	if err != nil {
		t.Fatal(err)
	}
	if !rec.OK || rec.State != "done" || len(rec.Files) != 2 || rec.Backup == "" {
		t.Fatalf("%+v", rec)
	}
	order(t, r.f.log, "planstop", "shutdown", "backup", "start")
	for i, l := range r.f.log {
		if l == "backup" && (i == 0 || r.f.log[i-1] != "shutdown") {
			t.Fatalf("backup not right after the stop: %v", r.f.log)
		}
	}
	if exists(r.pfile(alice, "")) || exists(r.pfile(alice, "_dps")) {
		t.Fatal("Alice's files are still there")
	}
	if !exists(r.pfile(r.players[1], "")) || !exists(r.pfile(r.players[1], "_dps")) {
		t.Fatal("Bob's files were touched")
	}
	if now, _ := os.ReadFile(filepath.Join(r.world, "Level.sav")); !bytes.Equal(now, level) {
		t.Fatal("a reset changed Level.sav")
	}
	if !r.f.running {
		t.Fatal("server not started again")
	}
	// The backup holds what was removed.
	es, _ := backup.Contents(rec.backup)
	n := 0
	for _, e := range es {
		if strings.Contains(e.Name, alice.UID.String()) {
			n++
		}
	}
	if n != 2 {
		t.Fatalf("backup holds %d of Alice's files", n)
	}
	if got, ok := r.e.Get(rec.ID); !ok || got.State != "done" {
		t.Fatal("record not kept")
	}
}

func TestResetUndo(t *testing.T) {
	r := newRig(t, nil)
	alice := r.players[0]
	orig, _ := os.ReadFile(r.pfile(alice, ""))
	rec, _ := r.e.Run(context.Background(), r.req(Reset, alice))
	r.f.log = nil
	u, err := r.e.Undo(context.Background(), rec.ID, "admin2")
	if err != nil {
		t.Fatal(err)
	}
	if !u.OK || u.State != "undone" || u.UndoBy != "admin2" {
		t.Fatalf("%+v", u)
	}
	order(t, r.f.log, "planstop", "shutdown", "backup", "start")
	if now, _ := os.ReadFile(r.pfile(alice, "")); !bytes.Equal(now, orig) {
		t.Fatal("Alice's file didn't come back the same")
	}
	if !exists(r.pfile(alice, "_dps")) {
		t.Fatal("sidecar didn't come back")
	}
	if _, err := r.e.Undo(context.Background(), rec.ID, "admin2"); err == nil {
		t.Fatal("undid twice")
	}
}

func TestRefusesWhileStillRunning(t *testing.T) {
	r := newRig(t, nil)
	r.f.stuck = true
	alice := r.players[0]
	rec, err := r.e.Run(context.Background(), r.req(Reset, alice))
	if err != nil {
		t.Fatal(err)
	}
	if rec.OK || rec.State != "failed" {
		t.Fatalf("%+v", rec)
	}
	for _, l := range r.f.log {
		if l == "backup" {
			t.Fatal("went on to back up while the server ran")
		}
	}
	if !exists(r.pfile(alice, "")) {
		t.Fatal("removed a file while the server ran")
	}
}

func TestBackupFailureChangesNothing(t *testing.T) {
	r := newRig(t, nil)
	r.backupOK = false
	alice := r.players[0]
	rec, _ := r.e.Run(context.Background(), r.req(Reset, alice))
	if rec.OK || !exists(r.pfile(alice, "")) || !r.f.running {
		t.Fatalf("%+v running=%v", rec, r.f.running)
	}
}

func TestStoppedServerStaysStopped(t *testing.T) {
	r := newRig(t, nil)
	r.f.running = false
	rec, _ := r.e.Run(context.Background(), r.req(Reset, r.players[0]))
	if !rec.OK || r.f.running {
		t.Fatalf("%+v running=%v", rec, r.f.running)
	}
}

func TestConfirmAndBan(t *testing.T) {
	r := newRig(t, nil)
	alice := r.players[0]
	q := r.req(Reset, alice)
	q.Confirm = "Bob"
	if _, err := r.e.Run(context.Background(), q); err == nil {
		t.Fatal("wrong name accepted")
	}
	q.Confirm = " alice "
	q.Ban = true
	if _, err := r.e.Run(context.Background(), q); err == nil || !strings.Contains(err.Error(), "account ID") {
		t.Fatalf("ban without an account ID: %v", err)
	}
	q.UserID = "steam_00000000000000001"
	rec, err := r.e.Run(context.Background(), q)
	if err != nil || !rec.OK || !rec.Banned || len(r.bans) != 1 || r.bans[0] != q.UserID {
		t.Fatalf("%v %+v %v", err, rec, r.bans)
	}
	order(t, r.f.log, "ban", "planstop", "shutdown", "backup", "start")
	if len(r.e.Records()) != 1 {
		t.Fatal("refused requests made records")
	}
	// No ban possible: refused before anything happens.
	r2 := newRig(t, nil)
	r2.e.Ban = nil
	q2 := r2.req(Reset, r2.players[0])
	q2.Ban, q2.UserID = true, "steam_1"
	if _, err := r2.e.Run(context.Background(), q2); err == nil || len(r2.f.log) != 0 {
		t.Fatalf("%v %v", err, r2.f.log)
	}
}

func TestUnknownPlayer(t *testing.T) {
	r := newRig(t, nil)
	if _, err := r.e.Run(context.Background(), Request{Kind: Reset, UID: pt.G(77, true).String(), Confirm: "x"}); err == nil {
		t.Fatal("reset a player with no save")
	}
	if _, err := r.e.Run(context.Background(), Request{Kind: Reset, UID: "../../etc", Confirm: "x"}); err == nil {
		t.Fatal("accepted a path as an ID")
	}
}

func TestWipeFlowAndUndo(t *testing.T) {
	r := newRig(t, nil)
	alice := r.players[0]
	lp := filepath.Join(r.world, "Level.sav")
	orig, _ := os.ReadFile(lp)
	p, err := r.e.Preview(alice.UID.String())
	if err != nil || !p.WipeAvailable || p.Name != "Alice" || p.DryRun == nil || p.DryRun.PalsRemoved != 3 {
		t.Fatalf("%v %+v", err, p)
	}
	if now, _ := os.ReadFile(lp); !bytes.Equal(now, orig) {
		t.Fatal("the preview changed Level.sav")
	}
	rec, err := r.e.Run(context.Background(), r.req(Wipe, alice))
	if err != nil || !rec.OK {
		t.Fatalf("%v %+v", err, rec)
	}
	if rec.Report == nil || !rec.Report.GuildRemoved || len(rec.Files) != 3 {
		t.Fatalf("%+v", rec)
	}
	b, _ := os.ReadFile(lp)
	g, _, err := palsave.Unpack(b)
	if err != nil {
		t.Fatal(err)
	}
	w, err := palsave.OpenWorld(g)
	if err != nil || w.PlayerName(alice.UID) != "" || w.PlayerName(r.players[1].UID) != "Bob" {
		t.Fatalf("after the wipe: %v", err)
	}
	if exists(r.pfile(alice, "")) {
		t.Fatal("player file left")
	}
	if _, err := r.e.Undo(context.Background(), rec.ID, "owner"); err != nil {
		t.Fatal(err)
	}
	if now, _ := os.ReadFile(lp); !bytes.Equal(now, orig) {
		t.Fatal("undo didn't put Level.sav back")
	}
	if !exists(r.pfile(alice, "")) {
		t.Fatal("undo didn't put the player file back")
	}
}

func TestWipeLoneGuildBases(t *testing.T) {
	withBase := func(w *pt.World) { w.Guilds[0].Bases = []palsave.Guid{pt.G(950, false)} }
	// No PalDefender: a full wipe isn't offered.
	r := newRig(t, withBase)
	alice := r.players[0]
	p, _ := r.e.Preview(alice.UID.String())
	if p.WipeAvailable || !strings.Contains(p.WipeWhy, "PalDefender") {
		t.Fatalf("%+v", p)
	}
	if _, err := r.e.Run(context.Background(), r.req(Wipe, alice)); err == nil {
		t.Fatal("wiped with bases and no PalDefender")
	}
	// PalDefender removes the base; the game saves; then the wipe goes ahead.
	var deleted []string
	r.e.DeleteBase = func(ctx context.Context, id string) error { deleted = append(deleted, id); return nil }
	r.f.onSave = func() { // the game writes the world without the base once PalDefender removed it
		if len(deleted) > 0 {
			r.w.Guilds[0].Bases = nil
			r.writeWorld(t)
		}
	}
	rec, err := r.e.Run(context.Background(), r.req(Wipe, alice))
	if err != nil || !rec.OK || rec.Bases != 1 || len(deleted) != 1 || deleted[0] != pt.G(950, false).String() {
		t.Fatalf("%v %+v %v", err, rec, deleted)
	}
	order(t, r.f.log, "save", "backup", "save", "planstop", "shutdown", "backup", "start")
	// Undo restores from the backup made before the bases went: the base is back.
	if _, err := r.e.Undo(context.Background(), rec.ID, "owner"); err != nil {
		t.Fatal(err)
	}
	b, _ := os.ReadFile(filepath.Join(r.world, "Level.sav"))
	g, _, _ := palsave.Unpack(b)
	ow, _ := palsave.OpenWorld(g)
	if _, _, _, bases, _ := ow.GuildOf(alice.UID); len(bases) != 1 {
		t.Fatalf("undo: %d bases", len(bases))
	}
	// If the base is still in the saved world after all, nothing is changed.
	r2 := newRig(t, withBase)
	r2.e.DeleteBase = func(context.Context, string) error { return nil }
	rec2, _ := r2.e.Run(context.Background(), r2.req(Wipe, r2.players[0]))
	if rec2.OK || !exists(r2.pfile(r2.players[0], "")) {
		t.Fatalf("%+v", rec2)
	}
}

func TestWipeUnavailableOnUnknownLayout(t *testing.T) {
	r := newRig(t, func(w *pt.World) { w.Guilds[0].Extra = []byte{1} })
	alice := r.players[0]
	p, err := r.e.Preview(alice.UID.String())
	if err != nil || p.WipeAvailable || !strings.Contains(p.WipeWhy, "available on this server version") || p.Name != "Alice" {
		t.Fatalf("%v %+v", err, p)
	}
	// A reset still works.
	if rec, err := r.e.Run(context.Background(), r.req(Reset, alice)); err != nil || !rec.OK {
		t.Fatalf("%v %+v", err, rec)
	}
}

func TestOneAtATime(t *testing.T) {
	r := newRig(t, nil)
	r.e.Begin = func(string) (func(), error) { return nil, errors.New("busy: the nightly routine is in progress") }
	if _, err := r.e.Run(context.Background(), r.req(Reset, r.players[0])); err == nil || len(r.f.log) != 0 {
		t.Fatalf("%v %v", err, r.f.log)
	}
}
