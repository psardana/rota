// Package sysinfo reads the computer's CPU, memory, GPU and idle time. Each
// operating system has its own file; none of them needs privileges.
package sysinfo

import (
	"context"
	"os/exec"
	"time"

	"github.com/psardana/rota/internal/model"
)

// load is one reading of what changes from second to second.
type load struct {
	cpu, ramGB, gpuPct, idleSec float64
	idleKnown                   bool
}

func run(name string, args ...string) string {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	out, err := exec.CommandContext(ctx, name, args...).Output()
	if err != nil {
		return ""
	}
	return string(out)
}

// Static reads what does not change while the machine is up.
func Static() model.Machine { return readStatic() }

// Complete reads again whatever a static reading is missing. Right after a login the
// machine can be too busy to answer in time, and a machine with no memory lets no job go.
func Complete(base model.Machine) model.Machine {
	if base.Cores > 0 && base.RAMGB > 0 && base.Model != "" {
		return base
	}
	m := readStatic()
	if base.Cores == 0 {
		base.Cores = m.Cores
	}
	if base.RAMGB == 0 {
		base.RAMGB = m.RAMGB
	}
	if base.Model == "" {
		base.Model = m.Model
	}
	return base
}

// Sample adds the current load to a static reading.
func Sample(base model.Machine) model.Machine {
	m := base
	m.At = time.Now()
	l := readLoad()
	m.CPUUsed = l.cpu
	m.RAMUsedGB = l.ramGB
	m.GPUPct = l.gpuPct
	m.IdleSec = l.idleSec
	m.IdleUnknown = !l.idleKnown
	return m
}
