// Package notify posts macOS notifications.
package notify

import (
	"context"
	"os/exec"
	"strings"
	"time"
)

// Mac shows a notification in Notification Center. Failures are ignored:
// the in-app feed always has the same text.
func Mac(title, text string) {
	script := `on run argv
display notification (item 2 of argv) with title (item 1 of argv)
end run`
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	_ = exec.CommandContext(ctx, "/usr/bin/osascript", "-e", script, clean(title), clean(text)).Run()
}

func clean(s string) string {
	s = strings.ReplaceAll(s, "\n", " ")
	if len(s) > 240 {
		s = s[:237] + "…"
	}
	return s
}
