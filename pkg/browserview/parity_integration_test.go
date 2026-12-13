package browserview

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"image"
	"image/color"
	"image/jpeg"
	"image/png"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/coder/websocket"
	"github.com/kernel/cli/pkg/termctl"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

type mockGrabTerminal struct {
	mu       sync.Mutex
	sentTo   string
	sentText string
	sentCh   chan struct{}
}

func (m *mockGrabTerminal) Name() string { return "rex" }
func (m *mockGrabTerminal) CurrentPane(context.Context) (*termctl.Pane, error) {
	return &termctl.Pane{ID: "block:browser", Tab: "win:1"}, nil
}
func (m *mockGrabTerminal) AdjacentPanes(context.Context, termctl.Pane) ([]termctl.Pane, error) {
	return []termctl.Pane{
		{ID: "block:claude", Tab: "win:1", TTY: "/dev/ttys001", Command: "node /opt/homebrew/bin/claude"},
	}, nil
}
func (m *mockGrabTerminal) Split(context.Context, termctl.Pane, termctl.SplitOptions) (string, error) {
	return "", nil
}
func (m *mockGrabTerminal) SendText(_ context.Context, paneID, text string) error {
	m.mu.Lock()
	m.sentTo = paneID
	m.sentText = text
	m.mu.Unlock()
	select {
	case m.sentCh <- struct{}{}:
	default:
	}
	return nil
}

func makeSolidJPEG(t *testing.T, w, h int, bg color.RGBA, patch *image.Rectangle, patchColor color.RGBA) []byte {
	t.Helper()
	img := image.NewRGBA(image.Rect(0, 0, w, h))
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			c := bg
			if patch != nil && image.Pt(x, y).In(*patch) {
				c = patchColor
			}
			img.SetRGBA(x, y, c)
		}
	}
	var buf bytes.Buffer
	require.NoError(t, jpeg.Encode(&buf, img, &jpeg.Options{Quality: 95}))
	return buf.Bytes()
}

func makeSmallPNG(t *testing.T, w, h int) []byte {
	t.Helper()
	img := image.NewRGBA(image.Rect(0, 0, w, h))
	var buf bytes.Buffer
	require.NoError(t, png.Encode(&buf, img))
	return buf.Bytes()
}

func TestViewerParityEndToEnd(t *testing.T) {
	t.Setenv("TMUX", "")
	t.Setenv("TERM", "xterm-rex")
	t.Setenv("KERNEL_BROWSER_TILES", "on")
	t.Setenv("KERNEL_BROWSER_TILE_PX", "256")

	bg := color.RGBA{R: 20, G: 30, B: 40, A: 255}
	patchRect := image.Rect(0, 0, 64, 64)
	f1 := base64.StdEncoding.EncodeToString(makeSolidJPEG(t, 640, 480, bg, nil, bg))
	f2 := base64.StdEncoding.EncodeToString(makeSolidJPEG(t, 640, 480, bg, &patchRect, color.RGBA{R: 240, G: 40, B: 40, A: 255}))
	shotB64 := base64.StdEncoding.EncodeToString(makeSmallPNG(t, 40, 20))

	var mu sync.Mutex
	var grabStarted bool
	var pickCount int
	var grabMouseDispatched int
	grabStartCh := make(chan struct{}, 1)
	var wsConn *websocket.Conn
	var wsMu sync.Mutex

	sendEvent := func(method string, params any) {
		wsMu.Lock()
		c := wsConn
		wsMu.Unlock()
		if c == nil {
			return
		}
		b, _ := json.Marshal(map[string]any{
			"method":    method,
			"sessionId": "s1",
			"params":    params,
		})
		_ = c.Write(context.Background(), websocket.MessageText, b)
	}

	pickedJSON, _ := json.Marshal(map[string]any{
		"selector":  "#buy-btn",
		"tag":       "button",
		"id":        "buy-btn",
		"text":      "Buy Now",
		"outerHTML": `<button id="buy-btn">Buy Now</button>`,
		"url":       "https://example.com/shop",
		"pageTitle": "Shop",
		"rect":      map[string]any{"x": 10, "y": 20, "width": 80, "height": 30},
	})

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		conn, err := websocket.Accept(w, r, nil)
		if err != nil {
			return
		}
		defer conn.Close(websocket.StatusNormalClosure, "")
		wsMu.Lock()
		wsConn = conn
		wsMu.Unlock()

		for {
			_, data, err := conn.Read(r.Context())
			if err != nil {
				return
			}
			var req struct {
				ID     int64          `json:"id"`
				Method string         `json:"method"`
				Params map[string]any `json:"params"`
			}
			_ = json.Unmarshal(data, &req)
			var res any = map[string]any{}
			switch req.Method {
			case "Target.getTargets":
				res = map[string]any{"targetInfos": []map[string]any{{"targetId": "t1", "type": "page", "url": "https://example.com"}}}
			case "Target.attachToTarget":
				res = map[string]any{"sessionId": "s1"}
			case "Page.createIsolatedWorld":
				res = map[string]any{"executionContextId": 99}
			case "Page.getLayoutMetrics":
				res = map[string]any{"cssVisualViewport": map[string]any{"clientWidth": 640, "clientHeight": 480}}
			case "Page.captureScreenshot":
				res = map[string]any{"data": shotB64}
			case "Input.dispatchMouseEvent":
				mu.Lock()
				if grabStarted {
					grabMouseDispatched++
				}
				mu.Unlock()
			case "Runtime.evaluate":
				expr, _ := req.Params["expression"].(string)
				switch {
				case strings.Contains(expr, "o.pick("):
					mu.Lock()
					pickCount++
					mu.Unlock()
					res = map[string]any{"result": map[string]any{"value": string(pickedJSON)}}
				case strings.Contains(expr, "window.__kernelGrabOwners ="):
					mu.Lock()
					grabStarted = true
					mu.Unlock()
					res = map[string]any{"result": map[string]any{"value": "active"}}
					select {
					case grabStartCh <- struct{}{}:
					default:
					}
				}
			}
			b, _ := json.Marshal(map[string]any{"id": req.ID, "result": res})
			wsMu.Lock()
			_ = conn.Write(r.Context(), websocket.MessageText, b)
			wsMu.Unlock()
			if req.Method == "Page.startScreencast" {
				sendEvent("Page.screencastFrame", map[string]any{
					"data":      f1,
					"sessionId": 1,
					"metadata":  map[string]any{"deviceWidth": 640, "deviceHeight": 480},
				})
			}
		}
	}))
	defer srv.Close()

	inR, inW, err := os.Pipe()
	require.NoError(t, err)
	defer inR.Close()
	defer inW.Close()

	zoomCh := make(chan bool, 2)
	termMock := &mockGrabTerminal{sentCh: make(chan struct{}, 1)}
	grabDir := t.TempDir()
	var outBuf syncBuffer
	notTTY := false
	isRex := true

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	errCh := make(chan error, 1)
	go func() {
		errCh <- Run(ctx, Options{
			SessionID:    "ses_parity",
			CDPURL:       "ws" + strings.TrimPrefix(srv.URL, "http"),
			FPS:          30,
			Renderer:     RendererKitty,
			Stdin:        inR,
			Stdout:       &outBuf,
			IsTTY:        &notTTY,
			IsRex:        &isRex,
			GrabTerminal: termMock,
			GrabDir:      grabDir,
			WatchZoom: func(context.Context) (<-chan bool, func(), func()) {
				return zoomCh, func() {}, func() {}
			},
			SizeFunc: func() TermSize { return TermSize{Cols: 80, Rows: 31, PixelW: 640, PixelH: 496} },
		})
	}()

	// 1. Initial full frame paints (image ID 1).
	require.Eventually(t, func() bool {
		return strings.Contains(outBuf.String(), "\x1b_Ga=T,f=24,s=640,v=480,o=z,t=d,i=1,p=1")
	}, 2*time.Second, 10*time.Millisecond)

	// 2. Small top-left change emits a dirty tile (image ID >= 100000).
	time.Sleep(50 * time.Millisecond)
	sendEvent("Page.screencastFrame", map[string]any{
		"data":      f2,
		"sessionId": 2,
		"metadata":  map[string]any{"deviceWidth": 640, "deviceHeight": 480},
	})
	require.Eventually(t, func() bool {
		return strings.Contains(outBuf.String(), "i=100000,p=1")
	}, 2*time.Second, 10*time.Millisecond)

	// 3. OSC 22 real mouse cursor event from isolated world (ctx 99); spoofed main world (ctx 1) ignored.
	sendEvent("Runtime.bindingCalled", map[string]any{
		"name":               cursorBindingName,
		"payload":            "grab",
		"executionContextId": 1,
	})
	sendEvent("Runtime.bindingCalled", map[string]any{
		"name":               cursorBindingName,
		"payload":            "pointer",
		"executionContextId": 99,
	})
	require.Eventually(t, func() bool {
		return strings.Contains(outBuf.String(), "\x1b]22;pointer\x1b\\")
	}, 2*time.Second, 10*time.Millisecond)
	assert.NotContains(t, outBuf.String(), "\x1b]22;grab\x1b\\", "spoofed main-world cursor binding must be ignored")

	// 4. Rex zoom event updates chrome bar so trailing 6 cells are reserved (spaces).
	beforeZoom := len(outBuf.String())
	zoomCh <- true
	require.Eventually(t, func() bool {
		return strings.Contains(outBuf.String()[beforeZoom:], "      \x1b[0m")
	}, 2*time.Second, 10*time.Millisecond)

	// 5. Ctrl+] g triggers Go-intercepted grab. Wait for first delivery (which changes
	// --no-chrome layout when row 1 collapses on completion), then send an identical second
	// click within doubleClickMaxGap — proves A44 terminal-coord suppression across layout shift!
	_, err = inW.Write([]byte{0x1d, 'g'})
	require.NoError(t, err)
	select {
	case <-grabStartCh:
	case <-ctx.Done():
		t.Fatal("timed out waiting for grab start")
	}

	// Coalesced double-click in one stdin chunk.
	_, err = inW.Write([]byte("\x1b[<0;120;120M\x1b[<0;120;120m\x1b[<0;120;120M\x1b[<0;120;120m"))
	require.NoError(t, err)
	select {
	case <-termMock.sentCh:
	case <-ctx.Done():
		t.Fatal("timed out waiting for grab delivery")
	}
	// Wait briefly for grabDoneCh to update status/layout, then send an identical terminal
	// click pair inside doubleClickMaxGap (must still be suppressed even if row 1 shifted!).
	time.Sleep(30 * time.Millisecond)
	_, err = inW.Write([]byte("\x1b[<0;120;120M\x1b[<0;120;120m"))
	require.NoError(t, err)

	// Detach cleanly; verify exactly 1 pick, zero real mouse clicks leaked during grab,
	// OSC 22 restore, and tile delete.
	_, err = inW.Write([]byte{0x1d, 'q'})
	require.NoError(t, err)
	select {
	case runErr := <-errCh:
		require.NoError(t, runErr)
	case <-ctx.Done():
		t.Fatal("timed out waiting for viewer exit")
	}

	mu.Lock()
	assert.Equal(t, 1, pickCount, "double-click must produce exactly one grab pick")
	assert.Zero(t, grabMouseDispatched, "grab mode must swallow full pick/double-click gestures without dispatching real mouse events")
	mu.Unlock()

	termMock.mu.Lock()
	assert.Equal(t, "block:claude", termMock.sentTo)
	assert.Contains(t, termMock.sentText, "#buy-btn")
	assert.Contains(t, termMock.sentText, grabDir)
	assert.NotContains(t, termMock.sentText, "\n")
	termMock.mu.Unlock()

	out := outBuf.String()
	assert.Contains(t, out, "\x1b]22;text\x1b\\", "must restore cursor shape on exit")
	assert.Contains(t, out, "\x1b_Ga=d,d=I,i=100000,q=2\x1b\\", "must delete active tile IDs on exit")
}

func TestLateReplyFilterStripsSplitRepliesPreservesUserInput(t *testing.T) {
	now := time.Now()
	f := newLateReplyFilter(true, now)

	// 1. Split immediately after the opening ESC byte (A23).
	got1 := f.Filter([]byte("hi\x1b"), now.Add(5*time.Millisecond))
	assert.Equal(t, []byte("hi"), got1)
	assert.Equal(t, now.Add(5*time.Millisecond).Add(loneEscFlushDelay), f.NextDeadline())

	// 2. Rest of XTVERSION + late DECRQM 1016 + split ST (`ESC P > | rex ESC` + `\`).
	got2 := f.Filter([]byte("P>|rex 0.1.0\x1b\\\x1b[?1016;2$y\x1bP>|rex\x1b"), now.Add(15*time.Millisecond))
	assert.Empty(t, got2)
	// Pending DCS prefix waits for the full filter deadline, NOT 25ms.
	assert.Equal(t, now.Add(1500*time.Millisecond), f.NextDeadline())

	// Completing the split ST strips the whole DCS cleanly and passes trailing "!".
	got3 := f.Filter([]byte("\\!"), now.Add(20*time.Millisecond))
	assert.Equal(t, []byte("!"), got3)
	assert.True(t, f.NextDeadline().IsZero())

	// 3. Genuine lone ESC held by the filter flushes at 25ms with its original arrival time.
	escAt := now.Add(30 * time.Millisecond)
	assert.Empty(t, f.Filter([]byte("\x1b"), escAt))
	flushed, arrivedAt := f.Flush(escAt.Add(loneEscFlushDelay))
	assert.Equal(t, []byte("\x1b"), flushed)
	assert.Equal(t, escAt, arrivedAt)

	// 4. Incomplete DCS with no subsequent read flushes at the 1.5s expiry.
	assert.Empty(t, f.Filter([]byte("\x1bP>|partial"), now.Add(100*time.Millisecond)))
	none, _ := f.Flush(now.Add(200 * time.Millisecond))
	assert.Empty(t, none)
	tail, _ := f.Flush(now.Add(1500 * time.Millisecond))
	assert.Equal(t, []byte("\x1bP>|partial"), tail)
}

func TestGrabNavigationDuringRecheckCancelsBeforeSendText(t *testing.T) {
	// Prove A43 through production startAsyncGrabDelivery: navigation arriving DURING the
	// second AdjacentPanes recheck synchronously cancels docCtx so SendText NEVER runs and
	// zero OSC 52 clipboard fallback is emitted!
	cdp := &CDPClient{
		docGen:         map[string]uint64{"s1": 1},
		docTokenCtx:    make(map[string]context.Context),
		docTokenCancel: make(map[string]context.CancelFunc),
		isolatedCtxID:  make(map[string]int),
	}
	docGen, docCtx, ok := cdp.liveDocState("s1")
	require.True(t, ok)

	navTerm := &navDuringRecheckTerm{
		onSecondAdjacent: func() {
			cdp.bumpDocGen("s1")
		},
	}
	v := &viewer{
		ctx:        context.Background(),
		cdp:        cdp,
		grabTerm:   navTerm,
		grabDoneCh: make(chan grabResultMsg, 2),
		opts:       Options{Stdout: io.Discard},
	}
	v.startAsyncGrabDelivery(GrabbedElement{
		Selector: "#buy",
		URL:      "https://example.com",
	}, "s1", docGen, docCtx)

	select {
	case res := <-v.grabDoneCh:
		assert.Equal(t, "live", res.status)
		assert.Empty(t, res.clipboardMsg, "stale delivery must not emit OSC 52 fallback")
	case <-time.After(3 * time.Second):
		t.Fatal("timed out waiting for startAsyncGrabDelivery outcome")
	}
	assert.Empty(t, navTerm.sentTo, "navigation during second AdjacentPanes must prevent SendText")
}

type navDuringRecheckTerm struct {
	calls            int
	onSecondAdjacent func()
	sentTo           string
}

func (n *navDuringRecheckTerm) Name() string { return "rex" }
func (n *navDuringRecheckTerm) CurrentPane(context.Context) (*termctl.Pane, error) {
	return &termctl.Pane{ID: "p1", Tab: "t1"}, nil
}
func (n *navDuringRecheckTerm) AdjacentPanes(context.Context, termctl.Pane) ([]termctl.Pane, error) {
	n.calls++
	if n.calls == 2 && n.onSecondAdjacent != nil {
		n.onSecondAdjacent()
	}
	return []termctl.Pane{{ID: "p2", Tab: "t1", TTY: "/dev/ttys001", Command: "claude"}}, nil
}
func (n *navDuringRecheckTerm) Split(context.Context, termctl.Pane, termctl.SplitOptions) (string, error) {
	return "", nil
}
func (n *navDuringRecheckTerm) SendText(_ context.Context, paneID, _ string) error {
	n.sentTo = paneID
	return nil
}

func TestGrabReleaseOutsideImageAndPausedGating(t *testing.T) {
	// Prove A53: releasing a grab press outside the image (row 1) clears grabSwallowButton,
	// a right-up does NOT clear a pending left-up, and an unrelated press clears the gesture.
	v := &viewer{
		ctx:               context.Background(),
		layout:            ComputeLayout(TermSize{Cols: 80, Rows: 24, PixelW: 640, PixelH: 384}, 640, 368, 1),
		grabSwallowButton: "left",
	}
	// Right release must NOT consume left swallow.
	v.handleMouse(InputEvent{
		Kind:        EventMouse,
		MouseAction: "mouseReleased",
		MouseButton: "right",
		X:           10,
		Y:           1,
	}, time.Now())
	assert.Equal(t, "left", v.grabSwallowButton)

	// Matching left release over row 1 (outside image area) clears grabSwallowButton.
	v.handleMouse(InputEvent{
		Kind:        EventMouse,
		MouseAction: "mouseReleased",
		MouseButton: "left",
		X:           10,
		Y:           1,
	}, time.Now())
	assert.Empty(t, v.grabSwallowButton, "out-of-image matching release must clear pending grabSwallowButton")

	// Lost left-up followed by unrelated press clears entire gesture.
	v.grabSwallowButton = "left"
	v.grabSuppressUntil = time.Now().Add(time.Second)
	v.grabSuppressX, v.grabSuppressY = 10, 10
	v.handleMouse(InputEvent{
		Kind:        EventMouse,
		MouseAction: "mousePressed",
		MouseButton: "left",
		X:           50,
		Y:           1,
	}, time.Now())
	assert.Empty(t, v.grabSwallowButton)
	assert.True(t, v.grabSuppressUntil.IsZero())

	// Prove A54: paused or awaitingDocFrame blocks Ctrl+] g.
	v.paused = true
	v.lastImg = image.NewRGBA(image.Rect(0, 0, 16, 16))
	v.handleCommand('g')
	assert.False(t, v.grabActive)
	assert.Equal(t, "unpause to grab", v.statusText)

	v.paused = false
	v.awaitingDocFrame = true
	v.handleCommand('g')
	assert.False(t, v.grabActive)
	assert.Equal(t, "wait for page paint", v.statusText)
}

func TestNativeScrollDeduplicationAndGrabGate(t *testing.T) {
	// Prove A18:
	// 1) blocked during grabActive/paused (both native and flushHeldSGRWheel),
	// 2) native-first vertical followed 10ms later by horizontal SGR passes horizontal through,
	// 3) SGR fallback timer flush followed by matching native event does NOT double-scroll.
	var mu sync.Mutex
	var wheelEvents []struct{ dx, dy float64 }

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		conn, err := websocket.Accept(w, r, nil)
		if err != nil {
			return
		}
		defer conn.Close(websocket.StatusNormalClosure, "")
		for {
			_, data, err := conn.Read(r.Context())
			if err != nil {
				return
			}
			var req struct {
				ID     int64          `json:"id"`
				Method string         `json:"method"`
				Params map[string]any `json:"params"`
			}
			_ = json.Unmarshal(data, &req)
			var res any = map[string]any{}
			switch req.Method {
			case "Target.getTargets":
				res = map[string]any{"targetInfos": []map[string]any{{"targetId": "t1", "type": "page", "url": "https://example.com"}}}
			case "Target.attachToTarget":
				res = map[string]any{"sessionId": "s1"}
			case "Input.dispatchMouseEvent":
				if req.Params["type"] == "mouseWheel" {
					dx, _ := req.Params["deltaX"].(float64)
					dy, _ := req.Params["deltaY"].(float64)
					mu.Lock()
					wheelEvents = append(wheelEvents, struct{ dx, dy float64 }{dx, dy})
					mu.Unlock()
				}
			}
			if req.ID != 0 {
				b, _ := json.Marshal(map[string]any{"id": req.ID, "result": res})
				_ = conn.Write(r.Context(), websocket.MessageText, b)
			}
		}
	}))
	defer srv.Close()

	cdp, err := DialCDP(context.Background(), "ws"+strings.TrimPrefix(srv.URL, "http"), nil)
	require.NoError(t, err)
	defer cdp.Close()

	v := &viewer{
		ctx:           context.Background(),
		cdp:           cdp,
		connected:     true,
		focused:       true,
		hasMousePos:   true,
		lastMouseAt:   time.Now(),
		lastMouseX:    100,
		lastMouseY:    100,
		layout:        ComputeLayout(TermSize{Cols: 80, Rows: 24, PixelW: 640, PixelH: 384}, 640, 368, 1),
		sgrWheelTimer: stoppedTimer(),
		nativeEvents:  make(chan NativeInputEvent),
	}

	// 1. Both native and held SGR flush are blocked while grabActive OR paused is true.
	v.grabActive = true
	v.handleNativeEvent(NativeInputEvent{Kind: NativeScroll, Precise: true, DeltaY: -20})
	v.wheelY.held = &pendingSGRWheel{ev: InputEvent{Kind: EventMouse, MouseAction: "mouseWheel", DeltaY: 120}, bx: 100, by: 100}
	v.flushHeldSGRWheel()
	v.grabActive = false

	v.paused = true
	v.handleNativeEvent(NativeInputEvent{Kind: NativeScroll, Precise: true, DeltaY: -20})
	v.wheelY.held = &pendingSGRWheel{ev: InputEvent{Kind: EventMouse, MouseAction: "mouseWheel", DeltaY: 120}, bx: 100, by: 100}
	v.flushHeldSGRWheel()
	v.paused = false

	// 2. SGR +120 X then +120 Y within 35ms -> vertical native +20 cancels ONLY Y, preserving X
	// so the real sgrWheelTimer flushes X (+120) cleanly!
	v.handleMouse(InputEvent{Kind: EventMouse, MouseAction: "mouseWheel", DeltaX: 120, X: 10, Y: 10}, time.Now())
	v.handleMouse(InputEvent{Kind: EventMouse, MouseAction: "mouseWheel", DeltaY: 120, X: 10, Y: 10}, time.Now())
	v.handleNativeEvent(NativeInputEvent{Kind: NativeScroll, Precise: true, DeltaY: -20})
	assert.Nil(t, v.wheelY.held, "matching vertical native must cancel held Y")
	require.NotNil(t, v.wheelX.held, "vertical native must NOT drop held X")

	select {
	case <-v.sgrWheelTimer.C:
		v.flushHeldSGRWheel()
	case <-time.After(200 * time.Millisecond):
		t.Fatal("sgrWheelTimer did not fire for preserved X hold")
	}

	// 3. After X fallback fired (+120) AND a brand-new held Y arrives, a delayed matching
	// native X (-120 AppKit -> +120 CDP) must STILL be deduplicated independently of wheelY.held!
	v.handleMouse(InputEvent{Kind: EventMouse, MouseAction: "mouseWheel", DeltaY: -60, X: 10, Y: 10}, time.Now())
	require.NotNil(t, v.wheelY.held)
	v.handleNativeEvent(NativeInputEvent{Kind: NativeScroll, Precise: true, DeltaX: -120})
	// Flush held Y (-60) via real timer so wheelY.lastSGRDelta = -60.
	select {
	case <-v.sgrWheelTimer.C:
		v.flushHeldSGRWheel()
	case <-time.After(200 * time.Millisecond):
		t.Fatal("sgrWheelTimer did not fire for held Y")
	}

	// 4. Same-axis reversal (A18): Y -60 just fell back, new opposite-direction Y +120 is held,
	// then delayed native Y -60 (+60 AppKit -> -60 CDP) arrives matching the previous fallback:
	// it must reconcile ONLY the fallback (returning 0) and leave the newer Y +120 hold untouched!
	v.wheelY.lastNativeAt = [2]time.Time{}
	v.handleMouse(InputEvent{Kind: EventMouse, MouseAction: "mouseWheel", DeltaY: 120, X: 10, Y: 10}, time.Now())
	require.NotNil(t, v.wheelY.held)
	v.handleNativeEvent(NativeInputEvent{Kind: NativeScroll, Precise: true, DeltaY: 60})
	require.NotNil(t, v.wheelY.held, "matching previous fallback must leave newer opposite-sign hold untouched")
	select {
	case <-v.sgrWheelTimer.C:
		v.flushHeldSGRWheel()
	case <-time.After(200 * time.Millisecond):
		t.Fatal("sgrWheelTimer did not fire for preserved reversal hold")
	}

	// Flush pending async send by calling a round-trip RPC.
	_ = cdp.Reload(context.Background())

	mu.Lock()
	defer mu.Unlock()
	require.Len(t, wheelEvents, 4)
	assert.Equal(t, 20.0, wheelEvents[0].dy)
	assert.Equal(t, 120.0, wheelEvents[1].dx)
	assert.Equal(t, -60.0, wheelEvents[2].dy)
	assert.Equal(t, 120.0, wheelEvents[3].dy)
}

func TestGrabDoubleClickAcrossNoChromeLayoutShiftAndNavigation(t *testing.T) {
	// Prove A44 across BOTH a NoChrome row-1 collapse AND a navigation + confirmed fresh paint
	// between the two identical terminal click pairs: still 1 pick and 0 browser clicks!
	t.Setenv("TMUX", "")
	t.Setenv("TERM", "xterm-256color")

	f1 := base64.StdEncoding.EncodeToString(makeSolidJPEG(t, 640, 480, color.RGBA{R: 30, G: 40, B: 50, A: 255}, nil, color.RGBA{}))
	f2 := base64.StdEncoding.EncodeToString(makeSolidJPEG(t, 624, 464, color.RGBA{R: 90, G: 20, B: 10, A: 255}, nil, color.RGBA{}))
	shotB64 := base64.StdEncoding.EncodeToString(makeSmallPNG(t, 64, 32))
	pickedJSON, _ := json.Marshal(map[string]any{
		"selector":  "#buy-btn",
		"tag":       "button",
		"text":      "Buy",
		"outerHTML": `<button id="buy-btn">Buy</button>`,
		"url":       "https://example.com",
		"rect":      map[string]any{"x": 10, "y": 20, "width": 80, "height": 30},
	})

	var mu sync.Mutex
	var pickCount, dispatchedClicks int
	grabStartCh := make(chan struct{}, 1)
	var wsConn *websocket.Conn
	var wsMu sync.Mutex

	sendEvent := func(method string, params any) {
		wsMu.Lock()
		c := wsConn
		wsMu.Unlock()
		if c == nil {
			return
		}
		b, _ := json.Marshal(map[string]any{"method": method, "sessionId": "s1", "params": params})
		_ = c.Write(context.Background(), websocket.MessageText, b)
	}

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		conn, err := websocket.Accept(w, r, nil)
		if err != nil {
			return
		}
		defer conn.Close(websocket.StatusNormalClosure, "")
		wsMu.Lock()
		wsConn = conn
		wsMu.Unlock()
		for {
			_, data, err := conn.Read(r.Context())
			if err != nil {
				return
			}
			var req struct {
				ID     int64          `json:"id"`
				Method string         `json:"method"`
				Params map[string]any `json:"params"`
			}
			_ = json.Unmarshal(data, &req)
			var res any = map[string]any{}
			switch req.Method {
			case "Target.getTargets":
				res = map[string]any{"targetInfos": []map[string]any{{"targetId": "t1", "type": "page", "url": "https://example.com"}}}
			case "Target.attachToTarget":
				res = map[string]any{"sessionId": "s1"}
			case "Page.createIsolatedWorld":
				res = map[string]any{"executionContextId": 99}
			case "Page.captureScreenshot":
				res = map[string]any{"data": shotB64}
			case "Input.dispatchMouseEvent":
				if req.Params["type"] == "mousePressed" || req.Params["type"] == "mouseReleased" {
					mu.Lock()
					dispatchedClicks++
					mu.Unlock()
				}
			case "Runtime.evaluate":
				expr, _ := req.Params["expression"].(string)
				switch {
				case strings.Contains(expr, "o.pick("):
					mu.Lock()
					pickCount++
					mu.Unlock()
					res = map[string]any{"result": map[string]any{"value": string(pickedJSON)}}
				case strings.Contains(expr, "window.__kernelGrabOwners ="):
					res = map[string]any{"result": map[string]any{"value": "active"}}
					select {
					case grabStartCh <- struct{}{}:
					default:
					}
				}
			}
			if req.ID != 0 {
				b, _ := json.Marshal(map[string]any{"id": req.ID, "result": res})
				_ = conn.Write(r.Context(), websocket.MessageText, b)
			}
			if req.Method == "Page.startScreencast" {
				go func() {
					sendEvent("Page.screencastFrame", map[string]any{
						"data":      f1,
						"sessionId": 1,
						"metadata":  map[string]any{"deviceWidth": 640, "deviceHeight": 480},
					})
				}()
			}
		}
	}))
	defer srv.Close()

	inR, inW, err := os.Pipe()
	require.NoError(t, err)
	defer inR.Close()
	defer inW.Close()

	var outBuf syncBuffer
	notTTY := false
	isRex := true
	termMock := &mockGrabTerminal{sentCh: make(chan struct{}, 2)}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	errCh := make(chan error, 1)
	go func() {
		errCh <- Run(ctx, Options{
			SessionID:    "ses_nochrome",
			CDPURL:       "ws" + strings.TrimPrefix(srv.URL, "http"),
			FPS:          60,
			Renderer:     RendererKitty,
			NoChrome:     true,
			Stdin:        inR,
			Stdout:       &outBuf,
			IsTTY:        &notTTY,
			IsRex:        &isRex,
			GrabTerminal: termMock,
			GrabDir:      t.TempDir(),
			SizeFunc:     func() TermSize { return TermSize{Cols: 80, Rows: 31, PixelW: 640, PixelH: 496} },
		})
	}()

	require.Eventually(t, func() bool {
		return strings.Contains(outBuf.String(), "\x1b[1;1H\x1b_Ga=T")
	}, 2*time.Second, 10*time.Millisecond)

	// Arm grab -> row 1 appears under NoChrome=true.
	_, err = inW.Write([]byte{0x1d, 'g'})
	require.NoError(t, err)
	select {
	case <-grabStartCh:
	case <-ctx.Done():
		t.Fatal("timed out waiting for grab start")
	}

	// Wait for NoChrome row-1 collapse after grabDoneCh BEFORE emitting navigation, then
	// emit Page.frameNavigated + distinct 624x464 frame B and wait for s=624,v=464 on row 1!
	beforeCollapseLen := len(outBuf.String())
	_, err = inW.Write([]byte("\x1b[<0;120;120M\x1b[<0;120;120m"))
	require.NoError(t, err)
	select {
	case <-termMock.sentCh:
	case <-ctx.Done():
		t.Fatal("timed out waiting for grab delivery")
	}
	require.Eventually(t, func() bool {
		s := outBuf.String()
		return len(s) > beforeCollapseLen && strings.Contains(s[beforeCollapseLen:], "\x1b[1;1H\x1b_Ga=T")
	}, 2*time.Second, 5*time.Millisecond)

	beforeNavLen := len(outBuf.String())
	sendEvent("Page.frameNavigated", map[string]any{
		"frame": map[string]any{"url": "https://example.com/page-b"},
	})
	time.Sleep(25 * time.Millisecond)
	sendEvent("Page.screencastFrame", map[string]any{
		"data":      f2,
		"sessionId": 2,
		"metadata":  map[string]any{"deviceWidth": 624, "deviceHeight": 464},
	})
	// Distinct 624x464 placement proves frame B painted (not cached A).
	require.Eventually(t, func() bool {
		s := outBuf.String()
		return len(s) > beforeNavLen && strings.Contains(s[beforeNavLen:], "s=624,v=464")
	}, 2*time.Second, 5*time.Millisecond)

	// Identical second click pair within doubleClickMaxGap must STILL be suppressed on page B.
	_, err = inW.Write([]byte("\x1b[<0;120;120M\x1b[<0;120;120m"))
	require.NoError(t, err)

	_, err = inW.Write([]byte{0x1d, 'q'})
	require.NoError(t, err)
	select {
	case runErr := <-errCh:
		require.NoError(t, runErr)
	case <-ctx.Done():
		t.Fatal("timed out waiting for viewer exit")
	}

	mu.Lock()
	assert.Equal(t, 1, pickCount)
	assert.Zero(t, dispatchedClicks, "second click after NoChrome layout shift + navigation must be suppressed")
	mu.Unlock()
}

func TestGrabStartErrorAfterMidRPCNavigationBlocksQueuedClick(t *testing.T) {
	// Prove A54 + A58: Ctrl+] g + in-image click (120,120) in one stdin chunk where
	// Page.frameNavigated arrives during StartGrab and Runtime.evaluate returns a
	// destroyed-context error must arm awaitingDocFrame AND record the swallowed gesture so:
	// (a) the queued click never dispatches,
	// (b) after confirmed frame B paints, a same-position repeat at (120,120) still gets 0 dispatches,
	// (c) a subsequent unrelated deliberate pair at (240,200) dispatches both press and release!
	t.Setenv("TMUX", "")
	t.Setenv("TERM", "xterm-256color")

	f1 := base64.StdEncoding.EncodeToString(makeSolidJPEG(t, 640, 480, color.RGBA{R: 30, G: 40, B: 50, A: 255}, nil, color.RGBA{}))
	f2 := base64.StdEncoding.EncodeToString(makeSolidJPEG(t, 624, 464, color.RGBA{R: 90, G: 20, B: 10, A: 255}, nil, color.RGBA{}))
	var mu sync.Mutex
	var events []string
	evalDoneCh := make(chan struct{}, 1)
	deliberateDone := make(chan struct{}, 1)
	var wsConn *websocket.Conn
	var wsMu sync.Mutex

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		conn, err := websocket.Accept(w, r, nil)
		if err != nil {
			return
		}
		defer conn.Close(websocket.StatusNormalClosure, "")
		wsMu.Lock()
		wsConn = conn
		wsMu.Unlock()
		for {
			_, data, err := conn.Read(r.Context())
			if err != nil {
				return
			}
			var req struct {
				ID     int64          `json:"id"`
				Method string         `json:"method"`
				Params map[string]any `json:"params"`
			}
			_ = json.Unmarshal(data, &req)
			switch req.Method {
			case "Target.getTargets":
				b, _ := json.Marshal(map[string]any{"id": req.ID, "result": map[string]any{
					"targetInfos": []map[string]any{{"targetId": "t1", "type": "page", "url": "https://example.com/a"}},
				}})
				_ = conn.Write(r.Context(), websocket.MessageText, b)
			case "Target.attachToTarget":
				b, _ := json.Marshal(map[string]any{"id": req.ID, "result": map[string]any{"sessionId": "s1"}})
				_ = conn.Write(r.Context(), websocket.MessageText, b)
			case "Page.createIsolatedWorld":
				b, _ := json.Marshal(map[string]any{"id": req.ID, "result": map[string]any{"executionContextId": 99}})
				_ = conn.Write(r.Context(), websocket.MessageText, b)
			case "Input.dispatchMouseEvent":
				typ, _ := req.Params["type"].(string)
				if typ == "mousePressed" || typ == "mouseReleased" {
					mu.Lock()
					events = append(events, typ)
					n := len(events)
					mu.Unlock()
					if n >= 2 {
						select {
						case deliberateDone <- struct{}{}:
						default:
						}
					}
				}
				if req.ID != 0 {
					b, _ := json.Marshal(map[string]any{"id": req.ID, "result": map[string]any{}})
					_ = conn.Write(r.Context(), websocket.MessageText, b)
				}
			case "Runtime.evaluate":
				expr, _ := req.Params["expression"].(string)
				if strings.Contains(expr, "window.__kernelGrabOwners =") {
					// Emit Page.frameNavigated BEFORE returning a destroyed-context error!
					nav, _ := json.Marshal(map[string]any{
						"method":    "Page.frameNavigated",
						"sessionId": "s1",
						"params":    map[string]any{"frame": map[string]any{"url": "https://example.com/b"}},
					})
					_ = conn.Write(r.Context(), websocket.MessageText, nav)
					errResp, _ := json.Marshal(map[string]any{
						"id":    req.ID,
						"error": map[string]any{"code": -32000, "message": "Cannot find context with specified id"},
					})
					_ = conn.Write(r.Context(), websocket.MessageText, errResp)
					select {
					case evalDoneCh <- struct{}{}:
					default:
					}
				} else if req.ID != 0 {
					b, _ := json.Marshal(map[string]any{"id": req.ID, "result": map[string]any{}})
					_ = conn.Write(r.Context(), websocket.MessageText, b)
				}
			default:
				if req.ID != 0 {
					b, _ := json.Marshal(map[string]any{"id": req.ID, "result": map[string]any{}})
					_ = conn.Write(r.Context(), websocket.MessageText, b)
				}
				if req.Method == "Page.startScreencast" {
					go func() {
						ev, _ := json.Marshal(map[string]any{
							"method":    "Page.screencastFrame",
							"sessionId": "s1",
							"params": map[string]any{
								"data":      f1,
								"sessionId": 1,
								"metadata":  map[string]any{"deviceWidth": 640, "deviceHeight": 480},
							},
						})
						_ = conn.Write(context.Background(), websocket.MessageText, ev)
					}()
				}
			}
		}
	}))
	defer srv.Close()

	inR, inW, err := os.Pipe()
	require.NoError(t, err)
	defer inR.Close()
	defer inW.Close()

	var outBuf syncBuffer
	notTTY := false
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	errCh := make(chan error, 1)
	go func() {
		errCh <- Run(ctx, Options{
			SessionID: "ses_nav_err",
			CDPURL:    "ws" + strings.TrimPrefix(srv.URL, "http"),
			FPS:       60,
			Renderer:  RendererKitty,
			Stdin:     inR,
			Stdout:    &outBuf,
			IsTTY:     &notTTY,
			SizeFunc:  func() TermSize { return TermSize{Cols: 80, Rows: 31, PixelW: 640, PixelH: 496} },
		})
	}()

	require.Eventually(t, func() bool {
		return strings.Contains(outBuf.String(), "\x1b_Ga=T")
	}, 2*time.Second, 10*time.Millisecond)

	// 1. Send Ctrl+] g + in-image pixel click (120,120) in ONE stdin chunk!
	_, err = inW.Write(append([]byte{0x1d, 'g'}, []byte("\x1b[<0;120;120M\x1b[<0;120;120m")...))
	require.NoError(t, err)
	select {
	case <-evalDoneCh:
	case <-ctx.Done():
		t.Fatal("timed out waiting for StartGrab eval error")
	}

	// 2. Paint distinct frame B (624x464) and confirm it renders.
	beforeBLen := len(outBuf.String())
	time.Sleep(20 * time.Millisecond)
	wsMu.Lock()
	c := wsConn
	wsMu.Unlock()
	require.NotNil(t, c)
	evB, _ := json.Marshal(map[string]any{
		"method":    "Page.screencastFrame",
		"sessionId": "s1",
		"params": map[string]any{
			"data":      f2,
			"sessionId": 2,
			"metadata":  map[string]any{"deviceWidth": 624, "deviceHeight": 464},
		},
	})
	require.NoError(t, c.Write(context.Background(), websocket.MessageText, evB))
	require.Eventually(t, func() bool {
		s := outBuf.String()
		return len(s) > beforeBLen && strings.Contains(s[beforeBLen:], "s=624,v=464")
	}, 2*time.Second, 5*time.Millisecond)

	// 3. Same-position repeat at (120,120) within doubleClickMaxGap must still be suppressed (0 dispatches)!
	_, err = inW.Write([]byte("\x1b[<0;120;120M\x1b[<0;120;120m"))
	require.NoError(t, err)
	time.Sleep(25 * time.Millisecond)
	mu.Lock()
	assert.Empty(t, events, "same-position repeat after navigation-interrupted arm must be suppressed")
	mu.Unlock()

	// 4. An unrelated deliberate click at (240,200) must dispatch both press and release!
	_, err = inW.Write([]byte("\x1b[<0;240;200M\x1b[<0;240;200m"))
	require.NoError(t, err)
	select {
	case <-deliberateDone:
	case <-ctx.Done():
		t.Fatal("timed out waiting for deliberate click on page B")
	}

	_, err = inW.Write([]byte{0x1d, 'q'})
	require.NoError(t, err)
	select {
	case runErr := <-errCh:
		require.NoError(t, runErr)
	case <-ctx.Done():
		t.Fatal("timed out waiting for viewer exit")
	}

	mu.Lock()
	assert.Equal(t, []string{"mousePressed", "mouseReleased"}, events)
	mu.Unlock()
}

func TestStartGrabDetachBetweenReplyAndPublish(t *testing.T) {
	// Prove A56: if Target.detachedFromTarget arrives before StartGrab finishes publishing,
	// StartGrab fails without recreating docGen, leaving DocGen == 0 and grabSession == "".
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		conn, err := websocket.Accept(w, r, nil)
		if err != nil {
			return
		}
		defer conn.Close(websocket.StatusNormalClosure, "")
		for {
			_, data, err := conn.Read(r.Context())
			if err != nil {
				return
			}
			var req struct {
				ID     int64          `json:"id"`
				Method string         `json:"method"`
				Params map[string]any `json:"params"`
			}
			_ = json.Unmarshal(data, &req)
			var res any = map[string]any{}
			switch req.Method {
			case "Target.getTargets":
				res = map[string]any{"targetInfos": []map[string]any{{"targetId": "t1", "type": "page", "url": "https://example.com"}}}
			case "Target.attachToTarget":
				res = map[string]any{"sessionId": "s1"}
			case "Page.createIsolatedWorld":
				res = map[string]any{"executionContextId": 99}
			case "Runtime.evaluate":
				expr, _ := req.Params["expression"].(string)
				if strings.Contains(expr, "window.__kernelGrabOwners =") {
					// Send Target.detachedFromTarget immediately before returning "active".
					det, _ := json.Marshal(map[string]any{
						"method": "Target.detachedFromTarget",
						"params": map[string]any{"sessionId": "s1", "targetId": "t1"},
					})
					_ = conn.Write(r.Context(), websocket.MessageText, det)
					res = map[string]any{"result": map[string]any{"value": "active"}}
				}
			}
			if req.ID != 0 {
				b, _ := json.Marshal(map[string]any{"id": req.ID, "result": res})
				_ = conn.Write(r.Context(), websocket.MessageText, b)
			}
		}
	}))
	defer srv.Close()

	cdp, err := DialCDP(context.Background(), "ws"+strings.TrimPrefix(srv.URL, "http"), nil)
	require.NoError(t, err)
	defer cdp.Close()

	// Seed active document generation explicitly as the first frame does.
	cdp.worldMu.Lock()
	cdp.docGen["s1"] = 1
	cdp.worldMu.Unlock()
	_, _, _, err = cdp.StartGrab(context.Background())
	require.Error(t, err)
	assert.Zero(t, cdp.DocGen("s1"), "retired session must keep DocGen==0")
	cdp.worldMu.RLock()
	assert.Empty(t, cdp.grabSession)
	cdp.worldMu.RUnlock()
}

func TestNativeZoomQueuedDiscardedOnPause(t *testing.T) {
	// Prove A57: two magnifications queued while first scale RPC is held until after entering
	// pause must discard the second queued magnification so only 1 scale RPC is sent!
	var mu sync.Mutex
	var scaleCalls int
	firstEntered := make(chan struct{}, 1)
	releaseFirst := make(chan struct{})

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		conn, err := websocket.Accept(w, r, nil)
		if err != nil {
			return
		}
		defer conn.Close(websocket.StatusNormalClosure, "")
		for {
			_, data, err := conn.Read(r.Context())
			if err != nil {
				return
			}
			var req struct {
				ID     int64          `json:"id"`
				Method string         `json:"method"`
				Params map[string]any `json:"params"`
			}
			_ = json.Unmarshal(data, &req)
			var res any = map[string]any{}
			switch req.Method {
			case "Target.getTargets":
				res = map[string]any{"targetInfos": []map[string]any{{"targetId": "t1", "type": "page", "url": "https://example.com"}}}
			case "Target.attachToTarget":
				res = map[string]any{"sessionId": "s1"}
			case "Emulation.setPageScaleFactor":
				mu.Lock()
				scaleCalls++
				n := scaleCalls
				mu.Unlock()
				if n == 1 {
					go func(id int64) {
						select {
						case firstEntered <- struct{}{}:
						default:
						}
						<-releaseFirst
						b, _ := json.Marshal(map[string]any{"id": id, "result": map[string]any{}})
						_ = conn.Write(r.Context(), websocket.MessageText, b)
					}(req.ID)
					continue
				}
			}
			if req.ID != 0 {
				b, _ := json.Marshal(map[string]any{"id": req.ID, "result": res})
				_ = conn.Write(r.Context(), websocket.MessageText, b)
			}
		}
	}))
	defer srv.Close()

	cdp, err := DialCDP(context.Background(), "ws"+strings.TrimPrefix(srv.URL, "http"), nil)
	require.NoError(t, err)
	defer cdp.Close()

	v := &viewer{
		ctx:               context.Background(),
		opts:              Options{Stdout: io.Discard},
		cdp:               cdp,
		parser:            NewInputParser(false),
		connected:         true,
		focused:           true,
		hasMousePos:       true,
		lastMouseAt:       time.Now(),
		pageScale:         1.0,
		pendingZoomFactor: 1.0,
		zoomDoneCh:        make(chan zoomResultMsg, 2),
		frameTimer:        stoppedTimer(),
	}

	// Queue first + second magnification while first RPC is in flight.
	v.handleNativeEvent(NativeInputEvent{Kind: NativeZoom, Magnification: 0.2})
	select {
	case <-firstEntered:
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for first scale RPC")
	}
	v.handleNativeEvent(NativeInputEvent{Kind: NativeZoom, Magnification: 0.2})

	// Enter pause before first RPC returns, then release first RPC and process zoomDoneCh.
	v.handleCommand('p')
	assert.True(t, v.paused)
	close(releaseFirst)

	var zres zoomResultMsg
	select {
	case zres = <-v.zoomDoneCh:
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for zoomDoneCh")
	}
	v.zoomInFlight = false
	if zres.gen == v.tabGen && zres.err == nil {
		v.pageScale = zres.scale
	}
	v.flushPendingZoom()

	// Ensure no second RPC starts.
	assert.False(t, v.zoomInFlight)
	mu.Lock()
	assert.Equal(t, 1, scaleCalls, "queued pinch zoom must be discarded on pause")
	mu.Unlock()
}

func TestGrabFailedArmDiscardsQueuedClickAllowsLaterClick(t *testing.T) {
	// Prove A58: Ctrl+] g + in-image click (120,120) in one chunk where Page.createIsolatedWorld
	// fails (no navigation) discards the queued click, while a later deliberate click dispatches!
	t.Setenv("TMUX", "")
	t.Setenv("TERM", "xterm-256color")

	f1 := base64.StdEncoding.EncodeToString(makeSolidJPEG(t, 640, 480, color.RGBA{R: 30, G: 40, B: 50, A: 255}, nil, color.RGBA{}))
	var mu sync.Mutex
	var events []string
	worldFailed := make(chan struct{}, 2)
	secondClickDone := make(chan struct{}, 1)

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		conn, err := websocket.Accept(w, r, nil)
		if err != nil {
			return
		}
		defer conn.Close(websocket.StatusNormalClosure, "")
		for {
			_, data, err := conn.Read(r.Context())
			if err != nil {
				return
			}
			var req struct {
				ID     int64          `json:"id"`
				Method string         `json:"method"`
				Params map[string]any `json:"params"`
			}
			_ = json.Unmarshal(data, &req)
			switch req.Method {
			case "Target.getTargets":
				b, _ := json.Marshal(map[string]any{"id": req.ID, "result": map[string]any{
					"targetInfos": []map[string]any{{"targetId": "t1", "type": "page", "url": "https://example.com"}},
				}})
				_ = conn.Write(r.Context(), websocket.MessageText, b)
			case "Target.attachToTarget":
				b, _ := json.Marshal(map[string]any{"id": req.ID, "result": map[string]any{"sessionId": "s1"}})
				_ = conn.Write(r.Context(), websocket.MessageText, b)
			case "Page.createIsolatedWorld":
				errResp, _ := json.Marshal(map[string]any{
					"id":    req.ID,
					"error": map[string]any{"code": -32000, "message": "isolated world denied"},
				})
				_ = conn.Write(r.Context(), websocket.MessageText, errResp)
				select {
				case worldFailed <- struct{}{}:
				default:
				}
			case "Input.dispatchMouseEvent":
				typ, _ := req.Params["type"].(string)
				if typ == "mousePressed" || typ == "mouseReleased" {
					mu.Lock()
					events = append(events, typ)
					n := len(events)
					mu.Unlock()
					if n >= 2 {
						select {
						case secondClickDone <- struct{}{}:
						default:
						}
					}
				}
				if req.ID != 0 {
					b, _ := json.Marshal(map[string]any{"id": req.ID, "result": map[string]any{}})
					_ = conn.Write(r.Context(), websocket.MessageText, b)
				}
			default:
				if req.ID != 0 {
					b, _ := json.Marshal(map[string]any{"id": req.ID, "result": map[string]any{}})
					_ = conn.Write(r.Context(), websocket.MessageText, b)
				}
				if req.Method == "Page.startScreencast" {
					go func() {
						ev, _ := json.Marshal(map[string]any{
							"method":    "Page.screencastFrame",
							"sessionId": "s1",
							"params": map[string]any{
								"data":      f1,
								"sessionId": 1,
								"metadata":  map[string]any{"deviceWidth": 640, "deviceHeight": 480},
							},
						})
						_ = conn.Write(context.Background(), websocket.MessageText, ev)
					}()
				}
			}
		}
	}))
	defer srv.Close()

	inR, inW, err := os.Pipe()
	require.NoError(t, err)
	defer inR.Close()
	defer inW.Close()

	var outBuf syncBuffer
	notTTY := false
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	errCh := make(chan error, 1)
	go func() {
		errCh <- Run(ctx, Options{
			SessionID: "ses_fail_arm",
			CDPURL:    "ws" + strings.TrimPrefix(srv.URL, "http"),
			FPS:       30,
			Renderer:  RendererKitty,
			Stdin:     inR,
			Stdout:    &outBuf,
			IsTTY:     &notTTY,
			SizeFunc:  func() TermSize { return TermSize{Cols: 80, Rows: 31, PixelW: 640, PixelH: 496} },
		})
	}()

	require.Eventually(t, func() bool {
		return strings.Contains(outBuf.String(), "\x1b_Ga=T")
	}, 2*time.Second, 10*time.Millisecond)

	// Drain initial cursor-watcher isolated-world failure if sent.
	select {
	case <-worldFailed:
	default:
	}

	// 1. Send Ctrl+] g + click (120,120) in ONE chunk -> must produce ZERO mouse dispatches!
	_, err = inW.Write(append([]byte{0x1d, 'g'}, []byte("\x1b[<0;120;120M\x1b[<0;120;120m")...))
	require.NoError(t, err)
	require.Eventually(t, func() bool {
		return strings.Contains(outBuf.String(), "grab failed")
	}, 2*time.Second, 10*time.Millisecond)

	mu.Lock()
	assert.Empty(t, events, "queued click with failed grab arm must NOT dispatch to Chrome")
	mu.Unlock()

	// 2. A later deliberate click at a new position (240,200) must dispatch both press and release!
	time.Sleep(20 * time.Millisecond)
	_, err = inW.Write([]byte("\x1b[<0;240;200M\x1b[<0;240;200m"))
	require.NoError(t, err)
	select {
	case <-secondClickDone:
	case <-ctx.Done():
		t.Fatal("timed out waiting for later deliberate click")
	}

	_, err = inW.Write([]byte{0x1d, 'q'})
	require.NoError(t, err)
	select {
	case runErr := <-errCh:
		require.NoError(t, runErr)
	case <-ctx.Done():
		t.Fatal("timed out waiting for viewer exit")
	}

	mu.Lock()
	assert.Equal(t, []string{"mousePressed", "mouseReleased"}, events)
	mu.Unlock()
}

func TestStalePendingFrameCannotReopenDocGate(t *testing.T) {
	// Prove A54 directly without relying on select timing: an old throttled frame A2 (docGen=1)
	// cannot clear awaitingDocFrame once the CDP reader has advanced to docGen=2!
	cdp := &CDPClient{
		sessionID:      "s1",
		docGen:         map[string]uint64{"s1": 2},
		docTokenCtx:    make(map[string]context.Context),
		docTokenCancel: make(map[string]context.CancelFunc),
		isolatedCtxID:  make(map[string]int),
	}
	v := &viewer{
		opts:             Options{Stdout: io.Discard},
		cdp:              cdp,
		renderer:         RendererHalfblock,
		payloadWriter:    NewPayloadWriter(TransportInline, TmuxWrapper{}),
		layout:           ComputeLayout(TermSize{Cols: 40, Rows: 12, PixelW: 320, PixelH: 192}, 64, 48, 1),
		awaitingDocFrame: true,
		frameTimer:       stoppedTimer(),
	}
	raw := makeSolidJPEG(t, 64, 48, color.RGBA{R: 10, G: 20, B: 30, A: 255}, nil, color.RGBA{})

	// Stale frame from docGen=1 must be discarded without clearing awaitingDocFrame.
	require.NoError(t, v.paintScreencastFrame(&ScreencastFrame{Data: raw}, "s1", 1))
	assert.True(t, v.awaitingDocFrame, "stale pre-nav frame must NOT clear awaitingDocFrame")
	assert.Nil(t, v.lastImg)

	// Fresh frame from current docGen=2 paints and clears awaitingDocFrame.
	require.NoError(t, v.paintScreencastFrame(&ScreencastFrame{Data: raw}, "s1", 2))
	assert.False(t, v.awaitingDocFrame, "current-generation frame must clear awaitingDocFrame")
	assert.NotNil(t, v.lastImg)
}

func TestNativeScrollInHoldReversalZeroSumBalanced(t *testing.T) {
	// Prove A18: SGR Y +120 then -120 within the hold (net 0) before timer expiry, followed
	// by native Y +20 then -20 (and the reverse order) from completely clean state with NO
	// manual resets must emit ZERO zero-wheels and balanced net scroll!
	for _, tc := range []struct {
		name        string
		nativeFirst bool
		sgr1        float64
		sgr2        float64
		appKit1     float64 // negated to CDP
		appKit2     float64
		wantDeltas  []float64
	}{
		{name: "sgr_first_pos_then_neg", nativeFirst: false, sgr1: 120, sgr2: -120, appKit1: -20, appKit2: 20, wantDeltas: []float64{20, -20}},
		{name: "sgr_first_neg_then_pos", nativeFirst: false, sgr1: -120, sgr2: 120, appKit1: 20, appKit2: -20, wantDeltas: []float64{-20, 20}},
		{name: "native_first_pos_then_neg", nativeFirst: true, sgr1: 120, sgr2: -120, appKit1: -20, appKit2: 20, wantDeltas: []float64{20, -20}},
		{name: "native_first_neg_then_pos", nativeFirst: true, sgr1: -120, sgr2: 120, appKit1: 20, appKit2: -20, wantDeltas: []float64{-20, 20}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var mu sync.Mutex
			var got []float64
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				conn, err := websocket.Accept(w, r, nil)
				if err != nil {
					return
				}
				defer conn.Close(websocket.StatusNormalClosure, "")
				for {
					_, data, err := conn.Read(r.Context())
					if err != nil {
						return
					}
					var req struct {
						ID     int64          `json:"id"`
						Method string         `json:"method"`
						Params map[string]any `json:"params"`
					}
					_ = json.Unmarshal(data, &req)
					var res any = map[string]any{}
					switch req.Method {
					case "Target.getTargets":
						res = map[string]any{"targetInfos": []map[string]any{{"targetId": "t1", "type": "page", "url": "https://example.com"}}}
					case "Target.attachToTarget":
						res = map[string]any{"sessionId": "s1"}
					case "Input.dispatchMouseEvent":
						if req.Params["type"] == "mouseWheel" {
							dy, _ := req.Params["deltaY"].(float64)
							mu.Lock()
							got = append(got, dy)
							mu.Unlock()
						}
					}
					if req.ID != 0 {
						b, _ := json.Marshal(map[string]any{"id": req.ID, "result": res})
						_ = conn.Write(r.Context(), websocket.MessageText, b)
					}
				}
			}))
			defer srv.Close()

			cdp, err := DialCDP(context.Background(), "ws"+strings.TrimPrefix(srv.URL, "http"), nil)
			require.NoError(t, err)
			defer cdp.Close()

			v := &viewer{
				ctx:           context.Background(),
				cdp:           cdp,
				connected:     true,
				focused:       true,
				hasMousePos:   true,
				lastMouseAt:   time.Now(),
				lastMouseX:    100,
				lastMouseY:    100,
				layout:        ComputeLayout(TermSize{Cols: 80, Rows: 24, PixelW: 640, PixelH: 384}, 640, 368, 1),
				sgrWheelTimer: stoppedTimer(),
				nativeEvents:  make(chan NativeInputEvent),
			}

			if tc.nativeFirst {
				v.handleNativeEvent(NativeInputEvent{Kind: NativeScroll, Precise: true, DeltaY: tc.appKit1})
				v.handleNativeEvent(NativeInputEvent{Kind: NativeScroll, Precise: true, DeltaY: tc.appKit2})
				v.handleMouse(InputEvent{Kind: EventMouse, MouseAction: "mouseWheel", DeltaY: tc.sgr1, X: 10, Y: 10}, time.Now())
				v.handleMouse(InputEvent{Kind: EventMouse, MouseAction: "mouseWheel", DeltaY: tc.sgr2, X: 10, Y: 10}, time.Now())
			} else {
				v.handleMouse(InputEvent{Kind: EventMouse, MouseAction: "mouseWheel", DeltaY: tc.sgr1, X: 10, Y: 10}, time.Now())
				v.handleMouse(InputEvent{Kind: EventMouse, MouseAction: "mouseWheel", DeltaY: tc.sgr2, X: 10, Y: 10}, time.Now())
				v.handleNativeEvent(NativeInputEvent{Kind: NativeScroll, Precise: true, DeltaY: tc.appKit1})
				v.handleNativeEvent(NativeInputEvent{Kind: NativeScroll, Precise: true, DeltaY: tc.appKit2})
			}
			// Flush any surviving hold so an uncancelled SGR tick can never hide!
			v.flushHeldSGRWheel()
			assert.Nil(t, v.wheelY.held)
			_ = cdp.Reload(context.Background())

			mu.Lock()
			defer mu.Unlock()
			assert.Equal(t, tc.wantDeltas, got)
		})
	}
}

func TestCDPMailboxCloseWithPendingFrameAndPerSessionIsolation(t *testing.T) {
	m := newCDPMailbox()

	// Push frames for two sessions + Closed control event, then close mailbox.
	// Popping Closed must NEVER panic even though frames remain queued (A39),
	// and late session A must NEVER evict session B's frame (A41).
	assert.Nil(t, m.push(CDPEvent{SessionID: "sess-B", Frame: &ScreencastFrame{SessionID: 1}}))
	assert.Nil(t, m.push(CDPEvent{SessionID: "sess-A", Frame: &ScreencastFrame{SessionID: 2}}))
	assert.Nil(t, m.push(CDPEvent{Closed: context.Canceled}))
	m.close()

	ev1, ok1, closed1 := m.pop()
	require.True(t, ok1)
	assert.False(t, closed1)
	assert.Equal(t, context.Canceled, ev1.Closed)

	ev2, ok2, _ := m.pop()
	require.True(t, ok2)
	assert.Equal(t, "sess-B", ev2.SessionID)

	ev3, ok3, _ := m.pop()
	require.True(t, ok3)
	assert.Equal(t, "sess-A", ev3.SessionID)

	_, ok4, closed4 := m.pop()
	assert.False(t, ok4)
	assert.True(t, closed4)
}

func TestNativeHelperSessionFocusBlurAfterFailureDoesNotHang(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	s := startNativeHelperSession(ctx, func(context.Context) (*nativeHelperProc, error) {
		return nil, os.ErrNotExist
	})
	// Wait for events channel to close on launch failure.
	select {
	case _, ok := <-s.events:
		assert.False(t, ok)
	case <-ctx.Done():
		t.Fatal("events channel did not close on failed launch")
	}
	// Focus then blur on a closed events channel must return immediately (never spin-deadlock).
	done := make(chan struct{})
	go func() {
		s.setFocused(true)
		s.setFocused(false)
		_ = s.close()
		close(done)
	}()
	select {
	case <-done:
	case <-ctx.Done():
		t.Fatal("setFocused(false) hung on closed native helper events channel")
	}
}
