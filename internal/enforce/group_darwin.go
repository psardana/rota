package enforce

import (
	"fmt"

	"golang.org/x/sys/unix"
)

func boot() (string, error) {
	tv, err := unix.SysctlTimeval("kern.boottime")
	if err != nil {
		return "", err
	}
	return fmt.Sprintf("%d.%06d", tv.Sec, tv.Usec), nil
}

func groupMembers(pgid int) ([]int, error) {
	ks, err := unix.SysctlKinfoProcSlice("kern.proc.pgrp", pgid)
	if err != nil {
		return nil, err
	}
	var out []int
	for _, k := range ks {
		if k.Proc.P_stat != zombie && int(k.Eproc.Pgid) == pgid {
			out = append(out, int(k.Proc.P_pid))
		}
	}
	return out, nil
}
