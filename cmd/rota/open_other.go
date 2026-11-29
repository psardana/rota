//go:build !darwin && !linux

package main

import "fmt"

func openURL(u string) error {
	fmt.Println("Open", u, "in a browser.")
	return nil
}
