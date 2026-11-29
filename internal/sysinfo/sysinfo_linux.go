package sysinfo

import (
	"bytes"
	"os"
	"runtime"
	"strings"
	"sync"

	"github.com/psardana/rota/internal/model"
)

// Linux readings come from /proc and /sys, plus nvidia-smi and the desktop's
// D-Bus services where those exist.

func readStatic() model.Machine {
	m := model.Machine{Cores: runtime.NumCPU()}
	if f, err := os.Open("/proc/meminfo"); err == nil {
		total, _ := parseMeminfo(f)
		f.Close()
		m.RAMGB = total / (1 << 30)
	}
	if f, err := os.Open("/proc/cpuinfo"); err == nil {
		m.Model = parseCPUModel(f)
		f.Close()
	}
	if m.Model == "" {
		if b, err := os.ReadFile("/sys/firmware/devicetree/base/model"); err == nil {
			m.Model = strings.TrimSpace(string(bytes.TrimRight(b, "\x00")))
		}
	}
	if m.Model == "" {
		m.Model = "Linux " + runtime.GOARCH
	}
	return m
}

var (
	cpuMu   sync.Mutex
	cpuPrev cpuTimes
)

// cpuUsed compares /proc/stat with the previous reading. The first call has
// nothing to compare with and reads 0; the daemon samples every few seconds.
func cpuUsed() float64 {
	f, err := os.Open("/proc/stat")
	if err != nil {
		return 0
	}
	cur, ok := parseCPUStat(f)
	f.Close()
	if !ok {
		return 0
	}
	cpuMu.Lock()
	defer cpuMu.Unlock()
	used := 0.0
	if cpuPrev.total > 0 {
		used = busyCores(cpuPrev, cur, runtime.NumCPU())
	}
	cpuPrev = cur
	return used
}

// ramUsed is MemTotal minus MemAvailable, what `free` and system monitors call used.
func ramUsed() float64 {
	f, err := os.Open("/proc/meminfo")
	if err != nil {
		return 0
	}
	defer f.Close()
	total, avail := parseMeminfo(f)
	if total == 0 || avail > total {
		return 0
	}
	return (total - avail) / (1 << 30)
}

func readLoad() load {
	idle, known := idle()
	return load{cpu: cpuUsed(), ramGB: ramUsed(), gpuPct: gpu(), idleSec: idle, idleKnown: known}
}
