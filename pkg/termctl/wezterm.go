package termctl

import (
	"context"
	"encoding/json"
	"fmt"
	"strconv"
	"strings"
)

type weztermTerminal struct {
	getenv func(string) string
	run    CommandRunner
}

type weztermPane struct {
	WindowID int    `json:"window_id"`
	TabID    int    `json:"tab_id"`
	PaneID   int    `json:"pane_id"`
	TTYName  string `json:"tty_name"`
	LeftCol  *int   `json:"left_col"`
	TopRow   *int   `json:"top_row"`
	Size     *struct {
		Rows int `json:"rows"`
		Cols int `json:"cols"`
	} `json:"size"`
}

func (p weztermPane) tab() string {
	return fmt.Sprintf("%d:%d", p.WindowID, p.TabID)
}

var weztermSplitFlags = map[SplitDirection]string{
	SplitRight: "--right",
	SplitLeft:  "--left",
	SplitDown:  "--bottom",
	SplitUp:    "--top",
}

func (t *weztermTerminal) Name() string { return "wezterm" }

func (t *weztermTerminal) cli(ctx context.Context, stdin string, args ...string) (string, error) {
	return t.run.Run(ctx, "wezterm", append([]string{"cli"}, args...), stdin)
}

func (t *weztermTerminal) list(ctx context.Context) ([]weztermPane, error) {
	out, err := t.cli(ctx, "", "list", "--format", "json")
	if err != nil {
		return nil, err
	}
	var listed []weztermPane
	if err := json.Unmarshal([]byte(out), &listed); err != nil {
		return nil, fmt.Errorf("parse wezterm cli list: %w", err)
	}
	return listed, nil
}

func (t *weztermTerminal) panes(ctx context.Context) ([]Pane, error) {
	listed, err := t.list(ctx)
	if err != nil {
		return nil, err
	}
	panes := make([]Pane, 0, len(listed))
	for _, pane := range listed {
		panes = append(panes, Pane{ID: strconv.Itoa(pane.PaneID), Tab: pane.tab(), TTY: pane.TTYName})
	}
	return panes, nil
}

func (t *weztermTerminal) CurrentPane(ctx context.Context) (*Pane, error) {
	id := t.getenv("WEZTERM_PANE")
	if id == "" {
		return nil, fmt.Errorf("%w: WEZTERM_PANE is not set", ErrPaneNotFound)
	}
	panes, err := t.panes(ctx)
	if err != nil {
		return nil, err
	}
	return paneByID(panes, id)
}

func (t *weztermTerminal) ListPanes(ctx context.Context) ([]Pane, error) {
	panes, err := t.panes(ctx)
	if err != nil {
		return nil, err
	}
	fillCommands(ctx, t.run, panes)
	return panes, nil
}

func (t *weztermTerminal) FindNeighbor(ctx context.Context, from Pane, dir SplitDirection) (*Pane, error) {
	if err := requireDirection(dir); err != nil {
		return nil, err
	}
	listed, err := t.list(ctx)
	if err != nil {
		return nil, err
	}
	var rects []PaneRect
	for _, pane := range listed {
		if pane.tab() != from.Tab || pane.Size == nil || pane.LeftCol == nil || pane.TopRow == nil {
			continue
		}
		rects = append(rects, PaneRect{
			ID:     strconv.Itoa(pane.PaneID),
			Left:   *pane.LeftCol,
			Top:    *pane.TopRow,
			Right:  *pane.LeftCol + pane.Size.Cols - 1,
			Bottom: *pane.TopRow + pane.Size.Rows - 1,
		})
	}
	return neighborIn(rects, from, dir), nil
}

func (t *weztermTerminal) Split(ctx context.Context, from Pane, opts SplitOptions) (string, error) {
	if err := requireDirection(opts.Direction); err != nil {
		return "", err
	}
	args := []string{"split-pane", weztermSplitFlags[opts.Direction]}
	if from.ID != "" {
		args = append(args, "--pane-id", from.ID)
	}
	if opts.sized() {
		args = append(args, "--percent", opts.percent())
	}
	if len(opts.Command) > 0 {
		args = append(append(args, "--"), opts.Command...)
	}
	out, err := t.cli(ctx, "", args...)
	if err != nil {
		return "", err
	}
	return strings.TrimSpace(out), nil
}

func (t *weztermTerminal) SendText(ctx context.Context, paneID, text string) error {
	if text == "" {
		return nil
	}
	_, err := t.cli(ctx, text, "send-text", "--pane-id", paneID)
	return err
}

func (t *weztermTerminal) Focus(ctx context.Context, paneID string) error {
	_, err := t.cli(ctx, "", "activate-pane", "--pane-id", paneID)
	return err
}
