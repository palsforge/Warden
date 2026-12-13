package desktop

import (
	"context"
	"errors"
	"log"
	"net/url"
	"time"
)

// App is the desktop side of one Warden instance: the window and the tray.
type App struct {
	Name     string   // the instance name ("" = the main Warden)
	DataDir  string   // the service's data folder (where it writes this user's endpoint and tickets)
	Default  Endpoint // the ports to try when the service hasn't written this user's endpoint
	TaskName string   // the scheduled task that runs the service
	Exe      string   // warden.exe, to start the window from the tray
	DataArg  string   // -data as given on the command line ("" = the default), passed on to the window
	SID      string   // this Windows user (set by the Windows code; tests set it)
}

// ErrNotRunning means the background service isn't running and wasn't started.
var ErrNotRunning = errors.New("Warden's background service isn't running")

// endpoint is where this user's Warden is, as far as anyone can tell right now.
func (a *App) endpoint() Endpoint { return Discover(a.DataDir, a.SID, a.Default) }

func (a *App) client() *Client { return &Client{Base: "http://" + a.endpoint().Local} }

// WaitUp waits up to d for the service to answer on its local port.
func (a *App) WaitUp(ctx context.Context, d time.Duration) bool {
	end := time.Now().Add(d)
	for {
		c, cancel := context.WithTimeout(ctx, 3*time.Second)
		up := a.client().Up(c)
		cancel()
		if up {
			return true
		}
		if time.Now().After(end) || ctx.Err() != nil {
			return false
		}
		select {
		case <-ctx.Done():
			return false
		case <-time.After(time.Second):
		}
	}
}

// StartURL is the first page the window opens: the administration port with a fresh desktop
// ticket when this Windows user is linked to an account, otherwise the local panel (this machine,
// the owner, no sign-in: the same as before there were accounts).
func (a *App) StartURL(ctx context.Context) string {
	ep := a.endpoint()
	local := "http://" + ep.Local + "/"
	if ep.Admin == "" || a.SID == "" {
		return local
	}
	c := &Client{Base: "http://" + ep.Local}
	ok, err := c.RequestTicket(ctx, a.SID)
	if err != nil {
		log.Printf("desktop: no ticket (%v); opening the local panel", err)
		return local
	}
	if !ok {
		return local // this Windows user isn't linked to an account
	}
	tok, err := ReadTicket(a.DataDir, a.SID)
	if err != nil {
		log.Printf("desktop: couldn't read the ticket (%v); opening the local panel", err)
		return local
	}
	return "http://" + ep.Admin + "/desktop/enter?t=" + url.QueryEscape(tok)
}
