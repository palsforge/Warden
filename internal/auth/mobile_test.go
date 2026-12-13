package auth

import (
	"errors"
	"strings"
	"testing"
	"time"
)

func TestPairCodeWorksOnce(t *testing.T) {
	a := newAuth(t)
	a.AddUser("moss", "correct horse battery", Admin)
	code, exp, err := a.NewPairCode("moss", false, "moss")
	if err != nil || len(code) != 9 || code[4] != '-' {
		t.Fatalf("code %q: %v", code, err)
	}
	if d := time.Until(exp); d < 9*time.Minute || d > 10*time.Minute {
		t.Fatalf("a code works for 10 minutes, got %v", d)
	}
	// Typed the way people type: lower case, no dash.
	tok, u, err := a.Pair(strings.ToLower(strings.ReplaceAll(code, "-", "")), "Test phone", "100.64.0.2")
	if err != nil || u.Name != "moss" || u.Role != Admin || !IsPhoneToken(tok) {
		t.Fatalf("pair: %q %v %v", tok, u, err)
	}
	if _, _, err := a.Pair(code, "Second phone", "100.64.0.2"); !errors.Is(err, ErrBadCode) {
		t.Fatalf("a code works once, got %v", err)
	}
	ses := a.MobileSession(tok)
	if ses == nil || ses.Account != "moss" || ses.User.Role != Admin || ses.Phone != "Test phone" || !ses.Key {
		t.Fatalf("session: %+v", ses)
	}
	if strings.Contains(ses.User.Name, tok) || !strings.Contains(ses.User.Name, "Test phone") {
		t.Fatalf("the audit name says which phone, never the token: %q", ses.User.Name)
	}
	var stored string
	a.DB.QueryRow(`SELECT hash FROM mobile_tokens`).Scan(&stored)
	if strings.Contains(tok, stored) || strings.Contains(stored, tok[20:]) {
		t.Fatal("only a hash of the token may be stored")
	}
}

func TestPairCodeExpiresAndIsReplaced(t *testing.T) {
	a := newAuth(t)
	a.AddUser("moss", "correct horse battery", Owner)
	old, _, _ := a.NewPairCode("moss", false, "moss")
	code, _, _ := a.NewPairCode("moss", false, "moss")
	if _, _, err := a.Pair(old, "p", "src"); !errors.Is(err, ErrBadCode) {
		t.Fatalf("a new code replaces the account's earlier one, got %v", err)
	}
	a.DB.Exec(`UPDATE pair_codes SET expires=?`, time.Now().Add(-time.Second).Unix())
	if _, _, err := a.Pair(code, "p", "src"); !errors.Is(err, ErrBadCode) {
		t.Fatalf("an expired code is refused, got %v", err)
	}
	if _, _, err := a.NewPairCode("nobody", false, "x"); err == nil {
		t.Fatal("a code is only for an existing account")
	}
}

func TestPairLocalOwner(t *testing.T) {
	a := newAuth(t)
	code, _, err := a.NewPairCode("", true, "command line")
	if err != nil {
		t.Fatal(err)
	}
	tok, u, err := a.Pair(code, "Owner phone", "src")
	if err != nil || u.Name != LocalOwnerName || u.Role != Owner {
		t.Fatalf("pair: %v %v", u, err)
	}
	if ses := a.MobileSession(tok); ses == nil || ses.User.Role != Owner {
		t.Fatalf("a phone paired at the server machine is the owner: %+v", ses)
	}
}

func TestPairRateLimit(t *testing.T) {
	a := newAuth(t)
	a.AddUser("moss", "correct horse battery", Admin)
	code, _, _ := a.NewPairCode("moss", false, "moss")
	for i := 0; i < pairPerSource; i++ {
		if _, _, err := a.Pair("AAAA-AAAA", "p", "100.64.0.9"); !errors.Is(err, ErrBadCode) {
			t.Fatalf("wrong code %d: %v", i, err)
		}
	}
	if _, _, err := a.Pair(code, "p", "100.64.0.9"); !errors.Is(err, ErrPairLocked) {
		t.Fatalf("after %d wrong codes that address waits, even with the right code; got %v", pairPerSource, err)
	}
	if _, _, err := a.Pair(code, "p", "100.64.0.10"); err != nil {
		t.Fatalf("another address isn't locked out: %v", err)
	}
	// Guesses spread over many addresses lock pairing for everyone.
	code, _, _ = a.NewPairCode("moss", false, "moss")
	for i := 0; i < pairGlobal; i++ {
		a.Pair("AAAA-AAAA", "p", "src-"+string(rune('a'+i)))
	}
	if _, _, err := a.Pair(code, "p", "fresh"); !errors.Is(err, ErrPairLocked) {
		t.Fatalf("too many wrong codes overall pause all pairing, got %v", err)
	}
}

func TestPhoneFollowsItsAccount(t *testing.T) {
	a := newAuth(t)
	a.AddUser("moss", "correct horse battery", Admin)
	code, _, _ := a.NewPairCode("moss", false, "moss")
	tok, _, _ := a.Pair(code, "p", "src")
	bad := []byte(tok)
	if i := len(bad) - 5; bad[i] == 'A' {
		bad[i] = 'B'
	} else {
		bad[i] = 'A'
	}
	if a.MobileSession(string(bad)) != nil {
		t.Fatal("a changed token must be refused")
	}
	if a.MobileSession(tok+"x") != nil || a.MobileSession("wk_"+tok[3:]) != nil {
		t.Fatal("malformed tokens are refused")
	}
	a.DB.Exec(`UPDATE users SET role=? WHERE name=?`, Moderator, "moss")
	if ses := a.MobileSession(tok); ses == nil || ses.User.Role != Moderator {
		t.Fatalf("a role change applies to the phone at once: %+v", ses)
	}
	ps, _ := a.Phones()
	if len(ps) != 1 || ps[0].User != "moss" || ps[0].Role != Moderator {
		t.Fatalf("phones: %+v", ps)
	}
	if err := a.RevokePhone(ps[0].ID); err != nil || a.MobileSession(tok) != nil {
		t.Fatalf("a revoked phone stops at once: %v", err)
	}
	code, _, _ = a.NewPairCode("moss", false, "moss")
	tok, _, _ = a.Pair(code, "p", "src")
	a.RemoveUser("moss")
	if a.MobileSession(tok) != nil {
		t.Fatal("removing the account stops its phones")
	}
}
