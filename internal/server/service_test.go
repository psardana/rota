package server

import (
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/psardana/rota/internal/gate"
	"github.com/psardana/rota/internal/model"
	"github.com/psardana/rota/internal/store"
)

func newService(t *testing.T) (*Service, *time.Time) {
	t.Helper()
	st, err := store.Open(filepath.Join(t.TempDir(), "rota.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	s := New(st)
	clock := time.Date(2026, 11, 29, 21, 40, 0, 0, time.Local)
	s.now = func() time.Time { return clock }
	s.notify = nil
	s.machine = model.Machine{At: clock, Cores: 10, RAMGB: 64}
	return s, &clock
}

func TestAgentFlow(t *testing.T) {
	s, clock := newService(t)
	a, err := s.Announce(model.Job{Name: "refactor", Tool: "codex", CPU: 2, RAMGB: 2, EstMin: 90}, true)
	if err != nil {
		t.Fatal(err)
	}
	if a.Decision.Verdict != gate.Go || a.Job.State != model.StateRunning {
		t.Fatalf("want go and running, got %+v", a)
	}
	id := a.Job.ID

	c, err := s.Checkin(id)
	if err != nil || c.Decision.Verdict != gate.Continue {
		t.Fatalf("want continue, got %+v %v", c.Decision, err)
	}

	_, changes, err := s.AddBlock(model.Block{Label: "call", Start: clock.Add(30 * time.Minute), End: clock.Add(90 * time.Minute)})
	if err != nil {
		t.Fatal(err)
	}
	if len(changes) != 1 || !strings.Contains(changes[0], "wrap up") {
		t.Fatalf("the running job should be named: %v", changes)
	}
	c, _ = s.Checkin(id)
	if c.Decision.Verdict != gate.WrapUp {
		t.Fatalf("want wrap up, got %+v", c.Decision)
	}

	f, err := s.Finish(id, "paused", "")
	if err != nil || f.Job.State != model.StatePaused {
		t.Fatalf("want paused, got %+v %v", f.Job.State, err)
	}
	f, _ = s.Ask(id)
	if f.Decision.Verdict != gate.Wait || !f.Decision.Until.Equal(clock.Add(90*time.Minute)) {
		t.Fatalf("want wait until the block ends, got %+v", f.Decision)
	}

	*clock = clock.Add(95 * time.Minute)
	f, _ = s.Ask(id)
	if f.Decision.Verdict != gate.Go {
		t.Fatalf("after the block it should go, got %+v", f.Decision)
	}
	f, err = s.Finish(id, "ok", "")
	if err != nil || f.Job.State != model.StateDone {
		t.Fatalf("one-off should be done, got %s %v", f.Job.State, err)
	}
}

func TestBlockMovesWaitingJobs(t *testing.T) {
	s, clock := newService(t)
	a, _ := s.Announce(model.Job{Name: "nightly", CPU: 1, RAMGB: 1, EstMin: 30,
		Triggers: []model.Trigger{{Kind: model.TriggerAt, At: clock.Add(time.Hour)}}}, false)
	if a.Decision.Verdict != gate.Wait {
		t.Fatalf("want wait, got %+v", a.Decision)
	}
	_, changes, _ := s.AddBlock(model.Block{Start: clock.Add(50 * time.Minute), End: clock.Add(2 * time.Hour)})
	if len(changes) != 1 || !strings.Contains(changes[0], "moved to") {
		t.Fatalf("want the job reported as moved, got %v", changes)
	}
}

func TestRepeatingJobComesBack(t *testing.T) {
	s, clock := newService(t)
	*clock = time.Date(2026, 11, 30, 1, 0, 0, 0, time.Local)
	j := model.Job{Name: "e2e", CPU: 1, RAMGB: 1, EstMin: 30, Triggers: []model.Trigger{{Kind: model.TriggerCron, Cron: "0 2 * * *"}}}
	j, _ = s.st.AddJob(j)
	*clock = clock.Add(time.Hour)
	a, _ := s.Ask(j.ID)
	if a.Decision.Verdict != gate.Go {
		t.Fatalf("cron due now, want go: %+v", a.Decision)
	}
	*clock = clock.Add(30 * time.Minute)
	f, _ := s.Finish(j.ID, "ok", "")
	if f.Job.State != model.StateWaiting {
		t.Fatalf("a cron job should wait for its next run, got %s", f.Job.State)
	}
	if want := time.Date(2026, 12, 1, 2, 0, 0, 0, time.Local); !f.Decision.Until.Equal(want) {
		t.Fatalf("next run should be tomorrow 02:00, got %v", f.Decision.Until)
	}
}

func TestSilentJobIsReleased(t *testing.T) {
	s, clock := newService(t)
	a, _ := s.Announce(model.Job{Name: "quiet", CPU: 1, RAMGB: 1, EstMin: 10}, true)
	*clock = clock.Add(2 * time.Hour)
	s.noticeLocked()
	j, _ := s.st.Job(a.Job.ID)
	if j.State != model.StateLost {
		t.Fatalf("want lost, got %s", j.State)
	}
}

func TestValidation(t *testing.T) {
	s, _ := newService(t)
	bad := []model.Job{
		{},
		{Name: "x", GPU: 150},
		{Name: "x", Triggers: []model.Trigger{{Kind: model.TriggerCron, Cron: "nope"}}},
		{Name: "x", Triggers: []model.Trigger{{Kind: model.TriggerWindow, From: "25:00", To: "06:00"}}},
		{Name: "x", Usage: []model.UsageEstimate{{Tool: "codex", Pct: 140}}},
	}
	for i, j := range bad {
		if _, err := s.Announce(j, false); err == nil {
			t.Errorf("case %d should be refused", i)
		}
	}
}

func TestBookingMovesToFreeSlot(t *testing.T) {
	s, clock := newService(t)
	at := clock.Add(24 * time.Hour)
	big := model.Job{Name: "render", Dir: "/x/video-renders", CPU: 8, RAMGB: 1, EstMin: 120, Planned: true,
		Triggers: []model.Trigger{{Kind: model.TriggerAt, At: at}}}
	a, err := s.Announce(big, false)
	if err != nil || !strings.HasPrefix(a.Note, "Booked for") {
		t.Fatalf("first booking should land as asked: %q %v", a.Note, err)
	}
	if a.Job.Project != "video-renders" {
		t.Fatalf("project should default to the folder name, got %q", a.Job.Project)
	}
	other := model.Job{Name: "tests", Project: "api-server", CPU: 4, RAMGB: 1, EstMin: 30, Planned: true,
		Triggers: []model.Trigger{{Kind: model.TriggerAt, At: at.Add(30 * time.Minute)}}}
	b, _ := s.Announce(other, false)
	if !strings.Contains(b.Note, "instead") || !b.Decision.Until.Equal(at.Add(2*time.Hour)) {
		t.Fatalf("a taken slot should move to the next free one: %q %+v", b.Note, b.Decision)
	}
}

func TestBookedBeforeUnplanned(t *testing.T) {
	s, clock := newService(t)
	_, _ = s.Announce(model.Job{Name: "adhoc", Project: "a", CPU: 8, RAMGB: 1, EstMin: 60}, false)
	b, _ := s.Announce(model.Job{Name: "booked", Project: "b", CPU: 8, RAMGB: 1, EstMin: 60, Planned: true,
		Triggers: []model.Trigger{{Kind: model.TriggerAt, At: *clock}}}, false)
	if b.Decision.Verdict != gate.Go {
		t.Fatalf("booked work should go before ad-hoc work of the same priority: %+v", b.Decision)
	}
}

func TestWeekWarnsWithoutPlan(t *testing.T) {
	s, clock := newService(t)
	_, _ = s.AddProject(model.Project{Name: "docs-site"})
	_, _ = s.Announce(model.Job{Name: "nightly", Project: "web-app", CPU: 1, RAMGB: 1, EstMin: 40, Planned: true,
		Triggers: []model.Trigger{{Kind: model.TriggerCron, Cron: "0 2 * * *"}}}, false)
	_ = clock
	snap, err := s.Snapshot()
	if err != nil {
		t.Fatal(err)
	}
	got := map[string]ProjectWeek{}
	for _, p := range snap.Projects {
		got[p.Name] = p
	}
	if got["docs-site"].Warning == "" {
		t.Fatalf("a project with nothing booked should be flagged: %+v", got["docs-site"])
	}
	if tk := got["web-app"]; tk.Booked != 7 || tk.Warning != "" {
		t.Fatalf("a nightly booking should give 7 runs this week, got %+v", tk)
	}
}

func TestEmptySnapshotHasLists(t *testing.T) {
	s, _ := newService(t)
	snap, err := s.Snapshot()
	if err != nil {
		t.Fatal(err)
	}
	if snap.Jobs == nil || snap.Events == nil || snap.Blocks == nil || snap.Projects == nil || snap.Plan.Runs == nil {
		t.Fatalf("an empty Rota must still send empty lists: %+v", snap)
	}
}

func TestPruneAfterKeepDays(t *testing.T) {
	s, clock := newService(t)
	old, _ := s.Announce(model.Job{Name: "old", EstMin: 5}, false)
	_, _ = s.Cancel(old.Job.ID)
	waiting, _ := s.Announce(model.Job{Name: "waiting", EstMin: 5, Triggers: []model.Trigger{{Kind: model.TriggerAt, At: clock.Add(30 * 24 * time.Hour)}}}, false)
	*clock = clock.Add(8 * 24 * time.Hour)
	s.noticeLocked()
	if _, err := s.st.Job(old.Job.ID); err != store.ErrNotFound {
		t.Fatalf("a job finished 8 days ago is deleted: %v", err)
	}
	if _, err := s.st.Job(waiting.Job.ID); err != nil {
		t.Fatalf("waiting jobs stay: %v", err)
	}
	if evs, _ := s.st.Events(50, 0); len(evs) != 0 {
		t.Fatalf("old activity is deleted, %d left", len(evs))
	}
	set, _ := s.st.Settings()
	set.KeepDays = 0
	if s.SaveSettings(set) == nil {
		t.Fatal("keep days must be at least 1")
	}
}
