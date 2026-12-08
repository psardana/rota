package server

import (
	"os"
	"testing"
	"time"

	"github.com/psardana/rota/internal/enforce"
	"github.com/psardana/rota/internal/model"
)

func TestHeavyCommandsAreNoticedByWhatTheyUse(t *testing.T) {
	s, clock, fb, _ := enforced(t)
	agent := os.Getpid() // a process that is alive
	r, err := s.SessionEvent(enforce.SessionEvent{Tool: "codex", Session: "a", Dir: "/tmp/sample-app", Event: enforce.EventStart, AgentPID: agent})
	if err != nil {
		t.Fatal(err)
	}
	table := []enforce.Proc{}
	s.enf.procs = func() ([]enforce.Proc, error) { return table, nil }
	s.enf.cmdline = func(int) string { return "./crunch --all" }
	look := func(after time.Duration) []model.Job {
		*clock = clock.Add(after)
		s.mu.Lock()
		s.watchLocked()
		s.mu.Unlock()
		jobs, _ := s.st.Jobs(false)
		var out []model.Job
		for _, j := range jobs {
			if j.Kind == model.KindNoticed {
				out = append(out, j)
			}
		}
		return out
	}
	shell := enforce.Proc{PID: 900001, PPID: agent, Comm: "/bin/zsh"}
	busy := enforce.Proc{PID: 900002, PPID: 900001, CPU: 250, Comm: "/opt/bin/crunch"}
	more := enforce.Proc{PID: 900003, PPID: 900002, CPU: 150, Comm: "worker"}

	// Short: gone again before 30 seconds.
	table = []enforce.Proc{shell, busy, more}
	look(10 * time.Second)
	look(10 * time.Second)
	table = nil
	if n := look(10 * time.Second); len(n) != 0 {
		t.Fatalf("a short command is never a job: %+v", n)
	}

	// Two cores for long: not enough.
	table = []enforce.Proc{shell, busy}
	for i := 0; i < 6; i++ {
		if n := look(10 * time.Second); len(n) != 0 {
			t.Fatalf("a small command is never a job: %+v", n)
		}
	}

	// Four cores together for 30 seconds.
	table = []enforce.Proc{shell, busy, more}
	for i := 0; i < 3; i++ {
		if n := look(10 * time.Second); len(n) != 0 {
			t.Fatalf("too early: %+v", n)
		}
	}
	n := look(10 * time.Second)
	if len(n) != 1 || n[0].State != model.StateRunning || n[0].CPU != 4 || n[0].Runs != 1 || clock.Sub(n[0].StartedAt) != enforce.NoticeAfter || n[0].Name != "sample-app: crunch" || n[0].Detail != "./crunch --all" || n[0].Enforce.ParentJob != r.JobID {
		t.Fatalf("want one noticed job: %+v", n)
	}
	plan, _, _ := s.plan()
	declared := 0.5 // the session's own share
	if got := plan.Capacity.CPUTaken; got > max(declared, s.machine.CPUUsed)+0.01 {
		t.Fatalf("what is measured must not count twice: %.1f cores taken", got)
	}
	if ev, _ := s.st.Events(50, 0); len(ev) != 0 {
		t.Fatalf("the feed stays quiet: %+v", ev)
	}
	for _, c := range fb.calls {
		if c != "group" {
			t.Fatalf("noticing only watches, got %q", c)
		}
	}

	// A restart keeps the job instead of making a second one.
	s.enf.watched = map[int]*watched{}
	if n = look(10 * time.Second); len(n) != 1 {
		t.Fatalf("after a restart: %+v", n)
	}
	table = nil
	if n = look(10 * time.Second); len(n) != 1 || n[0].State != model.StateDone {
		t.Fatalf("it ended: %+v", n)
	}
}

func TestCatchOffLeavesCommandsAlone(t *testing.T) {
	s, clock, _, _ := enforced(t)
	set, _ := s.st.Settings()
	set.Enforce.CatchOff = true
	if err := s.st.SaveSettings(set); err != nil {
		t.Fatal(err)
	}
	ev := enforce.SessionEvent{Tool: "codex", Session: "a", Dir: "/tmp/sample-app", Event: enforce.EventPre, Command: "npx playwright test"}
	r, err := s.SessionEvent(ev)
	if err != nil || r.Action != enforce.ActPass {
		t.Fatalf("want it left alone: %+v %v", r, err)
	}
	// The person's blocked time still wins.
	if _, _, err := s.AddBlock(model.Block{Start: *clock, End: clock.Add(time.Hour)}); err != nil {
		t.Fatal(err)
	}
	if r, _ = s.SessionEvent(ev); r.Action != enforce.ActDeny {
		t.Fatalf("want it turned away in blocked time: %+v", r)
	}
}
