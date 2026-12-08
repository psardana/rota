package store

import (
	"path/filepath"
	"testing"
	"time"

	"github.com/psardana/rota/internal/model"
)

func TestOldSessionProjectsAreForgottenOnce(t *testing.T) {
	path := filepath.Join(t.TempDir(), "rota.db")
	s, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	for _, p := range []string{"only-sessions", "also-booked", "added-by-hand"} {
		_ = s.EnsureProject(p, "")
	}
	for _, j := range []model.Job{
		{Name: "a", Project: "only-sessions", Kind: model.KindSession},
		{Name: "b", Project: "also-booked", Kind: model.KindSession},
		{Name: "c", Project: "also-booked", Kind: "shell"},
	} {
		if _, err := s.AddJob(j); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := s.db.Exec(`PRAGMA user_version = 0`); err != nil {
		t.Fatal(err)
	}
	s.Close()
	if s, err = Open(path); err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	ps, err := s.Projects()
	if err != nil {
		t.Fatal(err)
	}
	if len(ps) != 2 || ps[0].Name != "added-by-hand" || ps[1].Name != "also-booked" {
		t.Fatalf("got %+v", ps)
	}
}

func TestShortJobsTakeOneLineInTheFeed(t *testing.T) {
	s, err := Open(filepath.Join(t.TempDir(), "rota.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	start := time.Now().Add(-time.Hour)
	add := func(state string, took time.Duration) int64 {
		j, err := s.AddJob(model.Job{Name: "a"})
		if err != nil {
			t.Fatal(err)
		}
		j.State, j.Runs, j.StartedAt, j.FinishedAt = state, 1, start, start.Add(took)
		if err := s.SaveJob(j); err != nil {
			t.Fatal(err)
		}
		for _, k := range []string{"announced", "go", "finished"} {
			_, _ = s.AddEvent(model.Event{Kind: k, JobID: j.ID})
		}
		return j.ID
	}
	want := map[int64]int{
		add(model.StateDone, 8*time.Second):   1,
		add(model.StateDone, 2*time.Minute):   3,
		add(model.StateFailed, 8*time.Second): 3,
	}
	ev, err := s.Events(50, 0)
	if err != nil {
		t.Fatal(err)
	}
	got := map[int64]int{}
	for _, e := range ev {
		got[e.JobID]++
	}
	for id, n := range want {
		if got[id] != n {
			t.Errorf("job %d has %d lines, want %d", id, got[id], n)
		}
	}
}
