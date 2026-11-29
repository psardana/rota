package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestHookSettingsKeepOtherHooks(t *testing.T) {
	p := filepath.Join(t.TempDir(), "settings.json")
	orig := `{"model":"x","hooks":{"PreToolUse":[{"matcher":"Edit","hooks":[{"type":"command","command":"lint.sh"}]}]}}`
	if err := os.WriteFile(p, []byte(orig), 0o600); err != nil {
		t.Fatal(err)
	}
	if ch, err := editHookSettings(p, true); err != nil || !ch {
		t.Fatalf("install: %v %v", ch, err)
	}
	if ch, _ := editHookSettings(p, true); ch {
		t.Fatal("installing twice changes nothing")
	}
	b, _ := os.ReadFile(p)
	var conf map[string]any
	if err := json.Unmarshal(b, &conf); err != nil {
		t.Fatal(err)
	}
	pre := conf["hooks"].(map[string]any)["PreToolUse"].([]any)
	if len(pre) != 2 || conf["model"] != "x" || !strings.Contains(string(b), "lint.sh") {
		t.Fatalf("merged badly: %s", b)
	}
	if _, err := os.Stat(p + ".bak"); err != nil {
		t.Fatal("a backup is kept")
	}
	if ch, err := editHookSettings(p, false); err != nil || !ch {
		t.Fatal("uninstall")
	}
	b, _ = os.ReadFile(p)
	if strings.Contains(string(b), "claude-code.sh") || !strings.Contains(string(b), "lint.sh") || strings.Contains(string(b), "SessionStart") {
		t.Fatalf("uninstall left: %s", b)
	}
}
