package appwindow

import (
	"encoding/json"
	"os/exec"
	"strings"
	"syscall"
)

// Installed lists the apps in this computer's Start menu. An app's ID opens
// it from the system's own folder of apps.
func Installed() []App {
	cmd := exec.Command("powershell.exe", "-NoProfile", "-NonInteractive", "-Command",
		`[Console]::OutputEncoding=[Text.Encoding]::UTF8; ConvertTo-Json -Compress @(Get-StartApps | Select-Object Name,AppID)`)
	cmd.SysProcAttr = &syscall.SysProcAttr{HideWindow: true, CreationFlags: 0x08000000}
	out, err := cmd.Output()
	if err != nil {
		return nil
	}
	return startApps(out)
}

func startApps(out []byte) []App {
	var list []struct{ Name, AppID string }
	if json.Unmarshal([]byte(strings.TrimPrefix(string(out), "\ufeff")), &list) != nil {
		return nil
	}
	apps := []App{}
	for _, a := range list {
		n, id := strings.ToLower(a.Name), strings.ToLower(a.AppID)
		// Installers leave web links, manuals and removers beside the app.
		if a.Name == "" || strings.HasPrefix(id, "http") || strings.Contains(n, "uninstall") || strings.HasSuffix(id, ".txt") || strings.HasSuffix(id, ".chm") ||
			strings.HasSuffix(id, ".pdf") || strings.HasSuffix(id, ".html") || strings.HasSuffix(id, ".url") || strings.HasPrefix(n, "trace engine") {
			continue
		}
		apps = append(apps, App{ID: a.AppID, Name: a.Name, Web: strings.Contains(n, "firefox") || strings.Contains(n, "chrome") || strings.Contains(n, "edge")})
	}
	return apps
}
