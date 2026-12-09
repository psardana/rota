package main

// rota mcp: a Model Context Protocol server on stdin and stdout, so any agent
// tool that speaks MCP (Claude Code, Codex, OpenCode, Gemini CLI and others)
// can announce, ask, check in and finish jobs without shell scripting.
//
// Each tool runs the matching rota command as a child process, so the MCP
// answers and the CLI answers can never drift apart.

import (
	"bufio"
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"strconv"
	"strings"
)

const mcpProtocol = "2025-06-18"

const mcpInstructions = `Rota shares this machine between coding agents, scripts and the person who owns it.
Before heavy work (browser or UI tests, renders, video or audio work, model runs, benchmarks,
large migrations, long agent runs), call rota_announce and start only when the answer is GO.
On WAIT, do something light and call rota_ask again after the time given (or every few minutes).
While the work runs, call rota_checkin every few minutes. On WRAP UP or PAUSE, stop at a safe
point and call rota_done with result "paused". When finished, call rota_done.
Ordinary builds and unit tests are not heavy. The owner's blocked time always wins: never work
around an answer, and never change the owner's blocks or priorities.`

type mcpTool struct {
	Name        string         `json:"name"`
	Description string         `json:"description"`
	InputSchema map[string]any `json:"inputSchema"`
	// build turns the call's arguments into rota command-line arguments.
	build func(a mcpArgs) ([]string, error) `json:"-"`
}

type mcpArgs map[string]any

func (a mcpArgs) str(k string) string {
	switch v := a[k].(type) {
	case string:
		return strings.TrimSpace(v)
	case float64:
		return strconv.FormatFloat(v, 'f', -1, 64)
	}
	return ""
}

func (a mcpArgs) id() (string, error) {
	s := strings.TrimPrefix(a.str("id"), "#")
	if _, err := strconv.ParseInt(s, 10, 64); err != nil || s == "" {
		return "", errors.New("id must be the job's number, as rota_announce returned it")
	}
	return s, nil
}

// flags appends --name value for each argument that was given.
func (a mcpArgs) flags(out []string, keys ...string) []string {
	for _, k := range keys {
		if v := a.str(k); v != "" {
			out = append(out, "--"+k, v)
		}
	}
	return out
}

func (a mcpArgs) list(out []string, key, flag string) []string {
	switch v := a[key].(type) {
	case []any:
		for _, x := range v {
			if s, ok := x.(string); ok && strings.TrimSpace(s) != "" {
				out = append(out, "--"+flag, strings.TrimSpace(s))
			}
		}
	case string:
		if strings.TrimSpace(v) != "" {
			out = append(out, "--"+flag, strings.TrimSpace(v))
		}
	}
	return out
}

func prop(typ, desc string) map[string]any { return map[string]any{"type": typ, "description": desc} }

func schema(required []string, props map[string]any) map[string]any {
	s := map[string]any{"type": "object", "properties": props, "additionalProperties": false}
	if len(required) > 0 {
		s["required"] = required
	}
	return s
}

var jobProps = map[string]any{
	"name":     prop("string", `What the job is, starting with the project, e.g. "web-app: e2e suite".`),
	"project":  prop("string", "The project it belongs to. Defaults to the folder's name."),
	"dir":      prop("string", "The repo folder, as an absolute path."),
	"tool":     map[string]any{"type": "string", "enum": []string{"claude", "codex", "opencode", "gemini", "script"}, "description": "Which agent tool runs it."},
	"detail":   prop("string", "The command or prompt, shown on the dashboard."),
	"priority": map[string]any{"type": "string", "enum": []string{"low", "normal", "high", "urgent"}},
	"est":      prop("string", "Expected run time, e.g. 45m or 2h."),
	"cpu":      prop("number", "CPU cores it expects to use."),
	"ram":      prop("number", "Memory in GB."),
	"gpu":      prop("number", "Percent of the GPU."),
	"needs":    map[string]any{"type": "array", "items": map[string]any{"type": "string"}, "description": `Named resources it must have to itself while running, e.g. ["release-login", "port:5432"].`},
	"pid":      prop("integer", "The process that does the work, if it already runs. The job then ends when that process does, also if it crashes. Not your shell: that ends with each command."),
	"pgid":     prop("integer", "The process group that does the work, instead of pid. The job then ends only when every process in the group has, also children left running in the background. Simpler: run the command with `rota hold --name NAME --est 40m -- COMMAND`, which puts it in a group of its own."),
	"usage":    map[string]any{"type": "array", "items": map[string]any{"type": "string"}, "description": `Expected usage-limit spend per tool, e.g. ["claude:20"]. Only ever a warning.`},
}

func withProps(extra map[string]any) map[string]any {
	m := map[string]any{}
	for k, v := range jobProps {
		m[k] = v
	}
	delete(m, "pid") // a booking outlives whoever makes it
	delete(m, "pgid")
	for k, v := range extra {
		m[k] = v
	}
	return m
}

func jobFlags(a mcpArgs, out []string) []string {
	out = a.flags(out, "name", "project", "dir", "tool", "detail", "priority", "est", "cpu", "ram", "gpu", "pid", "pgid")
	out = a.list(out, "needs", "needs")
	return a.list(out, "usage", "usage")
}

var mcpTools = []mcpTool{
	{
		Name:        "rota_status",
		Description: "The machine's load now, how many jobs run and wait, the owner's next blocked time and any usage warnings.",
		InputSchema: schema(nil, map[string]any{}),
		build:       func(mcpArgs) ([]string, error) { return []string{"status"}, nil },
	},
	{
		Name:        "rota_announce",
		Description: "Announce a heavy job and ask whether it may start. Returns the job id and GO or WAIT. Start only on GO.",
		InputSchema: schema([]string{"name", "est"}, jobProps),
		build: func(a mcpArgs) ([]string, error) {
			if a.str("name") == "" {
				return nil, errors.New("name is required")
			}
			return jobFlags(a, []string{"add", "--ask"}), nil
		},
	},
	{
		Name:        "rota_ask",
		Description: "Ask again whether an announced job may start: GO or WAIT (with a time to ask again). Never blocks.",
		InputSchema: schema([]string{"id"}, map[string]any{"id": prop("integer", "The job id.")}),
		build: func(a mcpArgs) ([]string, error) {
			id, err := a.id()
			return []string{"ask", id}, err
		},
	},
	{
		Name:        "rota_checkin",
		Description: "Call every few minutes while a job runs. CONTINUE, WRAP UP by a time, or PAUSE now. Give pid (one process) or pgid (a whole process group) once the work runs on its own, so its slot is freed the moment that work ends.",
		InputSchema: schema([]string{"id"}, map[string]any{"id": prop("integer", "The job id."), "pid": jobProps["pid"], "pgid": jobProps["pgid"]}),
		build: func(a mcpArgs) ([]string, error) {
			id, err := a.id()
			return a.flags([]string{"checkin", id}, "pid", "pgid"), err
		},
	},
	{
		Name:        "rota_done",
		Description: `Report that a job has stopped, so Rota frees the CPU, memory and GPU it declared. Call it once when the work ends, including after stopping early on a WRAP UP or PAUSE answer. result: "ok" (finished; the default), "failed", or "paused" (stopped at a safe point; call rota_ask with the same id later to continue). Returns the job's new state, and for a repeating booked job its next run.`,
		InputSchema: schema([]string{"id"}, map[string]any{
			"id":     prop("integer", "The job id."),
			"result": map[string]any{"type": "string", "enum": []string{"ok", "failed", "paused"}, "description": `How the job ended: "ok", "failed" or "paused". Default "ok".`},
			"note":   prop("string", "A short note for the feed, e.g. why it failed or where it stopped."),
		}),
		build: func(a mcpArgs) ([]string, error) {
			id, err := a.id()
			out := []string{"done", id}
			switch a.str("result") {
			case "", "ok":
			case "failed":
				out = append(out, "--failed")
			case "paused":
				out = append(out, "--paused")
			default:
				return nil, errors.New(`result must be "ok", "failed" or "paused"`)
			}
			return a.flags(out, "note"), err
		},
	},
	{
		Name:        "rota_book",
		Description: "Book known work into the project's week plan: once (at) or repeating (cron). Rota moves it to the nearest free slot if the time is taken, and says where.",
		InputSchema: schema([]string{"name", "est"}, withProps(map[string]any{
			"at":   prop("string", `Start time: "tue 22:00", "tomorrow 09:00", "2026-12-01 09:00" or "+2h".`),
			"cron": prop("string", `A cron schedule for repeating work, e.g. "0 2 * * *".`),
		})),
		build: func(a mcpArgs) ([]string, error) {
			if a.str("at") == "" && a.str("cron") == "" {
				return nil, errors.New("give either at or cron")
			}
			return a.flags(jobFlags(a, []string{"book"}), "at", "cron"), nil
		},
	},
	{
		Name:        "rota_week",
		Description: "Read-only view of the week plan. For each project: how many jobs it booked for the next 7 days, their total hours, any warning, and each run's start and end time; then the unplanned (ad hoc) jobs still waiting or running. Use it before rota_book to find a free time, or to check what a project already has planned.",
		InputSchema: schema(nil, map[string]any{"project": prop("string", "Show only this project.")}),
		build:       func(a mcpArgs) ([]string, error) { return a.flags([]string{"week"}, "project"), nil },
	},
	{
		Name:        "rota_cancel",
		Description: "Take a job off the list, e.g. one announced by mistake.",
		InputSchema: schema([]string{"id"}, map[string]any{"id": prop("integer", "The job id.")}),
		build: func(a mcpArgs) ([]string, error) {
			id, err := a.id()
			return []string{"cancel", id}, err
		},
	},
}

// verdictPrefix puts the answer first, in words an agent can't misread.
func verdictPrefix(code int) string {
	switch code {
	case exitGo:
		return ""
	case exitWrapUp:
		return "WRAP UP: stop at a safe point by the time below, then call rota_done with result \"paused\".\n"
	case exitPause:
		return "PAUSE: stop at the next safe point, then call rota_done with result \"paused\".\n"
	case exitWait:
		return "WAIT: do not start the heavy work yet. Ask again with rota_ask after the time below.\n"
	case exitDown:
		return "Rota is not running, so nothing is coordinated. Tell the user; don't start heavy work without their say.\n"
	}
	return ""
}

func runRota(args []string) (string, int) {
	cmd := exec.Command(rotaBin(), args...)
	cmd.Env = append(os.Environ(), fmt.Sprintf("%s=%d", agentEnv, os.Getppid()))
	var out bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &out
	err := cmd.Run()
	code := 0
	if err != nil {
		var ee *exec.ExitError
		if !errors.As(err, &ee) {
			return err.Error(), exitErr
		}
		code = ee.ExitCode()
	}
	return strings.TrimSpace(out.String()), code
}

func callTool(name string, args mcpArgs) (string, bool) {
	for _, t := range mcpTools {
		if t.Name != name {
			continue
		}
		argv, err := t.build(args)
		if err != nil {
			return err.Error(), true
		}
		text, code := runRota(argv)
		if (argv[0] == "add" || argv[0] == "ask") && code == exitGo {
			text = "GO: start now.\n" + text
		} else if argv[0] == "checkin" && code == exitGo {
			text = "CONTINUE.\n" + text
		} else {
			text = verdictPrefix(code) + text
		}
		isErr := code != exitGo && code != exitWait && code != exitWrapUp && code != exitPause
		return text, isErr
	}
	return "unknown tool " + name, true
}

type rpcMsg struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id,omitempty"`
	Method  string          `json:"method,omitempty"`
	Params  json.RawMessage `json:"params,omitempty"`
}

type rpcError struct {
	Code    int    `json:"code"`
	Message string `json:"message"`
}

func cmdMCP(args []string) int {
	if len(args) > 0 {
		fmt.Fprintln(os.Stderr, "rota mcp takes no options. Register it with your agent tool, e.g.: claude mcp add rota -- rota mcp")
		return exitUsage
	}
	return serveMCP(os.Stdin, os.Stdout)
}

func serveMCP(in io.Reader, out io.Writer) int {
	sc := bufio.NewScanner(in)
	sc.Buffer(make([]byte, 64*1024), 4<<20)
	enc := json.NewEncoder(out)
	send := func(id json.RawMessage, result any, e *rpcError) {
		m := map[string]any{"jsonrpc": "2.0", "id": id}
		if e != nil {
			m["error"] = e
		} else {
			m["result"] = result
		}
		_ = enc.Encode(m)
	}
	for sc.Scan() {
		line := bytes.TrimSpace(sc.Bytes())
		if len(line) == 0 {
			continue
		}
		var m rpcMsg
		if err := json.Unmarshal(line, &m); err != nil {
			send(json.RawMessage("null"), nil, &rpcError{-32700, "parse error"})
			continue
		}
		if len(m.ID) == 0 || m.Method == "" {
			continue // a notification or a response: nothing to answer
		}
		switch m.Method {
		case "initialize":
			var p struct {
				ProtocolVersion string `json:"protocolVersion"`
			}
			_ = json.Unmarshal(m.Params, &p)
			pv := p.ProtocolVersion
			if pv == "" {
				pv = mcpProtocol
			}
			send(m.ID, map[string]any{
				"protocolVersion": pv,
				"capabilities":    map[string]any{"tools": map[string]any{}},
				"serverInfo":      map[string]any{"name": "rota", "version": version},
				"instructions":    mcpInstructions,
			}, nil)
		case "ping":
			send(m.ID, map[string]any{}, nil)
		case "tools/list":
			send(m.ID, map[string]any{"tools": mcpTools}, nil)
		case "tools/call":
			var p struct {
				Name      string  `json:"name"`
				Arguments mcpArgs `json:"arguments"`
			}
			if err := json.Unmarshal(m.Params, &p); err != nil {
				send(m.ID, nil, &rpcError{-32602, "invalid params"})
				continue
			}
			text, isErr := callTool(p.Name, p.Arguments)
			send(m.ID, map[string]any{
				"content": []any{map[string]any{"type": "text", "text": text}},
				"isError": isErr,
			}, nil)
		default:
			send(m.ID, nil, &rpcError{-32601, "method not found: " + m.Method})
		}
	}
	return 0
}
