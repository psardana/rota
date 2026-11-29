package notify

import (
	"context"
	"os/exec"
	"time"
)

// send shows a notification in Notification Center.
func send(title, text string) {
	script := `on run argv
display notification (item 2 of argv) with title (item 1 of argv)
end run`
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	_ = exec.CommandContext(ctx, "/usr/bin/osascript", "-e", script, title, text).Run()
}
