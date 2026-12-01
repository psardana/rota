package gate

import (
	"strings"
	"testing"
	"time"

	"github.com/psardana/rota/internal/model"
)

var t0 = time.Date(2026, 11, 29, 21, 40, 0, 0, time.Local)

func machine() model.Machine {
	return model.Machine{At: t0, Cores: 10, RAMGB: 64, IdleSec: 0}
}

func settings() model.Settings {
	s := model.DefaultSettings()
	s.CPUShare = 1
	s.RAMReserveGB = 0
	return s
}

func job(id int64, name string, p model.Priority, cpu float64, est int) model.Job {
	return model.Job{ID: id, Name: name, Priority: p, CPU: cpu, RAMGB: 1, EstMin: est,
		State: model.StateWaiting, CreatedAt: t0.Add(-time.Minute)}
}

func TestGoWhenRoom(t *testing.T) {
	r := Plan(State{Now: t0, Jobs: []model.Job{job(1, "a", model.Normal, 2, 30)}, Machine: machine(), Settings: settings()})
	if d := r.Decisions[1]; d.Verdict != Go {
		t.Fatalf("want go, got %+v", d)
	}
}

func TestPriorityFirst(t *testing.T) {
	jobs := []model.Job{job(1, "low", model.Low, 6, 60), job(2, "high", model.High, 6, 60)}
	r := Plan(State{Now: t0, Jobs: jobs, Machine: machine(), Settings: settings()})
	if r.Decisions[2].Verdict != Go {
		t.Fatalf("high should go: %+v", r.Decisions[2])
	}
	d := r.Decisions[1]
	if d.Verdict != Wait || !d.Until.Equal(t0.Add(60*time.Minute)) {
		t.Fatalf("low should wait until high ends: %+v", d)
	}
}

func TestBackfillDoesNotDelayHigher(t *testing.T) {
	run := job(1, "running", model.Normal, 6, 60)
	run.State = model.StateRunning
	run.StartedAt = t0.Add(-30 * time.Minute) // ends in 30 min
	big := job(2, "big", model.High, 8, 60)   // cannot fit until running ends
	short := job(3, "short", model.Low, 2, 20)
	long := job(4, "long", model.Low, 2, 90)
	r := Plan(State{Now: t0, Jobs: []model.Job{run, big, short, long}, Machine: machine(), Settings: settings()})
	if r.Decisions[3].Verdict != Go {
		t.Fatalf("short job should backfill: %+v", r.Decisions[3])
	}
	if r.Decisions[4].Verdict != Wait {
		t.Fatalf("long low job must not delay the high one: %+v", r.Decisions[4])
	}
	if d := r.Decisions[2]; d.Verdict != Wait || !d.Until.Equal(t0.Add(30*time.Minute)) {
		t.Fatalf("big should start when running ends: %+v", d)
	}
}

func TestBlockMakesJobsWait(t *testing.T) {
	b := model.Block{ID: 1, Label: "focus", Start: t0.Add(10 * time.Minute), End: t0.Add(70 * time.Minute)}
	r := Plan(State{Now: t0, Jobs: []model.Job{job(1, "a", model.Normal, 1, 30)}, Blocks: []model.Block{b}, Machine: machine(), Settings: settings()})
	d := r.Decisions[1]
	if d.Verdict != Wait || !d.Until.Equal(b.End) {
		t.Fatalf("job should wait until after the block: %+v", d)
	}
	if !strings.Contains(d.Reason, "your time") {
		t.Fatalf("reason should name the block: %q", d.Reason)
	}
}

func TestShortJobFitsBeforeBlock(t *testing.T) {
	b := model.Block{ID: 1, Start: t0.Add(60 * time.Minute), End: t0.Add(120 * time.Minute)}
	r := Plan(State{Now: t0, Jobs: []model.Job{job(1, "a", model.Normal, 1, 30)}, Blocks: []model.Block{b}, Machine: machine(), Settings: settings()})
	if r.Decisions[1].Verdict != Go {
		t.Fatalf("job ends before the block, should go: %+v", r.Decisions[1])
	}
}

func TestRunningJobWrapsUpBeforeBlock(t *testing.T) {
	j := job(1, "a", model.Normal, 1, 120)
	j.State = model.StateRunning
	j.StartedAt = t0
	b := model.Block{ID: 1, Start: t0.Add(40 * time.Minute), End: t0.Add(90 * time.Minute)}
	r := Plan(State{Now: t0, Jobs: []model.Job{j}, Blocks: []model.Block{b}, Machine: machine(), Settings: settings()})
	d := r.Decisions[1]
	if d.Verdict != WrapUp || !d.Until.Equal(b.Start) {
		t.Fatalf("want wrap up by block start: %+v", d)
	}
	r = Plan(State{Now: t0.Add(45 * time.Minute), Jobs: []model.Job{j}, Blocks: []model.Block{b}, Machine: machine(), Settings: settings()})
	if r.Decisions[1].Verdict != Pause {
		t.Fatalf("inside the block a running job should pause: %+v", r.Decisions[1])
	}
}

func TestCronDue(t *testing.T) {
	j := job(1, "nightly", model.Normal, 1, 30)
	j.Triggers = []model.Trigger{{Kind: model.TriggerCron, Cron: "0 2 * * *"}}
	r := Plan(State{Now: t0, Jobs: []model.Job{j}, Machine: machine(), Settings: settings()})
	d := r.Decisions[1]
	want := time.Date(2026, 11, 30, 2, 0, 0, 0, time.Local)
	if d.Verdict != Wait || !d.Until.Equal(want) {
		t.Fatalf("want wait until 02:00, got %+v", d)
	}
}

func TestWindow(t *testing.T) {
	j := job(1, "render", model.Low, 1, 30)
	j.Triggers = []model.Trigger{{Kind: model.TriggerWindow, From: "22:00", To: "06:00"}}
	r := Plan(State{Now: t0, Jobs: []model.Job{j}, Machine: machine(), Settings: settings()})
	d := r.Decisions[1]
	if d.Verdict != Wait || d.Until.Hour() != 22 || d.Until.Minute() != 0 {
		t.Fatalf("want wait until 22:00, got %+v", d)
	}
	r = Plan(State{Now: t0.Add(3 * time.Hour), Jobs: []model.Job{j}, Machine: machine(), Settings: settings()})
	if r.Decisions[1].Verdict != Go {
		t.Fatalf("inside the window after midnight should go: %+v", r.Decisions[1])
	}
}

func TestIdle(t *testing.T) {
	j := job(1, "scan", model.Low, 1, 30)
	j.Triggers = []model.Trigger{{Kind: model.TriggerIdle, IdleMin: 10}}
	m := machine()
	r := Plan(State{Now: t0, Jobs: []model.Job{j}, Machine: m, Settings: settings()})
	if r.Decisions[1].Verdict != Wait {
		t.Fatalf("not idle yet: %+v", r.Decisions[1])
	}
	m.IdleSec = 700
	r = Plan(State{Now: t0, Jobs: []model.Job{j}, Machine: m, Settings: settings()})
	if r.Decisions[1].Verdict != Go {
		t.Fatalf("idle long enough: %+v", r.Decisions[1])
	}
}

func TestIdleUnknown(t *testing.T) {
	j := job(1, "scan", model.Low, 1, 30)
	j.Triggers = []model.Trigger{{Kind: model.TriggerIdle, IdleMin: 10}}
	m := machine()
	m.IdleSec, m.IdleUnknown = 7200, true
	r := Plan(State{Now: t0, Jobs: []model.Job{j}, Machine: m, Settings: settings()})
	if r.Decisions[1].Verdict != Wait {
		t.Fatalf("idle time unknown must wait: %+v", r.Decisions[1])
	}
}

func TestPreemptAsksLowerToWrapUp(t *testing.T) {
	low := job(1, "low", model.Low, 8, 240)
	low.State = model.StateRunning
	low.StartedAt = t0.Add(-time.Hour)
	high := job(2, "high", model.Urgent, 6, 30)
	high.CreatedAt = t0.Add(-20 * time.Minute)
	r := Plan(State{Now: t0, Jobs: []model.Job{low, high}, Machine: machine(), Settings: settings()})
	if d := r.Decisions[1]; d.Verdict != WrapUp {
		t.Fatalf("low should be asked to wrap up: %+v", d)
	}
}

func TestUsageRiskOnlyWarns(t *testing.T) {
	a := job(1, "a", model.Normal, 1, 30)
	a.Usage = []model.UsageEstimate{{Tool: "codex", Pct: 25}}
	r := Plan(State{Now: t0, Jobs: []model.Job{a}, Machine: machine(), Settings: settings(),
		Usage: []model.UsageReading{{Tool: "codex", Pct: 81, At: t0.Add(-time.Minute)}}})
	d := r.Decisions[1]
	if d.Verdict != Go {
		t.Fatalf("usage must never block: %+v", d)
	}
	if d.AtRisk == "" {
		t.Fatalf("want a usage warning")
	}
}

func TestMovedByBlock(t *testing.T) {
	jobs := []model.Job{job(1, "a", model.Normal, 1, 30)}
	before := Plan(State{Now: t0, Jobs: jobs, Machine: machine(), Settings: settings()})
	b := model.Block{ID: 1, Start: t0, End: t0.Add(time.Hour)}
	after := Plan(State{Now: t0, Jobs: jobs, Blocks: []model.Block{b}, Machine: machine(), Settings: settings()})
	mv := Moved(before, after)
	if _, ok := mv[1]; !ok {
		t.Fatalf("job should be reported as moved")
	}
}

func TestOtherAppsLoadPersists(t *testing.T) {
	m := machine()
	m.RAMUsedGB = 63.5 // other apps hold almost all memory
	r := Plan(State{Now: t0, Jobs: []model.Job{job(1, "a", model.Normal, 1, 30)}, Machine: m, Settings: settings()})
	d := r.Decisions[1]
	if d.Verdict != Wait || !strings.Contains(d.Reason, "other apps") {
		t.Fatalf("want a wait that names other apps, got %+v", d)
	}
}

func TestPreemptDeadlineStaysPut(t *testing.T) {
	low := job(1, "low", model.Low, 8, 240)
	low.State = model.StateRunning
	low.StartedAt = t0.Add(-time.Hour)
	high := job(2, "high", model.Urgent, 6, 30)
	high.CreatedAt = t0.Add(-20 * time.Minute)
	first := Plan(State{Now: t0, Jobs: []model.Job{low, high}, Machine: machine(), Settings: settings()}).Decisions[1]
	later := Plan(State{Now: t0.Add(3 * time.Minute), Jobs: []model.Job{low, high}, Machine: machine(), Settings: settings()}).Decisions[1]
	if first.Verdict != WrapUp || !later.Until.Equal(first.Until) {
		t.Fatalf("the wrap-up time must not move: %v then %v", first.Until, later.Until)
	}
}
