package server

import (
	"errors"
	"fmt"
	"path/filepath"
	"strings"
	"time"

	"github.com/psardana/rota/internal/enforce"
	"github.com/psardana/rota/internal/gate"
	"github.com/psardana/rota/internal/model"
)

// Caller is the process behind a request, as the command line reports it.
type Caller struct {
	PID      int `json:"pid"`      // the process that does the work, named with --pid
	PGID     int `json:"pgid"`     // the process group that does the work, named with --pgid
	AgentPID int `json:"agentPid"` // the agent the command line found itself under
}

// hold ties a job to the process behind it. A process named with --pid, or a
// group named with --pgid, stays until another is named. An agent is replaced by whoever speaks for the job
// next, so work that was handed on is not judged by an agent that has left.
func hold(j *model.Job, by Caller) error {
	if j.Enforce != nil || j.Kind == model.KindSession {
		return nil // the backend or the hooks say when these end
	}
	if by.PID > 0 && by.PGID > 0 {
		return fmt.Errorf("give --pid or --pgid, not both")
	}
	if by.PGID > 0 {
		h, err := holdGroup(by.PGID)
		if err != nil {
			return err
		}
		j.Holder = h
		return nil
	}
	if by.PID > 0 {
		start, err := enforce.Identity(by.PID)
		if err != nil {
			return fmt.Errorf("--pid %d: %v", by.PID, err)
		}
		j.Holder = &model.Holder{PID: by.PID, Start: start, Work: true}
		return nil
	}
	if j.Holder != nil && j.Holder.Work {
		return nil
	}
	j.Holder = nil
	if by.AgentPID > 0 {
		if start, err := enforce.Identity(by.AgentPID); err == nil {
			j.Holder = &model.Holder{PID: by.AgentPID, Start: start}
		}
	}
	return nil
}

// holdGroup ties a job to every process in a group, so a child left running
// in the background keeps the slot after the process that started it is gone.
func holdGroup(pgid int) (*model.Holder, error) {
	members, err := enforce.GroupMembers(pgid)
	if err != nil {
		return nil, fmt.Errorf("--pgid %d: %v", pgid, err)
	}
	if len(members) == 0 {
		return nil, fmt.Errorf("--pgid %d: no process in that group is running", pgid)
	}
	h := &model.Holder{PGID: pgid, Boot: enforce.Boot(), Work: true}
	if start, err := enforce.Identity(pgid); err == nil {
		h.Start = start
	} else if !errors.Is(err, enforce.ErrGone) {
		return nil, fmt.Errorf("--pgid %d: %v", pgid, err)
	}
	return h, nil
}

// gone reports whether the process or group behind a job has ended.
func gone(h *model.Holder) bool {
	if h.PGID > 0 {
		return enforce.GroupGone(h.PGID, h.Start, h.Boot)
	}
	return enforce.Gone(h.PID, h.Start)
}

func (s *Service) holdLocked(id int64, by Caller) error {
	j, err := s.st.Job(id)
	if err != nil || !j.Active() {
		return err
	}
	if err := hold(&j, by); err != nil {
		return err
	}
	return s.st.SaveJob(j)
}

// loseLocked takes a job that ended without a word off the machine.
func (s *Service) loseLocked(j model.Job) model.Job {
	j.LastResult, j.State, j.Holder = "lost", model.StateLost, nil
	if j.Repeats() {
		j.State = model.StateWaiting
		j.LastDoneAt = s.now()
	}
	_ = s.st.SaveJob(j)
	return j
}

// releaseDeadLocked frees what jobs hold once the process behind them has
// died: at once when the job named the process that does the work, and after
// two missed check-ins when Rota only knows the agent, because work the agent
// left running may still be checking in.
func (s *Service) releaseDeadLocked() {
	jobs, err := s.st.Jobs(true)
	if err != nil {
		return
	}
	set, err := s.st.Settings()
	if err != nil {
		return
	}
	now := s.now()
	for _, j := range jobs {
		h := j.Holder
		if h == nil || !gone(h) {
			continue
		}
		switch {
		case j.State == model.StateRunning:
			if !h.Work && now.Sub(j.LastCheckin) < 2*time.Duration(set.CheckinMin)*time.Minute {
				continue
			}
			s.loseLocked(j)
			what := "Its share of the machine was released."
			if len(j.Needs) > 0 {
				what = "Its share of the machine was released, and so was " + strings.Join(j.Needs, ", ") + "."
			}
			s.event("warn", "lost", j.ID, fmt.Sprintf("%s ended without saying so (%s is gone). %s", j.Name, h.What(), what), true)
		case h.Work && j.State == model.StateWaiting && !j.Planned && !j.Repeats():
			s.loseLocked(j)
			s.event("info", "lost", j.ID, fmt.Sprintf("%s ended while it waited (%s is gone), so it left the queue.", j.Name, h.What()), false)
		case h.Work:
			j.Holder = nil // a booking stays for whoever comes for it
			_ = s.st.SaveJob(j)
		}
	}
}

// quietLocked notices jobs that could have started for a while but whose
// agent never came for the go. They keep their entry, but hold nobody back
// until they ask again.
func (s *Service) quietLocked(r gate.Result, jobs []model.Job, after time.Duration) {
	for _, j := range jobs {
		waits := j.State == model.StateWaiting || j.State == model.StatePaused
		if !waits || j.Kind == model.KindSession || j.Enforce.Queued() || s.quiet[j.ID] {
			continue // Rota starts sessions and queued commands itself
		}
		since, ok := s.goSince[j.ID]
		switch {
		case r.Decisions[j.ID].Verdict != gate.Go:
			delete(s.goSince, j.ID)
		case !ok:
			s.goSince[j.ID] = r.Now
		case r.Now.Sub(since) >= after:
			delete(s.goSince, j.ID)
			s.quiet[j.ID] = true
			s.event("info", "quiet", j.ID, fmt.Sprintf("%s has been free to start for %s but has not asked. Other jobs go first until it does.", j.Name, human(r.Now.Sub(since))), false)
		}
	}
}

// warnGroupEscapesLocked warns once about each job held by a process group
// that started processes which left the group (setsid, a daemon). Rota does
// not follow them, so they could go on using the machine after the job ends.
func (s *Service) warnGroupEscapesLocked(jobs []model.Job) {
	e := &s.enf
	if e.procs == nil {
		return
	}
	var ps []enforce.Proc
	for _, j := range jobs {
		h := j.Holder
		if j.State != model.StateRunning || h == nil || h.PGID == 0 || s.strays[j.ID] {
			continue
		}
		if ps == nil {
			var err error
			if ps, err = e.procs(); err != nil {
				return
			}
		}
		esc := enforce.GroupEscaped(ps, h.PGID)
		if len(esc) == 0 {
			continue
		}
		s.strays[j.ID] = true
		var names []string
		for _, p := range esc {
			names = append(names, fmt.Sprintf("%s (%d)", filepath.Base(p.Comm), p.PID))
		}
		s.event("warn", "escape", j.ID, fmt.Sprintf("%s started %s outside its process group. Rota does not follow them: the job's share is freed when its group is empty, even if they still run.", j.Name, strings.Join(names, ", ")), true)
	}
}
