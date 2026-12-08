package store

import (
	"path/filepath"
	"testing"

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
