package main

import (
	"bytes"
	"image/png"
	"strings"
	"testing"
	"time"

	"github.com/psardana/rota/internal/gate"
	"github.com/psardana/rota/internal/model"
	"github.com/psardana/rota/internal/server"
)

func TestTrayView(t *testing.T) {
	now := time.Date(2026, 11, 29, 11, 52, 0, 0, time.Local)
	s := server.Snapshot{
		Now:     now,
		Machine: model.Machine{Cores: 10, RAMGB: 64, CPUUsed: 1.7, RAMUsedGB: 14, GPUPct: 10},
		Unread:  2,
		Jobs: []model.Job{
			{ID: 1, Name: "refactor checkout flow", State: model.StateRunning},
			{ID: 2, Name: "reindex search tables", State: model.StateWaiting},
			{ID: 3, Name: "nightly e2e", State: model.StateWaiting},
		},
		Plan: gate.Result{
			Decisions: map[int64]gate.Decision{
				2: {JobID: 2, Verdict: gate.Wait, Until: now.Add(2 * time.Hour)},
				3: {JobID: 3, Verdict: gate.Wait, Until: now.Add(5 * time.Hour)},
			},
			Limits: []gate.LimitOutlook{{Tool: "codex", Projected: 107, AtRisk: []int64{2}}},
		},
	}
	v := makeTrayView(s)
	if v.Load != "CPU 17%   ·   RAM 14 of 64 GB   ·   GPU 10%" {
		t.Errorf("load %q", v.Load)
	}
	if v.Running != "Running: refactor checkout flow" {
		t.Errorf("running %q", v.Running)
	}
	if v.Next != "Next: reindex search tables at 13:52" {
		t.Errorf("next %q", v.Next)
	}
	if len(v.Notices) != 1 || !strings.HasPrefix(v.Notices[0], "Codex may run out: about 107%") || !v.Warn {
		t.Errorf("notices %q warn %v", v.Notices, v.Warn)
	}
}

func TestTrayIcon(t *testing.T) {
	for _, light := range []bool{false, true} {
		img, err := png.Decode(bytes.NewReader(trayIcon(0.2, 0.5, 0, true, false, light)))
		if err != nil {
			t.Fatal(err)
		}
		if b := img.Bounds(); b.Dx() != 44 || b.Dy() != 44 {
			t.Fatalf("size %v", b)
		}
	}
}

func TestTrayLastSendsOnlyChanges(t *testing.T) {
	l := trayLast{}
	icon := string(trayIcon(0.2, 0.4, 0, false, false, false))
	if !l.changed("icon", icon) {
		t.Fatal("first icon must be sent")
	}
	if l.changed("icon", string(trayIcon(0.2, 0.4, 0, false, false, false))) {
		t.Fatal("the same icon was sent again")
	}
	if !l.changed("icon", string(trayIcon(0.2, 0.4, 0, true, false, false))) {
		t.Fatal("a changed icon must be sent")
	}
	if !l.changed("title:load", "") {
		t.Fatal("an empty first value must still be sent")
	}
	if l.changed("title:load", "") {
		t.Fatal("the same empty title was sent again")
	}
}
