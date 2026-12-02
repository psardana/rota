package sysinfo

import "strings"

// Deciding whether someone may be at this computer's screen, and what idle
// time is when the desktop doesn't say. Used by the Linux idle reading; kept
// apart with no build tag so it is tested on every system.

// graphicalType says whether a session type (XDG_SESSION_TYPE, or logind's
// Type) is a graphical one.
func graphicalType(t string) bool {
	switch strings.ToLower(strings.TrimSpace(t)) {
	case "x11", "wayland", "mir":
		return true
	}
	return false
}

// desktopEnv says whether the environment points at a display.
func desktopEnv(getenv func(string) string) bool {
	return getenv("WAYLAND_DISPLAY") != "" || getenv("DISPLAY") != "" ||
		graphicalType(getenv("XDG_SESSION_TYPE"))
}

// desktopSession says whether a logind session belongs to someone at a
// screen: a graphical session, or any session on a seat (a local console).
func desktopSession(typ, seat string) bool {
	return graphicalType(typ) || strings.TrimSpace(seat) != ""
}

// parseProps reads Type and Seat from `loginctl show-session -p Type -p Seat`.
func parseProps(out string) (typ, seat string) {
	for _, line := range strings.Split(out, "\n") {
		k, v, ok := strings.Cut(strings.TrimSpace(line), "=")
		if !ok {
			continue
		}
		switch k {
		case "Type":
			typ = v
		case "Seat":
			seat = v
		}
	}
	return typ, seat
}

// idleWithoutSource is the idle reading when no desktop idle source answers.
// On a machine with no desktop nobody is at a keyboard, so it is the time
// since boot. With a desktop it is unknown, and idle-triggered jobs wait
// rather than start on a guess while someone may be working.
func idleWithoutSource(desktop bool, uptime float64) (float64, bool) {
	if desktop {
		return 0, false
	}
	return uptime, true
}
