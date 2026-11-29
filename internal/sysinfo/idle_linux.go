package sysinfo

import (
	"os"
	"os/exec"
	"strconv"
	"strings"
	"sync"
	"time"
)

// Idle time on Linux. Each desktop reports it its own way, so try them in
// turn and remember the one that answers:
//  1. GNOME (Wayland and X11): org.gnome.Mutter.IdleMonitor, milliseconds.
//  2. KDE and others: org.freedesktop.ScreenSaver.GetSessionIdleTime, seconds.
//  3. Plain X11: xprintidle, milliseconds.
// With no graphical session at all (a server), nobody is at a keyboard, so the
// machine counts as idle since boot. With a graphical session that answers
// none of these, idle time is unknown and idle-triggered jobs wait.

type idleSource struct {
	name  string
	args  []string
	scale float64 // multiply the reply by this to get seconds
}

var idleSources = []idleSource{
	{"gdbus", []string{"call", "--session", "--dest", "org.gnome.Mutter.IdleMonitor",
		"--object-path", "/org/gnome/Mutter/IdleMonitor/Core",
		"--method", "org.gnome.Mutter.IdleMonitor.GetIdletime"}, 1e-3},
	{"gdbus", []string{"call", "--session", "--dest", "org.freedesktop.ScreenSaver",
		"--object-path", "/org/freedesktop/ScreenSaver",
		"--method", "org.freedesktop.ScreenSaver.GetSessionIdleTime"}, 1},
	{"xprintidle", nil, 1e-3},
}

var (
	idleMu    sync.Mutex
	idleWorks = -1 // index into idleSources, -1 while none is known
	idleProbe time.Time
)

func (s idleSource) read() (float64, bool) {
	p, err := exec.LookPath(s.name)
	if err != nil {
		return 0, false
	}
	v, ok := parseGdbusUint(run(p, s.args...))
	return v * s.scale, ok
}

func idle() (float64, bool) {
	idleMu.Lock()
	defer idleMu.Unlock()
	if idleWorks >= 0 {
		if v, ok := idleSources[idleWorks].read(); ok {
			return v, true
		}
		idleWorks = -1
	}
	if !graphical() {
		return uptime(), true
	}
	// Probing spawns processes; with none answering, try again every few minutes.
	if time.Since(idleProbe) < 5*time.Minute && !idleProbe.IsZero() {
		return 0, false
	}
	idleProbe = time.Now()
	for i, s := range idleSources {
		if v, ok := s.read(); ok {
			idleWorks = i
			return v, true
		}
	}
	return 0, false
}

var (
	graphicalAt  time.Time
	graphicalWas bool
)

// graphical says whether this user has a desktop session: a display in the
// environment, or a wayland/x11 session in logind. It is checked once a minute.
// The caller holds idleMu.
func graphical() bool {
	if time.Since(graphicalAt) < time.Minute && !graphicalAt.IsZero() {
		return graphicalWas
	}
	graphicalAt = time.Now()
	graphicalWas = hasDesktop()
	return graphicalWas
}

func hasDesktop() bool {
	if os.Getenv("WAYLAND_DISPLAY") != "" || os.Getenv("DISPLAY") != "" {
		return true
	}
	out := run("loginctl", "list-sessions", "--no-legend")
	uid := strconv.Itoa(os.Getuid())
	for _, line := range strings.Split(out, "\n") {
		f := strings.Fields(line)
		if len(f) < 2 || f[1] != uid {
			continue
		}
		t := strings.TrimSpace(run("loginctl", "show-session", f[0], "-p", "Type", "--value"))
		if t == "x11" || t == "wayland" || t == "mir" {
			return true
		}
	}
	return false
}

func uptime() float64 {
	b, err := os.ReadFile("/proc/uptime")
	if err != nil {
		return 0
	}
	f := strings.Fields(string(b))
	if len(f) == 0 {
		return 0
	}
	v, _ := strconv.ParseFloat(f[0], 64)
	return v
}
