package enforce

import (
	"fmt"
	"os"
	"strings"
)

func identity(pid int) (string, error) {
	b, err := os.ReadFile(fmt.Sprintf("/proc/%d/stat", pid))
	if err != nil {
		if !alive(pid) {
			return "", ErrGone
		}
		return "", err
	}
	boot, err := os.ReadFile("/proc/sys/kernel/random/boot_id")
	if err != nil {
		return "", err
	}
	state, ticks, err := parseStat(string(b))
	if err != nil {
		return "", err
	}
	if state == "Z" || state == "X" {
		return "", ErrGone
	}
	return strings.TrimSpace(string(boot)) + "/" + ticks, nil
}

// parseStat reads the state and the start time, in clock ticks since boot,
// from /proc/PID/stat. The command's name may hold spaces and brackets.
func parseStat(s string) (state, ticks string, err error) {
	f := strings.Fields(s[strings.LastIndex(s, ")")+1:])
	if len(f) < 20 {
		return "", "", fmt.Errorf("unexpected /proc stat line %q", s)
	}
	return f[0], f[19], nil
}
