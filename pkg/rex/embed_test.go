package rex

import (
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestEmbeddedKernelLuaInvariants(t *testing.T) {
	require.NotEmpty(t, KernelLua)

	// Rex Lua 5.1 sandbox forbids io.popen and os.execute.
	assert.NotContains(t, KernelLua, "io.popen")
	assert.NotContains(t, KernelLua, "os.execute")

	// Avoid Lua 5.1/5.2 unpack incompatibility.
	assert.NotContains(t, KernelLua, "unpack(")

	// Verify all 9 expected custom actions are declared with dot-free names.
	expectedActions := []string{
		"kernel_pick",
		"kernel_new",
		"kernel_split",
		"kernel_float",
		"kernel_attach",
		"kernel_delete",
		"kernel_profiles",
		"kernel_proxies",
		"kernel_vaults",
	}
	nameRe := regexp.MustCompile(`name\s*=\s*"([^"]+)"`)
	matches := nameRe.FindAllStringSubmatch(KernelLua, -1)
	found := make(map[string]bool, len(matches))
	for _, m := range matches {
		assert.NotContains(t, m[1], ".", "Rex custom action names cannot contain dots")
		found[m[1]] = true
	}
	for _, want := range expectedActions {
		assert.True(t, found[want], "missing action %s", want)
	}

	// Verify OSC 7577 resume trust rule is guarded for older Rex preview builds and handles vault list JSON shape.
	assert.Contains(t, KernelLua, "if rex.set and rex.match and rex.match.name then")
	assert.Contains(t, KernelLua, `rex.set("resume.trust.kernel"`)
	assert.Contains(t, KernelLua, "rex.match.name")
	assert.Contains(t, KernelLua, "res.vaults")

	// Viewer blocks must close on exit so dead terminals are not reused.
	assert.NotContains(t, KernelLua, "on_completion = false")

	// Pickers paginate past the first page, respect profiles 99 cap, and deduplicate IDs.
	assert.Contains(t, KernelLua, "MAX_PICKER_PAGES")
	assert.Contains(t, KernelLua, "PROFILE_PAGE_LIMIT = 99")
	assert.NotContains(t, KernelLua, `"--per-page", "100"`)
	assert.Contains(t, KernelLua, `"--offset"`)
	assert.Contains(t, KernelLua, "not seen[key]")

	// Out-of-scope pool flags removed and JSON response guarded.
	assert.NotContains(t, KernelLua, "--pool-name")
	assert.Contains(t, KernelLua, `type(browser) == "table"`)

	// `kernel browsers delete` has no --yes flag.
	assert.NotContains(t, KernelLua, `"delete", sid, "--yes"`)
}

func TestInstallAndAppendInit(t *testing.T) {
	dir := t.TempDir()

	res, err := Install(InstallOptions{
		Dir:        dir,
		AppendInit: true,
	})
	require.NoError(t, err)
	assert.Equal(t, filepath.Join(dir, "kernel.lua"), res.ModulePath)
	assert.True(t, res.InitModified)

	modBytes, err := os.ReadFile(res.ModulePath)
	require.NoError(t, err)
	assert.Equal(t, KernelLua, string(modBytes))

	initBytes, err := os.ReadFile(res.InitPath)
	require.NoError(t, err)
	assert.Equal(t, InitSnippet+"\n", string(initBytes))

	// Without --force, second install refuses overwrite.
	_, err = Install(InstallOptions{Dir: dir})
	require.Error(t, err)

	// With --force and --append-init, init.lua is not duplicated.
	res2, err := Install(InstallOptions{
		Dir:        dir,
		Force:      true,
		AppendInit: true,
	})
	require.NoError(t, err)
	assert.False(t, res2.InitModified)

	initBytes2, err := os.ReadFile(res2.InitPath)
	require.NoError(t, err)
	assert.Equal(t, 1, strings.Count(string(initBytes2), InitSnippet))
}
