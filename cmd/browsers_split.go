package cmd

import (
	"context"
	"errors"
	"fmt"
	"math"
	"net/url"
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

func validateSplitRatio(ratio float64, explicit bool) error {
	if math.IsNaN(ratio) || math.IsInf(ratio, 0) {
		return fmt.Errorf("--%s must be a finite number between 0 and 1", splitRatioFlag)
	}
	if explicit || ratio != 0 {
		if ratio <= 0 || ratio >= 1 {
			return fmt.Errorf("--%s must be greater than 0 and less than 1", splitRatioFlag)
		}
	}
	return nil
}

// preflightSplit verifies a supported terminal, compatible sizing support, and current
// pane exist before creating or acquiring any billable cloud browser.
func preflightSplit(ctx context.Context, ratio float64) (termctl.Terminal, *termctl.Pane, error) {
	term := detectSplitTerminal()
	if term == nil {
		return nil, nil, fmt.Errorf("--%s needs Rex, tmux, kitty, WezTerm, or Ghostty, and none was detected", splitFlag)
	}
	if ratio > 0 {
		switch term.Name() {
		case "ghostty":
			return term, nil, fmt.Errorf("%w: Ghostty splits do not support --%s", termctl.ErrUnsupported, splitRatioFlag)
		case "rex":
			if os.Getenv("REX_SESSION") == "" {
				return term, nil, fmt.Errorf("%w: resizing a Rex split requires REX_SESSION", termctl.ErrUnsupported)
			}
		}
	}
	pane, err := term.CurrentPane(ctx)
	if err != nil {
		return term, nil, fmt.Errorf("find the current %s pane: %w", term.Name(), err)
	}
	return term, pane, nil
}

// LaunchInTerminalSplit runs argv in a new pane beside the current one.
// A non-empty newPaneID alongside a non-nil err means the pane opened (and the
// command is running inside it) but post-launch sizing/positioning failed.
func LaunchInTerminalSplit(ctx context.Context, dir termctl.SplitDirection, ratio float64, label string, argv []string) (termName string, newPaneID string, err error) {
	dir, err = termctl.ParseSplitDirection(string(dir))
	if err != nil {
		return "", "", err
	}
	if err := validateSplitRatio(ratio, false); err != nil {
		return "", "", err
	}
	if len(argv) == 0 {
		return "", "", errors.New("no command to run in the split")
	}
	term, pane, err := preflightSplit(ctx, ratio)
	if err != nil {
		if term != nil {
			return term.Name(), "", err
		}
		return "", "", err
	}
	return openTerminalSplit(ctx, term, *pane, dir, ratio, label, argv)
}

func openTerminalSplit(ctx context.Context, term termctl.Terminal, pane termctl.Pane, dir termctl.SplitDirection, ratio float64, label string, argv []string) (string, string, error) {
	newPaneID, err := term.Split(ctx, pane, termctl.SplitOptions{Direction: dir, Ratio: ratio, Command: argv, Label: label})
	if err != nil {
		return term.Name(), newPaneID, fmt.Errorf("open %s split: %w", term.Name(), err)
	}
	return term.Name(), newPaneID, nil
}

// kernelPaneLabel names a browser viewer pane the way pkg/rex/kernel.lua does
// ("<name or start URL host> [kernel:<session_id>]"), so the Rex actions
// (kernel_pick, kernel_attach, kernel_delete) find panes opened with --split.
func kernelPaneLabel(sessionID, name, startURL string) string {
	display := strings.TrimSpace(name)
	if display == "" && startURL != "" {
		if u, err := url.Parse(startURL); err == nil && u.Scheme != "" {
			display = u.Host
		}
	}
	if display == "" {
		display = "browser"
	}
	return display + " [kernel:" + sessionID + "]"
}

// addSplitFlags registers --split and --split-ratio on cmd.
func addSplitFlags(cmd *cobra.Command) {
	cmd.Flags().String(splitFlag, "", "Open in a new terminal split: 'right', 'left', 'down', or 'up' (Rex, tmux, kitty, WezTerm, Ghostty)")
	cmd.Flags().Float64(splitRatioFlag, 0, "Share of the current pane given to the split, between 0 and 1 (default: even split)")
}

// splitRequest reads and validates --split and --split-ratio.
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
	if err := validateSplitRatio(ratio, cmd.Flags().Changed(splitRatioFlag)); err != nil {
		return "", 0, false, err
	}
	return dir, ratio, true, nil
}
