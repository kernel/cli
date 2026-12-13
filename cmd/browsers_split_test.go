package cmd

import (
	"context"
	"errors"
	"testing"

	"github.com/kernel/cli/pkg/termctl"
	"github.com/spf13/cobra"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

type stubSplitTerminal struct {
	current    *termctl.Pane
	currentErr error
	created    string
	splitErr   error

	splitFrom termctl.Pane
	splitOpts termctl.SplitOptions
	splits    int
}

func (s *stubSplitTerminal) Name() string { return "stubterm" }

func (s *stubSplitTerminal) CurrentPane(context.Context) (*termctl.Pane, error) {
	return s.current, s.currentErr
}

func (s *stubSplitTerminal) ListPanes(context.Context) ([]termctl.Pane, error) { return nil, nil }

func (s *stubSplitTerminal) FindNeighbor(context.Context, termctl.Pane, termctl.SplitDirection) (*termctl.Pane, error) {
	return nil, nil
}

func (s *stubSplitTerminal) Split(_ context.Context, from termctl.Pane, opts termctl.SplitOptions) (string, error) {
	s.splits++
	s.splitFrom, s.splitOpts = from, opts
	return s.created, s.splitErr
}

func (s *stubSplitTerminal) SendText(context.Context, string, string) error { return nil }

func (s *stubSplitTerminal) Focus(context.Context, string) error { return nil }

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

	name, id, err := LaunchInTerminalSplit(context.Background(), termctl.SplitRight, 0.4, argv)
	require.NoError(t, err)
	assert.Equal(t, "stubterm", name)
	assert.Equal(t, "pane-2", id)
	assert.Equal(t, termctl.Pane{ID: "pane-1", Tab: "tab-1"}, stub.splitFrom)
	assert.Equal(t, termctl.SplitOptions{Direction: termctl.SplitRight, Ratio: 0.4, Command: argv}, stub.splitOpts)

	_, _, err = LaunchInTerminalSplit(context.Background(), termctl.SplitDirection("below"), 0, argv)
	require.NoError(t, err)
	assert.Equal(t, termctl.SplitDown, stub.splitOpts.Direction, "aliases are normalised")
	assert.Zero(t, stub.splitOpts.Ratio)
}

func TestLaunchInTerminalSplitRejectsBadInput(t *testing.T) {
	stub := &stubSplitTerminal{current: &termctl.Pane{ID: "pane-1"}}
	useSplitTerminal(t, stub)
	argv := []string{"kernel", "browsers", "attach", "abc"}

	_, _, err := LaunchInTerminalSplit(context.Background(), termctl.SplitDirection("sideways"), 0, argv)
	assert.ErrorContains(t, err, "invalid split direction")
	for _, ratio := range []float64{-0.1, 1, 1.5} {
		_, _, err = LaunchInTerminalSplit(context.Background(), termctl.SplitRight, ratio, argv)
		assert.ErrorContains(t, err, "--split-ratio")
	}
	_, _, err = LaunchInTerminalSplit(context.Background(), termctl.SplitRight, 0, nil)
	assert.ErrorContains(t, err, "no command")
	assert.Zero(t, stub.splits)
}

func TestLaunchInTerminalSplitFailures(t *testing.T) {
	argv := []string{"kernel", "browsers", "attach", "abc"}

	t.Run("no supported terminal", func(t *testing.T) {
		useSplitTerminal(t, nil)
		name, id, err := LaunchInTerminalSplit(context.Background(), termctl.SplitRight, 0, argv)
		assert.ErrorContains(t, err, "none was detected")
		assert.Empty(t, name)
		assert.Empty(t, id)
	})

	t.Run("current pane unknown", func(t *testing.T) {
		stub := &stubSplitTerminal{currentErr: termctl.ErrPaneNotFound}
		useSplitTerminal(t, stub)
		name, _, err := LaunchInTerminalSplit(context.Background(), termctl.SplitRight, 0, argv)
		assert.ErrorIs(t, err, termctl.ErrPaneNotFound)
		assert.ErrorContains(t, err, "stubterm")
		assert.Equal(t, "stubterm", name)
		assert.Zero(t, stub.splits)
	})

	t.Run("split fails after the pane opened", func(t *testing.T) {
		stub := &stubSplitTerminal{current: &termctl.Pane{ID: "pane-1"}, created: "pane-2", splitErr: errors.New("resize refused")}
		useSplitTerminal(t, stub)
		name, id, err := LaunchInTerminalSplit(context.Background(), termctl.SplitRight, 0.3, argv)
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

	name, id, err := LaunchInTerminalSplit(context.Background(), termctl.SplitDown, 0, []string{"kernel", "browsers", "attach", "abc"})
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
	for _, ratio := range []string{"0", "1", "-0.2", "40"} {
		_, _, _, err = splitRequest(splitFlagsCommand(t, "--split", "left", "--split-ratio", ratio))
		assert.ErrorContains(t, err, "--split-ratio must be", ratio)
	}
}

func TestStripSplitFlags(t *testing.T) {
	cases := []struct {
		name string
		in   []string
		want []string
	}{
		{"separate values", []string{"browsers", "attach", "abc", "--split", "right", "--split-ratio", "0.4", "--fps", "10"},
			[]string{"browsers", "attach", "abc", "--fps", "10"}},
		{"inline values", []string{"browsers", "attach", "--split=down", "abc", "--split-ratio=0.3"},
			[]string{"browsers", "attach", "abc"}},
		{"untouched", []string{"browsers", "attach", "abc", "--no-chrome"}, []string{"browsers", "attach", "abc", "--no-chrome"}},
		{"similar flag names", []string{"--splitter", "x", "--split-ratios=2"}, []string{"--splitter", "x", "--split-ratios=2"}},
		{"after terminator", []string{"--split", "up", "--", "--split", "right"}, []string{"--", "--split", "right"}},
		{"trailing flag without a value", []string{"attach", "abc", "--split"}, []string{"attach", "abc"}},
		{"empty", nil, []string{}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			assert.Equal(t, tc.want, stripSplitFlags(tc.in))
		})
	}
}

func TestSplitRelaunchArgv(t *testing.T) {
	argv := splitRelaunchArgv([]string{"browsers", "attach", "abc", "--split", "right", "--no-chrome"})
	require.Len(t, argv, 5)
	assert.NotEmpty(t, argv[0])
	assert.Equal(t, []string{"browsers", "attach", "abc", "--no-chrome"}, argv[1:])
}
