//go:build !darwin && !linux

package notify

// Other systems have no notifications yet; the in-app feed still has them.
func send(title, text string) {}
