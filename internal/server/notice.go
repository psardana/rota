package server

import (
	"time"

	"github.com/psardana/rota/internal/enforce"
	"github.com/psardana/rota/internal/model"
)

// noticeEvery is how often Rota looks at what the agents' commands use.
const noticeEvery = 10 * time.Second

// watched is one command of an agent that is, or was, heavy.
type watched struct {
	heavySince time.Time
	lightSince time.Time
	job        int64 // set once it counts as a job
}

// watchLocked notices commands that are heavy by what they really use,
// whatever they are called. It only records them: the machine's measured load
// already counts them, and nothing is held or stopped here.
func (s *Service) watchLocked() {
	e := &s.enf
	now := s.now()
	if e.procs == nil || now.Sub(e.watchedAt) < noticeEvery {
		return
	}
	e.watchedAt = now
	jobs, err := s.st.Jobs(true)
	if err != nil {
		return
	}
	var sessions []model.Job
	known := map[int64]model.Job{}
	for _, j := range jobs {
		switch {
		case j.Kind == model.KindSession && j.State == model.StateRunning && enforce.Alive(j.Enforce.AgentPID):
			sessions = append(sessions, j)
		case j.Kind == model.KindNoticed:
			known[j.ID] = j
			if e.watched[j.Enforce.PID] == nil { // from before a restart
				e.watched[j.Enforce.PID] = &watched{heavySince: j.StartedAt, job: j.ID}
			}
		}
	}
	if len(sessions) == 0 && len(e.watched) == 0 {
		return
	}
	ps, err := e.procs()
	if err != nil {
		return
	}
	seen := map[int]bool{}
	for _, sess := range sessions {
		for _, l := range enforce.Loads(ps, sess.Enforce.AgentPID) {
			if seen[l.Root] {
				continue
			}
			seen[l.Root] = true
			w := e.watched[l.Root]
			if w == nil {
				if l.Heavy() {
					e.watched[l.Root] = &watched{heavySince: now}
				}
				continue
			}
			if !l.Heavy() {
				if w.lightSince.IsZero() {
					w.lightSince = now
				}
				if w.job == 0 || now.Sub(w.lightSince) >= enforce.NoticeAfter {
					s.endNoticedLocked(known, w)
					delete(e.watched, l.Root)
				} else {
					s.seeNoticedLocked(known, w, l)
				}
				continue
			}
			w.lightSince = time.Time{}
			if w.job == 0 && now.Sub(w.heavySince) >= enforce.NoticeAfter {
				w.job = s.addNoticedLocked(sess, l, w.heavySince)
			} else {
				s.seeNoticedLocked(known, w, l)
			}
		}
	}
	for pid, w := range e.watched {
		if !seen[pid] {
			s.endNoticedLocked(known, w)
			delete(e.watched, pid)
		}
	}
}

func (s *Service) addNoticedLocked(sess model.Job, l enforce.Load, since time.Time) int64 {
	cmd := l.Name
	if s.enf.cmdline != nil {
		if c := s.enf.cmdline(l.Top); c != "" {
			cmd = c
		}
	}
	if r := []rune(cmd); len(r) > 400 {
		cmd = string(r[:400]) + "…"
	}
	j := model.Job{Name: l.Name, Tool: sess.Tool, Kind: model.KindNoticed, Dir: sess.Dir, Project: sess.Project, Detail: cmd,
		Priority: sess.Priority, CPU: l.CPU, RAMGB: l.RAMGB, State: model.StateRunning, StartedAt: since, LastCheckin: s.now(), Runs: 1,
		Enforce: &model.Enforcement{TaskID: -1, Command: cmd, ParentJob: sess.ID, PID: l.Root}}
	if j.Project != "" {
		j.Name = j.Project + ": " + j.Name
	}
	j, err := s.st.AddJob(j)
	if err != nil {
		return 0
	}
	_ = s.st.SaveJob(j) // when it started and how often it ran
	return j.ID
}

// seeNoticedLocked keeps the most a noticed command has used so far.
func (s *Service) seeNoticedLocked(known map[int64]model.Job, w *watched, l enforce.Load) {
	j, ok := known[w.job]
	if !ok {
		return // not a job yet, or the person took it off the list
	}
	j.LastCheckin = s.now()
	j.CPU, j.RAMGB = max(j.CPU, l.CPU), max(j.RAMGB, l.RAMGB)
	_ = s.st.SaveJob(j)
}

func (s *Service) endNoticedLocked(known map[int64]model.Job, w *watched) {
	if j, ok := known[w.job]; ok && j.State == model.StateRunning {
		_, _ = s.finishLocked(j.ID, "ok", "")
	}
}
