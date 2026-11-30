package enforce

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

// Pueue drives pueue (github.com/Nukesor/pueue) through its command line.
type Pueue struct {
	Bin string // path to the pueue command; found on first use when empty

	version string
}

// Name is "pueue".
func (p *Pueue) Name() string { return "pueue" }

// FindPueue looks for the pueue command on PATH and in Homebrew's usual
// places, since a launchd service starts with a short PATH.
func FindPueue() string {
	if b, err := exec.LookPath("pueue"); err == nil {
		return b
	}
	for _, d := range []string{"/opt/homebrew/bin", "/usr/local/bin", "/home/linuxbrew/.linuxbrew/bin", filepath.Join(os.Getenv("HOME"), ".cargo", "bin")} {
		b := filepath.Join(d, "pueue")
		if fi, err := os.Stat(b); err == nil && !fi.IsDir() && fi.Mode()&0o111 != 0 {
			return b
		}
	}
	return ""
}

func (p *Pueue) run(env []string, args ...string) ([]byte, error) {
	if p.Bin == "" {
		p.Bin = FindPueue()
	}
	if p.Bin == "" {
		return nil, ErrMissing
	}
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, p.Bin, args...)
	cmd.Env = append(os.Environ(), env...)
	var stdout, stderr bytes.Buffer
	cmd.Stdout, cmd.Stderr = &stdout, &stderr
	if err := cmd.Run(); err != nil {
		msg := strings.TrimSpace(stderr.String())
		if msg == "" {
			msg = strings.TrimSpace(stdout.String())
		}
		if strings.Contains(msg, "connect") || strings.Contains(msg, "socket") || strings.Contains(msg, "No such file") {
			return nil, fmt.Errorf("%w (%s)", ErrMissing, msg)
		}
		return nil, fmt.Errorf("pueue %s: %v: %s", args[0], err, msg)
	}
	return stdout.Bytes(), nil
}

// Version is what `pueue --version` prints, read once.
func (p *Pueue) Version() string {
	if p.version == "" {
		if out, err := p.run(nil, "--version"); err == nil {
			p.version = strings.TrimSpace(strings.TrimPrefix(strings.TrimSpace(string(out)), "pueue"))
		}
	}
	return p.version
}

// Check runs `pueue status`, which fails when the pueued daemon is not running.
func (p *Pueue) Check() error {
	_, err := p.run(nil, "status", "--json")
	return err
}

// Add holds the command as a stashed task in the group.
func (p *Pueue) Add(s Spec) (int64, error) {
	args := []string{"add", "--stashed", "--print-task-id"}
	if s.Group != "" {
		args = append(args, "--group", s.Group)
	}
	if s.Label != "" {
		args = append(args, "--label", s.Label)
	}
	if s.Dir != "" {
		args = append(args, "--working-directory", s.Dir)
	}
	args = append(args, "--", s.Command)
	out, err := p.run(s.Env, args...)
	if err != nil {
		return -1, err
	}
	id, err := strconv.ParseInt(strings.TrimSpace(string(out)), 10, 64)
	if err != nil {
		return -1, fmt.Errorf("pueue add printed %q, not a task id", strings.TrimSpace(string(out)))
	}
	return id, nil
}

func idArg(id int64) string { return strconv.FormatInt(id, 10) }

// Start enqueues a stashed task, so the group's parallel limit still applies.
func (p *Pueue) Start(id int64) error { _, err := p.run(nil, "enqueue", idArg(id)); return err }

// Pause stops the task's process group where it is.
func (p *Pueue) Pause(id int64) error { _, err := p.run(nil, "pause", idArg(id)); return err }

// Resume continues a paused task.
func (p *Pueue) Resume(id int64) error { _, err := p.run(nil, "start", idArg(id)); return err }

// Kill signals the task's process group.
func (p *Pueue) Kill(id int64, signal string) error {
	if signal == "" {
		signal = "SIGTERM"
	}
	_, err := p.run(nil, "kill", "--signal", signal, idArg(id))
	if err != nil && !errors.Is(err, ErrMissing) {
		// A task that never started cannot be killed, only removed.
		if _, rerr := p.run(nil, "remove", idArg(id)); rerr == nil {
			return nil
		}
	}
	return err
}

// EnsureGroup adds the group (ignoring "already exists") and sets its limit.
func (p *Pueue) EnsureGroup(name string, parallel int) error {
	if parallel < 0 {
		parallel = 0
	}
	if _, err := p.run(nil, "group", "add", "--parallel", strconv.Itoa(parallel), name); err != nil {
		if errors.Is(err, ErrMissing) {
			return err
		}
		if !strings.Contains(strings.ToLower(err.Error()), "exist") {
			return err
		}
	}
	_, err := p.run(nil, "parallel", "--group", name, strconv.Itoa(parallel))
	return err
}

// Tasks reads `pueue status --json`.
func (p *Pueue) Tasks() (map[int64]Task, error) {
	out, err := p.run(nil, "status", "--json")
	if err != nil {
		return nil, err
	}
	return ParseStatus(out)
}

// Log reads the task's whole output.
func (p *Pueue) Log(id int64) ([]byte, error) {
	out, err := p.run(nil, "log", "--json", "--full", idArg(id))
	if err != nil {
		return nil, err
	}
	var logs map[string]struct {
		Output string `json:"output"`
	}
	if err := json.Unmarshal(out, &logs); err != nil {
		return nil, fmt.Errorf("pueue log: %s", strings.TrimSpace(string(out)))
	}
	l, ok := logs[idArg(id)]
	if !ok {
		return nil, fmt.Errorf("pueue has no log for task %d", id)
	}
	return []byte(l.Output), nil
}

// ParseStatus reads the JSON that `pueue status --json` prints. It accepts
// both the older shape ("Queued", {"Done": "Success"}) and the newer one,
// where each status carries its times ({"Done": {"result": "Success", …}}).
func ParseStatus(data []byte) (map[int64]Task, error) {
	var st struct {
		Tasks map[string]struct {
			ID     int64           `json:"id"`
			Status json.RawMessage `json:"status"`
		} `json:"tasks"`
	}
	if err := json.Unmarshal(data, &st); err != nil {
		return nil, fmt.Errorf("pueue status: %v", err)
	}
	out := map[int64]Task{}
	for k, t := range st.Tasks {
		id := t.ID
		if n, err := strconv.ParseInt(k, 10, 64); err == nil {
			id = n
		}
		task := Task{ID: id}
		name, val := variant(t.Status)
		switch name {
		case "Stashed", "Locked":
			task.Status = TaskStashed
		case "Queued":
			task.Status = TaskQueued
		case "Running":
			task.Status = TaskRunning
		case "Paused":
			task.Status = TaskPaused
		case "Done":
			task.Status = TaskDone
			var inner struct {
				Result json.RawMessage `json:"result"`
			}
			res := val
			if json.Unmarshal(val, &inner) == nil && len(inner.Result) > 0 {
				res = inner.Result
			}
			rname, rval := variant(res)
			task.Result = rname
			task.OK = rname == "Success"
			if rname == "Failed" {
				var code int
				if json.Unmarshal(rval, &code) == nil {
					task.Exit = code
				} else {
					task.Exit = 1
				}
			} else if !task.OK {
				task.Exit = 1
				if rname == "Killed" {
					task.Exit = 143
				}
			}
		default:
			task.Status = strings.ToLower(name)
		}
		out[id] = task
	}
	return out, nil
}

// variant reads an externally tagged enum: "Name" or {"Name": value}.
func variant(raw json.RawMessage) (string, json.RawMessage) {
	var s string
	if json.Unmarshal(raw, &s) == nil {
		return s, nil
	}
	var m map[string]json.RawMessage
	if json.Unmarshal(raw, &m) == nil {
		for k, v := range m {
			return k, v
		}
	}
	return "", nil
}
