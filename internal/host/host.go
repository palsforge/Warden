// Package host starts, stops, watches and updates the game server on this machine.
//
// Two modes (config.Control.Mode):
//   - supervise: Warden runs the server itself, restarts it when it crashes, and keeps it stopped
//     when an admin or the nightly routine stops it on purpose.
//   - external: something else runs the server. Warden starts it with a configured command and,
//     before a planned stop, creates a marker file that watchdog scripts can respect.
package host

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/palsforge/warden/internal/config"
)

// Event is something worth telling the admin (a crash, a restart, giving up).
type Event struct {
	At   time.Time `json:"at"`
	Kind string    `json:"kind"`
	Text string    `json:"text"`
}

// Host controls the server process.
type Host struct {
	cfg     config.Warden
	logPath string // the server's own console output (supervise mode)
	OnEvent func(Event)
	// ModsOn says whether any mods are on (for holding updates); nil = none.
	ModsOn func() bool
	// Alive asks the game whether it answers (the REST API); used when the process can't be seen.
	Alive func(ctx context.Context) bool

	dataDir string

	mu      sync.Mutex
	want    bool      // supervise: should the server be running?
	started time.Time // when Warden last started it
	crashes []time.Time
	pausedT time.Time // after too many crashes, wait until this time
	cmd     *exec.Cmd
	exited  chan struct{} // closed when the process Warden started exits
}

// New returns a Host. dataDir is where the server's console log goes in supervise mode.
func New(cfg config.Warden, dataDir string) *Host {
	return &Host{cfg: cfg, logPath: filepath.Join(dataDir, "server-console.log"), want: true, dataDir: dataDir}
}

func (h *Host) event(kind, text string) {
	if h.OnEvent != nil {
		h.OnEvent(Event{At: time.Now(), Kind: kind, Text: text})
	}
}

// Running says whether any server process is up.
func (h *Host) Running() bool {
	pids, err := pidsOf(h.cfg.Abs(h.cfg.Control.Exe))
	if err == nil && len(pids) > 0 {
		return true
	}
	// When another program runs the server, its process may be out of Warden's sight (another
	// container, another user's session): then "running" means the game still answers. Without
	// this, a stop looked finished at once and settings were written while the game still ran.
	if h.cfg.Control.Mode == "external" && h.Alive != nil {
		ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		defer cancel()
		return h.Alive(ctx)
	}
	return false
}

// Status for the panel.
type Status struct {
	Mode       string    `json:"mode"`
	Running    bool      `json:"running"`
	Wanted     bool      `json:"wanted"`
	Started    time.Time `json:"started,omitempty"`
	Crashes24h int       `json:"crashes24h"`
	PausedTill time.Time `json:"pausedTill,omitempty"`
}

// State reports the current status.
func (h *Host) State() Status {
	h.mu.Lock()
	defer h.mu.Unlock()
	n := 0
	for _, c := range h.crashes {
		if time.Since(c) < 24*time.Hour {
			n++
		}
	}
	return Status{Mode: h.cfg.Control.Mode, Running: h.Running(), Wanted: h.want, Started: h.started, Crashes24h: n, PausedTill: h.pausedT}
}

// PlanStop says the next stop is on purpose: supervise mode won't restart the server, and
// external mode creates the stop marker so a watchdog script leaves it stopped.
func (h *Host) PlanStop(ctx context.Context) error {
	h.mu.Lock()
	h.want = false
	h.mu.Unlock()
	if h.cfg.Control.Mode == "external" && h.cfg.Control.StopMarker != "" {
		return os.WriteFile(h.cfg.Abs(h.cfg.Control.StopMarker), []byte("stopped by Warden "+time.Now().Format(time.RFC3339)+"\n"), 0o644)
	}
	return nil
}

// WaitStopped waits up to d for every server process to exit.
func (h *Host) WaitStopped(ctx context.Context, d time.Duration) bool {
	end := time.Now().Add(d)
	for time.Now().Before(end) {
		if !h.Running() {
			return true
		}
		select {
		case <-ctx.Done():
			return false
		case <-time.After(2 * time.Second):
		}
	}
	return !h.Running()
}

// ForceStop kills the server processes.
func (h *Host) ForceStop(ctx context.Context) error {
	if err := h.PlanStop(ctx); err != nil {
		return err
	}
	pids, err := pidsOf(h.cfg.Abs(h.cfg.Control.Exe))
	if err != nil {
		return err
	}
	var errs []error
	for _, pid := range pids {
		if err := kill(pid); err != nil {
			errs = append(errs, err)
		}
	}
	h.event("stop", fmt.Sprintf("forced the server to stop (%d process(es))", len(pids)))
	return errors.Join(errs...)
}

// Start starts the server (or lets the supervisor start it).
func (h *Host) Start(ctx context.Context) error {
	h.mu.Lock()
	h.want = true
	h.pausedT = time.Time{}
	h.mu.Unlock()
	if h.cfg.Control.Mode == "external" {
		if h.cfg.Control.StopMarker != "" {
			if err := os.Remove(h.cfg.Abs(h.cfg.Control.StopMarker)); err != nil && !errors.Is(err, os.ErrNotExist) {
				return err
			}
		}
		if h.Running() {
			return nil
		}
		c := h.cfg.Control.StartCommand
		cmd := exec.Command(c[0], c[1:]...) // not tied to ctx: it may be the server itself
		var out strings.Builder
		cmd.Stdout, cmd.Stderr = &out, &out
		hideWindow(cmd)
		if err := cmd.Start(); err != nil {
			return fmt.Errorf("the start command failed: %v", err)
		}
		done := make(chan error, 1)
		go func() { done <- cmd.Wait() }()
		select {
		case err := <-done:
			if err != nil {
				return fmt.Errorf("the start command failed: %v: %s", err, strings.TrimSpace(out.String()))
			}
		case <-time.After(30 * time.Second):
			// still running: it's probably the server in the foreground; leave it be
		}
		h.event("start", "asked the server to start")
		return nil
	}
	if h.Running() {
		return nil
	}
	return h.launch()
}

// launch starts the server program (supervise mode).
func (h *Host) launch() error {
	exe := h.cfg.Abs(h.cfg.Control.Exe)
	if _, err := os.Stat(exe); err != nil {
		return fmt.Errorf("the server program isn't at %s", exe)
	}
	logf, err := os.OpenFile(h.logPath, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o644)
	if err != nil {
		return err
	}
	cmd := exec.Command(exe, h.cfg.Control.Args...)
	cmd.Dir = h.cfg.ServerDir
	cmd.Stdout, cmd.Stderr = logf, logf
	hideWindow(cmd)
	if err := cmd.Start(); err != nil {
		logf.Close()
		return fmt.Errorf("could not start the server: %w", err)
	}
	if h.cfg.Control.Affinity != "" {
		if mask, err := ParseAffinity(h.cfg.Control.Affinity); err == nil {
			pid := cmd.Process.Pid
			if err := setAffinity(pid, mask); err != nil {
				h.event("warning", "couldn't set the CPU cores: "+err.Error())
			}
			// The game resets its own CPU affinity while it starts up, so set it again once
			// it has (seen live: an affinity set at launch was gone a minute later).
			exited := make(chan struct{})
			h.mu.Lock()
			h.exited = exited
			h.mu.Unlock()
			go func() {
				for _, d := range []time.Duration{5 * time.Second, 25 * time.Second, time.Minute} {
					select {
					case <-exited: // never touch a reused process ID
						return
					case <-time.After(d):
					}
					if err := setAffinity(pid, mask); err != nil {
						return
					}
				}
			}()
		}
	}
	h.mu.Lock()
	h.cmd, h.started = cmd, time.Now()
	h.mu.Unlock()
	h.event("start", fmt.Sprintf("started the server (process %d)", cmd.Process.Pid))
	h.mu.Lock()
	ex := h.exited
	h.exited = nil
	h.mu.Unlock()
	go func() {
		err := cmd.Wait()
		if ex != nil {
			close(ex)
		}
		logf.Close()
		h.mu.Lock()
		wanted := h.want
		if h.cmd == cmd {
			h.cmd = nil
		}
		h.mu.Unlock()
		if wanted {
			h.event("crash", fmt.Sprintf("the server stopped on its own (%v)", err))
		}
	}()
	return nil
}

// Supervise keeps the server running in supervise mode until ctx ends. It adopts a server that
// is already running, restarts after a crash (waiting longer after each), and gives up for half
// an hour after five crashes in ten minutes, so a broken update can't loop forever.
func (h *Host) Supervise(ctx context.Context) {
	if h.cfg.Control.Mode != "supervise" {
		return
	}
	wait := 5 * time.Second
	for {
		select {
		case <-ctx.Done():
			return
		case <-time.After(wait):
		}
		h.mu.Lock()
		want, paused := h.want, time.Now().Before(h.pausedT)
		h.mu.Unlock()
		if !want || paused || h.Running() {
			wait = 5 * time.Second
			continue
		}
		h.mu.Lock()
		now := time.Now()
		recent := h.crashes[:0]
		for _, c := range h.crashes {
			if now.Sub(c) < 24*time.Hour {
				recent = append(recent, c)
			}
		}
		h.crashes = append(recent, now)
		n := 0
		for _, c := range h.crashes {
			if now.Sub(c) < 10*time.Minute {
				n++
			}
		}
		if n >= 5 {
			h.pausedT = now.Add(30 * time.Minute)
			h.mu.Unlock()
			h.event("gave-up", "the server keeps stopping (5 times in 10 minutes); waiting 30 minutes before trying again")
			continue
		}
		h.mu.Unlock()
		if err := h.launch(); err != nil {
			h.event("crash", err.Error())
		}
		wait = time.Duration(min(60, 5*n)) * time.Second
	}
}

// ParseAffinity turns "8-11" or "0,2,4" into a CPU bit mask.
func ParseAffinity(s string) (uint64, error) {
	var mask uint64
	for _, part := range strings.Split(s, ",") {
		lo, hi, isRange := strings.Cut(strings.TrimSpace(part), "-")
		a, err := strconv.Atoi(lo)
		if err != nil {
			return 0, fmt.Errorf("bad core %q", part)
		}
		b := a
		if isRange {
			if b, err = strconv.Atoi(hi); err != nil {
				return 0, fmt.Errorf("bad core range %q", part)
			}
		}
		if a < 0 || b > 63 || a > b {
			return 0, fmt.Errorf("cores must be 0-63, low to high: %q", part)
		}
		for i := a; i <= b; i++ {
			mask |= 1 << uint(i)
		}
	}
	return mask, nil
}

// ---- updates through SteamCMD

var buildRe = regexp.MustCompile(`"buildid"\s+"(\d+)"`)

// BuildID reads the installed build from SteamCMD's app manifest ("" if unknown).
func (h *Host) BuildID() string {
	b, err := os.ReadFile(filepath.Join(h.cfg.ServerDir, "steamapps", "appmanifest_"+config.AppID+".acf"))
	if err != nil {
		return ""
	}
	if m := buildRe.FindSubmatch(b); m != nil {
		return string(m[1])
	}
	return ""
}

// Update runs SteamCMD for the server and says what changed.
func (h *Host) Update(ctx context.Context) (string, error) {
	if !h.cfg.Update.Enabled {
		return "updates are off", nil
	}
	if h.cfg.Update.SteamCMD == "" {
		return "", errors.New("SteamCMD's location isn't set (update.steamcmd)")
	}
	before := h.BuildID()
	if h.cfg.Update.HoldForMods && h.ModsOn != nil && h.ModsOn() {
		latest, err := h.LatestBuild(ctx)
		switch {
		case err != nil:
			return "", fmt.Errorf("couldn't check for a game update while mods are on (holding to be safe): %w", err)
		case latest != "" && latest != before && latest != h.AllowedBuild():
			h.event("update", "game build "+latest+" is out; held because mods are on")
			return "held: game build " + latest + " is out, but mods are on. Check your mods support it, then allow it on the Server page", nil
		}
	}
	args := []string{"+force_install_dir", h.cfg.ServerDir, "+login", "anonymous", "+app_update", config.AppID}
	if h.cfg.Update.Validate {
		args = append(args, "validate")
	}
	args = append(args, "+quit")
	ctx, cancel := context.WithTimeout(ctx, 45*time.Minute)
	defer cancel()
	cmd := exec.CommandContext(ctx, h.cfg.Update.SteamCMD, args...)
	hideWindow(cmd)
	out, err := cmd.CombinedOutput()
	tail := lastLines(string(out), 3)
	ok := strings.Contains(string(out), "Success! App '"+config.AppID+"'") || strings.Contains(string(out), "already up to date")
	if err != nil && !ok {
		return "", fmt.Errorf("SteamCMD failed: %v: %s", err, tail)
	}
	if !ok {
		return "", fmt.Errorf("SteamCMD didn't report success: %s", tail)
	}
	after := h.BuildID()
	switch {
	case before != "" && after != "" && before != after:
		h.event("update", "game updated from build "+before+" to "+after)
		return "updated from build " + before + " to " + after, nil
	case after != "":
		return "already up to date (build " + after + ")", nil
	}
	return "SteamCMD finished", nil
}

func lastLines(s string, n int) string {
	var lines []string
	sc := bufio.NewScanner(strings.NewReader(s))
	for sc.Scan() {
		if t := strings.TrimSpace(sc.Text()); t != "" {
			lines = append(lines, t)
		}
	}
	if len(lines) > n {
		lines = lines[len(lines)-n:]
	}
	return strings.Join(lines, " / ")
}

// ConsoleTail returns the last n lines of the server's console log (supervise mode).
func (h *Host) ConsoleTail(n int) string {
	f, err := os.Open(h.logPath)
	if err != nil {
		return ""
	}
	defer f.Close()
	st, _ := f.Stat()
	off := st.Size() - 64<<10
	if off < 0 {
		off = 0
	}
	f.Seek(off, io.SeekStart)
	b, _ := io.ReadAll(f)
	return lastLines(string(b), n)
}

// Memory is how much memory the server uses now, in bytes (0 if it isn't running).
func (h *Host) Memory() int64 {
	n, _ := memOf(h.cfg.Abs(h.cfg.Control.Exe))
	return n
}

// OpenPorts lists TCP ports listening on all networks (for the exposure check).
func OpenPorts() map[int]bool { return openPorts() }

// Machine is the computer's own load.
type Machine struct {
	CPUPercent float64 `json:"cpuPercent"`
	MemUsed    uint64  `json:"memUsed"`
	MemTotal   uint64  `json:"memTotal"`
	NetIn      float64 `json:"netIn"`  // bytes per second received since the last call
	NetOut     float64 `json:"netOut"` // bytes per second sent
}

var lastCPU struct {
	sync.Mutex
	idle, total uint64
	rx, tx      uint64
	netAt       time.Time
}

// MachineLoad returns CPU use since the previous call (the first call measures over 500 ms) and
// memory use now.
func MachineLoad() Machine {
	lastCPU.Lock()
	defer lastCPU.Unlock()
	if lastCPU.total == 0 {
		lastCPU.idle, lastCPU.total = cpuTimes()
		time.Sleep(500 * time.Millisecond)
	}
	i, t := cpuTimes()
	m := Machine{}
	if dt := t - lastCPU.total; t > lastCPU.total && dt > 0 {
		m.CPUPercent = 100 * float64(dt-(i-lastCPU.idle)) / float64(dt)
	}
	lastCPU.idle, lastCPU.total = i, t
	m.MemUsed, m.MemTotal = machineMem()
	rx, tx := netBytes()
	if secs := time.Since(lastCPU.netAt).Seconds(); !lastCPU.netAt.IsZero() && secs > 0 && rx >= lastCPU.rx && tx >= lastCPU.tx {
		m.NetIn, m.NetOut = float64(rx-lastCPU.rx)/secs, float64(tx-lastCPU.tx)/secs
	}
	lastCPU.rx, lastCPU.tx, lastCPU.netAt = rx, tx, time.Now()
	return m
}

// Disk is free space on the drive that holds a folder.
type Disk struct {
	Free  uint64 `json:"free"`
	Total uint64 `json:"total"`
}

// DiskOf reports the drive holding path.
func DiskOf(path string) Disk { f, t := diskFree(path); return Disk{Free: f, Total: t} }

var publicBuildRe = regexp.MustCompile(`"branches"\s*\{\s*"public"\s*\{\s*"buildid"\s*"(\d+)"`)

var latestCache struct {
	sync.Mutex
	build string
	at    time.Time
}

// LatestBuild asks Steam (through SteamCMD) for the newest public build of the server. It's
// remembered for 20 minutes.
func (h *Host) LatestBuild(ctx context.Context) (string, error) {
	return h.LatestBuildWithin(ctx, 20*time.Minute)
}

// LatestBuildWithin is LatestBuild with a remembered answer at most maxAge old.
func (h *Host) LatestBuildWithin(ctx context.Context, maxAge time.Duration) (string, error) {
	latestCache.Lock()
	defer latestCache.Unlock()
	if latestCache.build != "" && time.Since(latestCache.at) < maxAge {
		return latestCache.build, nil
	}
	if h.cfg.Update.SteamCMD == "" {
		return "", errors.New("SteamCMD's location isn't set (update.steamcmd)")
	}
	ctx, cancel := context.WithTimeout(ctx, 5*time.Minute)
	defer cancel()
	cmd := exec.CommandContext(ctx, h.cfg.Update.SteamCMD, "+login", "anonymous", "+app_info_update", "1", "+app_info_print", config.AppID, "+quit")
	hideWindow(cmd)
	out, _ := cmd.CombinedOutput()
	m := publicBuildRe.FindSubmatch(out)
	if m == nil {
		return "", fmt.Errorf("SteamCMD didn't say the latest build: %s", lastLines(string(out), 2))
	}
	latestCache.build, latestCache.at = string(m[1]), time.Now()
	return latestCache.build, nil
}

func (h *Host) allowFile() string { return filepath.Join(h.dataDir, "update-allowed.txt") }

// AllowedBuild is the game build an admin allowed while updates are held ("" = none).
func (h *Host) AllowedBuild() string {
	b, _ := os.ReadFile(h.allowFile())
	return strings.TrimSpace(string(b))
}

// AllowBuild lets the next update install a held build.
func (h *Host) AllowBuild(build string) error {
	if !regexp.MustCompile(`^\d{1,12}$`).MatchString(build) {
		return errors.New("not a build number")
	}
	return os.WriteFile(h.allowFile(), []byte(build), 0o600)
}
