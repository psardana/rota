package main

import "fmt"

func openURL(u string) error {
	if err := runQuiet("xdg-open", u); err != nil {
		return fmt.Errorf("could not open a browser; open %s yourself", u)
	}
	return nil
}
