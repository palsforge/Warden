// Package charmove moves a character to another login on the same server: a player who has
// changed platform (Steam to PS5, or back), or whose account ID changed, gets their character,
// Pals, boxes, bases and guild under the new ID.
//
// An admin runs it from the panel; it is not offered to players. It stops the server the safe
// way, makes a verified backup, swaps the two player IDs in Level.sav and in the players' own
// files (a two-way swap, so a stub left by a failed join, or a real character, trades places
// instead of colliding), checks the result from the packed bytes, and starts the server again.
// Anything that goes wrong puts the files back from the backup. Undo does the same later.
//
// Saves are only changed while the server is stopped (the game rewrites its files as it shuts
// down), and nothing is written until every new file has been built and checked in memory.
package charmove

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

// Engine runs character moves and their undos for one server.
type Engine struct {
	ServerDir    string
	SettingsPath string // PalWorldSettings.ini (the active world is named next to it)
	DataDir      string // where the records are kept
	Game         Game
	Host         Host
	// Backup makes a verified data backup of the server and returns its name and path. It must
	// keep it from being pruned while an undo may need it.
	Backup func(ctx context.Context) (name, path string, err error)
	// Begin claims the server for one operation at a time.
	Begin func(what string) (func(), error)
	// OnDone hears about every finished move and undo (for the audit log).
	OnDone func(Record)

	StopWarn int           // seconds of in-game warning before the stop (default 30)
	StopWait time.Duration // how long a clean stop may take (default 3 minutes)
	Settle   time.Duration // pause after the stop so the game finishes writing (default 3 s; negative: none)
	Now      func() time.Time

	mu sync.Mutex // the records file
}

// Request asks for a move.
type Request struct {
	FromUID string `json:"fromUid"` // the player ID the character is under now (32 hex digits)
	ToUID   string `json:"toUid"`   // the player ID it should be under (32 hex digits)
	Confirm string `json:"confirm"` // the character's name, typed (or the old ID if it has no name)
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

// Record is one move and its outcome. It's kept so it can be undone.
type Record struct {
	ID       string    `json:"id"`
	FromUID  string    `json:"fromUid"`
	ToUID    string    `json:"toUid"`
	FromName string    `json:"fromName"`
	ToName   string    `json:"toName,omitempty"` // the character that was already under the new ID, if any
	Swap     bool      `json:"swap,omitempty"`   // the new ID had a character: the two traded places
	World    string    `json:"world"`
	By       string    `json:"by"`
	Reason   string    `json:"reason,omitempty"`
	At       time.Time `json:"at"`
	State    string    `json:"state"` // running, done, failed, undoing, undone
	OK       bool      `json:"ok"`
	Error    string    `json:"error,omitempty"`
	Backup   string    `json:"backup,omitempty"`
	backup   string    // path
	Files    []string  `json:"files,omitempty"` // changed or removed, relative to the server folder (all in the backup)
	Added    []string  `json:"added,omitempty"` // created by the move (an undo removes them)
	Steps    []Step    `json:"steps"`
	UndoneAt time.Time `json:"undoneAt,omitzero"`
	UndoBy   string    `json:"undoneBy,omitempty"`
}

type stored struct {
	Record
	Path string `json:"backupPath,omitempty"`
}

// Who is one of the two logins in a preview.
type Who struct {
	UID          string   `json:"uid"`
	Name         string   `json:"name"` // the character's name in the world ("" if none or unreadable)
	HasCharacter bool     `json:"hasCharacter"`
	Files        []string `json:"files"` // relative to the server folder
}

// Preview is what the panel shows before a move. It changes nothing.
type Preview struct {
	World   string   `json:"world"`
	From    Who      `json:"from"`
	To      Who      `json:"to"`
	Swap    bool     `json:"swap"`            // the new ID already has a character: the two trade places
	Confirm string   `json:"confirm"`         // what must be typed
	Running bool     `json:"running"`         // the server is up (it is stopped for the move)
	Notes   []string `json:"notes,omitempty"` // things to read before saying yes
}

func (e *Engine) now() time.Time {
	if e.Now != nil {
		return e.Now()
	}
	return time.Now()
}

func (e *Engine) recordsFile() string { return filepath.Join(e.DataDir, "character-moves.json") }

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

// Records lists the moves, newest first.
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

// pair is the two logins of one move and where their files are.
type pair struct {
	from, to       palsave.Guid
	fromHex, toHex string
	world          string
	worldDir       string
	fromFiles      []string // names in Players/
	toFiles        []string
}

func (e *Engine) pair(fromUID, toUID string) (*pair, error) {
	f, err := palsave.ParseGuid(fromUID)
	if err != nil {
		return nil, fmt.Errorf("the old ID: %w", err)
	}
	t, err := palsave.ParseGuid(toUID)
	if err != nil {
		return nil, fmt.Errorf("the new ID: %w", err)
	}
	if f == t {
		return nil, errors.New("the old and the new player ID are the same")
	}
	p := &pair{from: f, to: t, fromHex: f.String(), toHex: t.String()}
	p.world = worlds.Active(e.SettingsPath)
	if p.world == "" {
		return nil, errors.New("the server's settings don't name a world yet")
	}
	p.worldDir = worlds.Dir(e.ServerDir, p.world)
	p.fromFiles = worlds.PlayerFiles(p.worldDir, p.fromHex)
	p.toFiles = worlds.PlayerFiles(p.worldDir, p.toHex)
	if !hasMain(p.fromFiles, p.fromHex) {
		return nil, errors.New("the old ID has no character in the running world")
	}
	return p, nil
}

func hasMain(files []string, uid string) bool {
	for _, f := range files {
		if strings.EqualFold(f, uid+".sav") {
			return true
		}
	}
	return false
}

func (p *pair) rel(name string) string {
	return path.Join("Pal/Saved/SaveGames/0", p.world, "Players", name)
}

func (p *pair) levelRel() string { return path.Join("Pal/Saved/SaveGames/0", p.world, "Level.sav") }

// suffix is what follows the 32-digit ID in a player file name ("" for the character itself,
// "_dps" for the dimensional Pal storage).
func suffix(name string) string {
	return strings.TrimSuffix(name[32:], filepath.Ext(name))
}

func (e *Engine) openLevel(p *pair) (*palsave.World, []byte, error) {
	lb, err := os.ReadFile(filepath.Join(p.worldDir, "Level.sav"))
	if err != nil {
		return nil, nil, err
	}
	g, _, err := palsave.Unpack(lb)
	if err != nil {
		return nil, nil, fmt.Errorf("Level.sav can't be read: %w", err)
	}
	w, err := palsave.OpenWorld(g)
	if err != nil {
		return nil, nil, fmt.Errorf("Level.sav can't be read: %w", err)
	}
	return w, g, nil
}

// Preview looks before acting. It changes nothing.
func (e *Engine) Preview(fromUID, toUID string) (*Preview, error) {
	p, err := e.pair(fromUID, toUID)
	if err != nil {
		return nil, err
	}
	pv := &Preview{World: p.world, Running: e.Host.Running()}
	pv.From = Who{UID: p.fromHex, HasCharacter: true}
	pv.To = Who{UID: p.toHex, HasCharacter: hasMain(p.toFiles, p.toHex)}
	for _, f := range p.fromFiles {
		pv.From.Files = append(pv.From.Files, p.rel(f))
	}
	for _, f := range p.toFiles {
		pv.To.Files = append(pv.To.Files, p.rel(f))
	}
	w, _, err := e.openLevel(p)
	if err != nil {
		pv.Notes = append(pv.Notes, "The world file can't be read, so the move can't be done: "+err.Error())
	} else {
		pv.From.Name = w.PlayerName(p.from)
		pv.To.Name = w.PlayerName(p.to)
	}
	pv.Swap = pv.To.HasCharacter
	pv.Confirm = pv.From.Name
	if pv.Confirm == "" {
		pv.Confirm = p.fromHex
	}
	if pv.Swap {
		who := pv.To.Name
		if who == "" {
			who = "a character"
		}
		pv.Notes = append(pv.Notes, fmt.Sprintf("The new ID already has %s. The two characters trade places: that one ends up under the old ID.", who))
	} else if pv.To.Name != "" {
		pv.Notes = append(pv.Notes, fmt.Sprintf("The world still has a character called %q under the new ID, without its player file (left from an earlier move or a failed join). It goes to the old ID, out of the way.", pv.To.Name))
	} else if len(p.toFiles) > 0 {
		pv.Notes = append(pv.Notes, "The new ID has a leftover file from a join that made no character. It is replaced.")
	}
	pv.Notes = append(pv.Notes, "The server is stopped for a few minutes, with a warning in game first. Neither player should be playing; a backup is taken first and Undo puts everything back.")
	return pv, nil
}

func newID(t time.Time) string {
	b := make([]byte, 4)
	rand.Read(b)
	return t.UTC().Format("20060102-150405") + "-" + hex.EncodeToString(b)
}

// Start checks a request, claims the server and runs the move in the background. The record
// it returns is updated as the move goes (see Get).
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

// Run does the move and waits for it (Start without the background).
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
	p, err := e.pair(req.FromUID, req.ToUID)
	if err != nil {
		return nil, nil, err
	}
	pv, err := e.Preview(req.FromUID, req.ToUID)
	if err != nil {
		return nil, nil, err
	}
	for _, n := range pv.Notes {
		if strings.HasPrefix(n, "The world file can't be read") {
			return nil, nil, errors.New(n)
		}
	}
	if strings.TrimSpace(req.Confirm) == "" || !strings.EqualFold(strings.TrimSpace(req.Confirm), pv.Confirm) {
		return nil, nil, fmt.Errorf("type %q exactly to confirm", pv.Confirm)
	}
	end := func() {}
	if e.Begin != nil {
		if end, err = e.Begin("a character move"); err != nil {
			return nil, nil, err
		}
	}
	rec := &Record{ID: newID(e.now()), FromUID: p.fromHex, ToUID: p.toHex, FromName: pv.From.Name, ToName: pv.To.Name,
		Swap: pv.Swap, World: p.world, By: req.By, Reason: cleanReason(req.Reason), At: e.now(), State: "running", Steps: []Step{}}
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
			rec.State = "done" // the undo failed; the move still stands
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

func (e *Engine) settle() time.Duration {
	switch {
	case e.Settle < 0:
		return 0
	case e.Settle == 0:
		return 3 * time.Second
	}
	return e.Settle
}

func cleanReason(s string) string {
	s = strings.TrimSpace(s)
	if len(s) > 200 {
		s = s[:200]
	}
	return s
}

// change is one file to write or remove, built and checked in memory before anything is touched.
type change struct {
	rel     string // relative to the server folder
	abs     string
	data    []byte // nil: remove the file
	existed bool
}

// build makes every new file in memory, with its checks: Level.sav, the character's own file
// (and the other character's, in a swap) and the sidecars. It reads the files fresh, because
// the game wrote them as it stopped.
func (e *Engine) build(p *pair, rec *Record) ([]change, error) {
	w, gvas, err := e.openLevel(p)
	if err != nil {
		return nil, err
	}
	nameFrom, nameTo := w.PlayerName(p.from), w.PlayerName(p.to)
	if nameFrom == "" && rec.FromName != "" {
		return nil, errors.New("the old ID's character is no longer in the world file; nothing was changed")
	}
	swapped, ca, cb, err := palsave.SwapIDs(gvas, p.from, p.to)
	if err != nil {
		return nil, fmt.Errorf("Level.sav: %w", err)
	}
	if ca == 0 {
		return nil, errors.New("the old ID doesn't appear in Level.sav, so there is nothing to move")
	}
	packed := palsave.Pack(swapped)
	// Read it back from the packed bytes: the character must now be under the new ID.
	g2, _, err := palsave.Unpack(packed)
	if err != nil {
		return nil, fmt.Errorf("the new Level.sav doesn't read back: %w", err)
	}
	w2, err := palsave.OpenWorld(g2)
	if err != nil {
		return nil, fmt.Errorf("the new Level.sav doesn't read back: %w", err)
	}
	if got := w2.PlayerName(p.to); got != nameFrom {
		return nil, fmt.Errorf("after the swap the new ID's character is %q, not %q", got, nameFrom)
	}
	if got := w2.PlayerName(p.from); got != nameTo {
		return nil, fmt.Errorf("after the swap the old ID's character is %q, not %q", got, nameTo)
	}
	rec.step("swap Level.sav", nil, fmt.Sprintf("%d place(s) for the old ID, %d for the new", ca, cb))
	out := []change{{rel: p.levelRel(), abs: filepath.Join(p.worldDir, "Level.sav"), data: packed, existed: true}}

	// The players' own files: each one's content, with the IDs swapped, goes under the other ID.
	sufs := map[string]bool{}
	for _, f := range p.fromFiles {
		sufs[suffix(f)] = true
	}
	for _, f := range p.toFiles {
		sufs[suffix(f)] = true
	}
	have := func(files []string, uid, suf string) (string, bool) {
		for _, f := range files {
			if strings.EqualFold(f, uid+suf+".sav") {
				return f, true
			}
		}
		return "", false
	}
	for suf := range sufs {
		fromName, hasFrom := have(p.fromFiles, p.fromHex, suf)
		toName, hasTo := have(p.toFiles, p.toHex, suf)
		// what goes under the new ID, and under the old ID
		for _, d := range []struct {
			src, dstName string
			hasSrc       bool
			dstExisted   bool
			dstUID       string
		}{
			{fromName, p.toHex + suf + ".sav", hasFrom, hasTo, p.toHex},
			{toName, p.fromHex + suf + ".sav", hasTo, hasFrom, p.fromHex},
		} {
			ch := change{rel: p.rel(d.dstName), abs: filepath.Join(p.worldDir, "Players", d.dstName), existed: d.dstExisted}
			if d.hasSrc {
				sb, err := os.ReadFile(filepath.Join(p.worldDir, "Players", d.src))
				if err != nil {
					return nil, err
				}
				nb, detail, err := swapFile(sb, p, suf == "")
				if err != nil {
					return nil, fmt.Errorf("%s: %w", d.src, err)
				}
				if suf == "" {
					// the character's own file must now name its new owner
					refs, err := palsave.ReadPlayerFile(nb)
					if err != nil {
						return nil, fmt.Errorf("%s: the new file doesn't read back: %w", d.dstName, err)
					}
					if refs.UID.String() != d.dstUID {
						return nil, fmt.Errorf("%s: after the swap it names %s, not %s", d.dstName, refs.UID.String(), d.dstUID)
					}
				}
				ch.data = nb
				rec.step("swap "+d.dstName, nil, detail)
			}
			// a file that has no counterpart is removed; if there was nothing there, nothing to do
			if ch.data == nil && !ch.existed {
				continue
			}
			out = append(out, ch)
		}
	}
	return out, nil
}

// swapFile swaps the two IDs inside one player file. The character's own file must be a save
// the engine can read; a sidecar it can't read (the game may keep other kinds of file there) is
// moved as it is, and the step says so.
func swapFile(b []byte, p *pair, main bool) ([]byte, string, error) {
	g, _, err := palsave.Unpack(b)
	if err != nil {
		if main {
			return nil, "", fmt.Errorf("can't be read: %w", err)
		}
		return b, "moved unchanged (not a save Warden reads)", nil
	}
	n, na, nb, err := palsave.SwapIDs(g, p.from, p.to)
	if err != nil {
		if main {
			return nil, "", err
		}
		return b, "moved unchanged (" + err.Error() + ")", nil
	}
	return palsave.Pack(n), fmt.Sprintf("%d place(s) for the old ID, %d for the new", na, nb), nil
}

func (e *Engine) run(ctx context.Context, req Request, rec *Record) {
	p, err := e.pair(req.FromUID, req.ToUID)
	if err != nil {
		e.finish(ctx, rec, false, false, err)
		return
	}
	// 1. Stop.
	wasRunning, ok := e.stop(ctx, rec, "Moving a character to another login. Back in a few minutes.")
	if !ok {
		e.finish(ctx, rec, wasRunning, false, errors.New("the server didn't stop, so nothing was changed"))
		return
	}
	if wasRunning {
		time.Sleep(e.settle())
	}
	// 2. Back up.
	name, bpath, err := e.Backup(ctx)
	if !rec.step("backup", err, name) {
		e.finish(ctx, rec, wasRunning, false, errors.New("the backup didn't work, so nothing was changed"))
		return
	}
	rec.Backup, rec.backup = name, bpath
	// 3. Build every new file in memory (re-reading the logins' files: the game may have changed them).
	p.fromFiles = worlds.PlayerFiles(p.worldDir, p.fromHex)
	p.toFiles = worlds.PlayerFiles(p.worldDir, p.toHex)
	if !hasMain(p.fromFiles, p.fromHex) {
		e.finish(ctx, rec, wasRunning, false, errors.New("the old ID's character file is gone, so nothing was changed"))
		return
	}
	changes, err := e.build(p, rec)
	if err != nil {
		e.finish(ctx, rec, wasRunning, false, err)
		return
	}
	// 4. The backup must hold every file that is about to change.
	var files, added []string
	for _, c := range changes {
		if c.existed {
			files = append(files, c.rel)
		} else {
			added = append(added, c.rel)
		}
	}
	// the files that exist now and will be removed or replaced are the ones in `files`
	if err := hasAll(bpath, files); !rec.step("check backup", err, fmt.Sprintf("%d file(s) to change are in it", len(files))) {
		e.finish(ctx, rec, wasRunning, false, errors.New("the backup doesn't hold the files to change, so nothing was changed"))
		return
	}
	rec.Files, rec.Added = files, added
	e.save(rec)
	// 5. Write. Anything going wrong from here puts the files back from the backup.
	rollback := func(cause error) {
		rerr := backup.ExtractFiles(bpath, e.ServerDir, files)
		for _, a := range added {
			os.Remove(filepath.Join(e.ServerDir, filepath.FromSlash(a)))
		}
		rec.step("put back", rerr, "the files as they were before")
		e.finish(ctx, rec, wasRunning, false, cause)
	}
	for _, c := range changes {
		if c.data == nil {
			continue
		}
		if err := writeFile(c.abs, c.data); err != nil {
			rollback(fmt.Errorf("couldn't write %s: %w", path.Base(c.rel), err))
			return
		}
	}
	for _, c := range changes {
		if c.data != nil {
			continue
		}
		if err := os.Remove(c.abs); err != nil && !os.IsNotExist(err) {
			rollback(fmt.Errorf("couldn't remove %s: %w", path.Base(c.rel), err))
			return
		}
	}
	rec.step("move character", nil, fmt.Sprintf("%d file(s) written", countData(changes)))
	e.finish(ctx, rec, wasRunning, true, nil)
}

func countData(cs []change) int {
	n := 0
	for _, c := range cs {
		if c.data != nil {
			n++
		}
	}
	return n
}

// writeFile writes a file next to its place and renames it over, checking it wrote back whole.
func writeFile(dst string, data []byte) error {
	tmp := dst + ".warden-new"
	if err := os.WriteFile(tmp, data, 0o644); err != nil {
		os.Remove(tmp)
		return err
	}
	if back, err := os.ReadFile(tmp); err != nil || len(back) != len(data) {
		os.Remove(tmp)
		return errors.New("it didn't write back the same")
	}
	if err := os.Rename(tmp, dst); err != nil {
		os.Remove(tmp)
		return err
	}
	return nil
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

// Undo puts back the files a move changed, from the backup made just before it, with the same
// stop, backup and start around it. Anything that happened in the world since the move is lost.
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
		return nil, nil, errors.New("no such move")
	}
	if r.State != "done" || !r.OK || len(r.Files) == 0 || r.backup == "" {
		return nil, nil, errors.New("only a finished move can be undone")
	}
	if _, err := os.Stat(r.backup); err != nil {
		return nil, nil, fmt.Errorf("the backup made before it (%s) is gone", r.Backup)
	}
	end := func() {}
	if e.Begin != nil {
		var err error
		if end, err = e.Begin("undoing a character move"); err != nil {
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
	wasRunning, ok := e.stop(ctx, rec, "Undoing a character move. Back in a few minutes.")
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
	if err == nil {
		for _, a := range rec.Added {
			if rerr := os.Remove(filepath.Join(e.ServerDir, filepath.FromSlash(a))); rerr != nil && !os.IsNotExist(rerr) {
				err = rerr
			}
		}
	}
	rec.step("put back", err, fmt.Sprintf("%d file(s) from %s, %d removed", len(rec.Files), rec.Backup, len(rec.Added)))
	e.finish(ctx, rec, wasRunning, err == nil, err)
}
