package desktop

import (
	"context"
	"fmt"
	"log"
	"sync"
	"time"

	"fyne.io/systray"
)

// RunTray shows Warden's tray icon until "Quit tray". The background service keeps running.
func (a *App) RunTray() error {
	logToFile("tray.log")
	if err := a.setup(); err != nil {
		return err
	}
	if !singleInstance(mutexName("tray", a.Name)) {
		return nil // already in the tray
	}
	systray.Run(a.trayReady, nil)
	return nil
}

func (a *App) openWindow() {
	if focusWindow(Title(a.Name)) {
		return
	}
	if err := StartDetached(a.Exe, AppArgs("desktop", a.Name, a.DataArg)); err != nil {
		log.Printf("tray: couldn't open the window: %v", err)
	}
}

func (a *App) trayReady() {
	title := Title(a.Name)
	systray.SetIcon(TrayIcon(KindUnknown))
	systray.SetTitle(title)
	systray.SetTooltip(title + ": checking…")
	status := systray.AddMenuItem("Checking…", "")
	status.Disable()
	systray.AddSeparator()
	open := systray.AddMenuItem("Open Warden", "Open the panel in its window")
	backup := systray.AddMenuItem("Back up now", "Make a backup of the world, settings and mods")
	restart := systray.AddMenuItem("Restart server…", "Restart the game server (players are warned first)")
	systray.AddSeparator()
	quit := systray.AddMenuItem("Quit tray", "Hide this icon; Warden keeps running in the background")
	systray.SetOnTapped(a.openWindow)

	var mu sync.Mutex
	var restartAt time.Time
	var sawDown bool // the server went down after the restart was asked for
	var players int
	var backingUp bool
	refresh := func() {
		ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
		s, err := a.client().Status(ctx)
		cancel()
		mu.Lock()
		restarting := !restartAt.IsZero() && time.Since(restartAt) < 10*time.Minute
		if restarting && s != nil && !s.Online {
			sawDown = true
		}
		if restarting && s != nil && s.Online && sawDown {
			restartAt, restarting = time.Time{}, false // back up: the restart is over
		}
		players = 0
		if s != nil {
			players = len(s.Players)
		}
		busy := backingUp
		mu.Unlock()
		k, tip, line := Describe(s, err, restarting)
		if busy {
			tip += " (backing up)"
		}
		systray.SetIcon(TrayIcon(k))
		systray.SetTooltip(tip)
		status.SetTitle(line)
		if err != nil {
			backup.Disable()
			restart.Disable()
		} else {
			if !busy {
				backup.Enable()
			}
			restart.Enable()
		}
	}
	go func() {
		refresh()
		tick := time.NewTicker(10 * time.Second)
		defer tick.Stop()
		for {
			select {
			case <-tick.C:
				refresh()
			case <-open.ClickedCh:
				a.openWindow()
			case <-backup.ClickedCh:
				mu.Lock()
				backingUp = true
				mu.Unlock()
				backup.Disable()
				backup.SetTitle("Backing up…")
				go func() {
					ctx, cancel := context.WithTimeout(context.Background(), 35*time.Minute)
					err := (&Client{Base: a.client().Base, HTTP: longClient}).Post(ctx, "/api/backups/now", nil)
					cancel()
					mu.Lock()
					backingUp = false
					mu.Unlock()
					backup.SetTitle("Back up now")
					backup.Enable()
					if err != nil {
						messageBox(title, "The backup didn't work:\n\n"+err.Error(), mbOK|mbIconError)
					} else {
						messageBox(title, "Backup made (and copied to the second place, if you've set one up).", mbOK|mbIconInfo)
					}
					refresh()
				}()
			case <-restart.ClickedCh:
				mu.Lock()
				n := players
				mu.Unlock()
				minutes, q := 0, "Restart the game server now?"
				if n > 0 {
					minutes = 1
					q = fmt.Sprintf("Restart the game server? %d %s online; they'll get a 1-minute warning in game first.", n, plural(n, "player is", "players are"))
				}
				if messageBox(title, q, mbYesNo|mbIconQuest) != idYes {
					continue
				}
				ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
				err := a.client().Post(ctx, "/api/server/restart", map[string]int{"minutes": minutes})
				cancel()
				if err != nil {
					messageBox(title, "Warden didn't restart the server:\n\n"+err.Error(), mbOK|mbIconError)
					continue
				}
				mu.Lock()
				restartAt, sawDown = time.Now(), false
				mu.Unlock()
				refresh()
			case <-quit.ClickedCh:
				systray.Quit()
				return
			}
		}
	}()
}
