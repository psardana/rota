// Command rota is Rota's command line and daemon.
//
// Agents and scripts announce a job, ask whether they may start, check in
// while running, and say when they are done. Rota answers; it never starts,
// pauses or stops anything itself, except commands that opt in to enforcer
// mode (rota run --enforce), which it runs through pueue.
package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"text/tabwriter"
	"time"

	"github.com/psardana/rota/internal/enforce"
	"github.com/psardana/rota/internal/gate"
	"github.com/psardana/rota/internal/model"
	"github.com/psardana/rota/internal/platform"
	"github.com/psardana/rota/internal/server"
	"github.com/psardana/rota/internal/store"
	"github.com/psardana/rota/web"
)

// version is set at release time with -ldflags "-X main.version=…".
var version = "0.1.0"

// Exit codes agents can branch on.
const (
	exitGo       = 0
	exitErr      = 1
	exitUsage    = 2
	exitDown     = 3  // the daemon is not running
	exitWrapUp   = 10 // running job: stop at a safe point by the given time
	exitPause    = 11 // running job: stop at the next safe point
	exitWait     = 75 // not yet; ask again
	defaultPort  = 7420
	defaultCheck = 5 * time.Minute
)

var usage = `Rota decides when jobs may use this ` + platform.Noun() + `. It never runs them.

Agents and scripts:
  rota add  --name NAME [options]     announce a job; prints its id
  rota ask  ID                        go (exit 0) or wait (exit 75)
  rota wait ID [--timeout 12h]        block until the job may go
  rota checkin ID                     while running: continue (0), wrap up (10), pause (11)
  rota done ID [--failed|--paused]    say the job stopped
  rota hold [--name NAME [options] | ID] -- COMMAND
                                      announce, wait for the go, run COMMAND in its own
                                      process group and hold the job until every process
                                      in it has ended; exits with COMMAND's status
  rota cancel ID                      take the job off the list

Booking the week ahead (each project books the work it already knows about):
  rota book --name NAME --at "tue 22:00" --est 2h [options]   or --cron for repeating work
  rota week [--project NAME]          what every project booked for the next 7 days
  rota project add NAME [--dir PATH] | project ls | project rm NAME

Options for add and book:
  --project NAME (default: the folder's name)
  --tool claude|codex|opencode|gemini|script   --dir PATH   --detail TEXT
  --priority low|normal|high|urgent            --est 45m
  --cpu CORES  --ram GB  --gpu PERCENT         --usage TOOL:PERCENT (repeat)
  --needs NAME (repeat): a login, port or database only so many jobs may use at once
  --at TIME  --cron "0 2 * * *"  --window 22:00-06:00[@mon,tue]  --idle 10m
  --ask (also ask for a go)  --json
  --pid PID: the process that does the work, e.g. --pid $$ in a script. The job
    ends when it does, crash included. Also on ask, wait and checkin.
  --pgid PGID: the process group that does the work. The job ends when every
    process in it has, children left in the background included.

You:
  rota status | ls [--all] | show ID | feed | open
  rota block add --from TIME (--to TIME | --for 2h) [--label TEXT] [--weekly]
  rota block ls | block rm ID
  rota usage set TOOL PERCENT [--resets TIME] | usage
  rota priority ID low|normal|high|urgent
  rota resource ls | resource set NAME CAPACITY | resource rm NAME

Agent tools:
  rota mcp                            an MCP server on stdin/stdout, e.g. claude mcp add rota -- rota mcp

The daemon:
  rota daemon [--port 7420] [--db PATH]
  rota service install | uninstall | status
  rota tray                           Linux: the tray icon (macOS has the menu bar app)

TIME is 14:30 (next time it comes round), "tue 22:00", "tomorrow 09:00",
"2026-12-01 09:00", or +2h.
Set ROTA_URL to reach a daemon on another port.
`

func main() {
	if len(os.Args) < 2 {
		fmt.Print(usage)
		os.Exit(exitUsage)
	}
	cmd, args := os.Args[1], os.Args[2:]
	var code int
	switch cmd {
	case "daemon":
		code = cmdDaemon(args)
	case "add", "announce":
		code = cmdAdd(args, false)
	case "book":
		code = cmdAdd(args, true)
	case "week":
		code = cmdWeek(args)
	case "project", "projects":
		code = cmdProject(args)
	case "ask":
		code = cmdAsk(args)
	case "wait":
		code = cmdWait(args)
	case "hold":
		code = cmdHold(args)
	case "checkin", "check-in":
		code = cmdCheckin(args)
	case "done", "finish":
		code = cmdDone(args)
	case "cancel", "rm":
		code = cmdCancel(args)
	case "ls", "list":
		code = cmdList(args)
	case "show":
		code = cmdShow(args)
	case "status":
		code = cmdStatus(args)
	case "feed":
		code = cmdFeed(args)
	case "block":
		code = cmdBlock(args)
	case "usage":
		code = cmdUsage(args)
	case "resource", "resources":
		code = cmdResource(args)
	case "priority":
		code = cmdPriority(args)
	case "open":
		code = cmdOpen()
	case "run":
		code = cmdRun(args)
	case "logs", "log":
		code = cmdLogs(args)
	case "enforce":
		code = cmdEnforce(args)
	case "shim":
		code = cmdShim(args)
	case "hook":
		code = cmdHook(args)
	case "hooks":
		code = cmdHooks(args)
	case "mcp":
		code = cmdMCP(args)
	case "service":
		code = cmdService(args)
	case "tray":
		code = cmdTray(args)
	case "version", "--version", "-v":
		fmt.Println("rota", version)
	case "help", "--help", "-h":
		fmt.Print(usage + "\n" + enforceUsage)
	default:
		fmt.Fprintf(os.Stderr, "rota: unknown command %q\n\n%s", cmd, usage)
		code = exitUsage
	}
	os.Exit(code)
}

// ---- daemon ----

func dataDir() string { return platform.DataDir() }

func cmdDaemon(args []string) int {
	fs := flag.NewFlagSet("daemon", flag.ContinueOnError)
	port := fs.Int("port", portFromEnv(), "port on 127.0.0.1")
	db := fs.String("db", filepath.Join(dataDir(), "rota.db"), "database file")
	if fs.Parse(args) != nil {
		return exitUsage
	}
	if err := os.MkdirAll(filepath.Dir(*db), 0o700); err != nil {
		return die(err)
	}
	st, err := store.Open(*db)
	if err != nil {
		return die(err)
	}
	defer st.Close()
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	svc := server.New(st)
	svc.SetEnforcer(&enforce.Pueue{}, dataDir()) // reports itself unavailable until pueue is installed
	if err := server.Serve(ctx, svc, web.Files(), *port); err != nil {
		return die(err)
	}
	return 0
}

func portFromEnv() int {
	if u := os.Getenv("ROTA_URL"); u != "" {
		if i := strings.LastIndex(u, ":"); i >= 0 {
			if p, err := strconv.Atoi(strings.Trim(u[i+1:], "/")); err == nil {
				return p
			}
		}
	}
	return defaultPort
}

// ---- client ----

func baseURL() string {
	if u := os.Getenv("ROTA_URL"); u != "" {
		return strings.TrimRight(u, "/")
	}
	return fmt.Sprintf("http://127.0.0.1:%d", defaultPort)
}

type apiError struct {
	status int
	msg    string
}

func (e *apiError) Error() string { return e.msg }

var errDown = errors.New("Rota is not running. Start it with: rota service install (or rota daemon)")

func call(method, path string, body, out any) error {
	var rd io.Reader
	if body != nil {
		b, _ := json.Marshal(body)
		rd = bytes.NewReader(b)
	}
	req, err := http.NewRequest(method, baseURL()+path, rd)
	if err != nil {
		return err
	}
	req.Header.Set("X-Rota", "1")
	req.Header.Set("Content-Type", "application/json")
	resp, err := (&http.Client{Timeout: 15 * time.Second}).Do(req)
	if err != nil {
		return errDown
	}
	defer resp.Body.Close()
	data, _ := io.ReadAll(resp.Body)
	if resp.StatusCode >= 300 {
		var e struct{ Error string }
		_ = json.Unmarshal(data, &e)
		if e.Error == "" {
			e.Error = resp.Status
		}
		return &apiError{resp.StatusCode, e.Error}
	}
	if out != nil {
		return json.Unmarshal(data, out)
	}
	return nil
}

func die(err error) int {
	fmt.Fprintln(os.Stderr, "rota:", err)
	if errors.Is(err, errDown) {
		return exitDown
	}
	return exitErr
}

type multi []string

func (m *multi) String() string     { return strings.Join(*m, ",") }
func (m *multi) Set(v string) error { *m = append(*m, v); return nil }

// names splits each value at commas, so --needs a,b is the same as two flags.
func (m multi) names() []string {
	var out []string
	for _, v := range m {
		out = append(out, strings.Split(v, ",")...)
	}
	return out
}

// idAndFlags lets the id come before or after the flags.
func idAndFlags(fs *flag.FlagSet, args []string) (int64, error) {
	var pos []string
	if len(args) > 0 && !strings.HasPrefix(args[0], "-") {
		pos, args = append(pos, args[0]), args[1:]
	}
	if err := fs.Parse(args); err != nil {
		return 0, err
	}
	pos = append(pos, fs.Args()...)
	if len(pos) != 1 {
		return 0, errors.New("give one job id")
	}
	id, err := strconv.ParseInt(strings.TrimPrefix(pos[0], "#"), 10, 64)
	if err != nil || id <= 0 {
		return 0, fmt.Errorf("%q is not a job id", pos[0])
	}
	return id, nil
}

// ---- time parsing ----

func parseTime(s string, now time.Time) (time.Time, error) {
	s = strings.TrimSpace(s)
	if strings.HasPrefix(s, "+") {
		d, err := time.ParseDuration(s[1:])
		if err != nil {
			return time.Time{}, fmt.Errorf("time %q: %v", s, err)
		}
		return now.Add(d), nil
	}
	if s == "now" {
		return now, nil
	}
	low := strings.ToLower(s)
	if f := strings.Fields(low); len(f) == 2 {
		if t, err := time.ParseInLocation("15:04", f[1], time.Local); err == nil {
			day := -1
			if f[0] == "today" {
				day = int(now.Weekday())
			} else if f[0] == "tomorrow" {
				day = (int(now.Weekday()) + 1) % 7
			} else if v, ok := dayIdx[f[0][:min(3, len(f[0]))]]; ok {
				day = v
			}
			if day >= 0 {
				ahead := (day - int(now.Weekday()) + 7) % 7
				at := time.Date(now.Year(), now.Month(), now.Day()+ahead, t.Hour(), t.Minute(), 0, 0, time.Local)
				if at.Before(now.Add(-time.Minute)) && f[0] != "today" {
					at = at.AddDate(0, 0, 7)
				}
				return at, nil
			}
		}
	}
	if t, err := time.ParseInLocation("15:04", s, time.Local); err == nil {
		at := time.Date(now.Year(), now.Month(), now.Day(), t.Hour(), t.Minute(), 0, 0, time.Local)
		if at.Before(now.Add(-time.Minute)) {
			at = at.AddDate(0, 0, 1)
		}
		return at, nil
	}
	for _, layout := range []string{"2006-01-02 15:04", "2006-01-02T15:04", time.RFC3339, "2006-01-02"} {
		if t, err := time.ParseInLocation(layout, s, time.Local); err == nil {
			return t, nil
		}
	}
	return time.Time{}, fmt.Errorf("time %q: use 14:30, \"2026-12-01 09:00\" or +2h", s)
}

func parseDuration(s string) (time.Duration, error) {
	if n, err := strconv.Atoi(s); err == nil {
		return time.Duration(n) * time.Minute, nil
	}
	return time.ParseDuration(s)
}

var dayIdx = map[string]int{"sun": 0, "mon": 1, "tue": 2, "wed": 3, "thu": 4, "fri": 5, "sat": 6}

func parseWindow(s string) (model.Trigger, error) {
	tr := model.Trigger{Kind: model.TriggerWindow}
	days := ""
	if i := strings.Index(s, "@"); i >= 0 {
		s, days = s[:i], s[i+1:]
	}
	p := strings.SplitN(s, "-", 2)
	if len(p) != 2 {
		return tr, fmt.Errorf("window %q: use 22:00-06:00", s)
	}
	tr.From, tr.To = strings.TrimSpace(p[0]), strings.TrimSpace(p[1])
	for _, d := range strings.Split(days, ",") {
		d = strings.ToLower(strings.TrimSpace(d))
		if d == "" {
			continue
		}
		v, ok := dayIdx[d[:min(3, len(d))]]
		if !ok {
			return tr, fmt.Errorf("window day %q: use mon, tue, …", d)
		}
		tr.Days = append(tr.Days, v)
	}
	return tr, nil
}

// ---- agent commands ----

func cmdAdd(args []string, book bool) int {
	fs := flag.NewFlagSet("add", flag.ContinueOnError)
	build := jobOptions(fs, book)
	ask := fs.Bool("ask", false, "also ask for a go")
	asJSON := fs.Bool("json", false, "print JSON")
	pid := pidFlag(fs)
	if fs.Parse(args) != nil {
		return exitUsage
	}
	j, err := build(strings.Join(fs.Args(), " "))
	if err != nil {
		return die(err)
	}
	var a server.Answer
	by, err := caller(pid)
	if err != nil {
		return dieUsage(err)
	}
	if err := announce(j, by, *ask, &a); err != nil {
		return die(err)
	}
	if *asJSON {
		printJSON(a)
	} else if *ask {
		fmt.Printf("job %d: %s\n", a.Job.ID, sayDecision(a.Decision))
	} else {
		fmt.Println(a.Job.ID)
		if a.Note != "" {
			fmt.Fprintln(os.Stderr, a.Note)
		}
	}
	if *ask {
		return verdictCode(a.Decision)
	}
	return 0
}

func announce(j model.Job, by server.Caller, ask bool, a *server.Answer) error {
	body := struct {
		model.Job
		server.Caller
		Ask bool `json:"ask"`
	}{j, by, ask}
	return call("POST", "/api/jobs", body, a)
}

// jobOptions defines the options that describe a job, for add, book and hold.
// The function it returns builds the job once the flags are parsed; name is
// used when --name was not given.
func jobOptions(fs *flag.FlagSet, book bool) func(name string) (model.Job, error) {
	name := fs.String("name", "", "what the job is, e.g. \"api-server: nightly tests\"")
	project := fs.String("project", "", "the project it belongs to (default: the folder's name)")
	plan := fs.Bool("plan", book, "a booking in the project's week plan, not an ad-hoc job")
	tool := fs.String("tool", "script", "claude, codex, opencode, gemini or script")
	dir := fs.String("dir", "", "the repo folder (default: current folder)")
	detail := fs.String("detail", "", "the command or the prompt, for the dashboard")
	prio := fs.String("priority", "normal", "low, normal, high or urgent")
	cpu := fs.Float64("cpu", 1, "CPU cores it expects to use")
	ram := fs.Float64("ram", 1, "memory in GB")
	gpu := fs.Float64("gpu", 0, "percent of the GPU")
	est := fs.String("est", "", "expected run time, e.g. 45m or 2h")
	at := fs.String("at", "", "start no earlier than this time")
	idle := fs.String("idle", "", "only when "+platform.The()+" has been idle this long, e.g. 10m")
	var crons, windows, usages, needs multi
	fs.Var(&needs, "needs", "a named resource it holds while running, e.g. release-login or port:5432 (can repeat)")
	fs.Var(&crons, "cron", "repeat on this cron schedule (can repeat)")
	fs.Var(&windows, "window", "only inside this window, e.g. 22:00-06:00 or 09:00-17:00@mon,fri (can repeat)")
	fs.Var(&usages, "usage", "expected usage-limit spend, e.g. codex:25 (can repeat)")
	return func(fallback string) (model.Job, error) {
		now := time.Now()
		j := model.Job{Name: *name, Tool: *tool, Detail: *detail, CPU: *cpu, RAMGB: *ram, GPU: *gpu, Project: *project, Planned: *plan}
		if j.Name == "" {
			j.Name = fallback
		}
		var err error
		if j.Priority, err = model.ParsePriority(*prio); err != nil {
			return j, err
		}
		j.Dir = *dir
		if j.Dir == "" {
			j.Dir, _ = os.Getwd()
		}
		if abs, err := filepath.Abs(j.Dir); err == nil {
			j.Dir = abs
		}
		if *est != "" {
			d, err := parseDuration(*est)
			if err != nil || d <= 0 {
				return j, fmt.Errorf("--est %q: use 45m or 2h", *est)
			}
			j.EstMin = int((d + time.Minute - 1) / time.Minute)
		}
		if *at != "" {
			t, err := parseTime(*at, now)
			if err != nil {
				return j, err
			}
			j.Triggers = append(j.Triggers, model.Trigger{Kind: model.TriggerAt, At: t})
		}
		for _, c := range crons {
			j.Triggers = append(j.Triggers, model.Trigger{Kind: model.TriggerCron, Cron: c})
		}
		for _, w := range windows {
			tr, err := parseWindow(w)
			if err != nil {
				return j, err
			}
			j.Triggers = append(j.Triggers, tr)
		}
		if *idle != "" {
			d, err := parseDuration(*idle)
			if err != nil || d <= 0 {
				return j, fmt.Errorf("--idle %q: use 10m", *idle)
			}
			j.Triggers = append(j.Triggers, model.Trigger{Kind: model.TriggerIdle, IdleMin: int(d.Minutes())})
		}
		j.Needs = needs.names()
		for _, u := range usages {
			p := strings.SplitN(u, ":", 2)
			if len(p) != 2 {
				return j, fmt.Errorf("--usage %q: use tool:percent, e.g. codex:25", u)
			}
			v, err := strconv.ParseFloat(strings.TrimSuffix(p[1], "%"), 64)
			if err != nil {
				return j, fmt.Errorf("--usage %q: %v", u, err)
			}
			j.Usage = append(j.Usage, model.UsageEstimate{Tool: p[0], Pct: v})
		}
		return j, nil
	}
}

func sayDecision(d gate.Decision) string {
	var s string
	switch d.Verdict {
	case gate.Go:
		s = "go"
	case gate.Wait:
		if d.Until.IsZero() {
			s = "wait (" + d.Reason + ")"
		} else {
			s = "wait until " + when(d.Until) + " (" + d.Reason + ")"
		}
	case gate.Continue:
		s = "continue"
	case gate.WrapUp:
		s = "wrap up by " + when(d.Until) + " (" + d.Reason + ")"
	case gate.Pause:
		s = "pause now (" + d.Reason + ")"
	default:
		s = d.Verdict
	}
	if d.AtRisk != "" {
		s += "\nwarning: " + d.AtRisk
	}
	return s
}

func when(t time.Time) string {
	now := time.Now()
	if t.YearDay() == now.YearDay() && t.Year() == now.Year() {
		return t.Local().Format("15:04")
	}
	return t.Local().Format("Mon 15:04")
}

func verdictCode(d gate.Decision) int {
	switch d.Verdict {
	case gate.Go, gate.Continue:
		return exitGo
	case gate.WrapUp:
		return exitWrapUp
	case gate.Pause:
		return exitPause
	default:
		return exitWait
	}
}

func cmdAsk(args []string) int {
	fs := flag.NewFlagSet("ask", flag.ContinueOnError)
	asJSON := fs.Bool("json", false, "print JSON")
	pid := pidFlag(fs)
	id, err := idAndFlags(fs, args)
	if err != nil {
		return dieUsage(err)
	}
	by, err := caller(pid)
	if err != nil {
		return dieUsage(err)
	}
	var a server.Answer
	if err := call("POST", fmt.Sprintf("/api/jobs/%d/ask", id), by, &a); err != nil {
		return die(err)
	}
	if *asJSON {
		printJSON(a)
	} else {
		fmt.Println(sayDecision(a.Decision))
	}
	return verdictCode(a.Decision)
}

func cmdWait(args []string) int {
	fs := flag.NewFlagSet("wait", flag.ContinueOnError)
	timeout := fs.Duration("timeout", 12*time.Hour, "give up after this long (exit 75)")
	quiet := fs.Bool("quiet", false, "print only the final answer")
	pid := pidFlag(fs)
	id, err := idAndFlags(fs, args)
	if err != nil {
		return dieUsage(err)
	}
	by, err := caller(pid)
	if err != nil {
		return dieUsage(err)
	}
	deadline := time.Now().Add(*timeout)
	last := ""
	for {
		var a server.Answer
		err := call("POST", fmt.Sprintf("/api/jobs/%d/ask", id), by, &a)
		if err != nil {
			var ae *apiError
			if errors.As(err, &ae) {
				return die(err)
			}
			// daemon briefly down: keep waiting
		} else {
			msg := sayDecision(a.Decision)
			if a.Decision.Verdict == gate.Go || a.Decision.Verdict == gate.Continue {
				fmt.Println(msg)
				return exitGo
			}
			if msg != last && !*quiet {
				fmt.Fprintln(os.Stderr, msg)
				last = msg
			}
		}
		if time.Now().After(deadline) {
			fmt.Println("still waiting; gave up after", *timeout)
			return exitWait
		}
		sleep := 30 * time.Second
		time.Sleep(sleep)
	}
}

func cmdCheckin(args []string) int {
	fs := flag.NewFlagSet("checkin", flag.ContinueOnError)
	asJSON := fs.Bool("json", false, "print JSON")
	pid := pidFlag(fs)
	id, err := idAndFlags(fs, args)
	if err != nil {
		return dieUsage(err)
	}
	by, err := caller(pid)
	if err != nil {
		return dieUsage(err)
	}
	var a server.Answer
	if err := call("POST", fmt.Sprintf("/api/jobs/%d/checkin", id), by, &a); err != nil {
		return die(err)
	}
	if *asJSON {
		printJSON(a)
	} else {
		fmt.Println(sayDecision(a.Decision))
	}
	return verdictCode(a.Decision)
}

func cmdDone(args []string) int {
	fs := flag.NewFlagSet("done", flag.ContinueOnError)
	failed := fs.Bool("failed", false, "the job failed")
	paused := fs.Bool("paused", false, "the job stopped early after a pause or wrap-up answer and will ask again")
	note := fs.String("note", "", "a short note for the feed")
	id, err := idAndFlags(fs, args)
	if err != nil {
		return dieUsage(err)
	}
	result := "ok"
	if *failed {
		result = "failed"
	}
	if *paused {
		result = "paused"
	}
	var a server.Answer
	if err := call("POST", fmt.Sprintf("/api/jobs/%d/done", id), map[string]string{"result": result, "note": *note}, &a); err != nil {
		return die(err)
	}
	switch a.Job.State {
	case model.StatePaused:
		fmt.Printf("job %d paused; ask again with: rota wait %d\n", id, id)
	case model.StateWaiting:
		fmt.Printf("job %d finished; next run: %s\n", id, sayDecision(a.Decision))
	default:
		fmt.Printf("job %d %s\n", id, a.Job.State)
	}
	return 0
}

func cmdCancel(args []string) int {
	id, err := idAndFlags(flag.NewFlagSet("cancel", flag.ContinueOnError), args)
	if err != nil {
		return dieUsage(err)
	}
	var j model.Job
	if err := call("POST", fmt.Sprintf("/api/jobs/%d/cancel", id), nil, &j); err != nil {
		return die(err)
	}
	fmt.Printf("job %d %s\n", id, j.State)
	return 0
}

func cmdPriority(args []string) int {
	if len(args) != 2 {
		return dieUsage(errors.New("use: rota priority ID low|normal|high|urgent"))
	}
	var j model.Job
	if err := call("PATCH", "/api/jobs/"+strings.TrimPrefix(args[0], "#"), map[string]string{"priority": args[1]}, &j); err != nil {
		return die(err)
	}
	fmt.Printf("job %d is %s priority\n", j.ID, j.Priority)
	return 0
}

func dieUsage(err error) int {
	fmt.Fprintln(os.Stderr, "rota:", err)
	return exitUsage
}

func printJSON(v any) {
	enc := json.NewEncoder(os.Stdout)
	enc.SetIndent("", "  ")
	_ = enc.Encode(v)
}

// ---- person commands ----

func snapshot() (server.Snapshot, error) {
	var s server.Snapshot
	err := call("GET", "/api/state", nil, &s)
	return s, err
}

func cmdList(args []string) int {
	fs := flag.NewFlagSet("ls", flag.ContinueOnError)
	all := fs.Bool("all", false, "include finished jobs that are kept (7 days unless changed in Settings)")
	asJSON := fs.Bool("json", false, "print JSON")
	if fs.Parse(args) != nil {
		return exitUsage
	}
	s, err := snapshot()
	if err != nil {
		return die(err)
	}
	if *asJSON {
		printJSON(s.Jobs)
		return 0
	}
	tw := tabwriter.NewWriter(os.Stdout, 0, 4, 2, ' ', 0)
	fmt.Fprintln(tw, "ID\tJOB\tTOOL\tPRIORITY\tSTATE\tANSWER")
	for _, j := range s.Jobs {
		if !*all && !j.Active() {
			continue
		}
		ans := ""
		if d, ok := s.Plan.Decisions[j.ID]; ok {
			ans = strings.SplitN(sayDecision(d), "\n", 2)[0]
		}
		fmt.Fprintf(tw, "%d\t%s\t%s\t%s\t%s\t%s\n", j.ID, j.Name, j.Tool, j.Priority, j.State, ans)
	}
	tw.Flush()
	return 0
}

func cmdShow(args []string) int {
	id, err := idAndFlags(flag.NewFlagSet("show", flag.ContinueOnError), args)
	if err != nil {
		return dieUsage(err)
	}
	var a server.Answer
	if err := call("GET", fmt.Sprintf("/api/jobs/%d", id), nil, &a); err != nil {
		return die(err)
	}
	j := a.Job
	fmt.Printf("%s (job %d)\n", j.Name, j.ID)
	fmt.Printf("  %s %s in %s\n", j.Tool, j.Kind, j.Dir)
	if j.Detail != "" {
		fmt.Printf("  %s\n", j.Detail)
	}
	fmt.Printf("  priority %s; needs %.1f cores, %.0f GB, GPU %.0f%%; expected %s\n", j.Priority, j.CPU, j.RAMGB, j.GPU, (time.Duration(j.EstMin) * time.Minute).String())
	for _, t := range j.Triggers {
		fmt.Printf("  trigger: %s\n", t)
	}
	if len(j.Needs) > 0 {
		fmt.Printf("  holds while running: %s\n", strings.Join(j.Needs, ", "))
	}
	for _, u := range j.Usage {
		fmt.Printf("  usage: about %.0f%% of %s\n", u.Pct, u.Tool)
	}
	fmt.Printf("  state %s, %d runs\n", j.State, j.Runs)
	if h := j.Holder; h != nil && h.PGID > 0 {
		fmt.Printf("  ends when every process in group %d has ended\n", h.PGID)
	} else if h != nil && h.Work {
		fmt.Printf("  ends with process %d\n", h.PID)
	} else if h != nil {
		fmt.Printf("  announced by the agent with process %d\n", h.PID)
	}
	if a.Decision.Verdict != "" {
		fmt.Printf("  answer: %s\n", sayDecision(a.Decision))
	}
	return 0
}

func cmdStatus(args []string) int {
	s, err := snapshot()
	if err != nil {
		return die(err)
	}
	m := s.Machine
	fmt.Printf("%s, %d cores, %.0f GB\n", m.Model, m.Cores, m.RAMGB)
	fmt.Printf("CPU %.1f of %d cores busy, memory %.1f of %.0f GB, GPU %.0f%%\n", m.CPUUsed, m.Cores, m.RAMUsedGB, m.RAMGB, m.GPUPct)
	var running, waiting int
	for _, j := range s.Jobs {
		switch j.State {
		case model.StateRunning:
			running++
		case model.StateWaiting, model.StatePaused:
			waiting++
		}
	}
	fmt.Printf("%d running, %d waiting\n", running, waiting)
	for _, b := range s.Plan.Blocks {
		if b.End.After(s.Now) {
			fmt.Printf("Your time: %s – %s %s\n", when(b.Start), when(b.End), b.Label)
			break
		}
	}
	for _, r := range s.Named {
		if len(r.Holders) > 0 || r.Waiting > 0 {
			fmt.Println(sayResource(r))
		}
	}
	for _, a := range s.Affected {
		fmt.Printf("Affected: %s, %s\n", a.Name, a.Reason)
	}
	for _, l := range s.Plan.Limits {
		line := fmt.Sprintf("%s usage: %.0f%% now, about %.0f%% with planned jobs", l.Tool, l.Pct, l.Projected)
		if len(l.AtRisk) > 0 {
			line += fmt.Sprintf(" (%d at risk)", len(l.AtRisk))
		}
		fmt.Println(line)
	}
	return 0
}

func cmdFeed(args []string) int {
	var ev []model.Event
	if err := call("GET", "/api/events", nil, &ev); err != nil {
		return die(err)
	}
	if len(ev) > 30 {
		ev = ev[:30] // newest first
	}
	for i := len(ev) - 1; i >= 0; i-- {
		e := ev[i]
		mark := " "
		if e.Level == "warn" {
			mark = "!"
		}
		fmt.Printf("%s %s %s\n", e.At.Local().Format("Mon 15:04"), mark, e.Text)
	}
	return 0
}

func cmdBlock(args []string) int {
	if len(args) == 0 {
		args = []string{"ls"}
	}
	switch args[0] {
	case "ls", "list":
		s, err := snapshot()
		if err != nil {
			return die(err)
		}
		if len(s.Blocks) == 0 {
			fmt.Println("No blocked time. Jobs may use " + platform.The() + " around the clock.")
		}
		for _, b := range s.Blocks {
			w := ""
			if b.Weekly {
				w = " every week"
			}
			fmt.Printf("%d  %s – %s%s  %s\n", b.ID, b.Start.Local().Format("Mon 2 Jan 15:04"), b.End.Local().Format("Mon 15:04"), w, b.Label)
		}
		return 0
	case "rm", "remove", "delete":
		if len(args) != 2 {
			return dieUsage(errors.New("use: rota block rm ID"))
		}
		if err := call("DELETE", "/api/blocks/"+args[1], nil, nil); err != nil {
			return die(err)
		}
		fmt.Println("removed")
		return 0
	case "add":
		fs := flag.NewFlagSet("block add", flag.ContinueOnError)
		from := fs.String("from", "now", "start time")
		to := fs.String("to", "", "end time")
		dur := fs.String("for", "", "length, e.g. 2h")
		label := fs.String("label", "", "what the time is for")
		weekly := fs.Bool("weekly", false, "repeat every week")
		if fs.Parse(args[1:]) != nil {
			return exitUsage
		}
		now := time.Now()
		b := model.Block{Label: *label, Weekly: *weekly}
		var err error
		if b.Start, err = parseTime(*from, now); err != nil {
			return die(err)
		}
		switch {
		case *to != "":
			if b.End, err = parseTime(*to, b.Start); err != nil {
				return die(err)
			}
		case *dur != "":
			d, err := parseDuration(*dur)
			if err != nil {
				return die(err)
			}
			b.End = b.Start.Add(d)
		default:
			return dieUsage(errors.New("give --to or --for"))
		}
		var out struct {
			Block   model.Block
			Changes []string
		}
		if err := call("POST", "/api/blocks", b, &out); err != nil {
			return die(err)
		}
		fmt.Printf("Blocked %s – %s (id %d).\n", when(out.Block.Start), when(out.Block.End), out.Block.ID)
		for _, c := range out.Changes {
			fmt.Println("  " + c)
		}
		return 0
	}
	return dieUsage(fmt.Errorf("unknown block command %q", args[0]))
}

func cmdUsage(args []string) int {
	if len(args) == 0 {
		s, err := snapshot()
		if err != nil {
			return die(err)
		}
		for _, l := range s.Plan.Limits {
			reset := ""
			if !l.ResetsAt.IsZero() {
				reset = ", resets " + when(l.ResetsAt)
			}
			fmt.Printf("%-9s %3.0f%% now, about %3.0f%% with planned jobs%s\n", l.Tool, l.Pct, l.Projected, reset)
		}
		return 0
	}
	if args[0] != "set" || len(args) < 3 {
		return dieUsage(errors.New("use: rota usage set TOOL PERCENT [--resets TIME]"))
	}
	fs := flag.NewFlagSet("usage set", flag.ContinueOnError)
	resets := fs.String("resets", "", "when the limit resets")
	if fs.Parse(args[3:]) != nil {
		return exitUsage
	}
	pct, err := strconv.ParseFloat(strings.TrimSuffix(args[2], "%"), 64)
	if err != nil {
		return dieUsage(fmt.Errorf("percent %q", args[2]))
	}
	r := model.UsageReading{Tool: args[1], Pct: pct, At: time.Now()}
	if *resets != "" {
		if r.ResetsAt, err = parseTime(*resets, time.Now()); err != nil {
			return die(err)
		}
	}
	if err := call("POST", "/api/usage", r, nil); err != nil {
		return die(err)
	}
	fmt.Printf("%s at %.0f%%\n", r.Tool, r.Pct)
	return 0
}

func cmdOpen() int {
	if err := openURL(baseURL()); err != nil {
		return die(err)
	}
	return 0
}

// ---- the week ahead ----

func cmdWeek(args []string) int {
	fs := flag.NewFlagSet("week", flag.ContinueOnError)
	only := fs.String("project", "", "show one project")
	if fs.Parse(args) != nil {
		return exitUsage
	}
	s, err := snapshot()
	if err != nil {
		return die(err)
	}
	jobs := map[int64]model.Job{}
	for _, j := range s.Jobs {
		jobs[j.ID] = j
	}
	for _, p := range s.Projects {
		if *only != "" && !strings.EqualFold(p.Name, *only) {
			continue
		}
		line := fmt.Sprintf("%s: %d booked, %.1f h", p.Name, p.Booked, p.Hours)
		if p.Unplanned > 0 {
			line += fmt.Sprintf(", %d unplanned now", p.Unplanned)
		}
		fmt.Println(line)
		if p.Warning != "" {
			fmt.Println("  ! " + p.Warning)
		}
		end := s.Now.Add(7 * 24 * time.Hour)
		for _, r := range s.Plan.Runs {
			j := jobs[r.JobID]
			if j.Project != p.Name || !j.Planned || !r.Start.Before(end) {
				continue
			}
			fmt.Printf("  %s – %s  %s\n", r.Start.Local().Format("Mon 2 Jan 15:04"), r.End.Local().Format("15:04"), j.Name)
		}
	}
	var adhoc []string
	for _, j := range s.Jobs {
		if !j.Planned && j.Active() && !j.FromHooks() && (*only == "" || strings.EqualFold(j.Project, *only)) {
			adhoc = append(adhoc, fmt.Sprintf("  %d  %s (%s)", j.ID, j.Name, j.State))
		}
	}
	if len(adhoc) > 0 {
		fmt.Println("Unplanned jobs:")
		fmt.Println(strings.Join(adhoc, "\n"))
	}
	return 0
}

func cmdProject(args []string) int {
	if len(args) == 0 {
		args = []string{"ls"}
	}
	switch args[0] {
	case "ls", "list":
		return cmdWeek(nil)
	case "add":
		fs := flag.NewFlagSet("project add", flag.ContinueOnError)
		dir := fs.String("dir", "", "its folder")
		name := ""
		rest := args[1:]
		if len(rest) > 0 && !strings.HasPrefix(rest[0], "-") {
			name, rest = rest[0], rest[1:]
		}
		if fs.Parse(rest) != nil {
			return exitUsage
		}
		var p model.Project
		if err := call("POST", "/api/projects", model.Project{Name: name, Dir: *dir}, &p); err != nil {
			return die(err)
		}
		fmt.Printf("project %s added; book its week with: rota book --project %s …\n", p.Name, p.Name)
		return 0
	case "rm", "remove":
		if len(args) != 2 {
			return dieUsage(errors.New("use: rota project rm NAME"))
		}
		if err := call("DELETE", "/api/projects/"+args[1], nil, nil); err != nil {
			return die(err)
		}
		fmt.Println("removed")
		return 0
	}
	return dieUsage(fmt.Errorf("unknown project command %q", args[0]))
}
