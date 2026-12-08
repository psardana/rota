package model

// Holder is the process behind an announced job, so its slot can be freed
// when that process dies without saying it is done.
type Holder struct {
	PID   int    `json:"pid"`
	Start string `json:"start"` // tells it from a later process with the same id
	// Work means the caller named the process that does the work: the job
	// holds its slot exactly as long as that process lives. Otherwise it is
	// the agent Rota found behind the call, whose work may outlive it.
	Work bool `json:"work,omitempty"`
}
