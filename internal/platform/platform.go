// Package platform says where Rota keeps its files on this operating system
// and what to call the computer in messages.
package platform

import (
	"os"
	"path/filepath"
)

// DataDir holds the database.
func DataDir() string { return dataDir() }

// LogDir holds the daemon's log file when the service writes one.
func LogDir() string { return logDir() }

// Noun is the word for the computer Rota guards: "Mac" on macOS, "computer" elsewhere.
func Noun() string { return noun }

// The returns Noun with "the" in front, for sentences like "the Mac has been idle".
func The() string { return "the " + noun }

func home() string {
	h, err := os.UserHomeDir()
	if err != nil {
		return "."
	}
	return h
}

// xdg returns $env when it is an absolute path, else ~/fallback.
func xdg(env, fallback string) string {
	if v := os.Getenv(env); filepath.IsAbs(v) {
		return v
	}
	return filepath.Join(home(), fallback)
}
