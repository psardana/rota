package server

import (
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/psardana/rota/internal/enforce"
	"github.com/psardana/rota/internal/gate"
	"github.com/psardana/rota/internal/model"
)

// enforcer is the daemon's side of enforcer mode.
type enforcer struct {
	backend enforce.Backend
	dataDir string
	ok      bool   // the backend answered at the last tick
	err     string // why it did not
	group   string // the group it was set up with
	limit   int

	procs     func() ([]enforce.Proc, error)
	terminate func(ps []enforce.Proc, agent int) []string

	pauseSeen map[int64]time.Time // the earliest stop time a session was given
	backstop  map[int64]string    // which deadline the backstop already acted on
	escaped   map[int64]bool      // jobs whose escaping processes were reported

	cmdline   func(pid int) string
	watched   map[int]*watched // by the process id of an agent's direct child
	watchedAt time.Time
}

// SetEnforcer turns enforcer mode on with a backend. Rota keeps the logs of
// enforced runs in dataDir/logs.
func (s *Service) SetEnforcer(b enforce.Backend, dataDir string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.enf = enforcer{backend: b, dataDir: dataDir, procs: enforce.ReadProcs, terminate: enforce.Terminate,
		pauseSeen: map[int64]time.Time{}, backstop: map[int64]string{}, escaped: map[int64]bool{},
		cmdline: enforce.CommandLine, watched: map[int]*watched{}}
}

// EnforceStatus says whether enforcer mode can run.
type EnforceStatus struct {
	Backend  string          `json:"backend"`
	Version  string          `json:"version,omitempty"`
	OK       bool            `json:"ok"`
	Error    string          `json:"error,omitempty"`
	Group    string          `json:"group"`
	Parallel int             `json:"parallel"`
	Logs     string          `json:"logs,omitempty"`
	Hooks    map[string]bool `json:"hooks"`    // tool → its hooks are installed for this user
	Sessions int             `json:"sessions"` // live sessions reporting through hooks
}

// EnforceStatus reports the backend's state as of the last tick.
func (s *Service) EnforceStatus() EnforceStatus {
	s.mu.Lock()
	defer s.mu.Unlock()
	set, _ := s.st.Settings()
	jobs, _ := s.st.Jobs(true)
	return s.enforceStatusLocked(set, jobs)
}

func (s *Service) enforceStatusLocked(set model.Settings, jobs []model.Job) EnforceStatus {
	st := EnforceStatus{Group: set.Enforce.Group, Parallel: set.Enforce.Parallel, Hooks: map[string]bool{"claude": claudeHooksInstalled()}}
	for _, j := range jobs {
		if j.Kind == model.KindSession && j.State == model.StateRunning {
			st.Sessions++
		}
	}
	if s.enf.backend == nil {
		st.Error = "enforcer mode is off in this daemon"
		return st
	}
	st.Backend, st.OK, st.Error = s.enf.backend.Name(), s.enf.ok, s.enf.err
	if !st.OK && st.Error == "" {
		st.Error = "Rota is still checking pueue; ask again in a few seconds"
	}
	if v, ok := s.enf.backend.(interface{ Version() string }); ok && st.OK {
		st.Version = v.Version()
	}
	st.Logs = filepath.Join(s.enf.dataDir, "logs")
	return st
}

// claudeHooksInstalled looks for Rota's hook in the user's Claude Code settings.
func claudeHooksInstalled() bool {
	home, err := os.UserHomeDir()
	if err != nil {
		return false
	}
	b, err := os.ReadFile(filepath.Join(home, ".claude", "settings.json"))
	return err == nil && strings.Contains(string(b), "claude-code.sh")
}

func checkEnforceSettings(e *model.EnforceSettings) error {
	e.Group = strings.TrimSpace(e.Group)
	if e.Group == "" {
		*e = model.DefaultEnforceSettings()
		return nil
	}
	for _, r := range e.Group {
		if !(r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' || r == '-' || r == '_') || len(e.Group) > 40 {
			return errors.New("the pueue group name takes letters, digits, - and _")
		}
	}
	if e.Parallel < 0 || e.Parallel > 64 || e.GraceMin < 0 || e.GraceMin > 120 {
		return errors.New("enforcer numbers: at most 64 at a time, and a grace of 0 to 120 minutes")
	}
	if e.StopCPU <= 0 || e.StopRAMGB <= 0 {
		return errors.New("the backstop needs a CPU percent and a memory size above zero")
	}
	for _, p := range e.HeavyPatterns {
		if _, err := regexp.Compile(p); err != nil {
			return fmt.Errorf("heavy command pattern %q: %v", p, err)
		}
	}
	return nil
}

// checkEnforced cleans what a client sent about enforcement.
func checkEnforced(j *model.Job) error {
	e := j.Enforce
	if e == nil {
		return nil
	}
	if j.Kind == model.KindSession {
		return errors.New("sessions are registered by their hooks, not announced")
	}
	if strings.TrimSpace(e.Command) == "" {
		return errors.New("an enforced job needs its command")
	}
	if len(e.Command) > 16000 {
		return errors.New("the command is too long")
	}
	*e = model.Enforcement{Backend: "pueue", TaskID: -1, Command: e.Command, Escapes: e.Escapes, ParentJob: e.ParentJob}
	if e.Escapes == "" {
		e.Escapes = enforce.MayEscape(e.Command)
	}
	if j.Detail == "" {
		j.Detail = e.Command
	}
	j.Kind = "shell"
	return nil
}

// AttachTask records the backend task that holds an enforced job's command.
func (s *Service) AttachTask(id, task int64) (model.Job, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	j, err := s.st.Job(id)
	if err != nil {
		return j, err
	}
	if j.Enforce == nil || j.Enforce.TaskID >= 0 || task < 0 {
		return j, fmt.Errorf("%w: job %d is not an enforced job waiting for its task", errBadState, id)
	}
	j.Enforce.TaskID = task
	if err := s.st.SaveJob(j); err != nil {
		return j, err
	}
	s.enforceActLocked() // it may start right away
	return s.st.Job(id)
}

// LogRun is one kept run of an enforced job.
type LogRun struct {
	Run  int  `json:"run"`
	Live bool `json:"live,omitempty"` // still running: read from the backend
}

// Log returns an enforced job's output for one run (0 = the latest): the
// backend's live log while it runs, the kept copy once it ended.
func (s *Service) Log(id int64, run int) ([]byte, model.Job, []LogRun, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	j, err := s.st.Job(id)
	if err != nil {
		return nil, j, nil, err
	}
	if j.Enforce == nil {
		return nil, j, nil, fmt.Errorf("%w: job %d is not enforced, so Rota has no log for it", errBadState, id)
	}
	var runs []LogRun
	live := j.Active() && j.Enforce.Queued() && s.enf.backend != nil && j.State != model.StateWaiting
	if live {
		runs = append(runs, LogRun{Run: max(j.Runs, 1), Live: true})
	}
	for n := max(j.Runs, 1); n >= 1; n-- {
		if live && n == max(j.Runs, 1) {
			continue
		}
		if _, err := os.Stat(s.keptLog(j.ID, n)); err == nil {
			runs = append(runs, LogRun{Run: n})
		}
	}
	if run == 0 && len(runs) > 0 {
		run = runs[0].Run
	}
	if live && run == max(j.Runs, 1) {
		if b, err := s.enf.backend.Log(j.Enforce.TaskID); err == nil {
			return b, j, runs, nil
		}
	}
	b, err := os.ReadFile(s.keptLog(j.ID, run))
	if err != nil {
		return []byte{}, j, runs, nil
	}
	return b, j, runs, nil
}

func (s *Service) keptLog(id int64, run int) string {
	return filepath.Join(s.enf.dataDir, "logs", fmt.Sprintf("%d-%d.log", id, run))
}

func (s *Service) enforceCancelLocked(j *model.Job) {
	if s.enf.backend == nil || !j.Enforce.Queued() {
		return
	}
	if err := s.enf.backend.Kill(j.Enforce.TaskID, "SIGTERM"); err != nil {
		s.event("warn", "enforce", j.ID, fmt.Sprintf("Could not stop %s's task: %v", j.Name, err), false)
	}
	j.Enforce.Frozen = false
	s.keepLog(j)
}

// keepLog copies the run's output into Rota's own folder.
func (s *Service) keepLog(j *model.Job) {
	if s.enf.backend == nil || !j.Enforce.Queued() {
		return
	}
	b, err := s.enf.backend.Log(j.Enforce.TaskID)
	if err != nil {
		return
	}
	dir := filepath.Join(s.enf.dataDir, "logs")
	if os.MkdirAll(dir, 0o700) != nil {
		return
	}
	_ = os.Remove(enforce.PIDFile(s.enf.dataDir, j.ID)) // the run is over
	p := s.keptLog(j.ID, max(j.Runs, 1))
	if os.WriteFile(p, b, 0o600) == nil {
		j.Enforce.Log = p
	}
}

// enforceSyncLocked reads the backend and records what its tasks did.
func (s *Service) enforceSyncLocked() {
	e := &s.enf
	if e.backend == nil {
		return
	}
	set, err := s.st.Settings()
	if err != nil {
		return
	}
	tasks, err := e.backend.Tasks()
	if err != nil {
		if e.ok || e.err == "" {
			s.event("info", "enforce", 0, "Enforcer mode is unavailable: "+err.Error(), false)
		}
		e.ok, e.err = false, err.Error()
		return
	}
	if !e.ok {
		e.err = ""
	}
	e.ok = true
	if e.group != set.Enforce.Group || e.limit != set.Enforce.Parallel {
		if err := e.backend.EnsureGroup(set.Enforce.Group, set.Enforce.Parallel); err != nil {
			e.ok, e.err = false, err.Error()
			return
		}
		e.group, e.limit = set.Enforce.Group, set.Enforce.Parallel
	}
	jobs, err := s.st.Jobs(true)
	if err != nil {
		return
	}
	now := s.now()
	for _, j := range jobs {
		if !j.Enforce.Queued() {
			continue
		}
		t, ok := tasks[j.Enforce.TaskID]
		switch {
		case !ok:
			if j.Kind != model.KindSession && (j.State == model.StateRunning || j.Enforce.Frozen) {
				j.State, j.Enforce.Frozen = model.StateRunning, false // only a running job can finish
				_ = s.st.SaveJob(j)
				_, _ = s.finishLocked(j.ID, "failed", "its task is gone from "+e.backend.Name())
			}
		case t.Status == enforce.TaskDone:
			if j.State != model.StateRunning && !j.Enforce.Frozen {
				continue // a resumed session's task
			}
			j.State = model.StateRunning // a frozen command that was killed has ended too
			s.keepLog(&j)
			code := t.Exit
			j.Enforce.Exit, j.Enforce.Frozen = &code, false
			_ = s.st.SaveJob(j)
			if j.Kind == model.KindSession {
				continue // the session reports for itself through its hooks
			}
			if t.OK {
				_, _ = s.finishLocked(j.ID, "ok", "")
			} else {
				_, _ = s.finishLocked(j.ID, "failed", fmt.Sprintf("exit %d (%s); log: rota logs %d", code, strings.ToLower(t.Result), j.ID))
			}
		case j.State == model.StateRunning && j.Kind != model.KindSession && t.Status == enforce.TaskStashed:
			// Rota stopped between giving the go and starting the task.
			if err := e.backend.Start(j.Enforce.TaskID); err != nil {
				_, _ = s.finishLocked(j.ID, "failed", "could not start its task")
			}
		case j.State == model.StateRunning && j.Kind != model.KindSession && j.Enforce.Frozen:
			// The same, between giving the go and resuming it.
			if t.Status != enforce.TaskPaused || e.backend.Resume(j.Enforce.TaskID) == nil {
				j.Enforce.Frozen, j.LastCheckin = false, now
				_ = s.st.SaveJob(j)
			}
		case j.State == model.StateRunning && j.Kind != model.KindSession:
			// The backend vouches for it, so it never counts as lost.
			j.LastCheckin = now
			_ = s.st.SaveJob(j)
		}
	}
}

// enforceActLocked starts, pauses and resumes enforced jobs to match the
// plan, and runs the backstop for sessions.
func (s *Service) enforceActLocked() {
	e := &s.enf
	if e.backend == nil {
		return
	}
	r, jobs, err := s.plan()
	if err != nil {
		return
	}
	set, _ := s.st.Settings()
	now := s.now()
	for _, j := range jobs {
		d := r.Decisions[j.ID]
		if j.Kind == model.KindSession {
			s.sessionActLocked(j, d, set, now)
			continue
		}
		if !e.ok || !j.Enforce.Queued() {
			continue
		}
		id := j.Enforce.TaskID
		switch {
		case j.State == model.StateWaiting && d.Verdict == gate.Go:
			a, err := s.askLocked(j.ID)
			if err != nil || a.Decision.Verdict != gate.Go {
				continue
			}
			if err := e.backend.Start(id); err != nil {
				s.event("warn", "enforce", j.ID, fmt.Sprintf("Could not start %s: %v", j.Name, err), true)
				_, _ = s.finishLocked(j.ID, "failed", "could not start its task")
				continue
			}
			s.event("info", "enforce", j.ID, fmt.Sprintf("Started %s (task %d).", j.Name, id), false)
		case j.State == model.StatePaused && j.Enforce.Frozen && d.Verdict == gate.Go:
			a, err := s.askLocked(j.ID)
			if err != nil || a.Decision.Verdict != gate.Go {
				continue
			}
			if err := e.backend.Resume(id); err != nil {
				s.event("warn", "enforce", j.ID, fmt.Sprintf("Could not resume %s: %v", j.Name, err), true)
				continue
			}
			j, _ = s.st.Job(j.ID)
			j.Enforce.Frozen = false
			_ = s.st.SaveJob(j)
			s.event("info", "enforce", j.ID, fmt.Sprintf("Resumed %s.", j.Name), false)
		case j.State == model.StateRunning && (d.Verdict == gate.Pause || d.Verdict == gate.WrapUp && !d.Until.After(now)):
			if err := e.backend.Pause(id); err != nil {
				s.event("warn", "enforce", j.ID, fmt.Sprintf("Could not pause %s: %v", j.Name, err), true)
				continue
			}
			j.State, j.PausedAt, j.LastResult = model.StatePaused, now, "paused"
			j.Enforce.Frozen = true
			_ = s.st.SaveJob(j)
			delete(s.toldAdvice, j.ID)
			s.event("info", "enforce", j.ID, fmt.Sprintf("Paused %s: %s. It keeps its memory and resumes when there is room.", j.Name, d.Reason), true)
		case j.State == model.StateRunning:
			s.checkEscapesLocked(&j)
		}
	}
}

// checkEscapesLocked warns once when a running command has processes that
// left its process group, which pause and kill would miss.
func (s *Service) checkEscapesLocked(j *model.Job) {
	e := &s.enf
	if e.escaped[j.ID] || e.procs == nil {
		return
	}
	pid := enforce.ReadPID(e.dataDir, j.ID)
	if pid == 0 {
		return
	}
	ps, err := e.procs()
	if err != nil {
		return
	}
	esc := enforce.Escaped(ps, pid)
	if len(esc) == 0 {
		return
	}
	e.escaped[j.ID] = true
	var names []string
	for _, p := range esc {
		names = append(names, fmt.Sprintf("%s (%d)", filepath.Base(p.Comm), p.PID))
	}
	j.Enforce.Escapes = "processes left its group: " + strings.Join(names, ", ")
	_ = s.st.SaveJob(*j)
	s.event("warn", "enforce", j.ID, fmt.Sprintf("%s is not fully enforceable: %s left its process group, so pausing or stopping it would miss them.", j.Name, strings.Join(names, ", ")), true)
}

// ---- agent sessions ----

// forAgent rewords a reason written for the person so an agent reads it right.
func forAgent(reason string) string {
	return strings.ReplaceAll(reason, "your time", "the person's blocked time")
}

// adviceText is what a session is told about wrapping up.
func adviceText(d gate.Decision, j model.Job, set model.Settings) string {
	d.Reason = forAgent(d.Reason)
	switch d.Verdict {
	case gate.WrapUp:
		by := d.Until.Add(-time.Duration(set.Enforce.GraceMin) * time.Minute)
		if by.Before(time.Now()) {
			by = d.Until
		}
		s := fmt.Sprintf("Rota (the scheduler that shares this machine): %s. Reach a safe stopping point by %s: finish or save the current step, start no new heavy commands, then end your turn.", d.Reason, clock(by))
		if j.Enforce != nil && j.Enforce.ResumeAuto && j.Enforce.Resume != "" {
			s += " Rota will resume this session when the machine is free again."
		}
		return s
	case gate.Pause:
		return fmt.Sprintf("Rota (the scheduler that shares this machine): %s. Stop now: save your work, start no heavy commands, and end your turn.", d.Reason)
	}
	return ""
}

// findSession returns the newest job for a tool's session.
func (s *Service) findSession(tool, session string) (model.Job, bool) {
	jobs, err := s.st.Jobs(false)
	if err != nil {
		return model.Job{}, false
	}
	for i := len(jobs) - 1; i >= 0; i-- {
		j := jobs[i]
		if j.Kind == model.KindSession && j.Tool == tool && j.Enforce != nil && j.Enforce.Session == session {
			return j, true
		}
	}
	return model.Job{}, false
}

// SessionEvent takes one hook call from a live agent session and says what
// the agent should do. Sessions are never frozen: Rota only advises them,
// routes their heavy commands through its queue, and as a backstop stops
// heavy child processes that outlive a wrap-up deadline.
func (s *Service) SessionEvent(ev enforce.SessionEvent) (enforce.SessionReply, error) {
	ev.Tool = strings.ToLower(strings.TrimSpace(ev.Tool))
	if ev.Tool == "" || ev.Session == "" || len(ev.Session) > 200 {
		return enforce.SessionReply{}, errors.New("a session event needs a tool and a session id")
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	set, err := s.st.Settings()
	if err != nil {
		return enforce.SessionReply{}, err
	}
	now := s.now()
	j, found := s.findSession(ev.Tool, ev.Session)
	if !found {
		if ev.Event == enforce.EventEnd || ev.Event == enforce.EventStop && ev.Dir == "" {
			return enforce.SessionReply{}, nil
		}
		j = model.Job{Name: fmt.Sprintf("%s session", ev.Tool), Tool: ev.Tool, Kind: model.KindSession, Dir: ev.Dir,
			// A session's own share is small: its heavy work is routed as jobs of
			// their own, and what the agent itself uses is measured anyway.
			CPU: 0.5, RAMGB: 0.5, EstMin: 120, Priority: model.Normal,
			Enforce: &model.Enforcement{TaskID: -1, Session: ev.Session, ResumeAuto: set.Enforce.ResumeAuto,
				Resume: enforce.ResumeCommand(ev.Tool, ev.Session, "Rota: the machine is free again. Continue where you left off.")}}
		j.Project = projectName("", ev.Dir)
		if j.Project != "" {
			j.Name = j.Project + ": " + j.Name
		}
		j.State, j.StartedAt, j.LastCheckin, j.Runs = model.StateRunning, now, now, 1
		if j, err = s.st.AddJob(j); err != nil {
			return enforce.SessionReply{}, err
		}
	}
	if ev.AgentPID > 0 {
		j.Enforce.AgentPID = ev.AgentPID
	}
	if ev.Path != "" {
		j.Enforce.Path = ev.Path
	}
	if !j.Active() || j.State != model.StateRunning {
		if ev.Event == enforce.EventEnd {
			return enforce.SessionReply{JobID: j.ID}, nil
		}
		// It is working again (resumed, or back after going quiet).
		j.State, j.StartedAt, j.PausedAt = model.StateRunning, now, time.Time{}
		j.Enforce.ResumePending, j.Enforce.Told = false, ""
		j.Runs++
		s.event("info", "session", j.ID, j.Name+" is working again.", false)
	}
	j.LastCheckin = now
	if err := s.st.SaveJob(j); err != nil {
		return enforce.SessionReply{}, err
	}
	r, _, err := s.plan()
	if err != nil {
		return enforce.SessionReply{}, err
	}
	d := r.Decisions[j.ID]
	reply := enforce.SessionReply{JobID: j.ID, Action: enforce.ActPass}
	advice := adviceText(d, j, set)
	tell := func() {
		if advice != "" && j.Enforce.Told != d.Verdict+"@"+clock(d.Until) {
			reply.Context = advice
			j.Enforce.Told = d.Verdict + "@" + clock(d.Until)
			_ = s.st.SaveJob(j)
		}
	}

	switch ev.Event {
	case enforce.EventStart, enforce.EventPost:
		tell()
	case enforce.EventPre:
		cmd := strings.TrimSpace(ev.Command)
		if cmd == "" || enforce.AlreadyRouted(cmd) {
			break
		}
		rule, heavy := enforce.NewClassifier(set.Enforce.HeavyPatterns).Match(cmd)
		if !heavy {
			tell()
			break
		}
		stopNow := d.Verdict == gate.Pause || d.Verdict == gate.WrapUp && !d.Until.After(now.Add(time.Duration(rule.EstMin)*time.Minute))
		if stopNow {
			reply.Action = enforce.ActDeny
			reply.Reason = "Rota (the scheduler that shares this machine) says not now: " + forAgent(d.Reason) + ". This heavy command would not finish in time. Save your work, start no heavy commands, and end your turn."
			break
		}
		if !s.enf.ok || set.Enforce.CatchOff {
			tell() // no backend, or the person wants commands left alone: Rota only advises
			break
		}
		short := strings.TrimSpace(strings.SplitN(cmd, "\n", 2)[0]) // a heredoc's first line is enough
		if len(short) > 60 {
			short = short[:57] + "…"
		}
		name := rule.Name + ": " + short
		if j.Project != "" {
			name = j.Project + ": " + name
		}
		reply.Action = enforce.ActRoute
		reply.Route = &enforce.Route{Name: name, EstMin: rule.EstMin, CPU: rule.CPU, RAMGB: rule.RAMGB, Parent: j.ID, Tool: ev.Tool}
		reply.Context = "Rota sent this heavy command through its queue. If it says the command is queued, it will run on its own later: check with `rota logs ID` instead of running it again."
		if advice != "" {
			reply.Context += " " + advice
		}
	case enforce.EventStop:
		if d.Verdict != gate.WrapUp && d.Verdict != gate.Pause {
			break
		}
		a, err := s.finishLocked(j.ID, "paused", "")
		if err != nil {
			return reply, err
		}
		j = a.Job
		j.Enforce.ResumePending = j.Enforce.ResumeAuto && j.Enforce.Resume != ""
		j.Enforce.Told = ""
		_ = s.st.SaveJob(j)
		delete(s.enf.pauseSeen, j.ID)
		if j.Enforce.ResumePending {
			s.event("info", "session", j.ID, fmt.Sprintf("%s wrapped up for %s. Rota will resume it when there is room.", j.Name, d.Reason), false)
		} else {
			s.event("info", "session", j.ID, fmt.Sprintf("%s wrapped up for %s.", j.Name, d.Reason), false)
		}
	case enforce.EventEnd:
		if j.State == model.StateRunning {
			_, _ = s.finishLocked(j.ID, "ok", "")
		}
	}
	return reply, nil
}

// sessionActLocked runs the backstop for a session past its wrap-up time,
// and resumes a session that wrapped up once the machine is free.
func (s *Service) sessionActLocked(j model.Job, d gate.Decision, set model.Settings, now time.Time) {
	e := &s.enf
	if j.Enforce == nil {
		return
	}
	switch {
	case j.State == model.StateRunning && (d.Verdict == gate.WrapUp || d.Verdict == gate.Pause):
		grace := time.Duration(set.Enforce.GraceMin) * time.Minute
		// The deadline is the earliest stop time it was given: a wrap-up
		// time that has since become a pause keeps its own.
		deadline := d.Until
		if d.Verdict == gate.Pause {
			deadline = now
		}
		if seen, ok := e.pauseSeen[j.ID]; ok && seen.Before(deadline) {
			deadline = seen
		}
		e.pauseSeen[j.ID] = deadline
		deadline = deadline.Add(grace)
		if now.Before(deadline) || e.procs == nil {
			return
		}
		key := d.Verdict + "@" + deadline.Format(time.RFC3339)
		var stopped []string
		if enforce.Alive(j.Enforce.AgentPID) {
			if ps, err := e.procs(); err == nil {
				heavy := enforce.Heavy(ps, j.Enforce.AgentPID, set.Enforce.StopCPU, set.Enforce.StopRAMGB, nil)
				stopped = e.terminate(heavy, j.Enforce.AgentPID)
			}
		}
		if len(stopped) > 0 {
			j.Enforce.Stopped += len(stopped)
			_ = s.st.SaveJob(j)
		}
		if e.backstop[j.ID] == key && len(stopped) == 0 {
			return
		}
		first := e.backstop[j.ID] != key
		e.backstop[j.ID] = key
		switch {
		case len(stopped) > 0:
			s.event("warn", model.EventNeedsYou, j.ID, fmt.Sprintf("%s is past its wrap-up time (%s). Rota stopped its heavy processes: %s. The agent itself keeps running.", j.Name, clock(deadline), strings.Join(stopped, ", ")), true)
		case first:
			s.event("warn", "backstop", j.ID, fmt.Sprintf("%s is past its wrap-up time (%s) and has not ended its turn. It has no heavy processes to stop; the agent itself is left running.", j.Name, clock(deadline)), true)
		}
	case j.State == model.StateRunning:
		delete(e.pauseSeen, j.ID)
		delete(e.backstop, j.ID)
	case j.State == model.StatePaused && j.Enforce.ResumePending && d.Verdict == gate.Go:
		j.Enforce.ResumePending = false
		if !e.ok {
			_ = s.st.SaveJob(j)
			s.event("info", model.EventNeedsYou, j.ID, fmt.Sprintf("%s can continue now. Resume it in %s with: %s", j.Name, j.Dir, j.Enforce.Resume), true)
			return
		}
		env := []string{}
		if j.Enforce.Path != "" {
			env = append(env, "PATH="+j.Enforce.Path)
		}
		id, err := e.backend.Add(enforce.Spec{Command: j.Enforce.Resume, Dir: j.Dir, Label: fmt.Sprintf("rota-%d-resume", j.ID), Group: set.Enforce.Group, Env: env})
		if err == nil {
			err = e.backend.Start(id)
		}
		if err != nil {
			_ = s.st.SaveJob(j)
			s.event("warn", model.EventNeedsYou, j.ID, fmt.Sprintf("Could not resume %s (%v). Resume it in %s with: %s", j.Name, err, j.Dir, j.Enforce.Resume), true)
			return
		}
		j.Enforce.TaskID = id
		_ = s.st.SaveJob(j)
		if _, err := s.askLocked(j.ID); err != nil {
			return
		}
		s.event("info", "session", j.ID, fmt.Sprintf("Resumed %s with %s (task %d).", j.Name, j.Enforce.Resume, id), true)
	}
}

// ---- HTTP ----

func enforceRoutes(mux *http.ServeMux, s *Service) {
	mux.HandleFunc("GET /api/enforce", func(w http.ResponseWriter, r *http.Request) {
		reply(w, s.EnforceStatus(), nil)
	})
	mux.HandleFunc("POST /api/jobs/{id}/task", func(w http.ResponseWriter, r *http.Request) {
		id, ok := pathID(w, r)
		if !ok {
			return
		}
		var body struct {
			TaskID int64 `json:"taskId"`
		}
		if !decode(w, r, &body) {
			return
		}
		j, err := s.AttachTask(id, body.TaskID)
		reply(w, j, err)
	})
	mux.HandleFunc("GET /api/jobs/{id}/log", func(w http.ResponseWriter, r *http.Request) {
		id, ok := pathID(w, r)
		if !ok {
			return
		}
		run, _ := strconv.Atoi(r.URL.Query().Get("run"))
		b, j, runs, err := s.Log(id, run)
		if runs == nil {
			runs = []LogRun{}
		}
		reply(w, map[string]any{"job": j, "log": string(b), "runs": runs}, err)
	})
	mux.HandleFunc("POST /api/hooks/session", func(w http.ResponseWriter, r *http.Request) {
		var ev enforce.SessionEvent
		if !decode(w, r, &ev) {
			return
		}
		a, err := s.SessionEvent(ev)
		reply(w, a, err)
	})
}
