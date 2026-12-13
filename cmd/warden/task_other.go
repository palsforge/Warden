//go:build !windows

package main

// fixTaskSettings: there is no Task Scheduler outside Windows (systemd's unit already has
// Restart=always and no run limit).
func fixTaskSettings(string) (string, error) { return "none", nil }
