package web

import (
	"context"
	"errors"
	"fmt"
	"html"
	"log"
	"net/http"
	"path"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/palsforge/warden/internal/auth"
	"github.com/palsforge/warden/internal/servers"
)

// Hub puts several game servers behind Warden's one set of ports. The server Warden was started
// for (Main) is served at the usual addresses, unchanged; each extra server's panel is served
// under /s/<name>/. Every server keeps its own data; accounts and sign-in are
// Main's and work for all of them.
type Hub struct {
	Main          *Server
	MainData      string // where servers.json lives; each extra server's data is under servers/<name>
	MainServerDir string
	// Build starts everything for one extra server and returns its panel (set by main).
	Build func(servers.Entry) (*Server, error)
	// Restart restarts Warden (set by main). Removing a server uses it: that is what stops the
	// removed server's routines.
	Restart func()
	// Held says another Warden on this machine already looks after that server (set by main;
	// nil = not checked). Such a server is refused when added and not started at startup.
	Held func(servers.Entry) error
	// Changed is called after the list of servers changes: one was added, started, failed to
	// start or was removed (set by main before any are started; the Discord bot listens).
	Changed func()

	mu    sync.RWMutex
	units map[string]*hubUnit
	order []string // the order they were added in
	once  sync.Once
	main  http.Handler
	api0  http.Handler // the servers API as reached through Main
}

// hubUnit is one extra server: running (srv) or not (err says why).
type hubUnit struct {
	name, serverDir string
	srv             *Server
	h, pub, api     http.Handler
	err             string
}

// Prefix is the path an extra server's panel is served under, without the closing slash.
func Prefix(name string) string { return "/s/" + name }

// Add lists an extra server before it is built, as "starting".
func (h *Hub) Add(e servers.Entry) {
	h.set(&hubUnit{name: e.Name, serverDir: e.ServerDir, err: "starting"})
}

func (h *Hub) set(u *hubUnit) {
	h.mu.Lock()
	if h.units == nil {
		h.units = map[string]*hubUnit{}
	}
	if _, ok := h.units[u.name]; !ok {
		h.order = append(h.order, u.name)
	}
	h.units[u.name] = u
	h.mu.Unlock()
	h.changed()
}

func (h *Hub) drop(name string) {
	h.mu.Lock()
	delete(h.units, name)
	for i, n := range h.order {
		if n == name {
			h.order = append(h.order[:i:i], h.order[i+1:]...)
			break
		}
	}
	h.mu.Unlock()
	h.changed()
}

func (h *Hub) changed() {
	if h.Changed != nil {
		h.Changed()
	}
}

// Unit is one extra server as the rest of Warden sees it.
type Unit struct {
	Name      string
	ServerDir string
	Srv       *Server // nil while it is starting or when it could not be started
	Err       string  // why it isn't running
}

// Units lists the extra servers in the order they were added.
func (h *Hub) Units() []Unit {
	var out []Unit
	for _, u := range h.list() {
		out = append(out, Unit{Name: u.name, ServerDir: u.serverDir, Srv: u.srv, Err: u.err})
	}
	return out
}

func (h *Hub) unit(name string) *hubUnit {
	h.mu.RLock()
	defer h.mu.RUnlock()
	return h.units[name]
}

func (h *Hub) list() []*hubUnit {
	h.mu.RLock()
	defer h.mu.RUnlock()
	out := make([]*hubUnit, 0, len(h.order))
	for _, n := range h.order {
		out = append(out, h.units[n])
	}
	return out
}

// StartAll lists the extra servers and starts each one on its own, so a slow or broken one never
// holds up the others (or Warden's first server). It returns once they are listed.
func (h *Hub) StartAll(list []servers.Entry) {
	clash := servers.Clashes(h.MainServerDir, list)
	for _, e := range list {
		h.Add(e)
	}
	for _, e := range list {
		if err := clash[e.Name]; err != nil {
			log.Printf("server %q is not running: %v", e.Name, err)
			h.set(&hubUnit{name: e.Name, serverDir: e.ServerDir, err: err.Error()})
			continue
		}
		go h.Start(e)
	}
}

// Start builds one extra server and serves it. Whatever goes wrong (its folder is gone, its
// settings can't be read, a panic while starting) stays with that server: it is listed as not
// running, with the reason, and the others carry on.
func (h *Hub) Start(e servers.Entry) error {
	srv, err := h.build(e)
	if err != nil {
		log.Printf("server %q is not running: %v", e.Name, err)
		h.set(&hubUnit{name: e.Name, serverDir: e.ServerDir, err: err.Error()})
		return err
	}
	h.Serve(e, srv)
	return nil
}

func (h *Hub) build(e servers.Entry) (srv *Server, err error) {
	defer func() {
		if p := recover(); p != nil {
			srv, err = nil, fmt.Errorf("it failed while starting: %v", p)
		}
	}()
	if h.Build == nil {
		return nil, errors.New("this Warden can't start extra servers")
	}
	if _, err := servers.Check(e.ServerDir); err != nil {
		return nil, err
	}
	if h.Held != nil {
		if err := h.Held(e); err != nil {
			return nil, err
		}
	}
	return h.Build(e)
}

// Serve puts an extra server's panel under its prefix. Sign-in is shared: whatever accounts the
// panel was built with, it answers to Main's accounts, sessions and cookie from here on.
func (h *Hub) Serve(e servers.Entry, srv *Server) {
	srv.Auth, srv.Instances, srv.Base = h.Main.Auth, h.Main.Instances, Prefix(e.Name)
	srv.hub, srv.hubName = h, e.Name
	u := &hubUnit{name: e.Name, serverDir: e.ServerDir, srv: srv, h: srv.Handler(), api: secure(h.api(srv, e.Name))}
	if srv.Public != nil {
		u.pub = srv.PublicHandler()
	}
	h.set(u)
}

// splitPrefix takes /s/<name>/rest apart: name and "/rest" ("" when the closing slash is missing).
func splitPrefix(p string) (name, rest string, ok bool) {
	p, ok = strings.CutPrefix(p, "/s/")
	if !ok {
		return "", "", false
	}
	name, rest, found := strings.Cut(p, "/")
	if found {
		rest = "/" + rest
	}
	return name, rest, true
}

// isServersAPI says the path is the hub's own API (the same at the root and under every prefix).
func isServersAPI(p string) bool { return p == "/api/servers" || strings.HasPrefix(p, "/api/servers/") }

// Handler is every server's panel on one port.
func (h *Hub) Handler() http.Handler {
	h.once.Do(func() {
		h.Main.hub = h
		h.main, h.api0 = h.Main.Handler(), secure(h.api(h.Main, ""))
	})
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		name, rest, ok := splitPrefix(r.URL.Path)
		if !ok {
			if isServersAPI(r.URL.Path) {
				h.api0.ServeHTTP(w, r)
				return
			}
			h.main.ServeHTTP(w, r)
			return
		}
		u := h.unit(name)
		if u == nil {
			secure(http.NotFoundHandler()).ServeHTTP(w, r)
			return
		}
		// The address is tidied here, with the prefix on: the panel's own tidying would redirect
		// to the same path without it, which is another server's.
		if c := path.Clean(r.URL.Path); rest == "" || (c != r.URL.Path && c+"/" != r.URL.Path) {
			if rest == "" || strings.HasSuffix(r.URL.Path, "/") {
				c += "/"
			}
			if r.URL.RawQuery != "" {
				c += "?" + r.URL.RawQuery
			}
			secure(http.RedirectHandler(c, http.StatusTemporaryRedirect)).ServeHTTP(w, r)
			return
		}
		if u.srv == nil {
			secure(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { notRunning(w, rest, u) })).ServeHTTP(w, r)
			return
		}
		next := u.h
		if isServersAPI(rest) {
			next = u.api
		}
		http.StripPrefix(Prefix(name), next).ServeHTTP(w, r)
	})
}

// notRunning answers for a server that is on the list but could not be started.
func notRunning(w http.ResponseWriter, rest string, u *hubUnit) {
	msg := "This server is not running in Warden: " + u.err
	if strings.HasPrefix(rest, "/api/") {
		fail(w, http.StatusServiceUnavailable, msg)
		return
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(http.StatusServiceUnavailable)
	fmt.Fprintf(w, `<!doctype html><html lang="en"><head><meta charset="utf-8"><title>Palsforge Warden</title></head><body><h1>%s</h1><p>%s</p><p><a href="/">Back to Warden</a></p></body></html>`,
		html.EscapeString(u.name), html.EscapeString(msg))
}

// PublicHandler is the read-only status pages: Main's at the root, each extra server's (when it
// has one on) under its prefix.
func (h *Hub) PublicHandler() http.Handler {
	var main http.Handler = http.NotFoundHandler()
	if h.Main.Public != nil {
		main = h.Main.PublicHandler()
	}
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		name, rest, ok := splitPrefix(r.URL.Path)
		if !ok {
			main.ServeHTTP(w, r)
			return
		}
		u := h.unit(name)
		if u == nil || u.pub == nil {
			http.NotFound(w, r)
			return
		}
		if rest == "" {
			http.Redirect(w, r, Prefix(name)+"/", http.StatusTemporaryRedirect)
			return
		}
		http.StripPrefix(Prefix(name), u.pub).ServeHTTP(w, r)
	})
}

// Listen serves every server on Warden's three loopback ports (see Server.Listen). The status
// page port opens when Main's page is on or there are extra servers that may have one.
func (h *Hub) Listen(localAddr, adminAddr, publicAddr string) error {
	var pub http.Handler
	if h.Main.Public != nil || len(h.list()) > 0 {
		pub = h.PublicHandler()
	}
	return serve(h.Handler(), pub, localAddr, adminAddr, publicAddr)
}

// ServerInfo is one line of GET /api/servers.
type ServerInfo struct {
	Name       string `json:"name"` // "" for the server Warden was started for
	ServerName string `json:"serverName"`
	Path       string `json:"path"` // where its panel is: "/" or "/s/<name>/"
	Online     bool   `json:"online"`
	Players    int    `json:"players"`
	Error      string `json:"error,omitempty"`     // why Warden isn't running it
	Self       bool   `json:"self,omitempty"`      // the one this request was sent to
	ServerDir  string `json:"serverDir,omitempty"` // owners only
}

func (h *Hub) info(ctx context.Context, self string, withDirs bool) []ServerInfo {
	units := h.list()
	out := make([]ServerInfo, len(units)+1)
	fill := func(i *ServerInfo, s *Server) {
		st := s.status(ctx, false)
		i.Online, i.Players = st.Online, len(st.Players)
		if st.Server != nil && st.Server.ServerName != "" {
			i.ServerName = st.Server.ServerName
		}
	}
	var wg sync.WaitGroup
	out[0] = ServerInfo{Path: "/", ServerName: filepath.Base(h.MainServerDir), Self: self == "", ServerDir: h.MainServerDir}
	wg.Add(1)
	go func() { defer wg.Done(); fill(&out[0], h.Main) }()
	for n, u := range units {
		i := &out[n+1]
		*i = ServerInfo{Name: u.name, Path: Prefix(u.name) + "/", ServerName: filepath.Base(u.serverDir), Self: self == u.name, ServerDir: u.serverDir}
		if u.srv == nil {
			i.Error = "not running: " + u.err
			continue
		}
		wg.Add(1)
		go func() { defer wg.Done(); fill(i, u.srv) }()
	}
	wg.Wait()
	for i := range out {
		if !withDirs {
			out[i].ServerDir = ""
		}
	}
	return out
}

// api is the list of servers and the add and remove actions. via is the panel the request came
// through: its sign-in rules apply (they are the same accounts everywhere), and it is marked as
// "self" in the list. Changes need the role that may change Warden's settings: the owner.
func (h *Hub) api(via *Server, self string) http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /api/servers", via.guard(auth.Moderator, func(w http.ResponseWriter, r *http.Request, ses *auth.Session) {
		ctx, cancel := context.WithTimeout(r.Context(), 8*time.Second)
		defer cancel()
		writeJSON(w, 200, h.info(ctx, self, auth.Allows(ses.User.Role, auth.Owner)))
	}))
	mux.HandleFunc("POST /api/servers", via.guard(auth.Owner, func(w http.ResponseWriter, r *http.Request, ses *auth.Session) {
		var in struct {
			Name      string `json:"name"`
			ServerDir string `json:"serverDir"`
		}
		if readJSON(r, &in) != nil {
			fail(w, 400, "bad request")
			return
		}
		var e servers.Entry
		var err error
		if h.Held != nil { // an old, separate Warden still has it: not added at all
			err = h.Held(servers.Entry{Name: strings.TrimSpace(in.Name), ServerDir: strings.TrimSpace(in.ServerDir)})
		}
		if err == nil {
			e, err = servers.Add(h.MainData, h.MainServerDir, servers.Entry{Name: in.Name, ServerDir: in.ServerDir})
		}
		h.Main.Store.Audit(ses.User.Name, "add a server", cleanText(in.Name, 40), cleanText(in.ServerDir, 300), err == nil)
		if err != nil {
			fail(w, 400, err.Error())
			return
		}
		resp := map[string]any{"ok": true, "name": e.Name, "path": Prefix(e.Name) + "/", "running": true, "restarting": false}
		if err := h.Start(e); err != nil {
			// It stays on the list, shown as not running with the reason; the others carry on.
			resp["running"], resp["error"] = false, "Added, but Warden couldn't start it: "+err.Error()
		}
		writeJSON(w, 200, resp)
	}))
	mux.HandleFunc("DELETE /api/servers/{name}", via.guard(auth.Owner, func(w http.ResponseWriter, r *http.Request, ses *auth.Session) {
		// guard checks the panel's token on POSTs; a DELETE is a change too.
		if !ses.Key && (!sameOrigin(r) || r.Header.Get("X-CSRF") == "" || r.Header.Get("X-CSRF") != ses.CSRF) {
			fail(w, http.StatusForbidden, "this request didn't come from the panel; reload the page")
			return
		}
		name := r.PathValue("name")
		err := servers.Remove(h.MainData, name)
		h.Main.Store.Audit(ses.User.Name, "remove a server", cleanText(name, 40), "its data folder is kept", err == nil)
		if err != nil {
			fail(w, 400, err.Error())
			return
		}
		h.drop(name)
		kept := servers.DataDir(h.MainData, name)
		msg := "Removed from Warden. Its data folder is kept at " + kept + ", and the game server itself is left as it is."
		if h.Restart != nil {
			msg += " Warden restarts now so that server's routines stop."
		}
		writeJSON(w, 200, map[string]any{"ok": true, "kept": kept, "restarting": h.Restart != nil, "message": msg})
		if h.Restart != nil {
			go func() { time.Sleep(500 * time.Millisecond); h.Restart() }()
		}
	}))
	return mux
}
