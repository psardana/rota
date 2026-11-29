package main

func openURL(u string) error { return runQuiet("/usr/bin/open", u) }
