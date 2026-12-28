package main

import (
	"context"
	"errors"
	"fmt"
	"log"
	"os"
	"strings"
	"time"

	"github.com/palsforge/warden/internal/auth"
	"github.com/palsforge/warden/internal/broadcast"
	"github.com/palsforge/warden/internal/config"
	"github.com/palsforge/warden/internal/crash"
	"github.com/palsforge/warden/internal/discordbot"
	"github.com/palsforge/warden/internal/events"
	"github.com/palsforge/warden/internal/feedpost"
	"github.com/palsforge/warden/internal/host"
	"github.com/palsforge/warden/internal/instances"
	"github.com/palsforge/warden/internal/mods"
	"github.com/palsforge/warden/internal/monitor"
	"github.com/palsforge/warden/internal/news"
	"github.com/palsforge/warden/internal/nightly"
	"github.com/palsforge/warden/internal/notify"
	"github.com/palsforge/warden/internal/paldefender"
	"github.com/palsforge/warden/internal/palworld"
	"github.com/palsforge/warden/internal/servers"
	"github.com/palsforge/warden/internal/store"
	"github.com/palsforge/warden/internal/web"
	"github.com/palsforge/warden/internal/worlds"
)

// errRESTOff: Warden talks to the game through its REST API, so a server without it can't be run.
var errRESTOff = errors.New("the server's REST API is off or has no AdminPassword: set RESTAPIEnabled=True and an AdminPassword in PalWorldSettings.ini, then restart the server")

// unitOpts says which game server a unit looks after and what it shares with the process.
type unitOpts struct {
	ServerDir string // the Palworld server folder
	DataDir   string // this server's own data: database, settings, backups list
	Version   string
	// TagName: when set and the backup tag is still the default "pal", backups are named after
	// it, so servers sharing a backup folder or bucket never count (or delete) each other's.
	TagName string
	// Auth: the accounts and sessions to use; nil = this unit's own, from its database.
	Auth *auth.Auth
	// Ini: the server's settings when the caller has read them already; nil = read them here.
	Ini *config.Settings
	// PublicURL is where this unit's status page is served, for the log line.
	PublicURL string
	Restart   func() // restarts Warden after a settings change; nil = no restart
	// Name is the server's short name when it is one of the extra servers of this Warden; ""
	// for the server Warden was started for.
	Name string
	// StartBot is given this server's Discord bot when its settings have one, to start it. Only
	// the first server gets one: there is one bot (one connection to Discord) for every server,
	// so an extra server leaves this nil and never starts its own.
	StartBot func(*discordbot.Bot)
}

// sharedBot is what an extra server's settings page shows for the Discord bot.
type sharedBot struct{}

func (sharedBot) State() string {
	return "not started for this server: the first server's bot answers for every server (pick this one with the commands' server option)"
}

// unit is one game server's part of Warden: its panel and everything that runs for it.
type unit struct {
	Srv  *web.Server
	Game *palworld.Client
	Tag  string // the backup name prefix in use
}

// buildUnit wires everything that belongs to one game server: its database, settings, monitor,
// crash watch, nightly routine, backups and panel. It returns an error instead of stopping
// Warden, so the caller decides what one server's trouble means for the others.
// unitLog is where a server's own routines write their log lines. The first server's go to the
// log as they always have; an extra server's start with its short name, so lines from several
// servers in one warden.log can be told apart.
func unitLog(name string) func(format string, a ...any) {
	if name == "" {
		return log.Printf
	}
	return func(format string, a ...any) { log.Printf("["+name+"] "+format, a...) }
}

func buildUnit(ctx context.Context, o unitOpts) (*unit, error) {
	lg := unitLog(o.Name)
	st := o.Ini
	if st == nil {
		var err error
		if st, err = config.ReadSettings(config.SettingsPath(o.ServerDir)); err != nil {
			return nil, fmt.Errorf("could not read the server's settings: %v", err)
		}
		lg("%s", st.Describe())
	}
	if !st.RESTEnabled || !st.PasswordIsSet {
		return nil, errRESTOff
	}
	game := palworld.New("127.0.0.1", st.RESTPort, st.AdminPassword)
	srv := &web.Server{Game: game, Version: o.Version}
	st2, err := store.Open(o.DataDir)
	if err != nil {
		return nil, fmt.Errorf("could not open Warden's data in %s: %v", o.DataDir, err)
	}
	au := o.Auth
	if au == nil {
		if au, err = auth.New(st2.DB); err != nil {
			st2.DB.Close()
			return nil, fmt.Errorf("could not read Warden's accounts: %v", err)
		}
		if n, _ := au.UserCount(); n == 0 {
			lg("no remote accounts yet: on this machine, open the panel (on Windows: Start menu, Palsforge Warden) and add them under Admins")
		}
	}
	srv.Store, srv.Auth = st2, au

	if os.MkdirAll(o.DataDir, 0o700) == nil { // secrets, keys
		protectDir(o.DataDir)
	}
	wcfg, found, err := config.Load(o.DataDir, o.ServerDir)
	if err != nil {
		st2.DB.Close()
		return nil, fmt.Errorf("Warden's settings: %v", err)
	}
	// The roster keeps each player's history per world, so the monitor is told which one is running.
	go monitor.Run(ctx, game, st2, func() string {
		if wcfg.ServerDir == "" {
			return ""
		}
		return worlds.Active(config.SettingsPath(wcfg.ServerDir))
	})
	if o.TagName != "" && wcfg.Backups.Tag == "pal" {
		// Each instance names its backups after itself, so instances sharing a backup folder or
		// bucket never count (or delete) each other's archives.
		wcfg.Backups.Tag = instances.Tag(o.TagName)
	}
	if !found {
		wcfg.Nightly.Enabled = false // nothing runs on its own until the admin has looked at the settings
		if err := config.Save(o.DataDir, wcfg); err == nil {
			lg("wrote default settings to %s; the nightly routine is OFF until you turn it on there", config.ConfigPath(o.DataDir))
		}
	}
	if err := wcfg.Check(); err != nil {
		lg("settings need attention (%s): %v; server control is off", config.ConfigPath(o.DataDir), err)
	} else {
		title := st.ServerName
		if o.Name != "" { // one of several servers: alerts say which, even when two share a game name
			title = strings.TrimSpace("[" + o.Name + "] " + title)
		}
		nt := notify.New(wcfg.Notify, title)
		nt.Log = lg
		var pin func(string) // set once the runner exists
		h := host.New(wcfg, o.DataDir)
		h.Alive = func(ctx context.Context) bool { _, err := game.Info(ctx); return err == nil }
		mm := &mods.Manager{ServerDir: wcfg.ServerDir, DataDir: o.DataDir}
		h.ModsOn = func() bool {
			l, _, err := mm.List()
			for _, m := range l {
				if m.Enabled {
					return true
				}
			}
			return err != nil // can't tell: assume mods, so a hold stays safe
		}
		h.OnEvent = func(e host.Event) {
			lg("server: %s", e.Text)
			st2.AddEvent(e.At, e.Kind, e.Text)
			switch e.Kind {
			case "crash":
				if pin != nil {
					pin("the last backup before the crash at " + e.At.Format("Jan 2 15:04"))
				}
				msg := e.Text + ". Warden is starting it again."
				if hint := crash.Find(wcfg.ServerDir, crashLogDir(), e.At.Add(-10*time.Minute)); hint.Summary != "" {
					msg += "\n" + hint.Summary
					st2.AddEvent(time.Now(), "crash", "why: "+hint.Summary)
				}
				nt.Send(ctx, notify.Urgent, "crash", "The server crashed", msg)
			case "gave-up":
				nt.Send(ctx, notify.Urgent, "gave-up", "The server keeps crashing", e.Text)
			case "update":
				nt.Send(ctx, notify.Info, "", "Game updated", e.Text)
			}
		}
		runner := &nightly.Runner{Log: lg, Cfg: wcfg, Game: nightly.Game{C: game}, Host: h, Store: st2, Notify: nt,
			Mods:    &mods.Manager{ServerDir: wcfg.ServerDir, DataDir: o.DataDir},
			Backups: &nightly.Backups{Cfg: wcfg, DataDir: o.DataDir, Notify: nt}}
		pin = runner.PinLatest
		go runner.Watch(ctx)
		go runner.AutoPause(ctx)
		var feed *news.Feed
		if wcfg.Update.Enabled && wcfg.Update.Soon { // only then does Warden read Steam's news
			feed = &news.Feed{DataDir: o.DataDir}
			srv.News = feed
		}
		go runner.UpdateSoon(ctx, feed)
		if evs, err := events.Parse(wcfg.Events); err == nil {
			go runner.RunEvents(ctx, evs)
		}
		if wcfg.NewsToDiscord.On { // new website news to a Discord channel
			go (&feedpost.Poster{Cfg: wcfg.NewsToDiscord, DataDir: o.DataDir, Log: lg}).Run(ctx)
		}
		var private broadcast.Private
		if pd := paldefender.New(wcfg.PalDef); pd != nil {
			private = pd.Message
		}
		var seenFn broadcast.Seen
		if wcfg.Notify.Joins && nt.Enabled() {
			seenFn = func(joined, left []string) {
				var parts []string
				if len(joined) > 0 {
					parts = append(parts, "Joined: "+strings.Join(joined, ", "))
				}
				if len(left) > 0 {
					parts = append(parts, "Left: "+strings.Join(left, ", "))
				}
				nt.Send(ctx, notify.Info, "", "Players", strings.Join(parts, "\n"))
			}
		}
		if wcfg.Notify.LiveStatus && wcfg.Notify.StatusHook() != "" {
			go func() { // the live status message in Discord, refreshed every 2 minutes
				ls := &notify.LiveStatus{Webhook: wcfg.Notify.StatusHook(), DataDir: o.DataDir}
				for {
					info := notify.StatusInfo{}
					c, cancel := context.WithTimeout(ctx, 15*time.Second)
					if in, err := game.Info(c); err == nil {
						info.Online, info.Name, info.Description = true, in.ServerName, in.Description
						if m, err := game.Metrics(c); err == nil {
							info.Max, info.FPS, info.UptimeSecs, info.Day = m.MaxPlayers, m.ServerFPS, int64(m.Uptime), m.Days
						}
						if ps, err := game.Players(c); err == nil {
							for _, p := range ps {
								info.Players = append(info.Players, p.Name)
							}
						}
					} else {
						info.Name = st.ServerName
					}
					if err := ls.Update(c, info); err != nil {
						lg("discord status: %v", err)
					}
					cancel()
					time.Sleep(2 * time.Minute)
				}
			}()
		}
		var gate broadcast.Gate
		if wcfg.AllowList.On {
			msg := wcfg.AllowList.Message
			if msg == "" {
				msg = "This server is invite-only right now."
			}
			gate = func(userID, name string) string {
				if st2.Allowed(userID) {
					return ""
				}
				st2.Audit("allow-list", "kick", name+" ("+userID+")", "not on the allow-list", true)
				return msg
			}
		}
		go broadcast.Run(ctx, wcfg.Broadcast, game, private, func() bool { b, _ := runner.Busy(); return b }, seenFn, gate, game.Kick)
		srv.Control = &web.Control{Cfg: wcfg, Host: h, Runner: runner}
		srv.PalDef = paldefender.New(wcfg.PalDef)
		go func() { // who has joined: from the game's own records (player saves, PalDefender), every 10 minutes
			for {
				world, saves := worlds.PlayerSaves(wcfg.ServerDir, config.SettingsPath(wcfg.ServerDir))
				if world != "" {
					byUID := map[string]store.GamePlayer{}
					for _, sv := range saves {
						g := store.GamePlayer{UID: store.NormUID(sv.UID)}
						if !sv.Created.IsZero() {
							g.FirstJoined = sv.Created.Unix()
						}
						byUID[g.UID] = g
					}
					if srv.PalDef != nil {
						c, cancel := context.WithTimeout(ctx, 15*time.Second)
						if ps, err := srv.PalDef.Players(c); err == nil {
							for _, p := range ps {
								if g, ok := byUID[store.NormUID(p.PlayerUID)]; ok { // only players with a save in this world
									g.Name, g.Guild = p.Name, p.GuildName
									byUID[g.UID] = g
								}
							}
						}
						cancel()
					}
					list := make([]store.GamePlayer, 0, len(byUID))
					for _, g := range byUID {
						if g.UID != "" {
							list = append(list, g)
						}
					}
					st2.SyncGamePlayers(world, list)
					st2.BackfillWorld(world)
				}
				time.Sleep(10 * time.Minute)
			}
		}()
		if wcfg.StatusPage.On {
			pub := &web.Public{ShowNames: wcfg.StatusPage.ShowNames, Invite: wcfg.StatusPage.Invite, Address: wcfg.StatusPage.Address}
			for _, l := range strings.Split(wcfg.StatusPage.Rules, "\n") {
				if l = strings.TrimSpace(l); l != "" && len(pub.Rules) < 30 {
					pub.Rules = append(pub.Rules, l)
				}
			}
			if ini, err := config.ReadSettings(config.SettingsPath(wcfg.ServerDir)); err == nil {
				pub.Platforms = strings.ReplaceAll(strings.Trim(ini.All["CrossplayPlatforms"], "()"), ",", ", ")
				pub.Password = strings.Trim(ini.All["ServerPassword"], `"`) != ""
			}
			srv.Public = pub
			lg("status page on %s (read-only)", o.PublicURL)
		}
		if pd := paldefender.New(wcfg.PalDef); pd != nil && wcfg.DiscordBot.ChatChannel != "" {
			srv.GameChat, srv.ChatChannel = pd.Broadcast, wcfg.DiscordBot.ChatChannel // /chat in the chat channel talks into the game
		}
		if wcfg.DiscordBot.Enabled() && o.StartBot == nil {
			lg("its settings have a Discord bot, but it is not started: the first server's bot answers for every server (its commands have a server option)")
			srv.Bot = sharedBot{}
		} else if wcfg.DiscordBot.Enabled() {
			bot := &discordbot.Bot{Cfg: wcfg.DiscordBot, Call: srv.BotCall, Log: lg, Chat: srv.GameChat, MainName: st.ServerName}
			srv.Bot = bot
			o.StartBot(bot)
		}
		go h.Supervise(ctx)
		go runner.Schedule(ctx)
		lg("server control: %s mode; nightly routine %s", wcfg.Control.Mode, map[bool]string{true: "at " + wcfg.Nightly.Time, false: "off"}[wcfg.Nightly.Enabled])
	}
	srv.Settings = &web.Settings{DataDir: o.DataDir, Restart: o.Restart}
	return &unit{Srv: srv, Game: game, Tag: wcfg.Backups.Tag}, nil
}

// extraUnit builds a unit for a server from the list of extra servers (package servers). Its
// data lives in its own folder under the main data folder; accounts and sign-in are the main
// unit's.
func extraUnit(ctx context.Context, e servers.Entry, mainData string, au *auth.Auth, listen, publicListen string) (*web.Server, error) {
	data := servers.DataDir(mainData, e.Name)
	if _, err := os.Stat(data); os.IsNotExist(err) {
		if old := instanceData(e.Name); dirExists(old) {
			// Nothing is moved on its own: the old Warden for that server may still be running.
			log.Printf("server %q: an older, separate Warden kept this name's data in %s. This Warden starts fresh in %s. To keep the history, stop Warden, move what is in the old folder into the new one, and start Warden again", e.Name, old, data)
		}
	}
	u, err := buildUnit(ctx, unitOpts{ServerDir: e.ServerDir, DataDir: data, Version: version, TagName: e.Name, Name: e.Name, Auth: au,
		PublicURL: "http://" + publicListen + web.Prefix(e.Name) + "/", Restart: restartSelf})
	if err != nil {
		return nil, err
	}
	log.Printf("server %q: panel on http://%s%s/; data in %s", e.Name, listen, web.Prefix(e.Name), data)
	return u.Srv, nil
}

// botTargets lists the extra servers for the one Discord bot: where a command with that
// server's name goes, and its chat channel if it has one.
func botTargets(h *web.Hub) func() []discordbot.Target {
	return func() []discordbot.Target {
		var out []discordbot.Target
		for _, u := range h.Units() {
			t := discordbot.Target{Name: u.Name, Down: u.Err}
			if u.Srv != nil {
				t.Call, t.Chat, t.ChatChannel = u.Srv.BotCall, u.Srv.GameChat, u.Srv.ChatChannel
			}
			out = append(out, t)
		}
		return out
	}
}

func dirExists(p string) bool {
	fi, err := os.Stat(p)
	return err == nil && fi.IsDir()
}
