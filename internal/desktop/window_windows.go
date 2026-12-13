package desktop

import (
	"context"
	"errors"
	"html"
	"io"
	"log"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"sync"
	"syscall"
	"time"

	webview2 "github.com/jchv/go-webview2"
	"github.com/jchv/go-webview2/webviewloader"
)

// WebView2Download is Microsoft's page for the WebView2 runtime (the Evergreen installer).
const WebView2Download = "https://go.microsoft.com/fwlink/p/?LinkId=2124703"

// ErrNoWebView2 means the WebView2 runtime isn't installed (or wouldn't start).
var ErrNoWebView2 = errors.New("the Microsoft Edge WebView2 runtime isn't available")

func localAppData() string {
	if d := os.Getenv("LOCALAPPDATA"); d != "" {
		return d
	}
	d, _ := os.UserConfigDir()
	return d
}

// logToFile sends this process's log to the user's own app-data folder (the desktop modes have
// no console).
func logToFile(file string) {
	dir := filepath.Join(localAppData(), "Palsforge Warden")
	if os.MkdirAll(dir, 0o700) != nil {
		return
	}
	p := filepath.Join(dir, file)
	if fi, err := os.Stat(p); err == nil && fi.Size() > 1<<20 {
		os.Rename(p, p+".old")
	}
	if f, err := os.OpenFile(p, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600); err == nil {
		log.SetOutput(io.MultiWriter(os.Stderr, f))
	}
}

func (a *App) setup() error {
	if a.SID == "" {
		sid, _, err := CurrentUser()
		if err != nil {
			return err
		}
		a.SID = sid
	}
	return nil
}

// RunWindow opens the panel in its own window and returns when the window is closed. The
// background service keeps running. fallback opens the panel some other way (a browser window)
// when WebView2 is missing.
func (a *App) RunWindow(fallback func(url string) error) error {
	runtime.LockOSThread() // a window belongs to the thread that made it
	logToFile("desktop.log")
	if err := a.setup(); err != nil {
		return err
	}
	title := Title(a.Name)
	if !singleInstance(mutexName("window", a.Name)) {
		focusWindow(title)
		return nil
	}
	if v, err := webviewloader.GetInstalledVersion(); err != nil || v == "" {
		log.Printf("desktop: WebView2 runtime: %q %v", v, err)
		return a.noWebView2(fallback)
	}
	w := webview2.NewWithOptions(webview2.WebViewOptions{
		AutoFocus: true,
		DataPath:  filepath.Join(localAppData(), "Palsforge Warden", "WebView2"),
		WindowOptions: webview2.WindowOptions{
			Title:  title,
			Width:  DefaultWidth,
			Height: DefaultHeight,
			IconId: 1, // the icon in warden.exe's resources (cmd/warden/winres)
			Center: true,
		},
	})
	if w == nil {
		return a.noWebView2(fallback)
	}
	hwnd := uintptr(w.Window())
	w.SetSize(MinWidth, MinHeight, webview2.HintMin)
	ppath := PlacementPath(localAppData(), a.Name)
	if p, ok := LoadPlacement(ppath); ok {
		setPlacement(hwnd, p)
	}
	w.SetHtml(page(title, "Opening Warden…", ""))

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	var mu sync.Mutex
	last, haveLast := getPlacement(hwnd)
	go func() { // remember where the window is (GetWindowPlacement works from any thread)
		for ctx.Err() == nil {
			time.Sleep(time.Second)
			if p, ok := getPlacement(hwnd); ok && ctx.Err() == nil {
				mu.Lock()
				last, haveLast = p, true
				mu.Unlock()
			}
		}
	}()
	go func() {
		if !a.WaitUp(ctx, 2*time.Second) {
			w.Dispatch(func() { w.SetHtml(page(title, "Starting Warden's background service…", "")) })
			if err := a.startService(); err != nil {
				log.Printf("desktop: %v", err)
				w.Dispatch(func() {
					w.SetHtml(page(title, "Warden's background service isn't running.",
						"Start it from an administrator window with: schtasks /Run /TN \""+a.TaskName+"\" (or restart the computer), then open Warden again."))
				})
				return
			}
			if !a.WaitUp(ctx, 90*time.Second) {
				w.Dispatch(func() {
					w.SetHtml(page(title, "Warden didn't start.", "Its log is warden.log in Warden's data folder ("+a.DataDir+")."))
				})
				return
			}
		}
		c, cancel := context.WithTimeout(ctx, 15*time.Second)
		u := a.StartURL(c)
		cancel()
		w.Dispatch(func() { w.Navigate(u) })
	}()
	w.Run()
	cancel()
	mu.Lock()
	if haveLast {
		if err := SavePlacement(ppath, last); err != nil {
			log.Printf("desktop: couldn't remember the window's place: %v", err)
		}
	}
	mu.Unlock()
	return nil
}

func (a *App) noWebView2(fallback func(string) error) error {
	msg := "Warden's window needs the Microsoft Edge WebView2 Runtime, which is part of Windows 10 and 11 " +
		"but is missing or broken on this computer.\n\nOpen Microsoft's download page now? " +
		"(Until it's installed, Warden opens in your web browser.)\n\n" + WebView2Download
	if messageBox(Title(a.Name), msg, mbYesNo|mbIconWarning) == idYes {
		cmd := exec.Command("rundll32", "url.dll,FileProtocolHandler", WebView2Download)
		cmd.SysProcAttr = &syscall.SysProcAttr{HideWindow: true}
		cmd.Start()
	}
	if fallback == nil {
		return ErrNoWebView2
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	if !a.WaitUp(ctx, 2*time.Second) {
		if err := a.startService(); err != nil {
			return err
		}
		a.WaitUp(ctx, 90*time.Second)
	}
	return fallback(a.StartURL(ctx))
}

// page is the window's own message page, shown while the service starts or when it can't.
func page(title, head, body string) string {
	return `<!doctype html><html><head><meta charset="utf-8"><title>` + html.EscapeString(title) + `</title><style>
:root{color-scheme:light dark}
body{margin:0;height:100vh;display:flex;align-items:center;justify-content:center;font:16px "Segoe UI",system-ui,sans-serif;background:#0c0a17;color:#ece9f7}
main{max-width:34em;padding:24px;text-align:center}
h1{font-size:20px;font-weight:600;margin:16px 0 8px}
p{color:#a7a2c4;line-height:1.5}
svg{color:#b07cff}
</style></head><body><main>
<svg width="56" height="56" viewBox="0 0 28 28" fill="none" aria-hidden="true"><path d="M14 2 L25 7 V14 C25 20 20 24.5 14 26 C8 24.5 3 20 3 14 V7 Z" stroke="currentColor" stroke-width="2"/><path d="M9 14 L13 18 L19 10" stroke="currentColor" stroke-width="2" stroke-linecap="round"/></svg>
<h1>` + html.EscapeString(head) + `</h1><p>` + html.EscapeString(body) + `</p></main></body></html>`
}
