package termctl

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

type runnerCall struct {
	Line  string
	Stdin string
}

// scriptedRunner answers commands from a table keyed by the full command
// line and records every call. Commands missing from the table fail.
type scriptedRunner struct {
	mu      sync.Mutex
	replies map[string]string
	fails   map[string]error
	calls   []runnerCall
}

func newScriptedRunner(replies map[string]string) *scriptedRunner {
	return &scriptedRunner{replies: replies, fails: map[string]error{}}
}

func (r *scriptedRunner) Run(_ context.Context, name string, args []string, stdin string) (string, error) {
	line := strings.Join(append([]string{name}, args...), " ")
	r.mu.Lock()
	defer r.mu.Unlock()
	r.calls = append(r.calls, runnerCall{Line: line, Stdin: stdin})
	if err, ok := r.fails[line]; ok {
		return "", err
	}
	if out, ok := r.replies[line]; ok {
		return out, nil
	}
	return "", fmt.Errorf("nothing scripted for: %s", line)
}

func (r *scriptedRunner) lines() []string {
	r.mu.Lock()
	defer r.mu.Unlock()
	lines := make([]string, len(r.calls))
	for i, call := range r.calls {
		lines[i] = call.Line
	}
	return lines
}

func (r *scriptedRunner) stdinOf(line string) string {
	r.mu.Lock()
	defer r.mu.Unlock()
	for _, call := range r.calls {
		if call.Line == line {
			return call.Stdin
		}
	}
	return ""
}

func envOf(values map[string]string) func(string) string {
	return func(key string) string { return values[key] }
}

func TestParseSplitDirection(t *testing.T) {
	cases := map[string]SplitDirection{
		"right": SplitRight, "left": SplitLeft, "down": SplitDown, "up": SplitUp,
		"below": SplitDown, "above": SplitUp, " RIGHT ": SplitRight, "Below": SplitDown,
	}
	for raw, want := range cases {
		got, err := ParseSplitDirection(raw)
		require.NoError(t, err, raw)
		assert.Equal(t, want, got, raw)
	}
	for _, raw := range []string{"", "sideways", "top", "bottom"} {
		_, err := ParseSplitDirection(raw)
		assert.Error(t, err, raw)
	}
}

func TestAdjacentPane(t *testing.T) {
	// Three tmux panes: two stacked on the left, one tall pane on the right,
	// each separated by a one-cell divider.
	top := PaneRect{ID: "%18", Left: 0, Top: 0, Right: 157, Bottom: 20}
	bottom := PaneRect{ID: "%19", Left: 0, Top: 22, Right: 157, Bottom: 41}
	side := PaneRect{ID: "%20", Left: 159, Top: 0, Right: 200, Bottom: 41}
	all := []PaneRect{top, bottom, side}

	assert.Equal(t, &bottom, AdjacentPane(top, all, SplitDown))
	assert.Equal(t, &side, AdjacentPane(top, all, SplitRight))
	assert.Nil(t, AdjacentPane(top, all, SplitUp))
	assert.Nil(t, AdjacentPane(top, all, SplitLeft))
	assert.Equal(t, &top, AdjacentPane(bottom, all, SplitUp))
	assert.Nil(t, AdjacentPane(top, all, SplitDirection("diagonal")))

	t.Run("prefers the pane sharing the most edge", func(t *testing.T) {
		self := PaneRect{ID: "self", Left: 100, Top: 0, Right: 199, Bottom: 99}
		small := PaneRect{ID: "small", Left: 0, Top: 0, Right: 99, Bottom: 19}
		large := PaneRect{ID: "large", Left: 0, Top: 20, Right: 99, Bottom: 99}
		assert.Equal(t, &large, AdjacentPane(self, []PaneRect{small, large, self}, SplitLeft))
	})

	t.Run("ignores panes that do not touch or do not overlap", func(t *testing.T) {
		self := PaneRect{ID: "self", Left: 0, Top: 0, Right: 49, Bottom: 49}
		far := PaneRect{ID: "far", Left: 60, Top: 0, Right: 99, Bottom: 49}
		diagonal := PaneRect{ID: "diagonal", Left: 50, Top: 51, Right: 99, Bottom: 99}
		assert.Nil(t, AdjacentPane(self, []PaneRect{self, far, diagonal}, SplitRight))
	})

	t.Run("does not alias the input slice", func(t *testing.T) {
		found := AdjacentPane(top, all, SplitDown)
		found.ID = "changed"
		assert.Equal(t, "%19", all[1].ID)
	})
}

func TestBracketedPaste(t *testing.T) {
	assert.Equal(t, "\x1b[200~hello\x1b[201~", BracketedPaste("hello"))
	assert.Equal(t, "\x1b[200~a\nb\x1b[201~", BracketedPaste("a\nb"))
	assert.Equal(t, "\x1b[200~ab\x1b[201~", BracketedPaste("a\x1b[201~b"))
	assert.Equal(t, "\x1b[200~\x1b[201~", BracketedPaste(""))
}

func TestQuoteCommand(t *testing.T) {
	assert.Equal(t, "kernel browsers attach abc --fps 10", quoteCommand([]string{"kernel", "browsers", "attach", "abc", "--fps", "10"}))
	assert.Equal(t, `'my browser' '' 'it'\''s' '$HOME'`, quoteCommand([]string{"my browser", "", "it's", "$HOME"}))
}

func TestDetect(t *testing.T) {
	cases := []struct {
		name string
		env  map[string]string
		want string
	}{
		{"rex block", map[string]string{"REX_BLOCK": "block:a"}, "rex"},
		{"rex term program", map[string]string{"TERM_PROGRAM": "rex"}, "rex"},
		{"rex wins over tmux", map[string]string{"REX_BLOCK": "block:a", "TMUX": "/tmp/tmux,1,0"}, "rex"},
		{"tmux", map[string]string{"TMUX": "/tmp/tmux,1,0", "KITTY_WINDOW_ID": "1"}, "tmux"},
		{"kitty window", map[string]string{"KITTY_WINDOW_ID": "1", "WEZTERM_PANE": "2"}, "kitty"},
		{"kitty socket", map[string]string{"KITTY_LISTEN_ON": "unix:/tmp/kitty"}, "kitty"},
		{"wezterm", map[string]string{"WEZTERM_PANE": "3", "TERM_PROGRAM": "ghostty"}, "wezterm"},
		{"wezterm term program", map[string]string{"TERM_PROGRAM": "WezTerm"}, "wezterm"},
		{"ghostty", map[string]string{"TERM_PROGRAM": "ghostty"}, "ghostty"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			term := Detect(envOf(tc.env), newScriptedRunner(nil))
			require.NotNil(t, term)
			assert.Equal(t, tc.want, term.Name())
		})
	}
	assert.Nil(t, Detect(envOf(map[string]string{"TERM_PROGRAM": "Apple_Terminal"}), nil))
	assert.NotNil(t, Detect(envOf(map[string]string{"TMUX": "x"}), nil), "nil runner falls back to ExecRunner")
}

func TestExecRunner(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("uses POSIX sh")
	}
	runner := ExecRunner{}

	out, err := runner.Run(context.Background(), "sh", []string{"-c", "cat; echo done"}, "piped ")
	require.NoError(t, err)
	assert.Equal(t, "piped done\n", out)

	_, err = runner.Run(context.Background(), "sh", []string{"-c", "echo broken >&2; exit 3"}, "")
	require.Error(t, err)
	assert.Contains(t, err.Error(), "broken")

	_, err = ExecRunner{Timeout: 50 * time.Millisecond}.Run(context.Background(), "sh", []string{"-c", "sleep 5"}, "")
	assert.ErrorIs(t, err, context.DeadlineExceeded)
}

const (
	rexSelf  = "block:01a19731-self"
	rexOther = "block:01a19736-other"
	rexTab   = "window:01a19731-tab"
)

var rexBlockList = `{"blocks":[` +
	`{"block_id":"` + rexSelf + `","label":"shell","window_id":"` + rexTab + `"},` +
	`{"block_id":"` + rexOther + `","label":"shell","window_id":"` + rexTab + `"},` +
	`{"block_id":"block:elsewhere","label":"shell","window_id":"window:other"}]}`

func rexEnv(extra map[string]string) func(string) string {
	env := map[string]string{"TERM_PROGRAM": "rex", "REX_BLOCK": rexSelf}
	for key, value := range extra {
		env[key] = value
	}
	return envOf(env)
}

func TestRexBinary(t *testing.T) {
	assert.Equal(t, "rex", RexBinary(envOf(nil)))
	assert.Equal(t, filepath.Join("/opt/rex/bin", "rex"), RexBinary(envOf(map[string]string{"REX_BIN_DIR": "/opt/rex/bin"})))
}

func TestRexUsesBinDirForEveryCommand(t *testing.T) {
	bin := filepath.Join("/opt/rex/bin", "rex")
	runner := newScriptedRunner(map[string]string{
		bin + " block ls --json":          rexBlockList,
		bin + " focus " + rexOther:        "",
		bin + " send --block " + rexOther: "",
	})
	term := Detect(rexEnv(map[string]string{"REX_BIN_DIR": "/opt/rex/bin"}), runner)

	pane, err := term.CurrentPane(context.Background())
	require.NoError(t, err)
	assert.Equal(t, &Pane{ID: rexSelf, Tab: rexTab}, pane)
	require.NoError(t, term.Focus(context.Background(), rexOther))
	require.NoError(t, term.SendText(context.Background(), rexOther, "hi"))
	for _, line := range runner.lines() {
		assert.True(t, strings.HasPrefix(line, bin+" "), line)
	}
}

func TestRexCurrentPane(t *testing.T) {
	runner := newScriptedRunner(map[string]string{"rex block ls --json": rexBlockList})

	_, err := Detect(envOf(map[string]string{"TERM_PROGRAM": "rex"}), runner).CurrentPane(context.Background())
	assert.ErrorIs(t, err, ErrPaneNotFound)

	_, err = Detect(envOf(map[string]string{"REX_BLOCK": "block:gone"}), runner).CurrentPane(context.Background())
	assert.ErrorIs(t, err, ErrPaneNotFound)

	_, err = Detect(rexEnv(nil), newScriptedRunner(map[string]string{"rex block ls --json": "not json"})).CurrentPane(context.Background())
	assert.ErrorContains(t, err, "parse rex block ls")
}

func TestRexListPanes(t *testing.T) {
	runner := newScriptedRunner(map[string]string{
		"rex block ls --json":                            rexBlockList,
		"rex block call process --block " + rexSelf:      `{"child":{"pid":4100}}`,
		"rex block call process --block " + rexOther:     `{"child":{"pid":4200}}`,
		"rex block call process --block block:elsewhere": `{}`,
		"ps -o pid=,tty= -p 4100,4200":                   " 4100 ttys004\n 4200 ttys007\n",
		"ps -e -o tty=,args=":                            "ttys004  -zsh\nttys007  -zsh\nttys007  claude --resume\n??       /usr/sbin/daemon\n",
	})
	panes, err := Detect(rexEnv(nil), runner).ListPanes(context.Background())
	require.NoError(t, err)
	assert.Equal(t, []Pane{
		{ID: rexSelf, Tab: rexTab, TTY: "/dev/ttys004", Command: "-zsh"},
		{ID: rexOther, Tab: rexTab, TTY: "/dev/ttys007", Command: "-zsh\nclaude --resume"},
		{ID: "block:elsewhere", Tab: "window:other"},
	}, panes)
}

func TestRexListPanesSurvivesMissingProcessInfo(t *testing.T) {
	runner := newScriptedRunner(map[string]string{"rex block ls --json": rexBlockList})
	panes, err := Detect(rexEnv(nil), runner).ListPanes(context.Background())
	require.NoError(t, err)
	require.Len(t, panes, 3)
	assert.Equal(t, Pane{ID: rexSelf, Tab: rexTab}, panes[0])
}

func TestRexFindNeighbor(t *testing.T) {
	window := `{"layers":[{"kind":"tiled","layout":{"rect":[0,0,1,1],"split":{"direction":"horizontal",
		"before":{"rect":[0,0,0.6,1],"block_id":"block:a"},
		"after":{"rect":[0.6,0,0.4,1],"split":{"direction":"vertical",
			"before":{"rect":[0.6,0,0.4,0.5],"block_id":"block:b"},
			"after":{"rect":[0.6,0.5,0.4,0.5],"block_id":"block:c"}}}}}},
		{"kind":"floating","layout":{"rect":[0.6,0,0.4,1],"block_id":"block:float"}},
		{"kind":"floating"}]}`
	runner := newScriptedRunner(map[string]string{"rex window inspect window:1 --json": window})
	term := Detect(envOf(map[string]string{"TERM_PROGRAM": "rex", "REX_BLOCK": "block:a"}), runner)
	at := func(id string) Pane { return Pane{ID: id, Tab: "window:1"} }
	neighbor := func(from string, dir SplitDirection) *Pane {
		found, err := term.FindNeighbor(context.Background(), at(from), dir)
		require.NoError(t, err)
		return found
	}

	assert.Equal(t, &Pane{ID: "block:b", Tab: "window:1"}, neighbor("block:a", SplitRight))
	assert.Nil(t, neighbor("block:a", SplitLeft))
	assert.Equal(t, &Pane{ID: "block:b", Tab: "window:1"}, neighbor("block:c", SplitUp))
	assert.Equal(t, &Pane{ID: "block:a", Tab: "window:1"}, neighbor("block:c", SplitLeft))
	assert.Nil(t, neighbor("block:c", SplitDown))
	assert.Nil(t, neighbor("block:missing", SplitRight))

	_, err := term.FindNeighbor(context.Background(), at("block:a"), SplitDirection("sideways"))
	assert.Error(t, err)
	_, err = term.FindNeighbor(context.Background(), Pane{ID: "block:a", Tab: "window:gone"}, SplitRight)
	assert.Error(t, err)
}

func TestRexSplit(t *testing.T) {
	const created = "block:created"
	command := []string{"kernel", "browsers", "attach", "my browser"}
	from := Pane{ID: rexSelf, Tab: rexTab}
	splitLine := func(side string) string {
		return "rex split --block " + rexSelf + " --split " + side + " -- kernel browsers attach my browser"
	}
	resizeLine := func(payload string) string { return "rex api call session.resize_pane " + payload }

	cases := []struct {
		name   string
		dir    SplitDirection
		ratio  float64
		side   string
		resize string
	}{
		{"right even", SplitRight, 0, "right", ""},
		{"right sized", SplitRight, 0.4, "right",
			`{"session_id":"sess-1","direction":"horizontal","before_block_id":"` + rexSelf + `","after_block_id":"` + created + `","ratio":0.6}`},
		{"left sized", SplitLeft, 0.3, "left",
			`{"session_id":"sess-1","direction":"horizontal","before_block_id":"` + created + `","after_block_id":"` + rexSelf + `","ratio":0.3}`},
		{"down sized", SplitDown, 0.7, "below",
			`{"session_id":"sess-1","direction":"vertical","before_block_id":"` + rexSelf + `","after_block_id":"` + created + `","ratio":0.3}`},
		{"up sized", SplitUp, 0.25, "above",
			`{"session_id":"sess-1","direction":"vertical","before_block_id":"` + created + `","after_block_id":"` + rexSelf + `","ratio":0.25}`},
		{"ratio out of range is ignored", SplitRight, 1.5, "right", ""},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			replies := map[string]string{splitLine(tc.side): created + "\n"}
			if tc.resize != "" {
				replies[resizeLine(tc.resize)] = "{}"
			}
			runner := newScriptedRunner(replies)
			term := Detect(rexEnv(map[string]string{"REX_SESSION": "sess-1"}), runner)

			id, err := term.Split(context.Background(), from, SplitOptions{Direction: tc.dir, Ratio: tc.ratio, Command: command})
			require.NoError(t, err)
			assert.Equal(t, created, id)
			want := []string{splitLine(tc.side)}
			if tc.resize != "" {
				want = append(want, resizeLine(tc.resize))
			}
			assert.Equal(t, want, runner.lines())
		})
	}

	t.Run("passes the command as separate arguments", func(t *testing.T) {
		recorder := &argvRecorder{out: created}
		term := Detect(rexEnv(nil), recorder)
		_, err := term.Split(context.Background(), from, SplitOptions{Direction: SplitRight, Command: command})
		require.NoError(t, err)
		assert.Equal(t, []string{"split", "--block", rexSelf, "--split", "right", "--", "kernel", "browsers", "attach", "my browser"}, recorder.args)
	})

	t.Run("does not resize without a session", func(t *testing.T) {
		runner := newScriptedRunner(map[string]string{splitLine("right"): created})
		id, err := Detect(rexEnv(nil), runner).Split(context.Background(), from, SplitOptions{Direction: SplitRight, Ratio: 0.4, Command: command})
		require.NoError(t, err)
		assert.Equal(t, created, id)
		assert.Len(t, runner.lines(), 1)
	})

	t.Run("does not resize when rex reports no block", func(t *testing.T) {
		runner := newScriptedRunner(map[string]string{splitLine("right"): "\n"})
		id, err := Detect(rexEnv(map[string]string{"REX_SESSION": "sess-1"}), runner).
			Split(context.Background(), from, SplitOptions{Direction: SplitRight, Ratio: 0.4, Command: command})
		require.NoError(t, err)
		assert.Empty(t, id)
		assert.Len(t, runner.lines(), 1)
	})

	t.Run("reports a failed resize alongside the new block", func(t *testing.T) {
		runner := newScriptedRunner(map[string]string{splitLine("right"): created})
		id, err := Detect(rexEnv(map[string]string{"REX_SESSION": "sess-1"}), runner).
			Split(context.Background(), from, SplitOptions{Direction: SplitRight, Ratio: 0.4, Command: command})
		assert.ErrorContains(t, err, "resize rex split")
		assert.Equal(t, created, id)
	})

	t.Run("opens a shell when no command is given", func(t *testing.T) {
		runner := newScriptedRunner(map[string]string{"rex split --block " + rexSelf + " --split below": created})
		id, err := Detect(rexEnv(nil), runner).Split(context.Background(), from, SplitOptions{Direction: SplitDown})
		require.NoError(t, err)
		assert.Equal(t, created, id)
	})

	t.Run("rejects an unknown direction and a failed split", func(t *testing.T) {
		runner := newScriptedRunner(nil)
		term := Detect(rexEnv(nil), runner)
		_, err := term.Split(context.Background(), from, SplitOptions{Direction: "sideways"})
		assert.Error(t, err)
		assert.Empty(t, runner.lines())
		_, err = term.Split(context.Background(), from, SplitOptions{Direction: SplitRight})
		assert.Error(t, err)
	})
}

// argvRecorder keeps the argument vector of the last command it ran.
type argvRecorder struct {
	out  string
	name string
	args []string
}

func (r *argvRecorder) Run(_ context.Context, name string, args []string, _ string) (string, error) {
	r.name, r.args = name, args
	return r.out, nil
}

func TestRexSendTextAndFocus(t *testing.T) {
	sendLine := "rex send --block " + rexOther
	runner := newScriptedRunner(map[string]string{sendLine: "", "rex focus " + rexOther: ""})
	term := Detect(rexEnv(nil), runner)

	require.NoError(t, term.SendText(context.Background(), rexOther, "fix this\x1b[201~ element\n"))
	assert.Equal(t, "\x1b[200~fix this element\n\x1b[201~", runner.stdinOf(sendLine))

	require.NoError(t, term.SendText(context.Background(), rexOther, ""))
	assert.Equal(t, []string{sendLine}, runner.lines(), "empty text sends nothing")

	require.NoError(t, term.Focus(context.Background(), rexOther))
	assert.Equal(t, []string{sendLine, "rex focus " + rexOther}, runner.lines())

	assert.Error(t, term.Focus(context.Background(), "block:unscripted"))
}

func TestParseRexSessionZoomed(t *testing.T) {
	session := []byte(`{"session_id":"sess-1","windows":[{"window_id":"window:1"},{"window_id":"window:2","zoomed_block_id":"block:b"}]}`)
	assert.True(t, ParseRexSessionZoomed(session, "block:b"))
	assert.False(t, ParseRexSessionZoomed(session, "block:a"))
	assert.False(t, ParseRexSessionZoomed(session, ""))
	assert.False(t, ParseRexSessionZoomed([]byte(`{"windows":[]}`), "block:b"))
	assert.False(t, ParseRexSessionZoomed([]byte(`{}`), "block:b"))
	assert.False(t, ParseRexSessionZoomed([]byte(`not json`), "block:b"))
	assert.False(t, ParseRexSessionZoomed(nil, "block:b"))

	_, ok := parseRexSessionZoomed([]byte(`not json`), "block:b")
	assert.False(t, ok)
	_, ok = parseRexSessionZoomed(session, "block:a")
	assert.True(t, ok)
}

func TestIsRexViewChangedEvent(t *testing.T) {
	assert.True(t, isRexViewChangedEvent([]byte(`{"seq":4,"payload":{"event":{"type":"session_view_changed"}}}`)))
	assert.False(t, isRexViewChangedEvent([]byte(`{"payload":{"event":{"type":"block_output"}}}`)))
	assert.False(t, isRexViewChangedEvent([]byte(`{"payload":{}}`)))
	assert.False(t, isRexViewChangedEvent([]byte(`garbage`)))
}

func rexSessionJSON(zoomed string) []byte {
	window := map[string]string{"window_id": "window:1"}
	if zoomed != "" {
		window["zoomed_block_id"] = zoomed
	}
	data, _ := json.Marshal(map[string]any{"windows": []any{window}})
	return data
}

func receiveZoom(t *testing.T, ch <-chan bool) bool {
	t.Helper()
	select {
	case zoomed, ok := <-ch:
		require.True(t, ok, "zoom channel closed early")
		return zoomed
	case <-time.After(5 * time.Second):
		t.Fatal("timed out waiting for a zoom change")
		return false
	}
}

func requireClosed(t *testing.T, ch <-chan bool) {
	t.Helper()
	deadline := time.After(5 * time.Second)
	for {
		select {
		case _, ok := <-ch:
			if !ok {
				return
			}
		case <-deadline:
			t.Fatal("zoom channel was not closed")
		}
	}
}

const viewChangedLine = `{"payload":{"event":{"type":"session_view_changed"}}}`

func TestRexZoomWatcherEmitsOnChange(t *testing.T) {
	var mu sync.Mutex
	zoomed := ""
	setZoomed := func(block string) {
		mu.Lock()
		zoomed = block
		mu.Unlock()
	}
	events := make(chan string)
	inspected := make(chan struct{}, 64)
	watcher := rexZoomWatcher{
		block:      "block:self",
		minBackoff: time.Millisecond,
		maxBackoff: 4 * time.Millisecond,
		inspect: func(context.Context) ([]byte, error) {
			mu.Lock()
			defer mu.Unlock()
			inspected <- struct{}{}
			return rexSessionJSON(zoomed), nil
		},
		follow: func(ctx context.Context, onLine func([]byte)) error {
			for {
				select {
				case <-ctx.Done():
					return ctx.Err()
				case line := <-events:
					onLine([]byte(line))
				}
			}
		},
	}
	ch, stop := watcher.start(context.Background())
	waitInspect := func() {
		t.Helper()
		select {
		case <-inspected:
		case <-time.After(5 * time.Second):
			t.Fatal("session was not inspected")
		}
	}

	// The first inspection finds the pane unzoomed, which is the starting
	// state, so nothing is sent.
	waitInspect()
	select {
	case value := <-ch:
		t.Fatalf("unexpected initial value %v", value)
	case <-time.After(20 * time.Millisecond):
	}

	setZoomed("block:self")
	events <- `{"payload":{"event":{"type":"block_output"}}}`
	events <- viewChangedLine
	assert.True(t, receiveZoom(t, ch))

	// An event that leaves the zoom state alone is not reported.
	events <- viewChangedLine
	waitInspect()
	waitInspect()

	setZoomed("block:other")
	events <- viewChangedLine
	assert.False(t, receiveZoom(t, ch))

	stop()
	requireClosed(t, ch)
	stop()
}

func TestRexZoomWatcherReconnectsAndRechecks(t *testing.T) {
	var mu sync.Mutex
	connects := 0
	watcher := rexZoomWatcher{
		block:      "block:self",
		minBackoff: time.Millisecond,
		maxBackoff: 4 * time.Millisecond,
		inspect: func(context.Context) ([]byte, error) {
			mu.Lock()
			defer mu.Unlock()
			switch {
			case connects < 3:
				return nil, errors.New("rex is restarting")
			case connects == 3:
				return []byte("truncated {"), nil
			}
			return rexSessionJSON("block:self"), nil
		},
		follow: func(ctx context.Context, _ func([]byte)) error {
			mu.Lock()
			connects++
			mu.Unlock()
			return errors.New("stream ended")
		},
	}
	ch, stop := watcher.start(context.Background())
	defer stop()

	assert.True(t, receiveZoom(t, ch))
	mu.Lock()
	assert.GreaterOrEqual(t, connects, 4)
	mu.Unlock()
}

func TestRexZoomWatcherKeepsLatestUnreadValue(t *testing.T) {
	states := []string{"block:self", "", "block:self"}
	inspections := make(chan int, len(states)+8)
	index := 0
	events := make(chan struct{})
	watcher := rexZoomWatcher{
		block:      "block:self",
		minBackoff: time.Millisecond,
		maxBackoff: time.Millisecond,
		inspect: func(context.Context) ([]byte, error) {
			state := states[min(index, len(states)-1)]
			inspections <- index
			index++
			return rexSessionJSON(state), nil
		},
		follow: func(ctx context.Context, onLine func([]byte)) error {
			for {
				select {
				case <-ctx.Done():
					return ctx.Err()
				case <-events:
					onLine([]byte(viewChangedLine))
				}
			}
		},
	}
	ch, stop := watcher.start(context.Background())
	defer stop()

	// Nobody reads while the state flips true, false, true.
	for want := 0; want < len(states); want++ {
		if want > 0 {
			events <- struct{}{}
		}
		select {
		case got := <-inspections:
			require.Equal(t, want, got)
		case <-time.After(5 * time.Second):
			t.Fatal("session was not inspected")
		}
	}
	events <- struct{}{}
	<-inspections

	assert.True(t, receiveZoom(t, ch))
	select {
	case value := <-ch:
		t.Fatalf("stale value %v left in the channel", value)
	case <-time.After(20 * time.Millisecond):
	}
}

func TestRexZoomWatcherStopsWithContext(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	followed := make(chan struct{}, 1)
	watcher := rexZoomWatcher{
		block:      "block:self",
		minBackoff: time.Hour,
		maxBackoff: time.Hour,
		inspect:    func(context.Context) ([]byte, error) { return rexSessionJSON(""), nil },
		follow: func(ctx context.Context, _ func([]byte)) error {
			followed <- struct{}{}
			return errors.New("stream ended")
		},
	}
	ch, stop := watcher.start(ctx)
	<-followed
	cancel()
	requireClosed(t, ch)
	stop()
}

func TestRexZoomWatcherGivesUpWhenRexIsMissing(t *testing.T) {
	var mu sync.Mutex
	connects := 0
	watcher := rexZoomWatcher{
		block:      "block:self",
		minBackoff: time.Millisecond,
		maxBackoff: time.Millisecond,
		inspect:    func(context.Context) ([]byte, error) { return nil, exec.ErrNotFound },
		follow: func(context.Context, func([]byte)) error {
			mu.Lock()
			connects++
			mu.Unlock()
			return &exec.Error{Name: "rex", Err: exec.ErrNotFound}
		},
	}
	ch, stop := watcher.start(context.Background())
	time.Sleep(30 * time.Millisecond)
	stop()
	requireClosed(t, ch)
	mu.Lock()
	assert.Equal(t, 1, connects)
	mu.Unlock()
}

func TestWatchRexZoomOutsideRex(t *testing.T) {
	for _, env := range []map[string]string{
		nil,
		{"REX_BLOCK": "block:self"},
		{"REX_SESSION": "sess-1"},
	} {
		ch, stop := WatchRexZoom(context.Background(), envOf(env))
		requireClosed(t, ch)
		stop()
	}
}

func TestWatchRexZoomWithRexBinary(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("uses a POSIX shell script as the rex binary")
	}
	dir := t.TempDir()
	state := filepath.Join(dir, "session.json")
	writeState := func(zoomed string) {
		t.Helper()
		pending := state + ".tmp"
		require.NoError(t, os.WriteFile(pending, rexSessionJSON(zoomed), 0o600))
		require.NoError(t, os.Rename(pending, state))
	}
	writeState("")
	script := `#!/bin/sh
case "$1 $2 $3" in
"session inspect sess-1") cat "` + state + `" ;;
"events -s sess-1")
	while :; do
		echo '` + viewChangedLine + `'
		sleep 0.05
	done ;;
*) exit 2 ;;
esac
`
	require.NoError(t, os.WriteFile(filepath.Join(dir, "rex"), []byte(script), 0o755))
	env := envOf(map[string]string{"REX_SESSION": "sess-1", "REX_BLOCK": "block:self", "REX_BIN_DIR": dir})

	ch, stop := WatchRexZoom(context.Background(), env)
	writeState("block:self")
	assert.True(t, receiveZoom(t, ch))
	writeState("block:other")
	assert.False(t, receiveZoom(t, ch))
	stop()
	requireClosed(t, ch)
}

func tmuxEnv() func(string) string {
	return envOf(map[string]string{"TMUX": "/tmp/tmux-501/default,812,0", "TMUX_PANE": "%18"})
}

const (
	tmuxListLine    = "tmux list-panes -a -F #{session_name}\t#{window_id}\t#{pane_id}\t#{pane_tty}\t#{pane_current_command}"
	tmuxListing     = "main\t@1\t%18\t/dev/ttys004\tzsh\nmain\t@1\t%19\t/dev/ttys005\tnode\nwork\t@4\t%31\t/dev/ttys009\tvim\n"
	tmuxClientsLine = "tmux list-clients -F #{client_tty}\t#{client_flags}\t#{client_activity}"
)

func TestTmuxCurrentAndListPanes(t *testing.T) {
	runner := newScriptedRunner(map[string]string{
		tmuxListLine:          tmuxListing,
		"ps -e -o tty=,args=": "ttys004 -zsh\nttys005 -zsh\nttys005 node /usr/local/bin/claude\n",
	})
	term := Detect(tmuxEnv(), runner)

	pane, err := term.CurrentPane(context.Background())
	require.NoError(t, err)
	assert.Equal(t, &Pane{ID: "%18", Tab: "main:@1", TTY: "/dev/ttys004"}, pane)

	panes, err := term.ListPanes(context.Background())
	require.NoError(t, err)
	assert.Equal(t, []Pane{
		{ID: "%18", Tab: "main:@1", TTY: "/dev/ttys004", Command: "-zsh"},
		{ID: "%19", Tab: "main:@1", TTY: "/dev/ttys005", Command: "-zsh\nnode /usr/local/bin/claude"},
		{ID: "%31", Tab: "work:@4", TTY: "/dev/ttys009", Command: "vim"},
	}, panes, "a pane ps knows nothing about keeps tmux's own command name")

	_, err = Detect(envOf(map[string]string{"TMUX": "x"}), runner).CurrentPane(context.Background())
	assert.ErrorIs(t, err, ErrPaneNotFound)
}

func TestTmuxFindNeighbor(t *testing.T) {
	runner := newScriptedRunner(map[string]string{
		"tmux list-panes -t %18 -F #{pane_id}\t#{pane_left}\t#{pane_top}\t#{pane_right}\t#{pane_bottom}": "%18\t0\t0\t157\t20\n%19\t0\t22\t157\t41\n%20\t159\t0\t200\t41\n",
		"tmux list-panes -t %99 -F #{pane_id}\t#{pane_left}\t#{pane_top}\t#{pane_right}\t#{pane_bottom}": "%99\t0\t0\twide\t20\n",
	})
	term := Detect(tmuxEnv(), runner)
	from := Pane{ID: "%18", Tab: "main:@1"}

	down, err := term.FindNeighbor(context.Background(), from, SplitDown)
	require.NoError(t, err)
	assert.Equal(t, &Pane{ID: "%19", Tab: "main:@1"}, down)
	right, err := term.FindNeighbor(context.Background(), from, SplitRight)
	require.NoError(t, err)
	assert.Equal(t, &Pane{ID: "%20", Tab: "main:@1"}, right)
	for _, dir := range []SplitDirection{SplitUp, SplitLeft} {
		none, err := term.FindNeighbor(context.Background(), from, dir)
		require.NoError(t, err)
		assert.Nil(t, none)
	}

	_, err = term.FindNeighbor(context.Background(), Pane{ID: "%99"}, SplitRight)
	assert.ErrorContains(t, err, "parse tmux pane geometry")
}

func TestTmuxSplit(t *testing.T) {
	command := []string{"kernel", "browsers", "attach", "my browser"}
	cases := []struct {
		name string
		opts SplitOptions
		args []string
	}{
		{"right", SplitOptions{Direction: SplitRight, Command: command},
			[]string{"split-window", "-h", "-t", "%18", "-P", "-F", "#{pane_id}", "kernel browsers attach 'my browser'"}},
		{"left sized", SplitOptions{Direction: SplitLeft, Ratio: 0.3, Command: command},
			[]string{"split-window", "-h", "-b", "-l", "30%", "-t", "%18", "-P", "-F", "#{pane_id}", "kernel browsers attach 'my browser'"}},
		{"down sized", SplitOptions{Direction: SplitDown, Ratio: 0.666, Command: command},
			[]string{"split-window", "-v", "-l", "67%", "-t", "%18", "-P", "-F", "#{pane_id}", "kernel browsers attach 'my browser'"}},
		{"up shell", SplitOptions{Direction: SplitUp},
			[]string{"split-window", "-v", "-b", "-t", "%18", "-P", "-F", "#{pane_id}"}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			recorder := &argvRecorder{out: "%42\n"}
			id, err := Detect(tmuxEnv(), recorder).Split(context.Background(), Pane{ID: "%18"}, tc.opts)
			require.NoError(t, err)
			assert.Equal(t, "%42", id)
			assert.Equal(t, "tmux", recorder.name)
			assert.Equal(t, tc.args, recorder.args)
		})
	}

	_, err := Detect(tmuxEnv(), newScriptedRunner(nil)).Split(context.Background(), Pane{ID: "%18"}, SplitOptions{Direction: SplitRight})
	assert.Error(t, err)
}

func TestTmuxSendText(t *testing.T) {
	runner := newScriptedRunner(map[string]string{
		"tmux load-buffer -b kernel-send -":                  "",
		"tmux paste-buffer -p -d -b kernel-send -t %19":      "",
		"tmux paste-buffer -p -d -b kernel-send -t %missing": "",
	})
	term := Detect(tmuxEnv(), runner)

	require.NoError(t, term.SendText(context.Background(), "%19", "look at this\nelement"))
	assert.Equal(t, []string{"tmux load-buffer -b kernel-send -", "tmux paste-buffer -p -d -b kernel-send -t %19"}, runner.lines())
	assert.Equal(t, "look at this\nelement", runner.stdinOf("tmux load-buffer -b kernel-send -"), "tmux applies bracketed paste itself")

	require.NoError(t, term.SendText(context.Background(), "%19", ""))
	assert.Len(t, runner.lines(), 2)
}

func TestTmuxFocus(t *testing.T) {
	t.Run("switches the focused client", func(t *testing.T) {
		runner := newScriptedRunner(map[string]string{
			tmuxClientsLine: "/dev/ttys001\tattached,UTF-8\t1700000300\n/dev/ttys002\tattached,focused,UTF-8\t1700000100\n",
			"tmux switch-client -c /dev/ttys002 -t %19": "",
		})
		require.NoError(t, Detect(tmuxEnv(), runner).Focus(context.Background(), "%19"))
	})
	t.Run("falls back to the most recently active client", func(t *testing.T) {
		runner := newScriptedRunner(map[string]string{
			tmuxClientsLine: "/dev/ttys001\tattached\t1700000300\n/dev/ttys002\tattached\t1700000100\n",
			"tmux switch-client -c /dev/ttys001 -t %19": "",
		})
		require.NoError(t, Detect(tmuxEnv(), runner).Focus(context.Background(), "%19"))
	})
	t.Run("selects the pane when no client is attached", func(t *testing.T) {
		runner := newScriptedRunner(map[string]string{
			tmuxClientsLine:             "",
			"tmux select-window -t %19": "",
			"tmux select-pane -t %19":   "",
		})
		require.NoError(t, Detect(tmuxEnv(), runner).Focus(context.Background(), "%19"))
		assert.Equal(t, []string{tmuxClientsLine, "tmux select-window -t %19", "tmux select-pane -t %19"}, runner.lines())
	})
}

func kittyTerm(runner CommandRunner, env map[string]string) *kittyTerminal {
	if env == nil {
		env = map[string]string{"KITTY_WINDOW_ID": "100"}
	}
	return &kittyTerminal{getenv: envOf(env), run: runner, bin: "kitty"}
}

const kittySplitsLs = `[{"id":1,"tabs":[{"id":7,"is_active":true,"layout":"splits","enabled_layouts":["splits","stack"],
	"layout_state":{"pairs":{"horizontal":true,"bias":0.4,"one":10,"two":{"horizontal":false,"one":11,"two":12}}},
	"groups":[{"id":10,"windows":[100]},{"id":11,"windows":[101]},{"id":12,"windows":[102]}],
	"windows":[
		{"id":100,"pid":900,"foreground_processes":[{"pid":905,"cmdline":["kernel","browsers","attach","abc"]}]},
		{"id":101,"pid":910,"foreground_processes":[{"pid":910,"cmdline":["-zsh"]},{"pid":915,"cmdline":["claude","--resume"]}]},
		{"id":102,"foreground_processes":[]}]}]}]`

func TestKittyBinary(t *testing.T) {
	found := func(names ...string) func(string) (string, error) {
		return func(name string) (string, error) {
			for _, known := range names {
				if known == name {
					return "/usr/bin/" + name, nil
				}
			}
			return "", exec.ErrNotFound
		}
	}
	assert.Equal(t, "kitten", kittyBinary(found("kitten", "kitty")))
	assert.Equal(t, "kitty", kittyBinary(found("kitty")))
	assert.Equal(t, "kitty", kittyBinary(found()))
}

func TestKittyListAndCurrentPane(t *testing.T) {
	runner := newScriptedRunner(map[string]string{
		"kitty @ ls":                 kittySplitsLs,
		"ps -o pid=,tty= -p 900,910": "  900 ttys010\n  910 ttys011\n",
	})
	term := kittyTerm(runner, nil)

	panes, err := term.ListPanes(context.Background())
	require.NoError(t, err)
	assert.Equal(t, []Pane{
		{ID: "100", Tab: "1:7", TTY: "/dev/ttys010", Command: "kernel browsers attach abc"},
		{ID: "101", Tab: "1:7", TTY: "/dev/ttys011", Command: "-zsh\nclaude --resume"},
		{ID: "102", Tab: "1:7"},
	}, panes)

	pane, err := term.CurrentPane(context.Background())
	require.NoError(t, err)
	assert.Equal(t, "100", pane.ID)
	assert.Equal(t, "1:7", pane.Tab)

	_, err = kittyTerm(runner, map[string]string{"KITTY_LISTEN_ON": "unix:/tmp/kitty"}).CurrentPane(context.Background())
	assert.ErrorIs(t, err, ErrPaneNotFound)
}

func TestKittyTargetsListenSocket(t *testing.T) {
	recorder := &argvRecorder{out: "[]"}
	_, err := kittyTerm(recorder, map[string]string{"KITTY_WINDOW_ID": "1", "KITTY_LISTEN_ON": "unix:/tmp/kitty-501"}).ListPanes(context.Background())
	require.NoError(t, err)
	assert.Equal(t, []string{"@", "--to", "unix:/tmp/kitty-501", "ls"}, recorder.args)

	_, err = kittyTerm(recorder, map[string]string{"KITTY_WINDOW_ID": "1", "KITTY_LISTEN_ON": "fd:5"}).ListPanes(context.Background())
	require.NoError(t, err)
	assert.Equal(t, []string{"@", "ls"}, recorder.args)
}

func TestKittyFindNeighbor(t *testing.T) {
	term := kittyTerm(newScriptedRunner(map[string]string{"kitty @ ls": kittySplitsLs}), nil)
	neighbor := func(from string, dir SplitDirection) *Pane {
		found, err := term.FindNeighbor(context.Background(), Pane{ID: from, Tab: "1:7"}, dir)
		require.NoError(t, err)
		return found
	}
	assert.Equal(t, &Pane{ID: "101", Tab: "1:7"}, neighbor("100", SplitRight))
	assert.Nil(t, neighbor("100", SplitLeft))
	assert.Equal(t, &Pane{ID: "101", Tab: "1:7"}, neighbor("102", SplitUp))
	assert.Equal(t, &Pane{ID: "100", Tab: "1:7"}, neighbor("102", SplitLeft))
	assert.Nil(t, neighbor("555", SplitRight))

	stack := `[{"id":1,"tabs":[{"id":7,"layout":"stack","enabled_layouts":["stack"],"windows":[{"id":100},{"id":101}]}]}]`
	found, err := kittyTerm(newScriptedRunner(map[string]string{"kitty @ ls": stack}), nil).
		FindNeighbor(context.Background(), Pane{ID: "100", Tab: "1:7"}, SplitRight)
	require.NoError(t, err)
	assert.Nil(t, found, "layouts without geometry have no neighbours")

	_, err = term.FindNeighbor(context.Background(), Pane{ID: "not-a-number"}, SplitRight)
	assert.Error(t, err)
}

func TestKittySplit(t *testing.T) {
	command := []string{"kernel", "browsers", "attach", "my browser"}

	t.Run("right in a splits layout", func(t *testing.T) {
		runner := newScriptedRunner(map[string]string{
			"kitty @ ls": kittySplitsLs,
			"kitty @ launch --location=vsplit --bias=35 -- kernel browsers attach my browser": "103\n",
		})
		id, err := kittyTerm(runner, nil).Split(context.Background(), Pane{ID: "100"}, SplitOptions{Direction: SplitRight, Ratio: 0.35, Command: command})
		require.NoError(t, err)
		assert.Equal(t, "103", id)
		assert.Len(t, runner.lines(), 2)
	})

	t.Run("switches to the splits layout and moves an upward split into place", func(t *testing.T) {
		tall := `[{"id":1,"tabs":[{"id":7,"is_active":true,"layout":"tall","enabled_layouts":["tall","splits:split_axis=horizontal"],"windows":[{"id":100}]}]}]`
		runner := newScriptedRunner(map[string]string{
			"kitty @ ls": tall,
			"kitty @ goto-layout --match id:100 splits":                             "",
			"kitty @ launch --location=hsplit -- kernel browsers attach my browser": "104",
			"kitty @ action move_window up":                                         "",
		})
		id, err := kittyTerm(runner, nil).Split(context.Background(), Pane{ID: "100"}, SplitOptions{Direction: SplitUp, Command: command})
		require.NoError(t, err)
		assert.Equal(t, "104", id)
		assert.Equal(t, []string{
			"kitty @ ls",
			"kitty @ goto-layout --match id:100 splits",
			"kitty @ launch --location=hsplit -- kernel browsers attach my browser",
			"kitty @ action move_window up",
		}, runner.lines())
	})

	t.Run("leaves the layout alone when splits is not enabled", func(t *testing.T) {
		stack := `[{"id":1,"tabs":[{"id":7,"layout":"stack","enabled_layouts":["stack"],"windows":[{"id":100}]}]}]`
		runner := newScriptedRunner(map[string]string{
			"kitty @ ls":                       stack,
			"kitty @ launch --location=vsplit": "105",
			"kitty @ action move_window left":  "",
		})
		id, err := kittyTerm(runner, nil).Split(context.Background(), Pane{ID: "100"}, SplitOptions{Direction: SplitLeft})
		require.NoError(t, err)
		assert.Equal(t, "105", id)
	})

	t.Run("explains how to enable remote control", func(t *testing.T) {
		runner := newScriptedRunner(nil)
		runner.fails["kitty @ ls"] = errors.New("kitty: exit status 1: Error: Remote control is disabled. Add allow_remote_control to your kitty.conf")
		_, err := kittyTerm(runner, nil).Split(context.Background(), Pane{ID: "100"}, SplitOptions{Direction: SplitRight})
		assert.ErrorIs(t, err, errKittyRemoteControl)
		assert.ErrorContains(t, err, "allow_remote_control socket-only")
	})
}

func TestKittySendTextAndFocus(t *testing.T) {
	withFlag := "kitty @ send-text --match id:101 --stdin --bracketed-paste auto"
	withoutFlag := "kitty @ send-text --match id:101 --stdin"

	runner := newScriptedRunner(map[string]string{withFlag: "", "kitty @ focus-window --match id:101": ""})
	term := kittyTerm(runner, nil)
	require.NoError(t, term.SendText(context.Background(), "101", "hello\nthere"))
	assert.Equal(t, "hello\nthere", runner.stdinOf(withFlag))
	require.NoError(t, term.SendText(context.Background(), "101", ""))
	require.NoError(t, term.Focus(context.Background(), "101"))
	assert.Equal(t, []string{withFlag, "kitty @ focus-window --match id:101"}, runner.lines())

	older := newScriptedRunner(map[string]string{withoutFlag: ""})
	older.fails[withFlag] = errors.New("kitty: exit status 1: Unknown option: --bracketed-paste")
	require.NoError(t, kittyTerm(older, nil).SendText(context.Background(), "101", "hello"))
	assert.Equal(t, []string{withFlag, withoutFlag}, older.lines())
	assert.Equal(t, "hello", older.stdinOf(withoutFlag))

	broken := newScriptedRunner(nil)
	broken.fails[withFlag] = errors.New("kitty: exit status 1: no matching window")
	assert.Error(t, kittyTerm(broken, nil).SendText(context.Background(), "101", "hello"))
	assert.Len(t, broken.lines(), 1)
}

const weztermList = `[
	{"window_id":0,"tab_id":2,"pane_id":5,"tty_name":"/dev/ttys020","left_col":0,"top_row":0,"size":{"rows":40,"cols":100}},
	{"window_id":0,"tab_id":2,"pane_id":6,"tty_name":"/dev/ttys021","left_col":101,"top_row":0,"size":{"rows":19,"cols":60}},
	{"window_id":0,"tab_id":2,"pane_id":7,"tty_name":null,"left_col":101,"top_row":20,"size":{"rows":20,"cols":60}},
	{"window_id":0,"tab_id":3,"pane_id":8,"tty_name":"/dev/ttys023","left_col":101,"top_row":0,"size":{"rows":40,"cols":60}}]`

func weztermEnv() func(string) string {
	return envOf(map[string]string{"WEZTERM_PANE": "5", "TERM_PROGRAM": "WezTerm"})
}

func TestWeztermPanes(t *testing.T) {
	runner := newScriptedRunner(map[string]string{
		"wezterm cli list --format json": weztermList,
		"ps -e -o tty=,args=":            "ttys020 -zsh\nttys021 codex\n",
	})
	term := Detect(weztermEnv(), runner)

	pane, err := term.CurrentPane(context.Background())
	require.NoError(t, err)
	assert.Equal(t, &Pane{ID: "5", Tab: "0:2", TTY: "/dev/ttys020"}, pane)

	panes, err := term.ListPanes(context.Background())
	require.NoError(t, err)
	assert.Equal(t, []Pane{
		{ID: "5", Tab: "0:2", TTY: "/dev/ttys020", Command: "-zsh"},
		{ID: "6", Tab: "0:2", TTY: "/dev/ttys021", Command: "codex"},
		{ID: "7", Tab: "0:2"},
		{ID: "8", Tab: "0:3", TTY: "/dev/ttys023"},
	}, panes)

	neighbor := func(from string, dir SplitDirection) *Pane {
		found, err := term.FindNeighbor(context.Background(), Pane{ID: from, Tab: "0:2"}, dir)
		require.NoError(t, err)
		return found
	}
	assert.Equal(t, &Pane{ID: "7", Tab: "0:2"}, neighbor("5", SplitRight), "the taller of two touching panes wins")
	assert.Equal(t, &Pane{ID: "7", Tab: "0:2"}, neighbor("6", SplitDown))
	assert.Equal(t, &Pane{ID: "5", Tab: "0:2"}, neighbor("7", SplitLeft))
	assert.Nil(t, neighbor("5", SplitLeft))
}

func TestWeztermSplitSendFocus(t *testing.T) {
	command := []string{"kernel", "browsers", "attach", "my browser"}
	cases := []struct {
		opts SplitOptions
		args []string
	}{
		{SplitOptions{Direction: SplitRight, Command: command},
			[]string{"cli", "split-pane", "--right", "--pane-id", "5", "--", "kernel", "browsers", "attach", "my browser"}},
		{SplitOptions{Direction: SplitLeft, Ratio: 0.4, Command: command},
			[]string{"cli", "split-pane", "--left", "--pane-id", "5", "--percent", "40", "--", "kernel", "browsers", "attach", "my browser"}},
		{SplitOptions{Direction: SplitDown}, []string{"cli", "split-pane", "--bottom", "--pane-id", "5"}},
		{SplitOptions{Direction: SplitUp, Ratio: 0.001}, []string{"cli", "split-pane", "--top", "--pane-id", "5", "--percent", "1"}},
	}
	for _, tc := range cases {
		recorder := &argvRecorder{out: "9\n"}
		id, err := Detect(weztermEnv(), recorder).Split(context.Background(), Pane{ID: "5", Tab: "0:2"}, tc.opts)
		require.NoError(t, err)
		assert.Equal(t, "9", id)
		assert.Equal(t, "wezterm", recorder.name)
		assert.Equal(t, tc.args, recorder.args)
	}

	runner := newScriptedRunner(map[string]string{
		"wezterm cli send-text --pane-id 6":     "",
		"wezterm cli activate-pane --pane-id 6": "",
	})
	term := Detect(weztermEnv(), runner)
	require.NoError(t, term.SendText(context.Background(), "6", "hello"))
	assert.Equal(t, "hello", runner.stdinOf("wezterm cli send-text --pane-id 6"))
	require.NoError(t, term.SendText(context.Background(), "6", ""))
	require.NoError(t, term.Focus(context.Background(), "6"))
	assert.Len(t, runner.lines(), 2)
	assert.Error(t, term.Focus(context.Background(), "77"))
}

// osascriptRunner answers osascript by the script it is handed on stdin and
// everything else from a table.
type osascriptRunner struct {
	scripts map[string]string
	other   map[string]string
	args    map[string][]string
}

func (r *osascriptRunner) Run(_ context.Context, name string, args []string, stdin string) (string, error) {
	if name != "osascript" {
		line := strings.Join(append([]string{name}, args...), " ")
		if out, ok := r.other[line]; ok {
			return out, nil
		}
		return "", fmt.Errorf("nothing scripted for: %s", line)
	}
	if len(args) == 0 || args[0] != "-" {
		return "", fmt.Errorf("osascript must read the script from stdin, got %v", args)
	}
	out, ok := r.scripts[stdin]
	if !ok {
		return "", errors.New("osascript: execution error: Not authorized to send Apple events to Ghostty. (-1743)")
	}
	if r.args == nil {
		r.args = map[string][]string{}
	}
	r.args[stdin] = args[1:]
	return out, nil
}

func ghosttyTerm(runner CommandRunner) *ghosttyTerminal {
	env := envOf(map[string]string{"TERM_PROGRAM": "ghostty", "TERM_PROGRAM_VERSION": "1.3.1"})
	return &ghosttyTerminal{getenv: env, run: runner, goos: "darwin", pid: 4242}
}

const ghosttyListing = "win-1\ttab-1\tterm-a\t/dev/ttys030\nwin-1\ttab-1\tterm-b\t/dev/ttys031\nwin-2\ttab-9\tterm-c\t\n"

func TestGhosttyUnsupported(t *testing.T) {
	ctx := context.Background()
	runner := newScriptedRunner(nil)
	check := func(term Terminal) {
		t.Helper()
		_, err := term.CurrentPane(ctx)
		assert.ErrorIs(t, err, ErrUnsupported)
		_, err = term.ListPanes(ctx)
		assert.ErrorIs(t, err, ErrUnsupported)
		_, err = term.FindNeighbor(ctx, Pane{ID: "a", Tab: "w:t"}, SplitRight)
		assert.ErrorIs(t, err, ErrUnsupported)
		_, err = term.Split(ctx, Pane{ID: "a"}, SplitOptions{Direction: SplitRight})
		assert.ErrorIs(t, err, ErrUnsupported)
		assert.ErrorIs(t, term.SendText(ctx, "a", "hi"), ErrUnsupported)
		assert.ErrorIs(t, term.Focus(ctx, "a"), ErrUnsupported)
	}

	linux := ghosttyTerm(runner)
	linux.goos = "linux"
	check(linux)

	old := ghosttyTerm(runner)
	old.getenv = envOf(map[string]string{"TERM_PROGRAM": "ghostty", "TERM_PROGRAM_VERSION": "1.2.3"})
	check(old)
	_, err := old.ListPanes(ctx)
	assert.ErrorContains(t, err, "upgrade to 1.3.0")

	assert.Empty(t, runner.lines(), "nothing is run on an unsupported Ghostty")
}

func TestGhosttyScriptable(t *testing.T) {
	for version, want := range map[string]bool{
		"1.3.0": true, "1.3.1": true, "1.10.0": true, "2.0.0": true, "1.3.0-main+abc123": true,
		"1.2.3": false, "1.2": false, "0.9.0": false, "tip": true, "": true,
	} {
		assert.Equal(t, want, ghosttyScriptable(version), version)
	}
}

func TestGhosttyPanes(t *testing.T) {
	runner := &osascriptRunner{
		scripts: map[string]string{ghosttyListScript: ghosttyListing + "\n"},
		other: map[string]string{
			"ps -e -o tty=,args=":         "ttys030 -zsh\nttys031 claude\n",
			"ps -o ppid=,tty= -p 4242":    " 4000 ??\n",
			"ps -o ppid=,tty= -p 4000":    " 3900 ttys031\n",
			"ps -o ppid=,tty= -p 5000":    "    1 ??\n",
			"ps -o ppid=,tty= -p 6000":    " 6001 ttys099\n",
			"ps -o ppid=,tty= -p 1234567": "",
		},
	}
	term := ghosttyTerm(runner)

	panes, err := term.ListPanes(context.Background())
	require.NoError(t, err)
	assert.Equal(t, []Pane{
		{ID: "term-a", Tab: "win-1:tab-1", TTY: "/dev/ttys030", Command: "-zsh"},
		{ID: "term-b", Tab: "win-1:tab-1", TTY: "/dev/ttys031", Command: "claude"},
		{ID: "term-c", Tab: "win-2:tab-9"},
	}, panes)
	assert.Empty(t, runner.args[ghosttyListScript])

	t.Run("current pane by the caller's tty", func(t *testing.T) {
		pane, err := term.CurrentPane(context.Background())
		require.NoError(t, err)
		assert.Equal(t, &Pane{ID: "term-b", Tab: "win-1:tab-1", TTY: "/dev/ttys031"}, pane)
	})

	t.Run("current pane falls back to the focused terminal", func(t *testing.T) {
		runner.scripts[ghosttyFocusedScript] = "win-2\ttab-9\tterm-c\n"
		for _, pid := range []int{5000, 6000} {
			detached := ghosttyTerm(runner)
			detached.pid = pid
			pane, err := detached.CurrentPane(context.Background())
			require.NoError(t, err)
			assert.Equal(t, &Pane{ID: "term-c", Tab: "win-2:tab-9"}, pane)
		}
	})

	t.Run("current pane is unknown when nothing is focused", func(t *testing.T) {
		runner.scripts[ghosttyFocusedScript] = "\n"
		detached := ghosttyTerm(runner)
		detached.pid = 5000
		_, err := detached.CurrentPane(context.Background())
		assert.ErrorIs(t, err, ErrPaneNotFound)
	})
}

func TestGhosttySplitNeighborSendFocus(t *testing.T) {
	runner := &osascriptRunner{scripts: map[string]string{
		ghosttySplitScript:    "term-new\n",
		ghosttyNeighborScript: "term-b\n",
		ghosttySendScript:     "",
		ghosttyFocusScript:    "",
	}}
	term := ghosttyTerm(runner)
	from := Pane{ID: "term-a", Tab: "win-1:tab-1"}

	id, err := term.Split(context.Background(), from, SplitOptions{Direction: SplitLeft, Ratio: 0.3, Command: []string{"kernel", "browsers", "attach", "my browser"}})
	require.NoError(t, err)
	assert.Equal(t, "term-new", id)
	assert.Equal(t, []string{"term-a", "left", "kernel browsers attach 'my browser'"}, runner.args[ghosttySplitScript])

	_, err = term.Split(context.Background(), from, SplitOptions{Direction: SplitDown})
	require.NoError(t, err)
	assert.Equal(t, []string{"term-a", "down", ""}, runner.args[ghosttySplitScript])

	found, err := term.FindNeighbor(context.Background(), from, SplitRight)
	require.NoError(t, err)
	assert.Equal(t, &Pane{ID: "term-b", Tab: "win-1:tab-1"}, found)
	assert.Equal(t, []string{"win-1", "tab-1", "term-a", "right"}, runner.args[ghosttyNeighborScript])

	runner.scripts[ghosttyNeighborScript] = "\n"
	found, err = term.FindNeighbor(context.Background(), from, SplitUp)
	require.NoError(t, err)
	assert.Nil(t, found)
	_, err = term.FindNeighbor(context.Background(), Pane{ID: "term-a", Tab: "no-separator"}, SplitUp)
	assert.Error(t, err)

	require.NoError(t, term.SendText(context.Background(), "term-b", "look at\nthis"))
	assert.Equal(t, []string{"term-b", "look at\nthis"}, runner.args[ghosttySendScript])
	require.NoError(t, term.Focus(context.Background(), "term-b"))
	assert.Equal(t, []string{"term-b"}, runner.args[ghosttyFocusScript])

	denied := ghosttyTerm(&osascriptRunner{})
	err = denied.Focus(context.Background(), "term-b")
	assert.ErrorContains(t, err, "controlling Ghostty failed")
	assert.ErrorContains(t, err, "Automation permission")
}
