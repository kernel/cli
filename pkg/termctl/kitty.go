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
	getenv        func(string) string
	run           CommandRunner
	bin           string
	requireSocket bool
}

func kittyHasSocket(getenv func(string) string) bool {
	to := strings.TrimSpace(getenv("KITTY_LISTEN_ON"))
	return to != "" && !strings.HasPrefix(to, "fd:")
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
			// Resolve kitty group IDs before window IDs so a group ID colliding
			// with another window's ID never maps to the wrong pane.
			id, ok := groups[*node.Leaf]
			if !ok && tab.has(*node.Leaf) {
				id, ok = *node.Leaf, true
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
	if t.requireSocket && !kittyHasSocket(t.getenv) {
		return "", fmt.Errorf("%w: kitty remote control requires KITTY_LISTEN_ON inside a live viewer", ErrUnsupported)
	}
	full := []string{"@"}
	if to := strings.TrimSpace(t.getenv("KITTY_LISTEN_ON")); to != "" && !strings.HasPrefix(to, "fd:") {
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
	windows, err := t.osWindows(ctx)
	if err != nil {
		return nil, err
	}
	for _, osWindow := range windows {
		for _, tab := range osWindow.Tabs {
			for _, w := range tab.Windows {
				if strconv.Itoa(w.ID) == id {
					return &Pane{ID: id, Tab: fmt.Sprintf("%d:%d", osWindow.ID, tab.ID)}, nil
				}
			}
		}
	}
	return nil, fmt.Errorf("%w: %s is not in the pane list", ErrPaneNotFound, id)
}

func (t *kittyTerminal) AdjacentPanes(ctx context.Context, from Pane) ([]Pane, error) {
	self, err := strconv.Atoi(from.ID)
	if err != nil {
		return nil, fmt.Errorf("invalid kitty window id %q", from.ID)
	}
	windows, err := t.osWindows(ctx)
	if err != nil {
		return nil, err
	}
	for _, osWindow := range windows {
		for _, tab := range osWindow.Tabs {
			if !tab.has(self) {
				continue
			}
			ids := adjacentIDs(tab.rects(), from.ID)
			if len(ids) == 0 {
				return nil, nil
			}
			byID := make(map[string]kittyWindow, len(tab.Windows))
			for _, w := range tab.Windows {
				byID[strconv.Itoa(w.ID)] = w
			}
			tabKey := fmt.Sprintf("%d:%d", osWindow.ID, tab.ID)
			out := make([]Pane, 0, len(ids))
			for _, id := range ids {
				w, ok := byID[id]
				if !ok {
					continue
				}
				var commands []string
				for _, proc := range w.ForegroundProcesses {
					commands = append(commands, strings.Join(proc.Cmdline, " "))
				}
				out = append(out, Pane{
					ID:      id,
					Tab:     tabKey,
					Command: strings.Join(commands, "\n"),
				})
			}
			return out, nil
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
		return fmt.Errorf("%w: kitty splits layout is not enabled in this tab", ErrUnsupported)
	}
	args := []string{"goto-layout"}
	if self > 0 {
		// window_id: matches the tab containing window self (id: matches tab IDs first).
		args = append(args, "--match", "window_id:"+strconv.Itoa(self))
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
	if from.ID != "" {
		// Target the source pane's tab explicitly; kitty ignores --next-to outside the matched tab.
		args = append(args, "--match=window_id:"+from.ID, "--next-to=id:"+from.ID)
	}
	if opts.sized() {
		bias := opts.Ratio
		if opts.Direction.before() {
			// Moving the new split before its sibling swaps their bias slot in kitty.
			bias = 1 - bias
		}
		args = append(args, "--bias="+strconv.Itoa(max(1, min(99, int(bias*100+0.5)))))
	}
	if len(opts.Command) > 0 {
		args = append(append(args, "--"), opts.Command...)
	}
	out, err := t.kitty(ctx, "", args...)
	if err != nil {
		return "", err
	}
	created := strings.TrimSpace(out)
	if opts.Direction.before() && created != "" {
		if _, err := t.kitty(ctx, "", "action", "--match", "id:"+created, "move_window", string(opts.Direction)); err != nil {
			return created, fmt.Errorf("move kitty split %s: %w", opts.Direction, err)
		}
	}
	return created, nil
}

func (t *kittyTerminal) SendText(ctx context.Context, paneID, text string) error {
	if text == "" {
		return nil
	}
	_, err := t.kitty(ctx, text, "send-text", "--match", "id:"+paneID, "--stdin", "--bracketed-paste", "auto")
	return err
}
