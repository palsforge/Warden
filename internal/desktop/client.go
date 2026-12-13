package desktop

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"
)

// Status is the part of the panel's GET /api/status the tray uses.
type Status struct {
	Online  bool   `json:"online"`
	Paused  bool   `json:"paused"`
	Stopped bool   `json:"stopped"`
	Error   string `json:"error"`
	Server  *struct {
		Name string `json:"servername"`
	} `json:"server"`
	Metrics *struct {
		Players int `json:"currentplayernum"`
		Max     int `json:"maxplayernum"`
	} `json:"metrics"`
	Players []struct {
		Name string `json:"name"`
	} `json:"players"`
}

// Client talks to the service's local port (this machine, owner, no sign-in): what the tray needs.
type Client struct {
	Base string // http://127.0.0.1:8282
	HTTP *http.Client
	csrf string
}

// longClient is for requests that take a while (a backup can take many minutes).
var longClient = &http.Client{Timeout: 35 * time.Minute}

func (c *Client) http() *http.Client {
	if c.HTTP != nil {
		return c.HTTP
	}
	return &http.Client{Timeout: 10 * time.Second}
}

// Up says whether the service answers on its local port.
func (c *Client) Up(ctx context.Context) bool {
	_, err := c.me(ctx)
	return err == nil
}

func (c *Client) me(ctx context.Context) (string, error) {
	req, _ := http.NewRequestWithContext(ctx, http.MethodGet, c.Base+"/api/me", nil)
	resp, err := c.http().Do(req)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()
	var me struct {
		CSRF  string `json:"csrf"`
		Local bool   `json:"local"`
	}
	if resp.StatusCode != 200 || json.NewDecoder(io.LimitReader(resp.Body, 64<<10)).Decode(&me) != nil {
		return "", fmt.Errorf("the panel answered %s", resp.Status)
	}
	if !me.Local || me.CSRF == "" {
		return "", errors.New("that port isn't Warden's local panel")
	}
	return me.CSRF, nil
}

// Status reads the server's state.
func (c *Client) Status(ctx context.Context) (*Status, error) {
	req, _ := http.NewRequestWithContext(ctx, http.MethodGet, c.Base+"/api/status", nil)
	resp, err := c.http().Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != 200 {
		return nil, fmt.Errorf("the panel answered %s", resp.Status)
	}
	var s Status
	if err := json.NewDecoder(io.LimitReader(resp.Body, 1<<20)).Decode(&s); err != nil {
		return nil, err
	}
	return &s, nil
}

// Post sends one change through the panel's API (the same checked path the panel's buttons use,
// with its CSRF token). It returns the panel's error message when it refuses.
func (c *Client) Post(ctx context.Context, path string, body any) error {
	for try := 0; try < 2; try++ {
		if c.csrf == "" {
			t, err := c.me(ctx)
			if err != nil {
				return err
			}
			c.csrf = t
		}
		b, _ := json.Marshal(body)
		if body == nil {
			b = []byte("{}")
		}
		req, _ := http.NewRequestWithContext(ctx, http.MethodPost, c.Base+path, bytes.NewReader(b))
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("X-CSRF", c.csrf)
		resp, err := c.http().Do(req)
		if err != nil {
			return err
		}
		msg, _ := io.ReadAll(io.LimitReader(resp.Body, 64<<10))
		resp.Body.Close()
		if resp.StatusCode < 300 {
			return nil
		}
		var e struct{ Error string }
		json.Unmarshal(msg, &e)
		if resp.StatusCode == http.StatusForbidden && try == 0 {
			c.csrf = "" // Warden restarted: a new token
			continue
		}
		if e.Error == "" {
			e.Error = strings.TrimSpace(string(msg))
		}
		return errors.New(e.Error)
	}
	return errors.New("the panel refused the request")
}

// RequestTicket asks the service for a desktop ticket for sid. false = this Windows user isn't
// linked to an account (open the local panel instead).
func (c *Client) RequestTicket(ctx context.Context, sid string) (bool, error) {
	b, _ := json.Marshal(map[string]string{"sid": sid})
	req, _ := http.NewRequestWithContext(ctx, http.MethodPost, c.Base+"/api/desktop/ticket", bytes.NewReader(b))
	req.Header.Set("Content-Type", "application/json")
	resp, err := c.http().Do(req)
	if err != nil {
		return false, err
	}
	defer resp.Body.Close()
	var out struct {
		Ticket bool   `json:"ticket"`
		Error  string `json:"error"`
	}
	json.NewDecoder(io.LimitReader(resp.Body, 64<<10)).Decode(&out)
	if resp.StatusCode == http.StatusNotFound {
		return false, nil // an older Warden without desktop tickets
	}
	if resp.StatusCode != 200 {
		return false, fmt.Errorf("desktop ticket: %s %s", resp.Status, out.Error)
	}
	return out.Ticket, nil
}

// Kind is the tray's colour.
type Kind int

const (
	KindUnknown Kind = iota // Warden itself isn't answering
	KindUp
	KindBusy // restarting, starting, or paused until someone joins
	KindDown
)

// Describe turns a status into the tray's colour, its tooltip, and the status line at the top of
// its menu. restarting says a restart was asked for recently (the server being off is expected).
func Describe(s *Status, err error, restarting bool) (Kind, string, string) {
	if err != nil || s == nil {
		return KindUnknown, "Palsforge Warden: the background service isn't answering", "Warden isn't running"
	}
	name := "the server"
	if s.Server != nil && s.Server.Name != "" {
		name = s.Server.Name
	}
	var k Kind
	var line string
	switch {
	case s.Online:
		n, max := len(s.Players), 0
		if s.Metrics != nil {
			max = s.Metrics.Max
			if s.Metrics.Players > n {
				n = s.Metrics.Players
			}
		}
		k, line = KindUp, "Online"
		if max > 0 {
			line += fmt.Sprintf(", %d/%d players", n, max)
		} else {
			line += fmt.Sprintf(", %d %s", n, plural(n, "player", "players"))
		}
	case restarting:
		k, line = KindBusy, "Restarting…"
	case s.Paused:
		k, line = KindBusy, "Paused until someone joins"
	case s.Stopped:
		k, line = KindDown, "Stopped"
	default:
		k, line = KindDown, "Down"
	}
	tip := name + ": " + line
	if r := []rune(tip); len(r) > 120 { // a tray tooltip holds 127 characters
		tip = string(r[:119]) + "…"
	}
	return k, tip, line
}

func plural(n int, one, many string) string {
	if n == 1 {
		return one
	}
	return many
}
