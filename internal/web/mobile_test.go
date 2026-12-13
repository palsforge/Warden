package web

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/cookiejar"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/palsforge/warden/internal/auth"
	"github.com/palsforge/warden/internal/store"
)

func init() { os.Setenv("WARDEN_PHONE_APP", "1") } // the phone feature is off unless this is set; these tests are about it

// TestPhoneFeatureIsOffByDefault: with the switch off nothing about pairing is reachable or shown.
func TestPhoneFeatureIsOffByDefault(t *testing.T) {
	t.Setenv("WARDEN_PHONE_APP", "")
	c, _, au := setup(t)
	au.AddUser("owner1", "correct horse battery", auth.Owner)
	signIn(t, c, "owner1")
	_, me := c.do("GET", "/api/me", nil, false)
	if me["phoneApp"] != false {
		t.Fatalf("/api/me should say the phone app is off: %v", me)
	}
	for _, p := range []string{"/api/mobile/info", "/api/mobile/devices"} {
		if st, _ := c.do("GET", p, nil, false); st != 404 {
			t.Fatalf("GET %s with the phone feature off: got %d, want 404", p, st)
		}
	}
	// POST to a route that isn't there: the static file server answers 404 or 405
	if st, _ := c.do("POST", "/api/mobile/pair-code", map[string]string{}, true); st != 404 && st != 405 {
		t.Fatalf("pair-code with the phone feature off: got %d, want 404 or 405", st)
	}
	if st, _ := c.bearer("POST", "/api/mobile/pair", "", `{"code":"AAAA-AAAA","device_name":"x"}`); st != 404 && st != 405 {
		t.Fatalf("pair with the phone feature off: got %d, want 404 or 405", st)
	}
}

// bearer calls the API as a phone: a token, no cookie, no CSRF.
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

func pairPhone(t *testing.T, c *client, au *auth.Auth, user string) string {
	code, _, err := au.NewPairCode(user, false, "test")
	if err != nil {
		t.Fatal(err)
	}
	st, out := c.bearer("POST", "/api/mobile/pair", "", `{"code":"`+code+`","device_name":"Test phone"}`)
	if st != 200 || out["token"] == nil {
		t.Fatalf("pair: %d %v", st, out)
	}
	return out["token"].(string)
}

func TestPhonePairingFromThePanel(t *testing.T) {
	c, fg, au := setup(t)
	au.AddUser("moss", "correct horse battery", auth.Owner)
	signIn(t, c, "moss")
	if st, _ := c.do("POST", "/api/mobile/pair-code", map[string]string{}, false); st != 403 {
		t.Fatalf("making a code from a browser still needs CSRF, got %d", st)
	}
	st, pc := c.do("POST", "/api/mobile/pair-code", map[string]string{}, true)
	if st != 200 || len(pc["code"].(string)) != 9 || pc["expires"] == nil {
		t.Fatalf("pair code: %d %v", st, pc)
	}
	if pc["link"] != "" || pc["qr"] != "" { // the test server is on 127.0.0.1, with no Tailscale address saved
		t.Fatalf("no address, no link: %v", pc)
	}
	if st, out := c.bearer("POST", "/api/mobile/pair", "", `{"code":"ZZZZ-ZZZZ","device_name":"x"}`); st != 400 || out["error"] == nil {
		t.Fatalf("a wrong code is refused, got %d", st)
	}
	st, p := c.bearer("POST", "/api/mobile/pair", "", `{"code":"`+pc["code"].(string)+`","device_name":"Test phone"}`)
	if st != 200 || p["user"] != "moss" || p["role"] != "owner" || p["api_version"] != float64(MobileAPIVersion) || p["server_name"] != "Test" {
		t.Fatalf("pair: %d %v", st, p)
	}
	tok := p["token"].(string)
	if st, _ := c.bearer("POST", "/api/mobile/pair", "", `{"code":"`+pc["code"].(string)+`","device_name":"Again"}`); st != 400 {
		t.Fatalf("a code works once, got %d", st)
	}

	st, info := c.bearer("GET", "/api/mobile/info", tok, "")
	if st != 200 || info["user"] != "moss" || info["role"] != "owner" || info["warden_version"] != "test" || info["device"] != "Test phone" {
		t.Fatalf("info: %d %v", st, info)
	}
	feats := []string{}
	for _, f := range info["features"].([]any) {
		feats = append(feats, f.(string))
	}
	if !slices.Contains(feats, "status") || !slices.Contains(feats, "ban") || slices.Contains(feats, "server.restart") || slices.Contains(feats, "message") {
		t.Fatalf("features follow the role and what this server has (no server control, no PalDefender here): %v", feats)
	}
	if st, s := c.bearer("GET", "/api/status", tok, ""); st != 200 || s["online"] != true {
		t.Fatalf("a phone reads the status: %d %v", st, s)
	}
	if st, _ := c.bearer("POST", "/api/action/announce", tok, `{"message":"hi from a phone"}`); st != 200 {
		t.Fatalf("a phone posts without a cookie or CSRF, got %d", st)
	}
	if !slices.Contains(fg.calls, "POST /v1/api/announce") {
		t.Fatalf("the announcement reached the game: %v", fg.calls)
	}
	for _, path := range []string{"/api/users", "/api/keys", "/api/mobile/devices", "/api/instances", "/api/positions"} {
		if st, _ := c.bearer("GET", path, tok, ""); st != 403 {
			t.Fatalf("even an owner's phone can't reach %s, got %d", path, st)
		}
	}
	if st, _ := c.bearer("POST", "/api/mobile/pair-code", tok, `{}`); st != 403 {
		t.Fatalf("a phone can't make pairing codes, got %d", st)
	}

	// The panel lists it and revokes it; the phone is told to pair again.
	req, _ := http.NewRequest("GET", c.base+"/api/mobile/devices", nil)
	resp, _ := c.http.Do(req)
	var phones []auth.Phone
	json.NewDecoder(resp.Body).Decode(&phones)
	resp.Body.Close()
	if len(phones) != 1 || phones[0].Device != "Test phone" || phones[0].User != "moss" || phones[0].LastSeen == 0 {
		t.Fatalf("phones: %+v", phones)
	}
	if st, _ := c.do("POST", "/api/mobile/devices/revoke", map[string]int64{"id": phones[0].ID}, true); st != 200 {
		t.Fatalf("revoke: %d", st)
	}
	if st, out := c.bearer("GET", "/api/status", tok, ""); st != 401 || out["pair"] != true {
		t.Fatalf("a revoked phone gets 401 and pair:true at once, got %d %v", st, out)
	}

	a, _ := c.audit()
	for _, want := range []string{"make phone pairing code", "pair phone/false", "pair phone/true", "announce", "revoke phone"} {
		if !slices.Contains(a, want) && !slices.Contains(a, strings.Split(want, "/")[0]) {
			t.Fatalf("audit is missing %q: %v", want, a)
		}
	}
	for _, e := range c.rawAudit() {
		if strings.Contains(e.Who+e.Target+e.Detail, tok) {
			t.Fatal("a token must never reach the audit log")
		}
		if e.Action == "announce" && !strings.Contains(e.Who, "phone") {
			t.Fatalf("what a phone does is audited as that phone: %+v", e)
		}
	}
}

func (c *client) rawAudit() []store.AuditEntry {
	req, _ := http.NewRequest("GET", c.base+"/api/audit", nil)
	resp, err := c.http.Do(req)
	if err != nil {
		c.t.Fatal(err)
	}
	defer resp.Body.Close()
	var a []store.AuditEntry
	json.NewDecoder(resp.Body).Decode(&a)
	return a
}

// audit returns "action" and "action/ok" for each entry.
func (c *client) audit() ([]string, error) {
	var out []string
	for _, e := range c.rawAudit() {
		out = append(out, e.Action, e.Action+map[bool]string{true: "/true", false: "/false"}[e.OK])
	}
	return out, nil
}

func TestPhoneRolesAndPairingRights(t *testing.T) {
	c, _, au := setup(t)
	au.AddUser("mod", "correct horse battery", auth.Moderator)
	au.AddUser("adm", "correct horse battery", auth.Admin)
	signIn(t, c, "mod")
	if st, _ := c.do("POST", "/api/mobile/pair-code", map[string]string{}, true); st != 403 {
		t.Fatalf("a moderator can't make pairing codes in the panel, got %d", st)
	}
	mod := pairPhone(t, c, au, "mod") // the owner can, for them (warden pair -user mod)
	if st, _ := c.bearer("POST", "/api/action/announce", mod, `{"message":"hi"}`); st != 200 {
		t.Fatalf("a moderator's phone announces, got %d", st)
	}
	if st, out := c.bearer("POST", "/api/action/ban", mod, `{"userId":"steam_1"}`); st != 403 || !strings.Contains(out["error"].(string), "role") {
		t.Fatalf("a moderator's phone can't ban, got %d %v", st, out)
	}
	_, info := c.bearer("GET", "/api/mobile/info", mod, "")
	if f := info["features"].([]any); slices.Contains(f, any("ban")) || !slices.Contains(f, any("kick")) {
		t.Fatalf("a moderator's features: %v", f)
	}
	if st, _ := c.bearer("GET", "/api/status", "wm_0000000000000000_"+strings.Repeat("A", 43), ""); st != 401 {
		t.Fatalf("an unknown phone token is refused, got %d", st)
	}

	// An admin sees and revokes only their own phones; the phone can unpair itself.
	c2 := &client{t: t, base: c.base, http: &http.Client{Jar: newJar()}}
	signIn(t, c2, "adm")
	adm := pairPhone(t, c2, au, "adm")
	req, _ := http.NewRequest("GET", c2.base+"/api/mobile/devices", nil)
	resp, _ := c2.http.Do(req)
	var phones []auth.Phone
	json.NewDecoder(resp.Body).Decode(&phones)
	resp.Body.Close()
	if len(phones) != 1 || phones[0].User != "adm" {
		t.Fatalf("an admin sees their own phones only: %+v", phones)
	}
	all, _ := au.Phones()
	for _, p := range all {
		if p.User == "mod" {
			if st, _ := c2.do("POST", "/api/mobile/devices/revoke", map[string]int64{"id": p.ID}, true); st != 404 {
				t.Fatalf("an admin can't revoke someone else's phone, got %d", st)
			}
		}
	}
	if st, _ := c.bearer("POST", "/api/mobile/unpair", adm, `{}`); st != 200 {
		t.Fatalf("unpair: %d", st)
	}
	if st, _ := c.bearer("GET", "/api/mobile/info", adm, ""); st != 401 {
		t.Fatalf("an unpaired phone stops at once, got %d", st)
	}
}

// Every route in the phone table checks the same role as the table says (the table feeds
// /api/mobile/info's features, so the two must agree).
func TestPhoneRouteTableMatchesHandlers(t *testing.T) {
	c, _, au := setup(t)
	toks := map[string]string{}
	for _, role := range []string{auth.Moderator, auth.Admin, auth.Owner} {
		au.AddUser("u-"+role, "correct horse battery", role)
		toks[role] = pairPhone(t, c, au, "u-"+role)
	}
	checked := 0
	for _, m := range mobileRoutes {
		if m.Path == "/api/mobile/unpair" {
			continue // would unpair the test's phone; tested above
		}
		for role, tok := range toks {
			body := ""
			if m.Method == "POST" {
				body = `{}`
			}
			st, _ := c.bearer(m.Method, m.Path, tok, body)
			if st == 404 || st == 405 {
				continue // not on this server (no server control in tests)
			}
			checked++
			if (st == 403) != !auth.Allows(role, m.Min) {
				t.Fatalf("%s %s as %s: got %d, the table says it needs %s", m.Method, m.Path, role, st, m.Min)
			}
		}
	}
	if checked < 20 {
		t.Fatalf("only %d checks ran", checked)
	}
}

func TestPairWrongCodesAreLimited(t *testing.T) {
	c, _, au := setup(t)
	au.AddUser("moss", "correct horse battery", auth.Admin)
	code, _, _ := au.NewPairCode("moss", false, "moss")
	for i := 0; i < 5; i++ {
		c.bearer("POST", "/api/mobile/pair", "", `{"code":"ZZZZ-ZZZZ","device_name":"x"}`)
	}
	if st, _ := c.bearer("POST", "/api/mobile/pair", "", `{"code":"`+code+`","device_name":"x"}`); st != 429 {
		t.Fatalf("after five wrong codes pairing waits (429), got %d", st)
	}
}

func TestDarkThemeIsTheDefault(t *testing.T) {
	c, _, _ := setup(t)
	get := func(path string) string {
		resp, err := http.Get(c.base + path)
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		b, _ := io.ReadAll(resp.Body)
		return string(b)
	}
	page := get("/")
	th, css := strings.Index(page, `<script src="theme.js"></script>`), strings.Index(page, `href="app.css"`)
	if th < 0 || css < 0 || th > css || !strings.Contains(page, `id="theme"`) {
		t.Fatal("theme.js must load in <head> before the stylesheet (no flash of light), and the page needs the theme switch")
	}
	if js := get("/theme.js"); !strings.Contains(js, `theme = "dark"`) || !strings.Contains(js, "try {") {
		t.Fatal("theme.js: dark unless chosen, storage wrapped in try/catch")
	}
	sheet := get("/app.css")
	root := strings.Index(sheet, "color-scheme: dark;")
	light := strings.Index(sheet, `:root[data-theme="light"]`)
	if root < 0 || light < root || strings.Contains(sheet, "prefers-color-scheme: dark") || !strings.Contains(sheet, `(prefers-color-scheme: light) {
  :root[data-theme="system"]`) {
		t.Fatal("app.css: dark tokens on :root, light only by choice or by 'follow system'")
	}
	var b strings.Builder
	publicPage.Execute(&b, map[string]any{})
	if !strings.Contains(b.String(), "color-scheme:dark") || strings.Contains(b.String(), "prefers-color-scheme") {
		t.Fatal("the public status page is dark too")
	}
}

func newJar() http.CookieJar { j, _ := cookiejar.New(nil); return j }

func TestPairCodeLinkUsesTheTailscaleAddress(t *testing.T) {
	c, _, au := setup(t)
	au.AddUser("moss", "correct horse battery", auth.Admin)
	signIn(t, c, "moss")
	req, _ := http.NewRequest("POST", c.base+"/api/mobile/pair-code", strings.NewReader(`{}`))
	req.Host = "box.example.ts.net:8443" // as tailscale serve passes it on
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("X-CSRF", c.csrf)
	for _, ck := range c.http.Jar.Cookies(req.URL) {
		req.AddCookie(ck)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	var out map[string]any
	json.NewDecoder(resp.Body).Decode(&out)
	code, _ := out["code"].(string)
	if out["url"] != "https://box.example.ts.net:8443" || out["link"] != "warden://pair?u=https%3A%2F%2Fbox.example.ts.net%3A8443&c="+code {
		t.Fatalf("link: %v", out)
	}
	if qr, _ := out["qr"].(string); !strings.HasPrefix(qr, "data:image/png;base64,") {
		t.Fatal("the panel gets a QR code image of the link")
	}
}

func TestRemoteURL(t *testing.T) {
	d := t.TempDir()
	if RemoteURL(d) != "" {
		t.Fatal("no file, no address")
	}
	os.WriteFile(filepath.Join(d, "remote-url.txt"), []byte("https://box.example.ts.net:8443/\n"), 0o600)
	if got := RemoteURL(d); got != "https://box.example.ts.net:8443" {
		t.Fatalf("got %q", got)
	}
	os.WriteFile(filepath.Join(d, "remote-url.txt"), []byte("http://box:80"), 0o600)
	if RemoteURL(d) != "" {
		t.Fatal("only an https address")
	}
}
