// Package feedpost posts new entries of a news feed (RSS 2.0 or Atom), such as the server's own
// website news, to a Discord channel through a webhook. It remembers what it has posted, so a
// post goes out once; turning it on posts at most the newest entry, and only if it's recent.
package feedpost

import (
	"bytes"
	"context"
	"encoding/json"
	"encoding/xml"
	"fmt"
	"io"
	"log"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"time"
)

// Config is the settings block "newsToDiscord".
type Config struct {
	On      bool   `json:"on"`
	Feed    string `json:"feed"`    // https://example.com/feed.php
	Webhook string `json:"webhook"` // https://discord.com/api/webhooks/...
	Mention string `json:"mention"` // "", "@everyone", "@here" or a role as <@&123>
}

var roleRe = regexp.MustCompile(`^<@&\d{5,25}>$`)

// Check says what's wrong with the settings, if anything.
func (c Config) Check() error {
	if !c.On && c.Feed == "" && c.Webhook == "" {
		return nil
	}
	if u, err := url.Parse(c.Feed); c.On && (err != nil || (u.Scheme != "https" && u.Scheme != "http") || u.Host == "") {
		return fmt.Errorf("newsToDiscord.feed must be the web address of a news feed (https://...)")
	}
	if c.Webhook != "" && !strings.HasPrefix(c.Webhook, "https://discord.com/api/webhooks/") && !strings.HasPrefix(c.Webhook, "https://discordapp.com/api/webhooks/") {
		return fmt.Errorf("newsToDiscord.webhook must be a Discord webhook address (https://discord.com/api/webhooks/...)")
	}
	if c.On && c.Webhook == "" {
		return fmt.Errorf("newsToDiscord needs a Discord webhook for the channel to post in")
	}
	if m := c.Mention; m != "" && m != "@everyone" && m != "@here" && !roleRe.MatchString(m) {
		return fmt.Errorf("newsToDiscord.mention must be empty, @everyone, @here or a role written as <@&role id>")
	}
	return nil
}

// Entry is one news post.
type Entry struct {
	ID, Title, Link, Summary, Tag string
	Date                          time.Time
}

type rss struct {
	Channel struct {
		Title string `xml:"title"`
		Items []struct {
			Title       string `xml:"title"`
			Link        string `xml:"link"`
			GUID        string `xml:"guid"`
			PubDate     string `xml:"pubDate"`
			Description string `xml:"description"`
			Category    string `xml:"category"`
		} `xml:"item"`
	} `xml:"channel"`
}

type atom struct {
	Title   string `xml:"title"`
	Entries []struct {
		Title string `xml:"title"`
		ID    string `xml:"id"`
		Links []struct {
			Href string `xml:"href,attr"`
			Rel  string `xml:"rel,attr"`
		} `xml:"link"`
		Updated   string `xml:"updated"`
		Published string `xml:"published"`
		Summary   string `xml:"summary"`
	} `xml:"entry"`
}

var tagRe = regexp.MustCompile(`<[^>]*>`)

func clean(s string) string {
	s = tagRe.ReplaceAllString(s, "")
	r := strings.NewReplacer("&amp;", "&", "&lt;", "<", "&gt;", ">", "&quot;", `"`, "&#039;", "'", "&#39;", "'", "&nbsp;", " ")
	return strings.Join(strings.Fields(r.Replace(s)), " ")
}

func when(s string) time.Time {
	for _, f := range []string{time.RFC1123Z, time.RFC1123, time.RFC3339, "Mon, 2 Jan 2006 15:04:05 -0700", "2006-01-02"} {
		if t, err := time.Parse(f, strings.TrimSpace(s)); err == nil {
			return t
		}
	}
	return time.Time{}
}

// Parse reads an RSS 2.0 or Atom feed, newest first as the feed lists them.
func Parse(b []byte) (title string, out []Entry, err error) {
	var r rss
	if err = xml.Unmarshal(b, &r); err == nil && len(r.Channel.Items) > 0 {
		for _, it := range r.Channel.Items {
			id := strings.TrimSpace(it.GUID)
			if id == "" {
				id = strings.TrimSpace(it.Link)
			}
			out = append(out, Entry{ID: id, Title: clean(it.Title), Link: strings.TrimSpace(it.Link), Summary: clean(it.Description), Tag: clean(it.Category), Date: when(it.PubDate)})
		}
		return clean(r.Channel.Title), out, nil
	}
	var a atom
	if err = xml.Unmarshal(b, &a); err != nil {
		return "", nil, fmt.Errorf("the feed isn't RSS or Atom: %w", err)
	}
	for _, e := range a.Entries {
		link := ""
		for _, l := range e.Links {
			if l.Rel == "" || l.Rel == "alternate" {
				link = l.Href
				break
			}
		}
		d := when(e.Published)
		if d.IsZero() {
			d = when(e.Updated)
		}
		id := strings.TrimSpace(e.ID)
		if id == "" {
			id = link
		}
		out = append(out, Entry{ID: id, Title: clean(e.Title), Link: link, Summary: clean(e.Summary), Date: d})
	}
	return clean(a.Title), out, nil
}

type state struct {
	Feed string   `json:"feed"`
	Seen []string `json:"seen"`
}

// Poster checks the feed and posts what's new.
type Poster struct {
	Cfg     Config
	DataDir string
	Client  *http.Client
	Now     func() time.Time
	Log     func(format string, a ...any)
}

func (p *Poster) path() string { return filepath.Join(p.DataDir, "news-to-discord.json") }

func (p *Poster) load() (state, bool) {
	var s state
	b, err := os.ReadFile(p.path())
	if err != nil || json.Unmarshal(b, &s) != nil || s.Feed != p.Cfg.Feed {
		return state{Feed: p.Cfg.Feed}, false
	}
	return s, true
}

func (p *Poster) save(s state) {
	if len(s.Seen) > 200 {
		s.Seen = s.Seen[len(s.Seen)-200:]
	}
	b, _ := json.MarshalIndent(s, "", "  ")
	os.WriteFile(p.path(), b, 0o600)
}

// Run checks the feed a minute after starting and then every 10 minutes.
func (p *Poster) Run(ctx context.Context) {
	t := time.NewTimer(time.Minute)
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
		if n, err := p.Once(ctx); err != nil {
			p.logf("news to Discord: %v", err)
		} else if n > 0 {
			p.logf("news to Discord: posted %d", n)
		}
		t.Reset(10 * time.Minute)
	}
}

func (p *Poster) logf(f string, a ...any) {
	if p.Log != nil {
		p.Log(f, a...)
		return
	}
	log.Printf(f, a...)
}

// Once checks the feed and posts new entries (oldest first, at most 5 a time); it returns how
// many it posted. The first look at a feed only marks what's there as seen, except that the
// newest entry is posted if it's from the last 3 days, so turning it on announces today's news
// without repeating the whole archive.
func (p *Poster) Once(ctx context.Context) (int, error) {
	if !p.Cfg.On {
		return 0, nil
	}
	now := time.Now
	if p.Now != nil {
		now = p.Now
	}
	body, err := p.get(ctx)
	if err != nil {
		return 0, err
	}
	site, entries, err := Parse(body)
	if err != nil {
		return 0, err
	}
	st, known := p.load()
	seen := map[string]bool{}
	for _, id := range st.Seen {
		seen[id] = true
	}
	var fresh []Entry
	for i, e := range entries {
		if e.ID == "" || seen[e.ID] {
			continue
		}
		if !known && !(i == 0 && !e.Date.IsZero() && now().Sub(e.Date) < 72*time.Hour) {
			st.Seen = append(st.Seen, e.ID) // already there when this was turned on
			continue
		}
		fresh = append(fresh, e)
	}
	sort.SliceStable(fresh, func(a, b int) bool { return fresh[a].Date.Before(fresh[b].Date) })
	if len(fresh) > 5 {
		fresh = fresh[:5]
	}
	posted := 0
	for _, e := range fresh {
		if err := p.post(ctx, site, e); err != nil {
			p.save(st)
			return posted, fmt.Errorf("posting %q: %w", e.Title, err)
		}
		st.Seen = append(st.Seen, e.ID)
		posted++
		p.save(st)
		time.Sleep(time.Second) // stay well inside Discord's webhook rate limit
	}
	p.save(st)
	return posted, nil
}

func (p *Poster) client() *http.Client {
	if p.Client != nil {
		return p.Client
	}
	return &http.Client{Timeout: 20 * time.Second}
}

func (p *Poster) get(ctx context.Context) ([]byte, error) {
	req, err := http.NewRequestWithContext(ctx, "GET", p.Cfg.Feed, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("User-Agent", "Palsforge-Warden (news to Discord)")
	resp, err := p.client().Do(req)
	if err != nil {
		return nil, fmt.Errorf("reading the feed: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != 200 {
		return nil, fmt.Errorf("reading the feed: %s", resp.Status)
	}
	return io.ReadAll(io.LimitReader(resp.Body, 2<<20))
}

func cut(s string, n int) string {
	if r := []rune(s); len(r) > n {
		return string(r[:n-1]) + "…"
	}
	return s
}

func (p *Poster) post(ctx context.Context, site string, e Entry) error {
	embed := map[string]any{"title": cut(e.Title, 256), "description": cut(e.Summary, 2000), "color": 0xFF8A3D}
	if strings.HasPrefix(e.Link, "https://") || strings.HasPrefix(e.Link, "http://") {
		embed["url"] = e.Link
	}
	if !e.Date.IsZero() {
		embed["timestamp"] = e.Date.UTC().Format(time.RFC3339)
	}
	foot := site
	if e.Tag != "" {
		foot = strings.TrimSpace(e.Tag + " · " + site)
	}
	if foot != "" {
		embed["footer"] = map[string]string{"text": cut(foot, 2048)}
	}
	msg := map[string]any{"embeds": []any{embed}, "allowed_mentions": map[string]any{"parse": []string{}}}
	switch m := p.Cfg.Mention; {
	case m == "@everyone" || m == "@here":
		msg["content"] = m
		msg["allowed_mentions"] = map[string]any{"parse": []string{"everyone"}}
	case roleRe.MatchString(m):
		msg["content"] = m
		msg["allowed_mentions"] = map[string]any{"roles": []string{strings.Trim(m, "<@&>")}}
	}
	b, _ := json.Marshal(msg)
	req, err := http.NewRequestWithContext(ctx, "POST", p.Cfg.Webhook, bytes.NewReader(b))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := p.client().Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode/100 != 2 {
		return fmt.Errorf("Discord answered %s", resp.Status)
	}
	return nil
}
