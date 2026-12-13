package desktop

import _ "embed"

// Tray icons, drawn by icons/gen.go (go generate ./internal/desktop).
//
//go:generate sh -c "cd icons && go run gen.go"
var (
	//go:embed icons/tray-up.ico
	iconUp []byte
	//go:embed icons/tray-down.ico
	iconDown []byte
	//go:embed icons/tray-busy.ico
	iconBusy []byte
	//go:embed icons/tray-unknown.ico
	iconUnknown []byte
)

// TrayIcon is the .ico for a state.
func TrayIcon(k Kind) []byte {
	switch k {
	case KindUp:
		return iconUp
	case KindBusy:
		return iconBusy
	case KindDown:
		return iconDown
	}
	return iconUnknown
}
