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
	t := &tray{light: light}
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
		systray.SetIcon(trayIcon(0, 0, 0, false, true, t.light))
		systray.SetTooltip("Rota isn't running. Start it with rota service install.")
		t.load.SetTitle("Rota isn't running")
		t.running.SetTitle("Start it with: rota service install")
		t.next.Hide()
		t.activity.Hide()
		for _, n := range t.notices {
			n.Hide()
		}
		return
	}
	v := makeTrayView(s)
	systray.SetIcon(trayIcon(v.CPU, v.RAM, v.GPU, v.Warn, false, t.light))
	systray.SetTooltip(v.Tooltip)
	t.load.SetTitle(v.Load)
	for i, n := range t.notices {
		if i < len(v.Notices) {
			n.SetTitle(v.Notices[i])
			n.Show()
		} else {
			n.Hide()
		}
	}
	t.running.SetTitle(v.Running)
	if v.Next != "" {
		t.next.SetTitle(v.Next)
		t.next.Show()
	} else {
		t.next.Hide()
	}
	switch v.Unread {
	case 0:
		t.activity.SetTitle("Activity")
	default:
		t.activity.SetTitle(fmt.Sprintf("%d new in Activity", v.Unread))
	}
	t.activity.Show()
}
