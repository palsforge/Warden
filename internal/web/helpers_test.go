package web

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/cookiejar"
	"strings"
	"testing"
)

// bearer calls the API with a bearer token: no cookie, no CSRF (an API key).
func (c *client) bearer(method, path, tok, body string) (int, map[string]any) {
	req, _ := http.NewRequest(method, c.base+path, strings.NewReader(body))
	if body != "" {
		req.Header.Set("Content-Type", "application/json")
	}
	if tok != "" {
		req.Header.Set("Authorization", "Bearer "+tok)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		c.t.Fatal(err)
	}
	defer resp.Body.Close()
	var out map[string]any
	b, _ := io.ReadAll(resp.Body)
	json.Unmarshal(b, &out)
	return resp.StatusCode, out
}

func signIn(t *testing.T, c *client, name string) {
	_, out := c.do("POST", "/api/login", map[string]string{"name": name, "password": "correct horse battery"}, false)
	if out["csrf"] == nil {
		t.Fatalf("sign in %s: %v", name, out)
	}
	c.csrf = out["csrf"].(string)
}

// newJar is an empty cookie jar, for a client of its own.
func newJar() http.CookieJar { j, _ := cookiejar.New(nil); return j }
