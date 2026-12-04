package browserview

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"image"
	_ "image/jpeg"
	_ "image/png"
	"io"
	"math"
	"net/http"
	"net/url"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"time"
	"unicode/utf8"

	"github.com/muesli/cancelreader"
	"golang.org/x/term"
)

const (
	rpcTimeout         = 5 * time.Second
	inputRPCTimeout    = 2 * time.Second
	doubleClickMaxGap  = 400 * time.Millisecond
	doubleClickMaxDist = 8.0
	loneEscFlushDelay  = 25 * time.Millisecond
	dialTimeout        = 15 * time.Second
	// reconnectLookupTimeout bounds Options.Reconnect so a stalled API call cannot wedge redials.
	reconnectLookupTimeout = 10 * time.Second
	// resizeTimeout bounds Options.ResizeViewport (a Kernel API display resize).
	resizeTimeout = 15 * time.Second
	// resizeDebounce coalesces bursts of terminal resize events into one display resize.
	resizeDebounce = 400 * time.Millisecond
	// defaultDisplayChromeHeight estimates display pixels not given to the page (tab strip,
	// toolbar, desktop panel) until it is measured: Kernel's 1920x1080 display yields a 993px page.
	defaultDisplayChromeHeight = 87

	// initialConnectRetries bounds redials when the first CDP connection fails and Reconnect is set.
	initialConnectRetries = 5
)

// Backoff between CDP redial attempts. Variables so tests can shorten them.
var (
	reconnectInitialDelay = 500 * time.Millisecond
	reconnectMaxDelay     = 2 * time.Second
)

// ErrSessionGone is returned by Options.Reconnect when the browser session no longer exists,
// which ends the viewer instead of redialing.
var ErrSessionGone = errors.New("browser session no longer exists")

func nextReconnectDelay(d time.Duration) time.Duration {
	d *= 2
	if d > reconnectMaxDelay {
		return reconnectMaxDelay
	}
	return d
}

type Options struct {
	SessionID   string
	SessionName string
	CDPURL      string
	CDPHeaders  http.Header
	LiveViewURL string
	ResumeArgv  []string
	FPS         int
	Quality     int
	FitViewport bool
	Renderer    RendererMode
	NoChrome    bool

	Stdin  *os.File
	Stdout io.Writer
	// Optional overrides for testing/non-TTY execution.
	IsTTY       *bool
	IsRemote    *bool
	IsRex       *bool
	SizeFunc    func() TermSize
	OnOpenLive  func(string) error
	OnDelete    func(context.Context) error
	ResumeToken *string

	// Reconnect, when set, makes the viewer survive CDP stream loss (for example while a vault
	// 1Password fill temporarily cuts off control surfaces). After a disconnect the viewer calls
	// Reconnect to confirm the session still exists and fetch the CDP URL to redial (empty means
	// reuse CDPURL), retrying with backoff until it succeeds, the user detaches, or Reconnect
	// returns ErrSessionGone. When nil, any CDP stream loss ends the viewer.
	Reconnect func(context.Context) (string, error)

	// ResizeViewport resizes the browser's real display to width x height pixels (for example via
	// the Kernel API). FitViewport uses it to size the page to the pane; without it FitViewport is
	// ignored and frames are letterboxed. There is deliberately no CDP Emulation fallback: an
	// emulated page smaller than its window is a common bot-detection signal.
	ResizeViewport func(ctx context.Context, width, height int) error
}

// coalesceMouseMoves drops a pointer move when the very next event is another move, so a burst of
// motion sends only its latest position.
func coalesceMouseMoves(events []InputEvent) []InputEvent {
	if len(events) < 2 {
		return events
	}
	out := events[:0:0]
	for i, ev := range events {
		if i+1 < len(events) && isMouseMove(ev) && isMouseMove(events[i+1]) {
			continue
		}
		out = append(out, ev)
	}
	return out
}

func isMouseMove(ev InputEvent) bool {
	return ev.Kind == EventMouse && ev.MouseAction == "mouseMoved"
}

// dialViaReconnect resolves the current CDP URL through opts.Reconnect and dials it.
func dialViaReconnect(ctx context.Context, opts Options) (*CDPClient, error) {
	lookupCtx, lookupCancel := context.WithTimeout(ctx, reconnectLookupTimeout)
	wsURL, err := opts.Reconnect(lookupCtx)
	lookupCancel()
	if err != nil {
		return nil, err
	}
	if wsURL == "" {
		wsURL = opts.CDPURL
	}
	dctx, cancel := context.WithTimeout(ctx, dialTimeout)
	defer cancel()
	return DialCDP(dctx, wsURL, opts.CDPHeaders)
}

func commandAllowedWhileDisconnected(ev InputEvent) bool {
	if ev.Kind != EventCommand {
		return false
	}
	switch ev.Command {
	case 'q', 'Q', 'x', 'X', 'o', 'O':
		return true
	}
	return false
}

type stdinChunk struct {
	data []byte
	at   time.Time
}

// IsRexSession reports whether the process is running inside a Rex server terminal block.
// Inside Rex, connected clients may be remote (e.g. iOS or Tailscale Mac), so local OS openers
// on the server host cannot be assumed to reach the active client.
func IsRexSession(getenv func(string) string) bool {
	return strings.EqualFold(strings.TrimSpace(getenv("TERM_PROGRAM")), "rex") || getenv("REX_BLOCK") != ""
}

// IsRemoteSession reports whether the viewer appears to run on a remote host (SSH).
func IsRemoteSession(getenv func(string) string) bool {
	return getenv("SSH_CONNECTION") != "" || getenv("SSH_TTY") != ""
}

// DefaultFPS picks 15 fps locally and 8 fps over SSH/remote sessions.
func DefaultFPS(getenv func(string) string) int {
	if IsRemoteSession(getenv) {
		return 8
	}
	return 15
}

// Run attaches the terminal to a Kernel browser session over CDP and streams
// interactive frames until the user detaches, deletes the session, or the browser closes.
func Run(ctx context.Context, opts Options) error {
	if opts.CDPURL == "" {
		return fmt.Errorf("missing CDP WebSocket URL for session %s", opts.SessionID)
	}
	if opts.Stdin == nil {
		opts.Stdin = os.Stdin
	}
	if opts.Stdout == nil {
		opts.Stdout = os.Stdout
	}
	if opts.FPS <= 0 {
		opts.FPS = DefaultFPS(os.Getenv)
	}
	if opts.Quality <= 0 || opts.Quality > 100 {
		opts.Quality = 75
	}
	if opts.Renderer == "" || opts.Renderer == RendererAuto {
		opts.Renderer = DetectRenderer(os.Getenv)
	}
	remoteSession := IsRemoteSession(os.Getenv)
	if opts.IsRemote != nil {
		remoteSession = *opts.IsRemote
	}
	rexSession := IsRexSession(os.Getenv)
	if opts.IsRex != nil {
		rexSession = *opts.IsRex
	}

	chromeRows := 1
	if opts.NoChrome {
		chromeRows = 0
	}

	var resume *ResumeReporter
	if opts.ResumeToken != nil {
		resume = NewResumeReporter(*opts.ResumeToken)
	} else {
		resume = NewResumeReporterFromEnv()
	}

	// Signal-cancelled context wraps dial, setup, and every RPC so SIGINT/SIGTERM never wedge raw mode.
	ctx, stopSignals := signal.NotifyContext(ctx, os.Interrupt, syscall.SIGTERM)
	defer stopSignals()

	isTTY := term.IsTerminal(int(opts.Stdin.Fd()))
	if opts.IsTTY != nil {
		isTTY = *opts.IsTTY
	}

	var oldState *term.State
	if isTTY {
		var err error
		oldState, err = term.MakeRaw(int(opts.Stdin.Fd()))
		if err != nil {
			return fmt.Errorf("enter terminal raw mode: %w", err)
		}
		defer func() {
			_ = term.Restore(int(opts.Stdin.Fd()), oldState)
		}()
	}

	pixelMouse := opts.Renderer == RendererKitty
	writeStr := func(s string) {
		if s != "" {
			_, _ = io.WriteString(opts.Stdout, s)
		}
	}

	enterSeq := "\x1b[?1049h\x1b[?25l\x1b[?2004h\x1b[?1004h"
	if pixelMouse {
		enterSeq += "\x1b[?1003;1016h\x1b[>7u"
	} else {
		enterSeq += "\x1b[?1003;1006h"
	}
	writeStr(enterSeq)

	exitedCleanly := false
	deletedSession := false
	defer func() {
		var leave strings.Builder
		if opts.Renderer == RendererKitty {
			leave.WriteString(DeleteKittyImage())
		}
		if pixelMouse {
			leave.WriteString("\x1b[<u\x1b[?1016l\x1b[?1003l")
		} else {
			leave.WriteString("\x1b[?1006l\x1b[?1003l")
		}
		leave.WriteString("\x1b[?1004l\x1b[?2004l\x1b[?25h\x1b[?1049l")
		if deletedSession {
			if seq, ok := resume.Clear(os.Getpid(), time.Now()); ok {
				leave.WriteString(seq)
			}
		}
		if exitedCleanly {
			leave.WriteString(EncodeOSC7501(StatusReport{State: StateClear}))
		}
		writeStr(leave.String())
	}()

	if len(opts.ResumeArgv) > 0 {
		cwd, _ := os.Getwd()
		if seq, ok := resume.Report(os.Getpid(), time.Now(), opts.ResumeArgv, cwd); ok {
			writeStr(seq)
		}
	}

	writeStr(EncodeOSC7501(StatusReport{
		State:    StateWorking,
		Progress: -1,
		Msg:      "Connecting to browser " + displaySessionLabel(opts.SessionID, opts.SessionName),
	}))

	dialCtx, dialCancel := context.WithTimeout(ctx, dialTimeout)
	cdp, err := DialCDP(dialCtx, opts.CDPURL, opts.CDPHeaders)
	dialCancel()
	if err != nil && opts.Reconnect != nil {
		delay := reconnectInitialDelay
		for attempt := 1; err != nil && attempt <= initialConnectRetries && ctx.Err() == nil && !errors.Is(err, ErrSessionGone); attempt++ {
			writeStr(EncodeOSC7501(StatusReport{
				State:    StateWorking,
				Progress: -1,
				Msg:      fmt.Sprintf("Retrying browser connection (%d/%d)", attempt, initialConnectRetries),
			}))
			select {
			case <-ctx.Done():
			case <-time.After(delay):
			}
			if ctx.Err() != nil {
				break
			}
			cdp, err = dialViaReconnect(ctx, opts)
			delay = nextReconnectDelay(delay)
		}
	}
	if err != nil {
		if ctx.Err() != nil {
			exitedCleanly = true
			return nil
		}
		writeStr(EncodeOSC7501(StatusReport{State: StateError, Msg: "CDP connect failed"}))
		return err
	}
	// cdp is replaced after a reconnect; closures below always see the current client.
	defer func() {
		_ = cdp.Close()
	}()
	connected := true
	canReconnect := opts.Reconnect != nil

	withRPC := func(timeout time.Duration, fn func(context.Context) error) error {
		rctx, cancel := context.WithTimeout(ctx, timeout)
		defer cancel()
		return fn(rctx)
	}

	getSize := opts.SizeFunc
	if getSize == nil {
		getSize = func() TermSize { return queryTermSize(int(opts.Stdin.Fd())) }
	}
	// Watch for resizes before the first size read: a pane that is still being laid out (as Rex
	// does right after creating a block) must not lose the resize that follows.
	resizeCh, stopResize := watchResize()
	defer stopResize()
	termSize := getSize()

	var vpW, vpH int
	_ = withRPC(rpcTimeout, func(rctx context.Context) error {
		w, h, merr := cdp.GetLayoutMetrics(rctx)
		if merr == nil && w > 0 && h > 0 {
			vpW, vpH = w, h
		}
		return merr
	})
	if vpW <= 0 || vpH <= 0 {
		vpW, vpH = 1280, 800
	}
	layout := ComputeLayout(termSize, vpW, vpH, chromeRows)

	fitViewport := opts.FitViewport && opts.ResizeViewport != nil
	displayW, displayH := 0, 0
	displayChromeH := defaultDisplayChromeHeight

	statusText := "live"
	var lastFrameAt time.Time
	var pendingFrame *ScreencastFrame
	frameTimer := time.NewTimer(time.Hour)
	if !frameTimer.Stop() {
		select {
		case <-frameTimer.C:
		default:
		}
	}
	defer frameTimer.Stop()
	frameTimerArmed := false

	resetFrameThrottle := func() {
		lastFrameAt = time.Time{}
		pendingFrame = nil
		if frameTimerArmed {
			if !frameTimer.Stop() {
				select {
				case <-frameTimer.C:
				default:
				}
			}
			frameTimerArmed = false
		}
	}

	// fitDisplay resizes the browser's real display so the page area matches the pane. It never
	// emulates device metrics: an emulated page smaller than its window is a bot-detection signal,
	// while a real resize keeps screen, window, and page sizes consistent. The display includes
	// Chrome's own UI, so the requested height adds the learned browser-chrome overhead.
	fitDisplay := func() {
		if !fitViewport || layout.AvailW < 64 || layout.AvailH < 64 {
			return
		}
		wantW, wantH := layout.AvailW, layout.AvailH
		resize := func(screenW, screenH int) bool {
			if screenW == displayW && screenH == displayH {
				return true
			}
			if err := withRPC(resizeTimeout, func(rctx context.Context) error {
				return opts.ResizeViewport(rctx, screenW, screenH)
			}); err != nil {
				statusText = "viewport resize failed"
				return false
			}
			displayW, displayH = screenW, screenH
			return true
		}
		if !resize(wantW, wantH+displayChromeH) {
			return
		}
		var pageW, pageH int
		_ = withRPC(rpcTimeout, func(rctx context.Context) error {
			var merr error
			pageW, pageH, merr = cdp.GetLayoutMetrics(rctx)
			return merr
		})
		// Learn the real chrome overhead once the window has taken the new width, and correct once.
		if pageW == displayW && pageH > 0 && pageH != wantH {
			if overhead := displayH - pageH; overhead >= 0 && overhead != displayChromeH {
				displayChromeH = overhead
				if resize(wantW, wantH+displayChromeH) {
					_ = withRPC(rpcTimeout, func(rctx context.Context) error {
						var merr error
						pageW, pageH, merr = cdp.GetLayoutMetrics(rctx)
						return merr
					})
				}
			}
		}
		if pageW > 0 && pageH > 0 {
			vpW, vpH = pageW, pageH
			layout = ComputeLayout(termSize, vpW, vpH, chromeRows)
		}
	}

	startStreamOn := func(sessionID string) (nextVPW, nextVPH int, nextLayout Layout, err error) {
		nextLayout = layout
		nextVPW, nextVPH = vpW, vpH
		if serr := withRPC(rpcTimeout, func(rctx context.Context) error {
			return cdp.StartScreencastOn(rctx, sessionID, opts.Quality, nextLayout.DrawW, nextLayout.DrawH)
		}); serr != nil {
			return 0, 0, Layout{}, serr
		}
		return nextVPW, nextVPH, nextLayout, nil
	}

	startStream := func() error {
		resetFrameThrottle()
		sid, _ := cdp.CurrentSession()
		nvW, nvH, nLayout, err := startStreamOn(sid)
		if err != nil {
			return err
		}
		vpW, vpH, layout = nvW, nvH, nLayout
		return nil
	}
	fitDisplay()
	if err := startStream(); err != nil {
		if ctx.Err() != nil {
			exitedCleanly = true
			return nil
		}
		writeStr(EncodeOSC7501(StatusReport{State: StateError, Msg: "Screencast start failed"}))
		return fmt.Errorf("start CDP screencast: %w", err)
	}

	// Mark idle once connected and screencasting so already-loaded pages do not spin forever.
	isLoading := false
	currentURL := ""
	writeStr(EncodeOSC7501(StatusReport{
		State:    StateIdle,
		Progress: -1,
		Msg:      displaySessionLabel(opts.SessionID, opts.SessionName),
	}))


	// Read stdin through a cancelable reader and stop it before returning. A reader left blocked
	// on the terminal would swallow replies meant for whatever runs next, such as the background
	// color query fang issues while rendering an error, wedging the process.
	var stdinSrc io.Reader = opts.Stdin
	stdinCancel, crErr := cancelreader.NewReader(opts.Stdin)
	if crErr == nil {
		stdinSrc = stdinCancel
	}
	stdinDone := make(chan struct{})
	defer func() {
		if stdinCancel == nil {
			return
		}
		stdinCancel.Cancel()
		select {
		case <-stdinDone:
		case <-time.After(250 * time.Millisecond):
		}
		_ = stdinCancel.Close()
	}()

	stdinCh := make(chan stdinChunk, 32)
	stdinErrCh := make(chan error, 1)
	go func() {
		defer close(stdinDone)
		buf := make([]byte, 4096)
		for {
			n, rerr := stdinSrc.Read(buf)
			if n > 0 {
				arrival := time.Now()
				chunk := make([]byte, n)
				copy(chunk, buf[:n])
				select {
				case stdinCh <- stdinChunk{data: chunk, at: arrival}:
				case <-ctx.Done():
					return
				}
			}
			if rerr != nil {
				select {
				case stdinErrCh <- rerr:
				case <-ctx.Done():
				}
				return
			}
		}
	}()

	parser := NewInputParser(pixelMouse)
	minFrameInterval := time.Second / time.Duration(opts.FPS)
	var lastImg image.Image

	paused := false
	urlEditMode := false
	urlSelected := false
	showLiveLink := false
	awaitingTabFrame := false
	var tabInputReadyAt time.Time
	var urlBuf strings.Builder
	frameCount := 0
	fpsWindowStart := time.Now()
	measuredFPS := 0

	effectiveChromeRows := func() int {
		if !opts.NoChrome || showLiveLink || urlEditMode {
			return 1
		}
		return 0
	}

	// Mouse press + multi-click tracking.
	mouseDownButton := ""
	mouseDownClickCount := 1
	var lastClickAt time.Time
	var lastClickX, lastClickY float64
	lastClickButton := ""
	clickStreak := 0

	renderChrome := func() string {
		if chromeRows == 0 {
			return ""
		}
		var plainLine string
		var linkSuffix string
		if urlEditMode {
			plainLine = fmt.Sprintf(" URL: %s█  (Enter: go · Esc: cancel)", urlBuf.String())
		} else {
			u := currentURL
			if u == "" {
				u = displaySessionLabel(opts.SessionID, opts.SessionName)
			}
			hint := "Ctrl+] l:url r:reload [/]:nav t:tab o:live q:detach x:delete"
			if parser.AwaitingCommand() {
				hint = "[CMD] l:url r:reload [:back ]:fwd t:tab o:live p:pause q:detach x:delete"
			} else if showLiveLink && opts.LiveViewURL != "" {
				hint = "copied (OSC 52) · "
				linkSuffix = EncodeOSC8Link(opts.LiveViewURL, "[Open Live View]")
			} else if paused {
				hint = "[PAUSED] Ctrl+] p:resume o:live q:detach"
			}
			plainLine = fmt.Sprintf(" %s | %s | %dfps | %s", truncateRunes(SanitizeSingleLine(u), 56), statusText, measuredFPS, hint)
		}
		linkVisibleLen := 0
		if linkSuffix != "" {
			linkVisibleLen = len("[Open Live View]")
		}
		maxPlain := layout.Term.Cols - linkVisibleLen
		if maxPlain < 0 {
			maxPlain = 0
			linkSuffix = ""
			linkVisibleLen = 0
		}
		if utf8.RuneCountInString(plainLine) > maxPlain {
			plainLine = truncateRunes(plainLine, maxPlain)
		}
		pad := ""
		if padN := layout.Term.Cols - utf8.RuneCountInString(plainLine) - linkVisibleLen; padN > 0 {
			pad = strings.Repeat(" ", padN)
		}
		return "\x1b[1;1H\x1b[48;5;236m\x1b[38;5;255m" + plainLine + linkSuffix + pad + "\x1b[0m"
	}

	renderFrame := func(img image.Image) error {
		var body []byte
		if opts.Renderer == RendererKitty {
			var err error
			body, err = EncodeKittyFrame(img, layout)
			if err != nil {
				return err
			}
		} else {
			body = RenderHalfblock(img, layout)
		}
		var combined bytes.Buffer
		if chrome := renderChrome(); chrome != "" {
			combined.WriteString(chrome)
		}
		combined.Write(body)
		_, err := opts.Stdout.Write(WrapSyncOutput(combined.Bytes()))
		return err
	}

	// Reserve or release row 1 dynamically in --no-chrome mode so the Kitty image never covers row 1 text/links.
	syncChromeLayout := func() {
		wantRows := effectiveChromeRows()
		if wantRows == chromeRows {
			return
		}
		chromeRows = wantRows
		layout = ComputeLayout(termSize, vpW, vpH, chromeRows)
		writeStr("\x1b[2J")
		if opts.Renderer == RendererKitty {
			writeStr(DeleteKittyImage())
		}
		if lastImg != nil {
			_ = renderFrame(lastImg)
		} else {
			writeStr(renderChrome())
		}
	}

	resetTabDisplay := func() {
		resetFrameThrottle()
		lastImg = nil
		awaitingTabFrame = true
		mouseDownButton = ""
		mouseDownClickCount = 1
		clickStreak = 0
		writeStr("\x1b[2J")
		if opts.Renderer == RendererKitty {
			writeStr(DeleteKittyImage())
		}
	}

	paintScreencastFrame := func(frame *ScreencastFrame) error {
		now := time.Now()
		lastFrameAt = now
		if frame.Metadata.DeviceWidth > 0 && frame.Metadata.DeviceHeight > 0 {
			nw := int(frame.Metadata.DeviceWidth)
			nh := int(frame.Metadata.DeviceHeight)
			if nw != vpW || nh != vpH {
				vpW, vpH = nw, nh
				layout = ComputeLayout(termSize, vpW, vpH, chromeRows)
				writeStr("\x1b[2J")
			}
		}
		img, _, err := image.Decode(bytes.NewReader(frame.Data))
		if err != nil {
			return nil
		}
		lastImg = img
		frameCount++
		if now.Sub(fpsWindowStart) >= time.Second {
			measuredFPS = frameCount
			frameCount = 0
			fpsWindowStart = now
		}
		if err := renderFrame(img); err != nil {
			return err
		}
		if awaitingTabFrame {
			awaitingTabFrame = false
			tabInputReadyAt = time.Now()
		}
		return nil
	}

	escTimer := time.NewTimer(time.Hour)
	if !escTimer.Stop() {
		select {
		case <-escTimer.C:
		default:
		}
	}
	defer escTimer.Stop()
	escTimerArmed := false
	disarmEscTimer := func() {
		if escTimerArmed {
			if !escTimer.Stop() {
				select {
				case <-escTimer.C:
				default:
				}
			}
			escTimerArmed = false
		}
	}

	writeStr(renderChrome())

	handleInputEvents := func(events []InputEvent, fallbackAt time.Time) (exitNow bool, err error) {
		events = coalesceMouseMoves(events)
		chromeDirty := false
		eventBlockedForTab := func(ev InputEvent) bool {
			if awaitingTabFrame {
				return true
			}
			if tabInputReadyAt.IsZero() {
				return false
			}
			started := ev.StartedAt
			if started.IsZero() {
				started = fallbackAt
			}
			return started.Before(tabInputReadyAt)
		}
		for _, ev := range events {
			if urlEditMode {
				done, submitted := handleURLEditEvent(ev, &urlBuf, &urlSelected)
				if done {
					urlEditMode = false
					urlSelected = false
					syncChromeLayout()
					if submitted && connected {
						target := normalizeNavURL(urlBuf.String())
						if target != "" {
							isLoading = true
							statusText = "loading"
							writeStr(EncodeOSC7501(StatusReport{
								State:    StateWorking,
								Progress: -1,
								Msg:      "Loading " + target,
							}))
							if nerr := withRPC(rpcTimeout, func(rctx context.Context) error {
								return cdp.Navigate(rctx, target)
							}); nerr != nil {
								isLoading = false
								statusText = "navigate failed"
							}
						}
					}
				}
				chromeDirty = true
				continue
			}

			// While reconnecting, drop browser input and only honor detach/delete/live-view commands.
			if !connected && !commandAllowedWhileDisconnected(ev) {
				continue
			}

			switch ev.Kind {
			case EventCommand:
				hadLiveLink := showLiveLink
				showLiveLink = false
				switch ev.Command {
				case 'q', 'Q':
					exitedCleanly = true
					return true, nil
				case 'x', 'X':
					if opts.OnDelete != nil {
						if derr := withRPC(10*time.Second, opts.OnDelete); derr != nil {
							statusText = "delete failed"
							chromeDirty = true
							continue
						}
					}
					deletedSession = true
					exitedCleanly = true
					return true, nil
				case 'l', 'L':
					urlEditMode = true
					urlSelected = true
					urlBuf.Reset()
					urlBuf.WriteString(currentURL)
					syncChromeLayout()
					chromeDirty = true
				case 'r', 'R':
					statusText = "reloading"
					_ = withRPC(rpcTimeout, cdp.Reload)
					chromeDirty = true
				case '[':
					_ = withRPC(rpcTimeout, func(rctx context.Context) error {
						return cdp.NavigateHistoryDelta(rctx, -1)
					})
				case ']':
					_ = withRPC(rpcTimeout, func(rctx context.Context) error {
						return cdp.NavigateHistoryDelta(rctx, 1)
					})
				case 't', 'T':
					var prep *PreparedPage
					perr := withRPC(rpcTimeout, func(rctx context.Context) error {
						var cerr error
						prep, cerr = cdp.PrepareNextPage(rctx)
						return cerr
					})
					if perr != nil {
						statusText = "tab switch failed"
					} else if prep != nil {
						// Start screencast on replacement and keep probe dimensions local until commit succeeds.
						nvW, nvH, nLayout, serr := startStreamOn(prep.SessionID)
						if serr != nil {
							_ = withRPC(rpcTimeout, func(rctx context.Context) error {
								cdp.AbortPreparedPage(rctx, prep)
								return nil
							})
							statusText = "tab switch failed"
						} else {
							var committed bool
							_ = withRPC(rpcTimeout, func(rctx context.Context) error {
								committed = cdp.CommitPreparedPage(rctx, prep)
								return nil
							})
							if !committed {
								statusText = "tab switch failed"
							} else {
								vpW, vpH, layout = nvW, nvH, nLayout
								paused = false
								isLoading = false
								resetTabDisplay()
								statusText = "live"
								writeStr(EncodeOSC7501(StatusReport{
									State:    StateIdle,
									Progress: -1,
									Msg:      displaySessionLabel(opts.SessionID, opts.SessionName),
								}))
							}
						}
					}
					chromeDirty = true
				case 'p', 'P':
					paused = !paused
					if paused {
						resetFrameThrottle()
						_ = withRPC(rpcTimeout, cdp.StopScreencast)
						statusText = "paused"
					} else {
						if rerr := startStream(); rerr != nil {
							statusText = "resume failed"
						} else {
							statusText = "live"
						}
					}
					chromeDirty = true
				case 'o', 'O':
					if opts.LiveViewURL == "" {
						statusText = "no live view URL (headless)"
						chromeDirty = true
						continue
					}
					opened := false
					if !rexSession && !remoteSession && opts.OnOpenLive != nil {
						if oerr := opts.OnOpenLive(opts.LiveViewURL); oerr == nil {
							opened = true
							statusText = "opened live view"
						}
					}
					if !opened {
						writeStr(EncodeOSC52Clipboard(opts.LiveViewURL))
						showLiveLink = true
						statusText = "live view"
						syncChromeLayout()
					}
					chromeDirty = true
				}
				if hadLiveLink && !showLiveLink {
					syncChromeLayout()
				}
			case EventMouse:
				if eventBlockedForTab(ev) {
					continue
				}
				var bx, by float64
				var ok bool
				if ev.IsPixels {
					bx, by, ok = MapPixelToViewport(layout, ev.X, ev.Y)
				} else {
					bx, by, ok = MapCellToViewport(layout, ev.X, ev.Y)
				}
				if !ok && ev.MouseAction == "mouseReleased" && mouseDownButton != "" {
					if ev.IsPixels {
						bx, by, ok = MapPixelToViewportClamped(layout, ev.X, ev.Y)
					} else {
						bx, by, ok = MapCellToViewportClamped(layout, ev.X, ev.Y)
					}
					if ok && ev.MouseButton == "none" {
						ev.MouseButton = mouseDownButton
					}
				}
				if !ok {
					continue
				}
				clickCount := 1
				eventAt := ev.StartedAt
				if eventAt.IsZero() {
					eventAt = fallbackAt
				}
				switch ev.MouseAction {
				case "mousePressed":
					if ev.MouseButton == lastClickButton &&
						eventAt.Sub(lastClickAt) <= doubleClickMaxGap &&
						math.Hypot(bx-lastClickX, by-lastClickY) <= doubleClickMaxDist {
						if clickStreak < 3 {
							clickStreak++
						}
					} else {
						clickStreak = 1
					}
					lastClickAt = eventAt
					lastClickX, lastClickY = bx, by
					lastClickButton = ev.MouseButton
					mouseDownButton = ev.MouseButton
					mouseDownClickCount = clickStreak
					clickCount = clickStreak
				case "mouseReleased":
					clickCount = mouseDownClickCount
					mouseDownButton = ""
					mouseDownClickCount = 1
				}
				_ = withRPC(inputRPCTimeout, func(rctx context.Context) error {
					return cdp.DispatchMouseEvent(rctx, ev, bx, by, clickCount)
				})
			case EventKey:
				if eventBlockedForTab(ev) {
					continue
				}
				_ = withRPC(inputRPCTimeout, func(rctx context.Context) error {
					return cdp.DispatchKeyEvent(rctx, ev)
				})
			case EventPaste:
				if eventBlockedForTab(ev) {
					continue
				}
				if ev.PasteText != "" {
					_ = withRPC(inputRPCTimeout, func(rctx context.Context) error {
						return cdp.InsertText(rctx, ev.PasteText)
					})
				}
			}
		}
		if chromeDirty || parser.AwaitingCommand() {
			writeStr(renderChrome())
		}
		return false, nil
	}

	armLegacyEscTimer := func() {
		// In Kitty keyboard mode, standalone Escape arrives as CSI 27 u, so raw 0x1b is always
		// a control-sequence prefix and must never be timed out as standalone Escape.
		if pixelMouse || !parser.HasPendingEscape() {
			return
		}
		wait := loneEscFlushDelay
		if pendingAt := parser.PendingEscapeAt(); !pendingAt.IsZero() {
			if elapsed := time.Since(pendingAt); elapsed >= loneEscFlushDelay {
				wait = 0
			} else {
				wait = loneEscFlushDelay - elapsed
			}
		}
		escTimer.Reset(wait)
		escTimerArmed = true
	}

	processStdinChunk := func(chunk stdinChunk) (bool, error) {
		disarmEscTimer()
		events := parser.FeedAt(chunk.data, chunk.at, false)
		exitNow, err := handleInputEvents(events, chunk.at)
		if exitNow || err != nil {
			return exitNow, err
		}
		armLegacyEscTimer()
		return false, nil
	}

	// Reconnect machinery: after the CDP stream drops, redial in the background with backoff so
	// detach/delete keys stay responsive. cdpEvents is nil while disconnected.
	type redialResult struct {
		client *CDPClient
		err    error
	}
	cdpEvents := cdp.Events()
	redialCh := make(chan redialResult)
	redialCtx, redialCancel := context.WithCancel(ctx)
	defer redialCancel()
	reconnectDelay := reconnectInitialDelay
	reconnectAttempt := 0
	reconnectTimer := time.NewTimer(time.Hour)
	if !reconnectTimer.Stop() {
		select {
		case <-reconnectTimer.C:
		default:
		}
	}
	defer reconnectTimer.Stop()

	fitTimer := time.NewTimer(time.Hour)
	if !fitTimer.Stop() {
		select {
		case <-fitTimer.C:
		default:
		}
	}
	defer fitTimer.Stop()
	fitTimerArmed := false
	armFitTimer := func() {
		if fitTimerArmed && !fitTimer.Stop() {
			select {
			case <-fitTimer.C:
			default:
			}
		}
		fitTimer.Reset(resizeDebounce)
		fitTimerArmed = true
	}

	loseConnection := func() {
		if !connected {
			return
		}
		_ = cdp.Close()
		connected = false
		cdpEvents = nil
		isLoading = false
		// Leave URL editing so detach/delete commands are not swallowed while reconnecting.
		if urlEditMode {
			urlEditMode = false
			urlSelected = false
			syncChromeLayout()
		}
		reconnectAttempt = 0
		reconnectDelay = reconnectInitialDelay
		resetFrameThrottle()
		statusText = "reconnecting"
		writeStr(EncodeOSC7501(StatusReport{
			State:    StateWorking,
			Progress: -1,
			Msg:      "Reconnecting to browser " + displaySessionLabel(opts.SessionID, opts.SessionName),
		}))
		writeStr(renderChrome())
		reconnectTimer.Reset(reconnectDelay)
	}

	markLive := func() {
		statusText = "live"
		idleMsg := currentURL
		if idleMsg == "" {
			idleMsg = displaySessionLabel(opts.SessionID, opts.SessionName)
		}
		writeStr(EncodeOSC7501(StatusReport{
			State:    StateIdle,
			Progress: -1,
			Msg:      idleMsg,
		}))
		writeStr(renderChrome())
	}

	for {
		select {
		case <-ctx.Done():
			exitedCleanly = true
			return nil
		case rerr := <-stdinErrCh:
			if rerr == io.EOF {
				exitedCleanly = true
				return nil
			}
			return rerr
		case <-escTimer.C:
			escTimerArmed = false
			if pixelMouse || !parser.HasPendingEscape() {
				continue
			}
			pendingAt := parser.PendingEscapeAt()
			// Resolve against arrival order: if a continuation chunk is already queued in stdinCh
			// within loneEscFlushDelay of the ESC byte, feed it instead of flushing standalone Escape.
			select {
			case nextChunk := <-stdinCh:
				if !pendingAt.IsZero() && nextChunk.at.Sub(pendingAt) <= loneEscFlushDelay {
					exitNow, err := processStdinChunk(nextChunk)
					if exitNow || err != nil {
						return err
					}
					continue
				}
				if flushed := parser.FlushPendingEscape(); len(flushed) > 0 {
					exitNow, err := handleInputEvents(flushed, pendingAt)
					if exitNow || err != nil {
						return err
					}
				}
				exitNow, err := processStdinChunk(nextChunk)
				if exitNow || err != nil {
					return err
				}
			default:
				if flushed := parser.FlushPendingEscape(); len(flushed) > 0 {
					exitNow, err := handleInputEvents(flushed, pendingAt)
					if exitNow || err != nil {
						return err
					}
				}
			}
		case <-frameTimer.C:
			frameTimerArmed = false
			if pendingFrame != nil && !paused {
				f := pendingFrame
				pendingFrame = nil
				if err := paintScreencastFrame(f); err != nil {
					return err
				}
			}
		case <-resizeCh:
			newSize := getSize()
			if newSize == termSize {
				continue
			}
			termSize = newSize
			layout = ComputeLayout(termSize, vpW, vpH, chromeRows)
			writeStr("\x1b[2J")
			if opts.Renderer == RendererKitty {
				writeStr(DeleteKittyImage())
			}
			if fitViewport {
				// Each display resize is an API call; wait for the pane to settle first.
				armFitTimer()
			} else if connected {
				_ = withRPC(rpcTimeout, cdp.StopScreencast)
				_ = startStream()
			}
			if lastImg != nil {
				_ = renderFrame(lastImg)
			} else {
				writeStr(renderChrome())
			}

		case <-fitTimer.C:
			fitTimerArmed = false
			fitDisplay()
			if connected && !paused {
				_ = withRPC(rpcTimeout, cdp.StopScreencast)
				_ = startStream()
			}
			writeStr("\x1b[2J")
			if opts.Renderer == RendererKitty {
				writeStr(DeleteKittyImage())
			}
			writeStr(renderChrome())

		case chunk := <-stdinCh:
			exitNow, err := processStdinChunk(chunk)
			if exitNow || err != nil {
				return err
			}

		case <-reconnectTimer.C:
			if connected {
				continue
			}
			reconnectAttempt++
			go func() {
				c, derr := dialViaReconnect(redialCtx, opts)
				select {
				case redialCh <- redialResult{client: c, err: derr}:
				case <-redialCtx.Done():
					if c != nil {
						_ = c.Close()
					}
				}
			}()

		case res := <-redialCh:
			if res.err != nil {
				if errors.Is(res.err, ErrSessionGone) {
					writeStr(EncodeOSC7501(StatusReport{State: StateError, Msg: "Browser session closed"}))
					return nil
				}
				if ctx.Err() != nil {
					exitedCleanly = true
					return nil
				}
				statusText = fmt.Sprintf("reconnecting (attempt %d)", reconnectAttempt+1)
				writeStr(renderChrome())
				reconnectDelay = nextReconnectDelay(reconnectDelay)
				reconnectTimer.Reset(reconnectDelay)
				continue
			}
			cdp = res.client
			cdpEvents = cdp.Events()
			connected = true
			if paused {
				// Connected again: clear the "Reconnecting" working state even though frames stay paused.
				markLive()
				statusText = "paused"
				writeStr(renderChrome())
				continue
			}
			if serr := startStream(); serr != nil {
				loseConnection()
				continue
			}
			markLive()

		case ev, ok := <-cdpEvents:
			if !ok {
				if canReconnect {
					loseConnection()
					continue
				}
				writeStr(EncodeOSC7501(StatusReport{State: StateError, Msg: "Browser session closed"}))
				return nil
			}
			if ev.Closed != nil {
				if canReconnect {
					loseConnection()
					continue
				}
				writeStr(EncodeOSC7501(StatusReport{State: StateError, Msg: "Browser disconnected"}))
				return fmt.Errorf("CDP stream closed: %w", ev.Closed)
			}
			curSess, curTarget := cdp.CurrentSession()
			if ev.DetachedSessionID != "" || ev.DetachedTargetID != "" {
				// Match by CDP session ID whenever present; fall back to target ID only for target-only events.
				matches := false
				if ev.DetachedSessionID != "" {
					matches = ev.DetachedSessionID == curSess
				} else {
					matches = ev.DetachedTargetID == curTarget
				}
				if !matches {
					continue
				}
				paused = false
				isLoading = false
				resetTabDisplay()
				statusText = "reattaching tab"
				writeStr(renderChrome())
				if rerr := withRPC(rpcTimeout, cdp.AttachActivePage); rerr != nil {
					if canReconnect {
						loseConnection()
						continue
					}
					writeStr(EncodeOSC7501(StatusReport{State: StateError, Msg: "Tab closed"}))
					return fmt.Errorf("reattach after tab close: %w", rerr)
				}
				if serr := startStream(); serr != nil {
					if canReconnect {
						loseConnection()
						continue
					}
					statusText = "stream failed"
					writeStr(EncodeOSC7501(StatusReport{State: StateError, Msg: "Screencast restart failed"}))
					writeStr(renderChrome())
					return fmt.Errorf("restart screencast after tab close: %w", serr)
				}
				markLive()
				continue
			}
			// Discard stale page events emitted by a previously attached CDP session.
			if ev.SessionID != "" && curSess != "" && ev.SessionID != curSess {
				continue
			}
			if ev.URL != "" {
				currentURL = ev.URL
				writeStr(EncodeOSC2Title(formatTabTitle(ev.Title, ev.URL, opts.SessionName)))
				if !isLoading {
					writeStr(EncodeOSC7501(StatusReport{
						State:    StateIdle,
						Progress: -1,
						Msg:      currentURL,
					}))
				}
			}
			if ev.Dialog != nil {
				statusText = "dialog: " + ev.Dialog.Type
				writeStr(EncodeOSC7501(StatusReport{
					State:    StateBlocked,
					Kind:     KindQuestion,
					Progress: -1,
					Msg:      "Browser dialog: " + ev.Dialog.Message,
				}))
				writeStr(renderChrome())
			}
			if ev.Loading != nil {
				isLoading = *ev.Loading
				if isLoading {
					statusText = "loading"
					writeStr(EncodeOSC7501(StatusReport{
						State:    StateWorking,
						Progress: -1,
						Msg:      "Loading " + currentURL,
					}))
				} else {
					statusText = "live"
					writeStr(EncodeOSC7501(StatusReport{
						State:    StateIdle,
						Progress: -1,
						Msg:      currentURL,
					}))
				}
				writeStr(renderChrome())
			}
			if ev.Frame != nil {
				// Always ack immediately so Chromium's compositor never stalls.
				_ = withRPC(inputRPCTimeout, func(rctx context.Context) error {
					return cdp.AckScreencastFrame(rctx, ev.Frame.SessionID)
				})
				if paused {
					continue
				}
				now := time.Now()
				if !lastFrameAt.IsZero() && now.Sub(lastFrameAt) < minFrameInterval {
					// Retain the newest throttled frame and paint it when the interval elapses.
					pendingFrame = ev.Frame
					if !frameTimerArmed {
						frameTimer.Reset(minFrameInterval - now.Sub(lastFrameAt))
						frameTimerArmed = true
					}
					continue
				}
				pendingFrame = nil
				if frameTimerArmed {
					if !frameTimer.Stop() {
						select {
						case <-frameTimer.C:
						default:
						}
					}
					frameTimerArmed = false
				}
				if err := paintScreencastFrame(ev.Frame); err != nil {
					return err
				}
			}
		}
	}
}

func handleURLEditEvent(ev InputEvent, buf *strings.Builder, selected *bool) (done bool, submitted bool) {
	switch ev.Kind {
	case EventPaste:
		if *selected {
			buf.Reset()
			*selected = false
		}
		buf.WriteString(SanitizeSingleLine(ev.PasteText))
	case EventKey:
		if ev.KeyEventType == "keyUp" {
			return false, false
		}
		switch ev.Key {
		case "Escape":
			return true, false
		case "Enter":
			return true, true
		case "Backspace":
			if *selected {
				buf.Reset()
				*selected = false
				return false, false
			}
			s := buf.String()
			if len(s) > 0 {
				runes := []rune(s)
				buf.Reset()
				buf.WriteString(string(runes[:len(runes)-1]))
			}
		default:
			if ev.Modifiers == CDPModCtrl && (ev.Key == "u" || ev.Key == "U") {
				buf.Reset()
				*selected = false
			} else if ev.Text != "" {
				if *selected {
					buf.Reset()
					*selected = false
				}
				buf.WriteString(SanitizeSingleLine(ev.Text))
			}
		}
	}
	return false, false
}

func truncateRunes(s string, maxRunes int) string {
	if maxRunes <= 0 {
		return ""
	}
	count := 0
	for i := range s {
		if count == maxRunes {
			return s[:i]
		}
		count++
	}
	return s
}

func normalizeNavURL(raw string) string {
	s := strings.TrimSpace(raw)
	if s == "" {
		return ""
	}
	if !strings.Contains(s, "://") {
		return "https://" + s
	}
	return s
}

func formatTabTitle(pageTitle, rawURL, sessionName string) string {
	host := ""
	if u, err := url.Parse(rawURL); err == nil && u.Host != "" {
		host = u.Host
	}
	if pageTitle != "" && host != "" {
		return pageTitle + " — " + host
	}
	if pageTitle != "" {
		return pageTitle
	}
	if host != "" {
		return host
	}
	if sessionName != "" {
		return sessionName
	}
	return "Kernel Browser"
}

func displaySessionLabel(id, name string) string {
	if name != "" {
		return name
	}
	if len(id) > 12 {
		return id[:12]
	}
	return id
}
