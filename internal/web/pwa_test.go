package web

import (
	"io"
	"net/http"
	"strings"
	"testing"
)

// The panel can be added to a phone's home screen: the page links a manifest and icons, the
// manifest is served with the right type, and the security policy lets the browser read it.
func TestPanelCanBeAddedToAPhoneHomeScreen(t *testing.T) {
	c, _, _ := setup(t)
	get := func(p string) (*http.Response, string) {
		resp, err := http.Get(c.base + p)
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		b, _ := io.ReadAll(resp.Body)
		return resp, string(b)
	}
	resp, page := get("/")
	for _, want := range []string{`rel="manifest"`, `rel="apple-touch-icon"`, `apple-mobile-web-app-capable`} {
		if !strings.Contains(page, want) {
			t.Fatalf("index.html is missing %s", want)
		}
	}
	if csp := resp.Header.Get("Content-Security-Policy"); !strings.Contains(csp, "manifest-src 'self'") {
		t.Fatalf("the security policy would block the manifest: %s", csp)
	}
	resp, body := get("/manifest.webmanifest")
	if resp.StatusCode != 200 || !strings.HasPrefix(resp.Header.Get("Content-Type"), "application/manifest+json") || !strings.Contains(body, `"display": "standalone"`) {
		t.Fatalf("manifest: %d %q", resp.StatusCode, resp.Header.Get("Content-Type"))
	}
	for _, icon := range []string{"/icon-192.png", "/icon-512.png", "/icon-maskable-512.png", "/apple-touch-icon.png"} {
		resp, b := get(icon)
		if resp.StatusCode != 200 || resp.Header.Get("Content-Type") != "image/png" || len(b) < 1000 {
			t.Fatalf("%s: %d %q %d bytes", icon, resp.StatusCode, resp.Header.Get("Content-Type"), len(b))
		}
	}
}
