package browserview

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/coder/websocket"
	"github.com/stretchr/testify/require"
)

// flakyCDPServer is a mock CDP endpoint that drops the first `dropConns` connections right after
// their first screencast frame, simulating a vault fill cutting off control surfaces.
type flakyCDPServer struct {
	srv         *httptest.Server
	conns       atomic.Int32
	screencasts atomic.Int32
	// dropNow closes the current connection on demand (in addition to dropConns).
	dropNow chan struct{}
	// push sends raw CDP event JSON to the current connection.
	push chan []byte
	// layout is the page size Page.getLayoutMetrics reports.
	layoutMu sync.Mutex
	layoutW  int
	layoutH  int
	// methods records every CDP method received, in order.
	methodsMu sync.Mutex
	methods   []string
}

func (f *flakyCDPServer) setLayout(w, h int) {
	f.layoutMu.Lock()
	f.layoutW, f.layoutH = w, h
	f.layoutMu.Unlock()
}

func (f *flakyCDPServer) sawMethod(m string) bool {
	f.methodsMu.Lock()
	defer f.methodsMu.Unlock()
	for _, got := range f.methods {
		if got == m {
			return true
		}
	}
	return false
}

func newFlakyCDPServer(t *testing.T, dropConns int32) *flakyCDPServer {
	t.Helper()
	b64Frame := base64.StdEncoding.EncodeToString(makeTestJPEG(t, 80, 48))
	f := &flakyCDPServer{dropNow: make(chan struct{}, 1), push: make(chan []byte, 8), layoutW: 800, layoutH: 480}
	f.srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		connN := f.conns.Add(1)
		conn, err := websocket.Accept(w, r, nil)
		if err != nil {
			return
		}
		defer conn.Close(websocket.StatusNormalClosure, "")
		connCtx, connCancel := context.WithCancel(r.Context())
		defer connCancel()
		go func() {
			for {
				select {
				case <-f.dropNow:
					_ = conn.Close(websocket.StatusGoingAway, "control surfaces disabled")
					return
				case msg := <-f.push:
					_ = conn.Write(connCtx, websocket.MessageText, msg)
				case <-connCtx.Done():
					return
				}
			}
		}()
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
			f.methodsMu.Lock()
			f.methods = append(f.methods, req.Method)
			f.methodsMu.Unlock()
			var res any = map[string]any{}
			switch req.Method {
			case "Target.getTargets":
				res = map[string]any{"targetInfos": []map[string]any{{"targetId": "t1", "type": "page", "url": "https://example.com"}}}
			case "Target.attachToTarget":
				res = map[string]any{"sessionId": "s1"}
			case "Page.getLayoutMetrics":
				f.layoutMu.Lock()
				res = map[string]any{"cssVisualViewport": map[string]any{"clientWidth": f.layoutW, "clientHeight": f.layoutH}}
				f.layoutMu.Unlock()
			}
			b, _ := json.Marshal(map[string]any{"id": req.ID, "result": res})
			_ = conn.Write(r.Context(), websocket.MessageText, b)
			if req.Method == "Page.startScreencast" {
				f.screencasts.Add(1)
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
				if connN <= dropConns {
					time.Sleep(20 * time.Millisecond)
					_ = conn.Close(websocket.StatusGoingAway, "control surfaces disabled")
					return
				}
			}
		}
	}))
	t.Cleanup(f.srv.Close)
	return f
}

func (f *flakyCDPServer) wsURL() string {
	return "ws" + strings.TrimPrefix(f.srv.URL, "http")
}

// oscMsg returns the base64 form OSC 7501 uses for msg fields.
func oscMsg(s string) string {
	return base64.StdEncoding.EncodeToString([]byte(s))
}

func shortenReconnectBackoff(t *testing.T) {
	t.Helper()
	prevInitial, prevMax := reconnectInitialDelay, reconnectMaxDelay
	reconnectInitialDelay, reconnectMaxDelay = 10*time.Millisecond, 50*time.Millisecond
	t.Cleanup(func() {
		reconnectInitialDelay, reconnectMaxDelay = prevInitial, prevMax
	})
}

type viewerHarness struct {
	inR, inW *os.File
	out      *syncBuffer
	errCh    chan error
}

func startViewer(t *testing.T, ctx context.Context, cdpURL string, reconnect func(context.Context) (string, error)) *viewerHarness {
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
	go func() {
		h.errCh <- Run(ctx, Options{
			SessionID: "ses_reconnect",
			CDPURL:    cdpURL,
			Renderer:  RendererKitty,
			Stdin:     inR,
			Stdout:    h.out,
			IsTTY:     &notTTY,
			IsRex:     &isRex,
			SizeFunc:  func() TermSize { return TermSize{Cols: 80, Rows: 24, PixelW: 800, PixelH: 480} },
			Reconnect: reconnect,
		})
	}()
	return h
}

func TestViewerReconnectsAfterCDPStreamLoss(t *testing.T) {
	shortenReconnectBackoff(t)
	srv := newFlakyCDPServer(t, 2) // initial connection and first redial both get cut off

	var mu sync.Mutex
	reconnectCalls := 0
	reconnect := func(context.Context) (string, error) {
		mu.Lock()
		defer mu.Unlock()
		reconnectCalls++
		return "", nil // reuse the original CDP URL
	}

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	h := startViewer(t, ctx, srv.wsURL(), reconnect)

	require.Eventually(t, func() bool { return srv.conns.Load() >= 3 && srv.screencasts.Load() >= 3 }, 3*time.Second, 10*time.Millisecond)
	require.Eventually(t, func() bool {
		out := h.out.String()
		return strings.Contains(out, "| reconnecting") && strings.Contains(out, oscMsg("Reconnecting to browser "+displaySessionLabel("ses_reconnect", "")))
	}, 2*time.Second, 10*time.Millisecond)
	// Back to live after the stable third connection.
	require.Eventually(t, func() bool {
		out := h.out.String()
		return strings.LastIndex(out, "| live |") > strings.LastIndex(out, "| reconnecting")
	}, 2*time.Second, 10*time.Millisecond)

	select {
	case err := <-h.errCh:
		t.Fatalf("viewer exited during reconnect: %v", err)
	default:
	}
	mu.Lock()
	require.GreaterOrEqual(t, reconnectCalls, 2)
	mu.Unlock()

	_, err := h.inW.Write([]byte{0x1d, 'q'})
	require.NoError(t, err)
	require.NoError(t, <-h.errCh)

	// The viewer must release stdin on return so later readers (e.g. terminal queries) get their bytes.
	_, err = h.inW.Write([]byte("after"))
	require.NoError(t, err)
	require.NoError(t, h.inR.SetReadDeadline(time.Now().Add(time.Second)))
	buf := make([]byte, 16)
	n, err := h.inR.Read(buf)
	require.NoError(t, err)
	require.Equal(t, "after", string(buf[:n]))
}

func TestViewerDetachWhileReconnecting(t *testing.T) {
	shortenReconnectBackoff(t)
	srv := newFlakyCDPServer(t, 1)

	reconnect := func(context.Context) (string, error) {
		return "ws://127.0.0.1:1/unreachable", nil // keep failing so the viewer stays disconnected
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	h := startViewer(t, ctx, srv.wsURL(), reconnect)

	require.Eventually(t, func() bool { return strings.Contains(h.out.String(), "reconnecting (attempt") }, 3*time.Second, 10*time.Millisecond)

	_, err := h.inW.Write([]byte{0x1d, 'q'})
	require.NoError(t, err)
	select {
	case err := <-h.errCh:
		require.NoError(t, err)
	case <-time.After(2 * time.Second):
		t.Fatal("Ctrl+] q did not detach while reconnecting")
	}
}

func TestViewerExitsWhenSessionGoneDuringReconnect(t *testing.T) {
	shortenReconnectBackoff(t)
	srv := newFlakyCDPServer(t, 1)

	reconnect := func(context.Context) (string, error) { return "", ErrSessionGone }
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	h := startViewer(t, ctx, srv.wsURL(), reconnect)

	select {
	case err := <-h.errCh:
		require.NoError(t, err)
	case <-time.After(3 * time.Second):
		t.Fatal("viewer did not exit after the session disappeared")
	}
	require.Contains(t, h.out.String(), "state=error:app=kernel:msg="+oscMsg("Browser session closed"))
	require.EqualValues(t, 1, srv.conns.Load())
}

func TestViewerWithoutReconnectExitsOnStreamLoss(t *testing.T) {
	srv := newFlakyCDPServer(t, 1)

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	h := startViewer(t, ctx, srv.wsURL(), nil)

	select {
	case err := <-h.errCh:
		require.Error(t, err)
		require.Contains(t, err.Error(), "CDP stream closed")
	case <-time.After(3 * time.Second):
		t.Fatal("viewer without Reconnect should exit on stream loss")
	}
}

func TestViewerRetriesInitialConnect(t *testing.T) {
	shortenReconnectBackoff(t)
	srv := newFlakyCDPServer(t, 0)

	reconnect := func(context.Context) (string, error) { return srv.wsURL(), nil }
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	// The initial URL is unreachable; Reconnect supplies a working one.
	h := startViewer(t, ctx, "ws://127.0.0.1:1/unreachable", reconnect)

	require.Eventually(t, func() bool { return srv.screencasts.Load() >= 1 }, 3*time.Second, 10*time.Millisecond)
	_, err := h.inW.Write([]byte{0x1d, 'q'})
	require.NoError(t, err)
	require.NoError(t, <-h.errCh)
}
