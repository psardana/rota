package enforce

import (
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
)

func boot() (string, error) {
	b, err := os.ReadFile("/proc/sys/kernel/random/boot_id")
	return strings.TrimSpace(string(b)), err
}

func groupMembers(pgid int) ([]int, error) {
	dirs, err := filepath.Glob("/proc/[0-9]*/stat")
	if err != nil {
		return nil, err
	}
	want := strconv.Itoa(pgid)
	var out []int
	for _, d := range dirs {
		b, err := os.ReadFile(d)
		if err != nil {
			continue // it ended while we looked
		}
		s := string(b)
		f := strings.Fields(s[strings.LastIndex(s, ")")+1:])
		if len(f) < 3 || f[2] != want || f[0] == "Z" || f[0] == "X" {
			continue
		}
		var pid int
		if _, err := fmt.Sscanf(filepath.Base(filepath.Dir(d)), "%d", &pid); err == nil {
			out = append(out, pid)
		}
	}
	return out, nil
}
