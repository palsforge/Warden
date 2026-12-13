package events

import (
	"fmt"
	"math"
	"strconv"
	"strings"

	"github.com/palsforge/warden/internal/gamesettings"
)

// Factor reads a relative value: "x2", "×1.5" or "*2" mean "the server's normal value times that".
// It reports false for an ordinary (absolute) value such as "2".
func Factor(v string) (float64, bool) {
	v = strings.TrimSpace(v)
	for _, p := range []string{"x", "X", "×", "*"} {
		if rest, ok := strings.CutPrefix(v, p); ok {
			f, err := strconv.ParseFloat(strings.TrimSpace(rest), 64)
			return f, err == nil
		}
	}
	return 0, false
}

// MaxFactor is the largest multiplier an event may use.
const MaxFactor = 100

// CheckRelative checks a relative value: the setting must be a number and the factor from 0.1 to MaxFactor.
func CheckRelative(key, v string) error {
	f, ok := Factor(v)
	if !ok {
		return nil
	}
	if f < 0.1 || f > MaxFactor || math.IsNaN(f) {
		return fmt.Errorf("%s=%s: a multiplier must be from x0.1 to x%d", key, v, MaxFactor)
	}
	o, known := gamesettings.Lookup(key)
	if !known {
		return fmt.Errorf("%s isn't an option Warden knows (check the spelling on the Game settings page)", key)
	}
	if o.Type != "float" && o.Type != "int" {
		return fmt.Errorf("%s=%s: only number settings can be multiplied", key, v)
	}
	return nil
}

// Resolve turns an event's settings into the values to write, given the server's normal values:
// "x2" becomes twice the normal value (kept within the setting's range, whole numbers for whole-number
// settings); absolute values pass through unchanged. A relative value whose normal value isn't a
// number is left out, and a value held at the setting's limit is reported, both in notes.
func Resolve(settings, normal map[string]string) (map[string]string, []string) {
	out := map[string]string{}
	var notes []string
	for k, v := range settings {
		f, rel := Factor(v)
		if !rel {
			out[k] = v
			continue
		}
		base, err := strconv.ParseFloat(strings.TrimSpace(normal[k]), 64)
		if err != nil {
			notes = append(notes, fmt.Sprintf("%s left out: its normal value %q isn't a number", k, normal[k]))
			continue
		}
		n := base * f
		o, known := gamesettings.Lookup(k)
		if known && o.Max > o.Min {
			if c := math.Min(math.Max(n, o.Min), o.Max); c != n {
				notes = append(notes, fmt.Sprintf("%s=%s would be %s, held at %s (the most Warden allows for it)", k, v, trim(n), trim(c)))
				n = c
			}
		}
		if known && o.Type == "int" {
			out[k] = strconv.Itoa(int(math.Round(n)))
		} else {
			out[k] = strconv.FormatFloat(n, 'f', 6, 64)
		}
	}
	return out, notes
}

func trim(f float64) string { return strconv.FormatFloat(f, 'f', -1, 64) }
