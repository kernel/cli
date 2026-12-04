package browserview

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/coder/websocket"
)

type ScreencastMetadata struct {
	OffsetTop       float64 `json:"offsetTop"`
	PageScaleFactor float64 `json:"pageScaleFactor"`
	DeviceWidth     float64 `json:"deviceWidth"`
	DeviceHeight    float64 `json:"deviceHeight"`
	ScrollOffsetX   float64 `json:"scrollOffsetX"`
	ScrollOffsetY   float64 `json:"scrollOffsetY"`
	Timestamp       float64 `json:"timestamp"`
}

type ScreencastFrame struct {
	Data      []byte
	Metadata  ScreencastMetadata
	SessionID int
}

type CDPEvent struct {
	SessionID         string
	Frame             *ScreencastFrame
	URL               string
	Title             string
	Loading           *bool
	Dialog            *DialogEvent
	DetachedSessionID string
	DetachedTargetID  string
	Closed            error
}

type DialogEvent struct {
	Type    string
	Message string
}

type cdpRequest struct {
	ID        int64  `json:"id"`
	Method    string `json:"method"`
	Params    any    `json:"params,omitempty"`
	SessionID string `json:"sessionId,omitempty"`
}

type cdpEnvelope struct {
	ID        int64           `json:"id,omitempty"`
	Method    string          `json:"method,omitempty"`
	SessionID string          `json:"sessionId,omitempty"`
	Params    json.RawMessage `json:"params,omitempty"`
	Result    json.RawMessage `json:"result,omitempty"`
	Error     *cdpError       `json:"error,omitempty"`
}

type cdpError struct {
	Code    int    `json:"code"`
	Message string `json:"message"`
}

func (e *cdpError) Error() string {
	return fmt.Sprintf("cdp error %d: %s", e.Code, e.Message)
}

type pendingCall struct {
	ch chan cdpEnvelope
}

type targetInfo struct {
	TargetID string `json:"targetId"`
	Type     string `json:"type"`
	Title    string `json:"title"`
	URL      string `json:"url"`
	Attached bool   `json:"attached"`
}

// CDPClient speaks Chrome DevTools Protocol over a WebSocket connection,
// automatically attaching to the active page target when given a browser-level WS URL.
type CDPClient struct {
	conn *websocket.Conn

	sessionMu          sync.RWMutex
	sessionID          string
	targetID           string
	pendingSessionID   string
	pendingTargetID    string
	pendingInvalidated bool

	nextID atomic.Int64

	writeMu   sync.Mutex
	pendingMu sync.Mutex
	pending   map[int64]*pendingCall

	eventsMu     sync.RWMutex
	eventsClosed bool
	events       chan CDPEvent

	done chan struct{}
	once sync.Once
}

var urlTokenPattern = regexp.MustCompile(`(?i)\b(?:wss?|https?)://[^\s"'<>]+`)

// RedactCDPError strips credentials/tokens and full URLs (including redirected *url.Error URLs)
// from dial errors so session bearer JWTs never leak into terminal scrollback.
func RedactCDPError(wsURL string, err error) error {
	if err == nil {
		return nil
	}
	host := "cdp endpoint"
	if u, perr := url.Parse(wsURL); perr == nil && u.Host != "" {
		host = u.Host
	}
	var uerr *url.Error
	var msg string
	if errors.As(err, &uerr) && uerr.Err != nil {
		msg = fmt.Sprintf("%s: %s", uerr.Op, uerr.Err.Error())
	} else {
		msg = err.Error()
	}
	msg = urlTokenPattern.ReplaceAllStringFunc(msg, func(match string) string {
		if pu, perr := url.Parse(match); perr == nil && pu.Host != "" {
			return pu.Host
		}
		return "[redacted-url]"
	})
	if u, perr := url.Parse(wsURL); perr == nil {
		if u.RawQuery != "" {
			msg = strings.ReplaceAll(msg, u.RawQuery, "[redacted]")
		}
		if u.User != nil {
			msg = strings.ReplaceAll(msg, u.User.String(), "[redacted]")
		}
	}
	return fmt.Errorf("dial CDP (%s): %s", host, msg)
}

// DialCDP connects to a Kernel browser CDP WebSocket URL and attaches to a page target.
func DialCDP(ctx context.Context, wsURL string, headers http.Header) (*CDPClient, error) {
	opts := &websocket.DialOptions{HTTPHeader: headers}
	conn, _, err := websocket.Dial(ctx, wsURL, opts)
	if err != nil {
		return nil, RedactCDPError(wsURL, err)
	}
	conn.SetReadLimit(32 << 20) // 32 MiB for high-res screencast frames

	c := &CDPClient{
		conn:    conn,
		pending: make(map[int64]*pendingCall),
		events:  make(chan CDPEvent, 32),
		done:    make(chan struct{}),
	}
	go c.readLoop()

	if err := c.AttachActivePage(ctx); err != nil {
		_ = c.Close()
		return nil, err
	}
	return c, nil
}

func (c *CDPClient) Events() <-chan CDPEvent {
	return c.events
}

func (c *CDPClient) Close() error {
	var err error
	c.once.Do(func() {
		close(c.done)
		err = c.conn.Close(websocket.StatusNormalClosure, "detach")
	})
	return err
}

// CurrentSession returns the currently attached page CDP sessionId and targetId.
func (c *CDPClient) CurrentSession() (sessionID, targetID string) {
	c.sessionMu.RLock()
	defer c.sessionMu.RUnlock()
	return c.sessionID, c.targetID
}

func (c *CDPClient) setSession(sessionID, targetID string) {
	c.sessionMu.Lock()
	c.sessionID = sessionID
	c.targetID = targetID
	c.pendingSessionID = ""
	c.pendingTargetID = ""
	c.pendingInvalidated = false
	c.sessionMu.Unlock()
}

func (c *CDPClient) setPending(sessionID, targetID string) {
	c.sessionMu.Lock()
	c.pendingSessionID = sessionID
	c.pendingTargetID = targetID
	c.pendingInvalidated = false
	c.sessionMu.Unlock()
}

func (c *CDPClient) sessionSnapshot() (activeSess, activeTarget, pendingSess, pendingTarget string) {
	c.sessionMu.RLock()
	activeSess = c.sessionID
	activeTarget = c.targetID
	pendingSess = c.pendingSessionID
	pendingTarget = c.pendingTargetID
	c.sessionMu.RUnlock()
	return
}

// handleTargetLifecycle atomically checks both the pending replacement and active session
// under sessionMu (the same lock held by CommitPreparedPage) so a close event can never
// slip between pending invalidation and active promotion.
// Session ID takes precedence when supplied; target ID is used only for target-only events.
func (c *CDPClient) handleTargetLifecycle(detachedSess, detachedTarget string) bool {
	c.sessionMu.Lock()
	defer c.sessionMu.Unlock()
	match := func(sess, target string) bool {
		if detachedSess != "" {
			return sess != "" && detachedSess == sess
		}
		return target != "" && detachedTarget == target
	}
	if c.pendingSessionID != "" && match(c.pendingSessionID, c.pendingTargetID) {
		c.pendingInvalidated = true
	}
	return match(c.sessionID, c.targetID)
}

// collectPageTargets returns candidate user page targets ordered with non-blank pages first,
// excluding devtools/extension targets unless no user pages exist.
func collectPageTargets(targets []targetInfo, excludeID string) []targetInfo {
	var primary, blank, internal []targetInfo
	for _, t := range targets {
		if t.Type != "page" || t.TargetID == "" || t.TargetID == excludeID {
			continue
		}
		if strings.HasPrefix(t.URL, "devtools://") || strings.HasPrefix(t.URL, "chrome-extension://") {
			internal = append(internal, t)
			continue
		}
		if t.URL != "" && t.URL != "about:blank" {
			primary = append(primary, t)
		} else {
			blank = append(blank, t)
		}
	}
	out := make([]targetInfo, 0, len(primary)+len(blank)+len(internal))
	out = append(out, primary...)
	out = append(out, blank...)
	if len(out) == 0 {
		out = append(out, internal...)
	}
	return out
}

func (c *CDPClient) isSessionVisible(ctx context.Context, sessionID string) bool {
	probeCtx, cancel := context.WithTimeout(ctx, 500*time.Millisecond)
	defer cancel()
	var res struct {
		Result struct {
			Value bool `json:"value"`
		} `json:"result"`
	}
	err := c.call(probeCtx, sessionID, "Runtime.evaluate", map[string]any{
		"expression":    `document.visibilityState === "visible"`,
		"returnByValue": true,
	}, &res)
	return err == nil && res.Result.Value
}

type pageProbe struct {
	sessionID string
	visible   bool
}

// probePageTargets attaches to every candidate and checks its visibility in parallel.
// Results keep candidate order; sessionID is empty when attaching failed.
func (c *CDPClient) probePageTargets(ctx context.Context, candidates []targetInfo) []pageProbe {
	probes := make([]pageProbe, len(candidates))
	var wg sync.WaitGroup
	for i, t := range candidates {
		wg.Add(1)
		go func(i int, targetID string) {
			defer wg.Done()
			var attached struct {
				SessionID string `json:"sessionId"`
			}
			if err := c.callBrowser(ctx, "Target.attachToTarget", map[string]any{
				"targetId": targetID,
				"flatten":  true,
			}, &attached); err != nil || attached.SessionID == "" {
				return
			}
			probes[i] = pageProbe{
				sessionID: attached.SessionID,
				visible:   c.isSessionVisible(ctx, attached.SessionID),
			}
		}(i, t.TargetID)
	}
	wg.Wait()
	return probes
}

// AttachActivePage discovers and attaches to the foreground visible page target
// (or creates one if none exist). Safe to call again after a tab closes.
func (c *CDPClient) AttachActivePage(ctx context.Context) error {
	_, prevTargetID := c.CurrentSession()
	return c.attachPage(ctx, prevTargetID, true)
}

// PreparedPage holds a newly attached replacement page target that has not yet
// replaced the active session or stopped the previous screencast.
type PreparedPage struct {
	SessionID string
	TargetID  string
	URL       string
	Title     string
}

// PrepareNextPage attaches and enables the next page target in the ordered target list
// (wrapping at the end) without stopping or detaching the currently active session.
// Returns (nil, nil) on a single-tab browser.
func (c *CDPClient) PrepareNextPage(ctx context.Context) (*PreparedPage, error) {
	_, prevTargetID := c.CurrentSession()
	var targetsRes struct {
		TargetInfos []targetInfo `json:"targetInfos"`
	}
	if err := c.callBrowser(ctx, "Target.getTargets", nil, &targetsRes); err != nil {
		return nil, err
	}
	candidates := collectPageTargets(targetsRes.TargetInfos, "")
	if len(candidates) <= 1 {
		return nil, nil
	}

	nextIdx := 0
	for i, t := range candidates {
		if t.TargetID == prevTargetID {
			nextIdx = (i + 1) % len(candidates)
			break
		}
	}
	next := candidates[nextIdx]
	if next.TargetID == prevTargetID {
		return nil, nil
	}

	var attached struct {
		SessionID string `json:"sessionId"`
	}
	if err := c.callBrowser(ctx, "Target.attachToTarget", map[string]any{
		"targetId": next.TargetID,
		"flatten":  true,
	}, &attached); err != nil {
		return nil, fmt.Errorf("attach CDP page target %s: %w", next.TargetID, err)
	}
	c.setPending(attached.SessionID, next.TargetID)
	if err := c.call(ctx, attached.SessionID, "Page.enable", nil, nil); err != nil {
		c.setPending("", "")
		_ = c.callBrowser(ctx, "Target.detachFromTarget", map[string]any{"sessionId": attached.SessionID}, nil)
		return nil, fmt.Errorf("Page.enable on %s: %w", next.TargetID, err)
	}
	return &PreparedPage{
		SessionID: attached.SessionID,
		TargetID:  next.TargetID,
		URL:       next.URL,
		Title:     next.Title,
	}, nil
}

// AbortPreparedPage cleans up a prepared replacement target when its screencast fails to start,
// leaving the existing active session and screencast untouched.
func (c *CDPClient) AbortPreparedPage(ctx context.Context, p *PreparedPage) {
	if p == nil || p.SessionID == "" {
		return
	}
	c.setPending("", "")
	_ = c.callBrowser(ctx, "Target.detachFromTarget", map[string]any{"sessionId": p.SessionID}, nil)
}

// CommitPreparedPage atomically promotes a prepared replacement target if it has not been
// detached/destroyed during handoff, then stops and detaches the previous session.
// Returns false if the pending target was invalidated before commit (leaving the previous session intact).
func (c *CDPClient) CommitPreparedPage(ctx context.Context, p *PreparedPage) bool {
	if p == nil {
		return false
	}
	c.sessionMu.Lock()
	if c.pendingSessionID != p.SessionID || c.pendingInvalidated {
		c.pendingSessionID = ""
		c.pendingTargetID = ""
		c.pendingInvalidated = false
		c.sessionMu.Unlock()
		_ = c.callBrowser(ctx, "Target.detachFromTarget", map[string]any{"sessionId": p.SessionID}, nil)
		return false
	}
	prevSessionID := c.sessionID
	c.sessionID = p.SessionID
	c.targetID = p.TargetID
	c.pendingSessionID = ""
	c.pendingTargetID = ""
	c.pendingInvalidated = false
	c.sessionMu.Unlock()

	if prevSessionID != "" && prevSessionID != p.SessionID {
		_ = c.call(ctx, prevSessionID, "Page.stopScreencast", nil, nil)
		_ = c.callBrowser(ctx, "Target.detachFromTarget", map[string]any{"sessionId": prevSessionID}, nil)
	}
	// Bring the new tab to the foreground so Chrome stops throttling it and the native live view follows.
	_ = c.callBrowser(ctx, "Target.activateTarget", map[string]any{"targetId": p.TargetID}, nil)
	if p.URL != "" {
		c.emit(CDPEvent{SessionID: p.SessionID, URL: p.URL, Title: p.Title})
	}
	return true
}

func (c *CDPClient) attachPage(ctx context.Context, excludeID string, probeVisibility bool) error {
	var targetsRes struct {
		TargetInfos []targetInfo `json:"targetInfos"`
	}
	err := c.callBrowser(ctx, "Target.getTargets", nil, &targetsRes)
	if err == nil {
		_ = c.callBrowser(ctx, "Target.setDiscoverTargets", map[string]any{"discover": true}, nil)

		candidates := collectPageTargets(targetsRes.TargetInfos, excludeID)
		if len(candidates) == 0 && excludeID != "" {
			candidates = collectPageTargets(targetsRes.TargetInfos, "")
		}

		var chosenID, chosenSession, chosenURL, chosenTitle string
		if len(candidates) == 0 {
			var created struct {
				TargetID string `json:"targetId"`
			}
			if cerr := c.callBrowser(ctx, "Target.createTarget", map[string]any{"url": "about:blank"}, &created); cerr != nil {
				return fmt.Errorf("create CDP page target: %w", cerr)
			}
			var attached struct {
				SessionID string `json:"sessionId"`
			}
			if aerr := c.callBrowser(ctx, "Target.attachToTarget", map[string]any{
				"targetId": created.TargetID,
				"flatten":  true,
			}, &attached); aerr != nil {
				return fmt.Errorf("attach CDP page target %s: %w", created.TargetID, aerr)
			}
			chosenID = created.TargetID
			chosenSession = attached.SessionID
			chosenURL = "about:blank"
		} else if len(candidates) == 1 || !probeVisibility {
			t := candidates[0]
			var attached struct {
				SessionID string `json:"sessionId"`
			}
			if aerr := c.callBrowser(ctx, "Target.attachToTarget", map[string]any{
				"targetId": t.TargetID,
				"flatten":  true,
			}, &attached); aerr != nil {
				return fmt.Errorf("attach CDP page target %s: %w", t.TargetID, aerr)
			}
			chosenID = t.TargetID
			chosenSession = attached.SessionID
			chosenURL = t.URL
			chosenTitle = t.Title
		} else {
			// Probe all page targets concurrently via document.visibilityState to find the foreground
			// tab, so the scan costs one round trip plus one probe timeout regardless of tab count.
			probes := c.probePageTargets(ctx, candidates)
			chosen, fallback := -1, -1
			for i, p := range probes {
				if p.sessionID == "" {
					continue
				}
				if p.visible && chosen < 0 {
					chosen = i
				}
				if fallback < 0 {
					fallback = i
				}
			}
			if chosen < 0 {
				chosen = fallback
			}
			if chosen < 0 {
				return errors.New("failed to attach to any CDP page target")
			}
			for i, p := range probes {
				if i != chosen && p.sessionID != "" {
					_ = c.callBrowser(ctx, "Target.detachFromTarget", map[string]any{"sessionId": p.sessionID}, nil)
				}
			}
			t := candidates[chosen]
			chosenID = t.TargetID
			chosenSession = probes[chosen].sessionID
			chosenURL = t.URL
			chosenTitle = t.Title
		}

		c.setSession(chosenSession, chosenID)
		if chosenURL != "" {
			c.emit(CDPEvent{SessionID: chosenSession, URL: chosenURL, Title: chosenTitle})
		}
	}

	if err := c.callPage(ctx, "Page.enable", nil, nil); err != nil {
		return fmt.Errorf("Page.enable: %w", err)
	}
	return nil
}

func (c *CDPClient) StartScreencast(ctx context.Context, quality, maxW, maxH int) error {
	sid, _ := c.CurrentSession()
	return c.StartScreencastOn(ctx, sid, quality, maxW, maxH)
}

func (c *CDPClient) StartScreencastOn(ctx context.Context, sessionID string, quality, maxW, maxH int) error {
	params := map[string]any{
		"format":        "jpeg",
		"quality":       quality,
		"everyNthFrame": 1,
	}
	if maxW > 0 {
		params["maxWidth"] = maxW
	}
	if maxH > 0 {
		params["maxHeight"] = maxH
	}
	return c.call(ctx, sessionID, "Page.startScreencast", params, nil)
}

func (c *CDPClient) StopScreencast(ctx context.Context) error {
	return c.callPage(ctx, "Page.stopScreencast", nil, nil)
}

func (c *CDPClient) AckScreencastFrame(ctx context.Context, frameSessionID int) error {
	sid, _ := c.CurrentSession()
	return c.AckScreencastFrameOn(ctx, sid, frameSessionID)
}

func (c *CDPClient) AckScreencastFrameOn(ctx context.Context, cdpSessionID string, frameSessionID int) error {
	return c.call(ctx, cdpSessionID, "Page.screencastFrameAck", map[string]any{"sessionId": frameSessionID}, nil)
}

func (c *CDPClient) GetLayoutMetrics(ctx context.Context) (width, height int, err error) {
	var res struct {
		CSSVisualViewport struct {
			ClientWidth  float64 `json:"clientWidth"`
			ClientHeight float64 `json:"clientHeight"`
		} `json:"cssVisualViewport"`
		LayoutViewport struct {
			ClientWidth  float64 `json:"clientWidth"`
			ClientHeight float64 `json:"clientHeight"`
		} `json:"layoutViewport"`
	}
	if err := c.callPage(ctx, "Page.getLayoutMetrics", nil, &res); err != nil {
		return 0, 0, err
	}
	w := int(res.CSSVisualViewport.ClientWidth)
	h := int(res.CSSVisualViewport.ClientHeight)
	if w <= 0 || h <= 0 {
		w = int(res.LayoutViewport.ClientWidth)
		h = int(res.LayoutViewport.ClientHeight)
	}
	return w, h, nil
}

func (c *CDPClient) Navigate(ctx context.Context, targetURL string) error {
	return c.callPage(ctx, "Page.navigate", map[string]any{"url": targetURL}, nil)
}

func (c *CDPClient) Reload(ctx context.Context) error {
	return c.callPage(ctx, "Page.reload", nil, nil)
}

func (c *CDPClient) NavigateHistoryDelta(ctx context.Context, delta int) error {
	var hist struct {
		CurrentIndex int `json:"currentIndex"`
		Entries      []struct {
			ID int `json:"id"`
		} `json:"entries"`
	}
	if err := c.callPage(ctx, "Page.getNavigationHistory", nil, &hist); err != nil {
		return err
	}
	next := hist.CurrentIndex + delta
	if next < 0 || next >= len(hist.Entries) {
		return nil
	}
	return c.callPage(ctx, "Page.navigateToHistoryEntry", map[string]any{
		"entryId": hist.Entries[next].ID,
	}, nil)
}

func (c *CDPClient) DispatchMouseEvent(ctx context.Context, ev InputEvent, bx, by float64, clickCount int) error {
	params := map[string]any{
		"type":      ev.MouseAction,
		"x":         bx,
		"y":         by,
		"modifiers": ev.Modifiers,
	}
	if ev.MouseAction == "mouseWheel" {
		params["deltaX"] = ev.DeltaX
		params["deltaY"] = ev.DeltaY
	} else {
		params["button"] = ev.MouseButton
		if ev.MouseAction == "mousePressed" || ev.MouseAction == "mouseReleased" {
			if clickCount < 1 {
				clickCount = 1
			}
			params["clickCount"] = clickCount
		}
	}
	// Pointer moves and wheel ticks are high-volume and order-only: send them without waiting for
	// the response so a burst of motion never stalls the viewer loop on network round trips.
	if ev.MouseAction == "mouseMoved" || ev.MouseAction == "mouseWheel" {
		sid, _ := c.CurrentSession()
		return c.send(ctx, sid, "Input.dispatchMouseEvent", params)
	}
	return c.callPage(ctx, "Input.dispatchMouseEvent", params, nil)
}

func (c *CDPClient) DispatchKeyEvent(ctx context.Context, ev InputEvent) error {
	params := map[string]any{
		"type":      ev.KeyEventType,
		"modifiers": ev.Modifiers,
	}
	if ev.Key != "" {
		params["key"] = ev.Key
	}
	if ev.Code != "" {
		params["code"] = ev.Code
	}
	if ev.Text != "" {
		params["text"] = ev.Text
		params["unmodifiedText"] = ev.Text
	}
	if ev.WindowsVirtualKeyCode != 0 {
		params["windowsVirtualKeyCode"] = ev.WindowsVirtualKeyCode
		params["nativeVirtualKeyCode"] = ev.WindowsVirtualKeyCode
	}
	return c.callPage(ctx, "Input.dispatchKeyEvent", params, nil)
}

func (c *CDPClient) InsertText(ctx context.Context, text string) error {
	return c.callPage(ctx, "Input.insertText", map[string]any{"text": text}, nil)
}

func (c *CDPClient) callBrowser(ctx context.Context, method string, params any, out any) error {
	return c.call(ctx, "", method, params, out)
}

func (c *CDPClient) callPage(ctx context.Context, method string, params any, out any) error {
	sid, _ := c.CurrentSession()
	return c.call(ctx, sid, method, params, out)
}

// send writes a command without waiting for its response; readLoop drops the unmatched reply.
func (c *CDPClient) send(ctx context.Context, sessionID, method string, params any) error {
	select {
	case <-c.done:
		return errors.New("cdp connection closed")
	default:
	}
	payload, err := json.Marshal(cdpRequest{
		ID:        c.nextID.Add(1),
		Method:    method,
		Params:    params,
		SessionID: sessionID,
	})
	if err != nil {
		return err
	}
	c.writeMu.Lock()
	defer c.writeMu.Unlock()
	return c.conn.Write(ctx, websocket.MessageText, payload)
}

func (c *CDPClient) call(ctx context.Context, sessionID, method string, params any, out any) error {
	id := c.nextID.Add(1)
	pc := &pendingCall{ch: make(chan cdpEnvelope, 1)}

	c.pendingMu.Lock()
	select {
	case <-c.done:
		c.pendingMu.Unlock()
		return errors.New("cdp connection closed")
	default:
		c.pending[id] = pc
	}
	c.pendingMu.Unlock()

	defer func() {
		c.pendingMu.Lock()
		delete(c.pending, id)
		c.pendingMu.Unlock()
	}()

	payload, err := json.Marshal(cdpRequest{
		ID:        id,
		Method:    method,
		Params:    params,
		SessionID: sessionID,
	})
	if err != nil {
		return err
	}

	c.writeMu.Lock()
	err = c.conn.Write(ctx, websocket.MessageText, payload)
	c.writeMu.Unlock()
	if err != nil {
		return err
	}

	select {
	case resp, ok := <-pc.ch:
		if !ok {
			return errors.New("cdp connection closed")
		}
		if resp.Error != nil {
			return resp.Error
		}
		if out != nil && len(resp.Result) > 0 {
			if err := json.Unmarshal(resp.Result, out); err != nil {
				return fmt.Errorf("decode %s result: %w", method, err)
			}
		}
		return nil
	case <-ctx.Done():
		return ctx.Err()
	case <-c.done:
		return errors.New("cdp connection closed")
	}
}

func (c *CDPClient) readLoop() {
	defer func() {
		c.pendingMu.Lock()
		for id, pc := range c.pending {
			close(pc.ch)
			delete(c.pending, id)
		}
		c.pendingMu.Unlock()

		c.eventsMu.Lock()
		c.eventsClosed = true
		close(c.events)
		c.eventsMu.Unlock()
	}()

	for {
		_, data, err := c.conn.Read(context.Background())
		if err != nil {
			select {
			case <-c.done:
			default:
				c.emit(CDPEvent{Closed: err})
			}
			return
		}
		var env cdpEnvelope
		if err := json.Unmarshal(data, &env); err != nil {
			continue
		}
		if env.ID != 0 {
			c.pendingMu.Lock()
			pc := c.pending[env.ID]
			c.pendingMu.Unlock()
			if pc != nil {
				pc.ch <- env
			}
			continue
		}
		c.handleEvent(env)
	}
}

func (c *CDPClient) handleEvent(env cdpEnvelope) {
	// Browser-level target lifecycle events arrive without a page sessionId.
	// Classify and invalidate atomically under sessionMu so CommitPreparedPage cannot lose a close.
	switch env.Method {
	case "Target.detachedFromTarget":
		var p struct {
			SessionID string `json:"sessionId"`
			TargetID  string `json:"targetId"`
		}
		if err := json.Unmarshal(env.Params, &p); err == nil {
			if c.handleTargetLifecycle(p.SessionID, p.TargetID) {
				c.emit(CDPEvent{DetachedSessionID: p.SessionID, DetachedTargetID: p.TargetID})
			}
		}
		return
	case "Target.targetDestroyed":
		var p struct {
			TargetID string `json:"targetId"`
		}
		if err := json.Unmarshal(env.Params, &p); err == nil {
			if c.handleTargetLifecycle("", p.TargetID) {
				c.emit(CDPEvent{DetachedTargetID: p.TargetID})
			}
		}
		return
	}

	// Read active, target, and pending sessions in one atomic snapshot.
	activeSession, activeTarget, pendingSession, pendingTarget := c.sessionSnapshot()

	if activeSession != "" && env.SessionID != "" && env.SessionID != activeSession && env.SessionID != pendingSession {
		return
	}
	evSession := env.SessionID
	if evSession == "" {
		evSession = activeSession
	}
	switch env.Method {
	case "Page.screencastFrame":
		var p struct {
			Data      string             `json:"data"`
			Metadata  ScreencastMetadata `json:"metadata"`
			SessionID int                `json:"sessionId"`
		}
		if err := json.Unmarshal(env.Params, &p); err != nil {
			return
		}
		raw, err := base64.StdEncoding.DecodeString(p.Data)
		if err != nil {
			return
		}
		c.emit(CDPEvent{
			SessionID: evSession,
			Frame: &ScreencastFrame{
				Data:      raw,
				Metadata:  p.Metadata,
				SessionID: p.SessionID,
			},
		})
	case "Page.frameNavigated":
		var p struct {
			Frame struct {
				ParentID string `json:"parentId"`
				URL      string `json:"url"`
			} `json:"frame"`
		}
		if err := json.Unmarshal(env.Params, &p); err == nil && p.Frame.ParentID == "" && p.Frame.URL != "" {
			loading := true
			c.emit(CDPEvent{SessionID: evSession, URL: p.Frame.URL, Loading: &loading})
		}
	case "Page.frameStartedLoading", "Page.frameStoppedLoading":
		// Only the main frame drives loading state; a page target's main frame ID is its target ID,
		// so iframe loads (whose frame IDs differ) are ignored.
		var p struct {
			FrameID string `json:"frameId"`
		}
		_ = json.Unmarshal(env.Params, &p)
		evTarget := activeTarget
		if evSession != "" && evSession == pendingSession {
			evTarget = pendingTarget
		}
		if p.FrameID != "" && evTarget != "" && p.FrameID != evTarget {
			return
		}
		loading := env.Method == "Page.frameStartedLoading"
		c.emit(CDPEvent{SessionID: evSession, Loading: &loading})
	case "Page.loadEventFired":
		loading := false
		c.emit(CDPEvent{SessionID: evSession, Loading: &loading})
	case "Page.javascriptDialogOpening":
		var p struct {
			Type    string `json:"type"`
			Message string `json:"message"`
		}
		if err := json.Unmarshal(env.Params, &p); err == nil {
			c.emit(CDPEvent{SessionID: evSession, Dialog: &DialogEvent{Type: p.Type, Message: p.Message}})
		}
	}
}

func (c *CDPClient) emit(ev CDPEvent) {
	c.eventsMu.RLock()
	defer c.eventsMu.RUnlock()
	if c.eventsClosed {
		return
	}
	select {
	case c.events <- ev:
	default:
		if ev.Frame != nil {
			select {
			case dropped := <-c.events:
				if dropped.Frame != nil {
					go func(cdpSess string, fid int) {
						ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
						defer cancel()
						_ = c.AckScreencastFrameOn(ctx, cdpSess, fid)
					}(dropped.SessionID, dropped.Frame.SessionID)
				}
			default:
			}
			select {
			case c.events <- ev:
			default:
				go func(cdpSess string, fid int) {
					ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
					defer cancel()
					_ = c.AckScreencastFrameOn(ctx, cdpSess, fid)
				}(ev.SessionID, ev.Frame.SessionID)
			}
		}
	}
}
