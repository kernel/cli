package browserview

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"image"
	"image/color"
	"image/jpeg"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/coder/websocket"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func makeTestJPEG(t *testing.T, w, h int) []byte {
	t.Helper()
	img := image.NewRGBA(image.Rect(0, 0, w, h))
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			img.SetRGBA(x, y, color.RGBA{R: 30, G: 120, B: 220, A: 255})
		}
	}
	var buf bytes.Buffer
	require.NoError(t, jpeg.Encode(&buf, img, &jpeg.Options{Quality: 80}))
	return buf.Bytes()
}

func TestDialCDPRedactsTokenFromError(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	secretURL := "ws://127.0.0.1:1/devtools/browser/abc?token=eyJhbGciOiJIUzI1NiJ9.SUPERSECRETJWT"
	_, err := DialCDP(ctx, secretURL, nil)
	require.Error(t, err)
	assert.NotContains(t, err.Error(), "SUPERSECRETJWT")
	assert.NotContains(t, err.Error(), "token=")
	assert.Contains(t, err.Error(), "127.0.0.1:1")

	// Redirected *url.Error with rewritten/reordered query still leaks no token.
	redirectErr := &url.Error{
		Op:  "Get",
		URL: "https://redirect.example.com/ws?foo=1&bearer=REDIRECT_SECRET_TOKEN",
		Err: errors.New("connection refused"),
	}
	redacted := RedactCDPError(secretURL, redirectErr)
	assert.NotContains(t, redacted.Error(), "REDIRECT_SECRET_TOKEN")
	assert.NotContains(t, redacted.Error(), "SUPERSECRETJWT")
	assert.Contains(t, redacted.Error(), "connection refused")
}

func TestViewerEndToEndMockCDP(t *testing.T) {
	t.Setenv("TMUX", "")
	t.Setenv("TERM", "xterm-256color")
	var mu sync.Mutex
	var mouseEvents []map[string]any
	var lastNavURL string
	var emulationCalled bool
	var displayResizes [][2]int
	var ackedFrames []int
	var finalAttachedTargets []string
	var openLiveCalled bool
	frameSent := make(chan struct{}, 2)
	mouseSeen := make(chan struct{}, 8)
	navSeen := make(chan struct{}, 1)
	reattached := make(chan struct{}, 2)

	b64Frame1 := base64.StdEncoding.EncodeToString(makeTestJPEG(t, 64, 48))
	b64Frame2 := base64.StdEncoding.EncodeToString(makeTestJPEG(t, 32, 24))
	liveURL := "https://live.example.com/view?jwt=live123"

	fgDestroyed := false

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
				ID        int64          `json:"id"`
				Method    string         `json:"method"`
				SessionID string         `json:"sessionId"`
				Params    map[string]any `json:"params"`
			}
			if err := json.Unmarshal(data, &req); err != nil {
				continue
			}

			sendResp := func(res any) {
				b, _ := json.Marshal(map[string]any{"id": req.ID, "result": res})
				_ = conn.Write(r.Context(), websocket.MessageText, b)
			}
			sendEvent := func(sessionID, method string, params any) {
				msg := map[string]any{"method": method, "params": params}
				if sessionID != "" {
					msg["sessionId"] = sessionID
				}
				b, _ := json.Marshal(msg)
				_ = conn.Write(r.Context(), websocket.MessageText, b)
			}

			switch req.Method {
			case "Target.getTargets":
				mu.Lock()
				closed := fgDestroyed
				mu.Unlock()
				if !closed {
					// Two ordinary user tabs; second tab (tgt-fg) is visible foreground.
					sendResp(map[string]any{
						"targetInfos": []map[string]any{
							{"targetId": "tgt-bg", "type": "page", "url": "https://bg.example.com", "title": "Background"},
							{"targetId": "tgt-fg", "type": "page", "url": "https://fg.example.com", "title": "Foreground"},
							{"targetId": "tgt-3", "type": "page", "url": "https://third.example.com", "title": "Third"},
						},
					})
				} else {
					sendResp(map[string]any{
						"targetInfos": []map[string]any{
							{"targetId": "tgt-bg", "type": "page", "url": "https://bg.example.com", "title": "Background"},
							{"targetId": "tgt-3", "type": "page", "url": "https://third.example.com", "title": "Third"},
						},
					})
				}
			case "Target.attachToTarget":
				tid, _ := req.Params["targetId"].(string)
				sendResp(map[string]any{"sessionId": "sess-" + tid})
			case "Target.detachFromTarget":
				sendResp(map[string]any{})
			case "Runtime.evaluate":
				// Only tgt-fg is visible initially; after fgDestroyed, tgt-bg becomes visible.
				mu.Lock()
				closed := fgDestroyed
				mu.Unlock()
				visible := (!closed && req.SessionID == "sess-tgt-fg") || (closed && req.SessionID == "sess-tgt-bg")
				sendResp(map[string]any{
					"result": map[string]any{"type": "boolean", "value": visible},
				})
			case "Page.enable":
				mu.Lock()
				finalAttachedTargets = append(finalAttachedTargets, req.SessionID)
				mu.Unlock()
				sendResp(map[string]any{})
				if req.SessionID == "sess-tgt-bg" {
					select {
					case reattached <- struct{}{}:
					default:
					}
				}
			case "Target.setDiscoverTargets", "Page.stopScreencast":
				sendResp(map[string]any{})
			case "Page.getLayoutMetrics":
				sendResp(map[string]any{
					"cssVisualViewport": map[string]any{"clientWidth": 1280, "clientHeight": 640},
				})
			case "Emulation.setDeviceMetricsOverride":
				mu.Lock()
				emulationCalled = true
				mu.Unlock()
				sendResp(map[string]any{})
			case "Page.startScreencast":
				sendResp(map[string]any{})
				if req.SessionID == "sess-tgt-fg" {
					sendEvent(req.SessionID, "Page.screencastFrame", map[string]any{
						"data":      b64Frame1,
						"sessionId": 7,
						"metadata":  map[string]any{"deviceWidth": 1000, "deviceHeight": 780},
					})
					select {
					case frameSent <- struct{}{}:
					default:
					}
				}
			case "Page.screencastFrameAck":
				fid := int(req.Params["sessionId"].(float64))
				mu.Lock()
				ackedFrames = append(ackedFrames, fid)
				mu.Unlock()
				sendResp(map[string]any{})
				if fid == 7 {
					// Send frame 2 immediately after frame 1 ACK (within the 100ms FPS interval)
					// to exercise delayed paint via frameTimer, matching real Chromium backpressure.
					sendEvent(req.SessionID, "Page.screencastFrame", map[string]any{
						"data":      b64Frame2,
						"sessionId": 8,
						"metadata":  map[string]any{"deviceWidth": 1000, "deviceHeight": 780},
					})
				}
			case "Input.dispatchMouseEvent":
				// Simulate 220ms CDP RTT so arrival-time tracking is required for double-click.
				time.Sleep(220 * time.Millisecond)
				mu.Lock()
				mouseEvents = append(mouseEvents, req.Params)
				mu.Unlock()
				sendResp(map[string]any{})
				select {
				case mouseSeen <- struct{}{}:
				default:
				}
			case "Page.navigate":
				mu.Lock()
				lastNavURL, _ = req.Params["url"].(string)
				fgDestroyed = true
				mu.Unlock()
				sendResp(map[string]any{})
				// While loading is true, emit BOTH detachedFromTarget and targetDestroyed
				// back-to-back for tgt-fg; viewer must switch ONCE to tgt-bg and emit idle.
				sendEvent("", "Target.detachedFromTarget", map[string]any{"sessionId": "sess-tgt-fg", "targetId": "tgt-fg"})
				sendEvent("", "Target.targetDestroyed", map[string]any{"targetId": "tgt-fg"})
				select {
				case navSeen <- struct{}{}:
				default:
				}
			default:
				sendResp(map[string]any{})
			}
		}
	}))
	defer srv.Close()

	wsURL := "ws" + strings.TrimPrefix(srv.URL, "http")

	inR, inW, err := os.Pipe()
	require.NoError(t, err)
	defer inR.Close()
	defer inW.Close()

	var outBuf syncBuffer
	notTTY := false
	notRemote := false
	isRex := true
	tok := "resume-token-xyz"
	deleted := false

	ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
	defer cancel()

	errCh := make(chan error, 1)
	go func() {
		errCh <- Run(ctx, Options{
			SessionID:   "ses_test123",
			SessionName: "demo",
			CDPURL:      wsURL,
			LiveViewURL: liveURL,
			ResumeArgv:  []string{"kernel", "browsers", "attach", "ses_test123"},
			ResumeToken: &tok,
			FPS:         10,
			Quality:     75,
			FitViewport: true,
			ResizeViewport: func(_ context.Context, w, h int) error {
				mu.Lock()
				displayResizes = append(displayResizes, [2]int{w, h})
				mu.Unlock()
				return nil
			},
			Renderer: RendererKitty,
			Stdin:    inR,
			Stdout:   &outBuf,
			IsTTY:    &notTTY,
			IsRemote: &notRemote,
			IsRex:    &isRex,
			SizeFunc: func() TermSize { return TermSize{Cols: 100, Rows: 40, PixelW: 1000, PixelH: 800} },
			OnOpenLive: func(string) error {
				mu.Lock()
				openLiveCalled = true
				mu.Unlock()
				return nil
			},
			OnDelete: func(ctx context.Context) error {
				deleted = true
				return nil
			},
		})
	}()

	<-frameSent
	require.Eventually(t, func() bool {
		s := outBuf.String()
		return strings.Contains(s, "\x1b_Ga=T,f=24,s=64,v=48,o=z,t=d,i=1,p=1") &&
			strings.Contains(s, "\x1b_Ga=T,f=24,s=32,v=24,o=z,t=d,i=1,p=1")
	}, 2*time.Second, 15*time.Millisecond)

	// Buffered double-click + release in chrome bar despite 220ms CDP RTT per event.
	_, err = inW.Write([]byte("\x1b[<0;501;411M\x1b[<0;501;411m\x1b[<0;501;411M\x1b[<0;501;5m"))
	require.NoError(t, err)
	for i := 0; i < 4; i++ {
		<-mouseSeen
	}

	// Pause first, then Ctrl+] o inside Rex pane -> skips local opener and renders OSC 52 + OSC 8 even while paused.
	_, err = inW.Write([]byte{0x1d, 'p'})
	require.NoError(t, err)
	_, err = inW.Write([]byte{0x1d, 'o'})
	require.NoError(t, err)
	require.Eventually(t, func() bool {
		return strings.Contains(outBuf.String(), "\x1b]52;c;") &&
			strings.Contains(outBuf.String(), "\x1b]8;;"+liveURL+"\x1b\\")
	}, 2*time.Second, 10*time.Millisecond)
	_, err = inW.Write([]byte{0x1d, 'p'})
	require.NoError(t, err)

	// Navigate via Ctrl+] l (sets isLoading=true) -> server emits BOTH detach & destroy for tgt-fg.
	_, err = inW.Write([]byte{0x1d, 'l'})
	require.NoError(t, err)
	_, err = inW.Write([]byte("kernel.sh\x1b[13u"))
	require.NoError(t, err)
	<-navSeen
	<-reattached
	// Wait briefly to confirm duplicate destroy event does NOT trigger a second reattach.
	time.Sleep(80 * time.Millisecond)

	// Delete & exit via Ctrl+] x.
	_, err = inW.Write([]byte{0x1d, 'x'})
	require.NoError(t, err)

	require.NoError(t, <-errCh)

	mu.Lock()
	defer mu.Unlock()
	assert.True(t, deleted)
	assert.False(t, openLiveCalled, "Rex pane must deliver client OSC 52/8 link instead of invoking server OS opener")
	assert.Contains(t, ackedFrames, 7)
	assert.Contains(t, ackedFrames, 8)
	assert.Equal(t, "https://kernel.sh", lastNavURL)

	// --fit-viewport resizes the real display to the full 1000x780 pane plus browser chrome,
	// and never emulates device metrics (a bot-detection signal).
	require.NotEmpty(t, displayResizes)
	assert.Equal(t, [2]int{1000, 780 + defaultDisplayChromeHeight}, displayResizes[0])
	assert.False(t, emulationCalled, "fit-viewport must not use Emulation.setDeviceMetricsOverride")

	// Selected foreground tgt-fg first, then switched ONCE to tgt-bg (no jump to tgt-3).
	assert.Equal(t, []string{"sess-tgt-fg", "sess-tgt-bg"}, finalAttachedTargets)

	// Double-click preserved despite 220ms CDP RTT + clamped release at y=0.
	require.Len(t, mouseEvents, 4)
	assert.Equal(t, float64(1), mouseEvents[0]["clickCount"])
	assert.Equal(t, float64(2), mouseEvents[2]["clickCount"])
	assert.Equal(t, "mouseReleased", mouseEvents[3]["type"])
	assert.Equal(t, float64(2), mouseEvents[3]["clickCount"])
	assert.InDelta(t, 0.0, mouseEvents[3]["y"].(float64), 0.1)

	out := outBuf.String()
	assert.NotContains(t, out, "opened live view")
	// Idle emitted both initially and after reattaching while loading.
	assert.Contains(t, out, "\x1b]7501;state=idle:app=kernel:msg="+base64.StdEncoding.EncodeToString([]byte("https://bg.example.com")))
	assert.Contains(t, out, "\x1b]7577;pid=")
	assert.Contains(t, out, ":clear=1:mac=")
	assert.Contains(t, out, "\x1b]7501;state=clear\x1b\\")
	assert.Contains(t, out, "\x1b_Ga=d,d=I,i=1,q=2\x1b\\")
}

func TestViewerNoChromeLiveLinkOverlay(t *testing.T) {
	t.Setenv("TMUX", "")
	t.Setenv("TERM", "xterm-256color")
	liveURL := "https://live.example.com/view?jwt=nochrome"
	b64Frame := base64.StdEncoding.EncodeToString(makeTestJPEG(t, 80, 48))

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
				ID     int64  `json:"id"`
				Method string `json:"method"`
			}
			_ = json.Unmarshal(data, &req)
			var res any = map[string]any{}
			switch req.Method {
			case "Target.getTargets":
				res = map[string]any{"targetInfos": []map[string]any{{"targetId": "t1", "type": "page", "url": "https://example.com"}}}
			case "Target.attachToTarget":
				res = map[string]any{"sessionId": "s1"}
			case "Page.getLayoutMetrics":
				res = map[string]any{"cssVisualViewport": map[string]any{"clientWidth": 800, "clientHeight": 480}}
			}
			b, _ := json.Marshal(map[string]any{"id": req.ID, "result": res})
			_ = conn.Write(r.Context(), websocket.MessageText, b)
			if req.Method == "Page.startScreencast" {
				ev, _ := json.Marshal(map[string]any{
					"method":    "Page.screencastFrame",
					"sessionId": "s1",
					"params": map[string]any{
						"data":      b64Frame,
						"sessionId": 1,
						"metadata":  map[string]any{"deviceWidth": 800, "deviceHeight": 480},
					},
				})
				_ = conn.Write(r.Context(), websocket.MessageText, ev)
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

	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()

	errCh := make(chan error, 1)
	go func() {
		errCh <- Run(ctx, Options{
			SessionID:   "ses_nc",
			CDPURL:      "ws" + strings.TrimPrefix(srv.URL, "http"),
			LiveViewURL: liveURL,
			NoChrome:    true,
			Renderer:    RendererKitty,
			Stdin:       inR,
			Stdout:      &outBuf,
			IsTTY:       &notTTY,
			IsRex:       &isRex,
			SizeFunc:    func() TermSize { return TermSize{Cols: 80, Rows: 24, PixelW: 800, PixelH: 480} },
		})
	}()

	// Initial frame in --no-chrome starts on row 1 (\x1b[1;1H before Kitty APC).
	require.Eventually(t, func() bool {
		return strings.Contains(outBuf.String(), "\x1b[1;1H\x1b_Ga=T,f=24,s=80,v=48")
	}, 2*time.Second, 10*time.Millisecond)

	// Ctrl+] o reserves row 1 for the OSC 8 link and moves the Kitty image down to row >= 2.
	_, err = inW.Write([]byte{0x1d, 'o'})
	require.NoError(t, err)
	require.Eventually(t, func() bool {
		s := outBuf.String()
		idx := strings.Index(s, "\x1b]8;;"+liveURL+"\x1b\\")
		if idx < 0 {
			return false
		}
		after := s[idx:]
		return strings.Contains(after, "\x1b[2;") && strings.Contains(after, "\x1b_Ga=T,f=24,s=80,v=48")
	}, 2*time.Second, 10*time.Millisecond)

	_, err = inW.Write([]byte{0x1d, 'q'})
	require.NoError(t, err)
	require.NoError(t, <-errCh)
}

func TestViewerTabSwitchCyclingGatingAndFailureRecovery(t *testing.T) {
	t.Setenv("TMUX", "")
	t.Setenv("TERM", "xterm-256color")
	var mu sync.Mutex
	failAttachC := true
	failScreencastC := true
	destroyCAfterStart := true
	stoppedSessions := []string{}
	detachedSessions := []string{}
	enabledSessions := []string{}
	mouseSessions := []string{}
	keySessions := []string{}
	pastedTexts := []string{}
	singleTabMode := true

	frameA := base64.StdEncoding.EncodeToString(makeTestJPEG(t, 64, 48))
	frameB := base64.StdEncoding.EncodeToString(makeTestJPEG(t, 48, 36))
	frameC := base64.StdEncoding.EncodeToString(makeTestJPEG(t, 40, 30))
	frameStaleA := base64.StdEncoding.EncodeToString(makeTestJPEG(t, 20, 20))

	bAttachEntered := make(chan struct{}, 1)
	bAttachRelease := make(chan struct{})
	mouseDone := make(chan struct{}, 4)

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
				ID        int64          `json:"id"`
				Method    string         `json:"method"`
				SessionID string         `json:"sessionId"`
				Params    map[string]any `json:"params"`
			}
			_ = json.Unmarshal(data, &req)

			sendResp := func(res any) {
				b, _ := json.Marshal(map[string]any{"id": req.ID, "result": res})
				_ = conn.Write(r.Context(), websocket.MessageText, b)
			}
			sendErr := func(msg string) {
				b, _ := json.Marshal(map[string]any{"id": req.ID, "error": map[string]any{"code": -32000, "message": msg}})
				_ = conn.Write(r.Context(), websocket.MessageText, b)
			}
			sendFrame := func(sessID, b64 string, fid int) {
				ev, _ := json.Marshal(map[string]any{
					"method":    "Page.screencastFrame",
					"sessionId": sessID,
					"params": map[string]any{
						"data":      b64,
						"sessionId": fid,
						"metadata":  map[string]any{"deviceWidth": 800, "deviceHeight": 480},
					},
				})
				_ = conn.Write(r.Context(), websocket.MessageText, ev)
			}

			switch req.Method {
			case "Target.getTargets":
				mu.Lock()
				single := singleTabMode
				mu.Unlock()
				if single {
					sendResp(map[string]any{
						"targetInfos": []map[string]any{
							{"targetId": "A", "type": "page", "url": "https://a.example.com"},
						},
					})
				} else {
					sendResp(map[string]any{
						"targetInfos": []map[string]any{
							{"targetId": "A", "type": "page", "url": "https://a.example.com"},
							{"targetId": "B", "type": "page", "url": "https://b.example.com"},
							{"targetId": "C", "type": "page", "url": "https://c.example.com"},
						},
					})
				}
			case "Target.attachToTarget":
				tid, _ := req.Params["targetId"].(string)
				if tid == "B" {
					// Hold attach briefly so a separate-chunk click arrives while tab A is still visible.
					select {
					case bAttachEntered <- struct{}{}:
					default:
					}
					<-bAttachRelease
				}
				mu.Lock()
				failC := failAttachC
				if tid == "C" && failC {
					failAttachC = false
				}
				mu.Unlock()
				if tid == "C" && failC {
					sendErr("target closed")
					continue
				}
				sendResp(map[string]any{"sessionId": "sess-" + tid})
			case "Target.detachFromTarget":
				sid, _ := req.Params["sessionId"].(string)
				mu.Lock()
				detachedSessions = append(detachedSessions, sid)
				mu.Unlock()
				sendResp(map[string]any{})
			case "Page.enable":
				mu.Lock()
				enabledSessions = append(enabledSessions, req.SessionID)
				mu.Unlock()
				sendResp(map[string]any{})
			case "Page.stopScreencast":
				mu.Lock()
				stoppedSessions = append(stoppedSessions, req.SessionID)
				mu.Unlock()
				sendResp(map[string]any{})
			case "Page.getLayoutMetrics":
				sendResp(map[string]any{"cssVisualViewport": map[string]any{"clientWidth": 800, "clientHeight": 480}})
			case "Page.startScreencast":
				if req.SessionID == "sess-C" {
					mu.Lock()
					failCast := failScreencastC
					destroyAfter := destroyCAfterStart
					if failCast {
						failScreencastC = false
					} else if destroyAfter {
						destroyCAfterStart = false
					}
					mu.Unlock()
					if failCast {
						sendErr("screencast start failed")
						continue
					}
					if destroyAfter {
						// Emit destroy for pending target C before startScreencast response arrives,
						// so readLoop marks pending C invalidated before CommitPreparedPage runs.
						destroyEv, _ := json.Marshal(map[string]any{
							"method": "Target.targetDestroyed",
							"params": map[string]any{"targetId": "C"},
						})
						_ = conn.Write(r.Context(), websocket.MessageText, destroyEv)
						sendResp(map[string]any{})
						continue
					}
				}
				sendResp(map[string]any{})
				switch req.SessionID {
				case "sess-A":
					sendFrame("sess-A", frameA, 1)
				case "sess-B":
					// Emit a stale frame tagged with sess-A AND B's first frame immediately.
					sendFrame("sess-A", frameStaleA, 99)
					sendFrame("sess-B", frameB, 2)
				case "sess-C":
					sendFrame("sess-C", frameC, 3)
				}
			case "Input.dispatchKeyEvent":
				mu.Lock()
				keySessions = append(keySessions, req.SessionID)
				mu.Unlock()
				sendResp(map[string]any{})
			case "Input.insertText":
				txt, _ := req.Params["text"].(string)
				mu.Lock()
				pastedTexts = append(pastedTexts, txt)
				mu.Unlock()
				sendResp(map[string]any{})
			case "Input.dispatchMouseEvent":
				mu.Lock()
				mouseSessions = append(mouseSessions, req.SessionID)
				mu.Unlock()
				sendResp(map[string]any{})
				select {
				case mouseDone <- struct{}{}:
				default:
				}
			default:
				sendResp(map[string]any{})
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
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	errCh := make(chan error, 1)
	go func() {
		errCh <- Run(ctx, Options{
			SessionID: "ses_tabs",
			CDPURL:    "ws" + strings.TrimPrefix(srv.URL, "http"),
			Renderer:  RendererKitty,
			Stdin:     inR,
			Stdout:    &outBuf,
			IsTTY:     &notTTY,
			IsRex:     &isRex,
			SizeFunc:  func() TermSize { return TermSize{Cols: 80, Rows: 24, PixelW: 800, PixelH: 480} },
		})
	}()

	// Wait for initial tab A frame.
	require.Eventually(t, func() bool {
		return strings.Contains(outBuf.String(), "\x1b_Ga=T,f=24,s=64,v=48")
	}, 2*time.Second, 10*time.Millisecond)

	// Single-tab Ctrl+] t must be a clean no-op (no stopScreencast, no reattach).
	_, err = inW.Write([]byte{0x1d, 't'})
	require.NoError(t, err)
	time.Sleep(50 * time.Millisecond)
	mu.Lock()
	assert.Empty(t, stoppedSessions)
	assert.Equal(t, []string{"sess-A"}, enabledSessions)
	singleTabMode = false
	mu.Unlock()

	// Start A -> B switch; while tab A is still visible, send:
	// (a) a separate-chunk click, AND
	// (b) ONLY the opening ESC byte (0x1b) of a bracketed paste!
	// Hold the continuation past the 25ms legacy Escape timer (>50ms), let B paint,
	// and then send "[200~split-marker\x1b[201~" AFTER B has painted.
	// In Kitty keyboard mode, raw 0x1b is never timed out, so the paste retains its
	// pre-paint StartedAt and is rejected without leaking keys or paste to B.
	_, err = inW.Write([]byte{0x1d, 't'})
	require.NoError(t, err)
	<-bAttachEntered
	_, err = inW.Write([]byte("\x1b[<0;350;200M"))
	require.NoError(t, err)
	_, err = inW.Write([]byte{0x1b})
	require.NoError(t, err)
	time.Sleep(50 * time.Millisecond)
	close(bAttachRelease)

	require.Eventually(t, func() bool {
		return strings.Contains(outBuf.String(), "\x1b_Ga=T,f=24,s=48,v=36")
	}, 2*time.Second, 10*time.Millisecond)

	// Wait past 25ms again before finishing the split paste after B painted.
	time.Sleep(40 * time.Millisecond)
	_, err = inW.Write([]byte("[200~split-marker\x1b[201~"))
	require.NoError(t, err)
	time.Sleep(40 * time.Millisecond)

	mu.Lock()
	assert.Empty(t, mouseSessions, "separate-chunk click arriving during switch RPC must be rejected even after B paints")
	assert.Empty(t, keySessions, "opening ESC split across paint must not turn paste marker into key events")
	assert.Empty(t, pastedTexts, "bracketed paste started before B painted must be rejected even when finished after paint")
	mu.Unlock()
	assert.NotContains(t, outBuf.String(), "s=20,v=20", "stale frame from previous CDP session must be discarded")

	// A fresh click written AFTER B has painted must reach sess-B.
	_, err = inW.Write([]byte("\x1b[<0;400;240M"))
	require.NoError(t, err)
	<-mouseDone

	// Ctrl+] t tries C, Target.attachToTarget fails -> B's cast stays untouched.
	_, err = inW.Write([]byte{0x1d, 't'})
	require.NoError(t, err)
	require.Eventually(t, func() bool {
		return strings.Contains(outBuf.String(), "tab switch failed")
	}, 2*time.Second, 10*time.Millisecond)
	mu.Lock()
	assert.Equal(t, []string{"sess-A"}, stoppedSessions, "attach failure on C must not stop B's screencast")
	mu.Unlock()

	// Retry Ctrl+] t -> attach & Page.enable succeed on C, but Page.startScreencast fails!
	// B's cast must STILL remain running, and the aborted sess-C must be detached.
	_, err = inW.Write([]byte{0x1d, 't'})
	require.NoError(t, err)
	require.Eventually(t, func() bool {
		mu.Lock()
		defer mu.Unlock()
		return len(detachedSessions) >= 2 && detachedSessions[len(detachedSessions)-1] == "sess-C"
	}, 2*time.Second, 10*time.Millisecond)
	mu.Lock()
	assert.Equal(t, []string{"sess-A"}, stoppedSessions, "startScreencast failure on C must not stop B's screencast")
	mu.Unlock()

	// Confirm B is still live and accepts input after failed cast startup on C.
	_, err = inW.Write([]byte("\x1b[<0;400;240M"))
	require.NoError(t, err)
	<-mouseDone

	// Retry Ctrl+] t -> Page.startScreencast succeeds on C, but Target.targetDestroyed(C)
	// arrives before CommitPreparedPage! Commit must refuse promotion and leave B running intact.
	_, err = inW.Write([]byte{0x1d, 't'})
	require.NoError(t, err)
	require.Eventually(t, func() bool {
		mu.Lock()
		defer mu.Unlock()
		return len(detachedSessions) >= 3 && detachedSessions[len(detachedSessions)-1] == "sess-C"
	}, 2*time.Second, 10*time.Millisecond)
	mu.Lock()
	assert.Equal(t, []string{"sess-A"}, stoppedSessions, "pending C destroyed before commit must not stop B's screencast")
	mu.Unlock()

	// Confirm B is still live and accepts input after aborted commit of destroyed C.
	_, err = inW.Write([]byte("\x1b[<0;400;240M"))
	require.NoError(t, err)
	<-mouseDone

	// Retry Ctrl+] t -> switches B -> C (40x30), then Ctrl+] t again -> wraps C -> A!
	_, err = inW.Write([]byte{0x1d, 't'})
	require.NoError(t, err)
	require.Eventually(t, func() bool {
		return strings.Contains(outBuf.String(), "\x1b_Ga=T,f=24,s=40,v=30")
	}, 2*time.Second, 10*time.Millisecond)

	_, err = inW.Write([]byte{0x1d, 't'})
	require.NoError(t, err)
	require.Eventually(t, func() bool {
		mu.Lock()
		defer mu.Unlock()
		return len(enabledSessions) >= 6 && enabledSessions[len(enabledSessions)-1] == "sess-A"
	}, 2*time.Second, 10*time.Millisecond)

	_, err = inW.Write([]byte{0x1d, 'q'})
	require.NoError(t, err)
	require.NoError(t, <-errCh)

	mu.Lock()
	defer mu.Unlock()
	assert.Equal(t, []string{"sess-B", "sess-B", "sess-B"}, mouseSessions)
	// enabledSessions: initial A, switch B, failed-cast C, destroyed-before-commit C, committed C, wrapped A.
	assert.Equal(t, []string{"sess-A", "sess-B", "sess-C", "sess-C", "sess-C", "sess-A"}, enabledSessions)
}

func TestHandleTargetLifecycleCommitInterleavings(t *testing.T) {
	// Case 1: Lifecycle invalidates pending B before commit -> commit returns false, A stays active.
	c1 := &CDPClient{
		sessionID:        "sess-A",
		targetID:         "A",
		pendingSessionID: "sess-B",
		pendingTargetID:  "B",
		mailbox:          newCDPMailbox(),
		done:             make(chan struct{}),
	}
	active, retired := c1.handleTargetLifecycle("sess-B", "B")
	assert.False(t, active, "closing pending B must not emit active detach for A")
	assert.Contains(t, retired, "sess-B")
	assert.True(t, c1.pendingInvalidated)
	// Session ID mismatch must NOT match via reused targetID.
	active, _ = c1.handleTargetLifecycle("sess-old", "A")
	assert.False(t, active)

	// Case 2: Commit promotes B before lifecycle acquires lock -> lifecycle emits active detach for B.
	c2 := &CDPClient{
		sessionID:        "sess-A",
		targetID:         "A",
		pendingSessionID: "sess-B",
		pendingTargetID:  "B",
		mailbox:          newCDPMailbox(),
		done:             make(chan struct{}),
	}
	c2.setSession("sess-B", "B")
	active, retired = c2.handleTargetLifecycle("sess-B", "B")
	assert.True(t, active, "closing B after commit promoted it must emit active detach for B")
	assert.Contains(t, retired, "sess-B")
	active, retired = c2.handleTargetLifecycle("", "B")
	assert.True(t, active, "target-only destroy for active B must emit active detach")
	assert.Contains(t, retired, "sess-B")
}

func TestViewerAbortedSwitchPreservesActiveLayout(t *testing.T) {
	t.Setenv("TMUX", "")
	t.Setenv("TERM", "xterm-256color")
	var mu sync.Mutex
	var lastMouseY float64
	mouseDone := make(chan struct{}, 2)
	bDetached := make(chan struct{}, 2)

	frameA := base64.StdEncoding.EncodeToString(makeTestJPEG(t, 80, 48))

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
				ID        int64          `json:"id"`
				Method    string         `json:"method"`
				SessionID string         `json:"sessionId"`
				Params    map[string]any `json:"params"`
			}
			_ = json.Unmarshal(data, &req)
			sendResp := func(res any) {
				b, _ := json.Marshal(map[string]any{"id": req.ID, "result": res})
				_ = conn.Write(r.Context(), websocket.MessageText, b)
			}
			switch req.Method {
			case "Target.getTargets":
				sendResp(map[string]any{
					"targetInfos": []map[string]any{
						{"targetId": "A", "type": "page", "url": "https://a.example.com"},
						{"targetId": "B", "type": "page", "url": "https://b.example.com"},
					},
				})
			case "Target.attachToTarget":
				tid, _ := req.Params["targetId"].(string)
				sendResp(map[string]any{"sessionId": "sess-" + tid})
			case "Target.detachFromTarget":
				sid, _ := req.Params["sessionId"].(string)
				sendResp(map[string]any{})
				if sid == "sess-B" {
					select {
					case bDetached <- struct{}{}:
					default:
					}
				}
			case "Runtime.evaluate":
				sendResp(map[string]any{"result": map[string]any{"type": "boolean", "value": req.SessionID == "sess-A"}})
			case "Page.getLayoutMetrics":
				sendResp(map[string]any{"cssVisualViewport": map[string]any{"clientWidth": 800, "clientHeight": 480}})
			case "Page.startScreencast":
				if req.SessionID == "sess-B" {
					// Destroy pending B right before responding OK so CommitPreparedPage rejects B after probe SetViewport.
					destroyEv, _ := json.Marshal(map[string]any{
						"method": "Target.targetDestroyed",
						"params": map[string]any{"targetId": "B"},
					})
					_ = conn.Write(r.Context(), websocket.MessageText, destroyEv)
					sendResp(map[string]any{})
					continue
				}
				sendResp(map[string]any{})
				ev, _ := json.Marshal(map[string]any{
					"method":    "Page.screencastFrame",
					"sessionId": "sess-A",
					"params": map[string]any{
						"data":      frameA,
						"sessionId": 1,
						"metadata":  map[string]any{"deviceWidth": 800, "deviceHeight": 480},
					},
				})
				_ = conn.Write(r.Context(), websocket.MessageText, ev)
			case "Input.dispatchMouseEvent":
				mu.Lock()
				lastMouseY = req.Params["y"].(float64)
				mu.Unlock()
				sendResp(map[string]any{})
				select {
				case mouseDone <- struct{}{}:
				default:
				}
			default:
				sendResp(map[string]any{})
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
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	errCh := make(chan error, 1)
	go func() {
		errCh <- Run(ctx, Options{
			SessionID:   "ses_s23",
			CDPURL:      "ws" + strings.TrimPrefix(srv.URL, "http"),
			LiveViewURL: "https://live.example.com/view?jwt=s23",
			NoChrome:    true,
			FitViewport: true,
			Renderer:    RendererKitty,
			Stdin:       inR,
			Stdout:      &outBuf,
			IsTTY:       &notTTY,
			IsRex:       &isRex,
			// 80x24 cells, 800x480 px => 10x20 px per cell. Full pane = 800x480; with 1 chrome row = 800x460.
			SizeFunc: func() TermSize { return TermSize{Cols: 80, Rows: 24, PixelW: 800, PixelH: 480} },
		})
	}()

	require.Eventually(t, func() bool {
		return strings.Contains(outBuf.String(), "\x1b_Ga=T,f=24,s=80,v=48")
	}, 2*time.Second, 10*time.Millisecond)

	// Open live link overlay (reserves row 1 -> AvailH becomes 460), then attempt switch to B (aborted after SetViewport(800,460)).
	_, err = inW.Write([]byte{0x1d, 'o'})
	require.NoError(t, err)
	require.Eventually(t, func() bool {
		return strings.Contains(outBuf.String(), "https://live.example.com/view?jwt=s23")
	}, 2*time.Second, 10*time.Millisecond)

	_, err = inW.Write([]byte{0x1d, 't'})
	require.NoError(t, err)
	<-bDetached

	// Dismissing the overlay (Ctrl+] t cleared showLiveLink) restores 0 chrome rows.
	// Clicking py=401 on A must map to y=400 (800x480 viewport), NOT ~383 (800x460 probe viewport).
	_, err = inW.Write([]byte("\x1b[<0;401;401M"))
	require.NoError(t, err)
	<-mouseDone

	_, err = inW.Write([]byte{0x1d, 'q'})
	require.NoError(t, err)
	require.NoError(t, <-errCh)

	mu.Lock()
	defer mu.Unlock()
	assert.InDelta(t, 400.0, lastMouseY, 1.0, "aborted switch must not overwrite active tab A's viewport dimensions")
}

func TestViewerLegacyModeEscTimerRespectsQueuedContinuation(t *testing.T) {
	var mu sync.Mutex
	var keys []string
	var pastes []string
	pasteDone := make(chan struct{}, 1)
	slowMouseEntered := make(chan struct{}, 1)
	slowMouseRelease := make(chan struct{})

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
				select {
				case slowMouseEntered <- struct{}{}:
				default:
				}
				<-slowMouseRelease
			case "Input.dispatchKeyEvent":
				if k, _ := req.Params["key"].(string); k != "" {
					mu.Lock()
					keys = append(keys, k)
					mu.Unlock()
				}
			case "Input.insertText":
				if txt, _ := req.Params["text"].(string); txt != "" {
					mu.Lock()
					pastes = append(pastes, txt)
					mu.Unlock()
					select {
					case pasteDone <- struct{}{}:
					default:
					}
				}
			}
			b, _ := json.Marshal(map[string]any{"id": req.ID, "result": res})
			_ = conn.Write(r.Context(), websocket.MessageText, b)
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
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	errCh := make(chan error, 1)
	go func() {
		errCh <- Run(ctx, Options{
			SessionID: "ses_legacy",
			CDPURL:    "ws" + strings.TrimPrefix(srv.URL, "http"),
			Renderer:  RendererHalfblock, // Legacy keyboard mode (no Kitty keyboard protocol)
			Stdin:     inR,
			Stdout:    &outBuf,
			IsTTY:     &notTTY,
			IsRex:     &isRex,
			SizeFunc:  func() TermSize { return TermSize{Cols: 80, Rows: 24, PixelW: 800, PixelH: 480} },
		})
	}()

	require.Eventually(t, func() bool {
		return strings.Contains(outBuf.String(), "\x1b]7501;state=idle")
	}, 2*time.Second, 10*time.Millisecond)

	// Send an SGR-1006 cell click + lone ESC in chunk 1; while the click's slow CDP RPC blocks (>50ms),
	// write the paste continuation within 5ms so the continuation is already queued when escTimer expires.
	_, err = inW.Write([]byte("\x1b[<0;20;10M\x1b"))
	require.NoError(t, err)
	<-slowMouseEntered
	time.Sleep(5 * time.Millisecond)
	_, err = inW.Write([]byte("[200~queued-paste\x1b[201~"))
	require.NoError(t, err)
	time.Sleep(45 * time.Millisecond) // exceeds 25ms loneEscFlushDelay while RPC is still running
	close(slowMouseRelease)

	<-pasteDone
	_, err = inW.Write([]byte{0x1d, 'q'})
	require.NoError(t, err)
	require.NoError(t, <-errCh)

	mu.Lock()
	defer mu.Unlock()
	assert.Equal(t, []string{"queued-paste"}, pastes)
	assert.Empty(t, keys, "queued continuation within 25ms must not be split into a spurious Escape key")
}

type syncBuffer struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (b *syncBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.Write(p)
}

func (b *syncBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.String()
}
