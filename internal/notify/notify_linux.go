package notify

import (
	"context"
	"os/exec"
	"time"
)

// send asks the desktop's notification service over D-Bus. gdbus ships with
// GLib on nearly every desktop; notify-send (libnotify) is the fallback.
// On a machine with no desktop both fail quietly.
func send(title, text string) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if p, err := exec.LookPath("gdbus"); err == nil {
		err = exec.CommandContext(ctx, p, "call", "--session",
			"--dest", "org.freedesktop.Notifications",
			"--object-path", "/org/freedesktop/Notifications",
			"--method", "org.freedesktop.Notifications.Notify",
			"Rota", "0", "", title, text, "[]", "{}", "-1").Run()
		if err == nil {
			return
		}
	}
	if p, err := exec.LookPath("notify-send"); err == nil {
		_ = exec.CommandContext(ctx, p, "--app-name=Rota", "--", title, text).Run()
	}
}
