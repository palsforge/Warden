package notify

import "testing"

func TestStatusHook(t *testing.T) {
	c := Config{DiscordWebhook: "https://discord.com/api/webhooks/1/alerts"}
	if c.StatusHook() != c.DiscordWebhook {
		t.Fatal("without its own webhook the status uses the alerts one")
	}
	c.StatusWebhook = "https://discord.com/api/webhooks/2/status"
	if c.StatusHook() != c.StatusWebhook || c.Check() != nil {
		t.Fatal("its own webhook wins")
	}
	c.StatusWebhook = "https://evil.example/hook"
	if c.Check() == nil {
		t.Fatal("only Discord webhooks")
	}
}
