package rex

import (
	_ "embed"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
)

//go:embed kernel.lua
var KernelLua string

const ModuleFilename = "kernel.lua"
const InitSnippet = `require("kernel").setup()`

// DefaultConfigDir returns Rex's default configuration directory:
// %AppData%\rex on Windows, or $XDG_CONFIG_HOME/rex (fallback ~/.config/rex) on Unix.
func DefaultConfigDir() (string, error) {
	if runtime.GOOS == "windows" {
		cfgDir, err := os.UserConfigDir()
		if err != nil {
			return "", fmt.Errorf("resolve config directory: %w", err)
		}
		return filepath.Join(cfgDir, "rex"), nil
	}
	if xdg := strings.TrimSpace(os.Getenv("XDG_CONFIG_HOME")); xdg != "" {
		return filepath.Join(xdg, "rex"), nil
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return "", fmt.Errorf("resolve home directory: %w", err)
	}
	return filepath.Join(home, ".config", "rex"), nil
}

type InstallOptions struct {
	Dir        string
	Force      bool
	AppendInit bool
}

type InstallResult struct {
	ModulePath   string `json:"module_path"`
	InitPath     string `json:"init_path"`
	InitModified bool   `json:"init_modified"`
}

// Install writes kernel.lua into Rex's config directory and optionally appends
// `require("kernel").setup()` to init.lua if not already present.
func Install(opts InstallOptions) (*InstallResult, error) {
	dir := strings.TrimSpace(opts.Dir)
	if dir == "" {
		var err error
		dir, err = DefaultConfigDir()
		if err != nil {
			return nil, err
		}
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return nil, fmt.Errorf("create rex config directory %s: %w", dir, err)
	}

	modPath := filepath.Join(dir, ModuleFilename)
	if !opts.Force {
		if _, err := os.Stat(modPath); err == nil {
			return nil, fmt.Errorf("%s already exists (re-run with --force to overwrite)", modPath)
		}
	}
	if err := os.WriteFile(modPath, []byte(KernelLua), 0o644); err != nil {
		return nil, fmt.Errorf("write %s: %w", modPath, err)
	}

	initPath := filepath.Join(dir, "init.lua")
	initModified := false
	if opts.AppendInit {
		existing, err := os.ReadFile(initPath)
		if err != nil && !os.IsNotExist(err) {
			return nil, fmt.Errorf("read %s: %w", initPath, err)
		}
		content := string(existing)
		if !strings.Contains(content, `require("kernel")`) && !strings.Contains(content, `require('kernel')`) {
			var b strings.Builder
			b.WriteString(content)
			if len(content) > 0 && !strings.HasSuffix(content, "\n") {
				b.WriteByte('\n')
			}
			b.WriteString(InitSnippet)
			b.WriteByte('\n')
			if err := os.WriteFile(initPath, []byte(b.String()), 0o644); err != nil {
				return nil, fmt.Errorf("update %s: %w", initPath, err)
			}
			initModified = true
		}
	}

	return &InstallResult{
		ModulePath:   modPath,
		InitPath:     initPath,
		InitModified: initModified,
	}, nil
}
