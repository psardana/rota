//go:build !darwin && !linux

package main

import "errors"

func installService(bin string, port int) error {
	return errors.New("Rota can't install a background service on this system yet. Start it at login with: " + bin + " daemon")
}

func removeService() error { return nil }

func serviceStatus() ([]string, bool) { return nil, false }
