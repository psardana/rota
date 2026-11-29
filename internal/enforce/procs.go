package enforce

import (
	"bufio"
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"syscall"
	"time"
)

// Proc is one line of the process table.
type Proc struct {
	PID, PPID, PGID int
	CPU             float64 // percent of one core
	RSSKB           int64
	Comm            string
}

// ReadProcs reads the process table with ps, which macOS and Linux both ship.
func ReadProcs() ([]Proc, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	out, err := exec.CommandContext(ctx, "ps", "-axo", "pid=,ppid=,pgid=,pcpu=,rss=,comm=").Output()
	if err != nil {
		return nil, err
	}
	return ParseProcs(string(out)), nil
}

// ParseProcs reads `ps -axo pid=,ppid=,pgid=,pcpu=,rss=,comm=`.
func ParseProcs(out string) []Proc {
	var ps []Proc
	sc := bufio.NewScanner(strings.NewReader(out))
	for sc.Scan() {
		f := strings.Fields(sc.Text())
		if len(f) < 6 {
			continue
		}
		var p Proc
		var err error
		if p.PID, err = strconv.Atoi(f[0]); err != nil {
			continue
		}
		p.PPID, _ = strconv.Atoi(f[1])
		p.PGID, _ = strconv.Atoi(f[2])
		p.CPU, _ = strconv.ParseFloat(strings.ReplaceAll(f[3], ",", "."), 64)
		p.RSSKB, _ = strconv.ParseInt(f[4], 10, 64)
		p.Comm = strings.Join(f[5:], " ")
		ps = append(ps, p)
	}
	return ps
}

// Descendants lists every process below root (not root itself).
func Descendants(ps []Proc, root int) []Proc {
	kids := map[int][]Proc{}
	for _, p := range ps {
		kids[p.PPID] = append(kids[p.PPID], p)
	}
	var out []Proc
	queue := []int{root}
	seen := map[int]bool{root: true}
	for len(queue) > 0 {
		n := queue[0]
		queue = queue[1:]
		for _, k := range kids[n] {
			if seen[k.PID] {
				continue
			}
			seen[k.PID] = true
			out = append(out, k)
			queue = append(queue, k.PID)
		}
	}
	return out
}

// Escaped lists descendants of root that left root's process group (setsid,
// a daemon that forks itself away): pausing or killing the task misses them.
// Processes that were reparented away entirely cannot be seen at all.
func Escaped(ps []Proc, root int) []Proc {
	pgid := 0
	for _, p := range ps {
		if p.PID == root {
			pgid = p.PGID
		}
	}
	if pgid == 0 {
		return nil
	}
	var out []Proc
	for _, p := range Descendants(ps, root) {
		if p.PGID != pgid {
			out = append(out, p)
		}
	}
	return out
}

// Heavy lists the processes below the agent that are busy enough to stop:
// at least cpu percent of a core, or at least ramGB of memory. The agent
// itself, and anything in keep, is never on the list.
func Heavy(ps []Proc, agent int, cpu, ramGB float64, keep map[int]bool) []Proc {
	var out []Proc
	for _, p := range Descendants(ps, agent) {
		if p.PID == agent || keep[p.PID] {
			continue
		}
		if p.CPU >= cpu || float64(p.RSSKB)/(1024*1024) >= ramGB {
			out = append(out, p)
		}
	}
	// Stop the outermost first, so its children see their parent go.
	sort.SliceStable(out, func(a, b int) bool { return out[a].PID < out[b].PID })
	return out
}

// Terminate sends SIGTERM to each process. It refuses the agent's pid.
func Terminate(ps []Proc, agent int) []string {
	var names []string
	for _, p := range ps {
		if p.PID == agent || p.PID <= 1 {
			continue
		}
		if err := syscall.Kill(p.PID, syscall.SIGTERM); err == nil {
			names = append(names, fmt.Sprintf("%s (%d)", filepath.Base(p.Comm), p.PID))
		}
	}
	return names
}

// Alive reports whether a process exists.
func Alive(pid int) bool {
	if pid <= 0 {
		return false
	}
	err := syscall.Kill(pid, 0)
	return err == nil || err == syscall.EPERM
}

// AgentPID walks up from the hook's parent to the agent process whose
// command name matches one of names (for example "claude"). It returns 0
// when no such ancestor is found.
func AgentPID(ps []Proc, start int, names ...string) int {
	byPID := map[int]Proc{}
	for _, p := range ps {
		byPID[p.PID] = p
	}
	for pid, hops := start, 0; pid > 1 && hops < 12; hops++ {
		p, ok := byPID[pid]
		if !ok {
			return 0
		}
		base := strings.ToLower(filepath.Base(p.Comm))
		for _, n := range names {
			if base == n || strings.HasPrefix(base, n+" ") {
				return p.PID
			}
		}
		pid = p.PPID
	}
	return 0
}

// PIDFile is where the shim records a job's process id and group.
func PIDFile(dataDir string, jobID int64) string {
	return filepath.Join(dataDir, "run", strconv.FormatInt(jobID, 10)+".pid")
}

// WritePID records this process for the job.
func WritePID(dataDir string, jobID int64) error {
	p := PIDFile(dataDir, jobID)
	if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
		return err
	}
	pgid, _ := syscall.Getpgid(os.Getpid())
	return os.WriteFile(p, []byte(fmt.Sprintf("%d %d\n", os.Getpid(), pgid)), 0o600)
}

// ReadPID returns the job's recorded process id, or 0.
func ReadPID(dataDir string, jobID int64) int {
	b, err := os.ReadFile(PIDFile(dataDir, jobID))
	if err != nil {
		return 0
	}
	f := strings.Fields(string(b))
	if len(f) == 0 {
		return 0
	}
	n, _ := strconv.Atoi(f[0])
	return n
}
