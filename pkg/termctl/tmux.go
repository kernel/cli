package termctl

import (
	"context"
	"fmt"
	"slices"
	"strconv"
	"strings"
)

// tmuxSendBuffer is the paste buffer SendText loads and deletes on each call.
const tmuxSendBuffer = "kernel-send"

type tmuxTerminal struct {
	getenv func(string) string
	run    CommandRunner
}

func (t *tmuxTerminal) Name() string { return "tmux" }

func (t *tmuxTerminal) tmux(ctx context.Context, stdin string, args ...string) (string, error) {
	return t.run.Run(ctx, "tmux", args, stdin)
}

func tmuxRows(out string, columns int) [][]string {
	var rows [][]string
	for _, line := range strings.Split(out, "\n") {
		if strings.TrimSpace(line) == "" {
			continue
		}
		fields := strings.Split(line, "\t")
		for len(fields) < columns {
			fields = append(fields, "")
		}
		rows = append(rows, fields)
	}
	return rows
}

func (t *tmuxTerminal) panes(ctx context.Context) (panes []Pane, running []string, err error) {
	out, err := t.tmux(ctx, "", "list-panes", "-a", "-F",
		"#{session_name}\t#{window_id}\t#{pane_id}\t#{pane_tty}\t#{pane_current_command}")
	if err != nil {
		return nil, nil, err
	}
	for _, row := range tmuxRows(out, 5) {
		panes = append(panes, Pane{ID: row[2], Tab: row[0] + ":" + row[1], TTY: row[3]})
		running = append(running, row[4])
	}
	return panes, running, nil
}

func (t *tmuxTerminal) CurrentPane(ctx context.Context) (*Pane, error) {
	id := t.getenv("TMUX_PANE")
	if id == "" {
		return nil, fmt.Errorf("%w: TMUX_PANE is not set", ErrPaneNotFound)
	}
	panes, _, err := t.panes(ctx)
	if err != nil {
		return nil, err
	}
	return paneByID(panes, id)
}

func (t *tmuxTerminal) ListPanes(ctx context.Context) ([]Pane, error) {
	panes, running, err := t.panes(ctx)
	if err != nil {
		return nil, err
	}
	fillCommands(ctx, t.run, panes)
	for i := range panes {
		if panes[i].Command == "" {
			panes[i].Command = running[i]
		}
	}
	return panes, nil
}

func (t *tmuxTerminal) FindNeighbor(ctx context.Context, from Pane, dir SplitDirection) (*Pane, error) {
	if err := requireDirection(dir); err != nil {
		return nil, err
	}
	out, err := t.tmux(ctx, "", "list-panes", "-t", from.ID, "-F",
		"#{pane_id}\t#{pane_left}\t#{pane_top}\t#{pane_right}\t#{pane_bottom}")
	if err != nil {
		return nil, err
	}
	var rects []PaneRect
	for _, row := range tmuxRows(out, 5) {
		edges := make([]int, 4)
		for i := range edges {
			if edges[i], err = strconv.Atoi(row[i+1]); err != nil {
				return nil, fmt.Errorf("parse tmux pane geometry %q: %w", strings.Join(row, " "), err)
			}
		}
		rects = append(rects, PaneRect{ID: row[0], Left: edges[0], Top: edges[1], Right: edges[2], Bottom: edges[3]})
	}
	return neighborIn(rects, from, dir), nil
}

func (t *tmuxTerminal) Split(ctx context.Context, from Pane, opts SplitOptions) (string, error) {
	if err := requireDirection(opts.Direction); err != nil {
		return "", err
	}
	args := []string{"split-window", "-v"}
	if opts.Direction.horizontal() {
		args[1] = "-h"
	}
	if opts.Direction.before() {
		args = append(args, "-b")
	}
	if opts.sized() {
		args = append(args, "-l", opts.percent()+"%")
	}
	args = append(args, "-t", from.ID, "-P", "-F", "#{pane_id}")
	if len(opts.Command) > 0 {
		args = append(args, quoteCommand(opts.Command))
	}
	out, err := t.tmux(ctx, "", args...)
	if err != nil {
		return "", err
	}
	return strings.TrimSpace(out), nil
}

func (t *tmuxTerminal) SendText(ctx context.Context, paneID, text string) error {
	if text == "" {
		return nil
	}
	if _, err := t.tmux(ctx, text, "load-buffer", "-b", tmuxSendBuffer, "-"); err != nil {
		return err
	}
	_, err := t.tmux(ctx, "", "paste-buffer", "-p", "-d", "-b", tmuxSendBuffer, "-t", paneID)
	return err
}

// activeClient returns the TTY of the client the user is looking at: the
// focused one, or failing that the most recently active.
func (t *tmuxTerminal) activeClient(ctx context.Context) string {
	out, err := t.tmux(ctx, "", "list-clients", "-F", "#{client_tty}\t#{client_flags}\t#{client_activity}")
	if err != nil {
		return ""
	}
	best, bestFocused, bestActivity := "", false, int64(-1)
	for _, row := range tmuxRows(out, 3) {
		focused := slices.Contains(strings.Split(row[1], ","), "focused")
		activity, _ := strconv.ParseInt(row[2], 10, 64)
		if best == "" || (focused && !bestFocused) || (focused == bestFocused && activity > bestActivity) {
			best, bestFocused, bestActivity = row[0], focused, activity
		}
	}
	return best
}

func (t *tmuxTerminal) Focus(ctx context.Context, paneID string) error {
	if client := t.activeClient(ctx); client != "" {
		_, err := t.tmux(ctx, "", "switch-client", "-c", client, "-t", paneID)
		return err
	}
	if _, err := t.tmux(ctx, "", "select-window", "-t", paneID); err != nil {
		return err
	}
	_, err := t.tmux(ctx, "", "select-pane", "-t", paneID)
	return err
}
