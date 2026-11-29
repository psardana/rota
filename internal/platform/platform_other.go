//go:build !darwin && !linux

package platform

import (
	"os"
	"path/filepath"
)

const noun = "computer"

func dataDir() string {
	if d, err := os.UserConfigDir(); err == nil {
		return filepath.Join(d, "Rota")
	}
	return filepath.Join(home(), ".rota")
}

func logDir() string { return filepath.Join(dataDir(), "logs") }
