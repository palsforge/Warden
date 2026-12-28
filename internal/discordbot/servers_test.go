package discordbot

import (
	"context"
	"encoding/json"
	"os"
	"strings"
	"sync"
	"testing"
	"time"
)

// With one game server the commands are, byte for byte, what Warden registered before it could
// run several (testdata holds that list).
func TestOneServerCommandsUnchanged(t *testing.T) {
	want, err := os.ReadFile("testdata/commands-one-server.json")
	if err != nil {
		t.Fatal(err)
	}
	for name, b := range map[string]*Bot{"no list": {}, "empty list": {MainName: "Palsforge", Extra: func() []Target { return nil }}} {
		got, _ := json.Marshal(b.defs())
		if string(got) != string(want) {
			t.Fatalf("%s: the commands changed:\n%s\nwant:\n%s", name, got, want)
		}
	}
}

// recorder is one game server's panel API as the bot sees it.
type recorder struct {
	mu    sync.Mutex
	name  string
	calls []call
	said  []string
}

func (r *recorder) call(_ context.Context, role, who, method, path string, body any) (int, []byte) {
	r.mu.Lock()
	r.calls = append(r.calls, call{role, who, method, path, body})
	r.mu.Unlock()
	if path == "/api/status" {
		return 200, []byte(`{"online":true,"server":{"servername":"` + r.name + `","version":"v0.7"},"metrics":{"maxplayernum":32,"days":3},"players":[{"name":"Rex-` + r.name + `","level":30,"ping":40,"userId":"steam_` + r.name + `"}]}`)
	}
	return 200, []byte(`{"ok":true}`)
}

func (r *recorder) chat(_ context.Context, text string) error {
	r.mu.Lock()
	r.said = append(r.said, text)
	r.mu.Unlock()
	return nil
}

func (r *recorder) paths() string {
	r.mu.Lock()
	defer r.mu.Unlock()
	var p []string
	for _, c := range r.calls {
		p = append(p, c.path)
	}
	return strings.Join(p, " ")
}

func TestThreeServersOneBot(t *testing.T) {
	f := newFake(t)
	main, a, bb := &recorder{name: "Main world"}, &recorder{name: "World A"}, &recorder{name: "World B"}
	var mu sync.Mutex
	extra := []Target{{Name: "a", Call: a.call}, {Name: "b", Call: bb.call, Chat: bb.chat, ChatChannel: "555555555555555555"}}
	b := &Bot{Cfg: Config{Token: "good-token", Guild: guild, ModRoles: []string{modRole}, AdminRoles: []string{admRole}, ChatChannel: "666666666666666666"}, API: f.srv.URL,
		Call: main.call, Chat: main.chat, MainName: "Main world",
		Extra: func() []Target { mu.Lock(); defer mu.Unlock(); return append([]Target(nil), extra...) }}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go b.Run(ctx)
	<-f.identify
	for i := 0; i < 200 && !strings.HasPrefix(b.State(), "connected"); i++ {
		time.Sleep(10 * time.Millisecond)
	}
	if !strings.HasPrefix(b.State(), "connected") {
		t.Fatalf("state %q", b.State())
	}
	// Every command but /chat has the optional "server" option, last, with the three servers.
	choices := func() map[string][]string {
		f.mu.Lock()
		defer f.mu.Unlock()
		out := map[string][]string{}
		for _, c := range f.commands {
			name := c["name"].(string)
			out[name] = nil
			opts, _ := c["options"].([]any)
			for i, o := range opts {
				o := o.(map[string]any)
				if o["name"] != "server" {
					continue
				}
				if i != len(opts)-1 || o["required"] != false {
					t.Fatalf("/%s: server must be the last option and optional: %v", name, opts)
				}
				for _, ch := range o["choices"].([]any) {
					ch := ch.(map[string]any)
					out[name] = append(out[name], ch["name"].(string)+"="+ch["value"].(string))
				}
			}
		}
		return out
	}
	got := choices()
	if len(got) != len(commands) {
		t.Fatalf("registered %d commands", len(got))
	}
	for name, ch := range got {
		want := "Main world=main a=a b=b"
		if name == "chat" {
			want = ""
		}
		if strings.Join(ch, " ") != want {
			t.Fatalf("/%s: server choices %q, want %q", name, ch, want)
		}
	}
	srv := func(name string) map[string]any { return map[string]any{"name": "server", "value": name} }

	// server=b reaches b and nobody else; the answer says which server it was.
	f.toBot <- interact(2, "1", someUser, []string{admRole}, map[string]any{"name": "save", "options": []any{srv("b")}})
	cb := f.waitCallbacks(1)
	if content(cb[0]) != "[b] World saved." || bb.paths() != "/api/action/save" || main.paths() != "" || a.paths() != "" {
		t.Fatalf("save on b: %q; b %q, main %q, a %q", content(cb[0]), bb.paths(), main.paths(), a.paths())
	}
	// No option, and the main choice: the bot's own server, answered as it always was.
	f.toBot <- interact(2, "2", someUser, []string{admRole}, map[string]any{"name": "save"})
	f.toBot <- interact(2, "3", someUser, []string{admRole}, map[string]any{"name": "save", "options": []any{srv("main")}})
	cb = f.waitCallbacks(3)
	if content(cb[1]) != "World saved." || content(cb[2]) != "World saved." || main.paths() != "/api/action/save /api/action/save" || bb.paths() != "/api/action/save" || a.paths() != "" {
		t.Fatalf("save on main: %q %q; main %q, b %q, a %q", content(cb[1]), content(cb[2]), main.paths(), bb.paths(), a.paths())
	}
	// Roles are the bot's own settings, whichever server is picked.
	f.toBot <- interact(2, "4", someUser, []string{modRole}, map[string]any{"name": "save", "options": []any{srv("a")}})
	cb = f.waitCallbacks(4)
	if !strings.Contains(content(cb[3]), "roles don't allow") || a.paths() != "" {
		t.Fatalf("a moderator saved on a: %q %q", content(cb[3]), a.paths())
	}
	// The player list offered while typing is the picked server's, and a kick goes there.
	f.toBot <- interact(4, "5", someUser, []string{modRole}, map[string]any{"name": "kick", "options": []any{map[string]any{"name": "player", "value": "", "focused": true}, srv("a")}})
	cb = f.waitCallbacks(5)
	if buf, _ := json.Marshal(cb[4]); !strings.Contains(string(buf), "Rex-World A") || strings.Contains(string(buf), "Main world") {
		t.Fatalf("autocomplete for a: %s", buf)
	}
	f.toBot <- interact(2, "6", someUser, []string{modRole}, map[string]any{"name": "kick", "options": []any{map[string]any{"name": "player", "value": "steam_World A"}, srv("a")}})
	cb = f.waitCallbacks(6)
	if content(cb[5]) != "[a] Kicked Rex-World A." || !strings.HasSuffix(a.paths(), "/api/action/kick") || strings.Contains(main.paths(), "kick") {
		t.Fatalf("kick on a: %q; a %q, main %q", content(cb[5]), a.paths(), main.paths())
	}
	// A question names the server, and the button runs on the server that was asked about.
	f.toBot <- interact(2, "7", someUser, []string{admRole}, map[string]any{"name": "stop", "options": []any{srv("b")}})
	cb = f.waitCallbacks(7)
	if !strings.HasPrefix(content(cb[6]), "Are you sure?") || !strings.HasSuffix(content(cb[6]), " Server: b.") {
		t.Fatalf("stop confirm: %q", content(cb[6]))
	}
	yes := cb[6]["data"].(map[string]any)["components"].([]any)[0].(map[string]any)["components"].([]any)[0].(map[string]any)["custom_id"].(string)
	f.toBot <- interact(3, "8", someUser, []string{admRole}, map[string]any{"custom_id": yes})
	f.waitCallbacks(8)
	for i := 0; i < 200 && !strings.HasSuffix(bb.paths(), "/api/server/stop"); i++ {
		time.Sleep(10 * time.Millisecond)
	}
	if !strings.HasSuffix(bb.paths(), "/api/server/stop") || strings.Contains(main.paths(), "stop") || strings.Contains(a.paths(), "stop") {
		t.Fatalf("stop on b: b %q, main %q, a %q", bb.paths(), main.paths(), a.paths())
	}
	// /chat goes by channel: b's channel talks into b's game, not the main one's.
	f.toBot <- interact(2, "9", someUser, nil, map[string]any{"name": "chat", "options": []any{map[string]any{"name": "message", "value": "hello b"}}})
	cb = f.waitCallbacks(9)
	bb.mu.Lock()
	said := strings.Join(bb.said, "|")
	bb.mu.Unlock()
	main.mu.Lock()
	mainSaid := len(main.said)
	main.mu.Unlock()
	if said != "[Discord] pat: hello b" || mainSaid != 0 || !strings.Contains(content(cb[8]), "(to the game)") {
		t.Fatalf("chat in b's channel: b heard %q, main heard %d, answer %q", said, mainSaid, content(cb[8]))
	}
	// A server Warden doesn't have (just removed) or isn't running is refused, never sent elsewhere.
	before := main.paths() + "|" + a.paths() + "|" + bb.paths()
	mu.Lock()
	extra = append(extra, Target{Name: "c", Down: "its folder is gone"})
	mu.Unlock()
	f.toBot <- interact(2, "10", someUser, []string{admRole}, map[string]any{"name": "save", "options": []any{srv("gone")}})
	f.waitCallbacks(10) // answers come back in any order: one at a time
	f.toBot <- interact(2, "11", someUser, []string{admRole}, map[string]any{"name": "save", "options": []any{srv("c")}})
	cb = f.waitCallbacks(11)
	if !strings.Contains(content(cb[9]), "no server named gone") || !strings.Contains(content(cb[10]), "isn't running c right now: its folder is gone") {
		t.Fatalf("unknown and stopped servers: %q %q", content(cb[9]), content(cb[10]))
	}
	if after := main.paths() + "|" + a.paths() + "|" + bb.paths(); after != before {
		t.Fatalf("a refused command still ran: %q -> %q", before, after)
	}
	// A server was added: Refresh registers the commands again, with it among the choices.
	b.Refresh(ctx)
	if got := strings.Join(choices()["status"], " "); got != "Main world=main a=a b=b c=c" {
		t.Fatalf("after adding c: %q", got)
	}
	// Back to one server: the commands lose the option again.
	mu.Lock()
	extra = nil
	mu.Unlock()
	b.Refresh(ctx)
	f.mu.Lock()
	buf, _ := json.Marshal(f.commands)
	f.mu.Unlock()
	if strings.Contains(string(buf), `"server"`) {
		t.Fatalf("one server left, but the commands still have the option: %s", buf)
	}
}
