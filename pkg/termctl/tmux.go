package termctl

import (
	"context"
	"fmt"
	"os"
	"strconv"
	"strings"
	"sync/atomic"
	"time"
)

var tmuxSendBufferSeq atomic.Uint64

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

func (t *tmuxTerminal) windowPanes(ctx context.Context, targetPane string) (panes []Pane, rects []PaneRect, running []string, err error) {
	args := []string{"list-panes"}
	if targetPane != "" {
		args = append(args, "-t", targetPane)
	}
	args = append(args, "-F",
		"#{session_name}\t#{window_id}\t#{pane_id}\t#{pane_tty}\t#{pane_current_command}\t#{pane_left}\t#{pane_top}\t#{pane_right}\t#{pane_bottom}")
	out, err := t.tmux(ctx, "", args...)
	if err != nil {
		return nil, nil, nil, err
	}
	for _, row := range tmuxRows(out, 9) {
		panes = append(panes, Pane{ID: row[2], Tab: row[0] + ":" + row[1], TTY: row[3]})
		running = append(running, row[4])
		if row[5] != "" {
			edges := make([]int, 4)
			ok := true
			for i := range edges {
				v, cerr := strconv.Atoi(row[5+i])
				if cerr != nil {
					ok = false
					break
				}
				edges[i] = v
			}
			if ok {
				rects = append(rects, PaneRect{ID: row[2], Left: edges[0], Top: edges[1], Right: edges[2], Bottom: edges[3]})
			}
		}
	}
	return panes, rects, running, nil
}

func (t *tmuxTerminal) CurrentPane(ctx context.Context) (*Pane, error) {
	id := t.getenv("TMUX_PANE")
	if id == "" {
		return nil, fmt.Errorf("%w: TMUX_PANE is not set", ErrPaneNotFound)
	}
	panes, _, _, err := t.windowPanes(ctx, id)
	if err != nil {
		return nil, err
	}
	return paneByID(panes, id)
}

func (t *tmuxTerminal) AdjacentPanes(ctx context.Context, from Pane) ([]Pane, error) {
	panes, rects, _, err := t.windowPanes(ctx, from.ID)
	if err != nil {
		return nil, err
	}
	ids := adjacentIDs(rects, from.ID)
	if len(ids) == 0 {
		return nil, nil
	}
	byID := make(map[string]Pane, len(panes))
	for _, p := range panes {
		byID[p.ID] = p
	}
	out := make([]Pane, 0, len(ids))
	for _, id := range ids {
		if p, ok := byID[id]; ok {
			out = append(out, p)
		}
	}
	// Only foreground processes from ps count as active commands (never restore
	// tmux's pane_current_command when ps rejected a stopped/background job).
	fillCommands(ctx, t.run, out)
	return out, nil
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
	bufName := fmt.Sprintf("kernel-send-%d-%d", os.Getpid(), tmuxSendBufferSeq.Add(1))
	if _, err := t.tmux(ctx, text, "load-buffer", "-b", bufName, "-"); err != nil {
		return err
	}
	if _, err := t.tmux(ctx, "", "paste-buffer", "-p", "-d", "-b", bufName, "-t", paneID); err != nil {
		cleanCtx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		_, _ = t.tmux(cleanCtx, "", "delete-buffer", "-b", bufName)
		return err
	}
	return nil
}
