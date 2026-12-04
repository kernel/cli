package rex

import (
	_ "embed"
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

//go:embed SKILL.md
var SkillMarkdown string

//go:embed SETUP_PROMPT.md
var SetupPrompt string

const SkillName = "kernel-rex"

type SkillInstallOptions struct {
	Agents  []string
	Project bool
	Dir     string
	Force   bool
}

type SkillInstallTarget struct {
	Agent  string `json:"agent"`
	Path   string `json:"path"`
	Status string `json:"status"` // "created", "updated", "unchanged"
}

type SkillInstallResult struct {
	Installed []SkillInstallTarget `json:"installed"`
}

func claudeSkillsRoot(home string) string {
	if dir := strings.TrimSpace(os.Getenv("CLAUDE_CONFIG_DIR")); dir != "" {
		return filepath.Join(dir, "skills")
	}
	return filepath.Join(home, ".claude", "skills")
}

func agentsSkillsRoot(home string) string {
	return filepath.Join(home, ".agents", "skills")
}

func pathExists(p string) bool {
	_, err := os.Stat(p)
	return err == nil
}

// ResolveSkillTargets determines which agent skill directories should receive kernel-rex/SKILL.md.
func ResolveSkillTargets(opts SkillInstallOptions) ([]SkillInstallTarget, error) {
	if strings.TrimSpace(opts.Dir) != "" {
		return []SkillInstallTarget{{
			Agent: "custom",
			Path:  filepath.Join(strings.TrimSpace(opts.Dir), SkillName, "SKILL.md"),
		}}, nil
	}
	if opts.Project {
		cwd, err := os.Getwd()
		if err != nil {
			return nil, fmt.Errorf("resolve working directory: %w", err)
		}
		return []SkillInstallTarget{{
			Agent: "project",
			Path:  filepath.Join(cwd, ".agents", "skills", SkillName, "SKILL.md"),
		}}, nil
	}

	home, err := os.UserHomeDir()
	if err != nil {
		return nil, fmt.Errorf("resolve home directory: %w", err)
	}

	var targets []SkillInstallTarget
	seen := make(map[string]bool)
	addTarget := func(agent, root string) {
		p := filepath.Join(root, SkillName, "SKILL.md")
		if seen[p] {
			return
		}
		seen[p] = true
		targets = append(targets, SkillInstallTarget{Agent: agent, Path: p})
	}

	if len(opts.Agents) > 0 {
		for _, raw := range opts.Agents {
			name := strings.ToLower(strings.TrimSpace(raw))
			switch name {
			case "claude", "claude-code":
				addTarget("claude", claudeSkillsRoot(home))
			case "codex", "opencode", "pi", "agents":
				addTarget(name, agentsSkillsRoot(home))
			default:
				return nil, fmt.Errorf("unsupported agent %q (supported: claude, codex, opencode, pi, agents)", raw)
			}
		}
		return targets, nil
	}

	// Auto-detect installed agents matching `rex skill setup` conventions.
	claudeDir := filepath.Dir(claudeSkillsRoot(home))
	if pathExists(claudeDir) {
		addTarget("claude", claudeSkillsRoot(home))
	}
	codexDir := strings.TrimSpace(os.Getenv("CODEX_HOME"))
	if codexDir == "" {
		codexDir = filepath.Join(home, ".codex")
	}
	if pathExists(filepath.Join(home, ".agents")) || pathExists(codexDir) || pathExists(filepath.Join(home, ".config", "opencode")) || pathExists(filepath.Join(home, ".pi")) {
		addTarget("agents", agentsSkillsRoot(home))
	}
	// Default to ~/.agents/skills if no agent directories were detected yet.
	if len(targets) == 0 {
		addTarget("agents", agentsSkillsRoot(home))
	}
	return targets, nil
}

// InstallSkill writes the embedded kernel-rex SKILL.md into the resolved agent skill directories.
func InstallSkill(opts SkillInstallOptions) (*SkillInstallResult, error) {
	targets, err := ResolveSkillTargets(opts)
	if err != nil {
		return nil, err
	}

	res := &SkillInstallResult{
		Installed: make([]SkillInstallTarget, 0, len(targets)),
	}
	for _, t := range targets {
		if err := os.MkdirAll(filepath.Dir(t.Path), 0o755); err != nil {
			return nil, fmt.Errorf("create skill directory %s: %w", filepath.Dir(t.Path), err)
		}
		status := "created"
		if existing, rerr := os.ReadFile(t.Path); rerr == nil {
			if string(existing) == SkillMarkdown {
				t.Status = "unchanged"
				res.Installed = append(res.Installed, t)
				continue
			}
			if !opts.Force {
				return nil, fmt.Errorf("%s already exists with different content (re-run with --force to overwrite)", t.Path)
			}
			status = "updated"
		} else if !os.IsNotExist(rerr) {
			return nil, fmt.Errorf("read %s: %w", t.Path, rerr)
		}

		if err := os.WriteFile(t.Path, []byte(SkillMarkdown), 0o644); err != nil {
			return nil, fmt.Errorf("write %s: %w", t.Path, err)
		}
		t.Status = status
		res.Installed = append(res.Installed, t)
	}
	return res, nil
}
