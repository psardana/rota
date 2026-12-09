//go:build unix

package main

import (
	"errors"
	"flag"
	"fmt"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"time"

	"golang.org/x/sys/unix"

	"github.com/psardana/rota/internal/enforce"
	"github.com/psardana/rota/internal/gate"
	"github.com/psardana/rota/internal/server"
)

const holdUsage = "use: rota hold [ID | --name NAME [add options]] [--timeout 12h] -- COMMAND [ARGS]"

// jobEnv tells a command started by rota hold which job it belongs to, so it
// can check in by itself.
const jobEnv = "ROTA_JOB"

// cmdHold announces a job (or takes one already announced), waits for its go,
// runs the command in a process group of its own and holds the job until
// every process in that group has ended, children left in the background
// included. Then it says the job is done and exits with the command's status.
func cmdHold(args []string) int {
	i := slices.Index(args, "--")
	if i < 0 || i == len(args)-1 {
		return dieUsage(errors.New(holdUsage))
	}
	opts, command := args[:i], args[i+1:]
	fs := flag.NewFlagSet("hold", flag.ContinueOnError)
	build := jobOptions(fs, false)
	timeout := fs.Duration("timeout", 12*time.Hour, "give up waiting for a go after this long (exit 75)")
	var id int64
	if len(opts) > 0 && !strings.HasPrefix(opts[0], "-") {
		n, err := strconv.ParseInt(strings.TrimPrefix(opts[0], "#"), 10, 64)
		if err != nil || n <= 0 {
			return dieUsage(fmt.Errorf("%q is not a job id; %s", opts[0], holdUsage))
		}
		id, opts = n, opts[1:]
	}
	if fs.Parse(opts) != nil {
		return exitUsage
	}
	if fs.NArg() > 0 {
		return dieUsage(errors.New(holdUsage))
	}
	by, err := caller(holderFlags{pid: new(string), pgid: new(string)})
	if err != nil {
		return dieUsage(err)
	}
	sigs := make(chan os.Signal, 4)
	signal.Notify(sigs, os.Interrupt, syscall.SIGTERM, syscall.SIGHUP, syscall.SIGQUIT)
	defer signal.Stop(sigs)

	ours := id == 0 // a job this command announced is taken off the list if it never starts
	if ours {
		j, err := build(filepath.Base(command[0]))
		if err != nil {
			return die(err)
		}
		if j.Detail == "" {
			j.Detail = strings.Join(command, " ")
		}
		var a server.Answer
		if err := announce(j, by, false, &a); err != nil {
			return die(err)
		}
		id = a.Job.ID
		fmt.Fprintf(os.Stderr, "rota: job %d\n", id)
	}
	if code := holdWait(id, by, *timeout, sigs); code != exitGo {
		if ours {
			_ = call("POST", fmt.Sprintf("/api/jobs/%d/cancel", id), nil, nil)
		}
		return code
	}

	cmd := exec.Command(command[0], command[1:]...)
	cmd.Stdin, cmd.Stdout, cmd.Stderr = os.Stdin, os.Stdout, os.Stderr
	cmd.Env = append(os.Environ(), fmt.Sprintf("%s=%d", jobEnv, id))
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	tty := foreground()
	if tty {
		// Keyboard input and Ctrl-C go to the command, as without rota hold.
		cmd.SysProcAttr.Foreground, cmd.SysProcAttr.Ctty = true, 0
	}
	if err := cmd.Start(); err != nil {
		holdDone(id, "failed", err.Error())
		fmt.Fprintln(os.Stderr, "rota:", err)
		return 127
	}
	pgid := cmd.Process.Pid
	if err := call("POST", fmt.Sprintf("/api/jobs/%d/checkin", id), server.Caller{PGID: pgid}, nil); err != nil && len(groupNames(pgid)) > 0 {
		// A command that has already ended needs no tie; anything else does.
		fmt.Fprintf(os.Stderr, "rota: could not tie job %d to the command's process group: %v\n", id, err)
	}

	exited := make(chan error, 1)
	go func() { exited <- cmd.Wait() }()
	code := -1
	checkin := time.NewTicker(defaultCheck)
	defer checkin.Stop()
	poll := time.NewTicker(500 * time.Millisecond)
	defer poll.Stop()
	strays := map[int]bool{}
	lastAnswer, lastLook := "", time.Time{}
	for {
		select {
		case sig := <-sigs:
			// Pass it on to the whole group, children in the background included.
			_ = syscall.Kill(-pgid, sig.(syscall.Signal))
		case err := <-exited:
			if tty {
				reclaim()
			}
			code = exitStatus(cmd.ProcessState, err)
			if left := groupNames(pgid); len(left) > 0 {
				fmt.Fprintf(os.Stderr, "rota: %s exited with status %d; job %d holds its share until what it left running ends: %s\n",
					filepath.Base(command[0]), code, id, strings.Join(left, ", "))
			}
		case <-checkin.C:
			var a server.Answer
			if err := call("POST", fmt.Sprintf("/api/jobs/%d/checkin", id), server.Caller{PGID: pgid}, &a); err == nil {
				msg := sayDecision(a.Decision)
				if a.Decision.Verdict != gate.Continue && msg != lastAnswer {
					fmt.Fprintf(os.Stderr, "rota: job %d: %s\n", id, msg)
				}
				lastAnswer = msg
			}
		case <-poll.C:
		}
		if code >= 0 {
			if m, err := enforce.GroupMembers(pgid); err == nil && len(m) == 0 {
				break
			}
		}
		if time.Since(lastLook) >= 10*time.Second {
			lastLook = time.Now()
			warnStrays(pgid, strays)
		}
	}
	result, note := "ok", ""
	if code != 0 {
		result, note = "failed", fmt.Sprintf("%s exited with status %d", filepath.Base(command[0]), code)
	}
	holdDone(id, result, note)
	return code
}

// holdWait blocks until the job may go. A signal stops the wait.
func holdWait(id int64, by server.Caller, timeout time.Duration, sigs <-chan os.Signal) int {
	deadline := time.Now().Add(timeout)
	last := ""
	for {
		var a server.Answer
		err := call("POST", fmt.Sprintf("/api/jobs/%d/ask", id), by, &a)
		switch {
		case err != nil:
			return die(err) // never start heavy work without an answer
		case a.Decision.Verdict == gate.Go || a.Decision.Verdict == gate.Continue:
			return exitGo
		}
		if msg := sayDecision(a.Decision); msg != last {
			fmt.Fprintf(os.Stderr, "rota: job %d: %s\n", id, msg)
			last = msg
		}
		if time.Now().After(deadline) {
			fmt.Fprintln(os.Stderr, "rota: still waiting; gave up after", timeout)
			return exitWait
		}
		select {
		case sig := <-sigs:
			fmt.Fprintf(os.Stderr, "rota: stopped waiting (%v)\n", sig)
			return 128 + int(sig.(syscall.Signal))
		case <-time.After(30 * time.Second):
		}
	}
}

func holdDone(id int64, result, note string) {
	// The command may have said it was done by itself; that is fine.
	_ = call("POST", fmt.Sprintf("/api/jobs/%d/done", id), map[string]string{"result": result, "note": note}, nil)
}

func exitStatus(st *os.ProcessState, err error) int {
	if st == nil {
		return exitErr
	}
	if ws, ok := st.Sys().(syscall.WaitStatus); ok && ws.Signaled() {
		return 128 + int(ws.Signal())
	}
	return st.ExitCode()
}

// groupNames lists what is still running in the group, for a message.
func groupNames(pgid int) []string {
	ps, err := enforce.ReadProcs()
	if err != nil {
		return nil
	}
	var out []string
	for _, p := range ps {
		if p.PGID == pgid {
			out = append(out, fmt.Sprintf("%s (%d)", filepath.Base(p.Comm), p.PID))
		}
	}
	return out
}

// warnStrays says once about each process the command started that left its
// group. Rota cannot follow those.
func warnStrays(pgid int, seen map[int]bool) {
	ps, err := enforce.ReadProcs()
	if err != nil {
		return
	}
	var names []string
	for _, p := range enforce.GroupEscaped(ps, pgid) {
		if !seen[p.PID] {
			seen[p.PID] = true
			names = append(names, fmt.Sprintf("%s (%d)", filepath.Base(p.Comm), p.PID))
		}
	}
	if len(names) > 0 {
		fmt.Fprintf(os.Stderr, "rota: warning: %s left the command's process group. Rota does not follow them: the job ends when the group is empty, even if they still run.\n", strings.Join(names, ", "))
	}
}

// foreground reports whether rota hold runs in the terminal's foreground, so
// the command can take the terminal over.
func foreground() bool {
	pg, err := unix.IoctlGetInt(0, unix.TIOCGPGRP)
	return err == nil && pg == syscall.Getpgrp()
}

// reclaim gives the terminal back to rota hold's own group once the command
// has exited, so the shell that started it finds it as it left it.
func reclaim() {
	signal.Ignore(syscall.SIGTTOU)
	defer signal.Reset(syscall.SIGTTOU)
	_ = unix.IoctlSetPointerInt(0, unix.TIOCSPGRP, syscall.Getpgrp())
}
