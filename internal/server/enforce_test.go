package server

import (
	"fmt"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/psardana/rota/internal/enforce"
	"github.com/psardana/rota/internal/gate"
	"github.com/psardana/rota/internal/model"
)

// fakeBackend stands in for pueue.
type fakeBackend struct {
	tasks map[int64]enforce.Task
	specs map[int64]enforce.Spec
	calls []string
	next  int64
}

func newFake() *fakeBackend {
	return &fakeBackend{tasks: map[int64]enforce.Task{}, specs: map[int64]enforce.Spec{}}
}

func (f *fakeBackend) Name() string { return "fake" }
func (f *fakeBackend) Check() error { return nil }
func (f *fakeBackend) Add(s enforce.Spec) (int64, error) {
	id := f.next
	f.next++
	f.tasks[id] = enforce.Task{ID: id, Status: enforce.TaskStashed}
	f.specs[id] = s
	f.calls = append(f.calls, fmt.Sprintf("add %d", id))
	return id, nil
}
func (f *fakeBackend) set(id int64, st string) {
	t := f.tasks[id]
	t.Status = st
	f.tasks[id] = t
}
func (f *fakeBackend) Start(id int64) error {
	f.calls = append(f.calls, fmt.Sprintf("start %d", id))
	f.set(id, enforce.TaskRunning)
	return nil
}
func (f *fakeBackend) Pause(id int64) error {
	f.calls = append(f.calls, fmt.Sprintf("pause %d", id))
	f.set(id, enforce.TaskPaused)
	return nil
}
func (f *fakeBackend) Resume(id int64) error {
	f.calls = append(f.calls, fmt.Sprintf("resume %d", id))
	f.set(id, enforce.TaskRunning)
	return nil
}
func (f *fakeBackend) Kill(id int64, sig string) error {
	f.calls = append(f.calls, fmt.Sprintf("kill %d %s", id, sig))
	f.tasks[id] = enforce.Task{ID: id, Status: enforce.TaskDone, Exit: 143, Result: "Killed"}
	return nil
}
func (f *fakeBackend) Tasks() (map[int64]enforce.Task, error) {
	out := map[int64]enforce.Task{}
	for k, v := range f.tasks {
		out[k] = v
	}
	return out, nil
}
func (f *fakeBackend) Log(id int64) ([]byte, error) {
	return []byte(fmt.Sprintf("output of task %d\n", id)), nil
}
func (f *fakeBackend) EnsureGroup(string, int) error {
	f.calls = append(f.calls, "group")
	return nil
}
func (f *fakeBackend) last() string { return f.calls[len(f.calls)-1] }

func enforced(t *testing.T) (*Service, *time.Time, *fakeBackend, string) {
	s, clock := newService(t)
	fb := newFake()
	dir := t.TempDir()
	s.SetEnforcer(fb, dir)
	s.enf.procs = func() ([]enforce.Proc, error) { return nil, nil }
	tick(s)
	return s, clock, fb, dir
}

func tick(s *Service) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.enforceSyncLocked()
	s.noticeLocked()
	s.enforceActLocked()
}

func TestEnforcedCommand(t *testing.T) {
	s, clock, fb, _ := enforced(t)
	a, err := s.Announce(model.Job{Name: "build", CPU: 4, RAMGB: 20, EstMin: 60, Enforce: &model.Enforcement{Command: "make"}}, false)
	if err != nil {
		t.Fatal(err)
	}
	if a.Job.Enforce.TaskID != -1 || a.Job.State != model.StateWaiting || a.Job.Kind != "shell" {
		t.Fatalf("announced: %+v", a.Job)
	}
	task, _ := fb.Add(enforce.Spec{Command: "make"})
	j, err := s.AttachTask(a.Job.ID, task)
	if err != nil {
		t.Fatal(err)
	}
	if j.State != model.StateRunning || fb.last() != "start 0" {
		t.Fatalf("it should start at once: %s, %v", j.State, fb.calls)
	}

	// Blocked time starts now: Rota really pauses it, and it keeps its memory.
	if _, _, err := s.AddBlock(model.Block{Label: "call", Start: *clock, End: clock.Add(time.Hour)}); err != nil {
		t.Fatal(err)
	}
	tick(s)
	j, _ = s.st.Job(j.ID)
	if j.State != model.StatePaused || !j.Enforce.Frozen || fb.last() != "pause 0" {
		t.Fatalf("want frozen: %s %+v %v", j.State, j.Enforce, fb.calls)
	}
	snap, _ := s.Snapshot()
	if snap.Plan.Capacity.RAMTaken < 20 {
		t.Fatalf("a frozen job's memory still counts as taken, got %.0f GB", snap.Plan.Capacity.RAMTaken)
	}
	// A job that needs that memory cannot start beside it.
	big, _ := s.Announce(model.Job{Name: "big", CPU: 1, RAMGB: 50, EstMin: 10}, false)
	if big.Decision.Verdict == gate.Go {
		t.Fatal("the frozen job's memory is not free")
	}
	_, _ = s.Cancel(big.Job.ID)

	*clock = clock.Add(61 * time.Minute)
	tick(s)
	j, _ = s.st.Job(j.ID)
	if j.State != model.StateRunning || j.Enforce.Frozen || fb.last() != "resume 0" {
		t.Fatalf("want resumed: %s %+v %v", j.State, j.Enforce, fb.calls)
	}

	fb.tasks[0] = enforce.Task{ID: 0, Status: enforce.TaskDone, OK: true}
	tick(s)
	j, _ = s.st.Job(j.ID)
	if j.State != model.StateDone || j.Enforce.Exit == nil || *j.Enforce.Exit != 0 {
		t.Fatalf("want done: %s %+v", j.State, j.Enforce)
	}
	b, err := os.ReadFile(j.Enforce.Log)
	if err != nil || !strings.Contains(string(b), "output of task 0") {
		t.Fatalf("log kept: %q %v", b, err)
	}
	if lg, _, runs, err := s.Log(j.ID, 0); err != nil || len(lg) == 0 || len(runs) != 1 {
		t.Fatal("rota logs reads the kept copy")
	}
}

func TestEnforcedFailureAndCancel(t *testing.T) {
	s, _, fb, _ := enforced(t)
	a, _ := s.Announce(model.Job{Name: "tests", EstMin: 10, Enforce: &model.Enforcement{Command: "go test ./..."}}, false)
	task, _ := fb.Add(enforce.Spec{})
	_, _ = s.AttachTask(a.Job.ID, task)
	fb.tasks[task] = enforce.Task{ID: task, Status: enforce.TaskDone, Exit: 2, Result: "Failed"}
	tick(s)
	j, _ := s.st.Job(a.Job.ID)
	if j.State != model.StateFailed || *j.Enforce.Exit != 2 {
		t.Fatalf("want failed with exit 2: %s %+v", j.State, j.Enforce)
	}

	b, _ := s.Announce(model.Job{Name: "render", EstMin: 10, Enforce: &model.Enforcement{Command: "nohup ./render &"}}, false)
	if b.Job.Enforce.Escapes == "" {
		t.Fatal("a command that detaches is flagged")
	}
	task, _ = fb.Add(enforce.Spec{})
	_, _ = s.AttachTask(b.Job.ID, task)
	_, _ = s.Cancel(b.Job.ID)
	if fb.last() != fmt.Sprintf("kill %d SIGTERM", task) {
		t.Fatalf("cancel kills the task: %v", fb.calls)
	}
	if _, err := s.Announce(model.Job{Name: "x", Enforce: &model.Enforcement{}}, false); err == nil {
		t.Fatal("an enforced job needs a command")
	}
}

func TestEnforcedWrapUpPausesAtTheDeadline(t *testing.T) {
	s, clock, fb, _ := enforced(t)
	a, _ := s.Announce(model.Job{Name: "build", EstMin: 60, Enforce: &model.Enforcement{Command: "make"}}, false)
	task, _ := fb.Add(enforce.Spec{})
	_, _ = s.AttachTask(a.Job.ID, task)
	_, _, _ = s.AddBlock(model.Block{Start: clock.Add(20 * time.Minute), End: clock.Add(80 * time.Minute)})
	tick(s)
	if j, _ := s.st.Job(a.Job.ID); j.State != model.StateRunning {
		t.Fatal("a plain command keeps running until its wrap-up time")
	}
	*clock = clock.Add(20 * time.Minute)
	tick(s)
	if j, _ := s.st.Job(a.Job.ID); j.State != model.StatePaused || fb.last() != fmt.Sprintf("pause %d", task) {
		t.Fatalf("paused at the deadline: %s %v", j.State, fb.calls)
	}
}

func TestSessionHooks(t *testing.T) {
	s, clock, fb, _ := enforced(t)
	ev := enforce.SessionEvent{Tool: "claude", Session: "abc", Dir: "/tmp/sample-app", Event: enforce.EventStart}
	r, err := s.SessionEvent(ev)
	if err != nil {
		t.Fatal(err)
	}
	j, _ := s.st.Job(r.JobID)
	if j.Kind != model.KindSession || j.State != model.StateRunning || j.Project != "sample-app" || !strings.Contains(j.Enforce.Resume, "--resume abc") {
		t.Fatalf("session job: %+v %+v", j, j.Enforce)
	}

	pre := ev
	pre.Event = enforce.EventPre
	for _, c := range []string{"ls -la", "go test ./...", "make"} {
		pre.Command = c
		if r, _ := s.SessionEvent(pre); r.Action != enforce.ActPass {
			t.Fatalf("%q runs as it is: %+v", c, r)
		}
	}
	pre.Command = "npx playwright test"
	r, _ = s.SessionEvent(pre)
	if r.Action != enforce.ActRoute || r.Route == nil || r.Route.Parent != j.ID || r.JobID != j.ID {
		t.Fatalf("heavy commands are routed: %+v", r)
	}
	pre.Command = "rota run --enforce -- npx playwright test"
	if r, _ := s.SessionEvent(pre); r.Action != enforce.ActPass {
		t.Fatal("never routed twice")
	}

	// Blocked time soon: the session is told once, and heavy commands that
	// would run into it are refused.
	_, _, _ = s.AddBlock(model.Block{Label: "focus", Start: clock.Add(8 * time.Minute), End: clock.Add(60 * time.Minute)})
	post := ev
	post.Event = enforce.EventPost
	r, _ = s.SessionEvent(post)
	if !strings.Contains(r.Context, "safe stopping point") || !strings.Contains(r.Context, "resume") {
		t.Fatalf("wrap-up advice: %q", r.Context)
	}
	if r, _ := s.SessionEvent(post); r.Context != "" {
		t.Fatal("the same advice is given once")
	}
	pre.Command = "npm run e2e"
	if r, _ := s.SessionEvent(pre); r.Action != enforce.ActDeny {
		t.Fatalf("20 min of browser tests cannot finish before the block: %+v", r)
	}

	// The agent ends its turn: the session is paused and will be resumed.
	stop := ev
	stop.Event = enforce.EventStop
	_, _ = s.SessionEvent(stop)
	j, _ = s.st.Job(j.ID)
	if j.State != model.StatePaused || !j.Enforce.ResumePending {
		t.Fatalf("wrapped up: %s %+v", j.State, j.Enforce)
	}

	*clock = clock.Add(61 * time.Minute)
	tick(s)
	j, _ = s.st.Job(j.ID)
	if j.State != model.StateRunning || j.Enforce.ResumePending || !strings.HasPrefix(fb.last(), "start") {
		t.Fatalf("resumed: %s %+v %v", j.State, j.Enforce, fb.calls)
	}
	if spec := fb.specs[j.Enforce.TaskID]; !strings.Contains(spec.Command, "claude --resume abc") || spec.Dir != "/tmp/sample-app" {
		t.Fatalf("resume spec: %+v", spec)
	}
	// The resumed session reports in under the same job.
	start := ev
	start.Source = "resume"
	if r, _ := s.SessionEvent(start); r.JobID != j.ID {
		t.Fatal("same job after resume")
	}
	end := ev
	end.Event = enforce.EventEnd
	_, _ = s.SessionEvent(end)
	if j, _ = s.st.Job(j.ID); j.State != model.StateDone {
		t.Fatalf("ended: %s", j.State)
	}
}

func TestBackstopStopsChildrenNotTheAgent(t *testing.T) {
	s, clock, _, _ := enforced(t)
	agent := os.Getpid() // alive, and never signalled
	ps := []enforce.Proc{
		{PID: agent, PPID: 1, PGID: agent, CPU: 5, Comm: "claude"},
		{PID: 9001, PPID: agent, PGID: 9001, CPU: 300, Comm: "go"},
		{PID: 9002, PPID: agent, PGID: 9002, CPU: 1, RSSKB: 1000, Comm: "zsh"},
	}
	s.enf.procs = func() ([]enforce.Proc, error) { return ps, nil }
	var stopped []int
	s.enf.terminate = func(ps []enforce.Proc, a int) []string {
		var n []string
		for _, p := range ps {
			if p.PID == a {
				t.Fatal("the backstop tried to stop the agent")
			}
			stopped = append(stopped, p.PID)
			n = append(n, p.Comm)
		}
		return n
	}
	r, _ := s.SessionEvent(enforce.SessionEvent{Tool: "claude", Session: "s2", Dir: "/tmp/sample-app", Event: enforce.EventStart, AgentPID: agent})
	_, _, _ = s.AddBlock(model.Block{Start: clock.Add(10 * time.Minute), End: clock.Add(2 * time.Hour)})
	tick(s)
	if len(stopped) != 0 {
		t.Fatal("nothing is stopped before the deadline")
	}
	*clock = clock.Add(16 * time.Minute) // past the wrap-up time and the 5 min grace
	tick(s)
	if len(stopped) != 1 || stopped[0] != 9001 {
		t.Fatalf("stopped %v", stopped)
	}
	j, _ := s.st.Job(r.JobID)
	if j.State != model.StateRunning || j.Enforce.Stopped != 1 {
		t.Fatalf("the session itself keeps running: %s %+v", j.State, j.Enforce)
	}
	ev, _ := s.st.Events(5, 0)
	if len(ev) == 0 || ev[0].Kind != model.EventNeedsYou || ev[0].Level != "warn" {
		t.Fatalf("Pi is told: %+v", ev)
	}
}

func TestSessionEndCancelsHeldCommands(t *testing.T) {
	s, clock, fb, _ := enforced(t)
	ev := enforce.SessionEvent{Tool: "claude", Session: "held", Dir: "/tmp/sample-app", Event: enforce.EventStart}
	r, _ := s.SessionEvent(ev)
	// Blocked time now: the routed command is held.
	_, _, _ = s.AddBlock(model.Block{Start: *clock, End: clock.Add(time.Hour)})
	a, err := s.Announce(model.Job{Name: "render", CPU: 4, RAMGB: 4, EstMin: 30, Enforce: &model.Enforcement{Command: "ffmpeg -i a b", ParentJob: r.JobID}}, false)
	if err != nil {
		t.Fatal(err)
	}
	task, _ := fb.Add(enforce.Spec{Command: "ffmpeg -i a b"})
	if j, _ := s.AttachTask(a.Job.ID, task); j.State != model.StateWaiting {
		t.Fatalf("held: %s", j.State)
	}
	end := ev
	end.Event = enforce.EventEnd
	_, _ = s.SessionEvent(end)
	if j, _ := s.st.Job(a.Job.ID); j.State != model.StateCancelled || !strings.HasPrefix(fb.last(), "kill") {
		t.Fatalf("a held command of an ended session is cancelled: %s %v", j.State, fb.calls)
	}
	evs, _ := s.st.Events(50, 0)
	for _, e := range evs {
		if e.JobID == r.JobID && (strings.Contains(e.Text, "started") || strings.Contains(e.Text, "finished")) {
			t.Fatalf("a session's start and end stay out of the feed: %q", e.Text)
		}
	}
}

func TestEnforcedCommandActivityIsShort(t *testing.T) {
	s, _, fb, _ := enforced(t)
	a, err := s.Announce(model.Job{Name: "render", CPU: 1, RAMGB: 1, EstMin: 10, Enforce: &model.Enforcement{Command: "ffmpeg -i a b"}}, false)
	if err != nil {
		t.Fatal(err)
	}
	task, _ := fb.Add(enforce.Spec{Command: "ffmpeg -i a b"})
	if _, err := s.AttachTask(a.Job.ID, task); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Ask(a.Job.ID); err != nil {
		t.Fatal(err)
	}
	evs, _ := s.Events(50, 0)
	started := false
	for _, e := range evs {
		if e.Kind == "queued" || e.Kind == "go" {
			t.Fatalf("an enforced command should not log %q: %s", e.Kind, e.Text)
		}
		if strings.HasPrefix(e.Text, "Started render") {
			started = true
		}
	}
	if !started {
		t.Fatalf("want a Started line, got %+v", evs)
	}

	// A plain job still says when it got its go.
	p, _ := s.Announce(model.Job{Name: "plain", CPU: 1, RAMGB: 1, EstMin: 10}, false)
	if _, err := s.Ask(p.Job.ID); err != nil {
		t.Fatal(err)
	}
	evs, _ = s.Events(50, 0)
	for _, e := range evs {
		if e.Kind == "go" && e.JobID == p.Job.ID {
			return
		}
	}
	t.Fatal("a plain job lost its go line")
}

func TestHookJobsStayOutOfTheWeekAndTheFeed(t *testing.T) {
	s, clock, _, _ := enforced(t)
	ev := enforce.SessionEvent{Tool: "codex", Session: "quiet", Dir: "/tmp/sample-app", Event: enforce.EventStart}
	r, err := s.SessionEvent(ev)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.Announce(model.Job{Name: "render", Project: "sample-app", CPU: 4, RAMGB: 4, EstMin: 30,
		Enforce: &model.Enforcement{Command: "ffmpeg -i a b", ParentJob: r.JobID}}, false); err != nil {
		t.Fatal(err)
	}
	_, changes, _ := s.AddBlock(model.Block{Start: *clock, End: clock.Add(time.Hour)})
	if len(changes) != 0 {
		t.Fatalf("the block's feed line should not list hook jobs: %v", changes)
	}
	snap, err := s.Snapshot()
	if err != nil {
		t.Fatal(err)
	}
	if len(snap.Projects) != 0 {
		t.Fatalf("a session does not make a project: %+v", snap.Projects)
	}
	for _, e := range snap.Events {
		if e.JobID != 0 {
			t.Fatalf("nothing about hook jobs belongs in the feed: %+v", e)
		}
	}
	if len(snap.Jobs) != 2 || len(snap.Plan.Runs) == 0 {
		t.Fatalf("they still take part in the plan: %d jobs, %d runs", len(snap.Jobs), len(snap.Plan.Runs))
	}
}
