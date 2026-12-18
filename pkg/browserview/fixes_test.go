package browserview

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"regexp"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/coder/websocket"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// runViewer starts Run against cdpURL with test I/O; mod customizes Options.
func runViewer(t *testing.T, ctx context.Context, cdpURL string, mod func(*Options)) *viewerHarness {
	t.Helper()
	inR, inW, err := os.Pipe()
	require.NoError(t, err)
	t.Cleanup(func() {
		_ = inR.Close()
		_ = inW.Close()
	})
	t.Setenv("TMUX", "")
	t.Setenv("TERM", "xterm-256color")
	h := &viewerHarness{inR: inR, inW: inW, out: &syncBuffer{}, errCh: make(chan error, 1)}
	notTTY := false
	isRex := true
	opts := Options{
		SessionID: "ses_fixes",
		CDPURL:    cdpURL,
		Renderer:  RendererKitty,
		Stdin:     inR,
		Stdout:    h.out,
		IsTTY:     &notTTY,
		IsRex:     &isRex,
		SizeFunc:  func() TermSize { return TermSize{Cols: 80, Rows: 24, PixelW: 800, PixelH: 480} },
	}
	if mod != nil {
		mod(&opts)
	}
	go func() { h.errCh <- Run(ctx, opts) }()
	return h
}

func (h *viewerHarness) quit(t *testing.T) {
	t.Helper()
	_, err := h.inW.Write([]byte{0x1d, 'q'})
	require.NoError(t, err)
	select {
	case err := <-h.errCh:
		require.NoError(t, err)
	case <-time.After(3 * time.Second):
		t.Fatal("viewer did not exit on Ctrl+] q")
	}
}

var osc7501State = regexp.MustCompile(`\x1b\]7501;state=([a-z]+)`)

func lastOSC7501State(out string) string {
	m := osc7501State.FindAllStringSubmatch(out, -1)
	if len(m) == 0 {
		return ""
	}
	return m[len(m)-1][1]
}

func TestFitViewportResizesRealDisplayAndLearnsChromeHeight(t *testing.T) {
	srv := newFlakyCDPServer(t, 0)
	const realChromeH = 80 // differs from defaultDisplayChromeHeight so the viewer must learn it

	var mu sync.Mutex
	var resizes [][2]int
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	h := runViewer(t, ctx, srv.wsURL(), func(o *Options) {
		o.FitViewport = true
		o.ResizeViewport = func(_ context.Context, w, hgt int) error {
			mu.Lock()
			resizes = append(resizes, [2]int{w, hgt})
			mu.Unlock()
			srv.setLayout(w, hgt-realChromeH)
			return nil
		}
	})

	require.Eventually(t, func() bool { return srv.screencasts.Load() >= 1 }, 2*time.Second, 10*time.Millisecond)
	h.quit(t)

	mu.Lock()
	defer mu.Unlock()
	// 800x480 pane minus the 1-row (20px) status bar = 800x460 page area.
	require.Equal(t, [][2]int{
		{800, 460 + defaultDisplayChromeHeight}, // first guess
		{800, 460 + realChromeH},                // corrected once after measuring the page
	}, resizes)
	assert.False(t, srv.sawMethod("Emulation.setDeviceMetricsOverride"))
}

func TestFitViewportWithoutResizerLetterboxes(t *testing.T) {
	srv := newFlakyCDPServer(t, 0)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	h := runViewer(t, ctx, srv.wsURL(), func(o *Options) { o.FitViewport = true })
	require.Eventually(t, func() bool { return srv.screencasts.Load() >= 1 }, 2*time.Second, 10*time.Millisecond)
	h.quit(t)
	assert.False(t, srv.sawMethod("Emulation.setDeviceMetricsOverride"))
}

func TestSubframeLoadingDoesNotFlipPageStatus(t *testing.T) {
	c := &CDPClient{mailbox: newCDPMailbox(), done: make(chan struct{})}
	c.setSession("s1", "main-target")

	params := func(frameID string) json.RawMessage {
		b, _ := json.Marshal(map[string]any{"frameId": frameID})
		return b
	}
	c.handleEvent(cdpEnvelope{Method: "Page.frameStartedLoading", SessionID: "s1", Params: params("iframe-1")})
	c.handleEvent(cdpEnvelope{Method: "Page.frameStoppedLoading", SessionID: "s1", Params: params("iframe-1")})
	_, ok, _ := c.PopEvent()
	require.False(t, ok, "iframe loads must not change loading state")

	c.handleEvent(cdpEnvelope{Method: "Page.frameStartedLoading", SessionID: "s1", Params: params("main-target")})
	ev, ok, _ := c.PopEvent()
	require.True(t, ok)
	require.NotNil(t, ev.Loading)
	assert.True(t, *ev.Loading)

	c.handleEvent(cdpEnvelope{Method: "Page.frameStoppedLoading", SessionID: "s1", Params: params("main-target")})
	ev, ok, _ = c.PopEvent()
	require.True(t, ok)
	require.NotNil(t, ev.Loading)
	assert.False(t, *ev.Loading)
}

func TestCoalesceMouseMoves(t *testing.T) {
	move := func(x int) InputEvent {
		return InputEvent{Kind: EventMouse, MouseAction: "mouseMoved", X: x}
	}
	press := InputEvent{Kind: EventMouse, MouseAction: "mousePressed", X: 9}
	key := InputEvent{Kind: EventKey, Key: "a"}

	got := coalesceMouseMoves([]InputEvent{move(1), move(2), move(3), press, move(4), key, move(5), move(6)})
	require.Len(t, got, 5)
	assert.Equal(t, 3, got[0].X)
	assert.Equal(t, "mousePressed", got[1].MouseAction)
	assert.Equal(t, 4, got[2].X)
	assert.Equal(t, EventKey, got[3].Kind)
	assert.Equal(t, 6, got[4].X)
}

// slowProbeCDPServer answers requests concurrently, delays visibility probes, and marks only the
// last page target visible, like a remote browser whose active tab is last in getTargets.
func slowProbeCDPServer(t *testing.T, tabs int, probeDelay time.Duration) (*httptest.Server, *[]string, *sync.Mutex) {
	t.Helper()
	var mu sync.Mutex
	var methods []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		conn, err := websocket.Accept(w, r, nil)
		if err != nil {
			return
		}
		defer conn.Close(websocket.StatusNormalClosure, "")
		var writeMu sync.Mutex
		reply := func(id int64, res any) {
			b, _ := json.Marshal(map[string]any{"id": id, "result": res})
			writeMu.Lock()
			_ = conn.Write(r.Context(), websocket.MessageText, b)
			writeMu.Unlock()
		}
		for {
			_, data, err := conn.Read(r.Context())
			if err != nil {
				return
			}
			var req struct {
				ID        int64          `json:"id"`
				Method    string         `json:"method"`
				SessionID string         `json:"sessionId"`
				Params    map[string]any `json:"params"`
			}
			_ = json.Unmarshal(data, &req)
			mu.Lock()
			methods = append(methods, req.Method)
			mu.Unlock()
			go func() {
				switch req.Method {
				case "Target.getTargets":
					infos := make([]map[string]any, 0, tabs)
					for i := 1; i <= tabs; i++ {
						infos = append(infos, map[string]any{"targetId": fmt.Sprintf("t%d", i), "type": "page", "url": fmt.Sprintf("https://example.com/%d", i)})
					}
					reply(req.ID, map[string]any{"targetInfos": infos})
				case "Target.attachToTarget":
					reply(req.ID, map[string]any{"sessionId": "s-" + req.Params["targetId"].(string)})
				case "Runtime.evaluate":
					time.Sleep(probeDelay)
					reply(req.ID, map[string]any{"result": map[string]any{"value": req.SessionID == fmt.Sprintf("s-t%d", tabs)}})
				default:
					reply(req.ID, map[string]any{})
				}
			}()
		}
	}))
	t.Cleanup(srv.Close)
	return srv, &methods, &mu
}

func TestAttachProbesTabsInParallel(t *testing.T) {
	const tabs = 6
	const probeDelay = 300 * time.Millisecond
	srv, _, _ := slowProbeCDPServer(t, tabs, probeDelay)

	// Serial probing would need tabs*probeDelay (1.8s); the reattach budget is rpcTimeout.
	ctx, cancel := context.WithTimeout(context.Background(), 2*probeDelay+400*time.Millisecond)
	defer cancel()
	start := time.Now()
	c, err := DialCDP(ctx, "ws"+strings.TrimPrefix(srv.URL, "http"), nil)
	require.NoError(t, err)
	defer c.Close()
	assert.Less(t, time.Since(start), time.Duration(tabs)*probeDelay)
	sess, target := c.CurrentSession()
	assert.Equal(t, fmt.Sprintf("s-t%d", tabs), sess)
	assert.Equal(t, fmt.Sprintf("t%d", tabs), target)
}

func TestCommitPreparedPageActivatesTarget(t *testing.T) {
	srv, methods, mu := slowProbeCDPServer(t, 2, 0)
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	c, err := DialCDP(ctx, "ws"+strings.TrimPrefix(srv.URL, "http"), nil)
	require.NoError(t, err)
	defer c.Close()

	prep, err := c.PrepareNextPage(ctx)
	require.NoError(t, err)
	require.NotNil(t, prep)
	require.True(t, c.CommitPreparedPage(ctx, prep))

	mu.Lock()
	defer mu.Unlock()
	assert.Contains(t, *methods, "Target.activateTarget")
}

func TestReconnectLookupHasDeadline(t *testing.T) {
	shortenReconnectBackoff(t)
	srv := newFlakyCDPServer(t, 1)

	deadlines := make(chan bool, 4)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	h := runViewer(t, ctx, srv.wsURL(), func(o *Options) {
		o.Reconnect = func(rctx context.Context) (string, error) {
			_, ok := rctx.Deadline()
			select {
			case deadlines <- ok:
			default:
			}
			return "", nil
		}
	})
	select {
	case ok := <-deadlines:
		assert.True(t, ok, "Reconnect must run with a deadline")
	case <-time.After(3 * time.Second):
		t.Fatal("Reconnect was not called")
	}
	h.quit(t)
}

func TestPausedReconnectReturnsToIdle(t *testing.T) {
	shortenReconnectBackoff(t)
	srv := newFlakyCDPServer(t, 0)

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	h := runViewer(t, ctx, srv.wsURL(), func(o *Options) {
		o.Reconnect = func(context.Context) (string, error) { return "", nil }
	})
	require.Eventually(t, func() bool { return srv.screencasts.Load() >= 1 }, 2*time.Second, 10*time.Millisecond)

	_, err := h.inW.Write([]byte{0x1d, 'p'})
	require.NoError(t, err)
	require.Eventually(t, func() bool { return strings.Contains(h.out.String(), "| paused |") }, 2*time.Second, 10*time.Millisecond)

	srv.dropNow <- struct{}{}
	require.Eventually(t, func() bool { return srv.conns.Load() >= 2 }, 3*time.Second, 10*time.Millisecond)
	require.Eventually(t, func() bool {
		out := h.out.String()
		return strings.Contains(out, "| reconnecting") && lastOSC7501State(out) == "idle" &&
			strings.LastIndex(out, "| paused |") > strings.LastIndex(out, "| reconnecting")
	}, 3*time.Second, 10*time.Millisecond, "reconnecting while paused must clear the working state")
	h.quit(t)
}

func TestURLEditModeEndsOnDisconnect(t *testing.T) {
	shortenReconnectBackoff(t)
	srv := newFlakyCDPServer(t, 0)

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	h := runViewer(t, ctx, srv.wsURL(), func(o *Options) {
		// Stay disconnected after the drop.
		o.Reconnect = func(context.Context) (string, error) { return "ws://127.0.0.1:1/unreachable", nil }
	})
	require.Eventually(t, func() bool { return srv.screencasts.Load() >= 1 }, 2*time.Second, 10*time.Millisecond)

	_, err := h.inW.Write([]byte{0x1d, 'l'})
	require.NoError(t, err)
	require.Eventually(t, func() bool { return strings.Contains(h.out.String(), " URL: ") }, 2*time.Second, 10*time.Millisecond)

	srv.dropNow <- struct{}{}
	require.Eventually(t, func() bool { return strings.Contains(h.out.String(), "| reconnecting") }, 3*time.Second, 10*time.Millisecond)

	// Ctrl+] q must detach instead of being typed into the URL bar.
	h.quit(t)
}

func TestBackForwardCacheRestoreDoesNotStickLoading(t *testing.T) {
	c := &CDPClient{mailbox: newCDPMailbox(), done: make(chan struct{})}
	c.setSession("s1", "main-target")
	raw := func(v any) json.RawMessage {
		b, _ := json.Marshal(v)
		return b
	}
	// Chrome's real order for a bfcache restore: started, stopped, then frameNavigated (no load event).
	c.handleEvent(cdpEnvelope{Method: "Page.frameStartedLoading", SessionID: "s1", Params: raw(map[string]any{"frameId": "main-target"})})
	c.handleEvent(cdpEnvelope{Method: "Page.frameStoppedLoading", SessionID: "s1", Params: raw(map[string]any{"frameId": "main-target"})})
	c.handleEvent(cdpEnvelope{Method: "Page.frameNavigated", SessionID: "s1", Params: raw(map[string]any{
		"frame": map[string]any{"id": "main-target", "url": "https://example.com/"},
		"type":  "BackForwardCacheRestore",
	})})

	var last *bool
	var sawURL bool
	for {
		ev, ok, _ := c.PopEvent()
		if !ok {
			break
		}
		if ev.Loading != nil {
			last = ev.Loading
		}
		if ev.URL == "https://example.com/" {
			sawURL = true
		}
	}
	require.True(t, sawURL, "restore must still report the URL")
	require.NotNil(t, last)
	assert.False(t, *last, "loading must end false after a bfcache restore")
}

func TestPageLoadWhilePausedKeepsPausedStatus(t *testing.T) {
	srv := newFlakyCDPServer(t, 0)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	h := runViewer(t, ctx, srv.wsURL(), nil)
	require.Eventually(t, func() bool { return srv.screencasts.Load() >= 1 }, 2*time.Second, 10*time.Millisecond)

	_, err := h.inW.Write([]byte{0x1d, 'p'})
	require.NoError(t, err)
	require.Eventually(t, func() bool { return strings.Contains(h.out.String(), "| paused |") }, 2*time.Second, 10*time.Millisecond)

	idleBefore := strings.Count(h.out.String(), "\x1b]7501;state=idle")
	for _, method := range []string{"Page.frameStartedLoading", "Page.frameStoppedLoading"} {
		ev, _ := json.Marshal(map[string]any{"method": method, "sessionId": "s1", "params": map[string]any{"frameId": "t1"}})
		srv.push <- ev
	}
	// Rex still learns the page settled (started/stopped may be coalesced into the final state)...
	require.Eventually(t, func() bool {
		out := h.out.String()
		return strings.Count(out, "\x1b]7501;state=idle") > idleBefore && lastOSC7501State(out) == "idle"
	}, 3*time.Second, 10*time.Millisecond)
	// ...but the status bar keeps saying paused.
	out := h.out.String()
	assert.Greater(t, strings.LastIndex(out, "| paused |"), strings.LastIndex(out, "| live |"))
	assert.Greater(t, strings.LastIndex(out, "| paused |"), strings.LastIndex(out, "| loading |"))
	h.quit(t)
}
