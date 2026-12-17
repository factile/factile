package cli

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"

	"github.com/factile/factile/internal/atomicfile"
)

func registerHandler() error {
	exe, err := os.Executable()
	if err != nil {
		return err
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return err
	}
	switch runtime.GOOS {
	case "linux":
		data := os.Getenv("XDG_DATA_HOME")
		if data == "" {
			data = filepath.Join(home, ".local", "share")
		}
		dir := filepath.Join(data, "applications")
		if err := os.MkdirAll(dir, 0755); err != nil {
			return err
		}
		if strings.ContainsAny(exe, "\n\r") {
			return fmt.Errorf("unsupported executable path")
		}
		quoted := strings.NewReplacer("%", "%%", "\\", "\\\\\\\\", "\"", "\\\\\"", "$", "\\\\$", "`", "\\\\`").Replace(exe)
		entry := "[Desktop Entry]\nType=Application\nName=Factile\nNoDisplay=true\nExec=\"" + quoted + "\" open-url %u\nMimeType=x-scheme-handler/factile-open;\n"
		if err := atomicfile.Write(filepath.Join(dir, "factile-open.desktop"), []byte(entry), 0644); err != nil {
			return err
		}
		return exec.Command("xdg-mime", "default", "factile-open.desktop", "x-scheme-handler/factile-open").Run()
	case "windows":
		key := `HKCU\Software\Classes\factile-open`
		for _, args := range [][]string{
			{"add", key, "/ve", "/d", "URL:Factile Reference", "/f"},
			{"add", key, "/v", "URL Protocol", "/d", "", "/f"},
			{"add", key + `\shell\open\command`, "/ve", "/d", `"` + exe + `" open-url "%1"`, "/f"},
		} {
			if err := exec.Command("reg.exe", args...).Run(); err != nil {
				return err
			}
		}
		return nil
	case "darwin":
		dir := filepath.Join(home, "Applications")
		if err := os.MkdirAll(dir, 0755); err != nil {
			return err
		}
		app := filepath.Join(dir, "Factile Reference.app")
		script := "on open location address\n do shell script (quoted form of " + strconv.Quote(exe) + " & \" open-url \" & quoted form of address & \" >/dev/null 2>&1 &\")\nend open location"
		if err := exec.Command("/usr/bin/osacompile", "-o", app, "-e", script).Run(); err != nil {
			return err
		}
		plist := filepath.Join(app, "Contents", "Info.plist")
		if err := exec.Command("/usr/bin/plutil", "-replace", "CFBundleURLTypes", "-json", `[{"CFBundleURLName":"com.factile.reference","CFBundleURLSchemes":["factile-open"]}]`, plist).Run(); err != nil {
			return err
		}
		if err := exec.Command("/usr/bin/codesign", "--force", "--sign", "-", app).Run(); err != nil {
			return err
		}
		return exec.Command("/System/Library/Frameworks/CoreServices.framework/Frameworks/LaunchServices.framework/Support/lsregister", "-f", app).Run()
	default:
		return fmt.Errorf("desktop integration unavailable on %s", runtime.GOOS)
	}
}
