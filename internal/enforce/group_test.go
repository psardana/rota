//go:build darwin || linux

package enforce

import (
	"os/exec"
	"slices"
	"syscall"
	"testing"
	"time"
)

// group starts a shell in a new process group that leaves a child running in
// the background, and returns the group's id.
func group(t *testing.T, script string) (int, *exec.Cmd) {
	t.Helper()
	cmd := exec.Command("sh", "-c", script)
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	pgid := cmd.Process.Pid
	t.Cleanup(func() { _ = syscall.Kill(-pgid, syscall.SIGKILL); _ = cmd.Wait() })
	return pgid, cmd
}

func until(t *testing.T, what string, ok func() bool) {
	t.Helper()
	for end := time.Now().Add(5 * time.Second); !ok(); time.Sleep(20 * time.Millisecond) {
		if time.Now().After(end) {
			t.Fatal(what)
		}
	}
}

func TestGroupOutlivesItsLeader(t *testing.T) {
	pgid, cmd := group(t, "sleep 300 & sleep 300")
	until(t, "the leader and its child should both be in the group", func() bool {
		m, _ := GroupMembers(pgid)
		return len(m) >= 2 && slices.Contains(m, pgid)
	})
	leader, err := Identity(pgid)
	if err != nil {
		t.Fatal(err)
	}
	boot := Boot()
	if boot == "" {
		t.Fatal("no boot identity")
	}
	if GroupGone(pgid, leader, boot) {
		t.Fatal("a running group is not gone")
	}
	if !GroupGone(pgid, "another start time", boot) {
		t.Fatal("a group led by another process is a new group")
	}
	if !GroupGone(pgid, leader, "an earlier boot") {
		t.Fatal("a group from before a restart is gone")
	}
	// kill -9 the leader alone: its background child stays in the group.
	_ = cmd.Process.Kill()
	_ = cmd.Wait()
	until(t, "the leader should have left", func() bool {
		m, _ := GroupMembers(pgid)
		return !slices.Contains(m, pgid)
	})
	if GroupGone(pgid, leader, boot) {
		t.Fatal("the background child still runs, so the group is not gone")
	}
	_ = syscall.Kill(-pgid, syscall.SIGKILL)
	until(t, "an empty group is gone", func() bool { return GroupGone(pgid, leader, boot) })
}

func TestGroupEscaped(t *testing.T) {
	ps := []Proc{
		{PID: 10, PPID: 1, PGID: 10},
		{PID: 11, PPID: 10, PGID: 10},
		{PID: 12, PPID: 11, PGID: 12}, // setsid
		{PID: 13, PPID: 12, PGID: 12},
		{PID: 20, PPID: 1, PGID: 20},
	}
	var got []int
	for _, p := range GroupEscaped(ps, 10) {
		got = append(got, p.PID)
	}
	if !slices.Equal(got, []int{12, 13}) {
		t.Fatalf("got %v", got)
	}
}
