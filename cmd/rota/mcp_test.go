package main

import (
	"bytes"
	"encoding/json"
	"reflect"
	"strings"
	"testing"
)

func TestMCPHandshakeAndList(t *testing.T) {
	in := strings.Join([]string{
		`{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-03-26"}}`,
		`{"jsonrpc":"2.0","method":"notifications/initialized"}`,
		`{"jsonrpc":"2.0","id":2,"method":"tools/list"}`,
		`{"jsonrpc":"2.0","id":3,"method":"nope"}`,
		`not json`,
	}, "\n")
	var out bytes.Buffer
	serveMCP(strings.NewReader(in), &out)
	lines := strings.Split(strings.TrimSpace(out.String()), "\n")
	if len(lines) != 4 {
		t.Fatalf("want 4 replies (the notification gets none), got %d:\n%s", len(lines), out.String())
	}
	var init struct {
		Result struct {
			ProtocolVersion string
			ServerInfo      struct{ Name string }
		}
	}
	_ = json.Unmarshal([]byte(lines[0]), &init)
	if init.Result.ProtocolVersion != "2025-03-26" || init.Result.ServerInfo.Name != "rota" {
		t.Errorf("initialize reply: %s", lines[0])
	}
	var list struct {
		Result struct{ Tools []struct{ Name string } }
	}
	_ = json.Unmarshal([]byte(lines[1]), &list)
	if len(list.Result.Tools) != len(mcpTools) || list.Result.Tools[1].Name != "rota_announce" {
		t.Errorf("tools/list reply: %s", lines[1])
	}
	if !strings.Contains(lines[2], "-32601") || !strings.Contains(lines[3], "-32700") {
		t.Errorf("error replies: %s / %s", lines[2], lines[3])
	}
}

func TestMCPToolArgs(t *testing.T) {
	build := func(name string, a mcpArgs) ([]string, error) {
		for _, tl := range mcpTools {
			if tl.Name == name {
				return tl.build(a)
			}
		}
		t.Fatalf("no tool %s", name)
		return nil, nil
	}
	got, err := build("rota_announce", mcpArgs{"name": "web: e2e", "est": "40m", "cpu": 4.0, "usage": []any{"claude:20"}})
	want := []string{"add", "--ask", "--name", "web: e2e", "--est", "40m", "--cpu", "4", "--usage", "claude:20"}
	if err != nil || !reflect.DeepEqual(got, want) {
		t.Errorf("announce: %q, %v", got, err)
	}
	if got, err := build("rota_done", mcpArgs{"id": 7.0, "result": "paused", "note": "at step 3"}); err != nil ||
		!reflect.DeepEqual(got, []string{"done", "7", "--paused", "--note", "at step 3"}) {
		t.Errorf("done: %q, %v", got, err)
	}
	if _, err := build("rota_done", mcpArgs{"id": 7.0, "result": "maybe"}); err == nil {
		t.Error("done accepted a bad result")
	}
	if _, err := build("rota_checkin", mcpArgs{"id": "abc"}); err == nil {
		t.Error("checkin accepted a bad id")
	}
	if _, err := build("rota_book", mcpArgs{"name": "x", "est": "1h"}); err == nil {
		t.Error("book accepted neither at nor cron")
	}
	if got, _ := build("rota_book", mcpArgs{"name": "nightly", "est": "1h", "cron": "0 2 * * *"}); got[len(got)-1] != "0 2 * * *" {
		t.Errorf("book: %q", got)
	}
}
