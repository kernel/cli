//go:build darwin

package browserview

import (
	"context"
	"crypto/sha256"
	_ "embed"
	"encoding/hex"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"time"
)

//go:embed native_scroll_helper.swift
var nativeScrollHelperSource []byte

const nativeHelperCompileTimeout = 20 * time.Second

// NativeScrollClient streams trackpad scroll and pinch events from a small
// AppKit helper process. A nil client is valid and does nothing.
type NativeScrollClient struct {
	session *nativeHelperSession
}

// StartNativeScroll starts the trackpad helper, compiling it with swiftc on
// first use. It returns (nil, nil) when native scrolling is disabled or
// unavailable, so callers fall back to terminal wheel events. Compilation and
// spawn happen in the background; if either fails, Events is closed.
func StartNativeScroll(ctx context.Context, enabled bool, getenv func(string) string) (*NativeScrollClient, error) {
	if !ShouldEnableNativeScroll("darwin", enabled, getenv) {
		return nil, nil
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return nil, nil
	}
	return startNativeScrollIn(ctx, filepath.Join(home, ".cache", "kernel")), nil
}

func startNativeScrollIn(ctx context.Context, cacheDir string) *NativeScrollClient {
	bin := nativeHelperPath(cacheDir)
	cached := isExecutableFile(bin)
	swiftc := ""
	if !cached {
		if swiftc = findSwiftc(ctx); swiftc == "" {
			return nil
		}
	}
	launch := func(ctx context.Context) (*nativeHelperProc, error) {
		if !cached {
			if err := compileNativeHelper(ctx, swiftc, bin); err != nil {
				return nil, err
			}
		}
		proc, err := spawnNativeHelper(ctx, bin)
		if err != nil && cached {
			// Drop a cached binary that no longer runs so the next start rebuilds it.
			_ = os.Remove(bin)
		}
		return proc, err
	}
	return &NativeScrollClient{session: startNativeHelperSession(ctx, launch)}
}

// Events delivers helper events. The channel is closed when the helper exits
// or fails to start; a nil client returns a nil channel.
func (c *NativeScrollClient) Events() <-chan NativeInputEvent {
	if c == nil {
		return nil
	}
	return c.session.events
}

// SetFocused arms the helper while the terminal pane has focus. The helper
// only reports scroll and pinch events while armed.
func (c *NativeScrollClient) SetFocused(focused bool) {
	if c != nil {
		c.session.setFocused(focused)
	}
}

func (c *NativeScrollClient) Close() error {
	if c == nil {
		return nil
	}
	return c.session.close()
}

func nativeHelperPath(cacheDir string) string {
	sum := sha256.Sum256(nativeScrollHelperSource)
	return filepath.Join(cacheDir, "native-scroll-helper-"+hex.EncodeToString(sum[:4]))
}

func isExecutableFile(path string) bool {
	info, err := os.Lstat(path)
	return err == nil && info.Mode().IsRegular() && info.Mode().Perm()&0o100 != 0 && info.Size() > 0
}

// findSwiftc returns the swiftc path, or "" when no usable toolchain is
// installed. /usr/bin/swiftc exists on every Mac as a shim that opens an
// "install developer tools" dialog when none are present, so the developer
// directory is checked before the shim is ever run.
func findSwiftc(ctx context.Context) string {
	swiftc, err := exec.LookPath("swiftc")
	if err != nil {
		return ""
	}
	ctx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	if err := exec.CommandContext(ctx, "xcode-select", "-p").Run(); err != nil {
		return ""
	}
	return swiftc
}

// compileNativeHelper builds the embedded source in a private temp dir and
// renames the result into place, so concurrent viewers never observe a
// partially written binary.
func compileNativeHelper(ctx context.Context, swiftc, bin string) error {
	dir := filepath.Dir(bin)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	tmp, err := os.MkdirTemp(dir, "native-scroll-build-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(tmp)

	src := filepath.Join(tmp, "main.swift")
	if err := os.WriteFile(src, nativeScrollHelperSource, 0o600); err != nil {
		return err
	}
	out := filepath.Join(tmp, "helper")

	ctx, cancel := context.WithTimeout(ctx, nativeHelperCompileTimeout)
	defer cancel()
	cmd := exec.CommandContext(ctx, swiftc, "-O", "-o", out, src)
	cmd.Dir = tmp
	// swiftc runs the frontend and linker as children; kill the whole group on timeout.
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	cmd.Cancel = func() error { return syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL) }
	cmd.WaitDelay = time.Second
	if output, err := cmd.CombinedOutput(); err != nil {
		return fmt.Errorf("compile native scroll helper: %w: %s", err, strings.TrimSpace(string(output)))
	}
	return os.Rename(out, bin)
}

func spawnNativeHelper(ctx context.Context, bin string) (*nativeHelperProc, error) {
	cmd := exec.CommandContext(ctx, bin)
	cmd.WaitDelay = time.Second
	stdin, err := cmd.StdinPipe()
	if err != nil {
		return nil, err
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		_ = stdin.Close()
		return nil, err
	}
	if err := cmd.Start(); err != nil {
		return nil, err
	}
	return &nativeHelperProc{stdin: stdin, stdout: stdout, wait: cmd.Wait}, nil
}
