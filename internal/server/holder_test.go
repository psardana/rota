//go:build darwin || linux

package server

import (
	"os"
	"os/exec"
	"path/filepath"
	"syscall"
	"testing"
	"time"

	"github.com/psardana/rota/internal/enforce"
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

// processGroup starts a shell in a new process group that leaves a child
// running in the background, as a script with `cmd &` does.
func processGroup(t *testing.T) (pgid int, killLeader, killAll func()) {
	t.Helper()
	cmd := exec.Command("sh", "-c", "sleep 300 & sleep 300")
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	pgid = cmd.Process.Pid
	killLeader = func() { _ = cmd.Process.Kill(); _ = cmd.Wait() }
	killAll = func() { _ = syscall.Kill(-pgid, syscall.SIGKILL); killLeader() }
	t.Cleanup(killAll)
	for end := time.Now().Add(5 * time.Second); ; time.Sleep(20 * time.Millisecond) {
		if m, _ := enforce.GroupMembers(pgid); len(m) >= 2 {
			return
		}
		if time.Now().After(end) {
			t.Fatal("the background child did not start")
		}
	}
}

func TestGroupHoldsUntilItsLastProcessEnds(t *testing.T) {
	s, _ := newService(t)
	pgid, killLeader, killAll := processGroup(t)
	a, err := s.AnnounceAs(db("script"), true, Caller{PGID: pgid})
	if err != nil || a.Decision.Verdict != gate.Go {
		t.Fatalf("%+v %v", a.Decision, err)
	}
	// The script is killed -9, but the child it left in the background runs on.
	killLeader()
	b, _ := s.Announce(db("next"), true)
	if b.Decision.Verdict != gate.Wait {
		t.Fatalf("the background child still holds the name: %+v", b.Decision)
	}
	tick(s)
	wantState(t, s, a.Job.ID, model.StateRunning)
	killAll()
	for end := time.Now().Add(5 * time.Second); ; time.Sleep(20 * time.Millisecond) {
		if b, _ = s.Ask(b.Job.ID); b.Decision.Verdict == gate.Go {
			break
		}
		if time.Now().After(end) {
			t.Fatalf("the group is empty: %+v", b.Decision)
		}
	}
	wantState(t, s, a.Job.ID, model.StateLost)
}

func TestReusedGroupIDIsNotTheHolder(t *testing.T) {
	s, _ := newService(t)
	pgid, _, _ := processGroup(t)
	a, _ := s.AnnounceAs(db("before the reboot"), true, Caller{PGID: pgid})
	j, _ := s.st.Job(a.Job.ID)
	j.Holder.Boot = "an earlier boot"
	if err := s.st.SaveJob(j); err != nil {
		t.Fatal(err)
	}
	tick(s)
	wantState(t, s, a.Job.ID, model.StateLost)
}

func TestGroupNeedsALiveProcess(t *testing.T) {
	s, _ := newService(t)
	pgid, _, killAll := processGroup(t)
	killAll()
	if _, err := s.AnnounceAs(db("late"), true, Caller{PGID: pgid}); err == nil {
		t.Fatal("an empty group cannot hold a job")
	}
	if _, err := s.AnnounceAs(db("both"), true, Caller{PID: os.Getpid(), PGID: os.Getpid()}); err == nil {
		t.Fatal("--pid and --pgid together are refused")
	}
}

func TestGroupEscapeIsReportedOnce(t *testing.T) {
	s, _ := newService(t)
	pgid, _, _ := processGroup(t)
	a, _ := s.AnnounceAs(db("daemon"), true, Caller{PGID: pgid})
	s.enf.procs = func() ([]enforce.Proc, error) {
		return []enforce.Proc{
			{PID: pgid, PPID: 1, PGID: pgid},
			{PID: 99999, PPID: pgid, PGID: 99999, Comm: "/usr/sbin/daemonish"},
		}, nil
	}
	tick(s)
	tick(s)
	n := 0
	evs, _ := s.st.Events(100, 0)
	for _, e := range evs {
		if e.JobID == a.Job.ID && e.Kind == "escape" {
			n++
		}
	}
	if n != 1 {
		t.Fatalf("want one warning, got %d", n)
	}
}
