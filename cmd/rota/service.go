package main

import (
	"errors"
	"flag"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"

	"github.com/psardana/rota/internal/platform"
)

// Each operating system keeps the daemon running its own way: launchd on
// macOS, a systemd user unit on Linux. Those files implement installService,
// removeService and serviceStatus.

func logPath() string { return filepath.Join(platform.LogDir(), "rota.log") }

func runQuiet(name string, args ...string) error {
	out, err := exec.Command(name, args...).CombinedOutput()
	if err != nil {
		return fmt.Errorf("%s %s: %v: %s", name, strings.Join(args, " "), err, strings.TrimSpace(string(out)))
	}
	return nil
}

// installedBinary is the path of this rota binary, refusing a `go run` build.
func installedBinary() (string, error) {
	bin, err := os.Executable()
	if err != nil {
		return "", err
	}
	if bin, err = filepath.EvalSymlinks(bin); err != nil {
		return "", err
	}
	if strings.Contains(bin, "go-build") {
		return "", errors.New("install from a built binary (make install), not from go run")
	}
	return bin, nil
}

func cmdService(args []string) int {
	if len(args) == 0 {
		return dieUsage(errors.New("use: rota service install|uninstall|status"))
	}
	switch args[0] {
	case "install":
		fs := flag.NewFlagSet("service install", flag.ContinueOnError)
		port := fs.Int("port", portFromEnv(), "port on 127.0.0.1")
		if fs.Parse(args[1:]) != nil {
			return exitUsage
		}
		bin, err := installedBinary()
		if err != nil {
			return die(err)
		}
		if err := os.MkdirAll(platform.LogDir(), 0o755); err != nil {
			return die(err)
		}
		if err := installService(bin, *port); err != nil {
			return die(err)
		}
		return 0
	case "uninstall":
		if err := removeService(); err != nil {
			return die(err)
		}
		fmt.Println("Rota's background service is removed. Its data stays in", platform.DataDir())
		return 0
	case "status":
		lines, ok := serviceStatus()
		if !ok {
			fmt.Println("not installed")
			return exitDown
		}
		for _, l := range lines {
			fmt.Println(l)
		}
		return 0
	}
	return dieUsage(fmt.Errorf("unknown service command %q", args[0]))
}
