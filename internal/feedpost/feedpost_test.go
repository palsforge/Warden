package feedpost

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"
)

const rssTpl = `<?xml version="1.0" encoding="UTF-8"?>
<rss version="2.0"><channel><title>Palsforge news</title>%s</channel></rss>`

func item(slug, title, date string) string {
	return fmt.Sprintf(`<item><title>%s</title><link>https://palsforge.com/news.php?post=%s</link><guid isPermaLink="true">https://palsforge.com/news.php?post=%s</guid><pubDate>%s</pubDate><category>Update</category><description>Summary of %s &amp; more</description></item>`, title, slug, slug, date, title)
}

type fake struct {
	mu    sync.Mutex
	feed  string
	posts []map[string]any
}

func (f *fake) server(t *testing.T) *httptest.Server {
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		f.mu.Lock()
		defer f.mu.Unlock()
		if r.Method == "GET" {
			io.WriteString(w, f.feed)
			return
		}
		var m map[string]any
		json.NewDecoder(r.Body).Decode(&m)
		f.posts = append(f.posts, m)
		w.WriteHeader(204)
	}))
	t.Cleanup(s.Close)
	return s
}

func TestParseRSSAndAtom(t *testing.T) {
	site, es, err := Parse([]byte(fmt.Sprintf(rssTpl, item("a", "Three weeks to go: what&#039;s new", "Mon, 07 Dec 2026 00:00:00 -0600"))))
	if err != nil || site != "Palsforge news" || len(es) != 1 || es[0].Title != "Three weeks to go: what's new" || es[0].Summary != "Summary of Three weeks to go: what's new & more" || es[0].Date.Day() != 7 {
		t.Fatalf("%q %+v %v", site, es, err)
	}
	atomFeed := `<feed xmlns="http://www.w3.org/2005/Atom"><title>Blog</title><entry><title>Hello</title><id>tag:x,1</id><link rel="alternate" href="https://x.example/hello"/><published>2026-12-06T10:00:00Z</published><summary>&lt;p&gt;Hi there&lt;/p&gt;</summary></entry></feed>`
	site, es, err = Parse([]byte(atomFeed))
	if err != nil || site != "Blog" || len(es) != 1 || es[0].Link != "https://x.example/hello" || es[0].Summary != "Hi there" || es[0].ID != "tag:x,1" {
		t.Fatalf("atom: %q %+v %v", site, es, err)
	}
	if _, _, err := Parse([]byte("<html>not a feed")); err == nil {
		t.Fatal("HTML isn't a feed")
	}
}

func TestPostsNewEntriesOnce(t *testing.T) {
	f := &fake{feed: fmt.Sprintf(rssTpl, item("new", "New post", "Mon, 07 Dec 2026 00:00:00 -0600")+item("old", "Old post", "Tue, 01 Dec 2026 00:00:00 -0600"))}
	s := f.server(t)
	now := time.Date(2026, 12, 7, 18, 0, 0, 0, time.UTC)
	p := &Poster{Cfg: Config{On: true, Feed: s.URL + "/feed.php", Webhook: s.URL + "/hook"}, DataDir: t.TempDir(), Now: func() time.Time { return now }, Log: func(string, ...any) {}}
	// Turning it on: only the recent newest post goes out, the archive doesn't.
	if n, err := p.Once(context.Background()); err != nil || n != 1 {
		t.Fatalf("first: %d %v", n, err)
	}
	e := f.posts[0]["embeds"].([]any)[0].(map[string]any)
	if e["title"] != "New post" || e["url"] != "https://palsforge.com/news.php?post=new" || !strings.Contains(e["footer"].(map[string]any)["text"].(string), "Update") {
		t.Fatalf("embed %v", e)
	}
	if _, has := f.posts[0]["content"]; has {
		t.Fatal("no mention unless asked")
	}
	// Nothing new: nothing posted.
	if n, _ := p.Once(context.Background()); n != 0 {
		t.Fatalf("repeat posted %d", n)
	}
	// A new post appears: it goes out once.
	f.mu.Lock()
	f.feed = fmt.Sprintf(rssTpl, item("newer", "Newer post", "Wed, 09 Dec 2026 00:00:00 -0600")+item("new", "New post", "Mon, 07 Dec 2026 00:00:00 -0600"))
	f.mu.Unlock()
	if n, err := p.Once(context.Background()); err != nil || n != 1 || len(f.posts) != 2 {
		t.Fatalf("newer: %d %v %d", n, err, len(f.posts))
	}
	// A restart remembers what went out.
	p2 := &Poster{Cfg: p.Cfg, DataDir: p.DataDir, Now: p.Now, Log: p.Log}
	if n, _ := p2.Once(context.Background()); n != 0 {
		t.Fatalf("after restart posted %d", n)
	}
}

func TestOldNewsIsNotAnnouncedWhenTurnedOn(t *testing.T) {
	f := &fake{feed: fmt.Sprintf(rssTpl, item("old", "Old post", "Tue, 01 Dec 2026 00:00:00 -0600"))}
	s := f.server(t)
	p := &Poster{Cfg: Config{On: true, Feed: s.URL, Webhook: s.URL + "/hook", Mention: "<@&123456789012>"}, DataDir: t.TempDir(), Now: func() time.Time { return time.Date(2026, 12, 20, 0, 0, 0, 0, time.UTC) }, Log: func(string, ...any) {}}
	if n, _ := p.Once(context.Background()); n != 0 || len(f.posts) != 0 {
		t.Fatalf("posted %d", n)
	}
	f.mu.Lock()
	f.feed = fmt.Sprintf(rssTpl, item("x", "Event night", "Sun, 20 Dec 2026 00:00:00 -0600")+item("old", "Old post", "Tue, 01 Dec 2026 00:00:00 -0600"))
	f.mu.Unlock()
	if n, _ := p.Once(context.Background()); n != 1 {
		t.Fatalf("new one: %d", n)
	}
	if f.posts[0]["content"] != "<@&123456789012>" {
		t.Fatalf("mention %v", f.posts[0])
	}
	am := f.posts[0]["allowed_mentions"].(map[string]any)
	if r, _ := am["roles"].([]any); len(r) != 1 || r[0] != "123456789012" {
		t.Fatalf("only that role may be pinged: %v", am)
	}
}

func TestCheck(t *testing.T) {
	ok := Config{On: true, Feed: "https://palsforge.com/feed.php", Webhook: "https://discord.com/api/webhooks/1/abc", Mention: "@here"}
	if err := ok.Check(); err != nil {
		t.Fatal(err)
	}
	if (Config{}).Check() != nil {
		t.Fatal("off and empty is fine")
	}
	for _, c := range []Config{
		{On: true, Feed: "ftp://x", Webhook: ok.Webhook},
		{On: true, Feed: ok.Feed},
		{On: true, Feed: ok.Feed, Webhook: "https://evil.example/hook"},
		{On: true, Feed: ok.Feed, Webhook: ok.Webhook, Mention: "@someone"},
	} {
		if c.Check() == nil {
			t.Errorf("%+v should be refused", c)
		}
	}
}
