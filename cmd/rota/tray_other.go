//go:build !linux

package main

import (
	"errors"
	"runtime"
)

func cmdTray(args []string) int {
	if runtime.GOOS == "darwin" {
		return die(errors.New("on macOS the menu bar app shows Rota: make install-menubar"))
	}
	return die(errors.New("the tray icon is not available on " + runtime.GOOS + " yet"))
}
