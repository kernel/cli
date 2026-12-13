package cmd

import (
	"context"
	"errors"
	"fmt"
	"os"
	"strings"

	"github.com/kernel/cli/pkg/termctl"
	"github.com/spf13/cobra"
)

const (
	splitFlag      = "split"
	splitRatioFlag = "split-ratio"
)

var detectSplitTerminal = func() termctl.Terminal {
	return termctl.Detect(os.Getenv, nil)
}

// LaunchInTerminalSplit runs argv in a new pane beside the current one, using
// the terminal multiplexer this process is running in. A ratio of zero keeps
// the terminal's even split; otherwise it is the share given to the new pane.
// newPaneID is empty when the terminal does not report the pane it created.
func LaunchInTerminalSplit(ctx context.Context, dir termctl.SplitDirection, ratio float64, argv []string) (termName string, newPaneID string, err error) {
	dir, err = termctl.ParseSplitDirection(string(dir))
	if err != nil {
		return "", "", err
	}
	if ratio != 0 && (ratio <= 0 || ratio >= 1) {
		return "", "", fmt.Errorf("--%s must be greater than 0 and less than 1", splitRatioFlag)
	}
	if len(argv) == 0 {
		return "", "", errors.New("no command to run in the split")
	}
	term := detectSplitTerminal()
	if term == nil {
		return "", "", fmt.Errorf("--%s needs Rex, tmux, kitty, WezTerm, or Ghostty, and none was detected", splitFlag)
	}
	pane, err := term.CurrentPane(ctx)
	if err != nil {
		return term.Name(), "", fmt.Errorf("find the current %s pane: %w", term.Name(), err)
	}
	newPaneID, err = term.Split(ctx, *pane, termctl.SplitOptions{Direction: dir, Ratio: ratio, Command: argv})
	if err != nil {
		return term.Name(), newPaneID, fmt.Errorf("open %s split: %w", term.Name(), err)
	}
	return term.Name(), newPaneID, nil
}

// addSplitFlags registers --split and --split-ratio on cmd.
func addSplitFlags(cmd *cobra.Command) {
	cmd.Flags().String(splitFlag, "", "Open in a new terminal split: 'right', 'left', 'down', or 'up' (Rex, tmux, kitty, WezTerm, Ghostty)")
	cmd.Flags().Float64(splitRatioFlag, 0, "Share of the current pane given to the split, between 0 and 1 (default: even split)")
}

// splitRequest reads the flags registered by addSplitFlags. requested is
// false when --split was not given.
func splitRequest(cmd *cobra.Command) (dir termctl.SplitDirection, ratio float64, requested bool, err error) {
	raw, _ := cmd.Flags().GetString(splitFlag)
	ratio, _ = cmd.Flags().GetFloat64(splitRatioFlag)
	if strings.TrimSpace(raw) == "" {
		if cmd.Flags().Changed(splitRatioFlag) {
			return "", 0, false, fmt.Errorf("--%s requires --%s", splitRatioFlag, splitFlag)
		}
		return "", 0, false, nil
	}
	dir, err = termctl.ParseSplitDirection(raw)
	if err != nil {
		return "", 0, false, fmt.Errorf("invalid --%s %q (must be 'right', 'left', 'down', or 'up')", splitFlag, raw)
	}
	if cmd.Flags().Changed(splitRatioFlag) && (ratio <= 0 || ratio >= 1) {
		return "", 0, false, fmt.Errorf("--%s must be greater than 0 and less than 1", splitRatioFlag)
	}
	return dir, ratio, true, nil
}

// stripSplitFlags removes --split and --split-ratio, with their values, from
// command-line arguments so a relaunched command does not split again.
func stripSplitFlags(args []string) []string {
	kept := make([]string, 0, len(args))
	for i := 0; i < len(args); i++ {
		arg := args[i]
		if arg == "--" {
			return append(kept, args[i:]...)
		}
		name, _, inline := strings.Cut(arg, "=")
		if name == "--"+splitFlag || name == "--"+splitRatioFlag {
			if !inline {
				i++
			}
			continue
		}
		kept = append(kept, arg)
	}
	return kept
}

// splitRelaunchArgv builds the command that reruns this invocation inside a
// split: the current executable followed by args without the split flags.
func splitRelaunchArgv(args []string) []string {
	executable, err := os.Executable()
	if err != nil || executable == "" {
		executable = "kernel"
	}
	return append([]string{executable}, stripSplitFlags(args)...)
}
