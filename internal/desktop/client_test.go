package desktop

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
)

// fakePanel stands in for the service's local port.
type fakePanel struct {
	csrf     string
	posts    []string
	ticketOK bool
	data     string
	refuse   string
}

func (f *fakePanel) start(t *testing.T) string {
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.Method + " " + r.URL.Path {
		case "GET /api/me":
			fmt.Fprintf(w, `{"user":{"name":"owner","role":"owner"},"csrf":%q,"local":true}`, f.csrf)
		case "GET /api/status":
			fmt.Fprint(w, `{"online":true,"server":{"servername":"Moss Island"},"metrics":{"currentplayernum":2,"maxplayernum":32},"players":[{"name":"a"},{"name":"b"}]}`)
		case "POST /api/desktop/ticket":
			var in struct{ SID string }
			json.NewDecoder(r.Body).Decode(&in)
			if f.ticketOK {
				os.MkdirAll(UserDir(f.data, in.SID), 0o700)
				os.WriteFile(UserDir(f.data, in.SID)+"/"+TicketFile, []byte(strings.Repeat("ab", 32)), 0o600)
			}
			fmt.Fprintf(w, `{"ticket":%v}`, f.ticketOK)
		default:
			if r.Method == "POST" {
				if r.Header.Get("X-CSRF") != f.csrf {
					w.WriteHeader(403)
					fmt.Fprint(w, `{"error":"reload the page"}`)
					return
				}
				if f.refuse != "" {
					w.WriteHeader(409)
					fmt.Fprintf(w, `{"error":%q}`, f.refuse)
					return
				}
				f.posts = append(f.posts, r.URL.Path)
				w.WriteHeader(202)
				return
			}
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(ts.Close)
	return strings.TrimPrefix(ts.URL, "http://")
}

func TestClientPostUsesCSRFAndRetriesAfterRestart(t *testing.T) {
	f := &fakePanel{csrf: "one"}
	c := &Client{Base: "http://" + f.start(t)}
	ctx := context.Background()
	if !c.Up(ctx) {
		t.Fatal("up")
	}
	if err := c.Post(ctx, "/api/server/restart", map[string]int{"minutes": 1}); err != nil || len(f.posts) != 1 {
		t.Fatalf("post: %v %v", err, f.posts)
	}
	f.csrf = "two" // Warden restarted: the old token is refused once, then fetched again
	if err := c.Post(ctx, "/api/backups/now", nil); err != nil || len(f.posts) != 2 {
		t.Fatalf("retry with a fresh token: %v %v", err, f.posts)
	}
	f.refuse = "busy with a backup"
	if err := c.Post(ctx, "/api/backups/now", nil); err == nil || err.Error() != "busy with a backup" {
		t.Fatalf("the panel's own message comes back: %v", err)
	}
	s, err := c.Status(ctx)
	if err != nil || !s.Online || len(s.Players) != 2 || s.Server.Name != "Moss Island" {
		t.Fatalf("status: %+v %v", s, err)
	}
	if (&Client{Base: "http://127.0.0.1:1"}).Up(ctx) {
		t.Fatal("nothing listening is not up")
	}
}

func TestStartURL(t *testing.T) {
	f := &fakePanel{csrf: "x", data: t.TempDir()}
	addr := f.start(t)
	a := &App{DataDir: f.data, SID: sid1, Default: Endpoint{Local: addr, Admin: "127.0.0.1:9"}}
	ctx := context.Background()
	if got := a.StartURL(ctx); got != "http://"+addr+"/" {
		t.Fatalf("not linked: the local panel, got %s", got)
	}
	f.ticketOK = true
	if got := a.StartURL(ctx); got != "http://127.0.0.1:9/desktop/enter?t="+strings.Repeat("ab", 32) {
		t.Fatalf("linked: the admin port with the ticket, got %s", got)
	}
	a.Default.Admin = ""
	if got := a.StartURL(ctx); got != "http://"+addr+"/" {
		t.Fatalf("no admin port known: the local panel, got %s", got)
	}
}

func TestDescribe(t *testing.T) {
	k, tip, line := Describe(nil, errors.New("refused"), false)
	if k != KindUnknown || line != "Warden isn't running" || !strings.Contains(tip, "isn't answering") {
		t.Errorf("down service: %v %q %q", k, tip, line)
	}
	var s Status
	json.Unmarshal([]byte(`{"online":true,"server":{"servername":"Moss Island"},"metrics":{"currentplayernum":3,"maxplayernum":32},"players":[{},{},{}]}`), &s)
	if k, tip, _ := Describe(&s, nil, false); k != KindUp || tip != "Moss Island: Online, 3/32 players" {
		t.Errorf("up: %v %q", k, tip)
	}
	if k, _, _ := Describe(&s, nil, true); k != KindUp {
		t.Error("online wins over a restart that hasn't taken it down yet")
	}
	off := Status{}
	if k, tip, _ := Describe(&off, nil, true); k != KindBusy || tip != "the server: Restarting…" {
		t.Errorf("restarting: %v %q", k, tip)
	}
	if k, _, line := Describe(&Status{Paused: true}, nil, false); k != KindBusy || !strings.Contains(line, "Paused") {
		t.Error("paused")
	}
	if k, _, line := Describe(&Status{Stopped: true}, nil, false); k != KindDown || line != "Stopped" {
		t.Error("stopped")
	}
	if k, _, line := Describe(&off, nil, false); k != KindDown || line != "Down" {
		t.Error("down")
	}
	one := Status{Online: true, Players: make([]struct {
		Name string `json:"name"`
	}, 1)}
	if _, _, line := Describe(&one, nil, false); line != "Online, 1 player" {
		t.Errorf("no metrics: %q", line)
	}
	long := Status{Online: true}
	json.Unmarshal([]byte(`{"online":true,"server":{"servername":"`+strings.Repeat("x", 300)+`"}}`), &long)
	if _, tip, _ := Describe(&long, nil, false); len([]rune(tip)) > 127 {
		t.Errorf("a tooltip holds 127 characters, got %d", len([]rune(tip)))
	}
	for _, k := range []Kind{KindUnknown, KindUp, KindBusy, KindDown} {
		if b := TrayIcon(k); len(b) < 100 || b[2] != 1 {
			t.Errorf("tray icon %d isn't an .ico", k)
		}
	}
}
