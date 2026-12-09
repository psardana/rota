// Package server is the daemon: it keeps the store, samples the machine,
// answers agents and serves the dashboard.
package server

import (
	"errors"
	"fmt"
	"log"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/psardana/rota/internal/gate"
	"github.com/psardana/rota/internal/model"
	"github.com/psardana/rota/internal/notify"
	"github.com/psardana/rota/internal/platform"
	"github.com/psardana/rota/internal/store"
	"github.com/psardana/rota/internal/sysinfo"
)

// Service holds the daemon's state. Every method is safe to call concurrently.
type Service struct {
	st *store.Store

	mu      sync.Mutex
	machine model.Machine
	static  model.Machine
	notify  func(title, text string)
	now     func() time.Time

	// What was already announced, so the feed says it once.
	warnedRisk   map[int64]string
	toldAdvice   map[int64]string
	blockStarted map[string]bool
	prunedAt     time.Time

	// Jobs that may start but whose agent does not come for their go.
	goSince map[int64]time.Time
	quiet   map[int64]bool
	strays  map[int64]bool // jobs whose processes outside their group were reported

	enf enforcer // enforcer mode; off until SetEnforcer is called
}

// New makes a service over a store.
func New(st *store.Store) *Service {
	s := &Service{st: st, notify: notify.Send, now: time.Now,
		warnedRisk: map[int64]string{}, toldAdvice: map[int64]string{}, blockStarted: map[string]bool{},
		goSince: map[int64]time.Time{}, quiet: map[int64]bool{}, strays: map[int64]bool{}}
	st.Now = func() time.Time { return s.now() }
	s.static = sysinfo.Static()
	s.machine = s.static
	return s
}

// Answer is what an agent gets back.
type Answer struct {
	Job      model.Job     `json:"job"`
	Decision gate.Decision `json:"decision"`
	Note     string        `json:"note,omitempty"` // for bookings: where the slot landed
}

var errBadState = errors.New("bad state")

func (s *Service) plan() (gate.Result, []model.Job, error) {
	jobs, err := s.st.Jobs(true)
	if err != nil {
		return gate.Result{}, nil, err
	}
	blocks, err := s.st.Blocks()
	if err != nil {
		return gate.Result{}, nil, err
	}
	set, err := s.st.Settings()
	if err != nil {
		return gate.Result{}, nil, err
	}
	usage, err := s.st.Usage()
	if err != nil {
		return gate.Result{}, nil, err
	}
	return gate.Plan(gate.State{Now: s.now(), Jobs: jobs, Blocks: blocks, Machine: s.machine, Settings: set, Usage: usage, Quiet: s.quiet}), jobs, nil
}

func (s *Service) event(level, kind string, jobID int64, text string, push bool) {
	if _, err := s.st.AddEvent(model.Event{Level: level, Kind: kind, JobID: jobID, Text: text}); err != nil {
		log.Printf("feed: %v", err)
	}
	if push {
		if set, err := s.st.Settings(); err == nil && set.Notify && s.notify != nil {
			go s.notify("Rota", text)
		}
	}
}

// Announce stores a new job. With ask set it also asks for a go at once.
func (s *Service) Announce(j model.Job, ask bool) (Answer, error) {
	return s.AnnounceAs(j, ask, Caller{})
}

// AnnounceAs is Announce for a known process.
func (s *Service) AnnounceAs(j model.Job, ask bool, by Caller) (Answer, error) {
	if err := validate(&j); err != nil {
		return Answer{}, err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	j.Holder = nil
	if j.Planned && !ask {
		// A booking outlives whoever makes it.
		if by.PID > 0 || by.PGID > 0 {
			return Answer{}, errors.New("a booking is not tied to a process yet; give --pid or --pgid when the job asks to start")
		}
	} else if err := hold(&j, by); err != nil {
		return Answer{}, err
	}
	if !j.FromHooks() {
		if err := s.st.EnsureProject(j.Project, j.Dir); err != nil {
			return Answer{}, err
		}
	}
	j, err := s.st.AddJob(j)
	if err != nil {
		return Answer{}, err
	}
	kind := "unplanned"
	if j.Planned {
		kind = "booked"
	}
	s.event("info", "announced", j.ID, fmt.Sprintf("%s announced, %s (%s priority).", j.Name, kind, j.Priority), false)
	if ask {
		s.releaseDeadLocked()
		return s.askLocked(j.ID)
	}
	r, _, err := s.plan()
	if err != nil {
		return Answer{}, err
	}
	a := Answer{Job: j, Decision: r.Decisions[j.ID]}
	if j.Planned {
		a.Note, err = s.settleBooking(&j, r)
		if err != nil {
			return Answer{}, err
		}
		if r, _, err = s.plan(); err == nil {
			a.Job, a.Decision = j, r.Decisions[j.ID]
		}
	}
	return a, nil
}

// settleBooking moves a booking whose slot is taken to the nearest free one,
// so what the project booked is what it will get.
func (s *Service) settleBooking(j *model.Job, r gate.Result) (string, error) {
	var at *model.Trigger
	for i := range j.Triggers {
		if j.Triggers[i].Kind == model.TriggerAt {
			at = &j.Triggers[i]
		}
	}
	d := r.Decisions[j.ID]
	start := d.Until
	if d.Verdict == gate.Go {
		start = r.Now
	}
	if at == nil { // a repeating booking: report its first run
		if start.IsZero() {
			return "No room for its first run in the next 2 weeks.", nil
		}
		return "First run booked for " + clockDay(start, r.Now) + ".", nil
	}
	if start.IsZero() {
		return fmt.Sprintf("%s is taken and there is no room in the next 2 weeks. Book a shorter or smaller job, or another week.", clockDay(at.At, r.Now)), nil
	}
	if start.Sub(at.At) <= time.Minute {
		return "Booked for " + clockDay(at.At, r.Now) + ".", nil
	}
	asked := at.At
	at.At = start
	if err := s.st.SaveJob(*j); err != nil {
		return "", err
	}
	s.event("info", "booked", j.ID, fmt.Sprintf("%s asked for %s; the nearest free slot was %s, so it is booked then.", j.Name, clockDay(asked, r.Now), clockDay(start, r.Now)), false)
	return fmt.Sprintf("%s was taken (%s). Booked for %s instead.", clockDay(asked, r.Now), d.Reason, clockDay(start, r.Now)), nil
}

func validate(j *model.Job) error {
	j.Name = strings.TrimSpace(j.Name)
	if j.Name == "" {
		return errors.New("a job needs a name")
	}
	j.Project = projectName(j.Project, j.Dir)
	if j.Planned {
		ok := false
		for _, t := range j.Triggers {
			if t.Kind == model.TriggerAt || t.Kind == model.TriggerCron {
				ok = true
			}
		}
		if !ok {
			return errors.New("a booking needs a time (--at) or a schedule (--cron)")
		}
	}
	if len(j.Name) > 200 || len(j.Detail) > 4000 {
		return errors.New("name or detail is too long")
	}
	j.Tool = strings.ToLower(strings.TrimSpace(j.Tool))
	if j.Tool == "" {
		j.Tool = "script"
	}
	if j.Kind == "" {
		if j.Tool == "script" {
			j.Kind = "shell"
		} else {
			j.Kind = "agent"
		}
	}
	if j.Priority < model.Low || j.Priority > model.Urgent {
		return errors.New("priority must be low, normal, high or urgent")
	}
	if j.CPU < 0 || j.RAMGB < 0 || j.GPU < 0 || j.GPU > 100 || j.EstMin < 0 {
		return errors.New("estimates cannot be negative, and GPU is a percent")
	}
	if j.CPU == 0 {
		j.CPU = 1
	}
	if j.RAMGB == 0 {
		j.RAMGB = 1
	}
	for i := range j.Usage {
		j.Usage[i].Tool = strings.ToLower(strings.TrimSpace(j.Usage[i].Tool))
		if j.Usage[i].Pct < 0 || j.Usage[i].Pct > 100 {
			return errors.New("a usage estimate is a percent of the limit, 0 to 100")
		}
	}
	needs, err := model.ResourceNames(j.Needs)
	if err != nil {
		return err
	}
	j.Needs = needs
	for _, t := range j.Triggers {
		switch t.Kind {
		case model.TriggerAt:
			if t.At.IsZero() {
				return errors.New("an at trigger needs a time")
			}
		case model.TriggerCron:
			if err := checkCron(t.Cron); err != nil {
				return err
			}
		case model.TriggerWindow:
			if _, err := time.Parse("15:04", t.From); err != nil {
				return fmt.Errorf("window start %q: use HH:MM", t.From)
			}
			if _, err := time.Parse("15:04", t.To); err != nil {
				return fmt.Errorf("window end %q: use HH:MM", t.To)
			}
		case model.TriggerIdle:
			if t.IdleMin <= 0 {
				return errors.New("an idle trigger needs minutes above zero")
			}
		default:
			return fmt.Errorf("unknown trigger %q", t.Kind)
		}
	}
	return checkEnforced(j)
}

// Ask asks for a go. A go marks the job as running.
func (s *Service) Ask(id int64) (Answer, error) { return s.AskAs(id, Caller{}) }

// AskAs is Ask for a known process.
func (s *Service) AskAs(id int64, by Caller) (Answer, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.holdLocked(id, by); err != nil {
		return Answer{}, err
	}
	s.releaseDeadLocked()
	return s.askLocked(id)
}

func (s *Service) askLocked(id int64) (Answer, error) {
	j, err := s.st.Job(id)
	if err != nil {
		return Answer{}, err
	}
	if j.State == model.StateRunning {
		return s.checkinLocked(j)
	}
	if j.State != model.StateWaiting && j.State != model.StatePaused {
		return Answer{Job: j}, fmt.Errorf("%w: job %d is %s", errBadState, id, j.State)
	}
	delete(s.goSince, id)
	delete(s.quiet, id)
	r, _, err := s.plan()
	if err != nil {
		return Answer{}, err
	}
	d := r.Decisions[id]
	if d.Verdict == gate.Go {
		now := s.now()
		j.State, j.StartedAt, j.LastCheckin, j.PausedAt = model.StateRunning, now, now, time.Time{}
		j.Runs++
		if err := s.st.SaveJob(j); err != nil {
			return Answer{}, err
		}
		// An enforced command gets its own "Started" line when its task starts.
		if j.Enforce == nil || j.Enforce.Backend == "" {
			s.event("info", "go", j.ID, fmt.Sprintf("%s got a go.", j.Name), false)
		}
		if d.AtRisk != "" {
			s.event("warn", "risk", j.ID, j.Name+": "+d.AtRisk+".", true)
			s.warnedRisk[j.ID] = d.AtRisk
		}
	}
	return Answer{Job: j, Decision: d}, nil
}

// Checkin is called by a running job now and then. It returns carry on,
// wrap up by a time, or pause. For a job that is not running it is the same as Ask.
func (s *Service) Checkin(id int64) (Answer, error) { return s.CheckinAs(id, Caller{}) }

// CheckinAs is Checkin for a known process.
func (s *Service) CheckinAs(id int64, by Caller) (Answer, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.holdLocked(id, by); err != nil {
		return Answer{}, err
	}
	j, err := s.st.Job(id)
	if err != nil {
		return Answer{}, err
	}
	if j.State != model.StateRunning {
		return s.askLocked(id)
	}
	return s.checkinLocked(j)
}

func (s *Service) checkinLocked(j model.Job) (Answer, error) {
	j.LastCheckin = s.now()
	if err := s.st.SaveJob(j); err != nil {
		return Answer{}, err
	}
	r, _, err := s.plan()
	if err != nil {
		return Answer{}, err
	}
	return Answer{Job: j, Decision: r.Decisions[j.ID]}, nil
}

// Finish records that a running job stopped. result is ok, failed or paused.
func (s *Service) Finish(id int64, result, note string) (Answer, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.finishLocked(id, result, note)
}

func (s *Service) finishLocked(id int64, result, note string) (Answer, error) {
	j, err := s.st.Job(id)
	if err != nil {
		return Answer{}, err
	}
	if j.State != model.StateRunning && !(result == "paused" && j.State == model.StateWaiting) {
		return Answer{Job: j}, fmt.Errorf("%w: job %d is %s, not running", errBadState, id, j.State)
	}
	now := s.now()
	took := ""
	if !j.StartedAt.IsZero() {
		took = " after " + human(now.Sub(j.StartedAt))
		if d := now.Sub(j.StartedAt); d < time.Minute {
			took = fmt.Sprintf(" after %d s", int(d.Seconds()))
		}
	}
	switch result {
	case "paused":
		j.State, j.PausedAt, j.LastResult = model.StatePaused, now, "paused"
		s.event("info", "paused", j.ID, fmt.Sprintf("%s paused itself%s. It will ask again.", j.Name, took), false)
	case "ok", "":
		j.LastDoneAt, j.FinishedAt, j.LastResult = now, now, "ok"
		j.State = model.StateDone
		if j.Repeats() {
			j.State = model.StateWaiting
		}
		if j.Kind != model.KindSession { // sessions come and go all day; the Jobs tab shows them
			s.event("info", "finished", j.ID, fmt.Sprintf("%s finished%s.", j.Name, took), false)
		}
	case "failed":
		j.LastDoneAt, j.FinishedAt, j.LastResult = now, now, "failed"
		j.State = model.StateFailed
		if j.Repeats() {
			j.State = model.StateWaiting
		}
		text := fmt.Sprintf("%s failed%s.", j.Name, took)
		if note = strings.TrimSpace(note); note != "" {
			text = strings.TrimSuffix(text, ".") + ": " + note
		}
		s.event("warn", "failed", j.ID, text, true)
	default:
		return Answer{}, fmt.Errorf("result %q: use ok, failed or paused", result)
	}
	delete(s.toldAdvice, j.ID)
	j.Holder = nil // the next run may come from another process
	if err := s.st.SaveJob(j); err != nil {
		return Answer{}, err
	}
	if j.Kind == model.KindSession && j.State != model.StatePaused {
		s.cancelHeldLocked(j)
	}
	r, _, err := s.plan()
	if err != nil {
		return Answer{}, err
	}
	return Answer{Job: j, Decision: r.Decisions[j.ID]}, nil
}

// Cancel removes a job from scheduling.
func (s *Service) Cancel(id int64) (model.Job, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	j, err := s.st.Job(id)
	if err != nil {
		return j, err
	}
	if !j.Active() {
		return j, nil
	}
	j.State, j.FinishedAt = model.StateCancelled, s.now()
	s.enforceCancelLocked(&j)
	if err := s.st.SaveJob(j); err != nil {
		return j, err
	}
	s.event("info", "cancelled", j.ID, j.Name+" was cancelled.", false)
	return j, nil
}

// cancelHeldLocked cancels the commands a session routed through Rota that
// are still waiting to start: nobody is left to use their output.
func (s *Service) cancelHeldLocked(session model.Job) {
	jobs, err := s.st.Jobs(true)
	if err != nil {
		return
	}
	n := 0
	for _, c := range jobs {
		if c.State != model.StateWaiting || c.Enforce == nil || c.Enforce.ParentJob != session.ID {
			continue
		}
		c.State, c.FinishedAt, c.LastResult = model.StateCancelled, s.now(), "cancelled"
		s.enforceCancelLocked(&c)
		if s.st.SaveJob(c) == nil {
			n++
		}
	}
	if n > 0 {
		s.event("info", "cancelled", session.ID, fmt.Sprintf("%s ended, so %d of its commands that were still waiting were cancelled.", session.Name, n), false)
	}
}

// SetPriority changes a job's priority.
func (s *Service) SetPriority(id int64, p model.Priority) (model.Job, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	j, err := s.st.Job(id)
	if err != nil {
		return j, err
	}
	if p < model.Low || p > model.Urgent {
		return j, errors.New("priority must be low, normal, high or urgent")
	}
	if j.Priority != p {
		j.Priority = p
		if err := s.st.SaveJob(j); err != nil {
			return j, err
		}
		s.event("info", "priority", j.ID, fmt.Sprintf("%s is now %s priority.", j.Name, p), false)
	}
	return j, nil
}

// AddBlock keeps time for the person. Jobs that were going to run then are
// moved, running jobs are told to wrap up or pause, and the person is told which.
func (s *Service) AddBlock(b model.Block) (model.Block, []string, error) {
	b.Label = strings.TrimSpace(b.Label)
	if !b.End.After(b.Start) {
		return b, nil, errors.New("the block has to end after it starts")
	}
	if b.End.Sub(b.Start) > 7*24*time.Hour {
		return b, nil, errors.New("a block can be at most 7 days long")
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	before, jobs, err := s.plan()
	if err != nil {
		return b, nil, err
	}
	b, err = s.st.AddBlock(b)
	if err != nil {
		return b, nil, err
	}
	after, _, err := s.plan()
	if err != nil {
		return b, nil, err
	}
	changes := s.describeChanges(before, after, jobs)
	when := blockWhen(b, s.now())
	if len(changes) == 0 {
		s.event("info", "block", 0, "Blocked "+when+". No jobs had to move.", false)
	} else {
		s.event("info", "block", 0, "Blocked "+when+". "+strings.Join(changes, " "), true)
	}
	return b, changes, nil
}

// DeleteBlock gives the time back to jobs.
func (s *Service) DeleteBlock(id int64) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.st.DeleteBlock(id); err != nil {
		return err
	}
	s.event("info", "block", 0, "Removed a block of your time. Jobs can use it again.", false)
	return nil
}

func (s *Service) describeChanges(before, after gate.Result, jobs []model.Job) []string {
	byID := map[int64]model.Job{}
	for _, j := range jobs {
		byID[j.ID] = j
	}
	var out []string
	moved := gate.Moved(before, after)
	for id := range moved {
		if j := byID[id]; j.FromHooks() {
			delete(moved, id)
		}
	}
	ids := make([]int64, 0, len(moved))
	for id := range moved {
		ids = append(ids, id)
	}
	sort.Slice(ids, func(a, b int) bool { return ids[a] < ids[b] })
	for _, id := range ids {
		to := moved[id][1]
		if to.IsZero() {
			out = append(out, fmt.Sprintf("%s has no slot in the next 2 weeks.", byID[id].Name))
		} else {
			out = append(out, fmt.Sprintf("%s moved to %s.", byID[id].Name, clockDay(to, after.Now)))
		}
	}
	for _, j := range jobs {
		if j.State != model.StateRunning || j.FromHooks() {
			continue
		}
		b, a := before.Decisions[j.ID], after.Decisions[j.ID]
		if a.Verdict == b.Verdict && a.Until.Equal(b.Until) {
			continue
		}
		switch a.Verdict {
		case gate.Pause:
			out = append(out, fmt.Sprintf("%s is running and was asked to pause.", j.Name))
		case gate.WrapUp:
			out = append(out, fmt.Sprintf("%s is running and was asked to wrap up by %s.", j.Name, clockDay(a.Until, after.Now)))
		}
	}
	return out
}

// SetUsage records the current level of a tool's usage limit.
func (s *Service) SetUsage(r model.UsageReading) error {
	r.Tool = strings.ToLower(strings.TrimSpace(r.Tool))
	if r.Tool == "" || r.Pct < 0 || r.Pct > 100 {
		return errors.New("give a tool and a percent from 0 to 100")
	}
	if r.At.IsZero() {
		r.At = s.now()
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.st.AddUsage(r)
}

// SaveSettings validates and stores settings.
func (s *Service) SaveSettings(set model.Settings) error {
	if set.CPUShare <= 0 || set.CPUShare > 1 || set.GPUShare < 0 || set.GPUShare > 1 {
		return errors.New("shares are fractions from 0 to 1")
	}
	if set.RAMReserveGB < 0 || set.CheckinMin <= 0 || set.LostAfterMin < set.CheckinMin || set.WrapUpMin < 0 || set.PreemptWaitMin < 0 {
		return errors.New("check the numbers: check-in above zero, and lost-after at least the check-in")
	}
	if set.KeepDays < 1 || set.KeepDays > 3650 {
		return errors.New("keep finished jobs and activity for 1 to 3650 days")
	}
	if err := checkEnforceSettings(&set.Enforce); err != nil {
		return err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if set.Resources == nil { // a client that does not edit them keeps them
		cur, err := s.st.Settings()
		if err != nil {
			return err
		}
		set.Resources = cur.Resources
	}
	for name, n := range set.Resources {
		if clean, err := model.ResourceName(name); err != nil || clean != name || n < 1 || n > 1000 {
			return fmt.Errorf("resource %q: a lower-case name and a capacity from 1 to 1000", name)
		}
	}
	return s.st.SaveSettings(set)
}

func projectName(name, dir string) string {
	name = strings.TrimSpace(name)
	if name == "" && dir != "" {
		name = filepath.Base(filepath.Clean(dir))
		if name == "/" || name == "." {
			name = ""
		}
	}
	return strings.ToLower(name)
}

// AddProject registers a project before it books anything, so a missing plan shows up.
func (s *Service) AddProject(p model.Project) (model.Project, error) {
	p.Name = projectName(p.Name, p.Dir)
	if p.Name == "" {
		return p, errors.New("give the project a name or a folder")
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	return p, s.st.EnsureProject(p.Name, p.Dir)
}

// RemoveProject forgets a project; its jobs stay.
func (s *Service) RemoveProject(name string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.st.RemoveProject(strings.ToLower(name))
}

// ProjectWeek is one project's booked work for the next 7 days.
type ProjectWeek struct {
	Name      string             `json:"name"`
	Dir       string             `json:"dir,omitempty"`
	Booked    int                `json:"booked"`    // planned runs in the next 7 days
	Hours     float64            `json:"hours"`     // their total run time
	CoreHours float64            `json:"coreHours"` // their CPU time
	Usage     map[string]float64 `json:"usage"`     // usage-limit spend they expect, by tool
	Unplanned int                `json:"unplanned"` // ad-hoc jobs waiting or running now
	Through   time.Time          `json:"through,omitempty"`
	Warning   string             `json:"warning,omitempty"`
}

func weekOf(r gate.Result, jobs []model.Job, projects []model.Project) []ProjectWeek {
	byID := map[int64]model.Job{}
	for _, j := range jobs {
		byID[j.ID] = j
	}
	weeks := map[string]*ProjectWeek{}
	get := func(name, dir string) *ProjectWeek {
		if w, ok := weeks[name]; ok {
			return w
		}
		w := &ProjectWeek{Name: name, Dir: dir, Usage: map[string]float64{}}
		weeks[name] = w
		return w
	}
	for _, p := range projects {
		get(p.Name, p.Dir)
	}
	end := r.Now.Add(7 * 24 * time.Hour)
	for _, run := range r.Runs {
		j, ok := byID[run.JobID]
		if !ok || !j.Planned || j.Project == "" || !run.Start.Before(end) || run.Running {
			continue
		}
		w := get(j.Project, j.Dir)
		w.Booked++
		h := run.End.Sub(run.Start).Hours()
		w.Hours += h
		w.CoreHours += h * j.CPU
		for _, u := range j.Usage {
			w.Usage[u.Tool] += u.Pct
		}
		if run.Start.After(w.Through) {
			w.Through = run.Start
		}
	}
	for _, j := range jobs {
		if j.Project != "" && !j.Planned && j.Active() && !j.FromHooks() {
			get(j.Project, j.Dir).Unplanned++
		}
	}
	var out []ProjectWeek
	for _, w := range weeks {
		if w.Booked == 0 {
			w.Warning = "No work booked for the next 7 days."
		}
		out = append(out, *w)
	}
	sort.Slice(out, func(a, b int) bool {
		if (out[a].Warning != "") != (out[b].Warning != "") {
			return out[a].Warning != ""
		}
		return out[a].Name < out[b].Name
	})
	return out
}

// Snapshot is everything the dashboard and the menu bar show.
type Snapshot struct {
	Projects []ProjectWeek        `json:"projects"`
	Now      time.Time            `json:"now"`
	Machine  model.Machine        `json:"machine"`
	Jobs     []model.Job          `json:"jobs"`
	Plan     gate.Result          `json:"plan"`
	Blocks   []model.Block        `json:"blocks"`
	Usage    []model.UsageReading `json:"usage"`
	Events   []model.Event        `json:"events"`
	Unread   int                  `json:"unread"`
	Settings model.Settings       `json:"settings"`
	Noun     string               `json:"noun"` // what to call this computer: "Mac" or "computer"
	Affected []Affected           `json:"affected"`
	Named    []Resource           `json:"resources"`
	Enforce  EnforceStatus        `json:"enforce"` // enforcer mode
}

// Affected is a running job that blocked time is cutting into.
type Affected struct {
	JobID   int64     `json:"jobId"`
	Name    string    `json:"name"`
	Verdict string    `json:"verdict"`
	Until   time.Time `json:"until"`
	Reason  string    `json:"reason"`
}

// Snapshot builds the dashboard's view.
func (s *Service) Snapshot() (Snapshot, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	r, _, err := s.plan()
	if err != nil {
		return Snapshot{}, err
	}
	all, err := s.st.Jobs(false)
	if err != nil {
		return Snapshot{}, err
	}
	blocks, _ := s.st.Blocks()
	usage, _ := s.st.Usage()
	events, _ := s.st.Events(60, 0)
	set, _ := s.st.Settings()
	projects, _ := s.st.Projects()
	snap := Snapshot{Now: r.Now, Noun: platform.Noun(), Machine: s.machine, Jobs: all, Plan: r, Blocks: blocks, Usage: usage, Events: events, Settings: set}
	snap.Projects = weekOf(r, all, projects)
	snap.Enforce = s.enforceStatusLocked(set, all)
	snap.Named = resourcesOf(set, all)
	fillEmpty(&snap)
	for _, e := range events {
		if !e.Read {
			snap.Unread++
		}
	}
	for _, j := range all {
		if j.State != model.StateRunning {
			continue
		}
		if d := r.Decisions[j.ID]; d.Verdict == gate.Pause || d.Verdict == gate.WrapUp {
			snap.Affected = append(snap.Affected, Affected{j.ID, j.Name, d.Verdict, d.Until, d.Reason})
		}
	}
	return snap, nil
}

// fillEmpty turns missing lists into empty ones, so clients always get arrays.
func fillEmpty(s *Snapshot) {
	if s.Jobs == nil {
		s.Jobs = []model.Job{}
	}
	if s.Blocks == nil {
		s.Blocks = []model.Block{}
	}
	if s.Usage == nil {
		s.Usage = []model.UsageReading{}
	}
	if s.Events == nil {
		s.Events = []model.Event{}
	}
	if s.Projects == nil {
		s.Projects = []ProjectWeek{}
	}
	if s.Affected == nil {
		s.Affected = []Affected{}
	}
	if s.Named == nil {
		s.Named = []Resource{}
	}
	if s.Plan.Runs == nil {
		s.Plan.Runs = []gate.Run{}
	}
	if s.Plan.Blocks == nil {
		s.Plan.Blocks = []model.Interval{}
	}
	if s.Plan.Limits == nil {
		s.Plan.Limits = []gate.LimitOutlook{}
	}
}

// Events lists the feed.
func (s *Service) Events(limit int, after int64) ([]model.Event, error) {
	return s.st.Events(limit, after)
}

// MarkRead marks the feed read.
func (s *Service) MarkRead(upTo int64) error { return s.st.MarkRead(upTo) }

// Job reads a job with its current answer.
func (s *Service) Job(id int64) (Answer, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	j, err := s.st.Job(id)
	if err != nil {
		return Answer{}, err
	}
	r, _, err := s.plan()
	if err != nil {
		return Answer{}, err
	}
	return Answer{Job: j, Decision: r.Decisions[id]}, nil
}

// Tick samples the machine and notices what changed. The daemon calls it every few seconds.
func (s *Service) Tick() {
	s.static = sysinfo.Complete(s.static)
	m := sysinfo.Sample(s.static)
	s.mu.Lock()
	defer s.mu.Unlock()
	// Smooth CPU so one busy second does not flip answers.
	if !s.machine.At.IsZero() {
		m.CPUUsed = 0.6*s.machine.CPUUsed + 0.4*m.CPUUsed
	}
	s.machine = m
	s.enforceSyncLocked()
	s.watchLocked()
	s.noticeLocked()
	s.enforceActLocked()
}

func (s *Service) noticeLocked() {
	now := s.now()
	set, err := s.st.Settings()
	if err != nil {
		return
	}
	jobs, err := s.st.Jobs(true)
	if err != nil {
		return
	}
	s.releaseDeadLocked()
	if jobs, err = s.st.Jobs(true); err != nil {
		return
	}
	s.warnGroupEscapesLocked(jobs)
	// Running jobs that stopped checking in give their share back.
	lostAfter := time.Duration(set.LostAfterMin) * time.Minute
	for _, j := range jobs {
		if j.State != model.StateRunning || j.Holder != nil && j.Holder.Work {
			continue // a job with its own process holds on as long as that lives
		}
		last := j.LastCheckin
		if last.IsZero() {
			last = j.StartedAt
		}
		if now.Sub(last) > lostAfter && now.Sub(j.StartedAt) > j.Est()+lostAfter {
			j = s.loseLocked(j)
			if j.Kind == model.KindSession && j.State == model.StateLost {
				s.cancelHeldLocked(j)
			}
			s.event("warn", "lost", j.ID, fmt.Sprintf("%s has not checked in for %s. Its share of the machine was released.", j.Name, human(now.Sub(last))), true)
		}
	}
	// Finished jobs and old activity are deleted after the days in the settings.
	if now.Sub(s.prunedAt) >= time.Hour {
		s.prunedAt = now
		if _, _, err := s.st.Prune(now.Add(-time.Duration(set.KeepDays) * 24 * time.Hour)); err != nil {
			log.Printf("prune: %v", err)
		}
	}
	r, jobs, err := s.plan()
	if err != nil {
		return
	}
	// Blocks that just started.
	for _, b := range r.Blocks {
		key := fmt.Sprintf("%d@%d", b.BlockID, b.Start.Unix())
		if !b.Start.After(now) && b.End.After(now) && !s.blockStarted[key] {
			s.blockStarted[key] = true
			if now.Sub(b.Start) < 2*time.Minute {
				s.event("info", "block", 0, fmt.Sprintf("Your time started (%s), until %s. Jobs wait until then.", label(b.Label), clock(b.End)), true)
			}
		}
	}
	s.quietLocked(r, jobs, lostAfter)
	for _, j := range jobs {
		d := r.Decisions[j.ID]
		// A booked slot that passed without the job asking.
		if j.Planned && j.State == model.StateWaiting && j.Runs == 0 {
			for _, t := range j.Triggers {
				if t.Kind == model.TriggerAt && now.Sub(t.At) > 30*time.Minute && s.toldAdvice[j.ID] != "missed" {
					s.toldAdvice[j.ID] = "missed"
					s.event("warn", "missed", j.ID, fmt.Sprintf("%s was booked for %s but has not asked to start.", j.Name, clockDay(t.At, now)), true)
				}
			}
		}
		// New advice for running jobs.
		if j.State == model.StateRunning {
			key := d.Verdict + "@" + clock(d.Until)
			if d.Verdict != gate.Continue && s.toldAdvice[j.ID] != key {
				s.toldAdvice[j.ID] = key
				if d.Verdict == gate.Pause {
					s.event("info", "advice", j.ID, fmt.Sprintf("%s will be asked to pause: %s.", j.Name, d.Reason), false)
				} else {
					s.event("info", "advice", j.ID, fmt.Sprintf("%s will be asked to wrap up by %s: %s.", j.Name, clock(d.Until), d.Reason), false)
				}
			}
			if d.Verdict == gate.Continue {
				delete(s.toldAdvice, j.ID)
			}
		}
		// Usage-limit risk, once per job and message.
		if d.AtRisk != "" && s.warnedRisk[j.ID] != d.AtRisk {
			s.warnedRisk[j.ID] = d.AtRisk
			s.event("warn", "risk", j.ID, j.Name+": "+d.AtRisk+".", true)
		}
		if d.AtRisk == "" {
			delete(s.warnedRisk, j.ID)
		}
	}
}

func label(l string) string {
	if l == "" {
		return "blocked"
	}
	return l
}

func clock(t time.Time) string { return t.Local().Format("15:04") }

func clockDay(t, now time.Time) string {
	lt, ln := t.Local(), now.Local()
	if lt.YearDay() == ln.YearDay() && lt.Year() == ln.Year() {
		return lt.Format("15:04")
	}
	return lt.Format("Mon 15:04")
}

func blockWhen(b model.Block, now time.Time) string {
	s := clockDay(b.Start, now) + "–" + clock(b.End)
	if b.End.Local().YearDay() != b.Start.Local().YearDay() {
		s = clockDay(b.Start, now) + " to " + clockDay(b.End, now)
	}
	if b.Weekly {
		s += ", every week"
	}
	if b.Label != "" {
		s += " (" + b.Label + ")"
	}
	return s
}

func human(d time.Duration) string {
	d = d.Round(time.Minute)
	if d < time.Hour {
		return fmt.Sprintf("%d min", int(d.Minutes()))
	}
	h := int(d.Hours())
	m := int(d.Minutes()) - h*60
	if m == 0 {
		return fmt.Sprintf("%d h", h)
	}
	return fmt.Sprintf("%d h %d min", h, m)
}
