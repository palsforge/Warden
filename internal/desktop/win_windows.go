package desktop

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"unsafe"

	"golang.org/x/sys/windows"
)

var (
	user32                    = windows.NewLazySystemDLL("user32.dll")
	kernel32                  = windows.NewLazySystemDLL("kernel32.dll")
	procFindWindowW           = user32.NewProc("FindWindowW")
	procSetForegroundWindow   = user32.NewProc("SetForegroundWindow")
	procShowWindow            = user32.NewProc("ShowWindow")
	procIsIconic              = user32.NewProc("IsIconic")
	procGetWindowPlacement    = user32.NewProc("GetWindowPlacement")
	procSetWindowPlacement    = user32.NewProc("SetWindowPlacement")
	procMonitorFromRect       = user32.NewProc("MonitorFromRect")
	procGetConsoleProcessList = kernel32.NewProc("GetConsoleProcessList")
	procFreeConsole           = kernel32.NewProc("FreeConsole")
)

// Message box flags.
const (
	mbOK          = 0x0
	mbYesNo       = 0x4
	mbIconError   = 0x10
	mbIconQuest   = 0x20
	mbIconWarning = 0x30
	mbIconInfo    = 0x40
	mbTopMost     = 0x40000
	mbSetFg       = 0x10000
	idYes         = 6
)

func messageBox(title, text string, flags uint32) int {
	t, _ := windows.UTF16PtrFromString(text)
	c, _ := windows.UTF16PtrFromString(title)
	r, _ := windows.MessageBox(0, t, c, flags|mbSetFg|mbTopMost)
	return int(r)
}

// Alert shows a message box (the desktop modes have no console to print to).
func Alert(title, text string) { messageBox(title, text, mbOK|mbIconWarning) }

// CurrentUser is the Windows user this process runs as: SID and DOMAIN\name.
func CurrentUser() (sid, name string, err error) {
	tu, err := windows.GetCurrentProcessToken().GetTokenUser()
	if err != nil {
		return "", "", err
	}
	sid = tu.User.Sid.String()
	if acc, dom, _, err := tu.User.Sid.LookupAccount(""); err == nil {
		name = dom + `\` + acc
	}
	return sid, name, nil
}

// Elevated says this process runs with administrator rights (elevated, past UAC).
func Elevated() bool { return windows.GetCurrentProcessToken().IsElevated() }

// LetGoOfConsole closes the console window when this process is the only one using it (started
// from a shortcut or a double-click); started from a terminal, the console stays.
func LetGoOfConsole() {
	var ids [4]uint32
	n, _, _ := procGetConsoleProcessList.Call(uintptr(unsafe.Pointer(&ids[0])), 4)
	if n == 1 {
		procFreeConsole.Call()
	}
}

// singleInstance takes a per-user named mutex; false means another copy already holds it.
// The handle stays open for the life of the process.
func singleInstance(name string) bool {
	n, _ := windows.UTF16PtrFromString(`Local\` + name)
	h, err := windows.CreateMutex(nil, false, n)
	if errors.Is(err, windows.ERROR_ALREADY_EXISTS) {
		if h != 0 {
			windows.CloseHandle(h)
		}
		return false
	}
	return err == nil
}

func mutexName(kind, inst string) string {
	n := "PalsforgeWarden-" + kind
	if inst != "" {
		n += "-" + inst
	}
	return n
}

// focusWindow brings an existing desktop window (go-webview2's class "webview") to the front.
func focusWindow(title string) bool {
	cls, _ := windows.UTF16PtrFromString("webview")
	t, _ := windows.UTF16PtrFromString(title)
	h, _, _ := procFindWindowW.Call(uintptr(unsafe.Pointer(cls)), uintptr(unsafe.Pointer(t)))
	if h == 0 {
		return false
	}
	if ic, _, _ := procIsIconic.Call(h); ic != 0 {
		procShowWindow.Call(h, 9) // SW_RESTORE
	}
	procSetForegroundWindow.Call(h)
	return true
}

// ProtectUserDir lets only SYSTEM, Administrators and the Windows user sid into dir (read-only
// for the user). The service writes that user's tickets and endpoint there.
func ProtectUserDir(dir, sid string) error {
	if !ValidSID(sid) {
		return errors.New("not a Windows user ID")
	}
	cmd := exec.Command("icacls", dir, "/inheritance:r", "/grant:r",
		"*S-1-5-18:(OI)(CI)F", "*S-1-5-32-544:(OI)(CI)F", "*"+sid+":(OI)(CI)RX", "/C", "/Q")
	cmd.SysProcAttr = &syscall.SysProcAttr{HideWindow: true}
	if out, err := cmd.CombinedOutput(); err != nil {
		return fmt.Errorf("couldn't restrict %s: %v %s", dir, err, strings.TrimSpace(string(out)))
	}
	// Anything already inside follows the folder's rules.
	cmd = exec.Command("icacls", filepath.Join(dir, "*"), "/reset", "/C", "/Q")
	cmd.SysProcAttr = &syscall.SysProcAttr{HideWindow: true}
	cmd.Run() // fails harmlessly on an empty folder
	return nil
}

// CreateShortcut writes a .lnk (through PowerShell's WScript.Shell, as `warden install` does).
func CreateShortcut(lnk, exe string, args []string, desc string, minimized bool) error {
	if err := os.MkdirAll(filepath.Dir(lnk), 0o755); err != nil {
		return err
	}
	cmd := exec.Command("powershell", "-NoProfile", "-NonInteractive", "-Command", ShortcutScript(lnk, exe, args, desc, minimized))
	cmd.SysProcAttr = &syscall.SysProcAttr{HideWindow: true}
	if out, err := cmd.CombinedOutput(); err != nil {
		return fmt.Errorf("couldn't make %s: %v %s", lnk, err, strings.TrimSpace(string(out)))
	}
	return nil
}

// RunElevated runs exe with args as administrator (Windows asks for permission) and waits.
func RunElevated(exe string, args []string) error {
	q := make([]string, len(args))
	for i, a := range args {
		q[i] = psQuote(cmdLine([]string{a}))
	}
	ps := "$p = Start-Process -FilePath " + psQuote(exe) + " -Verb RunAs -Wait -PassThru -WindowStyle Hidden"
	if len(q) > 0 {
		ps += " -ArgumentList " + strings.Join(q, ",")
	}
	ps += "; exit $p.ExitCode"
	cmd := exec.Command("powershell", "-NoProfile", "-NonInteractive", "-Command", ps)
	cmd.SysProcAttr = &syscall.SysProcAttr{HideWindow: true}
	out, err := cmd.CombinedOutput()
	if err != nil {
		if s := strings.TrimSpace(string(out)); s != "" {
			return fmt.Errorf("%v: %s", err, s)
		}
		return err
	}
	return nil
}

// startService runs the service's scheduled task: directly if Windows lets this user, otherwise
// (after asking) as administrator.
func (a *App) startService() error {
	if a.TaskName == "" {
		return ErrNotRunning
	}
	cmd := exec.Command("schtasks", "/Run", "/TN", a.TaskName)
	cmd.SysProcAttr = &syscall.SysProcAttr{HideWindow: true}
	if cmd.Run() == nil {
		return nil
	}
	if messageBox(Title(a.Name), "Warden's background service isn't running, so there's nothing to show yet.\n\n"+
		"Start it now? Windows will ask for permission.", mbYesNo|mbIconQuest) != idYes {
		return ErrNotRunning
	}
	if err := RunElevated("schtasks", []string{"/Run", "/TN", a.TaskName}); err != nil {
		return fmt.Errorf("%w (%v)", ErrNotRunning, err)
	}
	return nil
}

type point struct{ X, Y int32 }
type rect struct{ Left, Top, Right, Bottom int32 }
type windowPlacement struct {
	Length, Flags, ShowCmd uint32
	MinPos, MaxPos         point
	Normal                 rect
}

func getPlacement(hwnd uintptr) (Placement, bool) {
	wp := windowPlacement{Length: uint32(unsafe.Sizeof(windowPlacement{}))}
	if r, _, _ := procGetWindowPlacement.Call(hwnd, uintptr(unsafe.Pointer(&wp))); r == 0 {
		return Placement{}, false
	}
	if wp.ShowCmd == 2 || wp.ShowCmd == 6 || wp.ShowCmd == 7 { // minimized: keep the last good one
		return Placement{}, false
	}
	p := Placement{X: int(wp.Normal.Left), Y: int(wp.Normal.Top), W: int(wp.Normal.Right - wp.Normal.Left), H: int(wp.Normal.Bottom - wp.Normal.Top), Maximized: wp.ShowCmd == 3}
	return p, p.Valid()
}

// setPlacement restores p if it's on a screen that's still attached.
func setPlacement(hwnd uintptr, p Placement) {
	r := rect{int32(p.X), int32(p.Y), int32(p.X + p.W), int32(p.Y + p.H)}
	if m, _, _ := procMonitorFromRect.Call(uintptr(unsafe.Pointer(&r)), 0 /* MONITOR_DEFAULTTONULL */); m == 0 {
		return // that screen is gone: keep the centred default
	}
	wp := windowPlacement{Length: uint32(unsafe.Sizeof(windowPlacement{})), ShowCmd: 1, Normal: r}
	if p.Maximized {
		wp.ShowCmd = 3
	}
	procSetWindowPlacement.Call(hwnd, uintptr(unsafe.Pointer(&wp)))
}

// StartDetached starts warden.exe in another mode without a console window of its own and not
// tied to this one (closing a terminal doesn't close the tray).
func StartDetached(exe string, args []string) error {
	cmd := exec.Command(exe, args...)
	cmd.SysProcAttr = &syscall.SysProcAttr{CreationFlags: 0x08000000 | 0x00000200} // CREATE_NO_WINDOW | CREATE_NEW_PROCESS_GROUP
	if err := cmd.Start(); err != nil {
		return err
	}
	go cmd.Wait()
	return nil
}
