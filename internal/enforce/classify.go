package enforce

import (
	"regexp"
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
// person lists their own patterns.
var DefaultRules = []Rule{
	{`^(go|gotestsum)\s+(test|build|vet)\b`, "go", 10, 4, 4},
	{`^make(\s|$)`, "make", 15, 4, 4},
	{`^(cargo)\s+(build|test|bench|clippy)\b`, "cargo", 15, 6, 6},
	{`^(npm|pnpm|yarn|bun)\s+(run\s+)?(test|build|e2e|lint)\b`, "js", 10, 4, 4},
	{`^(npx\s+)?playwright\s+test\b`, "browser tests", 20, 4, 6},
	{`^(npx\s+)?(jest|vitest|cypress)\b`, "js tests", 10, 4, 4},
	{`^(python3?\s+-m\s+)?pytest\b`, "pytest", 10, 4, 4},
	{`^(xcodebuild|swift\s+(build|test))\b`, "xcode", 20, 8, 8},
	{`^(\./)?(gradlew|gradle|mvn)\b`, "jvm build", 20, 6, 8},
	{`^(bazel|bazelisk|cmake\s+--build|ninja)\b`, "build", 20, 8, 8},
	{`^docker\s+(build|compose\s+(up|build))\b`, "docker", 20, 4, 6},
	{`^(ffmpeg|blender|whisper|ollama\s+run|llama-cli)\b`, "media or model", 30, 8, 8},
}

// Classifier decides which commands are heavy.
type Classifier struct {
	rules []Rule
	res   []*regexp.Regexp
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
	c := &Classifier{}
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

var splitter = regexp.MustCompile(`&&|\|\||;|\||\n`)

// envPrefix strips leading VAR=value assignments and a few wrappers.
var envPrefix = regexp.MustCompile(`^((\w+=("[^"]*"|'[^']*'|\S*)\s+)|(time|nice|env|caffeinate(\s+-\w+)*)\s+)+`)

// Match returns the first rule a part of the command line matches.
func (c *Classifier) Match(command string) (Rule, bool) {
	for _, part := range splitter.Split(command, -1) {
		part = strings.TrimSpace(strings.TrimLeft(strings.TrimSpace(part), "("))
		part = envPrefix.ReplaceAllString(part, "")
		if strings.HasPrefix(part, "cd ") {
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
