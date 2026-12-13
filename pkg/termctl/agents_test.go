package termctl

import (
	"os"
	"path/filepath"
	"runtime"
	"testing"
)

func TestDetectCodingAgent(t *testing.T) {
	tests := []struct {
		name    string
		cmdline string
		want    string
	}{
		{"claude", "claude", "claude"},
		{"claude with flags", "claude --dangerously-skip-permissions", "claude"},
		{"absolute path", "/opt/homebrew/bin/codex resume", "codex"},
		{"pi", "pi", "pi"},
		{"opencode", "opencode", "opencode"},
		{"gemini", "gemini -m gemini-2.5-pro", "gemini"},
		{"cursor-agent", "cursor-agent", "cursor"},
		{"copilot", "copilot", "copilot"},
		{"grok", "grok", "grok"},
		{"grok versioned binary", "/usr/local/bin/grok-0.4.1", "grok"},
		{"amp", "amp", "amp"},
		{"aider", "aider --model sonnet", "aider"},
		{"goose", "goose session", "goose"},
		{"devin", "devin", "devin"},
		{"cline", "cline", "cline"},
		{"qwen", "qwen", "qwen"},
		{"kimi", "kimi", "kimi"},
		{"droid", "droid", "droid"},
		{"uppercase windows exe", `C:\Users\dev\AppData\Roaming\npm\CLAUDE.EXE`, "claude"},
		{"windows cmd shim", `C:\Users\dev\AppData\Roaming\npm\codex.cmd`, "codex"},
		{"quoted launcher", `"/usr/local/bin/claude" --continue`, "claude"},
		{"nix wrapper", "/nix/store/abc123-claude-code/bin/.claude-wrapped", "claude"},
		{"env assignment prefix", "ANTHROPIC_MODEL=opus NO_COLOR=1 claude", "claude"},
		{"env launcher", "env -i TERM=xterm codex", "codex"},
		{"native install path", "/home/dev/.local/share/claude/versions/2.1.0", "claude"},

		{"node global package", "node /usr/local/lib/node_modules/@anthropic-ai/claude-code/cli.js", "claude"},
		{"node codex package", "node /usr/lib/node_modules/@openai/codex/bin/codex.js", "codex"},
		{"node gemini package", "node /opt/homebrew/lib/node_modules/@google/gemini-cli/dist/index.js", "gemini"},
		{"node pi package", "node /usr/lib/node_modules/@mariozechner/pi-coding-agent/dist/cli.js", "pi"},
		{"node opencode package", "node /usr/lib/node_modules/opencode-ai/bin/opencode", "opencode"},
		{"node scoped package by name", "node /usr/lib/node_modules/@sourcegraph/amp/dist/main.js", "amp"},
		{"node value flag", "node --require ./instrument.js /usr/local/bin/claude", "claude"},
		{"node boolean flags", "node --no-warnings --enable-source-maps /usr/local/bin/gemini", "gemini"},
		{"node after double dash", "node -- /usr/local/bin/codex", "codex"},
		{"bun script", "bun /home/dev/.bun/install/global/node_modules/@openai/codex/bin/codex.js", "codex"},
		{"bun x", "bun x @google/gemini-cli", "gemini"},
		{"deno npm specifier", "deno run -A npm:@anthropic-ai/claude-code", "claude"},
		{"windows node package", `node C:\Users\dev\AppData\Roaming\npm\node_modules\@anthropic-ai\claude-code\cli.js`, "claude"},
		{"npx scoped", "npx @anthropic-ai/claude-code", "claude"},
		{"npx with flag", "npx -y @openai/codex", "codex"},
		{"npx versioned bare name", "npx opencode-ai", "opencode"},
		{"bunx", "bunx @mariozechner/pi-coding-agent", "pi"},
		{"uvx", "uvx aider-chat", "aider"},
		{"pipx run", "pipx run aider-chat", "aider"},
		{"pnpm dlx", "pnpm dlx @google/gemini-cli", "gemini"},
		{"npm exec", "npm exec -- @openai/codex", "codex"},
		{"uv run", "uv run aider", "aider"},
		{"uv tool run", "uv tool run aider-chat", "aider"},
		{"python script", "/usr/bin/python3 /home/dev/.local/bin/aider --model sonnet", "aider"},
		{"python script own -m flag", "python3.12 /home/dev/.local/bin/aider -m fix", "aider"},
		{"python module", "python -m aider", "aider"},
		{"python dotted module", "python3 -m kimi_cli.main", "kimi"},
		{"shell running a script", "bash /usr/local/bin/claude", "claude"},
		{"cmd shim", `cmd.exe /c C:\tools\codex.cmd`, "codex"},
		{"powershell file", `pwsh -File C:\tools\claude.ps1`, "claude"},
		{"multiple processes on a tty", "-zsh\nnode /usr/lib/node_modules/@openai/codex/bin/codex.js\n", "codex"},

		{"empty", "", ""},
		{"blank lines", " \n\t\n", ""},
		{"zsh", "zsh", ""},
		{"login shell", "-bash", ""},
		{"fish", "/usr/bin/fish", ""},
		{"shell -c", "bash -c claude", ""},
		{"node eval", "node -e require('claude')", ""},
		{"node print", "node -p process.version claude", ""},
		{"node server", "node server.js", ""},
		{"node repl", "node", ""},
		{"project directory named like an agent", "node /home/dev/agent/node_modules/vite/bin/vite.js", ""},
		{"npx unrelated", "npx vite", ""},
		{"npm run script", "npm run dev", ""},
		{"npm install", "npm install codex", ""},
		{"python -c", "python -c import aider", ""},
		{"python unrelated module", "python -m http.server 8000", ""},
		{"python unrelated script", "python manage.py runserver", ""},
		{"tmux client", "tmux attach -t claude", ""},
		{"editor", "vim claude.md", ""},
		{"agent name as argument only", "git log --grep codex", ""},
		{"powershell encoded", "powershell -EncodedCommand Y2xhdWRl", ""},
		{"prefix is not a match", "claudette", ""},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := DetectCodingAgent(tt.cmdline); got != tt.want {
				t.Errorf("DetectCodingAgent(%q) = %q, want %q", tt.cmdline, got, tt.want)
			}
		})
	}
}

func TestAgentAliasesAreUnambiguous(t *testing.T) {
	owner := map[string]string{}
	for agent, aliases := range agentAliases {
		for _, alias := range aliases {
			if other, dup := owner[alias]; dup {
				t.Errorf("alias %q belongs to both %q and %q", alias, other, agent)
			}
			owner[alias] = agent
		}
	}
}

func TestDetectCodingAgentResolvesSymlinks(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("symlinks need elevated privileges on Windows")
	}
	dir, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	target := filepath.Join(dir, "node_modules", "@anthropic-ai", "claude-code", "cli.js")
	if err := os.MkdirAll(filepath.Dir(target), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(target, nil, 0o644); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(dir, "cc")
	if err := os.Symlink(target, link); err != nil {
		t.Fatal(err)
	}

	if got := DetectCodingAgent("node " + link); got != "claude" {
		t.Errorf("symlinked launcher = %q, want claude", got)
	}
	if got := DetectCodingAgent("node " + filepath.Join(dir, "missing")); got != "" {
		t.Errorf("dangling path = %q, want no agent", got)
	}
}

func TestPickBestAgentPane(t *testing.T) {
	const selfID, selfTab = "self", "tab1"
	self := AgentPaneCandidate{ID: selfID, Tab: selfTab, Command: "kernel browsers view"}
	shell := func(id, tab string) AgentPaneCandidate {
		return AgentPaneCandidate{ID: id, Tab: tab, Command: "-zsh"}
	}
	agent := func(id, tab, command string) AgentPaneCandidate {
		return AgentPaneCandidate{ID: id, Tab: tab, Command: command}
	}

	tests := []struct {
		name      string
		panes     []AgentPaneCandidate
		neighbors []string
		wantID    string
		wantAgent string
	}{
		{
			name: "neighbor agent beats other agents in the tab",
			panes: []AgentPaneCandidate{
				self, agent("far", selfTab, "codex"), agent("near", selfTab, "claude"),
			},
			neighbors: []string{"near"},
			wantID:    "near",
			wantAgent: "claude",
		},
		{
			name: "neighbor order decides between neighbor agents",
			panes: []AgentPaneCandidate{
				self, agent("left", selfTab, "claude"), agent("right", selfTab, "codex"),
			},
			neighbors: []string{"right", "left"},
			wantID:    "right",
			wantAgent: "codex",
		},
		{
			name: "same-tab agent beats a shell neighbor",
			panes: []AgentPaneCandidate{
				self, shell("near", selfTab), agent("far", selfTab, "node /usr/lib/node_modules/@openai/codex/bin/codex.js"),
			},
			neighbors: []string{"near"},
			wantID:    "far",
			wantAgent: "codex",
		},
		{
			name: "same-tab agent beats an agent in another tab",
			panes: []AgentPaneCandidate{
				self, agent("elsewhere", "tab2", "claude"), agent("far", selfTab, "pi"),
			},
			wantID:    "far",
			wantAgent: "pi",
		},
		{
			name: "agent in another tab beats a shell neighbor",
			panes: []AgentPaneCandidate{
				self, shell("near", selfTab), agent("elsewhere", "tab2", "gemini"),
			},
			neighbors: []string{"near"},
			wantID:    "elsewhere",
			wantAgent: "gemini",
		},
		{
			name:      "falls back to the first neighbor",
			panes:     []AgentPaneCandidate{self, shell("a", selfTab), shell("b", selfTab)},
			neighbors: []string{"b", "a"},
			wantID:    "b",
		},
		{
			name:      "fallback skips a neighbor listed in another tab",
			panes:     []AgentPaneCandidate{self, shell("stale", "tab2"), shell("near", selfTab)},
			neighbors: []string{"stale", "near"},
			wantID:    "near",
		},
		{
			name:      "fallback accepts a neighbor missing from the listing",
			panes:     []AgentPaneCandidate{self},
			neighbors: []string{"unlisted"},
			wantID:    "unlisted",
		},
		{
			name:      "never picks itself",
			panes:     []AgentPaneCandidate{agent(selfID, selfTab, "claude")},
			neighbors: []string{selfID, ""},
		},
		{
			name:  "shells without a neighbor are not a target",
			panes: []AgentPaneCandidate{self, shell("a", selfTab), shell("b", "tab2")},
		},
		{name: "no panes"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, gotAgent := PickBestAgentPane(selfID, selfTab, tt.panes, tt.neighbors)
			gotID := ""
			if got != nil {
				gotID = got.ID
			}
			if gotID != tt.wantID || gotAgent != tt.wantAgent {
				t.Errorf("got pane %q agent %q, want pane %q agent %q", gotID, gotAgent, tt.wantID, tt.wantAgent)
			}
		})
	}
}

func TestPickBestAgentPaneReturnsACopy(t *testing.T) {
	panes := []AgentPaneCandidate{{ID: "a", Tab: "t", Command: "claude"}}
	got, _ := PickBestAgentPane("self", "t", panes, nil)
	if got == nil {
		t.Fatal("no target")
	}
	got.Command = "changed"
	if panes[0].Command != "claude" {
		t.Error("returned pane aliases the caller's slice")
	}
}
