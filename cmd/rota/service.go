package main

import (
	"errors"
	"flag"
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

func logPath() string {
	home, _ := os.UserHomeDir()
	return filepath.Join(home, "Library", "Logs", "Rota", "rota.log")
}

func runQuiet(name string, args ...string) error {
	out, err := exec.Command(name, args...).CombinedOutput()
	if err != nil {
		return fmt.Errorf("%s %s: %v: %s", name, strings.Join(args, " "), err, strings.TrimSpace(string(out)))
	}
	return nil
}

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

func cmdService(args []string) int {
	if len(args) == 0 {
		return dieUsage(errors.New("use: rota service install|uninstall|status"))
	}
	domain := "gui/" + strconv.Itoa(os.Getuid())
	switch args[0] {
	case "install":
		fs := flag.NewFlagSet("service install", flag.ContinueOnError)
		port := fs.Int("port", portFromEnv(), "port on 127.0.0.1")
		if fs.Parse(args[1:]) != nil {
			return exitUsage
		}
		bin, err := os.Executable()
		if err != nil {
			return die(err)
		}
		if bin, err = filepath.EvalSymlinks(bin); err != nil {
			return die(err)
		}
		if strings.Contains(bin, "go-build") {
			return die(errors.New("install from a built binary (make install), not from go run"))
		}
		if err := os.MkdirAll(filepath.Dir(logPath()), 0o755); err != nil {
			return die(err)
		}
		if err := os.MkdirAll(filepath.Dir(plistPath()), 0o755); err != nil {
			return die(err)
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
`, serviceLabel, xmlEscape(bin), *port, xmlEscape(logPath()), xmlEscape(logPath()))
		stopService(domain)
		if err := os.WriteFile(plistPath(), []byte(plist), 0o644); err != nil {
			return die(err)
		}
		// launchd can refuse a bootstrap for a moment after a bootout; try a few times.
		var err2 error
		for i := 0; i < 5; i++ {
			if err2 = runQuiet("/bin/launchctl", "bootstrap", domain, plistPath()); err2 == nil {
				break
			}
			time.Sleep(time.Second)
		}
		if err2 != nil {
			return die(err2)
		}
		fmt.Printf("Rota runs in the background now and starts at login.\nDashboard: http://127.0.0.1:%d\nLog: %s\n", *port, logPath())
		return 0
	case "uninstall":
		stopService(domain)
		if err := os.Remove(plistPath()); err != nil && !os.IsNotExist(err) {
			return die(err)
		}
		fmt.Println("Rota's background service is removed. Its data stays in", dataDir())
		return 0
	case "status":
		out, err := exec.Command("/bin/launchctl", "print", domain+"/"+serviceLabel).CombinedOutput()
		if err != nil {
			fmt.Println("not installed")
			return exitDown
		}
		for _, line := range strings.Split(string(out), "\n") {
			l := strings.TrimSpace(line)
			if strings.HasPrefix(l, "state =") || strings.HasPrefix(l, "pid =") || strings.HasPrefix(l, "last exit code") {
				fmt.Println(l)
			}
		}
		return 0
	}
	return dieUsage(fmt.Errorf("unknown service command %q", args[0]))
}
