// Package playerwipe gives a player a fresh start, in two strengths:
//
//   - Reset: their character goes (Players/<id>.sav and its sidecars, such as <id>_dps.sav).
//     The next time they join, the game makes a new character. Their bases, Pals and guild stay
//     in the world, without an owner.
//   - Full wipe: a reset, plus their footprint in Level.sav: their character entry, the Pals they
//     own, their inventory and Pal boxes, and their guild membership (the guild itself when they
//     were its only member, with its guild chest; its bases are removed through PalDefender
//     first, while the game runs). A shared guild keeps going: the player is taken off it and, if
//     they led it, the next member leads it.
//
// Both stop the server the safe way first (the game rewrites its files when it shuts down, so a
// save is never edited while it runs), make a verified backup, change the files, check the
// result, and start the server again. Undo puts the files back from that backup, with the same
// stop and start around it.
package playerwipe

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/palsforge/warden/internal/backup"
	"github.com/palsforge/warden/internal/palsave"
	"github.com/palsforge/warden/internal/worlds"
)

// Kinds of action.
const (
	Reset = "reset"
	Wipe  = "wipe"
)

// Game is what the engine needs from the game's API.
type Game interface {
	Announce(ctx context.Context, msg string) error
	Save(ctx context.Context) error
	Shutdown(ctx context.Context, waitSeconds int, msg string) error
}

// Host is what the engine needs from the machine (host.Host does this).
type Host interface {
	PlanStop(ctx context.Context) error
	WaitStopped(ctx context.Context, d time.Duration) bool
	ForceStop(ctx context.Context) error
	Start(ctx context.Context) error
	Running() bool
}

// Engine runs resets, wipes and undos for one server.
type Engine struct {
	ServerDir    string
	SettingsPath string // PalWorldSettings.ini (the active world is named next to it)
	DataDir      string // where the action records are kept
	Game         Game
	Host         Host
	// Backup makes a verified data backup of the server (world, settings, mods) and returns its
	// name and path. It must keep it from being pruned while an undo may need it.
	Backup func(ctx context.Context) (name, path string, err error)
	// Ban bans a player by their account ID (nil: banning isn't possible).
	Ban func(ctx context.Context, userID, reason string) error
	// DeleteBase removes a base camp through the running game (PalDefender); nil if not connected.
	DeleteBase func(ctx context.Context, baseID string) error
	// BasesOK says whether DeleteBase works right now (PalDefender connected); nil means it does.
	BasesOK func() bool
	// Begin claims the server for one operation at a time.
	Begin func(what string) (func(), error)
	// OnDone hears about every finished action and undo (for the audit log).
	OnDone func(Record)

	StopWarn int           // seconds of in-game warning before the stop (default 30)
	StopWait time.Duration // how long a clean stop may take (default 3 minutes)
	Settle   time.Duration // pause after the stop so the game finishes writing (default 3 s; negative: none)
	Now      func() time.Time

	mu sync.Mutex // the records file
}

// Request asks for a reset or a wipe.
type Request struct {
	Kind    string `json:"kind"`
	UID     string `json:"playerUid"` // the game's player ID (32 hex digits)
	UserID  string `json:"userId"`    // the account ID, for the ban
	Confirm string `json:"confirm"`   // the player's name, typed
	Ban     bool   `json:"ban"`
	Reason  string `json:"reason"`
	By      string `json:"-"`
}

// Step is one thing the engine did.
type Step struct {
	At     time.Time `json:"at"`
	Name   string    `json:"name"`
	OK     bool      `json:"ok"`
	Detail string    `json:"detail,omitempty"`
}

// Record is one action and its outcome. It's kept so it can be undone.
type Record struct {
	ID       string              `json:"id"`
	Kind     string              `json:"kind"`
	UID      string              `json:"playerUid"`
	Name     string              `json:"name"`
	World    string              `json:"world"`
	By       string              `json:"by"`
	At       time.Time           `json:"at"`
	State    string              `json:"state"` // running, done, failed, undoing, undone
	OK       bool                `json:"ok"`
	Error    string              `json:"error,omitempty"`
	Backup   string              `json:"backup,omitempty"`
	backup   string              // path
	Files    []string            `json:"files,omitempty"` // removed or rewritten, relative to the server folder
	Banned   bool                `json:"banned,omitempty"`
	Bases    int                 `json:"basesRemoved,omitempty"`
	Report   *palsave.WipeReport `json:"report,omitempty"`
	Steps    []Step              `json:"steps"`
	UndoneAt time.Time           `json:"undoneAt,omitzero"`
	UndoBy   string              `json:"undoneBy,omitempty"`
}

type stored struct {
	Record
	Path string `json:"backupPath,omitempty"`
}

func (e *Engine) now() time.Time {
	if e.Now != nil {
		return e.Now()
	}
	return time.Now()
}

func (e *Engine) recordsFile() string { return filepath.Join(e.DataDir, "player-actions.json") }

func (e *Engine) load() []stored {
	var out []stored
	if b, err := os.ReadFile(e.recordsFile()); err == nil {
		json.Unmarshal(b, &out)
	}
	return out
}

func (e *Engine) save(r *Record) {
	e.mu.Lock()
	defer e.mu.Unlock()
	all := e.load()
	s := stored{Record: *r, Path: r.backup}
	found := false
	for i := range all {
		if all[i].ID == r.ID {
			all[i], found = s, true
		}
	}
	if !found {
		all = append(all, s)
	}
	if len(all) > 200 {
		all = all[len(all)-200:]
	}
	b, _ := json.MarshalIndent(all, "", "  ")
	tmp := e.recordsFile() + ".tmp"
	if os.WriteFile(tmp, b, 0o600) == nil {
		os.Rename(tmp, e.recordsFile())
	}
}

// Records lists the actions, newest first.
func (e *Engine) Records() []Record {
	e.mu.Lock()
	all := e.load()
	e.mu.Unlock()
	out := make([]Record, 0, len(all))
	for i := len(all) - 1; i >= 0; i-- {
		r := all[i].Record
		r.backup = all[i].Path
		out = append(out, r)
	}
	return out
}

// Get returns one record.
func (e *Engine) Get(id string) (Record, bool) {
	for _, r := range e.Records() {
		if r.ID == id {
			return r, true
		}
	}
	return Record{}, false
}

func (r *Record) step(name string, err error, detail string) bool {
	s := Step{At: time.Now(), Name: name, OK: err == nil, Detail: detail}
	if err != nil {
		s.Detail = strings.TrimSpace(detail + " " + err.Error())
	}
	r.Steps = append(r.Steps, s)
	return err == nil
}

// Preview is what the panel shows before an action: who, which files, and whether a full wipe
// can be done (with a dry run of it on the saved world).
type Preview struct {
	UID           string              `json:"playerUid"`
	Name          string              `json:"name"`    // from the world (empty if it can't be read)
	Confirm       string              `json:"confirm"` // what must be typed: the name, or the ID if no name
	World         string              `json:"world"`
	Files         []string            `json:"files"`
	Running       bool                `json:"running"`
	CanBan        bool                `json:"canBan"`
	WipeAvailable bool                `json:"wipeAvailable"`
	WipeWhy       string              `json:"wipeWhy,omitempty"` // why not, or what will happen first
	Guild         string              `json:"guild,omitempty"`
	GuildMembers  int                 `json:"guildMembers,omitempty"`
	Bases         int                 `json:"bases,omitempty"` // of a guild that goes away with them
	DryRun        *palsave.WipeReport `json:"dryRun,omitempty"`
}

type target struct {
	uid      palsave.Guid
	uidHex   string
	world    string
	worldDir string
	files    []string // names in Players/
}

func (e *Engine) target(uid string) (*target, error) {
	g, err := palsave.ParseGuid(uid)
	if err != nil {
		return nil, err
	}
	t := &target{uid: g, uidHex: g.String()}
	t.world = worlds.Active(e.SettingsPath)
	if t.world == "" {
		return nil, errors.New("the server's settings don't name a world yet")
	}
	t.worldDir = worlds.Dir(e.ServerDir, t.world)
	t.files = worlds.PlayerFiles(t.worldDir, t.uidHex)
	main := false
	for _, f := range t.files {
		if strings.EqualFold(f, t.uidHex+".sav") {
			main = true
		}
	}
	if !main {
		return nil, errors.New("that player has no character in the running world")
	}
	return t, nil
}

func (t *target) rel(name string) string {
	return path.Join("Pal/Saved/SaveGames/0", t.world, "Players", name)
}

func (t *target) levelRel() string { return path.Join("Pal/Saved/SaveGames/0", t.world, "Level.sav") }

// survey reads the saved world (read-only) and dry-runs a wipe on it.
func (e *Engine) survey(t *target) (name string, refs palsave.PlayerRefs, rep *palsave.WipeReport, err error) {
	pb, err := os.ReadFile(filepath.Join(t.worldDir, "Players", t.uidHex+".sav"))
	if err != nil {
		return "", refs, nil, err
	}
	if refs, err = palsave.ReadPlayerFile(pb); err != nil {
		return "", refs, nil, fmt.Errorf("their save file can't be read: %w", err)
	}
	if refs.UID != t.uid {
		return "", refs, nil, errors.New("their save file belongs to another player ID")
	}
	lb, err := os.ReadFile(filepath.Join(t.worldDir, "Level.sav"))
	if err != nil {
		return "", refs, nil, err
	}
	g, _, err := palsave.Unpack(lb)
	if err != nil {
		return "", refs, nil, fmt.Errorf("Level.sav can't be read: %w", err)
	}
	w, err := palsave.OpenWorld(g)
	if err != nil {
		return "", refs, nil, fmt.Errorf("Level.sav can't be read: %w", err)
	}
	rep, err = w.Wipe(refs)
	if rep != nil {
		name = rep.PlayerName
	}
	return name, refs, rep, err
}

// Preview looks before acting. It changes nothing.
func (e *Engine) Preview(uid string) (*Preview, error) {
	t, err := e.target(uid)
	if err != nil {
		return nil, err
	}
	p := &Preview{UID: t.uidHex, World: t.world, Running: e.Host.Running(), CanBan: e.Ban != nil}
	for _, f := range t.files {
		p.Files = append(p.Files, t.rel(f))
	}
	name, _, rep, err := e.survey(t)
	var gb *palsave.GuildBasesError
	switch {
	case err == nil:
		p.WipeAvailable, p.DryRun, p.Guild = true, rep, rep.GuildName
	case errors.As(err, &gb):
		p.Guild, p.Bases = gb.Name, len(gb.Bases)
		switch {
		case !e.canDeleteBases():
			p.WipeWhy = fmt.Sprintf("Their guild %q (they're its only member) still has %d base(s). A full wipe removes those through PalDefender, which isn't connected; remove the bases on the Guilds page or in the game first.", gb.Name, len(gb.Bases))
		case !p.Running:
			p.WipeWhy = fmt.Sprintf("Their guild %q still has %d base(s), which are removed through PalDefender while the game runs: start the server first.", gb.Name, len(gb.Bases))
		default:
			p.WipeAvailable = true
			p.WipeWhy = fmt.Sprintf("Their guild %q (they're its only member) has %d base(s): PalDefender removes them first, then the server stops.", gb.Name, len(gb.Bases))
		}
		name = e.nameOnly(t)
	default:
		p.WipeWhy = "A full wipe isn't available on this server version: " + err.Error() + ". A reset still works."
		name = e.nameOnly(t)
	}
	p.Name = name
	p.Confirm = name
	if p.Confirm == "" {
		p.Confirm = t.uidHex
	}
	return p, nil
}

// nameOnly reads just the player's name from the world, ignoring any wipe problem.
func (e *Engine) nameOnly(t *target) string {
	lb, err := os.ReadFile(filepath.Join(t.worldDir, "Level.sav"))
	if err != nil {
		return ""
	}
	g, _, err := palsave.Unpack(lb)
	if err != nil {
		return ""
	}
	w, err := palsave.OpenWorld(g)
	if err != nil {
		return ""
	}
	return w.PlayerName(t.uid)
}

func newID(t time.Time) string {
	b := make([]byte, 4)
	rand.Read(b)
	return t.UTC().Format("20060102-150405") + "-" + hex.EncodeToString(b)
}

// Start checks a request, claims the server and runs the action in the background. The record
// it returns is updated as the action goes (see Get).
func (e *Engine) Start(req Request) (*Record, error) {
	rec, end, err := e.prepare(req)
	if err != nil {
		return nil, err
	}
	go func() {
		defer end()
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Minute)
		defer cancel()
		e.run(ctx, req, rec)
	}()
	return rec, nil
}

// Run does the action and waits for it (Start without the background).
func (e *Engine) Run(ctx context.Context, req Request) (*Record, error) {
	rec, end, err := e.prepare(req)
	if err != nil {
		return nil, err
	}
	defer end()
	e.run(ctx, req, rec)
	return rec, nil
}

func (e *Engine) prepare(req Request) (*Record, func(), error) {
	if req.Kind != Reset && req.Kind != Wipe {
		return nil, nil, errors.New("unknown action")
	}
	t, err := e.target(req.UID)
	if err != nil {
		return nil, nil, err
	}
	p, err := e.Preview(req.UID)
	if err != nil {
		return nil, nil, err
	}
	if strings.TrimSpace(req.Confirm) == "" || !strings.EqualFold(strings.TrimSpace(req.Confirm), p.Confirm) {
		return nil, nil, fmt.Errorf("type %q exactly to confirm", p.Confirm)
	}
	if req.Kind == Wipe && !p.WipeAvailable {
		return nil, nil, errors.New(p.WipeWhy)
	}
	if req.Ban {
		switch {
		case e.Ban == nil:
			return nil, nil, errors.New("banning isn't possible here")
		case strings.TrimSpace(req.UserID) == "":
			return nil, nil, errors.New("to ban them Warden needs their account ID, which it learns when it sees them online")
		case !p.Running:
			return nil, nil, errors.New("banning goes through the running game: start the server, or reset without the ban and ban them later")
		}
	}
	end := func() {}
	if e.Begin != nil {
		if end, err = e.Begin("a player " + req.Kind); err != nil {
			return nil, nil, err
		}
	}
	rec := &Record{ID: newID(e.now()), Kind: req.Kind, UID: t.uidHex, Name: p.Name, World: t.world, By: req.By, At: e.now(), State: "running", Steps: []Step{}}
	e.save(rec)
	return rec, end, nil
}

// stop stops the server the safe way. It returns whether it was running.
func (e *Engine) stop(ctx context.Context, rec *Record, why string) (wasRunning bool, ok bool) {
	wasRunning = e.Host.Running()
	if err := e.Host.PlanStop(ctx); err != nil {
		rec.step("plan stop", err, "a watchdog may start the server early")
	}
	if !wasRunning {
		return false, rec.step("stop", nil, "it was already stopped")
	}
	warn := e.StopWarn
	if warn == 0 {
		warn = 30
	}
	wait := e.StopWait
	if wait == 0 {
		wait = 3 * time.Minute
	}
	e.Game.Announce(ctx, fmt.Sprintf("The server restarts in %d seconds for maintenance.", warn))
	if err := e.Game.Shutdown(ctx, warn, why); err != nil || !e.Host.WaitStopped(ctx, wait+time.Duration(warn)*time.Second) {
		rec.step("force stop", e.Host.ForceStop(ctx), "it didn't stop on its own")
		e.Host.WaitStopped(ctx, time.Minute)
	}
	if e.Host.Running() {
		return true, rec.step("stop", errors.New("the server is still running, so nothing was changed"), "")
	}
	return true, rec.step("stop", nil, "stopped")
}

func (e *Engine) finish(ctx context.Context, rec *Record, start bool, ok bool, err error) {
	if start {
		rec.step("start", e.Host.Start(ctx), "")
	}
	rec.OK = ok && err == nil
	if err != nil {
		rec.Error = err.Error()
	}
	if rec.State == "undoing" {
		if rec.OK {
			rec.State, rec.UndoneAt = "undone", e.now()
		} else {
			rec.State = "done" // the undo failed; the action still stands
		}
	} else if rec.OK {
		rec.State = "done"
	} else {
		rec.State = "failed"
	}
	e.save(rec)
	if e.OnDone != nil {
		e.OnDone(*rec)
	}
}

func (e *Engine) run(ctx context.Context, req Request, rec *Record) {
	t, err := e.target(req.UID)
	if err != nil {
		e.finish(ctx, rec, false, false, err)
		return
	}
	running := e.Host.Running()
	var undoFrom [2]string // the backup an undo restores from (the first one made)
	// 1. While the game runs: the ban, and a lone guild's bases (through PalDefender).
	if req.Ban {
		err := e.Ban(ctx, req.UserID, cleanReason(req.Reason))
		rec.Banned = rec.step("ban", err, "")
		if err != nil {
			e.finish(ctx, rec, false, false, fmt.Errorf("the ban didn't work, so nothing else was done: %w", err))
			return
		}
	}
	if req.Kind == Wipe {
		_, _, _, serr := e.survey(t)
		var gb *palsave.GuildBasesError
		if errors.As(serr, &gb) {
			if !e.canDeleteBases() || !running {
				e.finish(ctx, rec, false, false, errors.New("their guild's bases can't be removed (PalDefender isn't connected or the server is stopped)"))
				return
			}
			// A backup first, as the panel does before any base deletion: it's what an undo
			// puts back, bases included.
			rec.step("save", e.Game.Save(ctx), "")
			name, bpath, err := e.Backup(ctx)
			if !rec.step("backup", err, name+" (before removing the bases)") {
				e.finish(ctx, rec, false, false, errors.New("the backup didn't work, so nothing was changed"))
				return
			}
			undoFrom = [2]string{name, bpath}
			for _, b := range gb.Bases {
				err := e.DeleteBase(ctx, b.String())
				if !rec.step("remove base", err, b.String()) {
					e.finish(ctx, rec, false, false, errors.New("a base couldn't be removed, so the wipe stopped there (the server keeps running)"))
					return
				}
				rec.Bases++
			}
			rec.step("save", e.Game.Save(ctx), "so the world on disk has the bases gone")
		} else if serr != nil {
			e.finish(ctx, rec, false, false, serr)
			return
		}
	}
	// 2. Stop.
	why := "Maintenance on a player's character. Back in a few minutes."
	wasRunning, ok := e.stop(ctx, rec, why)
	if !ok {
		e.finish(ctx, rec, wasRunning, false, errors.New("the server didn't stop, so nothing was changed"))
		return
	}
	if wasRunning {
		time.Sleep(e.settle())
	}
	// 3. Back up, and check the backup holds what's about to change.
	name, bpath, err := e.Backup(ctx)
	if !rec.step("backup", err, name) {
		e.finish(ctx, rec, wasRunning, false, errors.New("the backup didn't work, so nothing was changed"))
		return
	}
	rec.Backup, rec.backup = name, bpath
	if undoFrom[1] != "" {
		rec.Backup, rec.backup = undoFrom[0], undoFrom[1]
	}
	files := []string{}
	for _, f := range worlds.PlayerFiles(t.worldDir, t.uidHex) { // again: the game may have added one
		files = append(files, t.rel(f))
	}
	if req.Kind == Wipe {
		files = append(files, t.levelRel())
	}
	err = hasAll(bpath, files)
	if err == nil && undoFrom[1] != "" {
		if filepath.Clean(undoFrom[1]) == filepath.Clean(bpath) {
			err = errors.New("the two backups have the same name")
		} else {
			err = hasAll(undoFrom[1], files)
		}
	}
	if !rec.step("check backup", err, fmt.Sprintf("%d file(s) to change are in it", len(files))) {
		e.finish(ctx, rec, wasRunning, false, errors.New("the backup doesn't hold the player's files, so nothing was changed"))
		return
	}
	rec.Files = files
	e.save(rec)
	// 4. Change the files. Anything going wrong from here puts the files back from the backup.
	rollback := func(cause error) {
		rerr := backup.ExtractFiles(bpath, e.ServerDir, files)
		rec.step("put back", rerr, "the files as they were before")
		e.finish(ctx, rec, wasRunning, false, cause)
	}
	if req.Kind == Wipe {
		rep, err := e.wipeLevel(t)
		if !rec.step("wipe Level.sav", err, "") {
			e.finish(ctx, rec, wasRunning, false, err) // Level.sav is written only after its checks pass
			return
		}
		rec.Report = rep
	}
	for _, f := range files {
		if strings.HasSuffix(f, "/Level.sav") {
			continue
		}
		if err := os.Remove(filepath.Join(e.ServerDir, filepath.FromSlash(f))); err != nil && !os.IsNotExist(err) {
			rollback(fmt.Errorf("couldn't remove %s: %w", path.Base(f), err))
			return
		}
	}
	rec.step("remove character", nil, fmt.Sprintf("%d file(s)", len(files)-btoi(req.Kind == Wipe)))
	e.finish(ctx, rec, wasRunning, true, nil)
}

func (e *Engine) settle() time.Duration {
	switch {
	case e.Settle < 0:
		return 0
	case e.Settle == 0:
		return 3 * time.Second
	}
	return e.Settle
}

func btoi(b bool) int {
	if b {
		return 1
	}
	return 0
}

func cleanReason(s string) string {
	s = strings.TrimSpace(s)
	if s == "" {
		return "Character reset by an admin"
	}
	if len(s) > 200 {
		s = s[:200]
	}
	return s
}

func hasAll(archive string, files []string) error {
	es, err := backup.Contents(archive)
	if err != nil {
		return err
	}
	have := map[string]bool{}
	for _, e := range es {
		have[filepath.ToSlash(filepath.Clean(filepath.FromSlash(e.Name)))] = true
	}
	for _, f := range files {
		if !have[f] {
			return fmt.Errorf("%s isn't in the backup", path.Base(f))
		}
	}
	return nil
}

// wipeLevel edits Level.sav: it reads it fresh (the game wrote it as it stopped), wipes the
// player, checks the result from its packed bytes, and only then replaces the file.
func (e *Engine) wipeLevel(t *target) (*palsave.WipeReport, error) {
	pb, err := os.ReadFile(filepath.Join(t.worldDir, "Players", t.uidHex+".sav"))
	if err != nil {
		return nil, err
	}
	refs, err := palsave.ReadPlayerFile(pb)
	if err != nil {
		return nil, err
	}
	lp := filepath.Join(t.worldDir, "Level.sav")
	lb, err := os.ReadFile(lp)
	if err != nil {
		return nil, err
	}
	g, _, err := palsave.Unpack(lb)
	if err != nil {
		return nil, err
	}
	w, err := palsave.OpenWorld(g)
	if err != nil {
		return nil, err
	}
	before, err := w.Count(refs)
	if err != nil {
		return nil, err
	}
	rep, err := w.Wipe(refs)
	if err != nil {
		return nil, err
	}
	packed := palsave.Pack(w.Bytes())
	if err := palsave.VerifyWipe(packed, refs, before, rep); err != nil {
		return nil, err
	}
	tmp := lp + ".warden-new"
	if err := os.WriteFile(tmp, packed, 0o644); err != nil {
		os.Remove(tmp)
		return nil, err
	}
	if back, err := os.ReadFile(tmp); err != nil || len(back) != len(packed) {
		os.Remove(tmp)
		return nil, errors.New("the new Level.sav didn't write back the same")
	}
	if err := os.Rename(tmp, lp); err != nil {
		os.Remove(tmp)
		return nil, err
	}
	return rep, nil
}

// Undo puts back the files an action changed, from the backup made just before it, with the
// same stop, backup and start around it. A full wipe's undo puts the whole Level.sav back:
// anything that happened in the world since the wipe is lost.
func (e *Engine) Undo(ctx context.Context, id, by string) (*Record, error) {
	rec, end, err := e.prepareUndo(id, by)
	if err != nil {
		return nil, err
	}
	defer end()
	e.undo(ctx, rec)
	return rec, nil
}

// StartUndo is Undo in the background.
func (e *Engine) StartUndo(id, by string) (*Record, error) {
	rec, end, err := e.prepareUndo(id, by)
	if err != nil {
		return nil, err
	}
	go func() {
		defer end()
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Minute)
		defer cancel()
		e.undo(ctx, rec)
	}()
	return rec, nil
}

func (e *Engine) prepareUndo(id, by string) (*Record, func(), error) {
	r, ok := e.Get(id)
	if !ok {
		return nil, nil, errors.New("no such action")
	}
	if r.State != "done" || !r.OK || len(r.Files) == 0 || r.backup == "" {
		return nil, nil, errors.New("only a finished action can be undone")
	}
	if _, err := os.Stat(r.backup); err != nil {
		return nil, nil, fmt.Errorf("the backup made before it (%s) is gone", r.Backup)
	}
	end := func() {}
	if e.Begin != nil {
		var err error
		if end, err = e.Begin("undoing a player " + r.Kind); err != nil {
			return nil, nil, err
		}
	}
	rec := r
	rec.State, rec.UndoBy, rec.Error = "undoing", by, ""
	rec.Steps = append(rec.Steps, Step{At: time.Now(), Name: "undo", OK: true, Detail: "asked by " + by})
	e.save(&rec)
	return &rec, end, nil
}

func (e *Engine) undo(ctx context.Context, rec *Record) {
	wasRunning, ok := e.stop(ctx, rec, "Undoing a player change. Back in a few minutes.")
	if !ok {
		e.finish(ctx, rec, wasRunning, false, errors.New("the server didn't stop, so nothing was put back"))
		return
	}
	if wasRunning {
		time.Sleep(e.settle())
	}
	name, spath, err := e.Backup(ctx)
	if err == nil && filepath.Clean(spath) == filepath.Clean(rec.backup) {
		err = errors.New("it has the same name as the backup to restore from")
	}
	if !rec.step("safety backup", err, name) {
		e.finish(ctx, rec, wasRunning, false, errors.New("the safety backup didn't work, so nothing was put back"))
		return
	}
	err = backup.ExtractFiles(rec.backup, e.ServerDir, rec.Files)
	rec.step("put back", err, fmt.Sprintf("%d file(s) from %s", len(rec.Files), rec.Backup))
	if err == nil && rec.Banned {
		rec.step("ban", nil, "still banned: lift it on the Players page if they may come back")
	}
	e.finish(ctx, rec, wasRunning, err == nil, err)
}

func (e *Engine) canDeleteBases() bool {
	return e.DeleteBase != nil && (e.BasesOK == nil || e.BasesOK())
}
