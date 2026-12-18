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

func TestDetectCodingAgentRejectsFalsePositives(t *testing.T) {
	for _, cmd := range []string{
		"node server.js codex",
		"node agent.js",
		"node /home/agent/app.js",
		"node /Users/dev/claude/app/server.js",
		"bun run /workspace/pi/index.ts",
	} {
		if got := DetectCodingAgent(cmd); got != "" {
			t.Errorf("DetectCodingAgent(%q) = %q, want empty", cmd, got)
		}
	}
}

func TestPickAdjacentAgentPane(t *testing.T) {
	self := Pane{ID: "self", Tab: "tab1", Command: "kernel browsers attach"}
	shell := func(id, tab string) Pane { return Pane{ID: id, Tab: tab, Command: "-zsh"} }
	editor := func(id, tab string) Pane { return Pane{ID: id, Tab: tab, Command: "nvim main.go"} }
	agent := func(id, tab, cmd string) Pane { return Pane{ID: id, Tab: tab, Command: cmd} }

	tests := []struct {
		name      string
		neighbors []Pane
		wantID    string
		wantAgent string
	}{
		{
			name:      "picks adjacent agent in same tab",
			neighbors: []Pane{shell("s1", "tab1"), agent("a1", "tab1", "claude")},
			wantID:    "a1",
			wantAgent: "claude",
		},
		{
			name:      "preserves neighbor preference order",
			neighbors: []Pane{agent("right", "tab1", "codex"), agent("left", "tab1", "claude")},
			wantID:    "right",
			wantAgent: "codex",
		},
		{
			name:      "rejects agent in another tab",
			neighbors: []Pane{agent("other", "tab2", "claude")},
		},
		{
			name:      "rejects non-agent shells and editors so caller falls back to clipboard",
			neighbors: []Pane{shell("s1", "tab1"), editor("e1", "tab1")},
		},
		{
			name:      "never picks self",
			neighbors: []Pane{agent("self", "tab1", "claude")},
		},
		{name: "no neighbors"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, gotAgent := PickAdjacentAgentPane(self, tt.neighbors)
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

func TestPickAdjacentAgentPaneReturnsCopy(t *testing.T) {
	neighbors := []Pane{{ID: "a", Tab: "t", Command: "claude"}}
	got, _ := PickAdjacentAgentPane(Pane{ID: "self", Tab: "t"}, neighbors)
	if got == nil {
		t.Fatal("no target")
	}
	got.Command = "changed"
	if neighbors[0].Command != "claude" {
		t.Error("returned pane aliases the caller's slice")
	}
}
