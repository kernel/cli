package termctl

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"math"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"time"
)

// RexZoomReserveCols is how many columns at the right edge of the top row to
// leave clear while the pane is zoomed, so Rex's zoom buttons do not cover content.
const RexZoomReserveCols = 6

// rexLayoutUnits scales Rex's fractional layout rectangles to integers.
const rexLayoutUnits = 10000

// RexBinary returns the rex executable: REX_BIN_DIR/rex when REX_BIN_DIR is
// set, otherwise rex resolved through PATH.
func RexBinary(getenv func(string) string) string {
	if dir := getenv("REX_BIN_DIR"); dir != "" {
		return filepath.Join(dir, "rex")
	}
	return "rex"
}

type rexTerminal struct {
	getenv func(string) string
	run    CommandRunner
}

type rexLayout struct {
	Rect    []float64 `json:"rect"`
	BlockID string    `json:"block_id"`
	Split   *struct {
		Before *rexLayout `json:"before"`
		After  *rexLayout `json:"after"`
	} `json:"split"`
}

func (l *rexLayout) rects(into []PaneRect) []PaneRect {
	if l == nil {
		return into
	}
	if l.BlockID != "" && len(l.Rect) == 4 {
		x := int(math.Round(l.Rect[0] * rexLayoutUnits))
		y := int(math.Round(l.Rect[1] * rexLayoutUnits))
		w := int(math.Round(l.Rect[2] * rexLayoutUnits))
		h := int(math.Round(l.Rect[3] * rexLayoutUnits))
		into = append(into, PaneRect{ID: l.BlockID, Left: x, Top: y, Right: x + w - 1, Bottom: y + h - 1})
	}
	if l.Split != nil {
		into = l.Split.Before.rects(into)
		into = l.Split.After.rects(into)
	}
	return into
}

func (t *rexTerminal) Name() string { return "rex" }

func (t *rexTerminal) rex(ctx context.Context, stdin string, args ...string) (string, error) {
	return t.run.Run(ctx, RexBinary(t.getenv), args, stdin)
}

func (t *rexTerminal) blocks(ctx context.Context) ([]Pane, error) {
	out, err := t.rex(ctx, "", "block", "ls", "--json")
	if err != nil {
		return nil, err
	}
	var listing struct {
		Blocks []struct {
			BlockID  string `json:"block_id"`
			WindowID string `json:"window_id"`
		} `json:"blocks"`
	}
	if err := json.Unmarshal([]byte(out), &listing); err != nil {
		return nil, fmt.Errorf("parse rex block ls: %w", err)
	}
	panes := make([]Pane, 0, len(listing.Blocks))
	for _, block := range listing.Blocks {
		panes = append(panes, Pane{ID: block.BlockID, Tab: block.WindowID})
	}
	return panes, nil
}

func (t *rexTerminal) CurrentPane(ctx context.Context) (*Pane, error) {
	block := t.getenv("REX_BLOCK")
	if block == "" {
		return nil, fmt.Errorf("%w: REX_BLOCK is not set", ErrPaneNotFound)
	}
	panes, err := t.blocks(ctx)
	if err != nil {
		return nil, err
	}
	return paneByID(panes, block)
}

func (t *rexTerminal) childPID(ctx context.Context, block string) int {
	out, err := t.rex(ctx, "", "block", "call", "process", "--block", block)
	if err != nil {
		return 0
	}
	var info struct {
		Child *struct {
			PID int `json:"pid"`
		} `json:"child"`
	}
	if json.Unmarshal([]byte(out), &info) != nil || info.Child == nil {
		return 0
	}
	return info.Child.PID
}

func (t *rexTerminal) windowRects(ctx context.Context, windowID string) ([]PaneRect, error) {
	out, err := t.rex(ctx, "", "window", "inspect", windowID, "--json")
	if err != nil {
		return nil, err
	}
	var window struct {
		Layers []struct {
			Kind   string     `json:"kind"`
			Layout *rexLayout `json:"layout"`
		} `json:"layers"`
	}
	if err := json.Unmarshal([]byte(out), &window); err != nil {
		return nil, fmt.Errorf("parse rex window inspect: %w", err)
	}
	var rects []PaneRect
	for _, layer := range window.Layers {
		if layer.Kind == "tiled" {
			rects = layer.Layout.rects(rects)
		}
	}
	return rects, nil
}

func (t *rexTerminal) AdjacentPanes(ctx context.Context, from Pane) ([]Pane, error) {
	rects, err := t.windowRects(ctx, from.Tab)
	if err != nil {
		return nil, err
	}
	ids := adjacentIDs(rects, from.ID)
	if len(ids) == 0 {
		return nil, nil
	}
	panes := make([]Pane, len(ids))
	pids := make([]int, len(ids))
	var known []int
	for i, id := range ids {
		panes[i] = Pane{ID: id, Tab: from.Tab}
		if pids[i] = t.childPID(ctx, id); pids[i] > 0 {
			known = append(known, pids[i])
		}
	}
	ttys := ttysByPID(ctx, t.run, known)
	for i := range panes {
		panes[i].TTY = ttys[pids[i]]
	}
	fillCommands(ctx, t.run, panes)
	return panes, nil
}

var rexSplitSides = map[SplitDirection]string{
	SplitRight: "right",
	SplitLeft:  "left",
	SplitDown:  "below",
	SplitUp:    "above",
}

type rexResizePane struct {
	SessionID     string  `json:"session_id"`
	Direction     string  `json:"direction"`
	BeforeBlockID string  `json:"before_block_id"`
	AfterBlockID  string  `json:"after_block_id"`
	Ratio         float64 `json:"ratio"`
}

func (t *rexTerminal) Split(ctx context.Context, from Pane, opts SplitOptions) (string, error) {
	if err := requireDirection(opts.Direction); err != nil {
		return "", err
	}
	session := t.getenv("REX_SESSION")
	if opts.sized() && session == "" {
		return "", fmt.Errorf("%w: resizing a Rex split requires REX_SESSION", ErrUnsupported)
	}
	args := []string{"split", "--block", from.ID, "--split", rexSplitSides[opts.Direction]}
	if opts.Label != "" {
		args = append(args, "--label", opts.Label)
	}
	if len(opts.Command) > 0 {
		args = append(append(args, "--"), opts.Command...)
	}
	out, err := t.rex(ctx, "", args...)
	if err != nil {
		return "", err
	}
	created := strings.TrimSpace(out)
	if !opts.sized() || created == "" {
		return created, nil
	}

	// session.resize_pane takes the share of the first pane in the pair.
	resize := rexResizePane{
		SessionID:     session,
		Direction:     "vertical",
		BeforeBlockID: from.ID,
		AfterBlockID:  created,
		Ratio:         1 - opts.Ratio,
	}
	if opts.Direction.horizontal() {
		resize.Direction = "horizontal"
	}
	if opts.Direction.before() {
		resize.BeforeBlockID, resize.AfterBlockID = created, from.ID
		resize.Ratio = opts.Ratio
	}
	resize.Ratio = math.Round(resize.Ratio*rexLayoutUnits) / rexLayoutUnits
	payload, err := json.Marshal(resize)
	if err != nil {
		return created, err
	}
	if _, err := t.rex(ctx, "", "api", "call", "session.resize_pane", string(payload)); err != nil {
		return created, fmt.Errorf("resize rex split: %w", err)
	}
	return created, nil
}

func (t *rexTerminal) SendText(ctx context.Context, paneID, text string) error {
	if text == "" {
		return nil
	}
	_, err := t.rex(ctx, BracketedPaste(text), "send", "--block", paneID)
	return err
}

func parseRexSessionZoomed(data []byte, blockID string) (zoomed, ok bool) {
	var session struct {
		Windows []struct {
			ZoomedBlockID string `json:"zoomed_block_id"`
		} `json:"windows"`
	}
	if err := json.Unmarshal(data, &session); err != nil {
		return false, false
	}
	if blockID == "" {
		return false, true
	}
	for _, window := range session.Windows {
		if window.ZoomedBlockID == blockID {
			return true, true
		}
	}
	return false, true
}

// ParseRexSessionZoomed reports whether the output of
// `rex session inspect --json` shows blockID as a window's zoomed block.
func ParseRexSessionZoomed(jsonBytes []byte, blockID string) bool {
	zoomed, _ := parseRexSessionZoomed(jsonBytes, blockID)
	return zoomed
}

func isRexViewChangedEvent(line []byte) bool {
	var event struct {
		Payload struct {
			Event struct {
				Type string `json:"type"`
			} `json:"event"`
		} `json:"payload"`
	}
	return json.Unmarshal(line, &event) == nil && event.Payload.Event.Type == "session_view_changed"
}

const (
	rexZoomReconnectMin = time.Second
	rexZoomReconnectMax = 30 * time.Second
)

type rexZoomWatcher struct {
	block string
	// inspect returns the output of `rex session inspect --json`.
	inspect func(ctx context.Context) ([]byte, error)
	// follow streams `rex events --json` line by line until the stream ends,
	// invoking onSubscribed immediately once the stream process has started.
	follow                 func(ctx context.Context, onSubscribed func(), onLine func([]byte)) error
	minBackoff, maxBackoff time.Duration
}

func (w rexZoomWatcher) start(parent context.Context) (<-chan bool, func(), func()) {
	ctx, cancel := context.WithCancel(parent)
	out := make(chan bool, 1)
	check := make(chan struct{}, 1)
	requestCheck := func() {
		select {
		case check <- struct{}{}:
		default:
		}
	}

	var wg sync.WaitGroup
	wg.Add(2)
	go func() {
		defer wg.Done()
		zoomed := false
		// Periodic reconciliation catches any zoom transition that happened in the
		// brief window between spawning `rex events` and its server subscription.
		reconcile := time.NewTicker(2 * time.Second)
		defer reconcile.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-check:
			case <-reconcile.C:
			}
			data, err := w.inspect(ctx)
			if err != nil {
				continue
			}
			now, ok := parseRexSessionZoomed(data, w.block)
			if !ok || now == zoomed {
				continue
			}
			zoomed = now
			select {
			case <-out:
			default:
			}
			out <- now
		}
	}()
	go func() {
		defer wg.Done()
		delay := w.minBackoff
		for ctx.Err() == nil {
			sawEvent := false
			err := w.follow(ctx, requestCheck, func(line []byte) {
				sawEvent = true
				if isRexViewChangedEvent(line) {
					requestCheck()
				}
			})
			if errors.Is(err, exec.ErrNotFound) || errors.Is(err, fs.ErrNotExist) {
				return
			}
			if sawEvent {
				delay = w.minBackoff
			}
			select {
			case <-ctx.Done():
				return
			case <-time.After(delay):
			}
			delay = min(delay*2, w.maxBackoff)
		}
	}()

	done := make(chan struct{})
	go func() {
		wg.Wait()
		close(out)
		close(done)
	}()
	return out, requestCheck, func() {
		cancel()
		<-done
	}
}

// WatchRexZoom reports whether this pane is the zoomed block of its Rex
// session. It re-inspects immediately after subscribing to `rex events` so a
// zoom between inspect and subscribe is never missed, and returns a recheck
// callback for callers to trigger on resize. Outside Rex, events is closed.
func WatchRexZoom(ctx context.Context, getenv func(string) string) (events <-chan bool, recheck func(), stop func()) {
	session, block := getenv("REX_SESSION"), getenv("REX_BLOCK")
	if session == "" || block == "" {
		closed := make(chan bool)
		close(closed)
		return closed, func() {}, func() {}
	}
	bin := RexBinary(getenv)
	watcher := rexZoomWatcher{
		block:      block,
		minBackoff: rexZoomReconnectMin,
		maxBackoff: rexZoomReconnectMax,
		inspect: func(ctx context.Context) ([]byte, error) {
			ctx, cancel := context.WithTimeout(ctx, DefaultCommandTimeout)
			defer cancel()
			return exec.CommandContext(ctx, bin, "session", "inspect", session, "--json").Output()
		},
		follow: func(ctx context.Context, onSubscribed func(), onLine func([]byte)) error {
			cmd := exec.CommandContext(ctx, bin, "events", "-s", session, "--json")
			cmd.WaitDelay = time.Second
			stdout, err := cmd.StdoutPipe()
			if err != nil {
				return err
			}
			if err := cmd.Start(); err != nil {
				return err
			}
			onSubscribed()
			lines := bufio.NewScanner(stdout)
			lines.Buffer(make([]byte, 0, 64*1024), 4*1024*1024)
			for lines.Scan() {
				onLine(lines.Bytes())
			}
			if lines.Err() != nil {
				_ = cmd.Process.Kill()
			}
			return cmd.Wait()
		},
	}
	return watcher.start(ctx)
}
