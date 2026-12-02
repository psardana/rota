package sysinfo

import "testing"

func TestDesktopEnv(t *testing.T) {
	cases := []struct {
		env  map[string]string
		want bool
	}{
		{map[string]string{}, false},
		{map[string]string{"XDG_SESSION_TYPE": "tty"}, false},
		{map[string]string{"XDG_SESSION_TYPE": "wayland"}, true},
		{map[string]string{"WAYLAND_DISPLAY": "wayland-0"}, true},
		{map[string]string{"DISPLAY": ":0"}, true},
	}
	for _, c := range cases {
		if got := desktopEnv(func(k string) string { return c.env[k] }); got != c.want {
			t.Errorf("desktopEnv(%v) = %v, want %v", c.env, got, c.want)
		}
	}
}

func TestDesktopSession(t *testing.T) {
	cases := []struct {
		props string
		want  bool
	}{
		{"Type=wayland\nSeat=seat0\n", true},
		{"Type=x11\nSeat=\n", true},
		{"Type=tty\nSeat=seat0\n", true}, // a local console login
		{"Type=tty\nSeat=\n", false},     // ssh
		{"Type=unspecified\nSeat=\n", false},
		{"", false},
	}
	for _, c := range cases {
		if got := desktopSession(parseProps(c.props)); got != c.want {
			t.Errorf("desktopSession(%q) = %v, want %v", c.props, got, c.want)
		}
	}
}

func TestIdleWithoutSource(t *testing.T) {
	if v, ok := idleWithoutSource(false, 3600); !ok || v != 3600 {
		t.Errorf("headless: got %v, %v; want uptime, known", v, ok)
	}
	if _, ok := idleWithoutSource(true, 3600); ok {
		t.Error("a desktop with no idle source must read as unknown, not as uptime")
	}
}
