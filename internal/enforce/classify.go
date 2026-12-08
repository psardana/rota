package enforce

import (
	"regexp"
	"strconv"
	"strings"
)

// Rule says which commands are heavy and what they are expected to need.
type Rule struct {
	Pattern string  // regular expression, matched against each part of a command line
	Name    string  // short name for the dashboard
	EstMin  int     // expected minutes
	CPU     float64 // cores
	RAMGB   float64
}

// DefaultRules are the commands the hooks send through Rota unless the
// person lists their own patterns: browser and UI tests, and media or model
// work. Builds and unit tests run as they are.
var DefaultRules = []Rule{
	{`^(npx\s+)?playwright\s+test\b`, "browser tests", 20, 4, 6},
	{`^(npm|pnpm|yarn|bun)\s+(run\s+)?(e2e|test:e2e|test:ui|test:browser)\b`, "browser tests", 20, 4, 6},
	{`^(npx\s+)?(cypress|wdio|testcafe)\b`, "browser tests", 20, 4, 6},
	{`^xcodebuild\b.*\btest\b`, "UI tests", 25, 8, 8},
	{`^(ffmpeg|blender|whisper|ollama\s+run|llama-cli)\b`, "media or model", 30, 8, 8},
}

// Classifier decides which commands are heavy.
type Classifier struct {
	rules   []Rule
	res     []*regexp.Regexp
	builtIn bool // DefaultRules, which know about light uses of heavy tools
}

// NewClassifier builds a classifier. Empty patterns mean DefaultRules; a
// person's own patterns get middling estimates.
func NewClassifier(patterns []string) *Classifier {
	rules := DefaultRules
	if len(patterns) > 0 {
		rules = nil
		for _, p := range patterns {
			rules = append(rules, Rule{Pattern: p, Name: "heavy", EstMin: 15, CPU: 4, RAMGB: 4})
		}
	}
	c := &Classifier{builtIn: len(patterns) == 0}
	for _, r := range rules {
		re, err := regexp.Compile(r.Pattern)
		if err != nil {
			continue
		}
		c.rules = append(c.rules, r)
		c.res = append(c.res, re)
	}
	return c
}

// splitCommands cuts a command line at &&, ||, ;, | and newlines, but not
// inside quotes, so a grep pattern like 'a|blender' stays one argument.
func splitCommands(command string) []string {
	var parts []string
	var b strings.Builder
	var quote rune
	escaped := false
	cut := func() {
		parts = append(parts, b.String())
		b.Reset()
	}
	rs := []rune(command)
	for i := 0; i < len(rs); i++ {
		c := rs[i]
		switch {
		case escaped:
			escaped = false
		case c == '\\' && quote != '\'':
			escaped = true
		case quote != 0:
			if c == quote {
				quote = 0
			}
		case c == '\'' || c == '"':
			quote = c
		case c == ';' || c == '\n' || c == '|':
			if c == '|' && i+1 < len(rs) && rs[i+1] == '|' {
				i++
			}
			cut()
			continue
		case c == '&' && i+1 < len(rs) && rs[i+1] == '&':
			i++
			cut()
			continue
		}
		b.WriteRune(c)
	}
	cut()
	return parts
}

// infoOnly matches commands that only print a version or help text.
var infoOnly = regexp.MustCompile(`^\S+\s+(-version|--version|-v|-V|-h|-help|--help|help|version)\s*(\d?>.*)?$`)

// ffmpegInfo matches ffmpeg calls that only print something.
var ffmpegInfo = regexp.MustCompile(`^ffmpeg\s+(-hide_banner\s+)?-(version|buildconf|formats|codecs|encoders|decoders|filters|h|help)\b`)

var (
	frameLimit = regexp.MustCompile(`\s-(?:frames:v|frames|vframes)\s+["']?(\d+)`)
	videoFile  = regexp.MustCompile(`(?i)\.(mp4|mov|mkv|webm|avi|m4v|mxf|gif)["']?$`)
	stillFile  = regexp.MustCompile(`(?i)^[^%]*\.(jpe?g|png|webp|bmp|tiff?)["')]*$`) // no %: that is a whole sequence
)

// maxGrab is how many frames ffmpeg may write and still count as light.
const maxGrab = 60

// lightFFmpeg reports whether an ffmpeg call only prints information, grabs a
// few frames or makes a still image. Anything that writes a video is a render.
func lightFFmpeg(part string) bool {
	if !strings.HasPrefix(part, "ffmpeg ") {
		return false
	}
	if ffmpegInfo.MatchString(part) {
		return true
	}
	light := false
	for _, m := range frameLimit.FindAllStringSubmatch(part, -1) {
		if n, err := strconv.Atoi(m[1]); err != nil || n > maxGrab {
			return false
		}
		light = true
	}
	args := strings.Fields(part)
	for i, a := range args {
		if i == 0 || args[i-1] == "-i" {
			continue
		}
		if videoFile.MatchString(a) {
			return false
		}
		light = light || stillFile.MatchString(a)
	}
	return light
}

// envPrefix strips leading VAR=value assignments and a few wrappers.
var envPrefix = regexp.MustCompile(`^((\w+=("[^"]*"|'[^']*'|\S*)\s+)|(time|nice|env|caffeinate(\s+-\w+)*)\s+)+`)

var heredoc = regexp.MustCompile(`<<-?\s*['"]?(\w+)['"]?`)

// stripHeredocs drops the bodies of here-documents, which are data, not commands.
func stripHeredocs(command string) string {
	lines := strings.Split(command, "\n")
	var out []string
	for i := 0; i < len(lines); i++ {
		out = append(out, lines[i])
		m := heredoc.FindStringSubmatch(lines[i])
		if m == nil {
			continue
		}
		for i++; i < len(lines) && strings.TrimSpace(lines[i]) != m[1]; i++ {
		}
	}
	return strings.Join(out, "\n")
}

// Match returns the first rule a part of the command line matches.
func (c *Classifier) Match(command string) (Rule, bool) {
	for _, part := range splitCommands(stripHeredocs(command)) {
		part = strings.TrimSpace(strings.TrimLeft(strings.TrimSpace(part), "("))
		part = envPrefix.ReplaceAllString(part, "")
		if strings.HasPrefix(part, "cd ") || infoOnly.MatchString(part) || c.builtIn && lightFFmpeg(part) {
			continue
		}
		for i, re := range c.res {
			if re.MatchString(part) {
				return c.rules[i], true
			}
		}
	}
	return Rule{}, false
}

// AlreadyRouted reports whether the command already goes through Rota, so a
// hook never wraps it twice.
func AlreadyRouted(command string) bool {
	t := strings.TrimSpace(command)
	return strings.HasPrefix(t, "rota ") || strings.Contains(t, " rota run ") || strings.Contains(t, "/rota run ")
}

var escapes = []struct {
	re  *regexp.Regexp
	why string
}{
	{regexp.MustCompile(`(^|[\s;&|(])(setsid|nohup|disown|daemonize)\b`), "it detaches processes from its group"},
	{regexp.MustCompile(`(^|[\s;&|(])(docker|podman)\s+(run|compose\s+up|start)\b`), "containers run outside its processes"},
	{regexp.MustCompile(`(^|[\s;&|(])(launchctl|systemctl|brew\s+services)\b`), "it starts services outside its processes"},
	{regexp.MustCompile(`(^|[^&><])&\s*($|[^&>\d])`), "it sends work to the background"},
	{regexp.MustCompile(`(^|[\s;&|(])(ssh|tmux|screen)\b`), "the work runs in another session or machine"},
}

// MayEscape says why pause and kill may miss part of a command, or "".
func MayEscape(command string) string {
	for _, e := range escapes {
		if e.re.MatchString(command) {
			return e.why
		}
	}
	return ""
}
