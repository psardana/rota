// Package model holds the types shared by the gatekeeper, the store, the API and the CLI.
package model

import (
	"fmt"
	"strings"
	"time"
)

// Priority orders jobs that compete for the machine. Higher goes first.
type Priority int

const (
	Low Priority = iota
	Normal
	High
	Urgent
)

var priorityNames = []string{"low", "normal", "high", "urgent"}

func (p Priority) String() string {
	if p < 0 || int(p) >= len(priorityNames) {
		return fmt.Sprintf("priority(%d)", int(p))
	}
	return priorityNames[p]
}

// ParsePriority accepts a name or a number 0-3.
func ParsePriority(s string) (Priority, error) {
	s = strings.ToLower(strings.TrimSpace(s))
	for i, n := range priorityNames {
		if s == n || s == fmt.Sprint(i) {
			return Priority(i), nil
		}
	}
	return Normal, fmt.Errorf("priority %q: use low, normal, high or urgent", s)
}

// Job states.
const (
	StateWaiting   = "waiting"   // announced, waiting for a go
	StateRunning   = "running"   // got a go and has not said it finished
	StatePaused    = "paused"    // stopped itself after a pause or wrap-up answer; will ask again
	StateDone      = "done"      // a one-off that finished
	StateFailed    = "failed"    // a one-off that reported failure
	StateCancelled = "cancelled" // removed by a person or the agent
	StateLost      = "lost"      // stopped checking in; its share of the machine was released
)

// Trigger kinds. "at" and "cron" say when a job becomes due; "window" and
// "idle" are conditions that must also hold when it starts. A job with no
// "at" or "cron" trigger is due as soon as it is announced.
const (
	TriggerAt     = "at"
	TriggerCron   = "cron"
	TriggerWindow = "window"
	TriggerIdle   = "idle"
)

// Trigger is one rule that says when a job may run.
type Trigger struct {
	Kind    string    `json:"kind"`
	At      time.Time `json:"at,omitempty"`      // at
	Cron    string    `json:"cron,omitempty"`    // cron: five-field expression
	From    string    `json:"from,omitempty"`    // window: "22:00"
	To      string    `json:"to,omitempty"`      // window: "06:00" (may cross midnight)
	Days    []int     `json:"days,omitempty"`    // window: weekdays the window opens on, 0 = Sunday; empty = every day
	IdleMin int       `json:"idleMin,omitempty"` // idle: minutes without keyboard or mouse input
}

func (t Trigger) String() string {
	switch t.Kind {
	case TriggerAt:
		return "at " + t.At.Local().Format("Mon 2 Jan 15:04")
	case TriggerCron:
		return "cron " + t.Cron
	case TriggerWindow:
		s := t.From + "–" + t.To
		if len(t.Days) > 0 {
			var d []string
			for _, x := range t.Days {
				d = append(d, time.Weekday(x).String()[:3])
			}
			s += " " + strings.Join(d, ",")
		}
		return "window " + s
	case TriggerIdle:
		return fmt.Sprintf("when idle %d min", t.IdleMin)
	}
	return t.Kind
}

// UsageEstimate is how much of a tool's usage limit a job expects to spend, in percent.
type UsageEstimate struct {
	Tool string  `json:"tool"`
	Pct  float64 `json:"pct"`
}

// Job is something an agent or script announced to Rota.
type Job struct {
	ID       int64           `json:"id"`
	Name     string          `json:"name"`
	Tool     string          `json:"tool"` // claude, codex, opencode, gemini, script, other
	Kind     string          `json:"kind"` // agent or shell
	Detail   string          `json:"detail,omitempty"`
	Dir      string          `json:"dir,omitempty"`
	Project  string          `json:"project,omitempty"` // defaults to the folder's name
	Planned  bool            `json:"planned"`           // booked ahead as part of the project's week plan
	Priority Priority        `json:"priority"`
	CPU      float64         `json:"cpu"`   // cores
	RAMGB    float64         `json:"ramGB"` // gigabytes
	GPU      float64         `json:"gpu"`   // percent of the GPU
	EstMin   int             `json:"estMin"`
	Usage    []UsageEstimate `json:"usage,omitempty"`
	Needs    []string        `json:"needs,omitempty"` // named resources it holds while it runs
	Triggers []Trigger       `json:"triggers,omitempty"`

	State       string    `json:"state"`
	CreatedAt   time.Time `json:"createdAt"`
	UpdatedAt   time.Time `json:"updatedAt"`
	StartedAt   time.Time `json:"startedAt,omitempty"`
	LastCheckin time.Time `json:"lastCheckin,omitempty"`
	FinishedAt  time.Time `json:"finishedAt,omitempty"`
	LastDoneAt  time.Time `json:"lastDoneAt,omitempty"` // last finished run, for repeating jobs
	PausedAt    time.Time `json:"pausedAt,omitempty"`
	Runs        int       `json:"runs"`
	LastResult  string    `json:"lastResult,omitempty"` // ok, failed, paused, lost

	Enforce *Enforcement `json:"enforce,omitempty"` // set when Rota really controls the job
	Holder  *Holder      `json:"holder,omitempty"`  // the process an announced job lives and dies with
}

// Repeats reports whether the job comes back after it finishes.
func (j *Job) Repeats() bool {
	for _, t := range j.Triggers {
		if t.Kind == TriggerCron {
			return true
		}
	}
	return false
}

// Active reports whether the job still takes part in scheduling.
func (j *Job) Active() bool {
	return j.State == StateWaiting || j.State == StateRunning || j.State == StatePaused
}

// Est is the expected run time, with a default for jobs that gave none.
func (j *Job) Est() time.Duration {
	if j.EstMin <= 0 {
		return 30 * time.Minute
	}
	return time.Duration(j.EstMin) * time.Minute
}

// Project is a repo or line of work whose jobs share the machine.
type Project struct {
	Name      string    `json:"name"`
	Dir       string    `json:"dir,omitempty"`
	CreatedAt time.Time `json:"createdAt"`
}

// Block is time the person keeps the machine for themselves.
type Block struct {
	ID        int64     `json:"id"`
	Label     string    `json:"label"`
	Start     time.Time `json:"start"`
	End       time.Time `json:"end"`
	Weekly    bool      `json:"weekly"`
	CreatedAt time.Time `json:"createdAt"`
}

// Interval is one concrete occurrence of a block.
type Interval struct {
	BlockID int64     `json:"blockId"`
	Label   string    `json:"label"`
	Start   time.Time `json:"start"`
	End     time.Time `json:"end"`
}

// Occurrences lists the block's intervals that overlap [from, to).
func (b Block) Occurrences(from, to time.Time) []Interval {
	var out []Interval
	if !b.Weekly {
		if b.End.After(from) && b.Start.Before(to) {
			out = append(out, Interval{b.ID, b.Label, b.Start, b.End})
		}
		return out
	}
	week := 7 * 24 * time.Hour
	s, e := b.Start, b.End
	if e.Before(from) {
		n := int(from.Sub(e)/week) + 0
		s, e = s.AddDate(0, 0, 7*n), e.AddDate(0, 0, 7*n)
	}
	for ; s.Before(to); s, e = s.AddDate(0, 0, 7), e.AddDate(0, 0, 7) {
		if e.After(from) {
			out = append(out, Interval{b.ID, b.Label, s, e})
		}
	}
	return out
}

// UsageReading is the latest known level of a tool's usage limit.
type UsageReading struct {
	Tool     string    `json:"tool"`
	Pct      float64   `json:"pct"`
	At       time.Time `json:"at"`
	ResetsAt time.Time `json:"resetsAt,omitempty"`
}

// EventNeedsYou is the kind of a feed line the person has to see even though
// it is about a job made by agent hooks.
const EventNeedsYou = "needs-you"

// Event is one line of the activity feed.
type Event struct {
	ID    int64     `json:"id"`
	At    time.Time `json:"at"`
	Level string    `json:"level"` // info or warn
	Kind  string    `json:"kind"`
	JobID int64     `json:"jobId,omitempty"`
	Text  string    `json:"text"`
	Read  bool      `json:"read"`
}

// Machine is a reading of the computer Rota guards.
type Machine struct {
	At          time.Time `json:"at"`
	Model       string    `json:"model"`
	Cores       int       `json:"cores"`
	RAMGB       float64   `json:"ramGB"`
	CPUUsed     float64   `json:"cpuUsed"`   // cores busy, all processes
	RAMUsedGB   float64   `json:"ramUsedGB"` // memory in use (macOS: app + wired + compressed; Linux: total - available)
	GPUPct      float64   `json:"gpuPct"`
	IdleSec     float64   `json:"idleSec"`               // seconds since the last keyboard or mouse input
	IdleUnknown bool      `json:"idleUnknown,omitempty"` // this desktop does not report idle time
}

// Settings are the person's choices for how Rota decides.
type Settings struct {
	CPUShare       float64            `json:"cpuShare"`       // share of the cores jobs may count on, 0-1
	RAMReserveGB   float64            `json:"ramReserveGB"`   // memory always left for the person
	GPUShare       float64            `json:"gpuShare"`       // share of the GPU jobs may count on, 0-1
	CheckinMin     int                `json:"checkinMin"`     // how often running jobs should check in
	LostAfterMin   int                `json:"lostAfterMin"`   // silence after which a running job's share is released
	WrapUpMin      int                `json:"wrapUpMin"`      // notice given before a block or a waiting higher-priority job
	Preempt        bool               `json:"preempt"`        // ask lower-priority running jobs to wrap up for a waiting higher one
	PreemptWaitMin int                `json:"preemptWaitMin"` // how long the higher job waits before that
	Notify         bool               `json:"notify"`         // desktop notifications
	LimitWindows   map[string]float64 `json:"limitWindows"`   // hours in each tool's usage window
	KeepDays       int                `json:"keepDays"`       // finished jobs and activity are deleted after this many days
	Enforce        EnforceSettings    `json:"enforce"`        // enforcer mode
	// Resources is how many jobs may hold a named resource at once. A name
	// that is not listed takes one at a time.
	Resources map[string]int `json:"resources,omitempty"`
}

// Capacity is how many jobs may hold the named resource at once.
func (s Settings) Capacity(name string) int {
	if n := s.Resources[name]; n > 0 {
		return n
	}
	return 1
}

// DefaultSettings are used until the person changes them.
func DefaultSettings() Settings {
	return Settings{
		CPUShare: 0.85, RAMReserveGB: 4, GPUShare: 1,
		CheckinMin: 5, LostAfterMin: 20, WrapUpMin: 15,
		Preempt: true, PreemptWaitMin: 10, Notify: true, KeepDays: 7,
		LimitWindows: map[string]float64{"claude": 5, "codex": 5, "opencode": 5, "gemini": 24},
		Enforce:      DefaultEnforceSettings(),
	}
}

// Tools Rota knows by name. Any other name is accepted as well.
var Tools = []string{"claude", "codex", "opencode", "gemini", "script"}
