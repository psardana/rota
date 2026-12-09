package model

import "fmt"

// Holder is the process behind an announced job, so its slot can be freed
// when that process dies without saying it is done.
type Holder struct {
	PID   int    `json:"pid"`
	Start string `json:"start"` // tells it from a later process with the same id
	// PGID, when set, ties the job to a whole process group instead: it holds
	// its slot until every process in the group has ended. PID is then 0,
	// Start is the identity the group's leader had (empty if it had already
	// ended), and Boot tells the group from one made after a restart.
	PGID int    `json:"pgid,omitempty"`
	Boot string `json:"boot,omitempty"`
	// Work means the caller named the process that does the work: the job
	// holds its slot exactly as long as that process lives. Otherwise it is
	// the agent Rota found behind the call, whose work may outlive it.
	Work bool `json:"work,omitempty"`
}

// What names the process or process group, for messages.
func (h Holder) What() string {
	if h.PGID > 0 {
		return fmt.Sprintf("process group %d", h.PGID)
	}
	return fmt.Sprintf("process %d", h.PID)
}
