//go:build !darwin && !linux

package sysinfo

import (
	"runtime"

	"github.com/psardana/rota/internal/model"
)

// Other systems are not supported yet. Rota still builds and runs there: it
// knows the core count, and the rest reads as nothing in use and idle unknown.

func readStatic() model.Machine {
	return model.Machine{Cores: runtime.NumCPU(), Model: runtime.GOOS + " " + runtime.GOARCH}
}

func readLoad() load { return load{} }
