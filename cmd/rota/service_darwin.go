package main

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

const serviceLabel = "com.psardana.rota"

func plistPath() string {
	home, _ := os.UserHomeDir()
	return filepath.Join(home, "Library", "LaunchAgents", serviceLabel+".plist")
}

func launchDomain() string { return "gui/" + strconv.Itoa(os.Getuid()) }

func xmlEscape(s string) string {
	r := strings.NewReplacer("&", "&amp;", "<", "&lt;", ">", "&gt;", `"`, "&quot;")
	return r.Replace(s)
}

// stopService unloads the service, if loaded, and waits until launchd has let go of it.
func stopService(domain string) {
	if runQuiet("/bin/launchctl", "bootout", domain+"/"+serviceLabel) != nil {
		return
	}
	for i := 0; i < 50; i++ {
		if exec.Command("/bin/launchctl", "print", domain+"/"+serviceLabel).Run() != nil {
			return
		}
		time.Sleep(100 * time.Millisecond)
	}
}

func installService(bin string, port int) error {
	domain := launchDomain()
	if err := os.MkdirAll(filepath.Dir(plistPath()), 0o755); err != nil {
		return err
	}
	plist := fmt.Sprintf(`<?xml version="1.0" encoding="UTF-8"?>
<!DOCTYPE plist PUBLIC "-//Apple//DTD PLIST 1.0//EN" "http://www.apple.com/DTDs/PropertyList-1.0.dtd">
<plist version="1.0">
<dict>
  <key>Label</key><string>%s</string>
  <key>ProgramArguments</key>
  <array>
    <string>%s</string>
    <string>daemon</string>
    <string>--port</string>
    <string>%d</string>
  </array>
  <key>RunAtLoad</key><true/>
  <key>KeepAlive</key><true/>
  <key>ProcessType</key><string>Background</string>
  <key>StandardOutPath</key><string>%s</string>
  <key>StandardErrorPath</key><string>%s</string>
</dict>
</plist>
`, serviceLabel, xmlEscape(bin), port, xmlEscape(logPath()), xmlEscape(logPath()))
	stopService(domain)
	if err := os.WriteFile(plistPath(), []byte(plist), 0o644); err != nil {
		return err
	}
	// launchd can refuse a bootstrap for a moment after a bootout; try a few times.
	var err error
	for i := 0; i < 5; i++ {
		if err = runQuiet("/bin/launchctl", "bootstrap", domain, plistPath()); err == nil {
			break
		}
		time.Sleep(time.Second)
	}
	if err != nil {
		return err
	}
	fmt.Printf("Rota runs in the background now and starts at login.\nDashboard: http://127.0.0.1:%d\nLog: %s\n", port, logPath())
	return nil
}

func removeService() error {
	stopService(launchDomain())
	if err := os.Remove(plistPath()); err != nil && !os.IsNotExist(err) {
		return err
	}
	return nil
}

func serviceStatus() ([]string, bool) {
	out, err := exec.Command("/bin/launchctl", "print", launchDomain()+"/"+serviceLabel).CombinedOutput()
	if err != nil {
		return nil, false
	}
	var lines []string
	for _, line := range strings.Split(string(out), "\n") {
		l := strings.TrimSpace(line)
		if strings.HasPrefix(l, "state =") || strings.HasPrefix(l, "pid =") || strings.HasPrefix(l, "last exit code") {
			lines = append(lines, l)
		}
	}
	return lines, true
}
