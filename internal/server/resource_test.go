package server

import (
	"testing"

	"github.com/psardana/rota/internal/gate"
	"github.com/psardana/rota/internal/model"
)

func TestNamedResources(t *testing.T) {
	s, _ := newService(t)
	a, err := s.Announce(model.Job{Name: "publish", Needs: []string{" Release-Login ", "release-login"}}, true)
	if err != nil {
		t.Fatal(err)
	}
	if a.Decision.Verdict != gate.Go || len(a.Job.Needs) != 1 || a.Job.Needs[0] != "release-login" {
		t.Fatalf("got %+v", a)
	}
	b, _ := s.Announce(model.Job{Name: "publish docs", Needs: []string{"release-login"}}, true)
	if b.Decision.Verdict != gate.Wait {
		t.Fatalf("one at a time unless set: %+v", b.Decision)
	}
	snap, _ := s.Snapshot()
	if len(snap.Named) != 1 || snap.Named[0].Capacity != 1 || len(snap.Named[0].Holders) != 1 || snap.Named[0].Waiting != 1 {
		t.Fatalf("resources: %+v", snap.Named)
	}
	if err := s.SetResource("release-login", 2); err != nil {
		t.Fatal(err)
	}
	// Saving other settings, as the dashboard does, keeps the capacity.
	if err := s.SaveSettings(model.DefaultSettings()); err != nil {
		t.Fatal(err)
	}
	if c, _ := s.Ask(b.Job.ID); c.Decision.Verdict != gate.Go {
		t.Fatalf("two may hold it now: %+v", c.Decision)
	}
	if err := s.SetResource("release-login", 0); err != nil {
		t.Fatal(err)
	}
	if err := s.SetResource("release-login", 0); err == nil {
		t.Fatal("removing an unset resource should say so")
	}
	if _, err := s.Announce(model.Job{Name: "x", Needs: []string{"bad name"}}, false); err == nil {
		t.Fatal("a name with a space should be refused")
	}
}
