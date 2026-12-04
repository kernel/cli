package cmd

import (
	"bytes"
	"encoding/json"
	"path/filepath"
	"testing"

	"github.com/kernel/cli/pkg/browserview"
	"github.com/kernel/cli/pkg/rex"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestRexCommandAuthExempt(t *testing.T) {
	for _, path := range [][]string{
		{"rex", "install"},
		{"rex", "lua"},
		{"rex", "skill"},
		{"rex", "skill", "install"},
		{"rex", "setup-prompt"},
	} {
		sub, _, err := rootCmd.Find(path)
		require.NoError(t, err)
		assert.True(t, isAuthExempt(sub), "expected %v to be auth-exempt", path)
	}
}

func TestRexLuaAndInstallCommands(t *testing.T) {
	cmd := newRexCommand()
	var buf bytes.Buffer
	cmd.SetOut(&buf)
	cmd.SetArgs([]string{"lua"})
	require.NoError(t, cmd.Execute())
	assert.Equal(t, rex.KernelLua, buf.String())

	dir := t.TempDir()
	cmd2 := newRexCommand()
	var out bytes.Buffer
	cmd2.SetOut(&out)
	cmd2.SetArgs([]string{"install", "--dir", dir, "--append-init", "-o", "json"})
	require.NoError(t, cmd2.Execute())

	var parsed rex.InstallResult
	require.NoError(t, json.Unmarshal(out.Bytes(), &parsed))
	assert.Equal(t, filepath.Join(dir, "kernel.lua"), parsed.ModulePath)
	assert.True(t, parsed.InitModified)

	// Verify `kernel rex skill` prints SkillMarkdown and has no --skill flag on `kernel rex`.
	rexCmd := newRexCommand()
	assert.Nil(t, rexCmd.Flags().Lookup("skill"))
	var skillOut bytes.Buffer
	rexCmd.SetOut(&skillOut)
	rexCmd.SetArgs([]string{"skill"})
	require.NoError(t, rexCmd.Execute())
	assert.Equal(t, rex.SkillMarkdown, skillOut.String())

	// Verify `kernel rex skill install --dir ... -o json`.
	skillDir := t.TempDir()
	rexCmd2 := newRexCommand()
	var skillInstallOut bytes.Buffer
	rexCmd2.SetOut(&skillInstallOut)
	rexCmd2.SetArgs([]string{"skill", "install", "--dir", skillDir, "-o", "json"})
	require.NoError(t, rexCmd2.Execute())
	var skillRes rex.SkillInstallResult
	require.NoError(t, json.Unmarshal(skillInstallOut.Bytes(), &skillRes))
	require.Len(t, skillRes.Installed, 1)
	assert.Equal(t, "created", skillRes.Installed[0].Status)

	// Verify `kernel rex setup-prompt`.
	rexCmd3 := newRexCommand()
	var promptOut bytes.Buffer
	rexCmd3.SetOut(&promptOut)
	rexCmd3.SetArgs([]string{"setup-prompt"})
	require.NoError(t, rexCmd3.Execute())
	assert.Equal(t, rex.SetupPrompt, promptOut.String())
}

func TestBrowsersAttachHelpers(t *testing.T) {
	mode, err := parseRendererMode("kitty")
	require.NoError(t, err)
	assert.Equal(t, browserview.RendererKitty, mode)

	mode, err = parseRendererMode("halfblock")
	require.NoError(t, err)
	assert.Equal(t, browserview.RendererHalfblock, mode)

	_, err = parseRendererMode("sixel")
	require.Error(t, err)

	argv := buildAttachResumeArgv("/opt/homebrew/bin/kernel", "ses_123", browsersAttachInput{
		FPS:         10,
		FPSSet:      true,
		Quality:     80,
		QualitySet:  true,
		FitViewport: true,
		Renderer:    browserview.RendererKitty,
		RendererSet: true,
		NoChrome:    true,
		Project:     "proj_1",
	})
	assert.Equal(t, []string{
		"/opt/homebrew/bin/kernel", "browsers", "attach", "ses_123",
		"--fps", "10",
		"--quality", "80",
		"--fit-viewport",
		"--renderer", "kitty",
		"--no-chrome",
		"--project", "proj_1",
	}, argv)

	assert.Equal(t, "kernel", resolveResumeExecutable("kernel"))
	assert.Equal(t, "/usr/local/bin/kernel", resolveResumeExecutable("/usr/local/bin/kernel"))
	assert.True(t, filepath.IsAbs(resolveResumeExecutable("./bin/kernel")))

	t.Setenv("KERNEL_PROJECT", "env_proj")
	assert.Equal(t, "env_proj", resolveProjectSelection(""))
}
