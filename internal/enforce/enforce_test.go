package enforce

import (
	"encoding/json"
	"os/exec"
	"strings"
	"testing"
	"time"
)

func TestParseStatusShapes(t *testing.T) {
	older := `{"tasks":{
	 "0":{"id":0,"status":"Queued"},
	 "1":{"id":1,"status":"Running"},
	 "2":{"id":2,"status":{"Done":"Success"}},
	 "3":{"id":3,"status":{"Done":{"Failed":2}}},
	 "4":{"id":4,"status":{"Stashed":{"enqueue_at":null}}},
	 "5":{"id":5,"status":"Paused"}}}`
	newer := `{"tasks":{
	 "0":{"id":0,"status":{"Queued":{"enqueued_at":"x"}}},
	 "1":{"id":1,"status":{"Running":{"enqueued_at":"x","start":"y"}}},
	 "2":{"id":2,"status":{"Done":{"enqueued_at":"x","start":"y","end":"z","result":"Success"}}},
	 "3":{"id":3,"status":{"Done":{"result":{"Failed":2}}}},
	 "4":{"id":4,"status":{"Stashed":{"enqueue_at":null}}},
	 "5":{"id":5,"status":{"Paused":{"enqueued_at":"x","start":"y"}}},
	 "6":{"id":6,"status":{"Done":{"result":"Killed"}}}}}`
	for name, data := range map[string]string{"older": older, "newer": newer} {
		ts, err := ParseStatus([]byte(data))
		if err != nil {
			t.Fatal(name, err)
		}
		want := map[int64]string{0: TaskQueued, 1: TaskRunning, 2: TaskDone, 3: TaskDone, 4: TaskStashed, 5: TaskPaused}
		for id, st := range want {
			if ts[id].Status != st {
				t.Errorf("%s: task %d is %q, want %q", name, id, ts[id].Status, st)
			}
		}
		if !ts[2].OK || ts[3].OK || ts[3].Exit != 2 {
			t.Errorf("%s: results wrong: %+v %+v", name, ts[2], ts[3])
		}
		if name == "newer" && (ts[6].OK || ts[6].Exit != 143) {
			t.Errorf("killed task: %+v", ts[6])
		}
	}
}

func TestClassifier(t *testing.T) {
	c := NewClassifier(nil)
	heavy := []string{"npx playwright test --trace off", "cd web && npm run e2e", "pnpm test:e2e", "xcodebuild -scheme App test",
		"npx cypress run", "ffmpeg -i a.mov b.mp4", "time npx playwright test", "ollama run llama3"}
	light := []string{"ls -la", "git status", "go test ./...", "go build ./cmd/rota", "make", "npm run build", "cargo test",
		"xcodebuild -scheme App build", "python3 - <<'EOF'\nprint('npx playwright test')\nEOF", "echo ffmpeg",
		`gh api x | grep -inE 'install|blender [0-9]|pip' | head`, `grep -E "a|ffmpeg -i x" f`, "ffmpeg -version 2>/dev/null | head -1",
		"which ffmpeg; ffmpeg -version", "blender --version", "playwright --help"}
	light = append(light, "ffmpeg -v error -y -ss 8 -i day.MOV -frames:v 1 -vf scale=1920:-1 $S/day.jpg", "ffmpeg -hide_banner -encoders 2>/dev/null",
		`ffmpeg -y -i a.mp4 -vf "fps=1,scale=180:-1,tile=5x1" -frames:v 1 ${f%.mp4}-strip.png`, "ffmpeg -i a.png -i b.png -filter_complex hstack=2 strip.png")
	heavy = append(heavy, "ffmpeg -i a.mov -frames:v 1 thumb.jpg full.mp4", "ffmpeg -i a.mov -frames:v 5000 f.jpg", "ffmpeg -i a.mov frames/%05d.jpg",
		"ffmpeg -loop 1 -i cover.jpg -i song.wav out.mp4", "cat list | ffmpeg -i - out.mp4", `echo 'a;b' && blender -b scene.blend`)
	for _, s := range heavy {
		if _, ok := c.Match(s); !ok {
			t.Errorf("%q should be heavy", s)
		}
	}
	for _, s := range light {
		if r, ok := c.Match(s); ok {
			t.Errorf("%q should be light, matched %s", s, r.Name)
		}
	}
	own := NewClassifier([]string{`^bin/render\b`})
	if _, ok := own.Match("bin/render scene.blend"); !ok {
		t.Error("own pattern")
	}
	if _, ok := own.Match("npx playwright test"); ok {
		t.Error("own patterns replace the built-in list")
	}
	if _, ok := NewClassifier([]string{`^ffmpeg\b`}).Match("ffmpeg -i a.mov -frames:v 1 a.jpg"); !ok {
		t.Error("a person's own pattern means every use of the tool")
	}
	if !AlreadyRouted("rota run --enforce -- make") || !AlreadyRouted("/Users/x/.local/bin/rota run --enforce --name a -- make") || AlreadyRouted("make") {
		t.Error("AlreadyRouted")
	}
}

func TestMayEscape(t *testing.T) {
	for _, s := range []string{"nohup ./server", "docker run img", "make serve &", "setsid foo", "ssh box make"} {
		if MayEscape(s) == "" {
			t.Errorf("%q may escape", s)
		}
	}
	for _, s := range []string{"make 2>&1 | tee log", "a && b", "go test ./... &> out.txt", "make"} {
		if why := MayEscape(s); why != "" {
			t.Errorf("%q should not be flagged: %s", s, why)
		}
	}
}

const table = `
  1     0     1   0.0   1000 /sbin/launchd
100     1   100   2.0 200000 claude
101   100   101   0.1   3000 /bin/zsh
102   101   101 250.0 900000 go
103   102   101  90.0  50000 compile
104   101   104  95.0  50000 my server
105   100   105   1.0 3000000 node
200     1   200  50.0  10000 other
`

func TestProcs(t *testing.T) {
	ps := ParseProcs(table)
	if len(ps) != 8 || ps[6].Comm != "node" || ps[5].Comm != "my server" {
		t.Fatalf("parse: %+v", ps)
	}
	if d := Descendants(ps, 100); len(d) != 5 {
		t.Fatalf("descendants: %+v", d)
	}
	esc := Escaped(ps, 101)
	if len(esc) != 1 || esc[0].PID != 104 {
		t.Fatalf("escaped: %+v", esc)
	}
	h := Heavy(ps, 100, 80, 2, map[int]bool{103: true})
	var pids []int
	for _, p := range h {
		pids = append(pids, p.PID)
	}
	if len(pids) != 3 || pids[0] != 102 || pids[1] != 104 || pids[2] != 105 {
		t.Fatalf("heavy: %v", pids)
	}
	for _, p := range h {
		if p.PID == 100 {
			t.Fatal("the agent is never heavy")
		}
	}
	if got := AgentPID(ps, 101, "claude"); got != 100 {
		t.Fatalf("agent pid %d", got)
	}
	if got := AgentPID(ps, 200, "claude"); got != 0 {
		t.Fatalf("no agent above 200, got %d", got)
	}
	if n := Terminate([]Proc{{PID: 100}, {PID: 1}}, 100); len(n) != 0 {
		t.Fatal("must not signal the agent or launchd")
	}
}

func TestClaudeHookIO(t *testing.T) {
	var in ClaudeInput
	_ = json.Unmarshal([]byte(`{"session_id":"s1","cwd":"/tmp/app","hook_event_name":"PreToolUse","tool_name":"Bash",
		"tool_input":{"command":"go test ./...","description":"tests","timeout":300000}}`), &in)
	ev, ok := ClaudeEvent(in)
	if !ok || ev.Event != EventPre || ev.Command != "go test ./..." || ev.TimeoutMs != 300000 {
		t.Fatalf("event: %+v", ev)
	}
	r := SessionReply{JobID: 4, Action: ActRoute, Route: &Route{Name: "app: go", EstMin: 10, CPU: 4, RAMGB: 4, Parent: 4, Tool: "claude"}}
	routed := RoutedCommand("/usr/local/bin/rota", *r.Route, ev.Command, FollowFor(ev.TimeoutMs, false))
	out := ClaudeOutput(in, r, routed, "")
	var o struct {
		HSO map[string]any `json:"hookSpecificOutput"`
	}
	if err := json.Unmarshal(out, &o); err != nil {
		t.Fatal(err)
	}
	ui := o.HSO["updatedInput"].(map[string]any)
	if ui["command"] != routed || ui["description"] != "tests" {
		t.Fatalf("updated input: %+v", ui)
	}
	if _, has := o.HSO["permissionDecision"]; has {
		t.Fatal("routing must not approve the command by itself")
	}
	if !strings.Contains(routed, "--follow-for 4m45s") || !strings.Contains(routed, "--parent 4") {
		t.Fatalf("routed: %s", routed)
	}
	ask := ClaudeOutput(in, r, routed, "ask")
	if !strings.Contains(string(ask), `"permissionDecision":"ask"`) {
		t.Fatal("ask mode")
	}
	deny := ClaudeOutput(in, SessionReply{Action: ActDeny, Reason: "not now"}, "", "")
	if !strings.Contains(string(deny), `"permissionDecision":"deny"`) {
		t.Fatal("deny")
	}
	if ClaudeOutput(in, SessionReply{Action: ActPass}, "", "") != nil {
		t.Fatal("pass prints nothing")
	}
	in.ToolName = "Read"
	if _, ok := ClaudeEvent(in); ok {
		t.Fatal("only Bash commands are checked")
	}
	if FollowFor(0, false) != 105*time.Second || FollowFor(0, true) != 0 || FollowFor(20000, false) != 30*time.Second {
		t.Fatal("FollowFor")
	}
}

func TestQuotingSurvivesTheShell(t *testing.T) {
	cmd := `echo "it's" $HOME 'a b' && printf '%s\n' x`
	line := ShellJoin([]string{"/bin/echo", cmd})
	out, err := exec.Command("/bin/sh", "-c", line).Output()
	if err != nil {
		t.Fatal(err)
	}
	if strings.TrimSpace(string(out)) != cmd {
		t.Fatalf("got %q", out)
	}
	w := Wrapped("/opt/rota dir/rota", 7, cmd)
	if !strings.HasPrefix(w, "'/opt/rota dir/rota' shim 7 -- /bin/sh -c ") {
		t.Fatalf("wrapped: %s", w)
	}
}

func TestPueueInstallHintPerSystem(t *testing.T) {
	if h := pueueInstallHint("darwin"); !strings.Contains(h, "brew install pueue") {
		t.Errorf("macOS hint %q has no brew command", h)
	}
	h := pueueInstallHint("linux")
	if strings.Contains(h, "brew") || !strings.Contains(h, "systemctl --user enable --now pueued") {
		t.Errorf("Linux hint %q", h)
	}
}
