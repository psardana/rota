package model

import (
	"fmt"
	"regexp"
	"slices"
	"strings"
)

// A named resource is anything only so many jobs may use at once that is not
// CPU, memory or GPU: a login token, a port, a shared database, a repo's git
// lock. Rota only knows what jobs declare; it does not look for the thing.

var resourceName = regexp.MustCompile(`^[a-z0-9][a-z0-9._:-]{0,63}$`)

// ResourceName cleans a resource's name.
func ResourceName(s string) (string, error) {
	s = strings.ToLower(strings.TrimSpace(s))
	if !resourceName.MatchString(s) {
		return "", fmt.Errorf("resource name %q: use letters, digits, . _ : and -, at most 64", s)
	}
	return s, nil
}

// ResourceNames cleans a job's list, sorted and without repeats.
func ResourceNames(list []string) ([]string, error) {
	var out []string
	for _, s := range list {
		if strings.TrimSpace(s) == "" {
			continue
		}
		n, err := ResourceName(s)
		if err != nil {
			return nil, err
		}
		out = append(out, n)
	}
	slices.Sort(out)
	out = slices.Compact(out)
	if len(out) > 16 {
		return nil, fmt.Errorf("a job can need at most 16 named resources")
	}
	return out, nil
}
