package web

import (
	"context"
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/palsforge/warden/internal/auth"
	"github.com/palsforge/warden/internal/backup"
	"github.com/palsforge/warden/internal/config"
	"github.com/palsforge/warden/internal/playerwipe"
	"github.com/palsforge/warden/internal/store"
)

// The player page's danger zone: reset a character, or wipe a player from the world (see
// package playerwipe). Admins and the owner only, in the panel only: never through an API key,
// or the Discord bot. Removing a lone guild's bases on the way needs the owner, as base
// deletion does elsewhere.

var wipeEngines sync.Map // *Server -> *playerwipe.Engine

func (s *Server) wipeEngine() *playerwipe.Engine {
	if v, ok := wipeEngines.Load(s); ok {
		return v.(*playerwipe.Engine)
	}
	c := s.Control
	e := &playerwipe.Engine{
		ServerDir:    c.Cfg.ServerDir,
		SettingsPath: config.SettingsPath(c.Cfg.ServerDir),
		DataDir:      c.Runner.Backups.DataDir,
		Game:         c.Runner.Game,
		Host:         c.Host,
		Begin:        c.Runner.Begin,
		Backup:       s.safetyBackup("made before a player reset or wipe (for its undo)"),
		Ban: func(ctx context.Context, userID, reason string) error {
			err := s.Game.Ban(ctx, userID, reason)
			if err == nil {
				s.Store.SetBanned(userID, true)
			}
			return err
		},
		OnDone: func(r playerwipe.Record) {
			what := map[string]string{playerwipe.Reset: "reset character", playerwipe.Wipe: "full wipe"}[r.Kind]
			by := r.By
			if r.UndoBy != "" { // an undo (only undos set it)
				what, by = "undo "+what, r.UndoBy
			}
			detail := r.Error
			if detail == "" {
				detail = "backup " + r.Backup
			}
			s.Store.Audit(by, what, r.Name, detail, r.OK)
		},
	}
	e.DeleteBase = func(ctx context.Context, id string) error {
		pd := s.PalDef
		if pd == nil {
			return errors.New("PalDefender isn't connected")
		}
		_, err := pd.DeleteBase(ctx, id)
		return err
	}
	e.BasesOK = func() bool { return s.PalDef != nil }
	v, _ := wipeEngines.LoadOrStore(s, e)
	return v.(*playerwipe.Engine)
}

// safetyBackup makes the verified, pinned data backup that character actions take before they
// change anything (and that their undo restores from). why is what the pin says.
func (s *Server) safetyBackup(why string) func(ctx context.Context) (string, string, error) {
	c := s.Control
	return func(ctx context.Context) (string, string, error) {
		b := *c.Runner.Backups
		b.Cfg.Backups.Image = "off"
		b.NoState = true // the world is what an undo needs; Warden's own data isn't
		// Names go by the second: never reuse one (an undo's safety backup must not replace
		// the backup the undo restores from).
		at := time.Now()
		for i := 0; i < 600; i++ {
			if _, err := os.Stat(filepath.Join(b.LocalDir(), backup.FileName(b.Cfg.Backups.Tag, backup.Data, at))); err != nil {
				break
			}
			at = at.Add(time.Second)
		}
		b.Now = func() time.Time { return at }
		names, err := b.MakeAll(ctx)
		if err != nil {
			return "", "", err
		}
		a, err := c.Runner.FindArchive(0, names[0])
		if err != nil {
			return "", "", err
		}
		if err := backup.Verify(a); err != nil {
			return "", "", err
		}
		// Kept past the usual pruning, so the action can still be undone.
		backup.Pin(c.Runner.Backups.LocalDir(), a.Name, why)
		return a.Name, a.Path, nil
	}
}

// panelOnly refuses requests from API keys and the Discord bot.
func panelOnly(w http.ResponseWriter, r *http.Request) bool {
	if _, bot := r.Context().Value(botKey{}).(*auth.Session); bot || (strings.HasPrefix(r.Header.Get("Authorization"), "Bearer ") && !onLocalPort(r)) {
		fail(w, http.StatusForbidden, "this is done in the panel only")
		return false
	}
	return true
}

func (s *Server) dangerRoutes(mux *http.ServeMux) {
	c := s.Control
	if c == nil || c.Runner == nil || c.Runner.Backups == nil || c.Host == nil {
		return
	}
	mux.HandleFunc("GET /api/players/danger", s.guard(auth.Admin, func(w http.ResponseWriter, r *http.Request, _ *auth.Session) {
		if !panelOnly(w, r) {
			return
		}
		uid := store.NormUID(r.URL.Query().Get("uid"))
		if uid == "" {
			fail(w, 400, "which player?")
			return
		}
		e := s.wipeEngine()
		recent := []playerwipe.Record{}
		for _, rec := range e.Records() {
			if rec.UID == uid && len(recent) < 10 {
				recent = append(recent, rec)
			}
		}
		out := map[string]any{"actions": recent, "palDefender": s.PalDef != nil}
		// No character (say, just reset): still answer, so earlier actions can be undone.
		if p, err := e.Preview(uid); err != nil {
			out["error"] = err.Error()
		} else {
			out["preview"] = p
		}
		writeJSON(w, 200, out)
	}))
	mux.HandleFunc("POST /api/players/danger", s.guard(auth.Admin, func(w http.ResponseWriter, r *http.Request, ses *auth.Session) {
		if !panelOnly(w, r) {
			return
		}
		var in playerwipe.Request
		if readJSON(r, &in) != nil {
			fail(w, 400, "bad request")
			return
		}
		in.UID = store.NormUID(in.UID)
		in.UserID = cleanText(in.UserID, 100)
		in.Reason = cleanText(in.Reason, 200)
		in.Confirm = cleanText(in.Confirm, 100)
		in.By = ses.User.Name
		e := s.wipeEngine()
		what := map[string]string{playerwipe.Reset: "reset character", playerwipe.Wipe: "full wipe"}[in.Kind]
		if in.Kind == playerwipe.Wipe {
			if p, err := e.Preview(in.UID); err == nil && p.Bases > 0 && ses.User.Role != auth.Owner {
				fail(w, 403, "this wipe removes their guild's bases too, which only the owner can do")
				return
			}
		}
		rec, err := e.Start(in)
		if err != nil {
			s.Store.Audit(ses.User.Name, what, in.UID, "refused: "+err.Error(), false)
			fail(w, 409, err.Error())
			return
		}
		writeJSON(w, 202, rec)
	}))
	mux.HandleFunc("GET /api/players/danger/action", s.guard(auth.Admin, func(w http.ResponseWriter, r *http.Request, _ *auth.Session) {
		if !panelOnly(w, r) {
			return
		}
		rec, ok := s.wipeEngine().Get(r.URL.Query().Get("id"))
		if !ok {
			fail(w, 404, "no such action")
			return
		}
		writeJSON(w, 200, rec)
	}))
	mux.HandleFunc("POST /api/players/danger/undo", s.guard(auth.Admin, func(w http.ResponseWriter, r *http.Request, ses *auth.Session) {
		if !panelOnly(w, r) {
			return
		}
		var in struct{ ID string }
		if readJSON(r, &in) != nil || in.ID == "" || len(in.ID) > 64 {
			fail(w, 400, "which action?")
			return
		}
		e := s.wipeEngine()
		if prev, ok := e.Get(in.ID); ok && prev.Bases > 0 && ses.User.Role != auth.Owner {
			fail(w, 403, "undoing this wipe brings bases back, which only the owner can do")
			return
		}
		rec, err := e.StartUndo(in.ID, ses.User.Name)
		if err != nil {
			s.Store.Audit(ses.User.Name, "undo player action", in.ID, "refused: "+err.Error(), false)
			fail(w, 409, err.Error())
			return
		}
		writeJSON(w, 202, rec)
	}))
}
