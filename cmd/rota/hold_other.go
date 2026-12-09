//go:build !unix

package main

import "errors"

func cmdHold([]string) int {
	return die(errors.New("rota hold needs macOS or Linux"))
}
