package termctl

import (
	"path/filepath"
	"regexp"
	"slices"
	"strings"
)

// agentAliases lists, per coding agent, the executable and package names that launch
// it. No alias may appear under two agents.
var agentAliases = map[string][]string{
	"claude":      {"claude", "claude-code"},
	"codex":       {"codex", "codex-cli"},
	"gemini":      {"gemini", "gemini-cli"},
	"cursor":      {"cursor", "cursor-agent", "agent"},
	"opencode":    {"opencode", "opencode2", "open-code", "opencode-ai"},
	"pi":          {"pi", "pi-coding-agent"},
	"copilot":     {"copilot", "github-copilot", "ghcs"},
	"grok":        {"grok", "grok-build"},
	"amp":         {"amp", "amp-local"},
	"aider":       {"aider", "aider-chat"},
	"goose":       {"goose"},
	"devin":       {"devin", "devin-cli"},
	"antigravity": {"agy", "antigravity-cli"},
	"cline":       {"cline"},
	"omp":         {"omp"},
	"mastracode":  {"mastracode", "mastra-code"},
	"kimi":        {"kimi", "kimi-code", "kimi-cli"},
	"kiro":        {"kiro", "kiro-cli"},
	"droid":       {"droid", "factory-droid"},
	"hermes":      {"hermes", "hermes-agent"},
	"kilo":        {"kilo", "kilo-code"},
	"qodercli":    {"qodercli", "qoder", "qodercn", "qoderclicn"},
	"qwen":        {"qwen", "qwen-code"},
	"maki":        {"maki"},
	"muse":        {"muse", "muse-code", "muse-cli"},
	"auggie":      {"auggie"},
	"vibe":        {"vibe", "vibe-acp"},
}

var agentPackagePaths = []struct{ needle, agent string }{
	{"node_modules/@anthropic-ai/claude-code", "claude"},
	{".local/share/claude/versions", "claude"},
	{"node_modules/@openai/codex", "codex"},
	{"node_modules/@google/gemini-cli", "gemini"},
	{"node_modules/@earendil-works/pi-coding-agent", "pi"},
	{"node_modules/@mariozechner/pi-coding-agent", "pi"},
	{"node_modules/@qwen-code/qwen-code", "qwen"},
	{"node_modules/mastracode", "mastracode"},
	{"node_modules/opencode-ai", "opencode"},
	{"cursor-agent/versions", "cursor"},
}

var (
	nodeLaunchers  = []string{"node", "nodejs", "bun", "deno", "tsx", "ts-node"}
	nodeEvalFlags  = []string{"-e", "--eval", "-p", "--print", "-c"}
	nodeValueFlags = []string{
		"-r", "--require", "--loader", "--import", "--experimental-loader", "--inspect-port",
		"--env-file", "-C", "--conditions", "--title", "-W", "-X", "-S", "-L", "-o",
	}
	packageRunners    = []string{"npx", "bunx", "uvx", "pipx"}
	packageManagers   = []string{"npm", "pnpm", "yarn", "uv"}
	runnerSubcommands = []string{"run", "dlx", "exec", "x", "tool"}
	shellNames        = []string{"sh", "bash", "zsh", "fish", "dash", "ksh"}

	scriptSuffix  = regexp.MustCompile(`\.(exe|cmd|bat|ps1|js|mjs|cjs|ts|py|rb|sh)$`)
	nixWrapped    = regexp.MustCompile(`^\.(.+)-wrapped$`)
	pythonStem    = regexp.MustCompile(`^python(\d+(\.\d+)*)?$`)
	envAssignment = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*=`)
	museBinary    = regexp.MustCompile(`^muse-bin-\d`)
	cmdRunFlag    = regexp.MustCompile(`(?i)^/[ck]$`)
)

const agentPathSeparators = `/\`

// DetectCodingAgent returns the canonical name of the coding agent a process command
// line runs ("claude", "codex", "pi", ...), or "" when it is not one. It accepts one
// command line per line, so the commands of every process on a pane's TTY can be passed
// at once.
func DetectCodingAgent(cmdline string) string {
	for line := range strings.SplitSeq(cmdline, "\n") {
		if agent := agentFromArgv(strings.Fields(line)); agent != "" {
			return agent
		}
	}
	return ""
}

// AgentPaneCandidate is a terminal pane that could receive text.
type AgentPaneCandidate struct {
	ID, Tab, TTY, Command string
}

// PickBestAgentPane chooses the pane that should receive text sent from the pane
// selfID in tab selfTab. neighborIDs lists the panes adjacent to it, most preferred
// first. It prefers, in order: a neighbor in the same tab running a coding agent, any
// other pane in the same tab running one, a pane in any tab running one, and finally
// the first neighbor in the same tab. agentName is "" for that last fallback, and
// target is nil when there is no pane to send to.
func PickBestAgentPane(selfID, selfTab string, panes []AgentPaneCandidate, neighborIDs []string) (target *AgentPaneCandidate, agentName string) {
	byID := make(map[string]AgentPaneCandidate, len(panes))
	var others []AgentPaneCandidate
	for _, pane := range panes {
		if pane.ID == "" || pane.ID == selfID {
			continue
		}
		if _, seen := byID[pane.ID]; seen {
			continue
		}
		byID[pane.ID] = pane
		others = append(others, pane)
	}

	var neighbors []AgentPaneCandidate
	for _, id := range neighborIDs {
		if id == "" || id == selfID {
			continue
		}
		pane, listed := byID[id]
		if !listed {
			// An adjacent pane missing from the listing is still in this tab.
			pane = AgentPaneCandidate{ID: id, Tab: selfTab}
		}
		if pane.Tab == selfTab {
			neighbors = append(neighbors, pane)
		}
	}

	sameTab := func(pane AgentPaneCandidate) bool { return pane.Tab == selfTab }
	anyTab := func(AgentPaneCandidate) bool { return true }
	for _, tier := range []struct {
		panes []AgentPaneCandidate
		match func(AgentPaneCandidate) bool
	}{
		{neighbors, sameTab},
		{others, sameTab},
		{others, anyTab},
	} {
		for _, pane := range tier.panes {
			if !tier.match(pane) {
				continue
			}
			if agent := DetectCodingAgent(pane.Command); agent != "" {
				return &pane, agent
			}
		}
	}
	if len(neighbors) > 0 {
		return &neighbors[0], ""
	}
	return nil, ""
}

func agentFromArgv(argv []string) string {
	for len(argv) > 0 && envAssignment.MatchString(argv[0]) {
		argv = argv[1:]
	}
	if len(argv) == 0 {
		return ""
	}
	launcher, args := argv[0], argv[1:]
	name := launcherStem(launcher)
	if agent := agentFromStem(name); agent != "" {
		return agent
	}
	if agent := agentFromPackagePath(launcher); agent != "" {
		return agent
	}

	switch {
	case name == "env":
		return agentFromArgv(positionalArgs(args))
	case slices.Contains(nodeLaunchers, name):
		return agentFromNodeArgs(args)
	case slices.Contains(packageRunners, name):
		return agentFromPackageSpec(firstToken(skipRunnerSubcommands(positionalArgs(args))))
	case slices.Contains(packageManagers, name):
		rest := positionalArgs(args)
		if len(rest) == 0 || !slices.Contains(runnerSubcommands, rest[0]) {
			return ""
		}
		return agentFromPackageSpec(firstToken(skipRunnerSubcommands(rest)))
	case pythonStem.MatchString(name):
		return agentFromPythonArgs(args)
	case slices.Contains(shellNames, name):
		if slices.Contains(args, "-c") {
			return ""
		}
		return agentFromPathToken(firstToken(positionalArgs(args)))
	case name == "cmd":
		at := slices.IndexFunc(args, cmdRunFlag.MatchString)
		if at < 0 {
			return ""
		}
		for _, token := range args[at+1:] {
			switch strings.ToLower(stripQuotes(token)) {
			case "&", ".", "call":
				continue
			}
			return agentFromPathToken(token)
		}
		return ""
	case name == "powershell" || name == "pwsh":
		for i, arg := range args {
			switch strings.ToLower(arg) {
			case "-encodedcommand", "-ec":
				return ""
			case "-file", "-f", "-command", "-c":
				if i+1 < len(args) {
					return agentFromPathToken(args[i+1])
				}
			}
		}
		return ""
	}
	return ""
}

func agentFromNodeArgs(args []string) string {
	var rest []string
scan:
	for i := 0; i < len(args); i++ {
		arg := args[i]
		switch {
		case arg == "--":
			rest = append(rest, args[i+1:]...)
			break scan
		case slices.Contains(nodeEvalFlags, arg):
			return ""
		case slices.Contains(nodeValueFlags, arg):
			i++
		case strings.HasPrefix(arg, "-"):
		default:
			rest = append(rest, arg)
		}
	}
	for _, token := range rest {
		if agent := agentFromPackageSpec(token); agent != "" {
			return agent
		}
	}
	return ""
}

// agentFromPythonArgs handles "python script" and "python -m module". Arguments after
// the script belong to the script, so scanning stops there.
func agentFromPythonArgs(args []string) string {
	for i, arg := range args {
		switch {
		case arg == "-c":
			return ""
		case arg == "-m":
			if i+1 == len(args) {
				return ""
			}
			module, _, _ := strings.Cut(args[i+1], ".")
			return agentFromStem(strings.ReplaceAll(strings.ToLower(module), "_", "-"))
		case strings.HasPrefix(arg, "-"):
		default:
			return agentFromPathToken(arg)
		}
	}
	return ""
}

// agentFromPackageSpec matches a script path or package spec such as
// "@anthropic-ai/claude-code" or ".../node_modules/@sourcegraph/amp/dist/main.js".
func agentFromPackageSpec(token string) string {
	if agent := agentFromPathToken(token); agent != "" {
		return agent
	}
	return agentFromSegments(token)
}

func agentFromPathToken(token string) string {
	clean := stripQuotes(token)
	if clean == "" || strings.HasPrefix(clean, "-") {
		return ""
	}
	if agent := agentFromStem(launcherStem(clean)); agent != "" {
		return agent
	}
	if agent := agentFromPackagePath(clean); agent != "" {
		return agent
	}
	// Launchers are often symlinks, e.g. ~/.local/bin/cc -> .../claude/versions/2.1.0.
	if !filepath.IsAbs(clean) {
		return ""
	}
	resolved, err := filepath.EvalSymlinks(clean)
	if err != nil {
		return ""
	}
	if agent := agentFromStem(launcherStem(resolved)); agent != "" {
		return agent
	}
	return agentFromPackagePath(resolved)
}

// agentFromSegments matches any path segment against the known agent names. Inside
// node_modules only the package's own path counts, so a dev server started from a
// project directory that happens to be named "agent" or "pi" is not mistaken for one.
func agentFromSegments(token string) string {
	segments := strings.FieldsFunc(stripQuotes(token), func(r rune) bool {
		return strings.ContainsRune(agentPathSeparators, r)
	})
	for i := len(segments) - 1; i >= 0; i-- {
		if segments[i] == "node_modules" {
			segments = segments[i+1:]
			break
		}
	}
	for _, segment := range segments {
		if agent := agentFromStem(scriptSuffix.ReplaceAllString(strings.ToLower(segment), "")); agent != "" {
			return agent
		}
	}
	return ""
}

func agentFromStem(name string) string {
	for agent, aliases := range agentAliases {
		if slices.Contains(aliases, name) {
			return agent
		}
	}
	if strings.HasPrefix(name, "grok-") {
		return "grok"
	}
	if museBinary.MatchString(name) {
		return "muse"
	}
	return ""
}

func agentFromPackagePath(token string) string {
	normalized := strings.ToLower(strings.ReplaceAll(stripQuotes(token), `\`, "/"))
	for _, pkg := range agentPackagePaths {
		if strings.Contains(normalized, "/"+pkg.needle+"/") || strings.HasSuffix(normalized, "/"+pkg.needle) {
			return pkg.agent
		}
	}
	return ""
}

// launcherStem reduces a launcher token to a bare lowercase program name: no directory, no
// script extension, no login-shell dash, and no Nix ".name-wrapped" decoration.
func launcherStem(token string) string {
	name := strings.TrimRight(stripQuotes(token), agentPathSeparators)
	if i := strings.LastIndexAny(name, agentPathSeparators); i >= 0 {
		name = name[i+1:]
	}
	name = scriptSuffix.ReplaceAllString(strings.ToLower(name), "")
	name = strings.TrimPrefix(name, "-")
	if m := nixWrapped.FindStringSubmatch(name); m != nil {
		return m[1]
	}
	return name
}

func stripQuotes(token string) string {
	return strings.Trim(token, `"'`)
}

func positionalArgs(args []string) []string {
	return slices.DeleteFunc(slices.Clone(args), func(arg string) bool {
		return strings.HasPrefix(arg, "-")
	})
}

// skipRunnerSubcommands drops leading subcommands such as "pipx run" or "uv tool run".
func skipRunnerSubcommands(tokens []string) []string {
	for len(tokens) > 0 && slices.Contains(runnerSubcommands, tokens[0]) {
		tokens = tokens[1:]
	}
	return tokens
}

func firstToken(tokens []string) string {
	if len(tokens) == 0 {
		return ""
	}
	return tokens[0]
}
