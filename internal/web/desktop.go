package web

import (
	"net/http"
	"time"

	"github.com/palsforge/warden/internal/auth"
)

// DesktopTickets is the desktop app's one-time sign-in (package desktop): issued on the local port
// for a Windows user, redeemed on the administration port by a direct loopback connection.
type DesktopTickets interface {
	Issue(sid string) (bool, error)
	Redeem(token string, local bool) (string, error)
	LocalURL() string // the local panel, where a refused window on this machine is sent
}

// desktopRoutes adds the desktop app's sign-in. Without s.Desktop the routes answer 404, which the
// app takes as "open the local panel".
func (s *Server) desktopRoutes(mux *http.ServeMux) {
	// The app asks for a ticket for its own Windows user. Only on the local port (this machine);
	// the ticket goes into a file only that Windows user can read, never into the response.
	mux.HandleFunc("POST /api/desktop/ticket", func(w http.ResponseWriter, r *http.Request) {
		if s.Desktop == nil || !onLocalPort(r) {
			http.NotFound(w, r)
			return
		}
		var in struct {
			SID string `json:"sid"`
		}
		if !sameOrigin(r) || readJSON(r, &in) != nil {
			fail(w, 400, "bad request")
			return
		}
		ok, err := s.Desktop.Issue(in.SID)
		if err != nil {
			fail(w, 500, err.Error())
			return
		}
		writeJSON(w, 200, map[string]bool{"ticket": ok})
	})
	// The window opens this with the ticket; it becomes a normal signed-in session for the linked
	// account. Refused unless the connection comes straight from this machine (tailscale serve's
	// forwarded requests carry headers that isLocal rejects).
	mux.HandleFunc("GET /desktop/enter", func(w http.ResponseWriter, r *http.Request) {
		if s.Desktop == nil || onLocalPort(r) {
			http.Redirect(w, r, s.Base+"/", http.StatusSeeOther) // the local port is the owner already
			return
		}
		w.Header().Set("Cache-Control", "no-store")
		account, err := s.Desktop.Redeem(r.URL.Query().Get("t"), isLocal(r))
		if err == nil {
			var tok string
			if tok, _, err = s.Auth.DesktopSession(account); err == nil {
				http.SetCookie(w, &http.Cookie{Name: s.cookieName(), Value: tok, Path: "/", HttpOnly: true,
					SameSite: http.SameSiteStrictMode, MaxAge: int(auth.SessionLife / time.Second)})
				http.Redirect(w, r, s.Base+"/", http.StatusSeeOther)
				return
			}
			s.Store.Audit(account, "sign in", "", "desktop app sign-in failed: "+err.Error(), false)
		}
		if u := s.Desktop.LocalURL(); u != "" && isLocal(r) {
			http.Redirect(w, r, u, http.StatusSeeOther) // on this machine: the owner's panel
			return
		}
		http.Redirect(w, r, s.Base+"/", http.StatusSeeOther) // the sign-in page
	})
}
