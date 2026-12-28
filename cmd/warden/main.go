// Command warden is Palsforge Warden: an admin tool for a Palworld dedicated server.
package main

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"log"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"time"

	"github.com/palsforge/warden/internal/config"
	"github.com/palsforge/warden/internal/discordbot"
	"github.com/palsforge/warden/internal/instances"
	"github.com/palsforge/warden/internal/palworld"
	"github.com/palsforge/warden/internal/servers"
	"github.com/palsforge/warden/internal/store"
	"github.com/palsforge/warden/internal/web"
)

var version = "0.0.1-dev"

func main() {
	if desktopCommand(os.Args[1:]) { // desktop.go: the Windows desktop app
		return
	}
	if subcommand(os.Args[1:]) {
		return
	}
	if len(os.Args) == 1 && runtime.GOOS == "windows" { // double-clicked: guided setup
		firstRun()
		return
	}
	serverDir := flag.String("server", "", "the Palworld server folder (the one that holds Pal/ and PalServer)")
	listen := flag.String("listen", "127.0.0.1:8282", "the local panel: this machine only, no sign-in")
	publicListen := flag.String("public-listen", "127.0.0.1:8284", "the read-only status page's port, when it's on in Warden settings (warden remote public on publishes it)")
	adminListen := flag.String("admin-listen", "127.0.0.1:8283", "the administration port for remote admins (sign-in required); warden remote on publishes it")
	dataDir := flag.String("data", store.DefaultDir(), "where Warden keeps its own data")
	check := flag.Bool("check", false, "check the setup, print what works, and exit")
	name := flag.String("name", "", "this Warden's instance name when one machine runs several servers (e.g. pvp); each has its own data and ports")
	flag.Parse()
	set := map[string]bool{}
	flag.Visit(func(f *flag.Flag) { set[f.Name] = true })
	if *name != "" {
		if err := instances.ValidName(*name); err != nil {
			log.Fatal(err)
		}
		if !set["data"] {
			*dataDir = instanceData(*name)
		}
		p := loadPorts(*dataDir)
		if p.Local == "" {
			p.Local, p.Admin, p.Public = instances.Ports(store.DefaultDir())
			savePorts(*dataDir, p)
		}
		if !set["listen"] {
			*listen = p.Local
		}
		if !set["admin-listen"] {
			*adminListen = p.Admin
		}
		if !set["public-listen"] {
			*publicListen = p.Public
		}
	}
	if *serverDir == "" {
		*serverDir = findServer()
	}
	if *serverDir == "" {
		fmt.Fprint(os.Stderr, "Warden couldn't find your Palworld server. Say where it is, for example:\n  warden -server C:\\PalServer\n\n"+usage)
		pauseIfDoubleClicked()
		os.Exit(2)
	}
	st, err := config.ReadSettings(config.SettingsPath(*serverDir))
	if err != nil {
		log.Fatalf("could not read the server's settings: %v", err)
	}
	log.Print(st.Describe())
	if !st.RESTEnabled || !st.PasswordIsSet {
		log.Fatal(errRESTOff)
	}
	if *check {
		game := palworld.New("127.0.0.1", st.RESTPort, st.AdminPassword)
		info, err := withTimeout(15*time.Second, game.Info)
		if err != nil {
			fmt.Println("REST API: NOT OK -", err)
			os.Exit(1)
		}
		fmt.Printf("REST API: OK - %s %s\n", info.ServerName, info.Version)
		if m, err := withTimeout(15*time.Second, game.Metrics); err == nil {
			fmt.Printf("Metrics: OK - %d/%d players, %.1f FPS, up %ds\n", m.CurrentPlayers, m.MaxPlayers, m.ServerFPS, m.Uptime)
		}
		return
	}
	if err := os.MkdirAll(*dataDir, 0o700); err == nil {
		if f, err := os.OpenFile(filepath.Join(*dataDir, "warden.log"), os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600); err == nil {
			log.SetOutput(io.MultiWriter(os.Stderr, f)) // a service has no console
		}
	}
	if runtime.GOOS == "windows" { // installs from before rc.4 have Task Scheduler's 3-day limit (task.go)
		go func(task string) {
			switch res, err := fixTaskSettings(task); {
			case err != nil:
				log.Print(err)
			case res == "fixed":
				log.Printf("startup task %q: removed Windows' 3-day run limit and turned on restart after a failure (from Warden's next start)", task)
			}
		}(taskNameFor(*name))
	}
	var bot *discordbot.Bot // started below, once the list of servers is known
	u, err := buildUnit(context.Background(), unitOpts{ServerDir: *serverDir, DataDir: *dataDir, Version: version, TagName: *name,
		Ini: st, PublicURL: "http://" + *publicListen + "/", Restart: restartSelf, StartBot: func(b *discordbot.Bot) { bot = b }})
	if err != nil {
		log.Fatal(err)
	}
	srv := u.Srv
	if os.MkdirAll(store.DefaultDir(), 0o700) == nil { // the instance list
		protectDir(store.DefaultDir())
	}
	srv.Desktop = desktopTickets(*dataDir, *name, *listen, *adminListen, srv.Store, srv.Auth) // desktop.go
	log.Printf("Warden %s: panel on http://%s/ (this machine only, no sign-in); administration port %s (sign-in); data in %s", version, *listen, *adminListen, *dataDir)
	srv.Instances = &web.InstancesInfo{MainData: store.DefaultDir(), Self: *name}
	// The other game servers this Warden looks after (added in the panel), behind the same ports.
	hub := &web.Hub{Main: srv, MainData: *dataDir, MainServerDir: *serverDir, Restart: restartSelf}
	go func() { // tell the other Wardens on this machine where this one is
		for {
			e := instances.Entry{Name: *name, ServerDir: *serverDir, Local: *listen, Admin: *adminListen, Public: *publicListen, Tag: u.Tag}
			if b, err := os.ReadFile(filepath.Join(*dataDir, "remote-url.txt")); err == nil {
				e.Remote = strings.TrimSpace(string(b))
			}
			c, cancel := context.WithTimeout(context.Background(), 10*time.Second)
			if in, err := u.Game.Info(c); err == nil {
				e.ServerName = in.ServerName
			} else {
				e.ServerName = filepath.Base(*serverDir)
			}
			cancel()
			for _, x := range hub.Units() { // the servers it runs: another Warden must not take them
				if x.Srv != nil {
					e.Also = append(e.Also, x.ServerDir)
				}
			}
			instances.Announce(store.DefaultDir(), e)
			time.Sleep(time.Minute)
		}
	}()
	hub.Held = func(e servers.Entry) error { return servers.HeldByOther(store.DefaultDir(), *name, e) }
	hub.Build = func(e servers.Entry) (*web.Server, error) {
		return extraUnit(context.Background(), e, *dataDir, srv.Auth, *listen, *publicListen)
	}
	extra, err := servers.Load(*dataDir)
	if err != nil {
		log.Printf("the list of extra servers (%s) can't be used: %v; only the first server runs", servers.File(*dataDir), err)
	}
	if bot != nil { // one bot for every server: its commands follow the list
		bot.Extra = botTargets(hub)
		hub.Changed = func() { go bot.Refresh(context.Background()) }
	}
	hub.StartAll(extra)
	if bot != nil {
		go bot.Run(context.Background())
	}
	log.Fatal(hub.Listen(*listen, *adminListen, *publicListen))
}

// instanceData is a named instance's own data folder.
func instanceData(name string) string { return filepath.Join(store.DefaultDir(), "instances", name) }

type ports struct{ Local, Admin, Public string }

// loadPorts returns the ports a named instance chose the first time it ran (kept, so its
// bookmarks and Tailscale address don't move).
func loadPorts(data string) ports {
	var p ports
	if b, err := os.ReadFile(filepath.Join(data, "ports.json")); err == nil {
		json.Unmarshal(b, &p)
	}
	return p
}

func savePorts(data string, p ports) {
	os.MkdirAll(data, 0o700)
	b, _ := json.Marshal(p)
	os.WriteFile(filepath.Join(data, "ports.json"), b, 0o600)
}

// crashLogDir is where UE4SS's log lives under the server folder.
func crashLogDir() string {
	if runtime.GOOS == "windows" {
		return filepath.Join("Pal", "Binaries", "Win64")
	}
	return filepath.Join("Pal", "Binaries", "Linux")
}
