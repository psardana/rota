package sysinfo

// Parsers for Linux's /proc files. They take readers, not paths, so the tests
// run on any operating system against saved copies in testdata/.

import (
	"bufio"
	"io"
	"strconv"
	"strings"
)

// parseMeminfo returns MemTotal and MemAvailable in bytes.
func parseMeminfo(r io.Reader) (total, avail float64) {
	sc := bufio.NewScanner(r)
	for sc.Scan() {
		f := strings.Fields(sc.Text())
		if len(f) < 2 {
			continue
		}
		v, err := strconv.ParseFloat(f[1], 64)
		if err != nil {
			continue
		}
		if len(f) > 2 && f[2] == "kB" {
			v *= 1024
		}
		switch f[0] {
		case "MemTotal:":
			total = v
		case "MemAvailable:":
			avail = v
		}
	}
	return total, avail
}

// cpuTimes is the first "cpu" line of /proc/stat, in clock ticks.
type cpuTimes struct{ busy, total uint64 }

func parseCPUStat(r io.Reader) (cpuTimes, bool) {
	sc := bufio.NewScanner(r)
	for sc.Scan() {
		f := strings.Fields(sc.Text())
		if len(f) < 5 || f[0] != "cpu" {
			continue
		}
		var t cpuTimes
		// user nice system idle iowait irq softirq steal guest guest_nice.
		// guest time is already counted in user, so stop at steal.
		for i, s := range f[1:] {
			if i >= 8 {
				break
			}
			v, err := strconv.ParseUint(s, 10, 64)
			if err != nil {
				return cpuTimes{}, false
			}
			t.total += v
			if i != 3 && i != 4 { // idle and iowait are not busy
				t.busy += v
			}
		}
		return t, true
	}
	return cpuTimes{}, false
}

// busyCores turns two /proc/stat readings into cores busy.
func busyCores(prev, cur cpuTimes, cores int) float64 {
	if cur.total <= prev.total || cur.busy < prev.busy {
		return 0
	}
	return float64(cur.busy-prev.busy) / float64(cur.total-prev.total) * float64(cores)
}

// parseCPUModel finds a readable processor name in /proc/cpuinfo.
// x86 has "model name"; many ARM kernels only have "Hardware" or nothing.
func parseCPUModel(r io.Reader) string {
	found := map[string]string{}
	sc := bufio.NewScanner(r)
	for sc.Scan() {
		k, v, ok := strings.Cut(sc.Text(), ":")
		if !ok {
			continue
		}
		k, v = strings.TrimSpace(k), strings.TrimSpace(v)
		if _, seen := found[k]; !seen && v != "" {
			found[k] = v
		}
	}
	for _, k := range []string{"model name", "Model", "Hardware", "cpu model"} {
		if v := found[k]; v != "" {
			return v
		}
	}
	return ""
}

// parseNvidiaSMI averages the first column of
// `nvidia-smi --query-gpu=utilization.gpu --format=csv,noheader,nounits`.
func parseNvidiaSMI(out string) (float64, bool) {
	sum, n := 0.0, 0
	for _, line := range strings.Split(strings.TrimSpace(out), "\n") {
		first, _, _ := strings.Cut(line, ",")
		if v, err := strconv.ParseFloat(strings.TrimSpace(first), 64); err == nil {
			sum += v
			n++
		}
	}
	if n == 0 {
		return 0, false
	}
	return sum / float64(n), true
}

// parseGdbusUint reads the number in a gdbus reply such as "(uint64 12345,)".
func parseGdbusUint(out string) (float64, bool) {
	out = strings.Trim(strings.TrimSpace(out), "(),")
	f := strings.Fields(out)
	if len(f) == 0 {
		return 0, false
	}
	v, err := strconv.ParseFloat(strings.TrimSuffix(f[len(f)-1], ","), 64)
	return v, err == nil
}
