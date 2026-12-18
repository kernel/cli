package rex

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestEmbeddedSkillAndSetupPrompt(t *testing.T) {
	assert.Contains(t, SkillMarkdown, "name: kernel-rex")
	assert.Contains(t, SkillMarkdown, "rex actions --json")
	assert.Contains(t, SkillMarkdown, "list_only=true")
	assert.Contains(t, SkillMarkdown, "kernel_split")
	assert.Contains(t, SkillMarkdown, "kernel_profiles")
	assert.Contains(t, SkillMarkdown, "kernel_proxies")
	assert.Contains(t, SkillMarkdown, "kernel_vaults")

	assert.Contains(t, SetupPrompt, "kernel rex install --append-init --force")
	assert.Contains(t, SetupPrompt, "kernel rex skill install --force")
	assert.Contains(t, SetupPrompt, "rex config check")
}

func TestInstallSkillCustomDirAndIdempotency(t *testing.T) {
	root := t.TempDir()

	res, err := InstallSkill(SkillInstallOptions{Dir: root})
	require.NoError(t, err)
	require.Len(t, res.Installed, 1)
	assert.Equal(t, filepath.Join(root, SkillName, "SKILL.md"), res.Installed[0].Path)
	assert.Equal(t, "created", res.Installed[0].Status)

	// Re-running with identical content reports unchanged even without --force.
	res2, err := InstallSkill(SkillInstallOptions{Dir: root})
	require.NoError(t, err)
	require.Len(t, res2.Installed, 1)
	assert.Equal(t, "unchanged", res2.Installed[0].Status)

	// Modifying the file blocks overwrite unless --force is set.
	require.NoError(t, os.WriteFile(res.Installed[0].Path, []byte("custom edit"), 0o644))
	_, err = InstallSkill(SkillInstallOptions{Dir: root})
	require.Error(t, err)

	res3, err := InstallSkill(SkillInstallOptions{Dir: root, Force: true})
	require.NoError(t, err)
	require.Len(t, res3.Installed, 1)
	assert.Equal(t, "updated", res3.Installed[0].Status)

	got, err := os.ReadFile(res.Installed[0].Path)
	require.NoError(t, err)
	assert.Equal(t, SkillMarkdown, string(got))
}

func TestResolveSkillTargetsAutoDetectAndAgents(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("CLAUDE_CONFIG_DIR", "")
	t.Setenv("CODEX_HOME", "")

	// With neither ~/.claude nor ~/.agents, defaults to ~/.agents/skills.
	targets, err := ResolveSkillTargets(SkillInstallOptions{})
	require.NoError(t, err)
	require.Len(t, targets, 1)
	assert.Equal(t, filepath.Join(home, ".agents", "skills", SkillName, "SKILL.md"), targets[0].Path)

	// Creating ~/.claude and ~/.codex detects both claude and agents roots.
	require.NoError(t, os.MkdirAll(filepath.Join(home, ".claude"), 0o755))
	require.NoError(t, os.MkdirAll(filepath.Join(home, ".codex"), 0o755))
	targets, err = ResolveSkillTargets(SkillInstallOptions{})
	require.NoError(t, err)
	require.Len(t, targets, 2)
	assert.Equal(t, filepath.Join(home, ".claude", "skills", SkillName, "SKILL.md"), targets[0].Path)
	assert.Equal(t, filepath.Join(home, ".agents", "skills", SkillName, "SKILL.md"), targets[1].Path)

	// Deduplicates codex + pi (both map to ~/.agents/skills).
	targets, err = ResolveSkillTargets(SkillInstallOptions{Agents: []string{"claude", "codex", "pi"}})
	require.NoError(t, err)
	require.Len(t, targets, 2)

	// Rejects unknown agent name.
	_, err = ResolveSkillTargets(SkillInstallOptions{Agents: []string{"unknown"}})
	require.Error(t, err)
}
