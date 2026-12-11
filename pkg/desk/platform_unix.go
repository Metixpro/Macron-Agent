//go:build !windows

package desk

import (
	"errors"
	"net"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"

	"golang.org/x/crypto/ssh/agent"
)

func hideWindow(*exec.Cmd) {}

func sshAgent() agent.ExtendedAgent {
	sock := os.Getenv("SSH_AUTH_SOCK")
	if sock == "" {
		return nil
	}
	c, err := net.Dial("unix", sock)
	if err != nil {
		return nil
	}
	return agent.NewClient(c)
}

func wslAvailable() bool { return false }

func reveal(path string, folder bool) error {
	if runtime.GOOS == "darwin" {
		if folder {
			return exec.Command("open", "-R", path).Start()
		}
		return exec.Command("open", path).Start()
	}
	if folder {
		path = filepath.Dir(path)
	}
	return exec.Command("xdg-open", path).Start()
}

func openDirectory(dir string) error {
	if runtime.GOOS == "darwin" {
		return exec.Command("open", dir).Start()
	}
	return exec.Command("xdg-open", dir).Start()
}

func findChromeBinary() string {
	for _, name := range []string{"google-chrome", "google-chrome-stable", "chromium", "chromium-browser"} {
		if p, err := exec.LookPath(name); err == nil && p != "" {
			return p
		}
	}
	return ""
}

func openExternalBrowser(raw string, preferChrome bool) error {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil {
		return err
	}
	scheme := strings.ToLower(u.Scheme)
	switch scheme {
	case "http", "https", "mailto", "chrome":
	default:
		return errors.New("unsupported external URL scheme")
	}
	if (preferChrome || scheme == "chrome") && scheme != "mailto" {
		if runtime.GOOS == "darwin" {
			if err := exec.Command("open", "-a", "Google Chrome", u.String()).Start(); err == nil {
				return nil
			}
		} else if bin := findChromeBinary(); bin != "" {
			if err := exec.Command(bin, u.String()).Start(); err == nil {
				return nil
			}
		}
		if scheme == "chrome" {
			return errors.New("Google Chrome was not found on this computer")
		}
	}
	if runtime.GOOS == "darwin" {
		return exec.Command("open", u.String()).Start()
	}
	return exec.Command("xdg-open", u.String()).Start()
}
