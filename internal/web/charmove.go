package web

import (
	"net/http"
	"sync"

	"github.com/palsforge/warden/internal/auth"
	"github.com/palsforge/warden/internal/charmove"
	"github.com/palsforge/warden/internal/config"
	"github.com/palsforge/warden/internal/store"
)

// The player page's "Move character" section: an admin moves a character to another login
// (see package charmove). Admins and the owner only, in the panel only: never through an API
// key or the Discord bot, and not offered to players. A move that trades places with
// a real character needs the owner.

var moveEngines sync.Map // *Server -> *charmove.Engine

func (s *Server) moveEngine() *charmove.Engine {
	if v, ok := moveEngines.Load(s); ok {
		return v.(*charmove.Engine)
	}
	c := s.Control
	e := &charmove.Engine{
		ServerDir:    c.Cfg.ServerDir,
		SettingsPath: config.SettingsPath(c.Cfg.ServerDir),
		DataDir:      c.Runner.Backups.DataDir,
		Game:         c.Runner.Game,
		Host:         c.Host,
		Begin:        c.Runner.Begin,
		Backup:       s.safetyBackup("made before a character move (for its undo)"),
		OnDone: func(r charmove.Record) {
			what, by := "move character", r.By
			if r.UndoBy != "" { // an undo (only undos set it)
				what, by = "undo move character", r.UndoBy
			}
			detail := r.Error
			if detail == "" {
				detail = "to " + r.ToUID + ", backup " + r.Backup
			}
			s.Store.Audit(by, what, r.FromName+" ("+r.FromUID+")", detail, r.OK)
		},
	}
	v, _ := moveEngines.LoadOrStore(s, e)
	return v.(*charmove.Engine)
}

func (s *Server) moveRoutes(mux *http.ServeMux) {
	c := s.Control
	if c == nil || c.Runner == nil || c.Runner.Backups == nil || c.Host == nil {
		return
	}
	mux.HandleFunc("GET /api/players/move", s.guard(auth.Admin, func(w http.ResponseWriter, r *http.Request, _ *auth.Session) {
		if !panelOnly(w, r) {
			return
		}
		from := store.NormUID(r.URL.Query().Get("from"))
		if from == "" {
			fail(w, 400, "which player?")
			return
		}
		e := s.moveEngine()
		recent := []charmove.Record{}
		for _, rec := range e.Records() {
			if (rec.FromUID == from || rec.ToUID == from) && len(recent) < 10 {
				recent = append(recent, rec)
			}
		}
		out := map[string]any{"moves": recent}
		if to := store.NormUID(r.URL.Query().Get("to")); to != "" {
			if p, err := e.Preview(from, to); err != nil {
				out["error"] = err.Error()
			} else {
				out["preview"] = p
			}
		}
		writeJSON(w, 200, out)
	}))
	mux.HandleFunc("POST /api/players/move", s.guard(auth.Admin, func(w http.ResponseWriter, r *http.Request, ses *auth.Session) {
		if !panelOnly(w, r) {
			return
		}
		var in charmove.Request
		if readJSON(r, &in) != nil {
			fail(w, 400, "bad request")
			return
		}
		in.FromUID, in.ToUID = store.NormUID(in.FromUID), store.NormUID(in.ToUID)
		in.Reason = cleanText(in.Reason, 200)
		in.Confirm = cleanText(in.Confirm, 100)
		in.By = ses.User.Name
		e := s.moveEngine()
		if p, err := e.Preview(in.FromUID, in.ToUID); err == nil && p.Swap && ses.User.Role != auth.Owner {
			fail(w, 403, "the new login already has a character, so the two would trade places: only the owner can do that")
			return
		}
		rec, err := e.Start(in)
		if err != nil {
			s.Store.Audit(ses.User.Name, "move character", in.FromUID, "refused: "+err.Error(), false)
			fail(w, 409, err.Error())
			return
		}
		writeJSON(w, 202, rec)
	}))
	mux.HandleFunc("GET /api/players/move/action", s.guard(auth.Admin, func(w http.ResponseWriter, r *http.Request, _ *auth.Session) {
		if !panelOnly(w, r) {
			return
		}
		rec, ok := s.moveEngine().Get(r.URL.Query().Get("id"))
		if !ok {
			fail(w, 404, "no such move")
			return
		}
		writeJSON(w, 200, rec)
	}))
	mux.HandleFunc("POST /api/players/move/undo", s.guard(auth.Admin, func(w http.ResponseWriter, r *http.Request, ses *auth.Session) {
		if !panelOnly(w, r) {
			return
		}
		var in struct{ ID string }
		if readJSON(r, &in) != nil || in.ID == "" || len(in.ID) > 64 {
			fail(w, 400, "which move?")
			return
		}
		e := s.moveEngine()
		if prev, ok := e.Get(in.ID); ok && prev.Swap && ses.User.Role != auth.Owner {
			fail(w, 403, "this move traded places with another character, so only the owner can undo it")
			return
		}
		rec, err := e.StartUndo(in.ID, ses.User.Name)
		if err != nil {
			s.Store.Audit(ses.User.Name, "undo move character", in.ID, "refused: "+err.Error(), false)
			fail(w, 409, err.Error())
			return
		}
		writeJSON(w, 202, rec)
	}))
}
