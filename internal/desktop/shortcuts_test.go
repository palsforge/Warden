package desktop

import (
	"strings"
	"testing"
)

func env(m map[string]string) func(string) string { return func(k string) string { return m[k] } }

func TestShortcutPaths(t *testing.T) {
	e := env(map[string]string{"ProgramData": `C:\ProgramData`, "PUBLIC": `C:\Users\Public`, "APPDATA": `C:\Users\moss\AppData\Roaming`})
	s := ShortcutPaths(e, "")
	if s.StartMenu != `C:\ProgramData\Microsoft\Windows\Start Menu\Programs\Palsforge Warden.lnk` {
		t.Errorf("start menu: %s", s.StartMenu)
	}
	if s.Desktop != `C:\Users\Public\Desktop\Palsforge Warden.lnk` {
		t.Errorf("desktop: %s", s.Desktop)
	}
	if s.Startup != `C:\Users\moss\AppData\Roaming\Microsoft\Windows\Start Menu\Programs\Startup\Palsforge Warden tray.lnk` {
		t.Errorf("startup: %s", s.Startup)
	}
	s = ShortcutPaths(env(map[string]string{"ProgramData": `D:\PD\`}), "pvp")
	if s.StartMenu != `D:\PD\Microsoft\Windows\Start Menu\Programs\Palsforge Warden (pvp).lnk` {
		t.Errorf("named instance: %s", s.StartMenu)
	}
	if s.Desktop != `C:\Users\Public\Desktop\Palsforge Warden (pvp).lnk` || s.Startup != "" {
		t.Errorf("defaults without the environment: %+v", s)
	}
}

func TestAppArgs(t *testing.T) {
	if got := strings.Join(AppArgs("desktop", "", ""), " "); got != "desktop" {
		t.Error(got)
	}
	if got := strings.Join(AppArgs("tray", "pvp", `D:\Warden Data`), "|"); got != `tray|-name|pvp|-data|D:\Warden Data` {
		t.Error(got)
	}
}

func TestShortcutScriptQuoting(t *testing.T) {
	ps := ShortcutScript(`C:\Users\Public\Desktop\Palsforge Warden (o'neil).lnk`, `C:\Warden's tools\warden.exe`,
		AppArgs("desktop", "pvp", `D:\Warden Data`), "Palsforge Warden: the panel", true)
	for _, want := range []string{
		`CreateShortcut('C:\Users\Public\Desktop\Palsforge Warden (o''neil).lnk')`,
		`$s.TargetPath='C:\Warden''s tools\warden.exe'`,
		`$s.Arguments='desktop -name pvp -data "D:\Warden Data"'`,
		`$s.WorkingDirectory='C:\Warden''s tools'`,
		`$s.IconLocation='C:\Warden''s tools\warden.exe,0'`,
		`$s.WindowStyle=7`,
		`$s.Save()`,
	} {
		if !strings.Contains(ps, want) {
			t.Errorf("missing %s in\n%s", want, ps)
		}
	}
	if strings.Contains(ShortcutScript(`a.lnk`, `C:\w.exe`, nil, "", false), "WindowStyle=7") {
		t.Error("not minimized: normal window style")
	}
}

func TestTitle(t *testing.T) {
	if Title("") != "Palsforge Warden" || Title("pvp") != "Palsforge Warden (pvp)" {
		t.Fatal("title")
	}
}
