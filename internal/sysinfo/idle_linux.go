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
// The sources are tried first, whatever the session looks like: a service
// started by systemd may not see the desktop's environment. When none answers
// and there is no desktop at all (a server), nobody is at a keyboard, so the
// machine counts as idle since boot. When there is a desktop or a seat, idle
// time is unknown and idle-triggered jobs wait.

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
	// Probing spawns processes; with none answering, try again every few minutes.
	if idleProbe.IsZero() || time.Since(idleProbe) >= 5*time.Minute {
		idleProbe = time.Now()
		for i, s := range idleSources {
			if v, ok := s.read(); ok {
				idleWorks = i
				return v, true
			}
		}
	}
	return idleWithoutSource(graphical(), uptime())
}

var (
	graphicalAt  time.Time
	graphicalWas bool
)

// graphical says whether someone may be at this computer's screen: a display
// in the environment, or a graphical or seated session in logind. It is
// checked once a minute. The caller holds idleMu.
func graphical() bool {
	if time.Since(graphicalAt) < time.Minute && !graphicalAt.IsZero() {
		return graphicalWas
	}
	graphicalAt = time.Now()
	graphicalWas = hasDesktop()
	return graphicalWas
}

func hasDesktop() bool {
	if desktopEnv(os.Getenv) {
		return true
	}
	out := run("loginctl", "list-sessions", "--no-legend")
	uid := strconv.Itoa(os.Getuid())
	for _, line := range strings.Split(out, "\n") {
		f := strings.Fields(line)
		if len(f) < 2 || f[1] != uid {
			continue
		}
		props := run("loginctl", "show-session", f[0], "-p", "Type", "-p", "Seat")
		if desktopSession(parseProps(props)) {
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
