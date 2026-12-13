package auth

import (
	"errors"
	"time"
)

// CanUseDesktop says whether name is an account the desktop app may sign in as: an owner or admin.
func (a *Auth) CanUseDesktop(name string) bool {
	var role string
	if a.DB.QueryRow(`SELECT role FROM users WHERE name=?`, name).Scan(&role) != nil {
		return false
	}
	return role == Owner || role == Admin
}

// DesktopSession signs in an owner or admin account for the desktop app on the server machine,
// after the caller has checked a one-time desktop ticket (see package desktop). It never takes a
// password and is never reachable from a remote request.
func (a *Auth) DesktopSession(name string) (string, *Session, error) {
	var role string
	if err := a.DB.QueryRow(`SELECT role FROM users WHERE name=?`, name).Scan(&role); err != nil {
		return "", nil, errors.New("no such account")
	}
	if role != Owner && role != Admin {
		return "", nil, errors.New("the desktop app signs in owners and admins only")
	}
	tok := token(32)
	s := &Session{User: User{Name: name, Role: role}, CSRF: token(24), Expires: time.Now().Add(SessionLife)}
	a.mu.Lock()
	defer a.mu.Unlock()
	for t, old := range a.sessions {
		if time.Now().After(old.Expires) {
			delete(a.sessions, t)
		}
	}
	a.sessions[tok] = s
	a.DB.Exec(`UPDATE users SET last_login=? WHERE name=?`, time.Now().Unix(), name)
	return tok, s, nil
}
