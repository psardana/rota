package enforce

import "errors"

// Boot names this boot of the machine, so a hold kept from before a reboot
// is not mistaken for a process group that only got the same id since. It is
// empty when Rota cannot tell.
func Boot() string {
	b, err := boot()
	if err != nil {
		return ""
	}
	return b
}

// GroupMembers lists the processes in a process group that have not ended.
// A process that has ended but was not collected yet does not count.
func GroupMembers(pgid int) ([]int, error) {
	if pgid <= 1 {
		return nil, nil
	}
	if !groupAlive(pgid) {
		return nil, nil // the fast answer: nothing at all is left in it
	}
	return groupMembers(pgid)
}

// GroupGone reports whether the process group a job was tied to has emptied.
// leader is the identity its leader had when the hold began, or empty if the
// leader had already ended then; boot is Boot() at that time. A group that
// now has a different leader, or that the machine was restarted under, is a
// new group with an old id. When it cannot tell, it says no: freeing a slot
// that is still in use is worse than freeing one late.
func GroupGone(pgid int, leader, boot string) bool {
	if now := Boot(); boot != "" && now != "" && now != boot {
		return true
	}
	members, err := GroupMembers(pgid)
	if err != nil {
		return false
	}
	if len(members) == 0 {
		return true
	}
	for _, m := range members {
		if m != pgid {
			continue
		}
		// Only a process whose id is the group's can lead it, so a living
		// leader tells an old group from a new one.
		id, err := Identity(pgid)
		if err != nil {
			return errors.Is(err, ErrGone) && len(members) == 1
		}
		return id != leader
	}
	return false
}

// GroupEscaped lists processes started from inside the group that left it
// (setsid, a daemon that forks itself away). Rota cannot follow them, so they
// may keep using the machine after the group has emptied. A process that was
// also reparented away from the group cannot be seen at all.
func GroupEscaped(ps []Proc, pgid int) []Proc {
	var out []Proc
	seen := map[int]bool{}
	for _, p := range ps {
		if p.PGID != pgid {
			continue
		}
		for _, d := range Descendants(ps, p.PID) {
			if d.PGID != pgid && !seen[d.PID] {
				seen[d.PID] = true
				out = append(out, d)
			}
		}
	}
	return out
}
