package termctl

import (
	"context"
	"fmt"
	"strconv"
	"strings"
)

// Ghostty exposes panes only through its AppleScript dictionary, which
// shipped in 1.3.0 and exists on macOS alone. Each script below is passed to
// osascript on stdin with its arguments after "-".

const ghosttyListScript = `on run argv
	set sep to character id 9
	set out to ""
	tell application "Ghostty"
		repeat with w in windows
			set windowID to id of w
			repeat with t in tabs of w
				set tabID to id of t
				repeat with term in terminals of t
					set ttyName to ""
					try
						set ttyName to (tty of term) as text
					end try
					set out to out & windowID & sep & tabID & sep & (id of term) & sep & ttyName & linefeed
				end repeat
			end repeat
		end repeat
	end tell
	return out
end run
`

const ghosttyFocusedScript = `on run argv
	set sep to character id 9
	tell application "Ghostty"
		set w to front window
		set t to selected tab of w
		return (id of w) & sep & (id of t) & sep & (id of focused terminal of t)
	end tell
end run
`

const ghosttySplitScript = `on run argv
	set paneID to item 1 of argv
	set side to item 2 of argv
	set commandLine to item 3 of argv
	tell application "Ghostty"
		set source to terminal id paneID
		set cfg to {wait after command:false}
		if commandLine is not "" then set cfg to {command:commandLine, wait after command:false}
		if side is "right" then
			set created to split source direction right with configuration cfg
		else if side is "left" then
			set created to split source direction left with configuration cfg
		else if side is "up" then
			set created to split source direction up with configuration cfg
		else
			set created to split source direction down with configuration cfg
		end if
		return id of created
	end tell
end run
`

const ghosttySendScript = `on run argv
	tell application "Ghostty" to input text (item 2 of argv) to terminal id (item 1 of argv)
end run
`

const ghosttyFocusScript = `on run argv
	tell application "Ghostty" to focus terminal id (item 1 of argv)
end run
`

// Ghostty does not report where splits sit, so the neighbour is found by
// moving focus with goto_split, reading where it landed, and moving it back.
const ghosttyNeighborScript = `on run argv
	set windowID to item 1 of argv
	set tabID to item 2 of argv
	set paneID to item 3 of argv
	set side to item 4 of argv
	set found to ""
	tell application "Ghostty"
		set theTab to tab id tabID of window id windowID
		set startID to id of focused terminal of theTab
		if startID is not paneID then
			focus terminal id paneID
			repeat 50 times
				if (id of focused terminal of theTab) is paneID then exit repeat
				delay 0.02
			end repeat
		end if
		if (perform action ("goto_split:" & side) on terminal id paneID) then
			repeat 50 times
				set nowID to id of focused terminal of theTab
				if nowID is not paneID then
					set found to nowID
					exit repeat
				end if
				delay 0.02
			end repeat
		end if
		if (id of focused terminal of theTab) is not startID then focus terminal id startID
	end tell
	return found
end run
`

type ghosttyTerminal struct {
	getenv func(string) string
	run    CommandRunner
	goos   string
	pid    int
}

func (t *ghosttyTerminal) Name() string { return "ghostty" }

// ghosttyScriptable reports whether a Ghostty version has the AppleScript
// dictionary. Versions that cannot be read are assumed recent.
func ghosttyScriptable(version string) bool {
	var parts [3]int
	for i, field := range strings.SplitN(version, ".", 3) {
		digits := field
		if end := strings.IndexFunc(field, func(r rune) bool { return r < '0' || r > '9' }); end >= 0 {
			digits = field[:end]
		}
		n, err := strconv.Atoi(digits)
		if err != nil {
			return true
		}
		parts[i] = n
	}
	return parts[0] > 1 || (parts[0] == 1 && parts[1] >= 3)
}

func (t *ghosttyTerminal) supported() error {
	if t.goos != "darwin" {
		return fmt.Errorf("%w: Ghostty panes can only be controlled on macOS", ErrUnsupported)
	}
	version := t.getenv("TERM_PROGRAM_VERSION")
	if strings.EqualFold(t.getenv("TERM_PROGRAM"), "ghostty") && version != "" && !ghosttyScriptable(version) {
		return fmt.Errorf("%w: Ghostty %s has no scripting support, upgrade to 1.3.0 or newer", ErrUnsupported, version)
	}
	return nil
}

func (t *ghosttyTerminal) script(ctx context.Context, script string, args ...string) (string, error) {
	if err := t.supported(); err != nil {
		return "", err
	}
	out, err := t.run.Run(ctx, "osascript", append([]string{"-"}, args...), script)
	if err != nil {
		return "", fmt.Errorf("controlling Ghostty failed (it may lack macOS Automation permission): %w", err)
	}
	return strings.TrimRight(out, "\r\n"), nil
}

func (t *ghosttyTerminal) panes(ctx context.Context) ([]Pane, error) {
	out, err := t.script(ctx, ghosttyListScript)
	if err != nil {
		return nil, err
	}
	var panes []Pane
	for _, line := range strings.Split(out, "\n") {
		fields := strings.Split(line, "\t")
		if len(fields) < 4 || fields[2] == "" {
			continue
		}
		panes = append(panes, Pane{ID: fields[2], Tab: fields[0] + ":" + fields[1], TTY: fields[3]})
	}
	return panes, nil
}

func (t *ghosttyTerminal) ListPanes(ctx context.Context) ([]Pane, error) {
	panes, err := t.panes(ctx)
	if err != nil {
		return nil, err
	}
	fillCommands(ctx, t.run, panes)
	return panes, nil
}

// callerTTY walks up from this process until it finds one attached to a TTY.
func (t *ghosttyTerminal) callerTTY(ctx context.Context) string {
	pid := t.pid
	for hops := 0; hops < 30 && pid > 1; hops++ {
		out, err := t.run.Run(ctx, "ps", []string{"-o", "ppid=,tty=", "-p", strconv.Itoa(pid)}, "")
		if err != nil {
			return ""
		}
		fields := strings.Fields(out)
		if len(fields) < 2 {
			return ""
		}
		if tty := ttyDevice(fields[1]); tty != "" {
			return tty
		}
		if pid, err = strconv.Atoi(fields[0]); err != nil {
			return ""
		}
	}
	return ""
}

// CurrentPane matches this process's TTY against Ghostty's terminals. When
// Ghostty does not report TTYs it falls back to the focused terminal of the
// front window, which is the calling pane whenever the user just ran the command.
func (t *ghosttyTerminal) CurrentPane(ctx context.Context) (*Pane, error) {
	panes, err := t.panes(ctx)
	if err != nil {
		return nil, err
	}
	if tty := t.callerTTY(ctx); tty != "" {
		for i := range panes {
			if panes[i].TTY == tty {
				return &panes[i], nil
			}
		}
	}
	out, err := t.script(ctx, ghosttyFocusedScript)
	if err != nil {
		return nil, err
	}
	fields := strings.Split(out, "\t")
	if len(fields) != 3 || fields[2] == "" {
		return nil, fmt.Errorf("%w: Ghostty reported no focused terminal", ErrPaneNotFound)
	}
	return paneByID(panes, fields[2])
}

func (t *ghosttyTerminal) FindNeighbor(ctx context.Context, from Pane, dir SplitDirection) (*Pane, error) {
	if err := requireDirection(dir); err != nil {
		return nil, err
	}
	window, tab, ok := strings.Cut(from.Tab, ":")
	if !ok {
		return nil, fmt.Errorf("invalid Ghostty tab %q", from.Tab)
	}
	found, err := t.script(ctx, ghosttyNeighborScript, window, tab, from.ID, string(dir))
	if err != nil || found == "" {
		return nil, err
	}
	return &Pane{ID: found, Tab: from.Tab}, nil
}

// Split ignores opts.Ratio: Ghostty's split command always divides evenly.
func (t *ghosttyTerminal) Split(ctx context.Context, from Pane, opts SplitOptions) (string, error) {
	if err := requireDirection(opts.Direction); err != nil {
		return "", err
	}
	return t.script(ctx, ghosttySplitScript, from.ID, string(opts.Direction), quoteCommand(opts.Command))
}

func (t *ghosttyTerminal) SendText(ctx context.Context, paneID, text string) error {
	if text == "" {
		return nil
	}
	_, err := t.script(ctx, ghosttySendScript, paneID, text)
	return err
}

func (t *ghosttyTerminal) Focus(ctx context.Context, paneID string) error {
	_, err := t.script(ctx, ghosttyFocusScript, paneID)
	return err
}
