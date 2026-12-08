package main

// Enforcer mode: rota run --enforce, rota logs, the shim that enforced
// commands start through, and the hooks agent sessions report through.

import (
	"bytes"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/psardana/rota/internal/enforce"
	"github.com/psardana/rota/internal/gate"
	"github.com/psardana/rota/internal/model"
	"github.com/psardana/rota/internal/platform"
	"github.com/psardana/rota/internal/server"
)

const enforceUsage = `Enforcer mode (optional; needs pueue):
  rota run --enforce --name NAME [add options] [--detach] [--follow-for 10m] -- COMMAND
                                      Rota holds the command in pueue and really starts,
                                      pauses, resumes or stops it; exits with its status
  rota logs ID [--follow]             the output of an enforced job (kept after it ends)
  rota enforce                        whether pueue is installed and answering
  rota hooks print claude-code        the hook settings for Claude Code
  rota hooks install claude-code [--settings PATH]
  rota hooks uninstall claude-code [--settings PATH]
`

func rotaBin() string {
	if p, err := os.Executable(); err == nil {
		if r, err := filepath.EvalSymlinks(p); err == nil {
			return r
		}
		return p
	}
	return "rota"
}

// ---- rota run ----

func cmdRun(args []string) int {
	fs := flag.NewFlagSet("run", flag.ContinueOnError)
	enforceFlag := fs.Bool("enforce", false, "let Rota really start, pause, resume and stop the command (needs pueue)")
	name := fs.String("name", "", "what the job is")
	project := fs.String("project", "", "the project it belongs to (default: the folder's name)")
	tool := fs.String("tool", "script", "who runs it: claude, codex, opencode, gemini or script")
	dir := fs.String("dir", "", "the folder to run in (default: current folder)")
	prio := fs.String("priority", "normal", "low, normal, high or urgent")
	cpu := fs.Float64("cpu", 1, "CPU cores it expects to use")
	ram := fs.Float64("ram", 1, "memory in GB")
	gpu := fs.Float64("gpu", 0, "percent of the GPU")
	est := fs.String("est", "", "expected run time, e.g. 45m")
	at := fs.String("at", "", "start no earlier than this time")
	idle := fs.String("idle", "", "only when "+platform.The()+" has been idle this long")
	parent := fs.Int64("parent", 0, "the session job that runs this command")
	detach := fs.Bool("detach", false, "queue it and return at once")
	followFor := fs.Duration("follow-for", 0, "show output for at most this long, then hand back (0 = until it ends)")
	var windows, needs multi
	fs.Var(&needs, "needs", "a named resource it holds while running (can repeat)")
	fs.Var(&windows, "window", "only inside this window, e.g. 22:00-06:00 (can repeat)")
	if fs.Parse(args) != nil {
		return exitUsage
	}
	if !*enforceFlag {
		return dieUsage(errors.New("rota run needs --enforce. For gatekeeper mode, announce with rota add and ask with rota wait"))
	}
	cmdArgs := fs.Args()
	if len(cmdArgs) == 0 {
		return dieUsage(errors.New("give the command after --"))
	}
	command := cmdArgs[0]
	if len(cmdArgs) > 1 {
		command = enforce.ShellJoin(cmdArgs)
	}
	backend := &enforce.Pueue{}
	if err := backend.Check(); err != nil {
		fmt.Fprintln(os.Stderr, "rota:", err)
		return exitErr
	}
	var status server.EnforceStatus
	if err := call("GET", "/api/enforce", nil, &status); err != nil {
		return die(err)
	}

	j := model.Job{Name: *name, Tool: *tool, CPU: *cpu, RAMGB: *ram, GPU: *gpu, Project: *project, Needs: needs.names(),
		Enforce: &model.Enforcement{Command: command, ParentJob: *parent}}
	if j.Name == "" {
		j.Name = command
		if len(j.Name) > 80 {
			j.Name = j.Name[:77] + "…"
		}
	}
	var err error
	if j.Priority, err = model.ParsePriority(*prio); err != nil {
		return die(err)
	}
	if j.Dir = *dir; j.Dir == "" {
		j.Dir, _ = os.Getwd()
	}
	if abs, err := filepath.Abs(j.Dir); err == nil {
		j.Dir = abs
	}
	now := time.Now()
	if *est != "" {
		d, err := parseDuration(*est)
		if err != nil || d <= 0 {
			return die(fmt.Errorf("--est %q: use 45m or 2h", *est))
		}
		j.EstMin = int((d + time.Minute - 1) / time.Minute)
	}
	if *at != "" {
		t, err := parseTime(*at, now)
		if err != nil {
			return die(err)
		}
		j.Triggers = append(j.Triggers, model.Trigger{Kind: model.TriggerAt, At: t})
	}
	for _, w := range windows {
		tr, err := parseWindow(w)
		if err != nil {
			return die(err)
		}
		j.Triggers = append(j.Triggers, tr)
	}
	if *idle != "" {
		d, err := parseDuration(*idle)
		if err != nil || d <= 0 {
			return die(fmt.Errorf("--idle %q: use 10m", *idle))
		}
		j.Triggers = append(j.Triggers, model.Trigger{Kind: model.TriggerIdle, IdleMin: int(d.Minutes())})
	}

	var a server.Answer
	if err := call("POST", "/api/jobs", j, &a); err != nil {
		return die(err)
	}
	id := a.Job.ID
	// Add the task from here, so it keeps this shell's environment and folder.
	task, err := backend.Add(enforce.Spec{
		Command: enforce.Wrapped(rotaBin(), id, command), Dir: j.Dir,
		Label: fmt.Sprintf("rota-%d %s", id, j.Name), Group: status.Group,
	})
	if err != nil {
		_ = call("POST", fmt.Sprintf("/api/jobs/%d/cancel", id), nil, nil)
		return die(err)
	}
	if err := call("POST", fmt.Sprintf("/api/jobs/%d/task", id), map[string]int64{"taskId": task}, &a.Job); err != nil {
		return die(err)
	}
	if a.Job.Enforce != nil && a.Job.Enforce.Escapes != "" {
		fmt.Fprintf(os.Stderr, "rota: warning: job %d may not be fully enforceable: %s\n", id, a.Job.Enforce.Escapes)
	}
	if *detach {
		fmt.Printf("job %d is held as %s task %d; Rota starts it when there is room.\nFollow it with: rota logs %d --follow\n", id, backend.Name(), task, id)
		return 0
	}
	return follow(id, *followFor, true)
}

// follow shows a job's state and output until it ends or the time is up.
// It returns the command's own exit status once it has ended.
func follow(id int64, limit time.Duration, sayState bool) int {
	start := time.Now()
	shown := 0
	lastSay := ""
	for {
		var a server.Answer
		if err := call("GET", fmt.Sprintf("/api/jobs/%d", id), nil, &a); err != nil {
			var ae *apiError
			if errors.As(err, &ae) {
				return die(err)
			}
		} else {
			j := a.Job
			if j.State == model.StateRunning || !j.Active() {
				var lg struct{ Log string }
				if call("GET", fmt.Sprintf("/api/jobs/%d/log", id), nil, &lg) == nil && len(lg.Log) > shown {
					os.Stdout.WriteString(lg.Log[shown:])
					shown = len(lg.Log)
				}
			}
			say := j.State
			switch j.State {
			case model.StateWaiting:
				say = "waiting: " + sayDecision(a.Decision)
			case model.StatePaused:
				say = "paused by Rota: " + sayDecision(a.Decision)
				if a.Decision.Verdict == gate.Go {
					say = "resuming"
				}
			}
			if sayState && say != lastSay && j.State != model.StateRunning {
				fmt.Fprintf(os.Stderr, "rota: job %d %s\n", id, say)
			}
			lastSay = say
			if !j.Active() {
				if j.Enforce != nil && j.Enforce.Exit != nil {
					return *j.Enforce.Exit
				}
				if j.State == model.StateDone {
					return 0
				}
				return exitErr
			}
		}
		if limit > 0 && time.Since(start) > limit {
			fmt.Fprintf(os.Stderr, "rota: job %d is still %s and carries on by itself. Do not run it again; check it with: rota logs %d\n", id, strings.SplitN(lastSay, ":", 2)[0], id)
			return exitWait
		}
		time.Sleep(2 * time.Second)
	}
}

func cmdLogs(args []string) int {
	fs := flag.NewFlagSet("logs", flag.ContinueOnError)
	followFlag := fs.Bool("follow", false, "keep showing output until the job ends")
	id, err := idAndFlags(fs, args)
	if err != nil {
		return dieUsage(err)
	}
	if *followFlag {
		return follow(id, 0, true)
	}
	var lg struct {
		Job model.Job
		Log string
	}
	if err := call("GET", fmt.Sprintf("/api/jobs/%d/log", id), nil, &lg); err != nil {
		return die(err)
	}
	os.Stdout.WriteString(lg.Log)
	return 0
}

func cmdEnforce(args []string) int {
	var st server.EnforceStatus
	if err := call("GET", "/api/enforce", nil, &st); err != nil {
		return die(err)
	}
	if st.OK {
		fmt.Printf("Enforcer mode is ready: %s, group %q with up to %d at a time. Logs are kept in %s.\n", st.Backend, st.Group, st.Parallel, st.Logs)
		return 0
	}
	fmt.Printf("Enforcer mode is not available: %s\n", st.Error)
	return exitErr
}

// cmdShim records the process, then becomes the command. Pueue starts every
// enforced command through it.
func cmdShim(args []string) int {
	if len(args) < 3 || args[1] != "--" {
		return dieUsage(errors.New("use: rota shim JOB -- COMMAND"))
	}
	id, err := strconv.ParseInt(args[0], 10, 64)
	if err != nil {
		return dieUsage(err)
	}
	_ = enforce.WritePID(dataDir(), id)
	bin, err := exec.LookPath(args[2])
	if err != nil {
		return die(err)
	}
	return die(syscall.Exec(bin, args[2:], os.Environ()))
}

// ---- hooks ----

// cmdHook takes one hook call from an agent tool. It never gets in the
// agent's way: any problem means it prints nothing and exits 0.
func cmdHook(args []string) int {
	if len(args) != 1 || args[0] != "claude-code" {
		fmt.Fprintln(os.Stderr, "rota: use: rota hook claude-code (reads the hook's JSON on stdin)")
		return 0
	}
	data, err := io.ReadAll(io.LimitReader(os.Stdin, 1<<20))
	if err != nil {
		return 0
	}
	var in enforce.ClaudeInput
	if json.Unmarshal(data, &in) != nil {
		return 0
	}
	ev, ok := enforce.ClaudeEvent(in)
	if !ok {
		return 0
	}
	if ev.Event == enforce.EventStart || ev.Event == enforce.EventPre {
		if ps, err := enforce.ReadProcs(); err == nil {
			ev.AgentPID = enforce.AgentPID(ps, os.Getppid(), "claude")
		}
		ev.Path = os.Getenv("PATH")
	}
	var r enforce.SessionReply
	if call("POST", "/api/hooks/session", ev, &r) != nil {
		return 0
	}
	routed := ""
	if r.Action == enforce.ActRoute && r.Route != nil {
		routed = enforce.RoutedCommand(rotaBin(), *r.Route, ev.Command, enforce.FollowFor(ev.TimeoutMs, ev.Background))
	}
	if out := enforce.ClaudeOutput(in, r, routed, os.Getenv("ROTA_HOOK_DECISION")); out != nil {
		os.Stdout.Write(out)
	}
	return 0
}

const claudeHookScript = `#!/bin/sh
# Rota hook for Claude Code. It tells Rota about this session and sends
# heavy commands through Rota's queue. It never blocks the session: when
# Rota is not installed or not running, it does nothing.
ROTA="${ROTA_BIN:-__ROTA__}"
[ -x "$ROTA" ] || ROTA=$(command -v rota 2>/dev/null) || exit 0
exec "$ROTA" hook claude-code
`

var claudeEvents = []struct{ event, matcher string }{
	{"SessionStart", ""}, {"PreToolUse", "Bash"}, {"PostToolUse", ""}, {"Stop", ""}, {"SessionEnd", ""},
}

func claudeHookPath() string { return filepath.Join(dataDir(), "hooks", "claude-code.sh") }

func claudeHookCommand() string { return "/bin/sh " + enforce.ShellQuote(claudeHookPath()) }

func claudeHookSettings() map[string]any {
	hooks := map[string]any{}
	for _, e := range claudeEvents {
		entry := map[string]any{"hooks": []any{map[string]any{"type": "command", "command": claudeHookCommand(), "timeout": 15}}}
		if e.matcher != "" {
			entry["matcher"] = e.matcher
		}
		hooks[e.event] = []any{entry}
	}
	return map[string]any{"hooks": hooks}
}

func writeHookScript() error {
	p := claudeHookPath()
	if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
		return err
	}
	return os.WriteFile(p, []byte(strings.ReplaceAll(claudeHookScript, "__ROTA__", rotaBin())), 0o755)
}

func cmdHooks(args []string) int {
	if len(args) < 2 || args[1] != "claude-code" {
		return dieUsage(errors.New("use: rota hooks print|install|uninstall claude-code [--settings PATH]"))
	}
	fs := flag.NewFlagSet("hooks", flag.ContinueOnError)
	home, _ := os.UserHomeDir()
	settings := fs.String("settings", filepath.Join(home, ".claude", "settings.json"), "the settings file to change")
	if fs.Parse(args[2:]) != nil {
		return exitUsage
	}
	switch args[0] {
	case "print":
		if err := writeHookScript(); err != nil {
			return die(err)
		}
		printJSON(claudeHookSettings())
		fmt.Fprintf(os.Stderr, "Add these hooks to a Claude Code settings file. The script is %s.\n", claudeHookPath())
		return 0
	case "install", "uninstall":
		if args[0] == "install" {
			if err := writeHookScript(); err != nil {
				return die(err)
			}
		}
		changed, err := editHookSettings(*settings, args[0] == "install")
		if err != nil {
			return die(err)
		}
		if !changed {
			fmt.Printf("%s already has nothing to change.\n", *settings)
		} else if args[0] == "install" {
			fmt.Printf("Added Rota's hooks to %s (the old file is kept as %s.bak). New sessions pick them up.\n", *settings, *settings)
		} else {
			fmt.Printf("Removed Rota's hooks from %s (the old file is kept as %s.bak).\n", *settings, *settings)
		}
		return 0
	}
	return dieUsage(fmt.Errorf("unknown hooks command %q", args[0]))
}

// editHookSettings adds or removes Rota's hook entries, leaving everything
// else in the file as it was.
func editHookSettings(path string, add bool) (bool, error) {
	conf := map[string]any{}
	old, err := os.ReadFile(path)
	if err != nil && !os.IsNotExist(err) {
		return false, err
	}
	if len(bytes.TrimSpace(old)) > 0 {
		if err := json.Unmarshal(old, &conf); err != nil {
			return false, fmt.Errorf("%s is not valid JSON: %v", path, err)
		}
	}
	hooks, _ := conf["hooks"].(map[string]any)
	if hooks == nil {
		hooks = map[string]any{}
	}
	ours := func(entry any) bool {
		m, _ := entry.(map[string]any)
		hs, _ := m["hooks"].([]any)
		for _, h := range hs {
			if hm, _ := h.(map[string]any); hm != nil && hm["command"] == claudeHookCommand() {
				return true
			}
		}
		return false
	}
	changed := false
	want := claudeHookSettings()["hooks"].(map[string]any)
	events := make([]string, 0, len(want))
	for e := range want {
		events = append(events, e)
	}
	sort.Strings(events)
	for _, e := range events {
		list, _ := hooks[e].([]any)
		var kept []any
		had := false
		for _, entry := range list {
			if ours(entry) {
				had = true
				if !add {
					changed = true
					continue
				}
			}
			kept = append(kept, entry)
		}
		if add && !had {
			kept = append(kept, want[e].([]any)...)
			changed = true
		}
		if len(kept) == 0 {
			delete(hooks, e)
		} else {
			hooks[e] = kept
		}
	}
	if !changed {
		return false, nil
	}
	if len(hooks) == 0 {
		delete(conf, "hooks")
	} else {
		conf["hooks"] = hooks
	}
	out, _ := json.MarshalIndent(conf, "", "  ")
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return false, err
	}
	if len(old) > 0 {
		if err := os.WriteFile(path+".bak", old, 0o600); err != nil {
			return false, err
		}
	}
	return true, os.WriteFile(path, append(out, '\n'), 0o600)
}
