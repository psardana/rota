package notify

import (
	"strings"
	"testing"

	"github.com/godbus/dbus/v5"
)

func TestNotifyArgsMatchSignature(t *testing.T) {
	args := notifyArgs("Rota", "-1 starts with a dash")
	if got := dbus.SignatureOf(args...).String(); got != "susssasa{sv}i" {
		t.Fatalf("signature %q, want susssasa{sv}i", got)
	}
	if args[3] != "Rota" || args[4] != "-1 starts with a dash" {
		t.Fatalf("title and text not passed through: %v", args)
	}
}

func TestCleanKeepsOneLine(t *testing.T) {
	got := clean("a\nb" + strings.Repeat("x", 300))
	if strings.Contains(got, "\n") || len([]rune(got)) > 240 {
		t.Fatalf("clean gave %q", got)
	}
}
