//go:build !windows

package desktop

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
)

// ErrWindowsOnly: the desktop app is for Windows; elsewhere the panel opens in a browser.
var ErrWindowsOnly = errors.New("the desktop app is for Windows; on this system open the panel in a web browser (warden open)")

// RunWindow is Windows-only.
func (a *App) RunWindow(fallback func(url string) error) error { return ErrWindowsOnly }

// RunTray is Windows-only.
func (a *App) RunTray() error { return ErrWindowsOnly }

// Alert prints the message (there are no message boxes here).
func Alert(title, text string) { fmt.Fprintln(os.Stderr, title+": "+text) }

// CurrentUser is Windows-only.
func CurrentUser() (sid, name string, err error) { return "", "", ErrWindowsOnly }

// Elevated says whether this process runs as root.
func Elevated() bool { return os.Geteuid() == 0 }

// LetGoOfConsole does nothing here.
func LetGoOfConsole() {}

// ProtectUserDir keeps the folder to its owner.
func ProtectUserDir(dir, sid string) error { return os.Chmod(dir, 0o700) }

// CreateShortcut is Windows-only.
func CreateShortcut(lnk, exe string, args []string, desc string, minimized bool) error {
	return ErrWindowsOnly
}

// RunElevated is Windows-only.
func RunElevated(exe string, args []string) error { return ErrWindowsOnly }

// StartDetached starts exe with args in the background.
func StartDetached(exe string, args []string) error {
	cmd := exec.Command(exe, args...)
	if err := cmd.Start(); err != nil {
		return err
	}
	go cmd.Wait()
	return nil
}
