// Package notify posts desktop notifications. Failures are ignored: the
// in-app feed always has the same text.
package notify

import "strings"

// Send shows a notification the way this operating system does.
func Send(title, text string) { send(clean(title), clean(text)) }

func clean(s string) string {
	s = strings.ReplaceAll(s, "\n", " ")
	if len(s) > 240 {
		s = s[:237] + "…"
	}
	return s
}
