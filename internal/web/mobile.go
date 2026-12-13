package web

import (
	"bytes"
	"context"
	"encoding/base64"
	"errors"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"

	"rsc.io/qr"

	"github.com/palsforge/warden/internal/auth"
)

// MobileAPIVersion is the version of the phone app's contract. It goes up
// only when a change would break an app built for the previous version.
const MobileAPIVersion = 1

// mobileRoute is one panel route a paired phone may call. Min is the route's own role check
// (the test keeps the two in step); Needs says what the server must have for it to exist.
type mobileRoute struct {
	Method, Path, Min, Feature, Needs string
}

// mobileRoutes is everything a phone token can reach. Anything not listed (accounts, API keys,
// pairing, files, restores, downloads, worlds, Warden's own settings) answers 403 to a phone,
// whatever the account's role: those stay in the panel.
var mobileRoutes = []mobileRoute{
	{"GET", "/api/mobile/info", auth.Moderator, "", ""},
	{"POST", "/api/mobile/unpair", auth.Moderator, "", ""},
	{"GET", "/api/status", auth.Moderator, "status", ""},
	{"GET", "/api/history", auth.Moderator, "history", ""},
	{"GET", "/api/audit", auth.Moderator, "activity", ""},
	{"GET", "/api/roster", auth.Moderator, "players", ""},
	{"POST", "/api/action/announce", auth.Moderator, "announce", ""},
	{"POST", "/api/action/kick", auth.Moderator, "kick", ""},
	{"POST", "/api/action/message", auth.Moderator, "message", "paldefender"},
	{"POST", "/api/action/ban", auth.Admin, "ban", ""},
	{"POST", "/api/action/unban", auth.Admin, "unban", ""},
	{"POST", "/api/action/save", auth.Admin, "save", ""},
	{"POST", "/api/action/shutdown", auth.Admin, "shutdown", ""},
	{"GET", "/api/server", auth.Moderator, "server", "control"},
	{"GET", "/api/events", auth.Moderator, "events", "control"},
	{"GET", "/api/bans", auth.Moderator, "bans", "control"},
	{"GET", "/api/backups", auth.Moderator, "backups", "control"},
	{"POST", "/api/backups/now", auth.Admin, "backups.now", "control"},
	{"POST", "/api/server/start", auth.Admin, "server.start", "control"},
	{"POST", "/api/server/stop", auth.Admin, "server.stop", "control"},
	{"POST", "/api/server/restart", auth.Admin, "server.restart", "control"},
	{"GET", "/api/logs", auth.Admin, "logs", "control"},
	{"GET", "/api/game-settings", auth.Admin, "gameSettings", "control"},
	{"POST", "/api/game-settings/plan", auth.Admin, "gameSettings.change", "control"},
	{"POST", "/api/game-settings/apply", auth.Admin, "gameSettings.change", "control"},
	{"GET", "/api/mods", auth.Admin, "mods", "mods"},
}

func mobileRouteFor(r *http.Request) (mobileRoute, bool) {
	for _, m := range mobileRoutes {
		if m.Method == r.Method && m.Path == r.URL.Path {
			return m, true
		}
	}
	return mobileRoute{}, false
}

func (s *Server) has(needs string) bool {
	switch needs {
	case "control":
		return s.Control != nil
	case "mods":
		return s.Control != nil && s.Control.Runner != nil && s.Control.Runner.Mods != nil
	case "paldefender":
		return s.PalDef != nil
	}
	return true
}

// features is what this role may use on this server, by name.
func (s *Server) features(role string) []string {
	out, seen := []string{}, map[string]bool{}
	for _, m := range mobileRoutes {
		if m.Feature == "" || seen[m.Feature] || !auth.Allows(role, m.Min) || !s.has(m.Needs) {
			continue
		}
		seen[m.Feature] = true
		out = append(out, m.Feature)
	}
	return out
}

// phoneGuard handles a request carrying a phone token: the token must be live, the route must be
// one a phone may use, and the account's role must allow it. No cookie, so no CSRF.
func (s *Server) phoneGuard(w http.ResponseWriter, r *http.Request, tok, min string, h func(http.ResponseWriter, *http.Request, *auth.Session)) {
	ses := s.Auth.MobileSession(tok)
	if ses == nil {
		writeJSON(w, http.StatusUnauthorized, map[string]any{"error": "this phone isn't paired any more (revoked, or its account was removed); pair it again", "pair": true})
		return
	}
	if _, ok := mobileRouteFor(r); !ok {
		fail(w, http.StatusForbidden, "the phone app can't use this part of the panel; open the panel in a browser")
		return
	}
	if !auth.Allows(ses.User.Role, min) {
		fail(w, http.StatusForbidden, "your role can't do that")
		return
	}
	h(w, r, ses)
}

// serverName is the game server's own name, for the phone's list of servers.
func (s *Server) serverName(ctx context.Context) string {
	if st := s.status(ctx, false); st.Server != nil && st.Server.ServerName != "" {
		return st.Server.ServerName
	}
	return "Palworld server"
}

// pairBase is the address a phone uses to reach this Warden: the Tailscale address this request
// came through, or (on the server machine itself) the one `warden remote on` saved. "" = none yet.
func (s *Server) pairBase(r *http.Request) string {
	if !onLocalPort(r) {
		h := strings.ToLower(r.Host)
		if hh := strings.Split(h, ":")[0]; strings.HasSuffix(strings.TrimSuffix(hh, "."), ".ts.net") {
			return "https://" + r.Host
		}
	}
	if s.Settings != nil && s.Settings.DataDir != "" {
		return RemoteURL(s.Settings.DataDir)
	}
	return ""
}

// RemoteURL is the Tailscale address `warden remote on` saved in dataDir, or "".
func RemoteURL(dataDir string) string {
	b, err := os.ReadFile(filepath.Join(dataDir, "remote-url.txt"))
	if err != nil {
		return ""
	}
	u := strings.TrimRight(strings.TrimSpace(string(b)), "/")
	if p, err := url.Parse(u); err != nil || p.Scheme != "https" || p.Host == "" {
		return ""
	}
	return u
}

// PairLink is what the QR code holds: the app opens it and pairs without typing.
func PairLink(base, code string) string {
	return "warden://pair?u=" + url.QueryEscape(base) + "&c=" + url.QueryEscape(code)
}

// qrDataURI draws text as a QR code image the panel can show (img-src allows data:).
func qrDataURI(text string) string {
	c, err := qr.Encode(text, qr.M)
	if err != nil {
		return ""
	}
	c.Scale = 6
	var b bytes.Buffer
	b.WriteString("data:image/png;base64,")
	b.WriteString(base64.StdEncoding.EncodeToString(c.PNG()))
	return b.String()
}

// PhoneAppOn says whether the phone-pairing feature is switched on. It is OFF unless
// WARDEN_PHONE_APP=1: the phone app is not released yet, so nothing about pairing is reachable,
// shown in the panel or listed in the help until someone turns it on.
func PhoneAppOn() bool { return os.Getenv("WARDEN_PHONE_APP") == "1" }

func (s *Server) phoneRoutes(mux *http.ServeMux) {
	if !PhoneAppOn() {
		return
	}
	// Pairing: the one mobile route with no session. The code is the proof; wrong codes are
	// limited (auth.Pair) and audited.
	mux.HandleFunc("POST /api/mobile/pair", func(w http.ResponseWriter, r *http.Request) {
		var in struct {
			Code       string `json:"code"`
			DeviceName string `json:"device_name"`
		}
		if !sameOrigin(r) || readJSON(r, &in) != nil {
			fail(w, 400, "bad request")
			return
		}
		device := auth.CleanDevice(in.DeviceName)
		tok, u, err := s.Auth.Pair(in.Code, device, clientAddr(r))
		switch {
		case errors.Is(err, auth.ErrPairLocked):
			fail(w, http.StatusTooManyRequests, err.Error())
			return
		case errors.Is(err, auth.ErrBadCode):
			s.Store.Audit("(phone pairing)", "pair phone", device, "wrong, used or expired code", false)
			fail(w, 400, err.Error())
			return
		case err != nil:
			fail(w, 500, "pairing failed")
			return
		}
		s.Store.Audit(u.Name, "pair phone", device, "", true)
		writeJSON(w, 200, map[string]any{"token": tok, "server_name": s.serverName(r.Context()), "user": u.Name, "role": u.Role, "api_version": MobileAPIVersion})
	})
	mux.HandleFunc("GET /api/mobile/info", s.guard(auth.Moderator, func(w http.ResponseWriter, r *http.Request, ses *auth.Session) {
		user := ses.User.Name
		if ses.Account != "" {
			user = ses.Account
		}
		writeJSON(w, 200, map[string]any{"server_name": s.serverName(r.Context()), "warden_version": s.Version, "api_version": MobileAPIVersion,
			"user": user, "role": ses.User.Role, "device": ses.Phone, "features": s.features(ses.User.Role)})
	}))
	mux.HandleFunc("POST /api/mobile/unpair", s.guard(auth.Moderator, func(w http.ResponseWriter, r *http.Request, ses *auth.Session) {
		if ses.PhoneID == 0 {
			fail(w, 400, "only a paired phone can unpair itself")
			return
		}
		err := s.Auth.RevokePhone(ses.PhoneID)
		s.Store.Audit(ses.User.Name, "unpair phone", ses.Phone, "from the phone", err == nil)
		if err != nil {
			fail(w, 400, err.Error())
			return
		}
		writeJSON(w, 200, map[string]bool{"ok": true})
	}))

	// The panel's Phones section. Only people signed in to the panel (or at the server machine):
	// never an API key, the Discord bot or a phone.
	person := func(w http.ResponseWriter, ses *auth.Session) bool {
		if ses.Key {
			fail(w, http.StatusForbidden, "pair phones from the panel")
			return false
		}
		return true
	}
	mux.HandleFunc("POST /api/mobile/pair-code", s.guard(auth.Admin, func(w http.ResponseWriter, r *http.Request, ses *auth.Session) {
		if !person(w, ses) {
			return
		}
		local := onLocalPort(r)
		code, exp, err := s.Auth.NewPairCode(ses.User.Name, local, ses.User.Name)
		s.Store.Audit(ses.User.Name, "make phone pairing code", "", "valid 10 minutes", err == nil)
		if err != nil {
			fail(w, 400, err.Error())
			return
		}
		out := map[string]any{"code": code, "expires": exp.Unix(), "url": "", "link": "", "qr": ""}
		if base := s.pairBase(r); base != "" {
			link := PairLink(base, code)
			out["url"], out["link"], out["qr"] = base, link, qrDataURI(link)
		}
		writeJSON(w, 200, out)
	}))
	mine := func(ses *auth.Session, p auth.Phone) bool {
		if ses.User.Role == auth.Owner {
			return true
		}
		return !p.Local && p.User == ses.User.Name
	}
	mux.HandleFunc("GET /api/mobile/devices", s.guard(auth.Admin, func(w http.ResponseWriter, r *http.Request, ses *auth.Session) {
		if !person(w, ses) {
			return
		}
		ps, err := s.Auth.Phones()
		if err != nil {
			fail(w, 500, "unavailable")
			return
		}
		out := []auth.Phone{}
		for _, p := range ps {
			if mine(ses, p) {
				out = append(out, p)
			}
		}
		writeJSON(w, 200, out)
	}))
	mux.HandleFunc("POST /api/mobile/devices/revoke", s.guard(auth.Admin, func(w http.ResponseWriter, r *http.Request, ses *auth.Session) {
		if !person(w, ses) {
			return
		}
		var in struct {
			ID int64 `json:"id"`
		}
		if readJSON(r, &in) != nil {
			fail(w, 400, "bad request")
			return
		}
		p, err := s.Auth.PhoneByID(in.ID)
		if err != nil || !mine(ses, p) {
			fail(w, 404, "no such phone")
			return
		}
		err = s.Auth.RevokePhone(in.ID)
		s.Store.Audit(ses.User.Name, "revoke phone", p.Device+" ("+p.User+")", "", err == nil)
		if err != nil {
			fail(w, 400, err.Error())
			return
		}
		writeJSON(w, 200, map[string]bool{"ok": true})
	}))
}
