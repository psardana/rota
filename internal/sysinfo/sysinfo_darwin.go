package sysinfo

import (
	"bufio"
	"bytes"
	"regexp"
	"strconv"
	"strings"

	"github.com/psardana/rota/internal/model"
)

// macOS readings use the tools it ships: sysctl, ps, vm_stat and ioreg.

func readStatic() model.Machine {
	m := model.Machine{}
	m.Cores, _ = strconv.Atoi(sysctl("hw.ncpu"))
	if b, err := strconv.ParseFloat(sysctl("hw.memsize"), 64); err == nil {
		m.RAMGB = b / (1 << 30)
	}
	m.Model = sysctl("machdep.cpu.brand_string")
	return m
}

func readLoad() load {
	return load{cpu: cpuUsed(), ramGB: ramUsed(), gpuPct: gpu(), idleSec: idle(), idleKnown: true}
}

func sysctl(name string) string { return strings.TrimSpace(run("/usr/sbin/sysctl", "-n", name)) }

// cpuUsed sums the CPU share of every process, in cores.
func cpuUsed() float64 {
	sum := 0.0
	sc := bufio.NewScanner(strings.NewReader(run("/bin/ps", "-A", "-o", "%cpu=")))
	for sc.Scan() {
		if v, err := strconv.ParseFloat(strings.TrimSpace(sc.Text()), 64); err == nil {
			sum += v
		}
	}
	return sum / 100
}

var vmLine = regexp.MustCompile(`^(.+?):\s+(\d+)\.?$`)

// ramUsed is app memory plus wired and compressed memory, as Activity Monitor counts "Memory Used".
func ramUsed() float64 {
	out := run("/usr/bin/vm_stat")
	page := 16384.0
	if i := strings.Index(out, "page size of "); i >= 0 {
		f := strings.Fields(out[i+len("page size of "):])
		if len(f) > 0 {
			if v, err := strconv.ParseFloat(f[0], 64); err == nil {
				page = v
			}
		}
	}
	vals := map[string]float64{}
	sc := bufio.NewScanner(strings.NewReader(out))
	for sc.Scan() {
		if m := vmLine.FindStringSubmatch(strings.TrimSpace(sc.Text())); m != nil {
			v, _ := strconv.ParseFloat(m[2], 64)
			vals[strings.Trim(m[1], `"`)] = v
		}
	}
	app := vals["Anonymous pages"] - vals["Pages purgeable"]
	if app <= 0 {
		app = vals["Pages active"]
	}
	pages := app + vals["Pages wired down"] + vals["Pages occupied by compressor"]
	return pages * page / (1 << 30)
}

var gpuRe = regexp.MustCompile(`"Device Utilization %"=(\d+)`)

func gpu() float64 {
	m := gpuRe.FindStringSubmatch(run("/usr/sbin/ioreg", "-r", "-d", "1", "-c", "IOAccelerator"))
	if m == nil {
		return 0
	}
	v, _ := strconv.ParseFloat(m[1], 64)
	return v
}

func idle() float64 {
	out := run("/usr/sbin/ioreg", "-c", "IOHIDSystem", "-d", "4")
	for _, line := range bytes.Split([]byte(out), []byte("\n")) {
		if i := bytes.Index(line, []byte(`"HIDIdleTime" = `)); i >= 0 {
			v, err := strconv.ParseFloat(string(bytes.TrimSpace(line[i+len(`"HIDIdleTime" = `):])), 64)
			if err == nil {
				return v / 1e9
			}
		}
	}
	return 0
}
