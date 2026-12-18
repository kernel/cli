package browserview

import (
	"context"
	"crypto/rand"
	"encoding/base64"
	"encoding/hex"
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
	DocGen            uint64
	Frame             *ScreencastFrame
	URL               string
	Title             string
	Navigated         bool // true only on Page.frameNavigated (not initial target metadata)
	Loading           *bool
	Dialog            *DialogEvent
	CursorShape       string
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

// cdpMailbox separates reliable control events (never dropped) from high-frequency
// per-session latest-wins frames and cursor updates. notify is never closed so
// pop() can safely re-signal after close() without panicking.
type cdpMailbox struct {
	mu           sync.Mutex
	closed       bool
	control      []CDPEvent
	latestCursor *CDPEvent
	latestFrames map[string]CDPEvent // keyed by CDP sessionID so late A cannot evict static B
	frameOrder   []string
	notify       chan struct{}
}

func newCDPMailbox() *cdpMailbox {
	return &cdpMailbox{
		latestFrames: make(map[string]CDPEvent),
		notify:       make(chan struct{}, 1),
	}
}

func (m *cdpMailbox) signal() {
	select {
	case m.notify <- struct{}{}:
	default:
	}
}

func (m *cdpMailbox) hasMoreLocked() bool {
	return len(m.control) > 0 || m.latestCursor != nil || len(m.frameOrder) > 0 || m.closed
}

func (m *cdpMailbox) push(ev CDPEvent) (droppedFrame *CDPEvent) {
	m.mu.Lock()
	if m.closed {
		m.mu.Unlock()
		return nil
	}
	switch {
	case ev.Frame != nil:
		if prev, exists := m.latestFrames[ev.SessionID]; exists {
			p := prev
			droppedFrame = &p
		} else {
			m.frameOrder = append(m.frameOrder, ev.SessionID)
		}
		m.latestFrames[ev.SessionID] = ev
	case ev.CursorShape != "":
		e := ev
		m.latestCursor = &e
	default:
		// Coalesce consecutive Loading-only chatter for the same session to bound control growth.
		if ev.Loading != nil && ev.URL == "" && ev.Dialog == nil && ev.DetachedSessionID == "" && ev.DetachedTargetID == "" && ev.Closed == nil {
			if n := len(m.control); n > 0 {
				last := &m.control[n-1]
				if last.SessionID == ev.SessionID && last.Loading != nil && last.URL == "" && last.Dialog == nil && last.DetachedSessionID == "" && last.DetachedTargetID == "" && last.Closed == nil {
					last.Loading = ev.Loading
					m.signal()
					m.mu.Unlock()
					return nil
				}
			}
		}
		m.control = append(m.control, ev)
	}
	m.signal()
	m.mu.Unlock()
	return droppedFrame
}

func (m *cdpMailbox) clearCursor(sessionID string) {
	m.mu.Lock()
	if m.latestCursor != nil && (sessionID == "" || m.latestCursor.SessionID == sessionID) {
		m.latestCursor = nil
	}
	m.mu.Unlock()
}

// clearFrame drops any unconsumed screencast frame for sessionID so pre-navigation
// frames cannot paint after a document change.
func (m *cdpMailbox) clearFrame(sessionID string) *CDPEvent {
	m.mu.Lock()
	defer m.mu.Unlock()
	ev, exists := m.latestFrames[sessionID]
	if !exists {
		return nil
	}
	delete(m.latestFrames, sessionID)
	for i, sid := range m.frameOrder {
		if sid == sessionID {
			m.frameOrder = append(m.frameOrder[:i], m.frameOrder[i+1:]...)
			break
		}
	}
	return &ev
}

func (m *cdpMailbox) close() {
	m.mu.Lock()
	m.closed = true
	m.signal()
	m.mu.Unlock()
}

// pop returns one event per call (control first, then cursor, then oldest-session frame)
// and re-signals notify if more work or closure remains.
func (m *cdpMailbox) pop() (ev CDPEvent, ok bool, closed bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if len(m.control) > 0 {
		ev = m.control[0]
		m.control = m.control[1:]
		if len(m.control) == 0 {
			m.control = nil
		}
		if m.hasMoreLocked() {
			m.signal()
		}
		return ev, true, false
	}
	if m.latestCursor != nil {
		ev = *m.latestCursor
		m.latestCursor = nil
		if m.hasMoreLocked() {
			m.signal()
		}
		return ev, true, false
	}
	if len(m.frameOrder) > 0 {
		sid := m.frameOrder[0]
		m.frameOrder = m.frameOrder[1:]
		if len(m.frameOrder) == 0 {
			m.frameOrder = nil
		}
		ev = m.latestFrames[sid]
		delete(m.latestFrames, sid)
		if m.hasMoreLocked() {
			m.signal()
		}
		return ev, true, false
	}
	return CDPEvent{}, false, m.closed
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

	worldMu        sync.RWMutex
	isolatedCtxID  map[string]int                // cdp sessionID -> isolated executionContextId
	docGen         map[string]uint64             // cdp sessionID -> document generation (>=1 while active; 0 when retired)
	docTokenCtx    map[string]context.Context    // cdp sessionID -> cancelled synchronously on bumpDocGen/retireSession
	docTokenCancel map[string]context.CancelFunc // cdp sessionID -> cancel func for docTokenCtx
	grabOwnerID    string                        // unique per-viewer DOM owner attribute for grab overlay cleanup
	grabSession    string
	grabCtxID      int

	nextID atomic.Int64

	writeMu   sync.Mutex
	pendingMu sync.Mutex
	pending   map[int64]*pendingCall

	mailbox *cdpMailbox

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

	var ownerBuf [6]byte
	_, _ = rand.Read(ownerBuf[:])
	c := &CDPClient{
		conn:           conn,
		pending:        make(map[int64]*pendingCall),
		isolatedCtxID:  make(map[string]int),
		docGen:         make(map[string]uint64),
		docTokenCtx:    make(map[string]context.Context),
		docTokenCancel: make(map[string]context.CancelFunc),
		grabOwnerID:    hex.EncodeToString(ownerBuf[:]),
		mailbox:        newCDPMailbox(),
		done:           make(chan struct{}),
	}
	go c.readLoop()

	if err := c.AttachActivePage(ctx); err != nil {
		_ = c.Close()
		return nil, err
	}
	return c, nil
}

// Notify returns a channel signaled whenever CDP events are ready or the stream closes.
func (c *CDPClient) Notify() <-chan struct{} {
	return c.mailbox.notify
}

// PopEvent drains the next queued CDP event (reliable control events before coalesced cursor/frame).
func (c *CDPClient) PopEvent() (ev CDPEvent, ok bool, closed bool) {
	return c.mailbox.pop()
}

func (c *CDPClient) Close() error {
	var err error
	c.once.Do(func() {
		c.cancelAllDocTokens()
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
func (c *CDPClient) handleTargetLifecycle(detachedSess, detachedTarget string) (bool, []string) {
	c.sessionMu.Lock()
	defer c.sessionMu.Unlock()
	match := func(sess, target string) bool {
		if detachedSess != "" {
			return sess != "" && detachedSess == sess
		}
		return target != "" && detachedTarget == target
	}
	var retired []string
	if c.pendingSessionID != "" && match(c.pendingSessionID, c.pendingTargetID) {
		c.pendingInvalidated = true
		retired = append(retired, c.pendingSessionID)
	}
	activeMatched := match(c.sessionID, c.targetID)
	if activeMatched && c.sessionID != "" {
		retired = append(retired, c.sessionID)
	}
	if detachedSess != "" && !activeMatched && (len(retired) == 0 || retired[0] != detachedSess) {
		retired = append(retired, detachedSess)
	}
	return activeMatched, retired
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
	c.installCursorWatcher(ctx, attached.SessionID, next.TargetID)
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
	c.retireSession(p.SessionID)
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
		c.worldMu.Lock()
		delete(c.isolatedCtxID, prevSessionID)
		c.worldMu.Unlock()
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
	sid, tid := c.CurrentSession()
	c.installCursorWatcher(ctx, sid, tid)
	return nil
}

// ensureIsolatedWorld creates (or refreshes) the private execution world for frameID
// so untrusted page scripts cannot invoke our CDP bindings. Returns 0 when unsupported.
func (c *CDPClient) ensureIsolatedWorld(ctx context.Context, sessionID, frameID string) int {
	if frameID == "" {
		return 0
	}
	var res struct {
		ExecutionContextID int `json:"executionContextId"`
	}
	if err := c.call(ctx, sessionID, "Page.createIsolatedWorld", map[string]any{
		"frameId":             frameID,
		"worldName":           isolatedWorldName,
		"grantUniveralAccess": false,
	}, &res); err != nil || res.ExecutionContextID <= 0 {
		return 0
	}
	c.worldMu.Lock()
	if c.isolatedCtxID == nil {
		c.isolatedCtxID = make(map[string]int)
	}
	c.isolatedCtxID[sessionID] = res.ExecutionContextID
	c.worldMu.Unlock()
	return res.ExecutionContextID
}

// installCursorWatcher sets up the best-effort OSC 22 cursor binding and watcher on sessionID.
// Failures are ignored because mock servers or restricted pages may not expose Runtime.*.
func (c *CDPClient) installCursorWatcher(ctx context.Context, sessionID, frameID string) {
	_ = c.call(ctx, sessionID, "Runtime.enable", nil, nil)
	_ = c.call(ctx, sessionID, "Runtime.addBinding", map[string]any{
		"name":                 cursorBindingName,
		"executionContextName": isolatedWorldName,
	}, nil)
	_ = c.call(ctx, sessionID, "Page.addScriptToEvaluateOnNewDocument", map[string]any{
		"source":    cursorWatcherScript,
		"worldName": isolatedWorldName,
	}, nil)
	ctxID := c.ensureIsolatedWorld(ctx, sessionID, frameID)
	if ctxID <= 0 {
		return
	}
	_ = c.call(ctx, sessionID, "Runtime.evaluate", map[string]any{
		"expression": buildGrabCancelScript(c.grabOwnerID) + ";" + cursorWatcherScript,
		"contextId":  ctxID,
	}, nil)
}

// DocGen returns the current document generation for sessionID (>=1 for tracked live
// documents; 0 once retired or untracked).
func (c *CDPClient) DocGen(sessionID string) uint64 {
	c.worldMu.RLock()
	defer c.worldMu.RUnlock()
	return c.docGen[sessionID]
}

// ensureDocGenLocked guarantees a live session starts at generation >= 1 so 0 uniquely
// denotes a retired/untracked session.
func (c *CDPClient) ensureDocGenLocked(sessionID string) uint64 {
	if c.docGen == nil {
		c.docGen = make(map[string]uint64)
	}
	if c.docGen[sessionID] == 0 {
		c.docGen[sessionID] = 1
	}
	return c.docGen[sessionID]
}

// liveDocState returns the active document generation (>=1) and its cancellation token
// for sessionID, or ok=false if sessionID has no live document (untracked or retired).
func (c *CDPClient) liveDocState(sessionID string) (uint64, context.Context, bool) {
	c.worldMu.Lock()
	defer c.worldMu.Unlock()
	gen := c.docGen[sessionID]
	if gen == 0 {
		return 0, nil, false
	}
	if c.docTokenCtx == nil {
		c.docTokenCtx = make(map[string]context.Context)
		c.docTokenCancel = make(map[string]context.CancelFunc)
	}
	ctx := c.docTokenCtx[sessionID]
	if ctx == nil {
		var cancel context.CancelFunc
		ctx, cancel = context.WithCancel(context.Background())
		c.docTokenCtx[sessionID] = ctx
		c.docTokenCancel[sessionID] = cancel
	}
	return gen, ctx, true
}

func (c *CDPClient) bumpDocGen(sessionID string) {
	c.worldMu.Lock()
	c.ensureDocGenLocked(sessionID)
	c.docGen[sessionID]++
	if cancel := c.docTokenCancel[sessionID]; cancel != nil {
		cancel()
		delete(c.docTokenCancel, sessionID)
		delete(c.docTokenCtx, sessionID)
	}
	if c.grabSession == sessionID {
		c.grabSession = ""
		c.grabCtxID = 0
	}
	c.worldMu.Unlock()
}

// retireSession cancels any live document token and removes all per-session state so
// detached or aborted probe sessions never retain map entries and DocGen returns 0.
func (c *CDPClient) retireSession(sessionID string) {
	if sessionID == "" {
		return
	}
	c.worldMu.Lock()
	if cancel := c.docTokenCancel[sessionID]; cancel != nil {
		cancel()
	}
	delete(c.docTokenCancel, sessionID)
	delete(c.docTokenCtx, sessionID)
	delete(c.isolatedCtxID, sessionID)
	delete(c.docGen, sessionID)
	if c.grabSession == sessionID {
		c.grabSession = ""
		c.grabCtxID = 0
	}
	c.worldMu.Unlock()
}

func (c *CDPClient) cancelAllDocTokens() {
	c.worldMu.Lock()
	for sid, cancel := range c.docTokenCancel {
		if cancel != nil {
			cancel()
		}
		delete(c.docTokenCancel, sid)
		delete(c.docTokenCtx, sid)
	}
	for sid := range c.docGen {
		delete(c.docGen, sid)
	}
	c.grabSession = ""
	c.grabCtxID = 0
	c.worldMu.Unlock()
}

func (c *CDPClient) dropPendingFrame(sessionID string) {
	if c.mailbox == nil {
		return
	}
	if dropped := c.mailbox.clearFrame(sessionID); dropped != nil && dropped.Frame != nil {
		go func(cdpSess string, fid int) {
			ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
			defer cancel()
			_ = c.AckScreencastFrameOn(ctx, cdpSess, fid)
		}(dropped.SessionID, dropped.Frame.SessionID)
	}
}

// StartGrab installs the highlight/pick helpers in a private isolated world (fail-closed)
// and returns the pinned CDP session ID, document generation, and document-lifetime context.
func (c *CDPClient) StartGrab(ctx context.Context) (sessionID string, docGen uint64, docCtx context.Context, err error) {
	sid, tid := c.CurrentSession()
	// Pin the live document generation/token BEFORE any RPC so a detach or navigation
	// arriving mid-RPC prevents publishing stale grab state or recreating a retired docGen.
	gen, dctx, ok := c.liveDocState(sid)
	if !ok {
		return "", 0, nil, errors.New("no live document generation for element picker")
	}

	_ = c.call(ctx, sid, "Runtime.enable", nil, nil)
	ctxID := c.ensureIsolatedWorld(ctx, sid, tid)
	if ctxID <= 0 {
		return "", 0, nil, errors.New("could not create isolated world for element picker")
	}

	var res struct {
		Result struct {
			Value any `json:"value"`
		} `json:"result"`
		ExceptionDetails *struct {
			Text string `json:"text"`
		} `json:"exceptionDetails"`
	}
	if err := c.call(ctx, sid, "Runtime.evaluate", map[string]any{
		"expression":    buildGrabInstallScript(c.grabOwnerID),
		"contextId":     ctxID,
		"returnByValue": true,
	}, &res); err != nil {
		return "", 0, nil, err
	}
	if res.ExceptionDetails != nil {
		return "", 0, nil, fmt.Errorf("grab overlay failed: %s", res.ExceptionDetails.Text)
	}
	if val, ok := res.Result.Value.(string); !ok || val != "active" {
		return "", 0, nil, fmt.Errorf("grab overlay did not activate: %v", res.Result.Value)
	}
	c.worldMu.Lock()
	if c.docGen[sid] != gen || c.docTokenCtx[sid] != dctx || dctx.Err() != nil {
		c.worldMu.Unlock()
		return "", 0, nil, errors.New("document changed while starting element picker")
	}
	c.grabSession = sid
	c.grabCtxID = ctxID
	c.worldMu.Unlock()
	return sid, gen, dctx, nil
}

// HoverGrab updates the highlight box inside the isolated world without dispatching any
// real mouse events to the page.
func (c *CDPClient) HoverGrab(ctx context.Context, x, y float64) error {
	c.worldMu.RLock()
	sid := c.grabSession
	ctxID := c.grabCtxID
	c.worldMu.RUnlock()
	if sid == "" || ctxID <= 0 {
		return nil
	}
	return c.send(ctx, sid, "Runtime.evaluate", map[string]any{
		"expression": buildGrabHoverScript(c.grabOwnerID, x, y),
		"contextId":  ctxID,
	})
}

// PickGrab hit-tests (x, y) inside the isolated world, tears down the highlight box
// synchronously, and returns the redacted GrabbedElement without clicking the page.
func (c *CDPClient) PickGrab(ctx context.Context, x, y float64) (GrabbedElement, bool, error) {
	c.worldMu.Lock()
	sid := c.grabSession
	ctxID := c.grabCtxID
	c.grabSession = ""
	c.grabCtxID = 0
	c.worldMu.Unlock()
	if sid == "" || ctxID <= 0 {
		return GrabbedElement{}, false, nil
	}
	var res struct {
		Result struct {
			Value any `json:"value"`
		} `json:"result"`
		ExceptionDetails *struct {
			Text string `json:"text"`
		} `json:"exceptionDetails"`
	}
	if err := c.call(ctx, sid, "Runtime.evaluate", map[string]any{
		"expression":    buildGrabPickScript(c.grabOwnerID, x, y),
		"contextId":     ctxID,
		"returnByValue": true,
	}, &res); err != nil {
		return GrabbedElement{}, false, err
	}
	if res.ExceptionDetails != nil {
		return GrabbedElement{}, false, fmt.Errorf("grab pick failed: %s", res.ExceptionDetails.Text)
	}
	raw, _ := res.Result.Value.(string)
	el, ok := parseGrabbedElement(raw)
	return el, ok, nil
}

// CancelGrab tears down the highlight overlay on its pinned isolated world.
func (c *CDPClient) CancelGrab(ctx context.Context) error {
	c.worldMu.Lock()
	sid := c.grabSession
	ctxID := c.grabCtxID
	c.grabSession = ""
	c.grabCtxID = 0
	c.worldMu.Unlock()
	if sid == "" || ctxID <= 0 {
		return nil
	}
	return c.call(ctx, sid, "Runtime.evaluate", map[string]any{
		"expression": buildGrabCancelScript(c.grabOwnerID),
		"contextId":  ctxID,
	}, nil)
}

// CaptureScreenshotClipOn captures a cropped PNG screenshot from the pinned CDP sessionID.
func (c *CDPClient) CaptureScreenshotClipOn(ctx context.Context, sessionID string, x, y, w, h float64) ([]byte, error) {
	var res struct {
		Data string `json:"data"`
	}
	if err := c.call(ctx, sessionID, "Page.captureScreenshot", map[string]any{
		"format": "png",
		"clip": map[string]any{
			"x":      x,
			"y":      y,
			"width":  w,
			"height": h,
			"scale":  1,
		},
	}, &res); err != nil {
		return nil, err
	}
	return base64.StdEncoding.DecodeString(res.Data)
}

// SetPageScaleFactorOn updates browser zoom on the pinned CDP sessionID.
func (c *CDPClient) SetPageScaleFactorOn(ctx context.Context, sessionID string, scale float64) error {
	return c.call(ctx, sessionID, "Emulation.setPageScaleFactor", map[string]any{
		"pageScaleFactor": scale,
	}, nil)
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
		// Retire all document tokens BEFORE waking pending calls or publishing Closed so
		// no in-flight capture/delivery can fall back after remote EOF.
		c.cancelAllDocTokens()

		c.pendingMu.Lock()
		for id, pc := range c.pending {
			close(pc.ch)
			delete(c.pending, id)
		}
		c.pendingMu.Unlock()

		c.mailbox.close()
	}()

	for {
		_, data, err := c.conn.Read(context.Background())
		if err != nil {
			c.cancelAllDocTokens()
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
			activeMatched, retired := c.handleTargetLifecycle(p.SessionID, p.TargetID)
			for _, sid := range retired {
				c.retireSession(sid)
				c.dropPendingFrame(sid)
			}
			if activeMatched {
				c.emit(CDPEvent{DetachedSessionID: p.SessionID, DetachedTargetID: p.TargetID})
			}
		}
		return
	case "Target.targetDestroyed":
		var p struct {
			TargetID string `json:"targetId"`
		}
		if err := json.Unmarshal(env.Params, &p); err == nil {
			activeMatched, retired := c.handleTargetLifecycle("", p.TargetID)
			for _, sid := range retired {
				c.retireSession(sid)
				c.dropPendingFrame(sid)
			}
			if activeMatched {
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
		c.worldMu.Lock()
		frameDocGen := c.ensureDocGenLocked(evSession)
		c.worldMu.Unlock()
		c.emit(CDPEvent{
			SessionID: evSession,
			DocGen:    frameDocGen,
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
			Type string `json:"type"`
		}
		if err := json.Unmarshal(env.Params, &p); err == nil && p.Frame.ParentID == "" && p.Frame.URL != "" {
			c.bumpDocGen(evSession)
			c.dropPendingFrame(evSession)
			if c.mailbox != nil {
				c.mailbox.clearCursor(evSession)
			}
			// A back/forward-cache restore reports frameNavigated after frameStoppedLoading and
			// never fires a load event, so marking it loading would stick until the next navigation.
			if p.Type == "BackForwardCacheRestore" {
				c.emit(CDPEvent{SessionID: evSession, URL: p.Frame.URL, Navigated: true})
				break
			}
			loading := true
			c.emit(CDPEvent{SessionID: evSession, URL: p.Frame.URL, Navigated: true, Loading: &loading})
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
	case "Runtime.executionContextCreated":
		var p struct {
			Context struct {
				ID      int    `json:"id"`
				Name    string `json:"name"`
				AuxData struct {
					IsDefault bool   `json:"isDefault"`
					FrameID   string `json:"frameId"`
				} `json:"auxData"`
			} `json:"context"`
		}
		if err := json.Unmarshal(env.Params, &p); err == nil && !p.Context.AuxData.IsDefault && p.Context.Name == isolatedWorldName && p.Context.ID > 0 {
			evTarget := activeTarget
			if evSession != "" && evSession == pendingSession {
				evTarget = pendingTarget
			}
			if evTarget == "" || p.Context.AuxData.FrameID == "" || p.Context.AuxData.FrameID == evTarget {
				c.worldMu.Lock()
				if c.isolatedCtxID == nil {
					c.isolatedCtxID = make(map[string]int)
				}
				c.isolatedCtxID[evSession] = p.Context.ID
				c.worldMu.Unlock()
			}
		}
	case "Runtime.executionContextDestroyed":
		var p struct {
			ExecutionContextID int `json:"executionContextId"`
		}
		if err := json.Unmarshal(env.Params, &p); err == nil && p.ExecutionContextID > 0 {
			c.worldMu.Lock()
			matched := c.isolatedCtxID[evSession] == p.ExecutionContextID
			if matched {
				delete(c.isolatedCtxID, evSession)
				if c.mailbox != nil {
					c.mailbox.clearCursor(evSession)
				}
			}
			c.worldMu.Unlock()
			if matched {
				c.bumpDocGen(evSession)
			}
		}
	case "Runtime.executionContextsCleared":
		c.bumpDocGen(evSession)
		c.dropPendingFrame(evSession)
		c.worldMu.Lock()
		delete(c.isolatedCtxID, evSession)
		c.worldMu.Unlock()
		if c.mailbox != nil {
			c.mailbox.clearCursor(evSession)
		}
	case "Runtime.bindingCalled":
		call, ok := decodeBindingCall(env.Params)
		if !ok || call.Name != cursorBindingName {
			return
		}
		c.worldMu.RLock()
		expectedCtx := c.isolatedCtxID[evSession]
		c.worldMu.RUnlock()
		if expectedCtx <= 0 || call.ExecutionContextID != expectedCtx {
			return
		}
		c.emit(CDPEvent{SessionID: evSession, CursorShape: NormalizeCursorShape(call.Payload)})
	}
}

func (c *CDPClient) emit(ev CDPEvent) {
	if c.mailbox == nil {
		return
	}
	if dropped := c.mailbox.push(ev); dropped != nil && dropped.Frame != nil {
		go func(cdpSess string, fid int) {
			ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
			defer cancel()
			_ = c.AckScreencastFrameOn(ctx, cdpSess, fid)
		}(dropped.SessionID, dropped.Frame.SessionID)
	}
}
