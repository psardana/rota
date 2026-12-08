package server

import (
	"testing"
	"time"

	"github.com/psardana/rota/internal/enforce"
	"github.com/psardana/rota/internal/model"
)

func db(name string) model.Job {
	return model.Job{Name: name, Needs: []string{"db"}, EstMin: 120}
}

func wantState(t *testing.T, s *Service, id int64, state string) {
	t.Helper()
	if a, err := s.Job(id); err != nil || a.Job.State != state {
		t.Fatalf("job %d: want %s, got %s (%v)", id, state, a.Job.State, err)
	}
}

// ---- commands Rota runs itself ----

func enforcedDB(t *testing.T, s *Service, fb *fakeBackend) (int64, int64) {
	t.Helper()
	j := db("command")
	j.Enforce = &model.Enforcement{Command: "make e2e"}
	a, err := s.Announce(j, false)
	if err != nil {
		t.Fatal(err)
	}
	task, _ := fb.Add(enforce.Spec{})
	if _, err := s.AttachTask(a.Job.ID, task); err != nil {
		t.Fatal(err)
	}
	wantState(t, s, a.Job.ID, model.StateRunning)
	return a.Job.ID, task
}

func TestKilledCommandFreesItsName(t *testing.T) {
	for _, frozen := range []bool{false, true} {
		s, clock, fb, _ := enforced(t)
		id, task := enforcedDB(t, s, fb)
		if frozen {
			if _, _, err := s.AddBlock(model.Block{Start: *clock, End: clock.Add(3 * time.Hour)}); err != nil {
				t.Fatal(err)
			}
			tick(s)
			wantState(t, s, id, model.StatePaused)
		}
		fb.tasks[task] = enforce.Task{ID: task, Status: enforce.TaskDone, Exit: 137, Result: "Failed"}
		tick(s)
		wantState(t, s, id, model.StateFailed)
		if snap, _ := s.Snapshot(); len(snap.Named) != 0 {
			t.Fatalf("frozen %v: still held: %+v", frozen, snap.Named)
		}
	}
}

func TestRestartBetweenGoAndStart(t *testing.T) {
	s, _, fb, _ := enforced(t)
	id, task := enforcedDB(t, s, fb)
	fb.set(task, enforce.TaskStashed) // the go was saved, but the start never reached the backend
	tick(s)
	if fb.last() != "start 0" || fb.tasks[task].Status != enforce.TaskRunning {
		t.Fatalf("the task should be started, or it holds its name for good: %v", fb.calls)
	}
	wantState(t, s, id, model.StateRunning)
}
