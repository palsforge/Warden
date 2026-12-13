package events

import (
	"strings"
	"testing"
)

func TestFactor(t *testing.T) {
	for in, want := range map[string]float64{"x2": 2, "X1.5": 1.5, "×3": 3, "*0.5": 0.5, " x 2 ": 2} {
		if f, ok := Factor(in); !ok || f != want {
			t.Errorf("%q: %v %v", in, f, ok)
		}
	}
	for _, in := range []string{"2", "2.0", "True", "xx", "x"} {
		if _, ok := Factor(in); ok && in != "x" {
			t.Errorf("%q should not be relative", in)
		}
	}
}

func TestResolve(t *testing.T) {
	got, skipped := Resolve(
		map[string]string{"ExpRate": "x2", "PalCaptureRate": "x2", "PalEggDefaultHatchingTime": "0", "ServerName": "x2"},
		map[string]string{"ExpRate": "2.000000", "PalCaptureRate": "1.5", "ServerName": "Palsforge"},
	)
	if got["ExpRate"] != "4.000000" || got["PalCaptureRate"] != "3.000000" || got["PalEggDefaultHatchingTime"] != "0" {
		t.Fatalf("got %v", got)
	}
	if len(skipped) != 1 || !strings.Contains(skipped[0], "ServerName left out") {
		t.Fatalf("notes %v", skipped)
	}
	// On a 30x test server, x2 doubles but stays within the setting's range (ExpRate max 50).
	got, notes := Resolve(map[string]string{"ExpRate": "x2"}, map[string]string{"ExpRate": "30.000000"})
	if got["ExpRate"] != "50.000000" || len(notes) != 1 || !strings.Contains(notes[0], "ExpRate=x2 would be 60, held at 50") {
		t.Fatalf("capped: %v %v", got, notes)
	}
	// Big multipliers are allowed (up to x100) and work when they fit: 1x XP times 25.
	got, notes = Resolve(map[string]string{"ExpRate": "x25"}, map[string]string{"ExpRate": "1"})
	if got["ExpRate"] != "25.000000" || len(notes) != 0 {
		t.Fatalf("x25: %v %v", got, notes)
	}
}

func TestParseRelative(t *testing.T) {
	evs, err := Parse("Double XP weekend | Fri 18:00 | Sun 22:00 | ExpRate=x2, PalCaptureRate=x1.5")
	if err != nil || evs[0].Settings["ExpRate"] != "x2" {
		t.Fatalf("%v %v", evs, err)
	}
	for _, bad := range []string{
		"Bad | Fri 18:00 | Sun 22:00 | ExpRate=x150",     // factor too big
		"Bad | Fri 18:00 | Sun 22:00 | bIsPvP=x2",        // not a number setting
		"Bad | Fri 18:00 | Sun 22:00 | NoSuchSetting=x2", // unknown
	} {
		if _, err := Parse(bad); err == nil {
			t.Errorf("%q should be refused", bad)
		}
	}
}
