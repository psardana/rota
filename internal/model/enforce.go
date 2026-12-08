package model

// Kinds of job besides agent and shell.
const (
	KindSession = "session" // a live agent session that reports through hooks
	KindNoticed = "noticed" // a command of a session that Rota saw using a lot
)

// Enforcement is what Rota keeps about a job it really controls, rather than
// only advises. Plain commands opt in with --enforce and run through a
// backend (pueue); agent sessions report through hooks and are never frozen.
type Enforcement struct {
	Backend string `json:"backend,omitempty"` // "pueue"
	TaskID  int64  `json:"taskId"`            // the backend's task id; -1 before it is queued
	Command string `json:"command,omitempty"` // what runs, for the dashboard
	Frozen  bool   `json:"frozen,omitempty"`  // stopped by Rota: it still holds its memory
	Exit    *int   `json:"exit,omitempty"`    // exit status of the last run
	Log     string `json:"log,omitempty"`     // where the last run's output is kept
	Escapes string `json:"escapes,omitempty"` // why pause or kill may miss part of it

	// The agent session that ran this command, if any.
	ParentJob int64 `json:"parentJob,omitempty"`
	PID       int   `json:"pid,omitempty"` // a noticed command's process

	// Session jobs.
	Session       string `json:"session,omitempty"`       // the tool's session id
	AgentPID      int    `json:"agentPid,omitempty"`      // the agent's own process; never signalled
	Resume        string `json:"resume,omitempty"`        // command that continues the session
	ResumeAuto    bool   `json:"resumeAuto,omitempty"`    // run Resume once the machine is free again
	ResumePending bool   `json:"resumePending,omitempty"` // wrapped up for Rota and waiting to be resumed
	Path          string `json:"path,omitempty"`          // the agent's PATH, so the resume finds its tools
	Told          string `json:"told,omitempty"`          // the last advice the session was given
	Stopped       int    `json:"stopped,omitempty"`       // heavy processes the backstop stopped
}

// FromHooks reports whether an agent's hooks made the job: a live session, or
// a command one of them sent through the queue or was seen running. Nobody booked or announced
// these, so the week plan and the activity feed leave them out. They still
// count for what the machine can take.
func (j *Job) FromHooks() bool {
	return j.Kind == KindSession || j.Enforce != nil && j.Enforce.ParentJob != 0
}

// Queued reports whether the backend holds a task for the job.
func (e *Enforcement) Queued() bool { return e != nil && e.Backend != "" && e.TaskID >= 0 }

// EnforceSettings are the person's choices for enforcer mode.
type EnforceSettings struct {
	Group         string   `json:"group"`         // pueue group for enforced commands
	Parallel      int      `json:"parallel"`      // that group's parallel limit, a backstop to Rota's own plan
	GraceMin      int      `json:"graceMin"`      // how long past its wrap-up time a session gets before the backstop
	HeavyPatterns []string `json:"heavyPatterns"` // commands the hooks send through Rota; empty means the built-in list
	CatchOff      bool     `json:"catchOff"`      // do not queue commands by their name; only notice what they use
	ResumeAuto    bool     `json:"resumeAuto"`    // resume sessions that wrapped up for Rota once the machine is free
	StopCPU       float64  `json:"stopCpu"`       // backstop: a child using this many percent of a core is heavy
	StopRAMGB     float64  `json:"stopRamGB"`     // backstop: or this much memory
}

// DefaultEnforceSettings are used until the person changes them.
func DefaultEnforceSettings() EnforceSettings {
	return EnforceSettings{Group: "heavy", Parallel: 2, GraceMin: 5, ResumeAuto: true, StopCPU: 80, StopRAMGB: 2}
}
