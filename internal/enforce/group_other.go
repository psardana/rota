//go:build !darwin && !linux

package enforce

import "errors"

var errGroups = errors.New("Rota cannot follow a process group on this operating system")

func boot() (string, error)           { return "", errGroups }
func groupMembers(int) ([]int, error) { return nil, errGroups }
