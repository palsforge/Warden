package main

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/palsforge/warden/internal/config"
	"github.com/palsforge/warden/internal/discordbot"
	"github.com/palsforge/warden/internal/servers"
	"github.com/palsforge/warden/internal/web"
)

// One Warden, three game servers, and Discord bot settings in two of them: only the first
// server's bot is started, and it reaches each server's own panel and game chat.
func TestOneBotForEveryServer(t *testing.T) {
	root, err := os.MkdirTemp("", "warden-bot")
	if err != nil {
		t.Fatal(err)
	}
	ctx, stop := context.WithCancel(context.Background())
	t.Cleanup(func() { stop(); os.RemoveAll(root) }) // the units' routines outlive the test; best effort
	data := filepath.Join(root, "data")
	dirs := map[string]string{"": fakeGameDir(t, root, "Main world", "Moss"), "a": fakeGameDir(t, root, "World A", "Ash"), "b": fakeGameDir(t, root, "World B", "Birch")}

	// A stand-in for Discord that refuses every token, and counts who asks.
	var asked atomic.Int32
	discord := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		asked.Add(1)
		w.WriteHeader(401)
		io.WriteString(w, `{"message":"401: Unauthorized"}`)
	}))
	t.Cleanup(discord.Close)
	// A stand-in for server b's PalDefender: it keeps what is broadcast into b's game.
	var mu sync.Mutex
	var heard []string
	pd := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasSuffix(r.URL.Path, "Broadcast") {
			b, _ := io.ReadAll(r.Body)
			mu.Lock()
			heard = append(heard, string(b))
			mu.Unlock()
		}
		io.WriteString(w, `{}`)
	}))
	t.Cleanup(pd.Close)

	settings := func(name string, edit func(*config.Warden)) {
		dir := data
		if name != "" {
			dir = servers.DataDir(data, name)
		}
		quietSettings(t, dir, dirs[name])
		w, _, err := config.Load(dir, dirs[name])
		if err != nil {
			t.Fatal(err)
		}
		edit(&w)
		if err := w.Check(); err != nil {
			t.Fatal(err)
		}
		if err := config.Save(dir, w); err != nil {
			t.Fatal(err)
		}
	}
	botCfg := discordbot.Config{Token: "not-a-real-token", Guild: "111111111111111111", AdminRoles: []string{"333333333333333333"}}
	settings("", func(w *config.Warden) { w.DiscordBot = botCfg })
	settings("a", func(w *config.Warden) { w.DiscordBot = botCfg }) // a whole bot of its own: must not start
	settings("b", func(w *config.Warden) {                          // only a chat channel
		w.DiscordBot.ChatChannel = "555555555555555555"
		w.PalDef.URL, w.PalDef.Token = pd.URL, "t"
	})
	for _, n := range []string{"a", "b"} {
		if _, err := servers.Add(data, dirs[""], servers.Entry{Name: n, ServerDir: dirs[n]}); err != nil {
			t.Fatal(err)
		}
	}

	var bots []*discordbot.Bot
	u, err := buildUnit(ctx, unitOpts{ServerDir: dirs[""], DataDir: data, Version: "test", StartBot: func(b *discordbot.Bot) { bots = append(bots, b) }})
	if err != nil {
		t.Fatal(err)
	}
	hub := &web.Hub{Main: u.Srv, MainData: data, MainServerDir: dirs[""]}
	hub.Build = func(e servers.Entry) (*web.Server, error) {
		return extraUnit(ctx, e, data, u.Srv.Auth, "127.0.0.1:1", "127.0.0.1:2")
	}
	list, _ := servers.Load(data)
	for _, e := range list {
		if err := hub.Start(e); err != nil {
			t.Fatal(err)
		}
	}
	if len(bots) != 1 || u.Srv.Bot != bots[0] || bots[0].MainName != "Main world" {
		t.Fatalf("exactly the first server's bot is handed over to be started, got %d", len(bots))
	}
	units := hub.Units()
	if _, own := units[0].Srv.Bot.(*discordbot.Bot); own || units[0].Srv.Bot == nil || !strings.Contains(units[0].Srv.Bot.State(), "first server's bot") {
		t.Fatalf("server a has bot settings: it must say the first server's bot answers, and have no bot of its own: %#v", units[0].Srv.Bot)
	}
	if units[1].Srv.Bot != nil {
		t.Fatalf("server b has no bot settings: %#v", units[1].Srv.Bot)
	}
	// Running the one bot is the only thing that talks to Discord: one request, refused, stopped.
	bot := bots[0]
	bot.API, bot.Extra = discord.URL, botTargets(hub)
	bot.Run(ctx)
	time.Sleep(200 * time.Millisecond) // anything else that wanted to connect has had its chance
	if n := asked.Load(); n != 1 || !strings.Contains(bot.State(), "refused the bot token") {
		t.Fatalf("Discord was asked %d times (state %q); one bot means once", n, bot.State())
	}

	// The bot's targets lead to each server's own panel and chat.
	ts := bot.Extra()
	if len(ts) != 2 || ts[0].Name != "a" || ts[1].Name != "b" || ts[0].Call == nil || ts[1].Call == nil {
		t.Fatalf("targets: %+v", ts)
	}
	status := func(c discordbot.Call) string {
		code, body := c(ctx, discordbot.RoleModerator, "discord:pat", "GET", "/api/status", nil)
		if code != 200 {
			t.Fatalf("status: %d %s", code, body)
		}
		return string(body)
	}
	for name, c := range map[string]discordbot.Call{"Main world": bot.Call, "World A": ts[0].Call, "World B": ts[1].Call} {
		got := status(c)
		for _, other := range []string{"Main world", "World A", "World B"} {
			if strings.Contains(got, other) != (other == name) {
				t.Fatalf("the call for %s answered about %s: %s", name, other, got)
			}
		}
	}
	if ts[0].Chat != nil || ts[0].ChatChannel != "" || bot.Chat != nil {
		t.Fatal("only server b has a chat channel")
	}
	if ts[1].ChatChannel != "555555555555555555" || ts[1].Chat == nil {
		t.Fatalf("server b's chat channel: %+v", ts[1])
	}
	if err := ts[1].Chat(ctx, "[Discord] pat: hello"); err != nil {
		t.Fatal(err)
	}
	mu.Lock()
	defer mu.Unlock()
	if len(heard) != 1 || !strings.Contains(heard[0], "[Discord] pat: hello") {
		t.Fatalf("server b's game heard %q", heard)
	}
}
