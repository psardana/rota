//go:build !darwin && !linux

package enforce

import "errors"

func identity(int) (string, error) {
	return "", errors.New("Rota cannot follow a process on this operating system")
}
