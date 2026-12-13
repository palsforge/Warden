// Package desktop is Warden's Windows desktop app: the panel in its own window (WebView2), a tray
// icon, the Start-menu and desktop shortcuts, and the one-time tickets that sign the person at the
// server machine in without a password.
//
// The background service (the SYSTEM scheduled task) and the desktop app are separate processes.
// The app only talks to the service's loopback ports; closing it never stops the service.
//
// A desktop ticket works like this. `warden install-desktop` links a Windows user (by SID) to a
// Warden owner or admin account in desktop.json, in Warden's data folder (SYSTEM and
// Administrators only). When the app starts it asks the service, on the local port, for a ticket
// for its own SID. The service writes a random token to desktop\<SID>\ticket, a folder only that
// Windows user (plus SYSTEM and Administrators) can read, and the app reads it and opens
// /desktop/enter?t=<token> on the administration port. The service accepts a token once, within
// 60 seconds, and only on a direct loopback connection (never one forwarded by tailscale serve),
// then signs the window in as the linked account and writes it to the audit log.
package desktop

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"
)

// TicketLife is how long a desktop ticket can be used.
const TicketLife = 60 * time.Second

// TicketFile is the ticket's file name in a Windows user's folder.
const TicketFile = "ticket"

// Errors a redemption can return. They're for the log and the audit entry, not for the window.
var (
	ErrNotLocal = errors.New("not a direct connection from this machine")
	ErrNoTicket = errors.New("unknown or already used ticket")
	ErrExpired  = errors.New("ticket expired")
)

// Tickets issues and redeems desktop tickets. The zero value isn't usable: set DataDir.
type Tickets struct {
	DataDir string
	// Account says whether a Warden account exists and is an owner or admin. Required.
	Account func(name string) bool
	// Audit records a redemption (both successes and refusals). Optional.
	Audit func(who, action, target, detail string, ok bool)
	// Protect restricts a Windows user's folder to that user, SYSTEM and Administrators before a
	// ticket is written there. Optional (tests); the service sets it on Windows.
	Protect func(dir, sid string) error
	// Local is the local panel's address (127.0.0.1:port): where a window whose ticket was refused
	// is sent instead (on this machine that's the owner's panel anyway, without a sign-in).
	Local string
	// Now and Life are for tests; zero means time.Now and TicketLife.
	Now  func() time.Time
	Life time.Duration

	mu   sync.Mutex
	live map[string]ticket // sha256 of the token -> ticket
}

type ticket struct {
	sid, account string
	expires      time.Time
}

func (t *Tickets) now() time.Time {
	if t.Now != nil {
		return t.Now()
	}
	return time.Now()
}

func (t *Tickets) life() time.Duration {
	if t.Life > 0 {
		return t.Life
	}
	return TicketLife
}

func tokenHash(tok string) string { h := sha256.Sum256([]byte(tok)); return hex.EncodeToString(h[:]) }

// Issue writes a fresh ticket for the Windows user sid. It returns false (and no error) when that
// user isn't linked to an owner or admin account: the app then opens the local panel instead.
// Any earlier ticket for the same user stops working.
func (t *Tickets) Issue(sid string) (bool, error) {
	if !ValidSID(sid) {
		return false, errors.New("not a Windows user ID")
	}
	links, err := LoadLinks(t.DataDir)
	if err != nil {
		return false, err
	}
	account := links.Account(sid)
	if account == "" || t.Account == nil || !t.Account(account) {
		return false, nil
	}
	b := make([]byte, 32)
	if _, err := rand.Read(b); err != nil {
		return false, err
	}
	tok := hex.EncodeToString(b)
	dir := UserDir(t.DataDir, sid)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return false, err
	}
	if t.Protect != nil {
		if err := t.Protect(dir, sid); err != nil {
			return false, err // never write a ticket into a folder others might read
		}
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	t.sweep()
	for h, old := range t.live {
		if old.sid == sid {
			delete(t.live, h)
		}
	}
	if err := writeFileAtomic(filepath.Join(dir, TicketFile), []byte(tok)); err != nil {
		return false, err
	}
	if t.live == nil {
		t.live = map[string]ticket{}
	}
	t.live[tokenHash(tok)] = ticket{sid: sid, account: account, expires: t.now().Add(t.life())}
	return true, nil
}

// Redeem uses a ticket up and returns the account it signs in. local must say whether the request
// came straight from this machine (loopback, not forwarded by a proxy such as tailscale serve).
// A ticket presented any other way is burned too: it has leaked.
func (t *Tickets) Redeem(tok string, local bool) (string, error) {
	tok = strings.TrimSpace(tok)
	t.mu.Lock()
	tk, ok := t.live[tokenHash(tok)]
	if ok {
		delete(t.live, tokenHash(tok))
		t.removeFile(tk.sid, tok)
	}
	t.sweep()
	t.mu.Unlock()
	var err error
	switch {
	case !local:
		err = ErrNotLocal
	case tok == "" || !ok:
		err = ErrNoTicket
	case !t.now().Before(tk.expires):
		err = ErrExpired
	case t.Account == nil || !t.Account(tk.account):
		err = errors.New("the linked account is gone or no longer an owner or admin")
	}
	who := tk.account
	if who == "" {
		who = "desktop app"
	}
	if err != nil {
		t.audit(who, "sign in", "", "desktop app sign-in refused: "+err.Error(), false)
		return "", err
	}
	t.audit(who, "sign in", "", "signed in from the desktop app", true)
	return tk.account, nil
}

func (t *Tickets) audit(who, action, target, detail string, ok bool) {
	if t.Audit != nil {
		t.Audit(who, action, target, detail, ok)
	}
}

// sweep forgets expired tickets and deletes their files. Call with mu held.
func (t *Tickets) sweep() {
	now := t.now()
	for h, tk := range t.live {
		if !now.Before(tk.expires) {
			delete(t.live, h)
			t.removeFile(tk.sid, "")
		}
	}
}

// removeFile deletes a user's ticket file if it still holds tok ("" = whatever it holds and no
// live ticket for that user remains).
func (t *Tickets) removeFile(sid, tok string) {
	p := filepath.Join(UserDir(t.DataDir, sid), TicketFile)
	b, err := os.ReadFile(p)
	if err != nil {
		return
	}
	cur := strings.TrimSpace(string(b))
	if tok != "" && cur != tok {
		return // a newer ticket
	}
	if tok == "" {
		if _, live := t.live[tokenHash(cur)]; live {
			return
		}
	}
	os.Remove(p)
}

// ReadTicket is the app's side: the ticket the service just wrote for this Windows user.
func ReadTicket(dataDir, sid string) (string, error) {
	if !ValidSID(sid) {
		return "", errors.New("not a Windows user ID")
	}
	b, err := os.ReadFile(filepath.Join(UserDir(dataDir, sid), TicketFile))
	if err != nil {
		return "", err
	}
	tok := strings.TrimSpace(string(b))
	if len(tok) != 64 {
		return "", errors.New("the ticket file is damaged")
	}
	return tok, nil
}

func writeFileAtomic(path string, b []byte) error {
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, b, 0o600); err != nil {
		return err
	}
	if err := os.Rename(tmp, path); err != nil {
		os.Remove(tmp)
		return err
	}
	return nil
}

// LocalURL is the local panel's address, for a window whose ticket was refused.
func (t *Tickets) LocalURL() string {
	if t.Local == "" {
		return ""
	}
	return "http://" + t.Local + "/"
}
