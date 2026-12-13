package worlds

import (
	"os"
	"path/filepath"
	"strings"
	"time"
)

// PlayerSave is one player's save file in a world: the game creates it when they first join.
type PlayerSave struct {
	UID     string    // the file name: the game's player ID (32 hex digits)
	Created time.Time // zero where the system doesn't record creation times
}

// PlayerSaves lists the players the active world has saves for.
func PlayerSaves(serverDir, settingsPath string) (world string, out []PlayerSave) {
	world = Active(settingsPath)
	if world == "" {
		return "", nil
	}
	des, err := os.ReadDir(filepath.Join(savesDir(serverDir), world, "Players"))
	if err != nil {
		return world, nil
	}
	for _, d := range des {
		name := d.Name()
		if d.IsDir() || !strings.EqualFold(filepath.Ext(name), ".sav") {
			continue
		}
		uid := strings.TrimSuffix(name, filepath.Ext(name))
		if len(uid) != 32 || strings.Contains(uid, "_") {
			continue // e.g. *_dps.sav (dimensional Pal storage), not a player
		}
		out = append(out, PlayerSave{UID: strings.ToUpper(uid), Created: created(filepath.Join(savesDir(serverDir), world, "Players", name))})
	}
	return world, out
}

// Dir is a world's folder (Pal/Saved/SaveGames/0/<id>).
func Dir(serverDir, id string) string { return filepath.Join(savesDir(serverDir), id) }

// PlayerFiles lists a player's files in a world's Players folder: <uid>.sav and its sidecars
// (<uid>_dps.sav, the dimensional Pal storage, and any other <uid>_*.sav), as names.
func PlayerFiles(worldDir, uid string) []string {
	des, err := os.ReadDir(filepath.Join(worldDir, "Players"))
	if err != nil {
		return nil
	}
	var out []string
	for _, d := range des {
		n := d.Name()
		if d.IsDir() || !strings.EqualFold(filepath.Ext(n), ".sav") {
			continue
		}
		base := strings.TrimSuffix(n, filepath.Ext(n))
		if strings.EqualFold(base, uid) || (len(base) > 33 && strings.EqualFold(base[:32], uid) && base[32] == '_') {
			out = append(out, n)
		}
	}
	return out
}
