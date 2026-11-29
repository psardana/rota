package enforce

import (
	"encoding/json"
	"fmt"
	"strings"
	"time"
)

// Session events the daemon understands, whatever tool sends them.
const (
	EventStart = "start" // the session started or was resumed
	EventPre   = "pre"   // before a shell command
	EventPost  = "post"  // after a tool call
	EventStop  = "stop"  // the agent finished its turn
	EventEnd   = "end"   // the session ended
)

// SessionEvent is what a hook tells the daemon.
type SessionEvent struct {
	Tool       string `json:"tool"`
	Session    string `json:"session"`
	Dir        string `json:"dir"`
	Event      string `json:"event"`
	Source     string `json:"source,omitempty"`  // for start: startup, resume, …
	Command    string `json:"command,omitempty"` // for pre
	AgentPID   int    `json:"agentPid,omitempty"`
	Path       string `json:"path,omitempty"`
	Background bool   `json:"background,omitempty"` // the command was started in the background
	TimeoutMs  int    `json:"timeoutMs,omitempty"`  // the tool's own time limit for the command
}

// Route actions for a command.
const (
	ActPass  = "pass"  // run it as it is
	ActRoute = "route" // run it through Rota's queue
	ActDeny  = "deny"  // do not run it now
)

// SessionReply is the daemon's answer.
type SessionReply struct {
	JobID   int64  `json:"jobId"`
	Action  string `json:"action,omitempty"`
	Reason  string `json:"reason,omitempty"`  // for deny, shown to the agent
	Context string `json:"context,omitempty"` // added to the agent's context
	Route   *Route `json:"route,omitempty"`
}

// Route is how to send one command through Rota.
type Route struct {
	Name   string  `json:"name"`
	EstMin int     `json:"estMin"`
	CPU    float64 `json:"cpu"`
	RAMGB  float64 `json:"ramGB"`
	Parent int64   `json:"parent"`
	Tool   string  `json:"tool"`
}

// FollowFor is how long a routed command should wait and show output
// before handing back, so the tool's own time limit never cuts it off.
// Zero means until it ends.
func FollowFor(timeoutMs int, background bool) time.Duration {
	if background {
		return 0
	}
	t := time.Duration(timeoutMs) * time.Millisecond
	if t <= 0 {
		t = 2 * time.Minute
	}
	t -= 15 * time.Second
	if t < 30*time.Second {
		t = 30 * time.Second
	}
	return t
}

// RoutedCommand is the command line that replaces a heavy one.
func RoutedCommand(rota string, r Route, command string, follow time.Duration) string {
	args := []string{rota, "run", "--enforce",
		"--name", r.Name, "--tool", r.Tool,
		"--est", fmt.Sprintf("%dm", max(r.EstMin, 1)),
		"--cpu", trimFloat(r.CPU), "--ram", trimFloat(r.RAMGB),
		"--follow-for", follow.String()}
	if r.Parent > 0 {
		args = append(args, "--parent", fmt.Sprint(r.Parent))
	}
	args = append(args, "--", command)
	return ShellJoin(args)
}

func trimFloat(f float64) string {
	s := fmt.Sprintf("%.1f", f)
	return strings.TrimSuffix(s, ".0")
}

// ClaudeInput is the part of a Claude Code hook's input Rota reads.
type ClaudeInput struct {
	SessionID string         `json:"session_id"`
	Cwd       string         `json:"cwd"`
	Event     string         `json:"hook_event_name"`
	Source    string         `json:"source"`
	ToolName  string         `json:"tool_name"`
	ToolInput map[string]any `json:"tool_input"`
}

// ClaudeEvent turns a Claude Code hook input into a session event. ok is
// false for calls Rota has nothing to do with.
func ClaudeEvent(in ClaudeInput) (SessionEvent, bool) {
	ev := SessionEvent{Tool: "claude", Session: in.SessionID, Dir: in.Cwd, Source: in.Source}
	switch in.Event {
	case "SessionStart":
		ev.Event = EventStart
	case "PreToolUse":
		if in.ToolName != "Bash" {
			return ev, false
		}
		ev.Event = EventPre
		ev.Command, _ = in.ToolInput["command"].(string)
		ev.Background, _ = in.ToolInput["run_in_background"].(bool)
		if t, ok := in.ToolInput["timeout"].(float64); ok {
			ev.TimeoutMs = int(t)
		}
	case "PostToolUse":
		ev.Event = EventPost
	case "Stop":
		ev.Event = EventStop
	case "SessionEnd":
		ev.Event = EventEnd
	default:
		return ev, false
	}
	return ev, ev.Session != ""
}

// ClaudeOutput is what the hook prints for Claude Code. It returns nil when
// there is nothing to say, so the tool carries on as usual.
//
// A rerouted command keeps the normal permission flow: the hook never
// approves anything by itself unless decision is "ask", which makes Claude
// Code show the rewritten command to the person first.
func ClaudeOutput(in ClaudeInput, r SessionReply, routed string, decision string) []byte {
	out := map[string]any{}
	hso := map[string]any{"hookEventName": in.Event}
	switch in.Event {
	case "PreToolUse":
		switch r.Action {
		case ActDeny:
			hso["permissionDecision"] = "deny"
			hso["permissionDecisionReason"] = r.Reason
		case ActRoute:
			input := map[string]any{}
			for k, v := range in.ToolInput {
				input[k] = v
			}
			input["command"] = routed
			hso["updatedInput"] = input
			if decision == "ask" {
				hso["permissionDecision"] = "ask"
				hso["permissionDecisionReason"] = "Rota runs this heavy command through its queue."
			}
		}
		if r.Context != "" {
			hso["additionalContext"] = r.Context
		}
		if len(hso) == 1 {
			return nil
		}
	case "SessionStart", "PostToolUse":
		if r.Context == "" {
			return nil
		}
		hso["additionalContext"] = r.Context
	default:
		return nil
	}
	out["hookSpecificOutput"] = hso
	b, _ := json.Marshal(out)
	return b
}

// ResumeCommand is the command that continues a tool's session headlessly.
// Only Claude Code's is built in so far; other tools give their own.
func ResumeCommand(tool, session, note string) string {
	switch tool {
	case "claude":
		return ShellJoin([]string{"claude", "--resume", session, "-p", note})
	}
	return ""
}
