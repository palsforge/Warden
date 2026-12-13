package desktop

import (
	"encoding/json"
	"errors"
	"net"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
)

// LinksFile, in Warden's data folder, says which Windows users the desktop app signs in as which
// Warden account. Only SYSTEM and Administrators can read or change it.
const LinksFile = "desktop.json"

// EndpointFile, in a Windows user's folder, tells that user's desktop app where the service's
// ports are (a named instance chooses its own). It holds no secrets.
const EndpointFile = "endpoint.json"

// Link ties one Windows user to one Warden account.
type Link struct {
	SID     string `json:"sid"`
	User    string `json:"user,omitempty"` // DOMAIN\name, for people reading the file
	Account string `json:"account"`
}

// Links is desktop.json.
type Links struct {
	Links []Link `json:"links"`
}

var sidRE = regexp.MustCompile(`^S-1-[0-9]+(-[0-9]+){1,14}$`)

// ValidSID says s looks like a Windows security identifier (it becomes a folder name, so nothing
// else is accepted).
func ValidSID(s string) bool { return len(s) <= 184 && sidRE.MatchString(s) }

// UserDir is a Windows user's own folder under Warden's data folder.
func UserDir(dataDir, sid string) string { return filepath.Join(dataDir, "desktop", sid) }

// LoadLinks reads desktop.json; a missing file is no links.
func LoadLinks(dataDir string) (Links, error) {
	var l Links
	b, err := os.ReadFile(filepath.Join(dataDir, LinksFile))
	if errors.Is(err, os.ErrNotExist) {
		return l, nil
	}
	if err != nil {
		return l, err
	}
	if err := json.Unmarshal(b, &l); err != nil {
		return l, errors.New(LinksFile + " is damaged: " + err.Error())
	}
	return l, nil
}

// Account is the Warden account linked to sid ("" = none).
func (l Links) Account(sid string) string {
	for _, k := range l.Links {
		if strings.EqualFold(k.SID, sid) {
			return k.Account
		}
	}
	return ""
}

// Set links sid to account, replacing any earlier link for that user.
func (l *Links) Set(sid, user, account string) error {
	if !ValidSID(sid) {
		return errors.New("not a Windows user ID: " + sid)
	}
	l.Remove(sid)
	l.Links = append(l.Links, Link{SID: sid, User: user, Account: account})
	sort.Slice(l.Links, func(i, j int) bool { return l.Links[i].SID < l.Links[j].SID })
	return nil
}

// Remove drops sid's link; it says whether there was one.
func (l *Links) Remove(sid string) bool {
	for i, k := range l.Links {
		if strings.EqualFold(k.SID, sid) {
			l.Links = append(l.Links[:i], l.Links[i+1:]...)
			return true
		}
	}
	return false
}

// Save writes desktop.json.
func (l Links) Save(dataDir string) error {
	if err := os.MkdirAll(dataDir, 0o700); err != nil {
		return err
	}
	b, _ := json.MarshalIndent(l, "", "  ")
	return writeFileAtomic(filepath.Join(dataDir, LinksFile), append(b, '\n'))
}

// Endpoint is where a Warden's ports are.
type Endpoint struct {
	Name  string `json:"name,omitempty"` // the instance name ("" = the main Warden)
	Local string `json:"local"`          // the local port: this machine, owner, no sign-in
	Admin string `json:"admin"`          // the administration port: sign-in (or a desktop ticket)
}

// Loopback says addr is host:port on a loopback address. The app never follows an endpoint
// anywhere else.
func Loopback(addr string) bool {
	host, port, err := net.SplitHostPort(addr)
	if err != nil || port == "" {
		return false
	}
	ip := net.ParseIP(host)
	return ip != nil && ip.IsLoopback()
}

// WriteEndpoint saves e in sid's folder (the service and install-desktop call it).
func WriteEndpoint(dataDir, sid string, e Endpoint, protect func(dir, sid string) error) error {
	if !ValidSID(sid) {
		return errors.New("not a Windows user ID")
	}
	dir := UserDir(dataDir, sid)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	if protect != nil {
		if err := protect(dir, sid); err != nil {
			return err
		}
	}
	b, _ := json.Marshal(e)
	return writeFileAtomic(filepath.Join(dir, EndpointFile), b)
}

// Discover finds the ports for the desktop app: the endpoint the service wrote for this Windows
// user if it's there and sane, otherwise def (the defaults for the instance name).
func Discover(dataDir, sid string, def Endpoint) Endpoint {
	if ValidSID(sid) {
		if b, err := os.ReadFile(filepath.Join(UserDir(dataDir, sid), EndpointFile)); err == nil {
			var e Endpoint
			if json.Unmarshal(b, &e) == nil && Loopback(e.Local) && (e.Admin == "" || Loopback(e.Admin)) && e.Name == def.Name {
				return e
			}
		}
	}
	return def
}
