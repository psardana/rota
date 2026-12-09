//go:build !unix

package enforce

import "os"

func sigterm(pid int) error {
	p, err := os.FindProcess(pid)
	if err != nil {
		return err
	}
	return p.Kill()
}

func alive(pid int) bool {
	p, err := os.FindProcess(pid)
	if err != nil {
		return false
	}
	_ = p.Release()
	return true
}

func processGroup() int { return 0 }

func groupAlive(int) bool { return true }
