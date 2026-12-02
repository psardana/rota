// Package enforce is Rota's optional enforcer mode. Rota stays a gatekeeper
// by default; a plain command that opts in with --enforce runs through a
// backend that can really start, pause, resume and kill it. pueue is the
// first backend. Live agent sessions are never frozen: they report through
// hooks, get a cooperative wrap-up, and the backstop here only ever stops
// their heavy child processes, never the agent itself.
package enforce

import (
	"errors"
	"fmt"
	"runtime"
	"strings"
)

// Task states a backend reports.
const (
	TaskStashed = "stashed" // added, not yet allowed to start
	TaskQueued  = "queued"  // allowed, waiting for a free slot in its group
	TaskRunning = "running"
	TaskPaused  = "paused"
	TaskDone    = "done"
)

// Task is one task as the backend sees it.
type Task struct {
	ID     int64
	Status string
	OK     bool // for done tasks: it succeeded
	Exit   int  // for done tasks: its exit status, when known
	Result string
}

// Spec is a command to hand to a backend.
type Spec struct {
	Command string   // one shell command line
	Dir     string   // working folder
	Label   string   // shown in the backend's own list
	Group   string   // the backend's queue or group
	Env     []string // extra variables, KEY=VALUE; the caller's own environment is passed as well
}

// Backend really runs commands. Every method returns ErrMissing when the
// backend's tools are not installed.
type Backend interface {
	Name() string
	// Check says whether the backend is installed and its daemon answers.
	Check() error
	// Add holds a command without starting it, and returns the task id.
	Add(Spec) (int64, error)
	// Start lets a held task run as soon as its group has room.
	Start(id int64) error
	// Pause stops a running task where it is. It keeps its memory.
	Pause(id int64) error
	// Resume continues a paused task.
	Resume(id int64) error
	// Kill ends a task with the given signal (TERM if empty).
	Kill(id int64, signal string) error
	// Tasks lists the tasks the backend knows.
	Tasks() (map[int64]Task, error)
	// Log returns a task's output so far.
	Log(id int64) ([]byte, error)
	// EnsureGroup creates the group if needed and sets its parallel limit.
	EnsureGroup(name string, parallel int) error
}

// ErrMissing is returned when the backend is not installed.
var ErrMissing = errors.New("enforcer mode needs pueue, which is not installed or not running. " +
	pueueInstallHint(runtime.GOOS) + " " +
	"Without --enforce, Rota still answers as a gatekeeper.")

// pueueInstallHint says how to install and start pueue on this system.
func pueueInstallHint(goos string) string {
	switch goos {
	case "darwin":
		return "Install it with: brew install pueue && brew services start pueue."
	case "linux":
		return "Install pueue with your package manager (or cargo install pueue), " +
			"then start it with: systemctl --user enable --now pueued."
	}
	return "Install pueue (cargo install pueue) and start its daemon, pueued."
}

// ShellQuote quotes s for a POSIX shell.
func ShellQuote(s string) string {
	if s == "" {
		return "''"
	}
	safe := true
	for _, r := range s {
		if !(r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' || strings.ContainsRune("-_./=:@%+,", r)) {
			safe = false
			break
		}
	}
	if safe {
		return s
	}
	return "'" + strings.ReplaceAll(s, "'", `'"'"'`) + "'"
}

// ShellJoin quotes each argument and joins them into one command line.
func ShellJoin(args []string) string {
	q := make([]string, len(args))
	for i, a := range args {
		q[i] = ShellQuote(a)
	}
	return strings.Join(q, " ")
}

// Wrapped is the command line a backend runs for job id: the shim records
// the process id and group, so pause and kill can be checked, then becomes
// the job's command.
func Wrapped(rota string, jobID int64, command string) string {
	return fmt.Sprintf("%s shim %d -- /bin/sh -c %s", ShellQuote(rota), jobID, ShellQuote(command))
}
