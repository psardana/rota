package main

// What the Linux tray icon shows, worked out from /api/state. It lives apart
// from the tray itself, with no build tag, so it is tested on every system.

import (
	"bytes"
	"fmt"
	"image"
	"image/color"
	"image/png"
	"sort"
	"strings"
	"time"

	"github.com/psardana/rota/internal/gate"
	"github.com/psardana/rota/internal/model"
	"github.com/psardana/rota/internal/server"
)

// trayView is the tray menu's text. Notices are warnings (your time, jobs asked
// to stop, limits at risk); the rest are plain status rows.
type trayView struct {
	Load     string
	Notices  []string
	Running  string
	Next     string
	Unread   int
	Tooltip  string
	CPU, RAM float64 // 0-1, for the icon
	GPU      float64
	Warn     bool
}

const trayMaxNotices = 3

// trayToolName capitalizes a tool's id for a menu row: "codex" reads "Codex".
func trayToolName(t string) string {
	if t == "" {
		return t
	}
	return strings.ToUpper(t[:1]) + t[1:]
}

func trayClock(t, now time.Time) string {
	t = t.Local()
	y1, m1, d1 := t.Date()
	y2, m2, d2 := now.Local().Date()
	if y1 == y2 && m1 == m2 && d1 == d2 {
		return t.Format("15:04")
	}
	return t.Format("Mon 15:04")
}

func makeTrayView(s server.Snapshot) trayView {
	m := s.Machine
	v := trayView{Unread: s.Unread}
	if m.Cores > 0 {
		v.CPU = m.CPUUsed / float64(m.Cores)
	}
	if m.RAMGB > 0 {
		v.RAM = m.RAMUsedGB / m.RAMGB
	}
	v.GPU = m.GPUPct / 100
	v.Load = fmt.Sprintf("CPU %.0f%%   ·   RAM %.0f of %.0f GB   ·   GPU %.0f%%", 100*v.CPU, m.RAMUsedGB, m.RAMGB, m.GPUPct)
	v.Tooltip = fmt.Sprintf("Rota: CPU %.0f%%, RAM %.0f of %.0f GB, GPU %.0f%%", 100*v.CPU, m.RAMUsedGB, m.RAMGB, m.GPUPct)

	for _, b := range s.Plan.Blocks {
		if !b.Start.After(s.Now) && b.End.After(s.Now) {
			v.Notices = append(v.Notices, "Your time until "+trayClock(b.End, s.Now)+". Jobs are waiting.")
			break
		}
	}
	for _, a := range s.Affected {
		if a.Verdict == gate.Pause {
			v.Notices = append(v.Notices, a.Name+": asked to pause")
		} else {
			v.Notices = append(v.Notices, a.Name+": wrap up by "+trayClock(a.Until, s.Now))
		}
		v.Warn = true
	}
	for _, l := range s.Plan.Limits {
		if len(l.AtRisk) > 0 {
			v.Notices = append(v.Notices, fmt.Sprintf("%s may run out: about %.0f%% with planned jobs", trayToolName(l.Tool), l.Projected))
			v.Warn = true
		}
	}
	if len(v.Notices) > trayMaxNotices {
		v.Notices = v.Notices[:trayMaxNotices]
	}

	var running []string
	type next struct {
		name string
		at   time.Time
	}
	var nexts []next
	for _, j := range s.Jobs {
		d := s.Plan.Decisions[j.ID]
		switch {
		case j.State == model.StateRunning:
			running = append(running, j.Name)
		case j.State == model.StateWaiting || j.State == model.StatePaused:
			if d.Verdict == gate.Go {
				nexts = append(nexts, next{j.Name, s.Now})
			} else if !d.Until.IsZero() {
				nexts = append(nexts, next{j.Name, d.Until})
			}
		}
	}
	sort.Strings(running)
	switch len(running) {
	case 0:
		v.Running = "Nothing running"
	case 1:
		v.Running = "Running: " + running[0]
	default:
		v.Running = fmt.Sprintf("Running: %s and %d more", running[0], len(running)-1)
	}
	sort.SliceStable(nexts, func(i, k int) bool { return nexts[i].at.Before(nexts[k].at) })
	if len(nexts) > 0 {
		n := nexts[0]
		if !n.at.After(s.Now) {
			v.Next = "Next: " + n.name + " can start now"
		} else {
			v.Next = "Next: " + n.name + " at " + trayClock(n.at, s.Now)
		}
	}
	return v
}

// trayIcon draws the three bars (CPU, RAM, GPU) as a 44×44 PNG, the 22 px
// tray size at 2x. light draws ink for a light panel, otherwise white.
// off draws empty tracks for "Rota is not running".
func trayIcon(cpu, ram, gpu float64, warn, off, light bool) []byte {
	const size, k = 44, 2.0
	img := image.NewNRGBA(image.Rect(0, 0, size, size))
	ink := color.NRGBA{0xF4, 0xF5, 0xF7, 0xFF}
	if light {
		ink = color.NRGBA{0x1B, 0x20, 0x29, 0xFF}
	}
	track := ink
	track.A = 0x55
	fill := func(x0, y0, x1, y1 float64, c color.NRGBA) {
		for y := int(y0 * k); y < int(y1*k); y++ {
			for x := int(x0 * k); x < int(x1*k); x++ {
				img.SetNRGBA(x, y, c)
			}
		}
	}
	clamp := func(v float64) float64 { return min(max(v, 0), 1) }
	// In 22-unit space: three bars 4.5 wide with 2.5 between, 16 tall, from y=4.
	for i, v := range []float64{cpu, ram, gpu} {
		x := 2.0 + float64(i)*7
		fill(x, 4, x+4.5, 20, track)
		if !off {
			h := max(2, 16*clamp(v))
			fill(x, 20-h, x+4.5, 20, ink)
		}
	}
	if warn && !off {
		fill(17.5, 0.5, 21.5, 3.5, ink)
	}
	var buf bytes.Buffer
	_ = png.Encode(&buf, img)
	return buf.Bytes()
}

// trayLast remembers what the tray last sent for each of its parts (the icon,
// the tooltip, each row's title and visibility), so a refresh sends only what
// changed. Every update is a D-Bus signal, and some panels log an error for
// each one, so resending the same icon every 10 seconds fills their logs.
type trayLast map[string]string

// changed records v for key and says whether it differs from the last value.
func (l trayLast) changed(key, v string) bool {
	if old, ok := l[key]; ok && old == v {
		return false
	}
	l[key] = v
	return true
}
