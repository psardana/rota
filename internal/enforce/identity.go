package enforce

import "errors"

// ErrGone means the process has ended.
var ErrGone = errors.New("the process is not running")

// Identity names one process for good: its start time goes with its id, so a
// later process that gets the same id, even after a reboot, is not mistaken
// for it. It returns ErrGone for a process that has ended, also when its
// parent has not collected it yet.
func Identity(pid int) (string, error) {
	if pid <= 0 || !alive(pid) {
		return "", ErrGone
	}
	return identity(pid)
}

// Gone reports whether the process that had this identity has ended. When it
// cannot tell, it says no: freeing a slot that is still in use is worse than
// freeing one late.
func Gone(pid int, id string) bool {
	now, err := Identity(pid)
	if err != nil {
		return errors.Is(err, ErrGone)
	}
	return now != id
}
