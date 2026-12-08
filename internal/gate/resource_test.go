package gate

import (
	"strings"
	"testing"
	"time"

	"github.com/psardana/rota/internal/model"
)

func needing(j model.Job, names ...string) model.Job {
	j.Needs = names
	return j
}

func running(j model.Job, ago time.Duration) model.Job {
	j.State, j.StartedAt = model.StateRunning, t0.Add(-ago)
	return j
}

func TestNamedResourceTakesTurns(t *testing.T) {
	holder := running(needing(job(1, "publish", model.Normal, 1, 30), "release-login"), 10*time.Minute)
	next := needing(job(2, "publish docs", model.Normal, 1, 10), "release-login")
	other := job(3, "unrelated", model.Low, 1, 240)
	r := Plan(State{Now: t0, Jobs: []model.Job{holder, next, other}, Machine: machine(), Settings: settings()})
	d := r.Decisions[2]
	if d.Verdict != Wait || !d.Until.Equal(t0.Add(20*time.Minute)) {
		t.Fatalf("should wait for the holder to finish: %+v", d)
	}
	if !strings.Contains(d.Reason, "release-login, held by publish") {
		t.Fatalf("the reason should say who has it: %q", d.Reason)
	}
	if r.Decisions[3].Verdict != Go {
		t.Fatalf("a job that does not need it is not held back: %+v", r.Decisions[3])
	}
}

func TestNamedResourceCapacity(t *testing.T) {
	set := settings()
	set.Resources = map[string]int{"test-db": 2}
	jobs := []model.Job{
		needing(job(1, "a", model.Normal, 1, 30), "test-db"),
		needing(job(2, "b", model.Normal, 1, 30), "test-db"),
		needing(job(3, "c", model.Normal, 1, 30), "test-db"),
	}
	r := Plan(State{Now: t0, Jobs: jobs, Machine: machine(), Settings: set})
	if r.Decisions[1].Verdict != Go || r.Decisions[2].Verdict != Go {
		t.Fatalf("two fit: %+v %+v", r.Decisions[1], r.Decisions[2])
	}
	if d := r.Decisions[3]; d.Verdict != Wait || !d.Until.Equal(t0.Add(30*time.Minute)) {
		t.Fatalf("the third waits: %+v", d)
	}
}

func TestHigherJobKeepsItsCoresWhileWaitingForAName(t *testing.T) {
	holder := running(needing(job(1, "holder", model.Normal, 1, 30), "port:5432"), 0)
	big := needing(job(2, "big", model.High, 8, 60), "port:5432")
	long := job(3, "long", model.Low, 4, 240) // would still hold 4 cores when big's turn comes
	short := job(4, "short", model.Low, 4, 20)
	small := job(5, "small", model.Low, 1, 240) // fits beside big
	r := Plan(State{Now: t0, Jobs: []model.Job{holder, big, long, short, small}, Machine: machine(), Settings: settings()})
	if d := r.Decisions[2]; d.Verdict != Wait || !d.Until.Equal(t0.Add(30*time.Minute)) {
		t.Fatalf("big starts when the port is free: %+v", d)
	}
	if r.Decisions[3].Verdict != Wait {
		t.Fatalf("long must not push big back: %+v", r.Decisions[3])
	}
	if r.Decisions[4].Verdict != Go || r.Decisions[5].Verdict != Go {
		t.Fatalf("jobs that cannot delay big may start: %+v %+v", r.Decisions[4], r.Decisions[5])
	}
}

func TestHigherJobKeepsItsOtherNames(t *testing.T) {
	holder := running(needing(job(1, "holder", model.Normal, 1, 30), "login"), 0)
	both := needing(job(2, "both", model.High, 1, 30), "login", "test-db")
	long := needing(job(3, "long", model.Low, 1, 240), "test-db")
	r := Plan(State{Now: t0, Jobs: []model.Job{holder, both, long}, Machine: machine(), Settings: settings()})
	if r.Decisions[3].Verdict != Wait {
		t.Fatalf("long would take test-db from the higher job: %+v", r.Decisions[3])
	}
}

func TestFrozenJobKeepsItsName(t *testing.T) {
	frozen := needing(job(1, "frozen", model.Normal, 1, 30), "login")
	frozen.State, frozen.PausedAt = model.StatePaused, t0
	frozen.Enforce = &model.Enforcement{Frozen: true}
	next := needing(job(2, "next", model.High, 1, 10), "login")
	r := Plan(State{Now: t0, Jobs: []model.Job{frozen, next}, Machine: machine(), Settings: settings()})
	if r.Decisions[1].Verdict != Go {
		t.Fatalf("the frozen job resumes: its own name is not in its way: %+v", r.Decisions[1])
	}
	if d := r.Decisions[2]; d.Verdict != Wait || !d.Until.Equal(t0.Add(30*time.Minute)) {
		t.Fatalf("others wait for it, whatever their priority: %+v", d)
	}
}

func TestJobStartedThisSecondAlreadyHolds(t *testing.T) {
	holder := needing(job(1, "holder", model.Normal, 8, 30), "login")
	holder.State, holder.StartedAt = model.StateRunning, t0.Add(300*time.Millisecond)
	jobs := []model.Job{holder, needing(job(2, "same name", model.Normal, 1, 10), "login"), job(3, "same cores", model.Normal, 8, 10)}
	r := Plan(State{Now: t0.Add(800 * time.Millisecond), Jobs: jobs, Machine: machine(), Settings: settings()})
	if r.Decisions[2].Verdict != Wait || r.Decisions[3].Verdict != Wait {
		t.Fatalf("both should wait: %+v %+v", r.Decisions[2], r.Decisions[3])
	}
}
