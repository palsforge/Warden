package main

import (
	"strings"
	"testing"
)

func TestTaskSettingsScript(t *testing.T) {
	s := taskSettingsScript("Palsforge Warden (o'brien)")
	for _, want := range []string{
		`-TaskName 'Palsforge Warden (o''brien)'`, // single quotes doubled inside a PowerShell string
		`$s.ExecutionTimeLimit = 'PT0S'`,
		`$s.RestartCount = 999`,
		`$s.RestartInterval = 'PT1M'`,
		`'none'`, `'ok'`, `'fixed'`,
	} {
		if !strings.Contains(s, want) {
			t.Errorf("script lacks %q:\n%s", want, s)
		}
	}
	if strings.Count(s, "-TaskName") != 2 {
		t.Errorf("the task should be named twice (get and set):\n%s", s)
	}
}
