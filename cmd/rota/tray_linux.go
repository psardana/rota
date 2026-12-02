package main

import (
	"errors"
	"flag"
	"fmt"
	"os"
	"strings"
	"time"

	"fyne.io/systray"

	"github.com/psardana/rota/internal/model"
	"github.com/psardana/rota/internal/notify"
)

// The Linux tray icon. It speaks StatusNotifierItem over D-Bus, which KDE,
// Ubuntu's GNOME, XFCE and Cinnamon show out of the box; stock GNOME needs the
// AppIndicator extension. The desktop draws the menu, so rows are plain text.

func cmdTray(args []string) int {
	fs := flag.NewFlagSet("tray", flag.ContinueOnError)
	panel := fs.String("panel", "auto", "panel colour the icon sits on: auto, dark or light")
	if fs.Parse(args) != nil {
		return exitUsage
	}
	var light bool
	switch *panel {
	case "auto":
		light = lightPanel()
	case "light":
		light = true
	case "dark":
	default:
		return dieUsage(errors.New("--panel is auto, dark or light"))
	}
	if !sessionBus() {
		return die(errors.New("the tray icon needs a desktop session: no session D-Bus was found"))
	}
	t := &tray{light: light, last: trayLast{}}
	systray.Run(t.ready, func() {})
	return 0
}

// sessionBus says whether a desktop session bus exists. Without one the tray
// library would wait forever.
func sessionBus() bool {
	if os.Getenv("DBUS_SESSION_BUS_ADDRESS") != "" {
		return true
	}
	if d := os.Getenv("XDG_RUNTIME_DIR"); d != "" {
		if _, err := os.Stat(d + "/bus"); err == nil {
			return true
		}
	}
	_, err := os.Stat(fmt.Sprintf("/run/user/%d/bus", os.Getuid()))
	return err == nil
}

// lightPanel guesses whether the panel is light. GNOME's top bar is always
// dark; elsewhere the desktop's colour-scheme preference decides.
func lightPanel() bool {
	d := strings.ToLower(os.Getenv("XDG_CURRENT_DESKTOP"))
	if strings.Contains(d, "gnome") || strings.Contains(d, "unity") || strings.Contains(d, "ubuntu") {
		return false
	}
	scheme := strings.TrimSpace(run("gsettings", "get", "org.gnome.desktop.interface", "color-scheme"))
	return scheme != "" && !strings.Contains(scheme, "dark")
}

func run(name string, args ...string) string {
	out, err := execOutput(name, args...)
	if err != nil {
		return ""
	}
	return out
}

type tray struct {
	light                                      bool
	load, running, next, activity, block, open *systray.MenuItem
	notices                                    [trayMaxNotices]*systray.MenuItem
	quit                                       *systray.MenuItem
	last                                       trayLast
}

// The setters below pass a value on to the panel only when it changed.

func (t *tray) setIcon(b []byte) {
	if t.last.changed("icon", string(b)) {
		systray.SetIcon(b)
	}
}

func (t *tray) setTooltip(s string) {
	if t.last.changed("tooltip", s) {
		systray.SetTooltip(s)
	}
}

func (t *tray) setTitle(m *systray.MenuItem, s string) {
	if t.last.changed(fmt.Sprintf("title:%p", m), s) {
		m.SetTitle(s)
	}
}

func (t *tray) setShown(m *systray.MenuItem, show bool) {
	if !t.last.changed(fmt.Sprintf("shown:%p", m), fmt.Sprint(show)) {
		return
	}
	if show {
		m.Show()
	} else {
		m.Hide()
	}
}

func (t *tray) ready() {
	systray.SetTitle("Rota")
	t.load = systray.AddMenuItem("Reading…", "")
	t.load.Disable()
	systray.AddSeparator()
	for i := range t.notices {
		t.notices[i] = systray.AddMenuItem("", "")
		t.notices[i].Disable()
		t.notices[i].Hide()
	}
	t.running = systray.AddMenuItem("", "")
	t.running.Disable()
	t.next = systray.AddMenuItem("", "")
	t.next.Disable()
	t.activity = systray.AddMenuItem("", "Open the Activity feed")
	systray.AddSeparator()
	t.block = systray.AddMenuItem("Block next hour", "Keep the next hour for yourself")
	t.open = systray.AddMenuItem("Open dashboard", "")
	systray.AddSeparator()
	t.quit = systray.AddMenuItem("Quit tray icon", "Rota keeps running")

	t.refresh()
	go t.loop()
}

func (t *tray) loop() {
	tick := time.NewTicker(10 * time.Second)
	defer tick.Stop()
	for {
		select {
		case <-tick.C:
			t.refresh()
		case <-t.activity.ClickedCh:
			_ = openURL(baseURL() + "/#activity")
		case <-t.open.ClickedCh:
			_ = openURL(baseURL())
		case <-t.block.ClickedCh:
			now := time.Now()
			b := model.Block{Label: "From the tray", Start: now, End: now.Add(time.Hour)}
			if err := call("POST", "/api/blocks", b, nil); err != nil {
				notify.Send("Rota", "Couldn't block time. Is Rota running?")
			} else {
				notify.Send("Rota", "Blocked the next hour. Jobs will wait or wrap up.")
			}
			t.refresh()
		case <-t.quit.ClickedCh:
			systray.Quit()
			return
		}
	}
}

func (t *tray) refresh() {
	s, err := snapshot()
	if err != nil {
		t.setIcon(trayIcon(0, 0, 0, false, true, t.light))
		t.setTooltip("Rota isn't running. Start it with rota service install.")
		t.setTitle(t.load, "Rota isn't running")
		t.setTitle(t.running, "Start it with: rota service install")
		t.setShown(t.next, false)
		t.setShown(t.activity, false)
		for _, n := range t.notices {
			t.setShown(n, false)
		}
		return
	}
	v := makeTrayView(s)
	t.setIcon(trayIcon(v.CPU, v.RAM, v.GPU, v.Warn, false, t.light))
	t.setTooltip(v.Tooltip)
	t.setTitle(t.load, v.Load)
	for i, n := range t.notices {
		if i < len(v.Notices) {
			t.setTitle(n, v.Notices[i])
			t.setShown(n, true)
		} else {
			t.setShown(n, false)
		}
	}
	t.setTitle(t.running, v.Running)
	if v.Next != "" {
		t.setTitle(t.next, v.Next)
		t.setShown(t.next, true)
	} else {
		t.setShown(t.next, false)
	}
	switch v.Unread {
	case 0:
		t.setTitle(t.activity, "Activity")
	default:
		t.setTitle(t.activity, fmt.Sprintf("%d new in Activity", v.Unread))
	}
	t.setShown(t.activity, true)
}
