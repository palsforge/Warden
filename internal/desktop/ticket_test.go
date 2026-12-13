package desktop

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

const sid1 = "S-1-5-21-1111111111-2222222222-3333333333-1001"
const sid2 = "S-1-5-21-1111111111-2222222222-3333333333-1002"

type auditLine struct {
	who, detail string
	ok          bool
}

func newTickets(t *testing.T) (*Tickets, *[]auditLine, *time.Time) {
	t.Helper()
	data := t.TempDir()
	var l Links
	if err := l.Set(sid1, `PC\moss`, "moss"); err != nil {
		t.Fatal(err)
	}
	l.Set(sid2, `PC\guest`, "gone")
	if err := l.Save(data); err != nil {
		t.Fatal(err)
	}
	now := time.Date(2026, 11, 25, 12, 0, 0, 0, time.UTC)
	var audit []auditLine
	tk := &Tickets{
		DataDir: data,
		Account: func(n string) bool { return n == "moss" },
		Audit:   func(who, action, target, detail string, ok bool) { audit = append(audit, auditLine{who, detail, ok}) },
		Now:     func() time.Time { return now },
	}
	return tk, &audit, &now
}

func issue(t *testing.T, tk *Tickets, sid string) string {
	t.Helper()
	ok, err := tk.Issue(sid)
	if err != nil || !ok {
		t.Fatalf("issue: %v %v", ok, err)
	}
	tok, err := ReadTicket(tk.DataDir, sid)
	if err != nil {
		t.Fatal(err)
	}
	return tok
}

func TestTicketIsSingleUse(t *testing.T) {
	tk, audit, _ := newTickets(t)
	tok := issue(t, tk, sid1)
	acc, err := tk.Redeem(tok, true)
	if err != nil || acc != "moss" {
		t.Fatalf("first use signs in the linked account: %q %v", acc, err)
	}
	if _, err := tk.Redeem(tok, true); !errors.Is(err, ErrNoTicket) {
		t.Fatalf("second use must fail, got %v", err)
	}
	if _, err := os.Stat(filepath.Join(UserDir(tk.DataDir, sid1), TicketFile)); !os.IsNotExist(err) {
		t.Fatal("a used ticket's file is deleted")
	}
	if len(*audit) != 2 || !(*audit)[0].ok || (*audit)[0].who != "moss" || (*audit)[0].detail != "signed in from the desktop app" || (*audit)[1].ok {
		t.Fatalf("both the sign-in and the refusal are audited: %+v", *audit)
	}
}

func TestTicketExpires(t *testing.T) {
	tk, audit, now := newTickets(t)
	tok := issue(t, tk, sid1)
	*now = now.Add(59 * time.Second)
	tok2 := issue(t, tk, sid1) // a newer ticket replaces the old one
	if _, err := tk.Redeem(tok, true); !errors.Is(err, ErrNoTicket) {
		t.Fatalf("an older ticket stops working when a new one is issued, got %v", err)
	}
	*now = now.Add(TicketLife)
	if _, err := tk.Redeem(tok2, true); err == nil {
		t.Fatal("a ticket older than 60 seconds must fail")
	}
	if l := (*audit)[len(*audit)-1]; l.ok || !strings.Contains(l.detail, "refused") {
		t.Fatalf("an expired ticket is audited as refused: %+v", l)
	}
	// Exactly at the edge: an unexpired ticket redeemed after its life runs out is refused even
	// before any sweep.
	tok3 := issue(t, tk, sid1)
	tk.mu.Lock()
	for h, x := range tk.live {
		x.expires = now.Add(-time.Nanosecond)
		tk.live[h] = x
	}
	tk.mu.Unlock()
	if _, err := tk.Redeem(tok3, true); err == nil {
		t.Fatal("expired means refused")
	}
}

func TestTicketOnlyFromThisMachine(t *testing.T) {
	tk, audit, _ := newTickets(t)
	tok := issue(t, tk, sid1)
	if _, err := tk.Redeem(tok, false); !errors.Is(err, ErrNotLocal) {
		t.Fatalf("a forwarded or remote request is refused, got %v", err)
	}
	if _, err := tk.Redeem(tok, true); err == nil {
		t.Fatal("a ticket that was presented remotely has leaked and is burned")
	}
	if l := (*audit)[0]; l.ok || l.who != "moss" || !strings.Contains(l.detail, "not a direct connection") {
		t.Fatalf("the remote attempt is audited: %+v", l)
	}
}

func TestTicketNeedsALinkedOwnerOrAdmin(t *testing.T) {
	tk, _, _ := newTickets(t)
	if ok, err := tk.Issue(sid2); ok || err != nil {
		t.Fatalf("a link to an account that isn't an owner/admin (or is gone) gets no ticket: %v %v", ok, err)
	}
	if ok, err := tk.Issue("S-1-5-21-9-9-9-9"); ok || err != nil {
		t.Fatalf("an unlinked user gets no ticket: %v %v", ok, err)
	}
	for _, bad := range []string{"", `..\..\Windows`, "S-1-5-21-1/../x", "S-1"} {
		if ok, err := tk.Issue(bad); ok || err == nil {
			t.Fatalf("%q isn't a SID and must be refused", bad)
		}
	}
	tok := issue(t, tk, sid1)
	tk.Account = func(string) bool { return false } // demoted or removed since
	if _, err := tk.Redeem(tok, true); err == nil {
		t.Fatal("an account that lost its role can't redeem")
	}
	if _, err := tk.Redeem("", true); !errors.Is(err, ErrNoTicket) {
		t.Fatal("an empty ticket is refused")
	}
}

func TestTicketProtectsTheFolderFirst(t *testing.T) {
	tk, _, _ := newTickets(t)
	var protected []string
	tk.Protect = func(dir, sid string) error { protected = append(protected, sid); return nil }
	issue(t, tk, sid1)
	if len(protected) != 1 || protected[0] != sid1 {
		t.Fatalf("the user's folder is restricted before the ticket is written: %v", protected)
	}
	tk.Protect = func(string, string) error { return errors.New("icacls failed") }
	os.Remove(filepath.Join(UserDir(tk.DataDir, sid1), TicketFile))
	if ok, err := tk.Issue(sid1); ok || err == nil {
		t.Fatal("no ticket is written into a folder that couldn't be restricted")
	}
	if _, err := ReadTicket(tk.DataDir, sid1); err == nil {
		t.Fatal("no ticket file after a failed restriction")
	}
}

func TestLocalURL(t *testing.T) {
	if (&Tickets{}).LocalURL() != "" || (&Tickets{Local: "127.0.0.1:8282"}).LocalURL() != "http://127.0.0.1:8282/" {
		t.Fatal("LocalURL")
	}
}
