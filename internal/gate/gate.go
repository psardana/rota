// Package gate is Rota's decision maker. It never runs anything. From the
// announced jobs, the person's blocked time, the machine and the usage
// readings it works out a plan for the coming hours, and from that plan the
// answer each job gets when it asks: go, wait until a time, or (for a job that
// is already running) carry on, wrap up by a time, or pause now.
package gate

import (
	"fmt"
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/psardana/rota/internal/cronexpr"
	"github.com/psardana/rota/internal/model"
	"github.com/psardana/rota/internal/platform"
)

// Verdicts.
const (
	Go       = "go"       // start now
	Wait     = "wait"     // ask again; Until says when a go is expected, if known
	Continue = "continue" // a running job may carry on
	WrapUp   = "wrapup"   // a running job should stop at a safe point by Until
	Pause    = "pause"    // a running job should stop at the next safe point
)

// Step is the resolution of the plan.
const Step = 5 * time.Minute

// Horizon is how far ahead the plan looks: far enough to fill this week and
// next week in the calendar, whatever day it is.
const Horizon = 15 * 24 * time.Hour

// State is everything a decision depends on.
type State struct {
	Now      time.Time
	Jobs     []model.Job
	Blocks   []model.Block
	Machine  model.Machine
	Settings model.Settings
	Usage    []model.UsageReading
	// Quiet jobs may start but nobody has come for their go. They go last and
	// hold nothing back, so a crashed agent's place in the queue blocks nobody.
	Quiet map[int64]bool
}

// Decision is the answer for one job.
type Decision struct {
	JobID   int64     `json:"jobId"`
	Verdict string    `json:"verdict"`
	Until   time.Time `json:"until,omitempty"`
	Reason  string    `json:"reason"`
	AtRisk  string    `json:"atRisk,omitempty"` // usage-limit warning, never a block
}

// Run is one planned or ongoing run, for the dashboard's chart.
type Run struct {
	JobID   int64     `json:"jobId"`
	Next    int       `json:"next"` // 0 for the job's next run, 1 for the one after, …
	Start   time.Time `json:"start"`
	End     time.Time `json:"end"`
	Running bool      `json:"running"`
	AtRisk  bool      `json:"atRisk"`
}

// LimitOutlook is the projected spend of one tool's usage limit.
type LimitOutlook struct {
	Tool      string    `json:"tool"`
	Pct       float64   `json:"pct"`       // latest reading plus jobs started since
	Projected float64   `json:"projected"` // plus planned jobs before the reset
	ResetsAt  time.Time `json:"resetsAt,omitempty"`
	ReadAt    time.Time `json:"readAt,omitempty"`
	AtRisk    []int64   `json:"atRisk,omitempty"`
}

// Result is the whole plan.
type Result struct {
	Now       time.Time          `json:"now"`
	Decisions map[int64]Decision `json:"decisions"`
	Runs      []Run              `json:"runs"`
	Blocks    []model.Interval   `json:"blocks"`
	Limits    []LimitOutlook     `json:"limits"`
	Capacity  Capacity           `json:"capacity"`
}

// Capacity is what jobs may count on, and what is taken now.
type Capacity struct {
	CPU      float64 `json:"cpu"`
	RAMGB    float64 `json:"ramGB"`
	GPU      float64 `json:"gpu"`
	CPUTaken float64 `json:"cpuTaken"` // declared by running jobs, or measured if more
	RAMTaken float64 `json:"ramTaken"`
	GPUTaken float64 `json:"gpuTaken"`
}

type res struct{ cpu, ram, gpu float64 }

func (a res) add(b res) res { return res{a.cpu + b.cpu, a.ram + b.ram, a.gpu + b.gpu} }
func (a res) sub(b res) res { return res{a.cpu - b.cpu, a.ram - b.ram, a.gpu - b.gpu} }
func (a res) fits(b res) bool {
	return b.cpu <= a.cpu+1e-9 && b.ram <= a.ram+1e-9 && b.gpu <= a.gpu+1e-9
}
func need(j *model.Job) res {
	if j.Kind == model.KindNoticed { // the measured load has it already
		return res{}
	}
	if frozen(j) { // its memory is still held; only its cores come back on resume
		return res{j.CPU, 0, 0}
	}
	return res{j.CPU, j.RAMGB, j.GPU}
}

// frozen reports whether the job was stopped by the enforcer and still holds its memory.
func frozen(j *model.Job) bool {
	return j.State == model.StatePaused && j.Enforce != nil && j.Enforce.Frozen
}
func (a res) String() string {
	return fmt.Sprintf("%.1f cores, %.0f GB, GPU %.0f%%", a.cpu, a.ram, a.gpu)
}
func clampPos(a res) res { return res{max(a.cpu, 0), max(a.ram, 0), max(a.gpu, 0)} }

// occupant is a run that holds resources until end.
type occupant struct {
	job   *model.Job
	start time.Time
	end   time.Time
	need  res
}

// Plan works out the answers and the plan.
func Plan(st State) Result {
	now := st.Now.Truncate(time.Second)
	set := st.Settings
	out := Result{Now: now, Decisions: map[int64]Decision{}}

	// Blocks as concrete intervals.
	for _, b := range st.Blocks {
		out.Blocks = append(out.Blocks, b.Occurrences(now.Add(-24*time.Hour), now.Add(Horizon))...)
	}
	sort.Slice(out.Blocks, func(i, k int) bool { return out.Blocks[i].Start.Before(out.Blocks[k].Start) })
	blocks := out.Blocks

	m := st.Machine
	total := res{float64(m.Cores) * set.CPUShare, m.RAMGB - set.RAMReserveGB, 100 * set.GPUShare}
	if m.Cores == 0 { // no reading yet: be generous rather than stuck
		total = res{8, 16, 100}
	}
	out.Capacity = Capacity{CPU: total.cpu, RAMGB: total.ram, GPU: total.gpu}

	jobs := make([]*model.Job, 0, len(st.Jobs))
	for i := range st.Jobs {
		if st.Jobs[i].Active() {
			jobs = append(jobs, &st.Jobs[i])
		}
	}

	// Running jobs hold their share until their expected end, or until the
	// block they were asked to stop for begins.
	var occ []occupant
	declared := res{}
	for _, j := range jobs {
		if j.State != model.StateRunning {
			continue
		}
		end := j.StartedAt.Add(j.Est())
		if !end.After(now) {
			end = now.Add(Step) // overrunning: assume a little longer each time
		}
		d := runningAdvice(j, now, end, blocks, set)
		if (d.Verdict == WrapUp || d.Verdict == Pause) && d.Until.Before(end) {
			end = d.Until
			if !end.After(now) {
				end = now.Add(Step)
			}
		}
		out.Decisions[j.ID] = d
		// The plan's clock is cut to the second, so a job that started within
		// this second must not count as starting later.
		from := j.StartedAt
		if from.After(now) {
			from = now
		}
		occ = append(occ, occupant{j, from, end, need(j)})
		declared = declared.add(need(j))
		out.Runs = append(out.Runs, Run{JobID: j.ID, Start: j.StartedAt, End: end, Running: true})
	}

	// Frozen jobs keep their memory and named resources until they resume and finish.
	var stopped []*model.Job
	held := res{}
	for _, j := range jobs {
		if frozen(j) {
			held = held.add(res{0, j.RAMGB, j.GPU})
			stopped = append(stopped, j)
		}
	}
	declared = declared.add(held)

	// What other programs use right now: measured load beyond what running jobs declared.
	external := clampPos(res{m.CPUUsed, m.RAMUsedGB, m.GPUPct}.sub(declared))
	taken := declared.add(external)
	// Assume other programs keep using what they use now, and frozen jobs keep their memory.
	avail := clampPos(total.sub(external).sub(held))
	out.Capacity.CPUTaken, out.Capacity.RAMTaken, out.Capacity.GPUTaken = taken.cpu, taken.ram, taken.gpu

	// Simulate forward.
	waiting := []*model.Job{}
	for _, j := range jobs {
		if j.State == model.StateWaiting || j.State == model.StatePaused {
			waiting = append(waiting, j)
		}
	}
	placed := map[*model.Job]bool{}
	occurrence := map[*model.Job]int{}
	firstReason := map[int64]string{}
	firstBlocker := map[int64]string{}
	quiet := func(j *model.Job) bool { return st.Quiet[j.ID] && occurrence[j] == 0 }
	horizonEnd := now.Add(Horizon)

	// Steps fall on the clock every 5 minutes, plus the exact times jobs become due.
	var dues []time.Time
	for _, j := range waiting {
		if d, _ := dueAt(j, now); d.After(now) && d.Before(horizonEnd) {
			dues = append(dues, d.Truncate(time.Second))
		}
	}
	for t := now; t.Before(horizonEnd); t = nextStep(t, now, dues) {
		// Who holds resources at t.
		used := res{}
		// Runs that ended no longer matter as time only moves forward.
		kept := occ[:0:0]
		for _, o := range occ {
			if o.end.After(t) {
				kept = append(kept, o)
			}
		}
		occ = kept
		var holding []occupant
		for _, o := range occ {
			if o.end.After(t) && !o.start.After(t) {
				used = used.add(o.need)
				holding = append(holding, o)
			}
		}
		free := avail.sub(used)
		names := holders(holding, stopped, placed)
		var reserved []reservation

		// Eligible jobs at t, highest priority first.
		type cand struct {
			j   *model.Job
			due time.Time
		}
		var cands []cand
		for _, j := range waiting {
			if placed[j] {
				continue
			}
			due, ok, why := eligible(j, t, now, blocks, m, len(holding) == 0)
			if !ok {
				if _, seen := firstReason[j.ID]; !seen && occurrence[j] == 0 {
					firstReason[j.ID] = why
				}
				continue
			}
			cands = append(cands, cand{j, due})
		}
		sort.SliceStable(cands, func(a, b int) bool {
			ja, jb := cands[a].j, cands[b].j
			if quiet(ja) != quiet(jb) {
				return quiet(jb)
			}
			if ja.Priority != jb.Priority {
				return ja.Priority > jb.Priority
			}
			if ja.Planned != jb.Planned { // booked work goes before ad-hoc work
				return ja.Planned
			}
			if !cands[a].due.Equal(cands[b].due) {
				return cands[a].due.Before(cands[b].due)
			}
			return ja.ID < jb.ID
		})

		// Strict priority with backfilling: a job that does not fit holds back
		// lower ones, except those that will be finished before it can start.
		var shadow time.Time
		var shadowName string
		for _, c := range cands {
			j := c.j
			n := need(j)
			end := t.Add(j.Est())
			busy := busyName(names, j, set)
			// Higher jobs waiting for a named resource keep their share of
			// whatever this one would still hold when their turn comes.
			kept := ""
			for _, r := range reserved {
				if !end.After(r.from) {
					continue
				}
				if !spare(avail, occ, reserved, r.from).fits(n) {
					kept = r.job.Name
				}
				for _, name := range j.Needs {
					if slices.Contains(r.job.Needs, name) && len(others(names[name], j))+1 >= set.Capacity(name) {
						kept = r.job.Name
					}
				}
			}
			if busy == "" && kept == "" && free.fits(n) && (shadow.IsZero() || !end.After(shadow)) {
				placed[j] = true
				if !quiet(j) {
					occ = append(occ, occupant{j, t, end, n})
					free = free.sub(n)
					for _, name := range j.Needs {
						names[name] = append(others(names[name], j), j)
					}
				}
				out.Runs = append(out.Runs, Run{JobID: j.ID, Next: occurrence[j], Start: t, End: end})
				if j.Repeats() && occurrence[j] < 60 {
					// Plan its following runs too, so the week ahead is complete.
					nj := *j
					nj.State, nj.LastDoneAt, nj.PausedAt = model.StateWaiting, end, time.Time{}
					nj.Runs++
					occurrence[&nj] = occurrence[j] + 1
					waiting = append(waiting, &nj)
				}
				continue
			}
			if _, seen := firstReason[j.ID]; !seen && occurrence[j] == 0 {
				if busy != "" {
					firstReason[j.ID] = waitingFor(busy, others(names[busy], j))
				} else if !free.fits(n) {
					firstReason[j.ID] = fmt.Sprintf("needs %s; %s free", n, clampPos(free))
					if external.ram > 0.5 && n.ram > free.ram {
						firstReason[j.ID] += fmt.Sprintf(" (other apps use %.0f GB)", external.ram)
					}
				} else {
					first := shadowName
					if kept != "" {
						first = kept
					}
					firstReason[j.ID] = "a higher-priority job (" + first + ") goes first"
					firstBlocker[j.ID] = first
				}
			}
			switch {
			case quiet(j):
				// It keeps nothing for later either.
			case busy != "":
				// Only the name holds it back, or holds it back too: others may
				// use the machine meanwhile.
				reserved = append(reserved, reservation{j, n, whenFits(j, n, avail, occ, stopped, placed, set, t)})
			case !free.fits(n):
				s := whenFits(j, n, avail, occ, stopped, placed, set, t)
				if shadow.IsZero() || s.Before(shadow) {
					shadow, shadowName = s, j.Name
				}
			}
		}
	}

	// Answers for waiting and paused jobs.
	for _, j := range waiting {
		if occurrence[j] > 0 {
			continue
		}
		var r *Run
		for i := range out.Runs {
			if out.Runs[i].JobID == j.ID && !out.Runs[i].Running && out.Runs[i].Next == 0 {
				r = &out.Runs[i]
				break
			}
		}
		switch {
		case r != nil && r.Start.Equal(now):
			out.Decisions[j.ID] = Decision{JobID: j.ID, Verdict: Go, Reason: "the machine has room now"}
		case r != nil:
			reason := firstReason[j.ID]
			if reason == "" {
				reason = "waiting for its turn"
			}
			out.Decisions[j.ID] = Decision{JobID: j.ID, Verdict: Wait, Until: r.Start, Reason: reason}
		default:
			reason := firstReason[j.ID]
			if reason == "" {
				reason = "no room in the next 2 weeks"
			}
			out.Decisions[j.ID] = Decision{JobID: j.ID, Verdict: Wait, Reason: reason}
		}
	}

	// Ask lower-priority running jobs to make room for a higher one that has waited long enough.
	if set.Preempt {
		preempt(&out, jobs, occ, now, total, external, set)
	}

	sort.Slice(out.Runs, func(a, b int) bool { return out.Runs[a].Start.Before(out.Runs[b].Start) })
	out.Limits = limits(st, &out, jobs)
	return out
}

func nextStep(t, now time.Time, dues []time.Time) time.Time {
	n := t.Truncate(Step).Add(Step)
	for _, d := range dues {
		if d.After(t) && d.Before(n) {
			n = d
		}
	}
	return n
}

// runningAdvice decides what a running job should do about upcoming blocked time.
func runningAdvice(j *model.Job, now, end time.Time, blocks []model.Interval, set model.Settings) Decision {
	for _, b := range blocks {
		if !b.End.After(now) {
			continue
		}
		if !b.Start.After(now) {
			return Decision{JobID: j.ID, Verdict: Pause, Until: now, Reason: fmt.Sprintf("your time (%s) runs until %s", label(b), clock(b.End))}
		}
		if b.Start.Before(end) {
			by := b.Start
			return Decision{JobID: j.ID, Verdict: WrapUp, Until: by, Reason: fmt.Sprintf("your time (%s) starts at %s", label(b), clock(b.Start))}
		}
		break
	}
	return Decision{JobID: j.ID, Verdict: Continue, Reason: "nothing needs the machine back"}
}

func label(b model.Interval) string {
	if b.Label == "" {
		return "blocked"
	}
	return b.Label
}

// eligible says whether job j may start at t. due is when it became due.
func eligible(j *model.Job, t, now time.Time, blocks []model.Interval, m model.Machine, quiet bool) (due time.Time, ok bool, why string) {
	due, why = dueAt(j, now)
	if due.IsZero() {
		return due, false, why
	}
	if t.Before(due.Truncate(time.Second)) {
		return due, false, why
	}
	for _, tr := range j.Triggers {
		switch tr.Kind {
		case model.TriggerWindow:
			if !inWindow(tr, t) {
				return due, false, "outside its window " + tr.From + "–" + tr.To
			}
		case model.TriggerIdle:
			need := time.Duration(tr.IdleMin) * time.Minute
			if m.IdleUnknown {
				return due, false, "waits for idle time, which this desktop does not report"
			}
			if t.Equal(now) {
				if time.Duration(m.IdleSec*float64(time.Second)) < need {
					return due, false, fmt.Sprintf("waits until %s has been idle %d min", platform.The(), tr.IdleMin)
				}
			} else {
				// The future is unknown: assume idle once nothing else is planned
				// and enough time has passed to reach the threshold.
				left := need - time.Duration(m.IdleSec*float64(time.Second))
				if !quiet || t.Sub(now) < left {
					return due, false, fmt.Sprintf("waits until %s has been idle %d min", platform.The(), tr.IdleMin)
				}
			}
		}
	}
	end := t.Add(j.Est())
	for _, b := range blocks {
		if b.Start.Before(end) && b.End.After(t) {
			if !b.Start.After(t) {
				return due, false, fmt.Sprintf("your time (%s) until %s", label(b), clock(b.End))
			}
			return due, false, fmt.Sprintf("would run into your time (%s) at %s", label(b), clock(b.Start))
		}
	}
	return due, true, ""
}

// dueAt is when the job becomes due, with the trigger that makes it so.
func dueAt(j *model.Job, now time.Time) (time.Time, string) {
	if j.State == model.StatePaused {
		return j.PausedAt, "resuming after a pause"
	}
	var best time.Time
	var why string
	hasStart := false
	base := j.CreatedAt
	if !j.LastDoneAt.IsZero() {
		base = j.LastDoneAt
	}
	for _, tr := range j.Triggers {
		switch tr.Kind {
		case model.TriggerAt:
			hasStart = true
			if j.Runs > 0 { // a one-off time is used once
				continue
			}
			if best.IsZero() || tr.At.Before(best) {
				best, why = tr.At, "set for "+clockDay(tr.At, now)
			}
		case model.TriggerCron:
			hasStart = true
			e, err := cronexpr.Parse(tr.Cron)
			if err != nil {
				continue
			}
			n := e.Next(base)
			if !n.IsZero() && (best.IsZero() || n.Before(best)) {
				best, why = n, "cron "+tr.Cron
			}
		}
	}
	if !hasStart {
		return j.CreatedAt, "announced"
	}
	if best.IsZero() {
		return best, "no trigger left to fire"
	}
	return best, why
}

func inWindow(tr model.Trigger, t time.Time) bool {
	from, err1 := hm(tr.From)
	to, err2 := hm(tr.To)
	if err1 != nil || err2 != nil {
		return true
	}
	lt := t.Local()
	mins := lt.Hour()*60 + lt.Minute()
	dayOK := func(wd time.Weekday) bool {
		if len(tr.Days) == 0 {
			return true
		}
		for _, d := range tr.Days {
			if time.Weekday(d) == wd {
				return true
			}
		}
		return false
	}
	if from <= to {
		return mins >= from && mins < to && dayOK(lt.Weekday())
	}
	// crosses midnight: the window opened today, or yesterday
	if mins >= from {
		return dayOK(lt.Weekday())
	}
	if mins < to {
		return dayOK(lt.AddDate(0, 0, -1).Weekday())
	}
	return false
}

func hm(s string) (int, error) {
	t, err := time.Parse("15:04", s)
	if err != nil {
		return 0, err
	}
	return t.Hour()*60 + t.Minute(), nil
}

// reservation is a higher job's claim on what it needs once its named
// resource is free.
type reservation struct {
	job  *model.Job
	need res
	from time.Time
}

// spare is what is left at t for jobs below the reservations: the runs still
// going then, and the share of each reservation due by then, are taken off.
func spare(total res, occ []occupant, reserved []reservation, t time.Time) res {
	for _, o := range occ {
		if o.end.After(t) {
			total = total.sub(o.need)
		}
	}
	for _, r := range reserved {
		if !r.from.After(t) {
			total = total.sub(r.need)
		}
	}
	return total
}

// holders lists who has each named resource: the runs going on, and frozen
// jobs that have not been given their next turn.
func holders(holding []occupant, stopped []*model.Job, placed map[*model.Job]bool) map[string][]*model.Job {
	out := map[string][]*model.Job{}
	for _, o := range holding {
		for _, name := range o.job.Needs {
			out[name] = append(out[name], o.job)
		}
	}
	for _, j := range stopped {
		if !placed[j] {
			for _, name := range j.Needs {
				out[name] = append(out[name], j)
			}
		}
	}
	return out
}

// others leaves j out of a list of holders: a frozen job already has its own.
func others(list []*model.Job, j *model.Job) []*model.Job {
	return slices.DeleteFunc(slices.Clone(list), func(h *model.Job) bool { return h.ID == j.ID })
}

// busyName is the first resource j needs that others fill, or "".
func busyName(names map[string][]*model.Job, j *model.Job, set model.Settings) string {
	for _, name := range j.Needs {
		if len(others(names[name], j)) >= set.Capacity(name) {
			return name
		}
	}
	return ""
}

// waitingFor says why a named resource is not free: someone has it, or a job
// ahead in the queue takes it first.
func waitingFor(name string, list []*model.Job) string {
	if len(list) == 0 {
		return "waiting for " + name
	}
	who := list[0].Name
	if len(list) > 1 {
		who = fmt.Sprintf("%s and %d more", who, len(list)-1)
	}
	if list[0].State == model.StateWaiting {
		return fmt.Sprintf("waiting for %s: %s is ahead in the queue", name, who)
	}
	return fmt.Sprintf("waiting for %s, held by %s", name, who)
}

// whenFits is the earliest time from t on when j fits, hardware and named
// resources both, given the occupants' ends.
func whenFits(j *model.Job, n res, total res, occ []occupant, stopped []*model.Job, placed map[*model.Job]bool, set model.Settings, t time.Time) time.Time {
	var ends []time.Time
	for _, o := range occ {
		if o.end.After(t) {
			ends = append(ends, o.end)
		}
	}
	sort.Slice(ends, func(a, b int) bool { return ends[a].Before(ends[b]) })
	for _, e := range ends {
		used := res{}
		var holding []occupant
		for _, o := range occ {
			if o.end.After(e) && !o.start.After(e) {
				used = used.add(o.need)
				holding = append(holding, o)
			}
		}
		if total.sub(used).fits(n) && busyName(holders(holding, stopped, placed), j, set) == "" {
			return e
		}
	}
	return t.Add(Horizon)
}

// preempt asks the lowest-priority running jobs to wrap up when a
// higher-priority job is due now, has waited long enough, and would fit
// once they stop.
func preempt(out *Result, jobs []*model.Job, occ []occupant, now time.Time, total, external res, set model.Settings) {
	var running []*model.Job
	for _, j := range jobs {
		if j.State == model.StateRunning && j.Kind != model.KindNoticed { // those cannot be asked
			running = append(running, j)
		}
	}
	sort.Slice(running, func(a, b int) bool { return running[a].Priority < running[b].Priority })
	var hungry []*model.Job
	for _, j := range jobs {
		d := out.Decisions[j.ID]
		if j.State != model.StateWaiting || d.Verdict != Wait || !strings.HasPrefix(d.Reason, "needs ") {
			continue
		}
		due, _ := dueAt(j, now)
		if now.Sub(due) >= time.Duration(set.PreemptWaitMin)*time.Minute {
			hungry = append(hungry, j)
		}
	}
	sort.Slice(hungry, func(a, b int) bool { return hungry[a].Priority > hungry[b].Priority })
	asked := map[int64]bool{}
	for _, h := range hungry {
		used := external
		for _, r := range running {
			if !asked[r.ID] {
				used = used.add(need(r))
			}
		}
		var victims []*model.Job
		for _, r := range running {
			if total.sub(used).fits(need(h)) {
				break
			}
			if asked[r.ID] || r.Priority >= h.Priority {
				continue
			}
			victims = append(victims, r)
			used = used.sub(need(r))
		}
		if !total.sub(used).fits(need(h)) {
			continue // stopping lower jobs would not be enough
		}
		// The deadline is fixed from when the waiting job became hungry, so it
		// does not move later each time the plan is worked out again. A job
		// that started after that still gets the full notice.
		notice := time.Duration(set.WrapUpMin) * time.Minute
		due, _ := dueAt(h, now)
		hungrySince := due.Add(time.Duration(set.PreemptWaitMin) * time.Minute)
		var by time.Time
		for _, v := range victims {
			asked[v.ID] = true
			vby := hungrySince.Add(notice)
			if s := v.StartedAt.Add(notice); s.After(vby) {
				vby = s
			}
			if vby.After(by) {
				by = vby
			}
		}
		for _, v := range victims {
			cur := out.Decisions[v.ID]
			if cur.Verdict == Pause || (cur.Verdict == WrapUp && cur.Until.Before(by)) {
				continue
			}
			out.Decisions[v.ID] = Decision{JobID: v.ID, Verdict: WrapUp, Until: by,
				Reason: fmt.Sprintf("%s (%s priority) is waiting for room", h.Name, h.Priority)}
		}
		d := out.Decisions[h.ID]
		d.Until = by
		d.Reason += "; lower-priority jobs were asked to wrap up by " + clock(by)
		out.Decisions[h.ID] = d
	}
}

// limits projects each tool's usage-limit spend and marks runs at risk.
// This only ever warns; it never changes a decision.
func limits(st State, out *Result, jobs []*model.Job) []LimitOutlook {
	byID := map[int64]*model.Job{}
	for _, j := range jobs {
		byID[j.ID] = j
	}
	latest := map[string]model.UsageReading{}
	for _, r := range st.Usage {
		if cur, ok := latest[r.Tool]; !ok || r.At.After(cur.At) {
			latest[r.Tool] = r
		}
	}
	tools := map[string]bool{}
	for t := range latest {
		tools[t] = true
	}
	for _, j := range jobs {
		for _, u := range j.Usage {
			tools[u.Tool] = true
		}
	}
	var names []string
	for t := range tools {
		names = append(names, t)
	}
	sort.Strings(names)

	var outl []LimitOutlook
	for _, tool := range names {
		r := latest[tool]
		window := time.Duration(st.Settings.LimitWindows[tool] * float64(time.Hour))
		if window == 0 {
			window = 5 * time.Hour
		}
		reset := r.ResetsAt
		if !reset.IsZero() && reset.Before(st.Now) {
			r = model.UsageReading{Tool: tool} // that window has ended
			reset = time.Time{}
		}
		if reset.IsZero() {
			reset = st.Now.Add(window)
		}
		lo := LimitOutlook{Tool: tool, Pct: r.Pct, ResetsAt: r.ResetsAt, ReadAt: r.At}
		est := func(j *model.Job) float64 {
			for _, u := range j.Usage {
				if u.Tool == tool {
					return u.Pct
				}
			}
			return 0
		}
		// Jobs that started after the reading count already.
		for _, j := range jobs {
			if j.State == model.StateRunning && j.StartedAt.After(r.At) && !r.At.IsZero() {
				lo.Pct += est(j)
			}
		}
		lo.Projected = lo.Pct
		for i := range out.Runs {
			run := &out.Runs[i]
			j := byID[run.JobID]
			e := est(j)
			if run.Running || e == 0 || !run.Start.Before(reset) {
				continue
			}
			lo.Projected += e
			if lo.Projected > 100 {
				run.AtRisk = true
				lo.AtRisk = append(lo.AtRisk, j.ID)
				d := out.Decisions[j.ID]
				d.AtRisk = fmt.Sprintf("%s usage may run out: %.0f%% used, about %.0f%% with this job", tool, lo.Projected-e, lo.Projected)
				out.Decisions[j.ID] = d
			}
		}
		// A running job that may not finish within the limit.
		for _, j := range jobs {
			if j.State == model.StateRunning && est(j) > 0 && lo.Pct > 100 {
				d := out.Decisions[j.ID]
				d.AtRisk = fmt.Sprintf("%s usage may run out before this job finishes (about %.0f%% by the estimates)", tool, lo.Pct)
				out.Decisions[j.ID] = d
				lo.AtRisk = append(lo.AtRisk, j.ID)
			}
		}
		outl = append(outl, lo)
	}
	return outl
}

func clock(t time.Time) string { return t.Local().Format("15:04") }

func clockDay(t, now time.Time) string {
	lt, ln := t.Local(), now.Local()
	if lt.YearDay() == ln.YearDay() && lt.Year() == ln.Year() {
		return lt.Format("15:04")
	}
	if lt.Sub(ln) < 6*24*time.Hour && lt.After(ln) {
		return lt.Format("Mon 15:04")
	}
	return lt.Format("Mon 2 Jan 15:04")
}

// Moved compares two plans and lists waiting jobs whose expected start moved later.
func Moved(before, after Result) map[int64][2]time.Time {
	out := map[int64][2]time.Time{}
	for id, b := range before.Decisions {
		a, ok := after.Decisions[id]
		if !ok || (b.Verdict != Go && b.Verdict != Wait) {
			continue
		}
		bs := b.Until
		if b.Verdict == Go {
			bs = before.Now
		}
		as := a.Until
		if a.Verdict == Go {
			as = after.Now
		}
		if as.IsZero() || as.After(bs.Add(time.Minute)) {
			out[id] = [2]time.Time{bs, as}
		}
	}
	return out
}
