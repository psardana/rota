package server

import (
	"fmt"
	"net/http"
	"slices"
	"strings"

	"github.com/psardana/rota/internal/model"
	"github.com/psardana/rota/internal/store"
)

// Resource is one named resource as it stands now.
type Resource struct {
	Name     string   `json:"name"`
	Capacity int      `json:"capacity"`
	Set      bool     `json:"set"`     // the person gave it a capacity
	Holders  []string `json:"holders"` // jobs that have it now
	Waiting  int      `json:"waiting"` // jobs that need it and have not started
}

// resourcesOf lists the resources that have a capacity set or that an active job needs.
func resourcesOf(set model.Settings, jobs []model.Job) []Resource {
	byName := map[string]*Resource{}
	get := func(name string) *Resource {
		r, ok := byName[name]
		if !ok {
			_, own := set.Resources[name]
			r = &Resource{Name: name, Capacity: set.Capacity(name), Set: own, Holders: []string{}}
			byName[name] = r
		}
		return r
	}
	for name := range set.Resources {
		get(name)
	}
	for _, j := range jobs {
		if !j.Active() {
			continue
		}
		for _, name := range j.Needs {
			r := get(name)
			frozen := j.State == model.StatePaused && j.Enforce != nil && j.Enforce.Frozen
			if j.State == model.StateRunning || frozen {
				r.Holders = append(r.Holders, j.Name)
			} else {
				r.Waiting++
			}
		}
	}
	var out []Resource
	for _, r := range byName {
		out = append(out, *r)
	}
	slices.SortFunc(out, func(a, b Resource) int { return strings.Compare(a.Name, b.Name) })
	return out
}

// SetResource says how many jobs may hold a named resource at once. Zero
// forgets the setting, which leaves it at one.
func (s *Service) SetResource(name string, capacity int) error {
	name, err := model.ResourceName(name)
	if err != nil {
		return err
	}
	if capacity < 0 || capacity > 1000 {
		return fmt.Errorf("capacity %d: use 1 to 1000", capacity)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	set, err := s.st.Settings()
	if err != nil {
		return err
	}
	if capacity == 0 {
		if _, ok := set.Resources[name]; !ok {
			return store.ErrNotFound
		}
		delete(set.Resources, name)
	} else {
		if set.Resources == nil {
			set.Resources = map[string]int{}
		}
		set.Resources[name] = capacity
	}
	return s.st.SaveSettings(set)
}

func resourceRoutes(mux *http.ServeMux, s *Service) {
	mux.HandleFunc("PUT /api/resources/{name}", func(w http.ResponseWriter, r *http.Request) {
		var body struct{ Capacity int }
		if !decode(w, r, &body) {
			return
		}
		if body.Capacity < 1 {
			fail(w, http.StatusBadRequest, fmt.Errorf("capacity %d: use 1 to 1000", body.Capacity))
			return
		}
		reply(w, map[string]bool{"ok": true}, s.SetResource(r.PathValue("name"), body.Capacity))
	})
	mux.HandleFunc("DELETE /api/resources/{name}", func(w http.ResponseWriter, r *http.Request) {
		reply(w, map[string]bool{"ok": true}, s.SetResource(r.PathValue("name"), 0))
	})
}
