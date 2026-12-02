package notify

import (
	"context"
	"os/exec"
	"time"

	"github.com/godbus/dbus/v5"
)

// send asks the desktop's notification service over D-Bus, directly, so no
// helper program has to parse the arguments. notify-send (libnotify) is the
// fallback. On a machine with no desktop both fail quietly.
func send(title, text string) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if sendDBus(ctx, title, text) == nil {
		return
	}
	if p, err := exec.LookPath("notify-send"); err == nil {
		_ = exec.CommandContext(ctx, p, "--app-name=Rota", "--", title, text).Run()
	}
}

func sendDBus(ctx context.Context, title, text string) error {
	conn, err := dbus.ConnectSessionBus(dbus.WithContext(ctx))
	if err != nil {
		return err
	}
	defer conn.Close()
	obj := conn.Object("org.freedesktop.Notifications", "/org/freedesktop/Notifications")
	return obj.CallWithContext(ctx, "org.freedesktop.Notifications.Notify", 0, notifyArgs(title, text)...).Err
}
