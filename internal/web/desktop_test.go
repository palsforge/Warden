package web

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/palsforge/warden/internal/auth"
	"github.com/palsforge/warden/internal/desktop"
	"github.com/palsforge/warden/internal/store"
)

const testSID = "S-1-5-21-1111111111-2222222222-3333333333-1001"

func TestDesktopTicketSignsInTheLinkedAccount(t *testing.T) {
	data := t.TempDir()
	st, _ := store.Open(t.TempDir())
	au, _ := auth.New(st.DB)
	au.AddUser("moss", "correct horse battery", auth.Owner)
	var l desktop.Links
	l.Set(testSID, `PC\moss`, "moss")
	l.Save(data)
	fg := &fakeGame{}
	s := &Server{Game: fg.start(t), Store: st, Auth: au, Version: "test"}
	s.Desktop = &desktop.Tickets{DataDir: data, Account: au.CanUseDesktop, Audit: st.Audit, Local: "127.0.0.1:8282"}
	local := httptest.NewServer(localOnly(s.Handler()))
	admin := httptest.NewServer(s.Handler())
	t.Cleanup(local.Close)
	t.Cleanup(admin.Close)
	noFollow := &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}

	issue := func(base string) (int, string) {
		b, _ := json.Marshal(map[string]string{"sid": testSID})
		resp, err := http.Post(base+"/api/desktop/ticket", "application/json", bytes.NewReader(b))
		if err != nil {
			t.Fatal(err)
		}
		resp.Body.Close()
		if resp.StatusCode != 200 {
			return resp.StatusCode, ""
		}
		tok, err := desktop.ReadTicket(data, testSID)
		if err != nil {
			t.Fatal(err)
		}
		return 200, tok
	}
	enter := func(tok string, forwarded bool) *http.Response {
		req, _ := http.NewRequest("GET", admin.URL+"/desktop/enter?t="+tok, nil)
		if forwarded {
			req.Header.Set("X-Forwarded-For", "100.64.0.9")
			req.Header.Set("Tailscale-User-Login", "someone@example.com")
		}
		resp, err := noFollow.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		resp.Body.Close()
		return resp
	}

	if code, _ := issue(admin.URL); code != 404 {
		t.Fatalf("tickets are only issued on the local port, got %d", code)
	}
	_, tok := issue(local.URL)
	if resp := enter(tok, true); len(resp.Cookies()) != 0 || resp.Header.Get("Location") != "/" {
		t.Fatal("a ticket forwarded by tailscale serve must never sign in (nor be sent to the local panel)")
	}
	if resp := enter(tok, false); len(resp.Cookies()) != 0 {
		t.Fatal("a ticket presented from elsewhere is burned")
	}

	_, tok = issue(local.URL)
	resp := enter(tok, false)
	if resp.StatusCode != http.StatusSeeOther || len(resp.Cookies()) != 1 || resp.Header.Get("Location") != "/" {
		t.Fatalf("a fresh ticket from this machine signs in: %d %v", resp.StatusCode, resp.Header)
	}
	req, _ := http.NewRequest("GET", admin.URL+"/api/me", nil)
	req.AddCookie(resp.Cookies()[0])
	r2, _ := http.DefaultClient.Do(req)
	var me struct {
		User  struct{ Name, Role string }
		Local bool
	}
	json.NewDecoder(r2.Body).Decode(&me)
	r2.Body.Close()
	if me.User.Name != "moss" || me.User.Role != auth.Owner || me.Local {
		t.Fatalf("the window is signed in as the linked account on the admin port: %+v", me)
	}
	if again := enter(tok, false); len(again.Cookies()) != 0 || again.Header.Get("Location") != "http://127.0.0.1:8282/" {
		t.Fatal("a used ticket doesn't work twice; on this machine the window goes to the local panel")
	}

	var n int
	st.DB.QueryRow(`SELECT COUNT(*) FROM audit WHERE who='moss' AND action='sign in' AND detail='signed in from the desktop app' AND ok=1`).Scan(&n)
	if n != 1 {
		t.Fatalf("the desktop sign-in is audited once, got %d", n)
	}
	var refused int
	st.DB.QueryRow(`SELECT COUNT(*) FROM audit WHERE action='sign in' AND ok=0 AND detail LIKE 'desktop app sign-in refused%'`).Scan(&refused)
	if refused != 3 {
		t.Fatalf("refused desktop tickets are audited, got %d", refused)
	}

	// A moderator account can't be the desktop app's account.
	au.AddUser("fern", "correct horse battery", auth.Moderator)
	l.Set(testSID, `PC\moss`, "fern")
	l.Save(data)
	if ok, err := s.Desktop.Issue(testSID); ok || err != nil {
		t.Fatalf("no ticket for a moderator: %v %v", ok, err)
	}
}
