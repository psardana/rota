package enforce

import (
	"context"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

// A command counts as heavy once everything it started uses this much
// together, for NoticeAfter without a break.
const (
	NoticeCPU   = 3.0 // cores
	NoticeRAMGB = 8.0
	NoticeAfter = 30 * time.Second
)

// Load is what one command of an agent uses, with everything it started.
type Load struct {
	Root  int // the agent's direct child
	Top   int // the process using the most
	Name  string
	CPU   float64 // cores
	RAMGB float64
}

// Heavy reports whether the command uses enough to count right now.
func (l Load) Heavy() bool { return l.CPU >= NoticeCPU || l.RAMGB >= NoticeRAMGB }

// Loads adds up the process table for each command below the agent.
func Loads(ps []Proc, agent int) []Load {
	var out []Load
	for _, root := range ps {
		if root.PPID != agent || root.PID == agent {
			continue
		}
		l := Load{Root: root.PID}
		most := -1.0
		for _, p := range append([]Proc{root}, Descendants(ps, root.PID)...) {
			cpu, ram := p.CPU/100, float64(p.RSSKB)/(1024*1024)
			l.CPU += cpu
			l.RAMGB += ram
			if share := cpu/NoticeCPU + ram/NoticeRAMGB; share > most {
				most, l.Top, l.Name = share, p.PID, filepath.Base(p.Comm)
			}
		}
		out = append(out, l)
	}
	return out
}

// CommandLine returns a process's command line, or "".
func CommandLine(pid int) string {
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	out, err := exec.CommandContext(ctx, "ps", "-o", "command=", "-p", strconv.Itoa(pid)).Output()
	if err != nil {
		return ""
	}
	return strings.TrimSpace(string(out))
}
