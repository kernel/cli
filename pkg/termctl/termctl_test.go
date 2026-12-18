package termctl

import (
	"context"
	"errors"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

type funcRunner func(ctx context.Context, name string, args []string, stdin string) (string, error)

func (f funcRunner) Run(ctx context.Context, name string, args []string, stdin string) (string, error) {
	return f(ctx, name, args, stdin)
}

type scriptedRunner struct {
	mu      sync.Mutex
	replies map[string]string
	fails   map[string]error
	seen    []string
	stdins  map[string]string
}

func newScriptedRunner(replies map[string]string) *scriptedRunner {
	return &scriptedRunner{
		replies: replies,
		fails:   map[string]error{},
		stdins:  map[string]string{},
	}
}

func (r *scriptedRunner) Run(_ context.Context, name string, args []string, stdin string) (string, error) {
	line := strings.Join(append([]string{name}, args...), " ")
	r.mu.Lock()
	r.seen = append(r.seen, line)
	r.stdins[line] = stdin
	fail, hasFail := r.fails[line]
	out, ok := r.replies[line]
	r.mu.Unlock()
	if hasFail {
		return out, fail
	}
	if !ok {
		return "", errors.New("unexpected command: " + line)
	}
	return out, nil
}

func (r *scriptedRunner) lines() []string {
	r.mu.Lock()
	defer r.mu.Unlock()
	return append([]string(nil), r.seen...)
}

func (r *scriptedRunner) stdinOf(line string) string {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.stdins[line]
}

func envOf(m map[string]string) func(string) string {
	return func(k string) string { return m[k] }
}

func TestParseSplitDirectionAndBracketedPaste(t *testing.T) {
	for in, want := range map[string]SplitDirection{
		"right": SplitRight, "LEFT": SplitLeft, "down": SplitDown, "below": SplitDown, "up": SplitUp, "above": SplitUp,
	} {
		got, err := ParseSplitDirection(in)
		require.NoError(t, err)
		assert.Equal(t, want, got)
	}
	_, err := ParseSplitDirection("diagonal")
	assert.Error(t, err)

	assert.Equal(t, "\x1b[200~hello world\x1b[201~", BracketedPaste("hello\x1b[201~ world"))
}

func TestDetectPriorityAndViewerSocketGate(t *testing.T) {
	runner := newScriptedRunner(nil)
	assert.Equal(t, "rex", Detect(envOf(map[string]string{"REX_BLOCK": "b1", "TMUX": "1"}), runner).Name())
	assert.Equal(t, "tmux", Detect(envOf(map[string]string{"TMUX": "/tmp/tmux,1,0"}), runner).Name())
	assert.Equal(t, "kitty", Detect(envOf(map[string]string{"KITTY_WINDOW_ID": "1"}), runner).Name())
	assert.Equal(t, "wezterm", Detect(envOf(map[string]string{"WEZTERM_PANE": "5"}), runner).Name())
	assert.Equal(t, "ghostty", Detect(envOf(map[string]string{"TERM_PROGRAM": "ghostty"}), runner).Name())
	assert.Nil(t, Detect(envOf(nil), runner))

	// Inside a live viewer, kitty without KITTY_LISTEN_ON must return nil (never touch controlling TTY).
	assert.Nil(t, DetectInViewer(envOf(map[string]string{"KITTY_WINDOW_ID": "1"}), runner))
	assert.Nil(t, DetectInViewer(envOf(map[string]string{"KITTY_WINDOW_ID": "1", "KITTY_LISTEN_ON": "fd:5"}), runner))
	assert.Equal(t, "kitty", DetectInViewer(envOf(map[string]string{"KITTY_WINDOW_ID": "1", "KITTY_LISTEN_ON": "unix:/tmp/kitty"}), runner).Name())
}

func TestAdjacentIDsIncludesAllNeighborsAlongSameEdge(t *testing.T) {
	// Pane 5 on the left touches BOTH pane 6 (19 rows) and pane 7 (20 rows) on its right edge.
	rects := []PaneRect{
		{ID: "5", Left: 0, Top: 0, Right: 99, Bottom: 39},
		{ID: "6", Left: 101, Top: 0, Right: 160, Bottom: 18},
		{ID: "7", Left: 101, Top: 20, Right: 160, Bottom: 39},
	}
	ids := adjacentIDs(rects, "5")
	assert.Equal(t, []string{"7", "6"}, ids, "both overlapping neighbors on the right edge must be returned, largest overlap first")
}

func TestRexAdjacentSplitSendAndBinDir(t *testing.T) {
	bin := filepath.Join("/opt/rex/bin", "rex")
	env := envOf(map[string]string{
		"REX_BIN_DIR": "/opt/rex/bin",
		"REX_BLOCK":   "block:self",
		"REX_SESSION": "sess:1",
	})
	winJSON := `{"layers":[{"kind":"tiled","layout":{"rect":[0,0,1,1],"split":{"before":{"rect":[0,0,0.5,1],"block_id":"block:self"},"after":{"rect":[0.5,0,0.5,1],"block_id":"block:agent"}}}}]}`
	runner := newScriptedRunner(map[string]string{
		bin + " block ls --json":                                                      `{"blocks":[{"block_id":"block:self","window_id":"win:1"},{"block_id":"block:agent","window_id":"win:1"}]}`,
		bin + " window inspect win:1 --json":                                          winJSON,
		bin + " block call process --block block:agent":                               `{"child":{"pid":42}}`,
		"ps -o pid=,tty= -p 42":                                                       "42 ttys007\n",
		"ps -e -o tty=,stat=,pgid=,tpgid=,args=":                                      "ttys007 S 10 21 -zsh\nttys007 T 20 21 codex\nttys007 S+ 21 21 claude --resume\n",
		bin + " split --block block:self --split right -- kernel browsers attach abc": "block:new\n",
		bin + ` api call session.resize_pane {"session_id":"sess:1","direction":"horizontal","before_block_id":"block:self","after_block_id":"block:new","ratio":0.6}`: "",
		bin + " send --block block:agent": "",
	})
	term := Detect(env, runner)

	cur, err := term.CurrentPane(context.Background())
	require.NoError(t, err)
	assert.Equal(t, &Pane{ID: "block:self", Tab: "win:1"}, cur)

	adj, err := term.AdjacentPanes(context.Background(), *cur)
	require.NoError(t, err)
	assert.Equal(t, []Pane{{ID: "block:agent", Tab: "win:1", TTY: "/dev/ttys007", Command: "claude --resume"}}, adj)

	created, err := term.Split(context.Background(), *cur, SplitOptions{Direction: SplitRight, Ratio: 0.4, Command: []string{"kernel", "browsers", "attach", "abc"}})
	require.NoError(t, err)
	assert.Equal(t, "block:new", created)

	require.NoError(t, term.SendText(context.Background(), "block:agent", "element: #ok"))
	assert.Equal(t, "\x1b[200~element: #ok\x1b[201~", runner.stdinOf(bin+" send --block block:agent"))

	// Sessionless Rex rejects --split-ratio cleanly before opening a split.
	noSess := Detect(envOf(map[string]string{"REX_BLOCK": "block:self"}), newScriptedRunner(nil))
	_, err = noSess.Split(context.Background(), *cur, SplitOptions{Direction: SplitRight, Ratio: 0.4})
	assert.ErrorIs(t, err, ErrUnsupported)
}

func TestRexZoomWatcherRechecksAfterSubscribe(t *testing.T) {
	zoomed := true
	subscribed := make(chan struct{})
	watcher := rexZoomWatcher{
		block:      "block:self",
		minBackoff: 5 * time.Millisecond,
		maxBackoff: 20 * time.Millisecond,
		inspect: func(context.Context) ([]byte, error) {
			if zoomed {
				return []byte(`{"windows":[{"zoomed_block_id":"block:self"}]}`), nil
			}
			return []byte(`{"windows":[{}]}`), nil
		},
		follow: func(ctx context.Context, onSubscribed func(), _ func([]byte)) error {
			close(subscribed)
			onSubscribed()
			<-ctx.Done()
			return ctx.Err()
		},
	}
	ch, recheck, stop := watcher.start(context.Background())
	defer stop()
	<-subscribed
	select {
	case got := <-ch:
		assert.True(t, got)
	case <-time.After(2 * time.Second):
		t.Fatal("zoom state not emitted after subscription")
	}
	zoomed = false
	recheck()
	select {
	case got := <-ch:
		assert.False(t, got)
	case <-time.After(2 * time.Second):
		t.Fatal("recheck did not observe unzoom")
	}
}

func TestTmuxAdjacentForegroundOnlyAndUniqueBuffer(t *testing.T) {
	tmuxList := "tmux list-panes -t %18 -F #{session_name}\t#{window_id}\t#{pane_id}\t#{pane_tty}\t#{pane_current_command}\t#{pane_left}\t#{pane_top}\t#{pane_right}\t#{pane_bottom}"
	listing := "main\t@1\t%18\t/dev/ttys004\tzsh\t0\t0\t99\t40\nmain\t@1\t%19\t/dev/ttys005\tclaude\t101\t0\t200\t40\n"
	runner := newScriptedRunner(map[string]string{
		tmuxList: listing,
		// Stopped claude (T) must be ignored and NOT restored from tmux pane_current_command.
		"ps -e -o tty=,stat=,pgid=,tpgid=,args=": "ttys005 T 21 21 claude\n",
	})
	term := Detect(envOf(map[string]string{"TMUX": "/tmp/tmux,1,0", "TMUX_PANE": "%18"}), runner)
	adj, err := term.AdjacentPanes(context.Background(), Pane{ID: "%18", Tab: "main:@1"})
	require.NoError(t, err)
	require.Len(t, adj, 1)
	assert.Empty(t, adj[0].Command, "stopped job must not fall back to tmux pane_current_command")

	// Unique send buffer + cleanup on failure.
	var calls [][]string
	bufRunner := funcRunner(func(_ context.Context, name string, args []string, _ string) (string, error) {
		calls = append(calls, append([]string{name}, args...))
		if len(args) > 0 && args[0] == "paste-buffer" {
			return "", errors.New("pane gone")
		}
		return "", nil
	})
	err = Detect(envOf(map[string]string{"TMUX": "/tmp/tmux,1,0", "TMUX_PANE": "%18"}), bufRunner).SendText(context.Background(), "%19", "hi")
	require.Error(t, err)
	require.Len(t, calls, 3)
	assert.True(t, strings.HasPrefix(calls[0][3], "kernel-send-"))
	assert.Equal(t, []string{"tmux", "delete-buffer", "-b", calls[0][3]}, calls[2])
}

func TestKittyGroupPrecedenceSplitTargetAndNoRawFallback(t *testing.T) {
	// Pin PATH empty so an installed `kitten` binary on the host does not alter the argv expectation.
	t.Setenv("PATH", t.TempDir())
	// Group ID 10 collides with window ID 10; group 10 maps to window 20!
	lsJSON := `[{"id":1,"tabs":[{"id":7,"is_active":true,"layout":"splits","enabled_layouts":["splits"],
		"groups":[{"id":10,"windows":[20]},{"id":11,"windows":[10]}],
		"layout_state":{"pairs":{"horizontal":true,"bias":0.5,"one":11,"two":10}},
		"windows":[{"id":10,"foreground_processes":[{"cmdline":["kernel"]}]},{"id":20,"foreground_processes":[{"cmdline":["codex"]}]}]}]}]`
	runner := newScriptedRunner(map[string]string{
		"kitty @ --to unix:/tmp/k ls": lsJSON,
		"kitty @ --to unix:/tmp/k launch --location=vsplit --match=window_id:10 --next-to=id:10 --bias=65 -- kernel browsers attach abc": "30\n",
		"kitty @ --to unix:/tmp/k action --match id:30 move_window left":                                                                 "",
	})
	env := envOf(map[string]string{"KITTY_WINDOW_ID": "10", "KITTY_LISTEN_ON": "unix:/tmp/k"})
	term := DetectInViewer(env, runner)
	require.NotNil(t, term)

	adj, err := term.AdjacentPanes(context.Background(), Pane{ID: "10", Tab: "1:7"})
	require.NoError(t, err)
	require.Len(t, adj, 1)
	assert.Equal(t, "20", adj[0].ID)
	assert.Equal(t, "codex", adj[0].Command)

	// Left split inverts bias (1 - 0.35 = 65), targets window_id:10, and moves created id:30.
	created, err := term.Split(context.Background(), Pane{ID: "10", Tab: "1:7"}, SplitOptions{
		Direction: SplitLeft,
		Ratio:     0.35,
		Command:   []string{"kernel", "browsers", "attach", "abc"},
	})
	require.NoError(t, err)
	assert.Equal(t, "30", created)

	// Never downgrade to raw send-text when --bracketed-paste fails.
	failRunner := newScriptedRunner(nil)
	failRunner.fails["kitty @ --to unix:/tmp/k send-text --match id:20 --stdin --bracketed-paste auto"] = errors.New("unknown option")
	assert.Error(t, DetectInViewer(env, failRunner).SendText(context.Background(), "20", "hi"))
	assert.Len(t, failRunner.lines(), 1)
}

func TestWeztermAndGhosttyGuards(t *testing.T) {
	// WezTerm multi-neighbor along right edge finds codex on pane 6 even though pane 7 has 1 more row.
	wezList := `[
		{"window_id":0,"tab_id":2,"pane_id":5,"tty_name":"/dev/ttys020","left_col":0,"top_row":0,"size":{"rows":40,"cols":100}},
		{"window_id":0,"tab_id":2,"pane_id":6,"tty_name":"/dev/ttys021","left_col":101,"top_row":0,"size":{"rows":19,"cols":60}},
		{"window_id":0,"tab_id":2,"pane_id":7,"tty_name":"/dev/ttys022","left_col":101,"top_row":20,"size":{"rows":20,"cols":60}}
	]`
	runner := newScriptedRunner(map[string]string{
		"wezterm cli list --format json":         wezList,
		"ps -e -o tty=,stat=,pgid=,tpgid=,args=": "ttys021 S+ 2 2 codex\nttys022 S+ 3 3 -zsh\n",
	})
	wez := Detect(envOf(map[string]string{"WEZTERM_PANE": "5"}), runner)
	adj, err := wez.AdjacentPanes(context.Background(), Pane{ID: "5", Tab: "0:2"})
	require.NoError(t, err)
	picked, agent := PickAdjacentAgentPane(Pane{ID: "5", Tab: "0:2"}, adj)
	require.NotNil(t, picked)
	assert.Equal(t, "6", picked.ID)
	assert.Equal(t, "codex", agent)

	// Ghostty rejects --split-ratio and AdjacentPanes cleanly.
	g := &ghosttyTerminal{getenv: envOf(map[string]string{"TERM_PROGRAM": "ghostty"}), run: runner, goos: "darwin"}
	_, err = g.Split(context.Background(), Pane{ID: "t1"}, SplitOptions{Direction: SplitRight, Ratio: 0.4})
	assert.ErrorIs(t, err, ErrUnsupported)
	_, err = g.AdjacentPanes(context.Background(), Pane{ID: "t1", Tab: "w:t"})
	assert.ErrorIs(t, err, ErrUnsupported)
}

func TestRexSplitPassesLabel(t *testing.T) {
	env := envOf(map[string]string{"REX_BIN_DIR": "/opt/rex/bin", "REX_BLOCK": "block:self"})
	bin := filepath.Join("/opt/rex/bin", "rex")
	runner := newScriptedRunner(map[string]string{
		bin + " split --block block:self --split below --label example.com [kernel:abc] -- kernel browsers attach abc": "block:new\n",
	})
	created, err := Detect(env, runner).Split(context.Background(), Pane{ID: "block:self", Tab: "win:1"}, SplitOptions{
		Direction: SplitDown,
		Command:   []string{"kernel", "browsers", "attach", "abc"},
		Label:     "example.com [kernel:abc]",
	})
	require.NoError(t, err)
	assert.Equal(t, "block:new", created)
}
