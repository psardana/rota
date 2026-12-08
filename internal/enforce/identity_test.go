//go:build darwin || linux

package enforce

import (
	"errors"
	"os"
	"os/exec"
	"testing"
	"time"
)

func TestIdentityFollowsOneProcess(t *testing.T) {
	cmd := exec.Command("sleep", "60")
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	pid := cmd.Process.Pid
	id, err := Identity(pid)
	if err != nil || id == "" || Gone(pid, id) {
		t.Fatalf("a running process: %q %v", id, err)
	}
	if !Gone(pid, "another start time") {
		t.Fatal("the same id with another start time is another process")
	}
	_ = cmd.Process.Kill()
	// Nobody has collected it yet, so its id still exists.
	for end := time.Now().Add(5 * time.Second); !Gone(pid, id); time.Sleep(10 * time.Millisecond) {
		if time.Now().After(end) {
			t.Fatal("a killed process that was not collected should count as gone")
		}
	}
	_ = cmd.Wait()
	if _, err := Identity(pid); !errors.Is(err, ErrGone) {
		t.Fatalf("want gone, got %v", err)
	}
	if me, err := Identity(os.Getpid()); err != nil || Gone(os.Getpid(), me) {
		t.Fatalf("this test is running: %v", err)
	}
}
