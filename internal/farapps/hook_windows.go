package farapps

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
)

// On Windows a moved app gets an entry in the Start menu that opens it from
// the other computer. Its own shortcuts still open the copy here.

func shortcut(r Rule) string {
	clean := strings.Map(func(c rune) rune {
		if c < 32 || strings.ContainsRune(`<>:"/\|?*`, c) {
			return '-'
		}
		return c
	}, r.Name+" on "+r.ComputerName)
	return filepath.Join(os.Getenv("APPDATA"), `Microsoft\Windows\Start Menu\Programs`, clean+".lnk")
}

func hook(dir, key string, r Rule, _ []byte) error {
	exe, err := os.Executable()
	if err != nil {
		return err
	}
	// The names go through the environment, never into the script.
	cmd := exec.Command("powershell.exe", "-NoProfile", "-NonInteractive", "-Command",
		`$s=(New-Object -ComObject WScript.Shell).CreateShortcut($env:TE_LNK); $s.TargetPath=$env:TE_EXE; $s.Arguments=$env:TE_ARGS; $s.IconLocation=$env:TE_EXE; $s.Save()`)
	cmd.Env = append(os.Environ(), "TE_LNK="+shortcut(r), "TE_EXE="+exe, "TE_ARGS=--app "+syscall.EscapeArg(key))
	cmd.SysProcAttr = &syscall.SysProcAttr{HideWindow: true, CreationFlags: 0x08000000}
	return cmd.Run()
}

func unhook(dir, key string, r Rule) error { return os.Remove(shortcut(r)) }

func openHere(dir, id, page string) error {
	if page != "" && isFirefox(id) {
		return exec.Command("rundll32", "url.dll,FileProtocolHandler", page).Start()
	}
	return exec.Command("explorer.exe", `shell:AppsFolder\`+id).Start()
}

func firefoxFolders() []string {
	return []string{filepath.Join(os.Getenv("APPDATA"), `Mozilla\Firefox`)}
}

// firefoxOpen reports whether Firefox has the profile open: it holds a file
// there that nothing else can then open.
func firefoxOpen(profile string) bool {
	p := filepath.Join(profile, "parent.lock")
	if _, err := os.Stat(p); err != nil {
		return false
	}
	f, err := os.OpenFile(p, os.O_RDWR, 0)
	if err != nil {
		return true
	}
	f.Close()
	return false
}
