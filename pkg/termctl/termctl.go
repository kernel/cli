// Package termctl drives the terminal multiplexer the CLI is running inside:
// it lists panes, finds neighbours, opens splits, and sends text, using each
// terminal's own command-line interface.
package termctl

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"regexp"
	"runtime"
	"sort"
	"strconv"
	"strings"
	"time"
)

// SplitDirection is the side of a pane on which a split opens or a neighbour sits.
type SplitDirection string

const (
	SplitRight SplitDirection = "right"
	SplitLeft  SplitDirection = "left"
	SplitDown  SplitDirection = "down"
	SplitUp    SplitDirection = "up"
)

// ParseSplitDirection accepts right, left, down, up, below, and above.
func ParseSplitDirection(s string) (SplitDirection, error) {
	switch strings.ToLower(strings.TrimSpace(s)) {
	case "right":
		return SplitRight, nil
	case "left":
		return SplitLeft, nil
	case "down", "below":
		return SplitDown, nil
	case "up", "above":
		return SplitUp, nil
	default:
		return "", fmt.Errorf("invalid split direction %q (must be 'right', 'left', 'down', or 'up')", s)
	}
}

func (d SplitDirection) valid() bool {
	switch d {
	case SplitRight, SplitLeft, SplitDown, SplitUp:
		return true
	}
	return false
}

// before reports whether a split in this direction puts the new pane ahead
// of the pane being split.
func (d SplitDirection) before() bool {
	return d == SplitLeft || d == SplitUp
}

func (d SplitDirection) horizontal() bool {
	return d == SplitLeft || d == SplitRight
}

// Pane identifies one pane. Tab groups panes that share a layout. TTY and
// Command are filled by ListPanes when the terminal exposes them; Command
// holds the command line of every process on the pane's TTY, one per line.
type Pane struct {
	ID      string
	Tab     string
	TTY     string
	Command string
}

// PaneRect is a pane's position in its tab, with inclusive edges.
type PaneRect struct {
	ID                       string
	Left, Top, Right, Bottom int
}

// adjacentGap is how far apart two pane edges may be and still count as
// touching. It covers the divider tmux draws between panes.
const adjacentGap = 2

// SplitOptions describes a new split. Ratio is the share of the split pane
// given to the new one; zero leaves the terminal's even split. An empty
// Command opens the terminal's default shell.
type SplitOptions struct {
	Direction SplitDirection
	Ratio     float64
	Command   []string
	// Label names the new pane where the terminal supports it (Rex block labels).
	Label string
}

func (o SplitOptions) sized() bool {
	return o.Ratio > 0 && o.Ratio < 1
}

func (o SplitOptions) percent() string {
	return strconv.Itoa(max(1, min(99, int(o.Ratio*100+0.5))))
}

// ErrUnsupported is returned when a terminal cannot perform an operation.
var ErrUnsupported = errors.New("not supported by this terminal")

// ErrPaneNotFound is returned by CurrentPane when the calling pane cannot be identified.
var ErrPaneNotFound = errors.New("could not identify the current terminal pane")

// CommandRunner runs an external command and returns its standard output.
type CommandRunner interface {
	Run(ctx context.Context, name string, args []string, stdin string) (string, error)
}

// DefaultCommandTimeout bounds a command run by ExecRunner when Timeout is zero.
const DefaultCommandTimeout = 8 * time.Second

// ExecRunner runs commands with os/exec.
type ExecRunner struct {
	Timeout time.Duration
}

func (r ExecRunner) Run(ctx context.Context, name string, args []string, stdin string) (string, error) {
	timeout := r.Timeout
	if timeout <= 0 {
		timeout = DefaultCommandTimeout
	}
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	cmd := exec.CommandContext(ctx, name, args...)
	cmd.WaitDelay = time.Second
	if stdin != "" {
		cmd.Stdin = strings.NewReader(stdin)
	}
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		if ctxErr := ctx.Err(); ctxErr != nil {
			err = ctxErr
		}
		if detail := strings.TrimSpace(stderr.String()); detail != "" {
			return stdout.String(), fmt.Errorf("%s: %w: %s", name, err, detail)
		}
		return stdout.String(), fmt.Errorf("%s: %w", name, err)
	}
	return stdout.String(), nil
}

// Terminal controls the panes of one terminal multiplexer.
type Terminal interface {
	Name() string
	// CurrentPane returns the pane this process runs in, or an error
	// wrapping ErrPaneNotFound.
	CurrentPane(ctx context.Context) (*Pane, error)
	// AdjacentPanes returns every pane touching from inside the same tab,
	// ordered by shared edge overlap, with foreground process commands populated.
	AdjacentPanes(ctx context.Context, from Pane) ([]Pane, error)
	// Split opens a pane beside from and returns the new pane's ID when the
	// terminal reports one. A non-empty ID alongside an error means the pane
	// opened but post-launch sizing/positioning failed.
	Split(ctx context.Context, from Pane, opts SplitOptions) (string, error)
	// SendText pastes text into a pane without pressing Enter.
	SendText(ctx context.Context, paneID, text string) error
}

const (
	pasteStart = "\x1b[200~"
	pasteEnd   = "\x1b[201~"
)

// BracketedPaste wraps text in bracketed-paste markers so the receiving
// program treats it as one paste. An end marker inside text is removed so
// the paste cannot be closed early.
func BracketedPaste(text string) string {
	return pasteStart + strings.ReplaceAll(text, pasteEnd, "") + pasteEnd
}

// Detect returns the controller for the terminal described by the
// environment, or nil when none is recognised. A nil runner uses ExecRunner.
func Detect(getenv func(string) string, runner CommandRunner) Terminal {
	return detectTerminal(getenv, runner, false)
}

// DetectInViewer returns a terminal controller safe to call while a raw-mode
// viewer owns stdin/stdout (for example, kitty requires a remote-control socket
// rather than sending DCS queries over the controlling TTY).
func DetectInViewer(getenv func(string) string, runner CommandRunner) Terminal {
	return detectTerminal(getenv, runner, true)
}

func detectTerminal(getenv func(string) string, runner CommandRunner, inViewer bool) Terminal {
	if runner == nil {
		runner = ExecRunner{}
	}
	program := strings.ToLower(strings.TrimSpace(getenv("TERM_PROGRAM")))
	switch {
	case getenv("REX_BLOCK") != "" || program == "rex":
		return &rexTerminal{getenv: getenv, run: runner}
	case getenv("TMUX") != "":
		return &tmuxTerminal{getenv: getenv, run: runner}
	case getenv("KITTY_LISTEN_ON") != "" || getenv("KITTY_WINDOW_ID") != "":
		if inViewer && !kittyHasSocket(getenv) {
			return nil
		}
		return &kittyTerminal{getenv: getenv, run: runner, bin: kittyBinary(exec.LookPath), requireSocket: inViewer}
	case getenv("WEZTERM_PANE") != "" || program == "wezterm":
		return &weztermTerminal{getenv: getenv, run: runner}
	case program == "ghostty" || getenv("GHOSTTY_RESOURCES_DIR") != "":
		return &ghosttyTerminal{getenv: getenv, run: runner, goos: runtime.GOOS, pid: os.Getpid()}
	}
	return nil
}

// adjacentIDs returns the deduplicated IDs of ALL panes touching selfID on any
// side in rects, ordered by side preference (left, right, up, down) and largest
// shared-edge overlap within each side so no second neighbor along an edge is hidden.
func adjacentIDs(rects []PaneRect, selfID string) []string {
	var self *PaneRect
	for i := range rects {
		if rects[i].ID == selfID {
			self = &rects[i]
			break
		}
	}
	if self == nil {
		return nil
	}
	var out []string
	seen := map[string]bool{selfID: true}
	for _, dir := range []SplitDirection{SplitLeft, SplitRight, SplitUp, SplitDown} {
		type candidate struct {
			id      string
			overlap int
		}
		var matches []candidate
		for _, c := range rects {
			if seen[c.ID] {
				continue
			}
			var touches bool
			var ov int
			switch dir {
			case SplitRight:
				touches = c.Left > self.Right && c.Left <= self.Right+adjacentGap
				ov = min(c.Bottom, self.Bottom) - max(c.Top, self.Top)
			case SplitLeft:
				touches = c.Right < self.Left && c.Right >= self.Left-adjacentGap
				ov = min(c.Bottom, self.Bottom) - max(c.Top, self.Top)
			case SplitDown:
				touches = c.Top > self.Bottom && c.Top <= self.Bottom+adjacentGap
				ov = min(c.Right, self.Right) - max(c.Left, self.Left)
			case SplitUp:
				touches = c.Bottom < self.Top && c.Bottom >= self.Top-adjacentGap
				ov = min(c.Right, self.Right) - max(c.Left, self.Left)
			}
			if touches && ov >= 0 {
				matches = append(matches, candidate{id: c.ID, overlap: ov})
			}
		}
		sort.SliceStable(matches, func(i, j int) bool {
			return matches[i].overlap > matches[j].overlap
		})
		for _, m := range matches {
			if !seen[m.id] {
				seen[m.id] = true
				out = append(out, m.id)
			}
		}
	}
	return out
}

func requireDirection(dir SplitDirection) error {
	if !dir.valid() {
		return fmt.Errorf("invalid split direction %q", string(dir))
	}
	return nil
}

func paneByID(panes []Pane, id string) (*Pane, error) {
	if id == "" {
		return nil, ErrPaneNotFound
	}
	for i := range panes {
		if panes[i].ID == id {
			return &panes[i], nil
		}
	}
	return nil, fmt.Errorf("%w: %s is not in the pane list", ErrPaneNotFound, id)
}

var shellSafeWord = regexp.MustCompile(`^[\w\-./:=+@%,]+$`)

// quoteCommand joins argv into one POSIX shell command line.
func quoteCommand(argv []string) string {
	quoted := make([]string, len(argv))
	for i, arg := range argv {
		if shellSafeWord.MatchString(arg) {
			quoted[i] = arg
			continue
		}
		quoted[i] = "'" + strings.ReplaceAll(arg, "'", `'\''`) + "'"
	}
	return strings.Join(quoted, " ")
}

func ttyDevice(name string) string {
	if name == "" || strings.HasPrefix(name, "?") || name == "-" {
		return ""
	}
	if strings.HasPrefix(name, "/dev/") {
		return name
	}
	return "/dev/" + name
}

// ttysByPID asks ps which TTY each process is attached to.
func ttysByPID(ctx context.Context, run CommandRunner, pids []int) map[int]string {
	found := map[int]string{}
	if len(pids) == 0 {
		return found
	}
	list := make([]string, len(pids))
	for i, pid := range pids {
		list[i] = strconv.Itoa(pid)
	}
	out, err := run.Run(ctx, "ps", []string{"-o", "pid=,tty=", "-p", strings.Join(list, ",")}, "")
	if err != nil {
		return found
	}
	for _, line := range strings.Split(out, "\n") {
		fields := strings.Fields(line)
		if len(fields) < 2 {
			continue
		}
		pid, err := strconv.Atoi(fields[0])
		if err != nil {
			continue
		}
		if tty := ttyDevice(fields[1]); tty != "" {
			found[pid] = tty
		}
	}
	return found
}

// fillCommands sets Command on every pane that has a TTY but no command yet,
// from one ps listing, keeping only foreground processes (pgrp == tpgid or '+'
// in stat) so suspended/background jobs are not mistaken for an active agent.
func fillCommands(ctx context.Context, run CommandRunner, panes []Pane) {
	missing := false
	for _, pane := range panes {
		if pane.TTY != "" && pane.Command == "" {
			missing = true
			break
		}
	}
	if !missing {
		return
	}
	// pgid= works on both macOS (Apple adv_cmds ps) and Linux procps.
	out, err := run.Run(ctx, "ps", []string{"-e", "-o", "tty=,stat=,pgid=,tpgid=,args="}, "")
	if err != nil {
		return
	}
	byTTY := map[string][]string{}
	for _, line := range strings.Split(out, "\n") {
		tty, args, ok := parseForegroundPSLine(line)
		if ok {
			byTTY[tty] = append(byTTY[tty], args)
		}
	}
	for i := range panes {
		if panes[i].TTY != "" && panes[i].Command == "" {
			panes[i].Command = strings.Join(byTTY[panes[i].TTY], "\n")
		}
	}
}

func parseForegroundPSLine(line string) (tty, args string, ok bool) {
	rest := strings.TrimSpace(line)
	if rest == "" {
		return "", "", false
	}
	nextField := func(s string) (field, tail string, found bool) {
		s = strings.TrimLeft(s, " \t")
		i := strings.IndexAny(s, " \t")
		if i < 0 {
			return s, "", s != ""
		}
		return s[:i], strings.TrimLeft(s[i:], " \t"), true
	}
	rawTTY, rest, ok1 := nextField(rest)
	stat, rest, ok2 := nextField(rest)
	pgrp, rest, ok3 := nextField(rest)
	tpgid, args, ok4 := nextField(rest)
	if !ok1 || !ok2 || !ok3 || !ok4 || args == "" {
		return "", "", false
	}
	// Require foreground process group and exclude stopped/zombie processes.
	if strings.ContainsAny(stat, "TZ") {
		return "", "", false
	}
	isFG := strings.Contains(stat, "+") || (pgrp != "" && pgrp == tpgid && tpgid != "-1" && tpgid != "0")
	if !isFG {
		return "", "", false
	}
	dev := ttyDevice(rawTTY)
	if dev == "" {
		return "", "", false
	}
	return dev, args, true
}
