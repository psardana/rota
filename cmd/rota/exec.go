package main

import (
	"context"
	"os/exec"
	"time"
)

// execOutput runs a helper program with a short timeout and returns its output.
func execOutput(name string, args ...string) (string, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	out, err := exec.CommandContext(ctx, name, args...).Output()
	return string(out), err
}
