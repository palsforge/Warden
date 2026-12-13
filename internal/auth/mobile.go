package auth

import (
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"database/sql"
	"encoding/hex"
	"errors"
	"strings"
	"time"
	"unicode/utf8"
)

// Phones (the Warden mobile app) pair with a one-time code instead of a password:
//
//   - An admin or the owner makes a code in the panel (or `warden pair` on the server machine).
//     It is 8 characters, works once, for PairCodeLife, and only a hash of it is stored.
//   - The app sends the code to POST /api/mobile/pair and gets a long-lived token back. The token
//     acts as the account that made the code, with that account's current role: a role change
//     applies at once, and removing the account or revoking the phone stops the token at once.
//   - A token is "wm_<selector>_<secret>": the selector finds the row, the secret is checked
//     against a stored SHA-256 with a constant-time compare. The token itself is never stored
//     or logged, and is shown only to the phone that paired.
//   - Wrong codes are limited per source address and overall (see pairLimits).

// LocalOwnerName is who is at the server machine: the owner, with no account.
const LocalOwnerName = "owner (on the server)"

// PairCodeLife is how long a pairing code works.
const PairCodeLife = 10 * time.Minute

const mobilePrefix = "wm_"

// Crockford's base32: no I, L, O or U, so a code read off a screen can't be mistyped as another.
const codeAlphabet = "0123456789ABCDEFGHJKMNPQRSTVWXYZ"

// ErrPairLocked means too many wrong codes: pairing waits a while.
var ErrPairLocked = errors.New("too many wrong pairing codes; wait a few minutes and make a new code")

// ErrBadCode means the code is wrong, already used or expired.
var ErrBadCode = errors.New("that pairing code is wrong, already used or expired; make a new one in the panel")

type pairLimits struct {
	bySource map[string]*attempt
	recent   []time.Time // wrong codes from anywhere, last 10 minutes
	until    time.Time   // all pairing waits until then
}

const (
	pairPerSource   = 5                // wrong codes from one address before it waits a minute
	pairGlobal      = 20               // wrong codes from anywhere within pairGlobalSpan before all pairing waits
	pairGlobalSpan  = 10 * time.Minute //
	pairGlobalPause = 10 * time.Minute
)

func codeHash(code string) string {
	h := sha256.Sum256([]byte("pair:" + code))
	return hex.EncodeToString(h[:])
}

// normCode reads a code the way a person might type it: any case, with or without the dash,
// O for 0 and I or L for 1.
func normCode(c string) string {
	c = strings.ToUpper(strings.NewReplacer("-", "", " ", "", "O", "0", "I", "1", "L", "1").Replace(strings.TrimSpace(c)))
	if len(c) != 8 {
		return ""
	}
	for _, r := range c {
		if !strings.ContainsRune(codeAlphabet, r) {
			return ""
		}
	}
	return c
}

// CleanDevice makes a phone's name safe to show and store: no control characters, at most 40.
func CleanDevice(s string) string {
	s = strings.TrimSpace(strings.Map(func(r rune) rune {
		if r < 32 || r == 127 {
			return -1
		}
		return r
	}, s))
	if utf8.RuneCountInString(s) > 40 {
		s = string([]rune(s)[:40])
	}
	if s == "" {
		s = "Phone"
	}
	return s
}

// NewPairCode makes a one-time code that pairs a phone as user (local: the owner at the server
// machine, who has no account). Any earlier unused code for the same user stops working.
// The code is returned formatted for reading, e.g. "7KQ2-M9XD".
func (a *Auth) NewPairCode(user string, local bool, by string) (string, time.Time, error) {
	if local {
		user = LocalOwnerName
	} else {
		var role string
		if a.DB.QueryRow(`SELECT role FROM users WHERE name=?`, user).Scan(&role) != nil {
			return "", time.Time{}, errors.New("no such account")
		}
	}
	b := make([]byte, 8)
	rand.Read(b)
	raw := make([]byte, 8)
	for i, x := range b {
		raw[i] = codeAlphabet[x&31] // 256 is a multiple of 32: every character equally likely
	}
	code := string(raw)
	now := time.Now()
	exp := now.Add(PairCodeLife)
	a.DB.Exec(`DELETE FROM pair_codes WHERE (user=? AND local=?) OR expires<? OR used<>0`, user, local, now.Unix())
	if _, err := a.DB.Exec(`INSERT INTO pair_codes(hash,user,local,created,expires,by) VALUES(?,?,?,?,?,?)`,
		codeHash(code), user, local, now.Unix(), exp.Unix(), by); err != nil {
		return "", time.Time{}, err
	}
	return code[:4] + "-" + code[4:], exp, nil
}

// pairAllowed checks the limits before a code is tried; called with a.mu held.
func (a *Auth) pairAllowed(source string, now time.Time) bool {
	p := &a.pair
	if now.Before(p.until) {
		return false
	}
	if at := p.bySource[source]; at != nil && now.Before(at.until) {
		return false
	}
	return true
}

// pairFailed counts a wrong code; called with a.mu held.
func (a *Auth) pairFailed(source string, now time.Time) {
	p := &a.pair
	if p.bySource == nil {
		p.bySource = map[string]*attempt{}
	}
	at := p.bySource[source]
	if at == nil {
		at = &attempt{}
		p.bySource[source] = at
	}
	at.n++
	if at.n >= pairPerSource {
		at.n, at.until = 0, now.Add(time.Minute)
	}
	keep := p.recent[:0]
	for _, t := range p.recent {
		if now.Sub(t) < pairGlobalSpan {
			keep = append(keep, t)
		}
	}
	p.recent = append(keep, now)
	if len(p.recent) >= pairGlobal {
		p.recent, p.until = nil, now.Add(pairGlobalPause)
	}
	if len(p.bySource) > 10000 {
		for k, v := range p.bySource {
			if now.After(v.until) {
				delete(p.bySource, k)
			}
		}
	}
}

// Pair trades a pairing code for a phone token. It returns the token (the only time it exists
// outside the phone) and the account it acts as.
func (a *Auth) Pair(code, device, source string) (string, User, error) {
	now := time.Now()
	a.mu.Lock()
	if !a.pairAllowed(source, now) {
		a.mu.Unlock()
		return "", User{}, ErrPairLocked
	}
	a.mu.Unlock()
	fail := func() (string, User, error) {
		a.mu.Lock()
		a.pairFailed(source, now)
		a.mu.Unlock()
		return "", User{}, ErrBadCode
	}
	c := normCode(code)
	if c == "" {
		return fail()
	}
	h := codeHash(c)
	// Single use: only one request can flip used from 0, however many arrive at once.
	res, err := a.DB.Exec(`UPDATE pair_codes SET used=? WHERE hash=? AND used=0 AND expires>=?`, now.Unix(), h, now.Unix())
	if err != nil {
		return "", User{}, err
	}
	if n, _ := res.RowsAffected(); n != 1 {
		return fail()
	}
	var user, by string
	var local bool
	if err := a.DB.QueryRow(`SELECT user, local, COALESCE(by,'') FROM pair_codes WHERE hash=?`, h).Scan(&user, &local, &by); err != nil {
		return "", User{}, err
	}
	role := Owner
	if !local {
		if a.DB.QueryRow(`SELECT role FROM users WHERE name=?`, user).Scan(&role) != nil {
			return fail() // the account was removed after the code was made
		}
	}
	a.mu.Lock()
	delete(a.pair.bySource, source)
	a.mu.Unlock()
	sel := make([]byte, 8)
	rand.Read(sel)
	selector, secret := hex.EncodeToString(sel), token(32)
	if _, err := a.DB.Exec(`INSERT INTO mobile_tokens(selector,hash,user,local,device,created,last_seen,by) VALUES(?,?,?,?,?,?,?,?)`,
		selector, hex.EncodeToString(secretHash(secret)), user, local, CleanDevice(device), now.Unix(), now.Unix(), by); err != nil {
		return "", User{}, err
	}
	return mobilePrefix + selector + "_" + secret, User{Name: user, Role: role}, nil
}

func secretHash(s string) []byte { h := sha256.Sum256([]byte(s)); return h[:] }

// IsPhoneToken says whether a bearer token is a phone's (rather than an API key).
func IsPhoneToken(tok string) bool { return strings.HasPrefix(tok, mobilePrefix) }

// MobileSession returns the session for a phone token, or nil when it's unknown or revoked. The
// session acts as the account that paired it, with that account's role right now.
func (a *Auth) MobileSession(tok string) *Session {
	// wm_ + 16 hex + _ + 43 base64url
	if len(tok) != 3+16+1+43 || !strings.HasPrefix(tok, mobilePrefix) || tok[19] != '_' {
		return nil
	}
	selector, secret := tok[3:19], tok[20:]
	var id, seen int64
	var stored, user, device string
	var local bool
	err := a.DB.QueryRow(`SELECT id, hash, user, local, device, COALESCE(last_seen,0) FROM mobile_tokens WHERE selector=?`, selector).
		Scan(&id, &stored, &user, &local, &device, &seen)
	want, herr := hex.DecodeString(stored)
	if err != nil || herr != nil || subtle.ConstantTimeCompare(secretHash(secret), want) != 1 {
		return nil
	}
	role := Owner
	if !local {
		if err := a.DB.QueryRow(`SELECT role FROM users WHERE name=?`, user).Scan(&role); err != nil {
			return nil
		}
	}
	if _, ok := rank[role]; !ok {
		return nil
	}
	if now := time.Now().Unix(); now-seen >= 60 { // one write a minute, not one per request
		a.DB.Exec(`UPDATE mobile_tokens SET last_seen=? WHERE id=?`, now, id)
	}
	return &Session{User: User{Name: user + " (phone: " + device + ")", Role: role}, Key: true,
		Phone: device, PhoneID: id, Account: user, Expires: time.Now().Add(time.Minute)}
}

// Phone is one paired phone, as the panel lists it (never its token).
type Phone struct {
	ID       int64  `json:"id"`
	Device   string `json:"device"`
	User     string `json:"user"`
	Local    bool   `json:"local"` // paired by the owner at the server machine
	Role     string `json:"role"`  // the account's role now ("" if the account is gone)
	Created  int64  `json:"created"`
	LastSeen int64  `json:"lastSeen"`
	By       string `json:"by"`
}

// Phones lists every paired phone, newest first.
func (a *Auth) Phones() ([]Phone, error) {
	rows, err := a.DB.Query(`SELECT m.id, m.device, m.user, m.local, CASE WHEN m.local<>0 THEN 'owner' ELSE COALESCE(u.role,'') END,
		m.created, COALESCE(m.last_seen,0), COALESCE(m.by,'') FROM mobile_tokens m LEFT JOIN users u ON u.name=m.user AND m.local=0 ORDER BY m.id DESC`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Phone{}
	for rows.Next() {
		var p Phone
		if err := rows.Scan(&p.ID, &p.Device, &p.User, &p.Local, &p.Role, &p.Created, &p.LastSeen, &p.By); err == nil {
			out = append(out, p)
		}
	}
	return out, rows.Err()
}

// PhoneByID returns one paired phone.
func (a *Auth) PhoneByID(id int64) (Phone, error) {
	ps, err := a.Phones()
	if err != nil {
		return Phone{}, err
	}
	for _, p := range ps {
		if p.ID == id {
			return p, nil
		}
	}
	return Phone{}, sql.ErrNoRows
}

// RevokePhone unpairs a phone; its token stops working on the next request.
func (a *Auth) RevokePhone(id int64) error {
	res, err := a.DB.Exec(`DELETE FROM mobile_tokens WHERE id=?`, id)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return errors.New("no such phone")
	}
	return nil
}
