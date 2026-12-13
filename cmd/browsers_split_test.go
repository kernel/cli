package cmd

import (
	"context"
	"errors"
	"math"
	"testing"

	"github.com/kernel/cli/pkg/termctl"
	kernel "github.com/kernel/kernel-go-sdk"
	"github.com/kernel/kernel-go-sdk/option"
	"github.com/spf13/cobra"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

type stubSplitTerminal struct {
	name       string
	current    *termctl.Pane
	currentErr error
	created    string
	splitErr   error

	splitFrom termctl.Pane
	splitOpts termctl.SplitOptions
	splits    int
}

func (s *stubSplitTerminal) Name() string {
	if s.name != "" {
		return s.name
	}
	return "stubterm"
}

func (s *stubSplitTerminal) CurrentPane(context.Context) (*termctl.Pane, error) {
	return s.current, s.currentErr
}

func (s *stubSplitTerminal) AdjacentPanes(context.Context, termctl.Pane) ([]termctl.Pane, error) {
	return nil, nil
}

func (s *stubSplitTerminal) Split(_ context.Context, from termctl.Pane, opts termctl.SplitOptions) (string, error) {
	s.splits++
	s.splitFrom, s.splitOpts = from, opts
	return s.created, s.splitErr
}

func (s *stubSplitTerminal) SendText(context.Context, string, string) error { return nil }

func useSplitTerminal(t *testing.T, term termctl.Terminal) {
	t.Helper()
	original := detectSplitTerminal
	detectSplitTerminal = func() termctl.Terminal { return term }
	t.Cleanup(func() { detectSplitTerminal = original })
}

func TestLaunchInTerminalSplit(t *testing.T) {
	argv := []string{"/usr/local/bin/kernel", "browsers", "attach", "my browser"}
	stub := &stubSplitTerminal{current: &termctl.Pane{ID: "pane-1", Tab: "tab-1"}, created: "pane-2"}
	useSplitTerminal(t, stub)

	name, id, err := LaunchInTerminalSplit(context.Background(), termctl.SplitRight, 0.4, "", argv)
	require.NoError(t, err)
	assert.Equal(t, "stubterm", name)
	assert.Equal(t, "pane-2", id)
	assert.Equal(t, termctl.Pane{ID: "pane-1", Tab: "tab-1"}, stub.splitFrom)
	assert.Equal(t, termctl.SplitOptions{Direction: termctl.SplitRight, Ratio: 0.4, Command: argv}, stub.splitOpts)

	_, _, err = LaunchInTerminalSplit(context.Background(), termctl.SplitDirection("below"), 0, "", argv)
	require.NoError(t, err)
	assert.Equal(t, termctl.SplitDown, stub.splitOpts.Direction, "aliases are normalised")
	assert.Zero(t, stub.splitOpts.Ratio)
}

func TestLaunchInTerminalSplitRejectsBadInput(t *testing.T) {
	stub := &stubSplitTerminal{current: &termctl.Pane{ID: "pane-1"}}
	useSplitTerminal(t, stub)
	argv := []string{"kernel", "browsers", "attach", "abc"}

	_, _, err := LaunchInTerminalSplit(context.Background(), termctl.SplitDirection("sideways"), 0, "", argv)
	assert.ErrorContains(t, err, "invalid split direction")
	for _, ratio := range []float64{-0.1, 1, 1.5, math.NaN(), math.Inf(1), math.Inf(-1)} {
		_, _, err = LaunchInTerminalSplit(context.Background(), termctl.SplitRight, ratio, "", argv)
		assert.ErrorContains(t, err, "--split-ratio")
	}
	_, _, err = LaunchInTerminalSplit(context.Background(), termctl.SplitRight, 0, "", nil)
	assert.ErrorContains(t, err, "no command")
	assert.Zero(t, stub.splits)
}

func TestLaunchInTerminalSplitFailures(t *testing.T) {
	argv := []string{"kernel", "browsers", "attach", "abc"}

	t.Run("no supported terminal", func(t *testing.T) {
		useSplitTerminal(t, nil)
		name, id, err := LaunchInTerminalSplit(context.Background(), termctl.SplitRight, 0, "", argv)
		assert.ErrorContains(t, err, "none was detected")
		assert.Empty(t, name)
		assert.Empty(t, id)
	})

	t.Run("current pane unknown", func(t *testing.T) {
		stub := &stubSplitTerminal{currentErr: termctl.ErrPaneNotFound}
		useSplitTerminal(t, stub)
		name, _, err := LaunchInTerminalSplit(context.Background(), termctl.SplitRight, 0, "", argv)
		assert.ErrorIs(t, err, termctl.ErrPaneNotFound)
		assert.ErrorContains(t, err, "stubterm")
		assert.Equal(t, "stubterm", name)
		assert.Zero(t, stub.splits)
	})

	t.Run("split fails after the pane opened", func(t *testing.T) {
		stub := &stubSplitTerminal{current: &termctl.Pane{ID: "pane-1"}, created: "pane-2", splitErr: errors.New("resize refused")}
		useSplitTerminal(t, stub)
		name, id, err := LaunchInTerminalSplit(context.Background(), termctl.SplitRight, 0.3, "", argv)
		assert.ErrorContains(t, err, "open stubterm split: resize refused")
		assert.Equal(t, "stubterm", name)
		assert.Equal(t, "pane-2", id)
	})
}

func TestLaunchInTerminalSplitDrivesDetectedTerminal(t *testing.T) {
	runner := &recordingSplitRunner{replies: map[string]string{
		"rex block ls --json": `{"blocks":[{"block_id":"block:self","window_id":"window:1"}]}`,
		"rex split --block block:self --split below -- kernel browsers attach abc": "block:new\n",
	}}
	env := map[string]string{"REX_BLOCK": "block:self"}
	useSplitTerminal(t, termctl.Detect(func(key string) string { return env[key] }, runner))

	name, id, err := LaunchInTerminalSplit(context.Background(), termctl.SplitDown, 0, "", []string{"kernel", "browsers", "attach", "abc"})
	require.NoError(t, err)
	assert.Equal(t, "rex", name)
	assert.Equal(t, "block:new", id)
}

type recordingSplitRunner struct {
	replies map[string]string
}

func (r *recordingSplitRunner) Run(_ context.Context, name string, args []string, _ string) (string, error) {
	line := name
	for _, arg := range args {
		line += " " + arg
	}
	out, ok := r.replies[line]
	if !ok {
		return "", errors.New("nothing scripted for: " + line)
	}
	return out, nil
}

func splitFlagsCommand(t *testing.T, args ...string) *cobra.Command {
	t.Helper()
	cmd := &cobra.Command{Use: "attach"}
	addSplitFlags(cmd)
	require.NoError(t, cmd.ParseFlags(args))
	return cmd
}

func TestSplitRequest(t *testing.T) {
	_, _, requested, err := splitRequest(splitFlagsCommand(t))
	require.NoError(t, err)
	assert.False(t, requested)

	dir, ratio, requested, err := splitRequest(splitFlagsCommand(t, "--split", "right"))
	require.NoError(t, err)
	assert.True(t, requested)
	assert.Equal(t, termctl.SplitRight, dir)
	assert.Zero(t, ratio)

	dir, ratio, requested, err = splitRequest(splitFlagsCommand(t, "--split=above", "--split-ratio", "0.35"))
	require.NoError(t, err)
	assert.True(t, requested)
	assert.Equal(t, termctl.SplitUp, dir)
	assert.InDelta(t, 0.35, ratio, 1e-9)

	_, _, _, err = splitRequest(splitFlagsCommand(t, "--split", "diagonal"))
	assert.ErrorContains(t, err, "invalid --split")
	_, _, _, err = splitRequest(splitFlagsCommand(t, "--split-ratio", "0.4"))
	assert.ErrorContains(t, err, "--split-ratio requires --split")
	for _, ratio := range []string{"0", "1", "-0.2", "40", "NaN", "Inf", "-Inf"} {
		_, _, _, err = splitRequest(splitFlagsCommand(t, "--split", "left", "--split-ratio", ratio))
		assert.ErrorContains(t, err, "--split-ratio must be", ratio)
	}
}

func TestBrowsersCreateSplitRollbackAndWarning(t *testing.T) {
	t.Run("abort rolls back created browser even with cancelled parent ctx and reports cleanup failure", func(t *testing.T) {
		var deletedID string
		var deleteCtxErr error
		fake := &FakeBrowsersService{
			NewFunc: func(_ context.Context, _ kernel.BrowserNewParams, _ ...option.RequestOption) (*kernel.BrowserNewResponse, error) {
				return &kernel.BrowserNewResponse{SessionID: "ses_abort_1"}, nil
			},
			DeleteByIDFunc: func(ctx context.Context, id string, _ ...option.RequestOption) error {
				deletedID = id
				deleteCtxErr = ctx.Err()
				return errors.New("api timeout")
			},
		}
		ctx, cancel := context.WithCancel(context.Background())
		err := (BrowsersCmd{browsers: fake}).Create(ctx, BrowsersCreateInput{
			Output: "json",
			OnCreated: func(string) (bool, error) {
				cancel()
				return true, errors.New("open rex split: exit 1")
			},
		})
		require.Error(t, err)
		assert.Equal(t, "ses_abort_1", deletedID)
		assert.NoError(t, deleteCtxErr, "rollback delete must use an independent context")
		assert.ErrorContains(t, err, "ses_abort_1")
		assert.ErrorContains(t, err, "api timeout")
	})

	t.Run("post-launch sizing failure keeps live browser session", func(t *testing.T) {
		deleteCalled := false
		fake := &FakeBrowsersService{
			NewFunc: func(_ context.Context, _ kernel.BrowserNewParams, _ ...option.RequestOption) (*kernel.BrowserNewResponse, error) {
				return &kernel.BrowserNewResponse{SessionID: "ses_keep_1"}, nil
			},
			DeleteByIDFunc: func(context.Context, string, ...option.RequestOption) error {
				deleteCalled = true
				return nil
			},
		}
		err := (BrowsersCmd{browsers: fake}).Create(context.Background(), BrowsersCreateInput{
			Output: "json",
			OnCreated: func(string) (bool, error) {
				return false, errors.New("resize rex split: refused")
			},
		})
		require.NoError(t, err)
		assert.False(t, deleteCalled, "live split pane must not trigger browser deletion")
	})
}

func TestPreflightSplitRejectsGhosttyAndSessionlessRexRatio(t *testing.T) {
	t.Run("ghostty rejects --split-ratio during preflight", func(t *testing.T) {
		useSplitTerminal(t, &stubSplitTerminal{name: "ghostty", current: &termctl.Pane{ID: "g1"}})
		_, _, err := preflightSplit(context.Background(), 0.4)
		require.Error(t, err)
		assert.ErrorIs(t, err, termctl.ErrUnsupported)
		assert.ErrorContains(t, err, "Ghostty")
	})

	t.Run("sessionless rex rejects --split-ratio during preflight", func(t *testing.T) {
		t.Setenv("REX_SESSION", "")
		useSplitTerminal(t, &stubSplitTerminal{name: "rex", current: &termctl.Pane{ID: "block-1"}})
		_, _, err := preflightSplit(context.Background(), 0.4)
		require.Error(t, err)
		assert.ErrorIs(t, err, termctl.ErrUnsupported)
		assert.ErrorContains(t, err, "REX_SESSION")
	})

	t.Run("tmux rejects attach --split --renderer=kitty before splitting", func(t *testing.T) {
		t.Setenv("TMUX", "/tmp/tmux-501/default,123,0")
		stub := &stubSplitTerminal{name: "tmux", current: &termctl.Pane{ID: "%1"}}
		useSplitTerminal(t, stub)
		c := &cobra.Command{}
		c.Flags().Int("fps", 15, "")
		c.Flags().Int("quality", 80, "")
		c.Flags().Bool("fit-viewport", false, "")
		c.Flags().String("renderer", "kitty", "")
		c.Flags().Bool("no-chrome", false, "")
		c.Flags().String("project", "", "")
		addSplitFlags(c)
		require.NoError(t, c.Flags().Set("split", "right"))
		require.NoError(t, c.Flags().Set("renderer", "kitty"))
		err := runBrowsersAttach(c, []string{"ses_1"})
		require.Error(t, err)
		assert.ErrorContains(t, err, "--renderer=kitty is not supported inside tmux")
		assert.Zero(t, stub.splits)
	})
}

// Labels must match pkg/rex/kernel.lua's make_label so kernel_pick/kernel_attach/kernel_delete
// find panes opened with --split.
func TestKernelPaneLabelMatchesLuaModule(t *testing.T) {
	cases := []struct{ name, url, want string }{
		{"demo", "https://example.com/x", "demo [kernel:ses_1]"},
		{"", "https://example.com:8443/path?q=1", "example.com:8443 [kernel:ses_1]"},
		{"", "", "browser [kernel:ses_1]"},
		{"  ", "not a url", "browser [kernel:ses_1]"},
	}
	for _, tc := range cases {
		if got := kernelPaneLabel("ses_1", tc.name, tc.url); got != tc.want {
			t.Errorf("kernelPaneLabel(%q, %q) = %q, want %q", tc.name, tc.url, got, tc.want)
		}
	}
}
