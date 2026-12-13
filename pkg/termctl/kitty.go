package termctl

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"strconv"
	"strings"
)

// kittyGrid is the size of the square that kitty's split tree is laid out on
// to recover pane rectangles.
const kittyGrid = 10000

var errKittyRemoteControl = errors.New(`kitty remote control is switched off. Add these lines to kitty.conf, then quit and reopen kitty:
  allow_remote_control socket-only
  listen_on unix:/tmp/kitty`)

type kittyTerminal struct {
	getenv func(string) string
	run    CommandRunner
	bin    string
}

// kittyBinary prefers kitten, which starts faster than kitty for remote control.
func kittyBinary(lookPath func(string) (string, error)) string {
	if _, err := lookPath("kitten"); err == nil {
		return "kitten"
	}
	return "kitty"
}

type kittyWindow struct {
	ID                  int  `json:"id"`
	PID                 *int `json:"pid"`
	ForegroundProcesses []struct {
		PID     *int     `json:"pid"`
		Cmdline []string `json:"cmdline"`
	} `json:"foreground_processes"`
}

// kittyNode is one entry of the splits layout tree: a window group ID or a
// pair of further entries.
type kittyNode struct {
	Leaf *int
	Pair *kittyPair
}

type kittyPair struct {
	Horizontal *bool      `json:"horizontal"`
	Bias       *float64   `json:"bias"`
	One        *kittyNode `json:"one"`
	Two        *kittyNode `json:"two"`
}

func (n *kittyNode) UnmarshalJSON(data []byte) error {
	var leaf int
	if err := json.Unmarshal(data, &leaf); err == nil {
		n.Leaf = &leaf
		return nil
	}
	var pair kittyPair
	if err := json.Unmarshal(data, &pair); err != nil {
		return err
	}
	n.Pair = &pair
	return nil
}

type kittyTab struct {
	ID          int    `json:"id"`
	IsActive    bool   `json:"is_active"`
	Layout      string `json:"layout"`
	LayoutState struct {
		Pairs *kittyNode `json:"pairs"`
	} `json:"layout_state"`
	EnabledLayouts []string      `json:"enabled_layouts"`
	Windows        []kittyWindow `json:"windows"`
	Groups         []struct {
		ID      int   `json:"id"`
		Windows []int `json:"windows"`
	} `json:"groups"`
}

type kittyOSWindow struct {
	ID   int        `json:"id"`
	Tabs []kittyTab `json:"tabs"`
}

func (tab kittyTab) has(window int) bool {
	for _, w := range tab.Windows {
		if w.ID == window {
			return true
		}
	}
	return false
}

// rects rebuilds pane rectangles from the splits layout tree. Other layouts
// do not expose geometry and yield nothing.
func (tab kittyTab) rects() []PaneRect {
	if tab.Layout != "splits" || tab.LayoutState.Pairs == nil {
		return nil
	}
	groups := map[int]int{}
	for _, group := range tab.Groups {
		if len(group.Windows) > 0 {
			groups[group.ID] = group.Windows[0]
		}
	}
	var rects []PaneRect
	var walk func(node *kittyNode, left, top, width, height int)
	walk = func(node *kittyNode, left, top, width, height int) {
		if node == nil {
			return
		}
		if node.Leaf != nil {
			id, ok := *node.Leaf, tab.has(*node.Leaf)
			if !ok {
				id, ok = groups[*node.Leaf]
			}
			if ok {
				rects = append(rects, PaneRect{
					ID: strconv.Itoa(id), Left: left, Top: top, Right: left + width - 1, Bottom: top + height - 1,
				})
			}
			return
		}
		pair := node.Pair
		if pair.One == nil || pair.Two == nil {
			only := pair.One
			if only == nil {
				only = pair.Two
			}
			walk(only, left, top, width, height)
			return
		}
		bias := 0.5
		if pair.Bias != nil {
			bias = *pair.Bias
		}
		if pair.Horizontal == nil || *pair.Horizontal {
			first := int(math.Round(float64(width) * bias))
			walk(pair.One, left, top, first, height)
			walk(pair.Two, left+first, top, width-first, height)
			return
		}
		first := int(math.Round(float64(height) * bias))
		walk(pair.One, left, top, width, first)
		walk(pair.Two, left, top+first, width, height-first)
	}
	walk(tab.LayoutState.Pairs, 0, 0, kittyGrid, kittyGrid)
	return rects
}

func (t *kittyTerminal) Name() string { return "kitty" }

func (t *kittyTerminal) kitty(ctx context.Context, stdin string, args ...string) (string, error) {
	full := []string{"@"}
	if to := t.getenv("KITTY_LISTEN_ON"); to != "" && !strings.HasPrefix(to, "fd:") {
		full = append(full, "--to", to)
	}
	out, err := t.run.Run(ctx, t.bin, append(full, args...), stdin)
	if err != nil && strings.Contains(err.Error(), "Remote control is disabled") {
		return out, errKittyRemoteControl
	}
	return out, err
}

func (t *kittyTerminal) osWindows(ctx context.Context) ([]kittyOSWindow, error) {
	out, err := t.kitty(ctx, "", "ls")
	if err != nil {
		return nil, err
	}
	var windows []kittyOSWindow
	if err := json.Unmarshal([]byte(out), &windows); err != nil {
		return nil, fmt.Errorf("parse kitty @ ls: %w", err)
	}
	return windows, nil
}

func kittyTabs(windows []kittyOSWindow) []kittyTab {
	var tabs []kittyTab
	for _, osWindow := range windows {
		tabs = append(tabs, osWindow.Tabs...)
	}
	return tabs
}

func (t *kittyTerminal) CurrentPane(ctx context.Context) (*Pane, error) {
	id := t.getenv("KITTY_WINDOW_ID")
	if id == "" {
		return nil, fmt.Errorf("%w: KITTY_WINDOW_ID is not set", ErrPaneNotFound)
	}
	panes, err := t.ListPanes(ctx)
	if err != nil {
		return nil, err
	}
	return paneByID(panes, id)
}

func (t *kittyTerminal) ListPanes(ctx context.Context) ([]Pane, error) {
	windows, err := t.osWindows(ctx)
	if err != nil {
		return nil, err
	}
	var panes []Pane
	var pids, known []int
	for _, osWindow := range windows {
		for _, tab := range osWindow.Tabs {
			for _, window := range tab.Windows {
				pid := 0
				if window.PID != nil {
					pid = *window.PID
				} else if len(window.ForegroundProcesses) > 0 && window.ForegroundProcesses[0].PID != nil {
					pid = *window.ForegroundProcesses[0].PID
				}
				var commands []string
				for _, process := range window.ForegroundProcesses {
					commands = append(commands, strings.Join(process.Cmdline, " "))
				}
				panes = append(panes, Pane{
					ID:      strconv.Itoa(window.ID),
					Tab:     fmt.Sprintf("%d:%d", osWindow.ID, tab.ID),
					Command: strings.Join(commands, "\n"),
				})
				pids = append(pids, pid)
				if pid > 0 {
					known = append(known, pid)
				}
			}
		}
	}
	ttys := ttysByPID(ctx, t.run, known)
	for i := range panes {
		panes[i].TTY = ttys[pids[i]]
	}
	return panes, nil
}

func (t *kittyTerminal) FindNeighbor(ctx context.Context, from Pane, dir SplitDirection) (*Pane, error) {
	if err := requireDirection(dir); err != nil {
		return nil, err
	}
	self, err := strconv.Atoi(from.ID)
	if err != nil {
		return nil, fmt.Errorf("invalid kitty window id %q", from.ID)
	}
	windows, err := t.osWindows(ctx)
	if err != nil {
		return nil, err
	}
	for _, tab := range kittyTabs(windows) {
		if tab.has(self) {
			return neighborIn(tab.rects(), from, dir), nil
		}
	}
	return nil, nil
}

// ensureSplitsLayout switches the pane's tab to the splits layout, the only
// one kitty can place a split in, when that layout is enabled.
func (t *kittyTerminal) ensureSplitsLayout(ctx context.Context, paneID string) error {
	self, _ := strconv.Atoi(paneID)
	windows, err := t.osWindows(ctx)
	if err != nil {
		return err
	}
	tabs := kittyTabs(windows)
	var tab *kittyTab
	for i := range tabs {
		if tabs[i].has(self) {
			tab = &tabs[i]
			break
		}
		if tab == nil && tabs[i].IsActive {
			tab = &tabs[i]
		}
	}
	if tab == nil || tab.Layout == "splits" {
		return nil
	}
	enabled := false
	for _, layout := range tab.EnabledLayouts {
		if layout == "splits" || strings.HasPrefix(layout, "splits:") {
			enabled = true
			break
		}
	}
	if !enabled {
		return nil
	}
	args := []string{"goto-layout"}
	if self > 0 {
		args = append(args, "--match", "id:"+strconv.Itoa(self))
	}
	_, err = t.kitty(ctx, "", append(args, "splits")...)
	return err
}

func (t *kittyTerminal) Split(ctx context.Context, from Pane, opts SplitOptions) (string, error) {
	if err := requireDirection(opts.Direction); err != nil {
		return "", err
	}
	if err := t.ensureSplitsLayout(ctx, from.ID); err != nil {
		return "", err
	}
	args := []string{"launch", "--location=hsplit"}
	if opts.Direction.horizontal() {
		args[1] = "--location=vsplit"
	}
	if opts.sized() {
		args = append(args, "--bias="+opts.percent())
	}
	if len(opts.Command) > 0 {
		args = append(append(args, "--"), opts.Command...)
	}
	out, err := t.kitty(ctx, "", args...)
	if err != nil {
		return "", err
	}
	created := strings.TrimSpace(out)
	if opts.Direction.before() {
		if _, err := t.kitty(ctx, "", "action", "move_window", string(opts.Direction)); err != nil {
			return created, fmt.Errorf("move kitty split %s: %w", opts.Direction, err)
		}
	}
	return created, nil
}

func (t *kittyTerminal) SendText(ctx context.Context, paneID, text string) error {
	if text == "" {
		return nil
	}
	target := []string{"send-text", "--match", "id:" + paneID, "--stdin"}
	_, err := t.kitty(ctx, text, append(target, "--bracketed-paste", "auto")...)
	if err != nil && strings.Contains(err.Error(), "bracketed-paste") {
		// Older kitty releases do not know the flag.
		_, err = t.kitty(ctx, text, target...)
	}
	return err
}

func (t *kittyTerminal) Focus(ctx context.Context, paneID string) error {
	_, err := t.kitty(ctx, "", "focus-window", "--match", "id:"+paneID)
	return err
}
