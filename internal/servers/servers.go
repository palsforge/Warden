// Package servers is the list of extra game servers one Warden looks after, besides the one it
// was started for. The list is servers.json in Warden's main data folder; each extra server
// keeps its own data (database, settings, backups list) in its own folder under servers/.
package servers

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"sync"

	"github.com/palsforge/warden/internal/config"
	"github.com/palsforge/warden/internal/instances"
)

// Entry is one extra server.
type Entry struct {
	Name      string `json:"name"`      // short, used in the address: /s/<name>/
	ServerDir string `json:"serverDir"` // its Palworld server folder
}

var mu sync.Mutex // one writer at a time in this process

// File is where the list lives.
func File(mainData string) string { return filepath.Join(mainData, "servers.json") }

// DataDir is an extra server's own data folder.
func DataDir(mainData, name string) string { return filepath.Join(mainData, "servers", name) }

// ValidName says whether a name can be a server's short name (the rules instance names follow).
func ValidName(n string) error {
	if n == "main" {
		return errors.New(`"main" is the name of Warden's first server; pick another`)
	}
	if instances.ValidName(n) != nil {
		return errors.New("a server's short name is 1-20 lowercase letters, digits or dashes, e.g. pvp or test-2")
	}
	return nil
}

// Check reads a folder's PalWorldSettings.ini and says whether Warden can run that server: the
// same checks Warden makes for its first server at startup.
func Check(serverDir string) (*config.Settings, error) {
	if strings.TrimSpace(serverDir) == "" {
		return nil, errors.New("say which folder the server is in")
	}
	if fi, err := os.Stat(serverDir); err != nil || !fi.IsDir() {
		return nil, fmt.Errorf("there is no folder %s on this machine", serverDir)
	}
	st, err := config.ReadSettings(config.SettingsPath(serverDir))
	if errors.Is(err, fs.ErrNotExist) {
		return nil, fmt.Errorf("%s doesn't look like a Palworld server: it has no %s (start the server once so it writes its settings)", serverDir, rel(serverDir))
	}
	if err != nil {
		return nil, fmt.Errorf("could not read the server's settings: %v", err)
	}
	if !st.RESTEnabled || !st.PasswordIsSet {
		return nil, errors.New("that server's REST API is off or has no AdminPassword: set RESTAPIEnabled=True and an AdminPassword in its PalWorldSettings.ini, then restart it")
	}
	return st, nil
}

func rel(serverDir string) string {
	r, err := filepath.Rel(serverDir, config.SettingsPath(serverDir))
	if err != nil {
		return "PalWorldSettings.ini"
	}
	return r
}

// Load returns the list. A missing file is an empty list. Entries nobody could have added
// through Add (a bad or repeated name) are left out.
func Load(mainData string) ([]Entry, error) {
	b, err := os.ReadFile(File(mainData))
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	b = []byte(strings.TrimPrefix(string(b), "\xef\xbb\xbf")) // Notepad adds a byte-order mark
	var all []Entry
	if err := json.Unmarshal(b, &all); err != nil {
		return nil, fmt.Errorf("servers.json isn't valid: %w", err)
	}
	seen := map[string]bool{}
	var out []Entry
	for _, e := range all {
		if ValidName(e.Name) != nil || seen[e.Name] {
			continue
		}
		seen[e.Name] = true
		out = append(out, e)
	}
	return out, nil
}

func save(mainData string, list []Entry) error {
	if err := os.MkdirAll(mainData, 0o700); err != nil {
		return err
	}
	if list == nil {
		list = []Entry{}
	}
	b, _ := json.MarshalIndent(list, "", "  ")
	tmp := File(mainData) + ".tmp"
	if err := os.WriteFile(tmp, b, 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, File(mainData))
}

// sameDir compares two folders the way the machine's file system does.
func sameDir(a, b string) bool { return instances.SameDir(a, b) }

// HeldByOther says whether another Warden running on this machine already looks after the
// server e: an older, separate Warden started with -name, or the main one. sharedData is where
// the Wardens announce themselves (Warden's default data folder) and self is this Warden's own
// instance name. Two Wardens on one game server would both restart it and back it up.
func HeldByOther(sharedData, self string, e Entry) error {
	who := func(o instances.Entry) (label, stop string) {
		if o.Name == "" {
			return "the main Warden on this machine (its panel is on http://" + o.Local + "/)", "warden uninstall"
		}
		return "the separate Warden named " + o.Name + " (its panel is on http://" + o.Local + "/)", "warden uninstall -name " + o.Name
	}
	const how = "Stop that one first: on Windows run `%s` (it ends that Warden and stops it starting with Windows; its data is kept), on Linux stop its service. Then add the server again or restart this Warden"
	if o, ok := instances.Holder(sharedData, self, e.ServerDir); ok {
		label, stop := who(o)
		return fmt.Errorf("another Warden is already looking after that folder: "+label+". "+how, stop)
	}
	// A Warden from before this check doesn't say which folder it has. One with this server's
	// name is most likely the same server, set up the old way.
	for _, o := range instances.List(sharedData) {
		if o.Name != "" && o.Name != self && o.Name == e.Name && o.ServerDir == "" {
			label, stop := who(o)
			return fmt.Errorf("a Warden with this name is already running and doesn't say which folder it looks after: "+label+". "+how+", or pick another name", stop)
		}
	}
	return nil
}

// Add checks a new server and adds it to the list. mainServerDir is the folder of the server
// Warden was started for: the new one must be a different server on a different REST port (two
// game servers on one machine can't share a port). It returns the entry as stored.
func Add(mainData, mainServerDir string, e Entry) (Entry, error) {
	mu.Lock()
	defer mu.Unlock()
	e.Name, e.ServerDir = strings.TrimSpace(e.Name), strings.TrimSpace(e.ServerDir)
	if err := ValidName(e.Name); err != nil {
		return e, err
	}
	list, err := Load(mainData)
	if err != nil {
		return e, err
	}
	for _, o := range list {
		if o.Name == e.Name {
			return e, fmt.Errorf("Warden already has a server named %s; pick another name", e.Name)
		}
	}
	st, err := Check(e.ServerDir)
	if err != nil {
		return e, err
	}
	if abs, err := filepath.Abs(e.ServerDir); err == nil {
		e.ServerDir = abs
	}
	others := append([]Entry{{Name: "", ServerDir: mainServerDir}}, list...)
	for _, o := range others {
		label := "Warden's first server"
		if o.Name != "" {
			label = "the server named " + o.Name
		}
		if o.ServerDir == "" {
			continue
		}
		if sameDir(o.ServerDir, e.ServerDir) {
			return e, fmt.Errorf("that folder is already in Warden: it is %s", label)
		}
		ost, err := config.ReadSettings(config.SettingsPath(o.ServerDir))
		if err != nil {
			continue // not readable right now: it can't be compared
		}
		if ost.RESTPort == st.RESTPort {
			return e, fmt.Errorf("that server's REST API uses port %d, the same as %s; give each server its own RESTAPIPort in PalWorldSettings.ini (and its own game port), then restart it", st.RESTPort, label)
		}
	}
	return e, save(mainData, append(list, e))
}

// Remove takes a server off the list. Its data folder is not touched.
func Remove(mainData, name string) error {
	mu.Lock()
	defer mu.Unlock()
	list, err := Load(mainData)
	if err != nil {
		return err
	}
	var out []Entry
	for _, e := range list {
		if e.Name != name {
			out = append(out, e)
		}
	}
	if len(out) == len(list) {
		return fmt.Errorf("Warden has no server named %s", name)
	}
	return save(mainData, out)
}

// Clashes finds listed servers that can't be run because they share a REST port with Warden's
// first server or with one earlier in the list (someone edited a PalWorldSettings.ini after the
// server was added). Two units on one port would both be managing the same game.
func Clashes(mainServerDir string, list []Entry) map[string]error {
	used := map[int]string{}
	if st, err := config.ReadSettings(config.SettingsPath(mainServerDir)); err == nil {
		used[st.RESTPort] = "Warden's first server"
	}
	out := map[string]error{}
	for _, e := range list {
		st, err := config.ReadSettings(config.SettingsPath(e.ServerDir))
		if err != nil {
			continue // starting it reports that
		}
		if other, ok := used[st.RESTPort]; ok {
			out[e.Name] = fmt.Errorf("its REST API uses port %d, the same as %s; give each server its own RESTAPIPort in PalWorldSettings.ini, then restart it and Warden", st.RESTPort, other)
			continue
		}
		used[st.RESTPort] = "the server named " + e.Name
	}
	return out
}
