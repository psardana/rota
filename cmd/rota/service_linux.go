package main

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
)

// On Linux the daemon is a systemd user unit, started at login. A machine that
// should run Rota from boot, before anyone logs in, needs lingering turned on
// once with `loginctl enable-linger`, which may ask for an admin password, so
// Rota prints that step instead of running it.

const unitName = "rota.service"

func unitPath() string {
	dir := os.Getenv("XDG_CONFIG_HOME")
	if !filepath.IsAbs(dir) {
		home, _ := os.UserHomeDir()
		dir = filepath.Join(home, ".config")
	}
	return filepath.Join(dir, "systemd", "user", unitName)
}

// unitQuote quotes a path for ExecStart; systemd also expands % specifiers.
func unitQuote(s string) string {
	s = strings.NewReplacer(`\`, `\\`, `"`, `\"`, "%", "%%").Replace(s)
	return `"` + s + `"`
}

func systemctl(args ...string) error {
	if _, err := exec.LookPath("systemctl"); err != nil {
		return errors.New("systemd was not found. Start Rota however this system starts programs at login: rota daemon")
	}
	return runQuiet("systemctl", append([]string{"--user"}, args...)...)
}

func installService(bin string, port int) error {
	unit := fmt.Sprintf(`[Unit]
Description=Rota, decides when jobs may use this computer

[Service]
ExecStart=%s daemon --port %d
Restart=always
RestartSec=2
StandardOutput=append:%s
StandardError=append:%s

[Install]
WantedBy=default.target
`, unitQuote(bin), port, logPath(), logPath())
	if _, err := exec.LookPath("systemctl"); err != nil {
		return errors.New("systemd was not found. Start Rota however this system starts programs at login: " + bin + " daemon")
	}
	if err := os.MkdirAll(filepath.Dir(unitPath()), 0o755); err != nil {
		return err
	}
	if err := os.WriteFile(unitPath(), []byte(unit), 0o644); err != nil {
		return err
	}
	if err := systemctl("daemon-reload"); err != nil {
		// No user session bus (a container, or ssh without lingering): leave nothing half-installed.
		_ = os.Remove(unitPath())
		return fmt.Errorf("systemd's user manager is not reachable (%v). Log in to a desktop or run `loginctl enable-linger` first, or start Rota by hand: %s daemon", err, bin)
	}
	if err := systemctl("enable", unitName); err != nil {
		return err
	}
	if err := systemctl("restart", unitName); err != nil {
		return err
	}
	fmt.Printf("Rota runs in the background now and starts at login.\nDashboard: http://127.0.0.1:%d\nLog: %s\n", port, logPath())
	if !lingering() {
		fmt.Println("To run it from boot, before anyone logs in: loginctl enable-linger")
	}
	return nil
}

// lingering says whether systemd already starts this user's services at boot.
func lingering() bool {
	out, err := exec.Command("loginctl", "show-user", strconv.Itoa(os.Getuid()), "-p", "Linger", "--value").Output()
	return err == nil && strings.TrimSpace(string(out)) == "yes"
}

func removeService() error {
	if _, err := os.Stat(unitPath()); os.IsNotExist(err) {
		return nil
	}
	_ = systemctl("disable", "--now", unitName)
	if err := os.Remove(unitPath()); err != nil && !os.IsNotExist(err) {
		return err
	}
	return systemctl("daemon-reload")
}

func serviceStatus() ([]string, bool) {
	if _, err := os.Stat(unitPath()); err != nil {
		return nil, false
	}
	out, err := exec.Command("systemctl", "--user", "show", unitName,
		"-p", "ActiveState", "-p", "SubState", "-p", "MainPID", "-p", "ExecMainStatus").Output()
	if err != nil {
		return []string{"installed, but systemd did not answer"}, true
	}
	v := map[string]string{}
	for _, line := range strings.Split(strings.TrimSpace(string(out)), "\n") {
		if k, val, ok := strings.Cut(line, "="); ok {
			v[k] = val
		}
	}
	return []string{
		"state = " + v["ActiveState"] + " (" + v["SubState"] + ")",
		"pid = " + v["MainPID"],
		"last exit code = " + v["ExecMainStatus"],
	}, true
}
