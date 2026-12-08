//go:build darwin || linux

package server

import (
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"

	"github.com/psardana/rota/internal/gate"
	"github.com/psardana/rota/internal/model"
	"github.com/psardana/rota/internal/store"
)

// process starts a real process and returns its id and a way to kill it -9.
func process(t *testing.T) (int, func()) {
	t.Helper()
	cmd := exec.Command("sleep", "300")
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	kill := func() { _ = cmd.Process.Kill(); _ = cmd.Wait() }
	t.Cleanup(kill)
	return cmd.Process.Pid, kill
}

func TestDeadWorkFreesItsNameAtOnce(t *testing.T) {
	s, _ := newService(t)
	pid, kill := process(t)
	a, err := s.AnnounceAs(db("crash"), true, Caller{PID: pid})
	if err != nil || a.Decision.Verdict != gate.Go {
		t.Fatalf("%+v %v", a.Decision, err)
	}
	b, _ := s.Announce(db("next"), true)
	if b.Decision.Verdict != gate.Wait {
		t.Fatalf("the holder is alive: %+v", b.Decision)
	}
	kill()
	if b, _ = s.Ask(b.Job.ID); b.Decision.Verdict != gate.Go {
		t.Fatalf("the holder is dead, and no tick is needed: %+v", b.Decision)
	}
	wantState(t, s, a.Job.ID, model.StateLost)
}

func TestLiveWorkNeverCountsAsLost(t *testing.T) {
	s, clock := newService(t)
	pid, _ := process(t)
	a, _ := s.AnnounceAs(db("slow"), true, Caller{PID: pid})
	// It overruns by hours and never checks in, but it is still at work.
	*clock = clock.Add(10 * time.Hour)
	tick(s)
	wantState(t, s, a.Job.ID, model.StateRunning)
	if b, _ := s.Announce(db("next"), true); b.Decision.Verdict != gate.Wait {
		t.Fatalf("two jobs would hold one name: %+v", b.Decision)
	}
}

func TestReusedProcessIDIsNotTheHolder(t *testing.T) {
	s, _ := newService(t)
	a, _ := s.AnnounceAs(db("before the reboot"), true, Caller{PID: os.Getpid()})
	j, _ := s.st.Job(a.Job.ID)
	j.Holder.Start = "an earlier process"
	if err := s.st.SaveJob(j); err != nil {
		t.Fatal(err)
	}
	tick(s)
	wantState(t, s, a.Job.ID, model.StateLost)
}

func TestDeadAgentFreesItsNameAfterMissedCheckins(t *testing.T) {
	s, clock := newService(t)
	agent, kill := process(t)
	a, _ := s.AnnounceAs(db("agent job"), true, Caller{AgentPID: agent})
	kill()
	*clock = clock.Add(9 * time.Minute)
	tick(s)
	wantState(t, s, a.Job.ID, model.StateRunning) // what it started may still check in
	*clock = clock.Add(2 * time.Minute)
	if b, _ := s.Announce(db("next"), true); b.Decision.Verdict != gate.Go {
		t.Fatalf("the agent is dead and silent: %+v", b.Decision)
	}
	wantState(t, s, a.Job.ID, model.StateLost)
}

func TestWorkThatOutlivesItsAgentKeepsItsName(t *testing.T) {
	s, clock := newService(t)
	agent, kill := process(t)
	a, _ := s.AnnounceAs(db("render"), true, Caller{AgentPID: agent})
	kill()
	for range 6 { // a script the agent left running checks in by itself
		*clock = clock.Add(5 * time.Minute)
		if _, err := s.CheckinAs(a.Job.ID, Caller{}); err != nil {
			t.Fatal(err)
		}
		tick(s)
	}
	*clock = clock.Add(15 * time.Minute)
	tick(s)
	wantState(t, s, a.Job.ID, model.StateRunning)
}

func TestDeadWaiterLeavesTheQueue(t *testing.T) {
	s, _ := newService(t)
	pid, kill := process(t)
	a, _ := s.AnnounceAs(db("waiter"), false, Caller{PID: pid})
	kill()
	if b, _ := s.Announce(db("next"), true); b.Decision.Verdict != gate.Go {
		t.Fatalf("a dead job is ahead in the queue: %+v", b.Decision)
	}
	wantState(t, s, a.Job.ID, model.StateLost)
}

func TestBookingOutlivesItsProcess(t *testing.T) {
	s, clock := newService(t)
	pid, kill := process(t)
	nightly := db("nightly")
	nightly.Planned, nightly.Triggers = true, []model.Trigger{{Kind: model.TriggerCron, Cron: "0 2 * * *"}}
	if _, err := s.AnnounceAs(nightly, false, Caller{PID: pid}); err == nil {
		t.Fatal("a booking cannot be tied to a process before it starts")
	}
	a, err := s.Announce(nightly, false)
	if err != nil {
		t.Fatal(err)
	}
	*clock = time.Date(2026, 11, 30, 2, 0, 30, 0, time.Local)
	if r, err := s.AskAs(a.Job.ID, Caller{PID: pid}); err != nil || r.Decision.Verdict != gate.Go {
		t.Fatalf("%+v %v", r.Decision, err)
	}
	kill()
	tick(s)
	wantState(t, s, a.Job.ID, model.StateWaiting) // for the next night
	if b, _ := s.Announce(db("next"), true); b.Decision.Verdict != gate.Go {
		t.Fatalf("the name is free again: %+v", b.Decision)
	}
}

func TestSilentWaiterHoldsNobodyBack(t *testing.T) {
	s, clock := newService(t)
	first := db("silent")
	first.Priority = model.High
	a, _ := s.Announce(first, false) // no known process, and it never asks
	tick(s)
	b, _ := s.Announce(db("next"), true)
	if b.Decision.Verdict != gate.Wait {
		t.Fatalf("it is still its turn: %+v", b.Decision)
	}
	*clock = clock.Add(20 * time.Minute)
	tick(s)
	if b, _ = s.Ask(b.Job.ID); b.Decision.Verdict != gate.Go {
		t.Fatalf("nobody came for the go: %+v", b.Decision)
	}
	// It did not lose its entry, only its turn.
	if r, err := s.Ask(a.Job.ID); err != nil || r.Decision.Verdict != gate.Wait {
		t.Fatalf("now it waits for the other: %+v %v", r.Decision, err)
	}
	_, _ = s.Finish(b.Job.ID, "ok", "")
	if r, _ := s.Ask(a.Job.ID); r.Decision.Verdict != gate.Go {
		t.Fatalf("and then it goes: %+v", r.Decision)
	}
}

func TestRestartKeepsLiveHoldersAndDropsDeadOnes(t *testing.T) {
	path := filepath.Join(t.TempDir(), "rota.db")
	open := func() (*Service, func()) {
		st, err := store.Open(path)
		if err != nil {
			t.Fatal(err)
		}
		s := New(st)
		s.notify = nil
		s.machine = model.Machine{At: time.Now(), Cores: 10, RAMGB: 64}
		return s, func() { st.Close() }
	}
	s, stop := open()
	live, _ := process(t)
	dead, kill := process(t)
	a, _ := s.AnnounceAs(db("live"), true, Caller{PID: live})
	port := model.Job{Name: "dead", Needs: []string{"port:5432"}, EstMin: 120}
	b, _ := s.AnnounceAs(port, true, Caller{PID: dead})
	stop()
	kill() // it dies while Rota is away

	s, stop = open()
	defer stop()
	if r, _ := s.Announce(db("next"), true); r.Decision.Verdict != gate.Wait {
		t.Fatalf("granted twice after a restart: %+v", r.Decision)
	}
	wantState(t, s, a.Job.ID, model.StateRunning)
	port.Name = "next on the port"
	if r, _ := s.Announce(port, true); r.Decision.Verdict != gate.Go {
		t.Fatalf("a stale hold survived the restart: %+v", r.Decision)
	}
	wantState(t, s, b.Job.ID, model.StateLost)
}

func TestPidMustBeRunning(t *testing.T) {
	s, _ := newService(t)
	pid, kill := process(t)
	kill()
	if _, err := s.AnnounceAs(db("typo"), true, Caller{PID: pid}); err == nil {
		t.Fatal("a process that is not running cannot hold anything")
	}
}
