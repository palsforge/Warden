package main

import (
	"encoding/base64"
	"fmt"
	"os/exec"
	"strings"
	"syscall"
	"unicode/utf16"
)

// fixTaskSettings makes sure Warden's startup task has no run limit and restarts after a failure
// (task.go says why). It returns "none", "ok" or "fixed". Changing the settings never stops the
// running Warden.
func fixTaskSettings(taskName string) (string, error) {
	u := utf16.Encode([]rune(taskSettingsScript(taskName)))
	b := make([]byte, 2*len(u))
	for i, r := range u {
		b[2*i], b[2*i+1] = byte(r), byte(r>>8)
	}
	cmd := exec.Command("powershell", "-NoProfile", "-NonInteractive", "-EncodedCommand", base64.StdEncoding.EncodeToString(b))
	cmd.SysProcAttr = &syscall.SysProcAttr{HideWindow: true}
	out, err := cmd.Output()
	res := strings.TrimSpace(string(out))
	if err != nil {
		return "", fmt.Errorf("couldn't check the startup task's settings: %v %s", err, res)
	}
	if i := strings.LastIndexByte(res, '\n'); i >= 0 { // the last line is the answer
		res = strings.TrimSpace(res[i+1:])
	}
	return res, nil
}
