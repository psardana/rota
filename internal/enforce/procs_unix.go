//go:build unix

package enforce

import (
	"os"
	"syscall"
)

func sigterm(pid int) error { return syscall.Kill(pid, syscall.SIGTERM) }

func alive(pid int) bool {
	err := syscall.Kill(pid, 0)
	return err == nil || err == syscall.EPERM
}

func processGroup() int {
	pgid, _ := syscall.Getpgid(os.Getpid())
	return pgid
}
