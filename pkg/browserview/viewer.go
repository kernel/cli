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
	"runtime"
	"strings"
	"syscall"
	"time"

	"github.com/kernel/cli/pkg/termctl"
	"github.com/mattn/go-runewidth"
	"github.com/muesli/cancelreader"
	"golang.org/x/term"
)

const (
	rpcTimeout         = 5 * time.Second
	inputRPCTimeout    = 2 * time.Second
	doubleClickMaxGap  = 400 * time.Millisecond
	doubleClickMaxDist = 8.0
	loneEscFlushDelay  = 25 * time.Millisecond
	sgrWheelHoldDelay  = 35 * time.Millisecond
	nativeScrollFresh  = 80 * time.Millisecond
	dialTimeout        = 15 * time.Second

	reconnectLookupTimeout = 10 * time.Second
	resizeTimeout          = 15 * time.Second
	resizeDebounce         = 400 * time.Millisecond

	// Estimates display pixels reserved for Chrome's own UI until measured:
	// Kernel's 1920x1080 display yields a 993px page.
	defaultDisplayChromeHeight = 87
	initialConnectRetries      = 5
)

// Backoff between CDP redial attempts (vars so tests can shorten them).
var (
	reconnectInitialDelay = 500 * time.Millisecond
	reconnectMaxDelay     = 2 * time.Second
)

// ErrSessionGone is returned by Options.Reconnect when the browser session no longer exists.
var ErrSessionGone = errors.New("browser session no longer exists")

func nextReconnectDelay(d time.Duration) time.Duration {
	return min(d*2, reconnectMaxDelay)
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

	// Optional hooks & test overrides.
	IsTTY          *bool
	IsRemote       *bool
	IsRex          *bool
	SizeFunc       func() TermSize
	OnOpenLive     func(string) error
	OnDelete       func(context.Context) error
	ResumeToken    *string
	GrabTerminal   termctl.Terminal
	GrabDir        string
	WatchZoom      func(context.Context) (events <-chan bool, recheck func(), stop func())
	NativeScrollOn *bool

	// Reconnect survives transient CDP stream drops (e.g. vault fills). Empty URL reuses CDPURL.
	Reconnect func(context.Context) (string, error)

	// ResizeViewport resizes the browser's real display via the Kernel API (no CDP emulation).
	ResizeViewport func(ctx context.Context, width, height int) error
}

// IsRexSession reports whether the process runs inside a Rex terminal block.
func IsRexSession(getenv func(string) string) bool {
	return strings.EqualFold(strings.TrimSpace(getenv("TERM_PROGRAM")), "rex") || getenv("REX_BLOCK") != ""
}

// IsRemoteSession reports whether the viewer appears to run over SSH.
func IsRemoteSession(getenv func(string) string) bool {
	return isRemoteEnv(getenv)
}

// DefaultFPS picks 15 fps locally and 8 fps over SSH.
func DefaultFPS(getenv func(string) string) int {
	if isRemoteEnv(getenv) {
		return 8
	}
	return 15
}

type stdinChunk struct {
	data []byte
	at   time.Time
}

type pendingSGRWheel struct {
	ev InputEvent
	bx float64
	by float64
}

func wheelDirIdx(delta float64) int {
	if delta > 0 {
		return 1
	}
	return 0
}

type wheelAxisState struct {
	held         *pendingSGRWheel
	lastSGRAt    [2]time.Time // [0]=negative, [1]=positive (consumable per direction)
	lastNativeAt [2]time.Time // [0]=negative, [1]=positive (per direction)
}

func (a *wheelAxisState) clear() {
	a.held = nil
	a.lastSGRAt = [2]time.Time{}
	a.lastNativeAt = [2]time.Time{}
}

type grabResultMsg struct {
	gen          uint64
	sessionID    string
	docGen       uint64
	status       string
	clipboardMsg string
}

type zoomResultMsg struct {
	gen   uint64
	scale float64
	err   error
}

type redialResult struct {
	client *CDPClient
	err    error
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
	if opts.Renderer == "" {
		opts.Renderer = RendererAuto
	}

	ctx, stopSignals := signal.NotifyContext(ctx, os.Interrupt, syscall.SIGTERM)
	defer stopSignals()

	v := &viewer{
		ctx:               ctx,
		opts:              opts,
		remoteSession:     isRemoteEnv(os.Getenv),
		rexSession:        IsRexSession(os.Getenv),
		minFrameInterval:  time.Second / time.Duration(opts.FPS),
		displayChromeH:    defaultDisplayChromeHeight,
		statusText:        "live",
		pageScale:         1.0,
		pendingZoomFactor: 1.0,
		fpsWindowStart:    time.Now(),
		grabDoneCh:        make(chan grabResultMsg, 2),
		zoomDoneCh:        make(chan zoomResultMsg, 2),
		redialCh:          make(chan redialResult),
	}
	if opts.IsRemote != nil {
		v.remoteSession = *opts.IsRemote
	}
	if opts.IsRex != nil {
		v.rexSession = *opts.IsRex
	}
	if opts.ResumeToken != nil {
		v.resume = NewResumeReporter(*opts.ResumeToken)
	} else {
		v.resume = NewResumeReporterFromEnv()
	}
	v.isTTY = term.IsTerminal(int(opts.Stdin.Fd()))
	if opts.IsTTY != nil {
		v.isTTY = *opts.IsTTY
	}
	if !opts.NoChrome {
		v.chromeRows = 1
	}

	return v.run()
}

// viewer owns all single-goroutine event-loop state for one attached browser session.
type viewer struct {
	ctx  context.Context
	opts Options

	isTTY         bool
	remoteSession bool
	rexSession    bool
	resume        *ResumeReporter

	// Terminal capabilities, transport & rendering.
	caps          Capabilities
	renderer      RendererMode
	pixelMouse    bool
	inBandResize  bool
	tmuxWrap      TmuxWrapper
	baseImageID   int
	payloadWriter *PayloadWriter
	tileGrid      *TileGrid
	cursorTracker *cursorTracker
	replyFilter   *lateReplyFilter
	probeUnread   []byte

	// CDP connection & reconnect state.
	cdp              *CDPClient
	cdpNotify        <-chan struct{}
	connected        bool
	canReconnect     bool
	redialCtx        context.Context
	redialCancel     context.CancelFunc
	redialCh         chan redialResult
	reconnectDelay   time.Duration
	reconnectAttempt int
	reconnectTimer   *time.Timer

	// Geometry & display fitting.
	getSize        func() TermSize
	termSize       TermSize
	inBandSized    bool
	vpW, vpH       int
	chromeRows     int
	layout         Layout
	fitViewport    bool
	pendingFit     bool
	displayW       int
	displayH       int
	displayChromeH int
	fitTimer       *time.Timer

	// Frame pacing & cache.
	minFrameInterval    time.Duration
	lastFrameAt         time.Time
	pendingFrame        *ScreencastFrame
	pendingFrameSession string
	pendingFrameDocGen  uint64
	frameTimer          *time.Timer
	lastImg             image.Image
	frameCount          int
	fpsWindowStart      time.Time
	measuredFPS         int

	// UI & tab state.
	currentURL       string
	statusText       string
	isLoading        bool
	paused           bool
	urlEditMode      bool
	urlSelected      bool
	urlBuf           strings.Builder
	showLiveLink     bool
	rexZoomed        bool
	recheckZoom      func()
	awaitingTabFrame bool
	awaitingDocFrame bool
	paintedSession   string
	paintedDocGen    uint64
	tabInputReadyAt  time.Time
	docInputReadyAt  time.Time
	tabGen           uint64

	// Element grab (Go-intercepted hover/click + async screenshot/delivery).
	grabActive         bool
	grabDelivering     bool
	grabSwallowButton  string
	grabFailCutoff     time.Time
	grabSuppressUntil  time.Time
	grabSuppressPixels bool
	grabSuppressX      int
	grabSuppressY      int
	grabSession        string
	grabDocGen         uint64
	grabDocCtx         context.Context
	grabTerm           termctl.Terminal
	grabGen            uint64
	grabCancel         context.CancelFunc
	grabDoneCh         chan grabResultMsg

	// Input, mouse & native macOS trackpad.
	parser              *InputParser
	escTimer            *time.Timer
	replyFlushTimer     *time.Timer
	mouseDownButton     string
	mouseDownClickCount int
	lastClickAt         time.Time
	lastClickX          float64
	lastClickY          float64
	lastClickButton     string
	clickStreak         int
	lastMouseX          float64
	lastMouseY          float64
	lastMouseAt         time.Time
	hasMousePos         bool
	focused             bool
	explicitlyBlurred   bool

	nativeScroll  *NativeScrollClient
	nativeEvents  <-chan NativeInputEvent
	wheelX        wheelAxisState
	wheelY        wheelAxisState
	sgrWheelTimer *time.Timer
	sgrWheelArmed bool

	// Coalesced pinch zoom (at most one SetPageScaleFactorOn RPC in flight).
	pageScale         float64
	pendingZoomFactor float64
	zoomInFlight      bool
	zoomDoneCh        chan zoomResultMsg

	// Shutdown flags.
	exitedCleanly  bool
	deletedSession bool
}

func (v *viewer) writeStr(s string) {
	if s != "" {
		_, _ = io.WriteString(v.opts.Stdout, s)
	}
}

func (v *viewer) writeOSC(s string) {
	if s != "" {
		v.writeStr(v.tmuxWrap.WrapString(s))
	}
}

func (v *viewer) withRPC(timeout time.Duration, fn func(context.Context) error) error {
	rctx, cancel := context.WithTimeout(v.ctx, timeout)
	defer cancel()
	return fn(rctx)
}

func (v *viewer) setupTerminal() (restore func(), err error) {
	var oldState *term.State
	if v.isTTY {
		oldState, err = term.MakeRaw(int(v.opts.Stdin.Fd()))
		if err != nil {
			return nil, fmt.Errorf("enter terminal raw mode: %w", err)
		}
	}

	if v.isTTY {
		v.caps, v.probeUnread = ProbeTerminal(v.opts.Stdin, v.opts.Stdout, os.Getenv)
	} else {
		tw := NewTmuxWrapper(os.Getenv)
		id := IdentityUnknown
		if v.rexSession {
			id = IdentityRex
		} else {
			id = identityFromEnv(os.Getenv)
		}
		v.caps = Capabilities{
			Identity:   id,
			PixelMouse: !tw.Enabled && (v.opts.Renderer == RendererKitty || (v.opts.Renderer == RendererAuto && id != IdentityUnknown)),
			Transport:  TransportInline,
			Tmux:       tw.Enabled,
		}
	}
	if v.opts.IsRex == nil && v.caps.Identity.IsRex() {
		v.rexSession = true
	}

	// Resolve RendererAuto AFTER probing. Inside tmux, pane-local CUP cannot position
	// passthrough Kitty images reliably, so auto selects halfblock and forced kitty is rejected.
	v.renderer = v.opts.Renderer
	if v.caps.Tmux {
		if v.renderer == RendererKitty {
			if oldState != nil {
				_ = term.Restore(int(v.opts.Stdin.Fd()), oldState)
			}
			return nil, errors.New("--renderer=kitty is not supported inside tmux (use --renderer=halfblock or run outside tmux)")
		}
		v.renderer = RendererHalfblock
	} else if v.renderer == RendererAuto {
		if v.caps.Identity != IdentityUnknown {
			v.renderer = RendererKitty
		} else {
			v.renderer = DetectRenderer(os.Getenv)
		}
	}

	v.tmuxWrap = TmuxWrapper{Enabled: v.caps.Tmux}
	v.baseImageID = kittyImageID
	v.payloadWriter = NewPayloadWriter(v.caps.Transport, v.tmuxWrap)
	v.pixelMouse = v.renderer == RendererKitty && v.caps.PixelMouse
	v.inBandResize = v.caps.InBandResize
	v.cursorTracker = newCursorTracker(runtime.GOOS == "darwin" && v.caps.Identity.IsGhostty())
	v.parser = NewInputParser(v.pixelMouse)

	tileMode := ParseTileMode(os.Getenv)
	if TilesEnabledForCaps(tileMode, v.renderer, v.caps, v.rexSession) {
		isRex := v.rexSession || v.caps.Identity.IsRex()
		v.tileGrid = NewTileGrid(0, isRex, 0)
		v.tileGrid.SetTilePxFunc(func(w, h int) int {
			return TilePxFor(isRex, w, h, os.Getenv)
		})
	}

	enterSeq := "\x1b[?1049h\x1b[?25l\x1b[?2004h\x1b[?1004h"
	if v.inBandResize {
		enterSeq += "\x1b[?2048h"
	}
	if v.pixelMouse {
		enterSeq += "\x1b[?1003;1016h\x1b[>7u"
	} else {
		enterSeq += "\x1b[?1003;1006h"
	}
	v.writeStr(enterSeq)

	if len(v.opts.ResumeArgv) > 0 {
		cwd, _ := os.Getwd()
		if seq, ok := v.resume.Report(os.Getpid(), time.Now(), v.opts.ResumeArgv, cwd); ok {
			v.writeOSC(seq)
		}
	}

	return func() {
		v.cancelPendingGrab()
		var leave strings.Builder
		if v.renderer == RendererKitty {
			if v.tileGrid != nil {
				leave.WriteString(v.tileGrid.Reset())
			}
			leave.Write(v.payloadWriter.DeleteImage(v.baseImageID))
		}
		if resetCur := v.cursorTracker.Reset(); resetCur != "" {
			leave.WriteString(v.tmuxWrap.WrapString(resetCur))
		}
		if v.pixelMouse {
			leave.WriteString("\x1b[<u\x1b[?1016l\x1b[?1003l")
		} else {
			leave.WriteString("\x1b[?1006l\x1b[?1003l")
		}
		if v.inBandResize {
			leave.WriteString("\x1b[?2048l")
		}
		leave.WriteString("\x1b[?1004l\x1b[?2004l\x1b[?25h\x1b[?1049l")
		if v.deletedSession {
			if seq, ok := v.resume.Clear(os.Getpid(), time.Now()); ok {
				leave.WriteString(v.tmuxWrap.WrapString(seq))
			}
		}
		if v.exitedCleanly {
			leave.WriteString(v.tmuxWrap.WrapString(EncodeOSC7501(StatusReport{State: StateClear})))
		}
		v.writeStr(leave.String())
		v.payloadWriter.Close()
		if oldState != nil {
			_ = term.Restore(int(v.opts.Stdin.Fd()), oldState)
		}
	}, nil
}

func (v *viewer) run() error {
	restore, err := v.setupTerminal()
	if err != nil {
		return err
	}
	defer restore()

	v.writeOSC(EncodeOSC7501(StatusReport{
		State:    StateWorking,
		Progress: -1,
		Msg:      "Connecting to browser " + displaySessionLabel(v.opts.SessionID, v.opts.SessionName),
	}))

	if err := v.connectInitial(); err != nil {
		if v.ctx.Err() != nil {
			v.exitedCleanly = true
			return nil
		}
		v.writeOSC(EncodeOSC7501(StatusReport{State: StateError, Msg: "CDP connect failed"}))
		return err
	}
	// Tear down any active grab overlay BEFORE closing CDP (defers run LIFO).
	defer func() { _ = v.cdp.Close() }()
	defer v.teardownGrab()

	v.getSize = v.opts.SizeFunc
	if v.getSize == nil {
		v.getSize = func() TermSize { return queryTermSize(int(v.opts.Stdin.Fd())) }
	}
	resizeCh, stopResize := watchResize()
	defer stopResize()
	v.termSize = v.getSize()

	_ = v.withRPC(rpcTimeout, func(rctx context.Context) error {
		w, h, merr := v.cdp.GetLayoutMetrics(rctx)
		if merr == nil && w > 0 && h > 0 {
			v.vpW, v.vpH = w, h
		}
		return merr
	})
	if v.vpW <= 0 || v.vpH <= 0 {
		v.vpW, v.vpH = 1280, 800
	}
	v.layout = ComputeLayout(v.termSize, v.vpW, v.vpH, v.chromeRows)
	v.fitViewport = v.opts.FitViewport && v.opts.ResizeViewport != nil

	v.frameTimer = stoppedTimer()
	defer v.frameTimer.Stop()
	v.escTimer = stoppedTimer()
	defer v.escTimer.Stop()
	v.fitTimer = stoppedTimer()
	defer v.fitTimer.Stop()
	v.reconnectTimer = stoppedTimer()
	defer v.reconnectTimer.Stop()
	v.sgrWheelTimer = stoppedTimer()
	defer v.sgrWheelTimer.Stop()

	v.redialCtx, v.redialCancel = context.WithCancel(v.ctx)
	defer v.redialCancel()

	v.fitDisplay()
	if err := v.startStream(); err != nil {
		if v.ctx.Err() != nil {
			v.exitedCleanly = true
			return nil
		}
		v.writeOSC(EncodeOSC7501(StatusReport{State: StateError, Msg: "Screencast start failed"}))
		return fmt.Errorf("start CDP screencast: %w", err)
	}

	v.writeOSC(EncodeOSC7501(StatusReport{
		State:    StateIdle,
		Progress: -1,
		Msg:      displaySessionLabel(v.opts.SessionID, v.opts.SessionName),
	}))

	// Optional Rex zoom watcher.
	var zoomCh <-chan bool
	var stopZoom func()
	if v.opts.WatchZoom != nil {
		zoomCh, v.recheckZoom, stopZoom = v.opts.WatchZoom(v.ctx)
	} else if v.isTTY {
		zoomCh, v.recheckZoom, stopZoom = termctl.WatchRexZoom(v.ctx, os.Getenv)
	}
	if stopZoom != nil {
		defer stopZoom()
	}

	// Optional macOS native trackpad helper (unarmed until focused/pointer seen).
	nativeOn := v.isTTY
	if v.opts.NativeScrollOn != nil {
		nativeOn = *v.opts.NativeScrollOn
	}
	v.nativeScroll, _ = StartNativeScroll(v.ctx, nativeOn, os.Getenv)
	if v.nativeScroll != nil {
		defer func() { _ = v.nativeScroll.Close() }()
		v.nativeEvents = v.nativeScroll.Events()
	}

	v.grabTerm = v.opts.GrabTerminal
	if v.grabTerm == nil && v.isTTY {
		v.grabTerm = termctl.DetectInViewer(os.Getenv, nil)
	}

	// Cancelable stdin reader so we never steal terminal replies after exit.
	stdinCh, stdinErrCh, stopStdin := v.startStdinPump()
	defer stopStdin()

	v.writeStr(v.renderChrome())

	// Arm late-reply filtering at stdin handoff (after dial), not before dial.
	v.replyFlushTimer = stoppedTimer()
	defer v.replyFlushTimer.Stop()
	if v.caps.TimedOut {
		v.replyFilter = newLateReplyFilter(true, time.Now())
		v.replyFlushTimer.Reset(1550 * time.Millisecond)
	}

	// Idle sweep for zero-copy handoff files when transport != inline.
	var cleanupCh <-chan time.Time
	if v.payloadWriter.Transport() != TransportInline {
		cleanupTicker := time.NewTicker(3 * time.Second)
		defer cleanupTicker.Stop()
		cleanupCh = cleanupTicker.C
	}

	if len(v.probeUnread) > 0 {
		if exitNow, perr := v.processStdinChunk(stdinChunk{data: v.probeUnread, at: time.Now()}); exitNow || perr != nil {
			return perr
		}
	}

	for {
		select {
		case <-v.ctx.Done():
			v.exitedCleanly = true
			return nil
		case rerr := <-stdinErrCh:
			if rerr == io.EOF {
				v.exitedCleanly = true
				return nil
			}
			return rerr

		case <-cleanupCh:
			v.payloadWriter.CleanupStale()

		case <-v.replyFlushTimer.C:
			now := time.Now()
			if flushed, arrivedAt := v.replyFilter.Flush(now); len(flushed) > 0 {
				v.scheduleReplyFlush(now)
				if exitNow, perr := v.processFilteredBytes(flushed, arrivedAt); exitNow || perr != nil {
					return perr
				}
			} else {
				v.scheduleReplyFlush(now)
			}

		case zoomed, ok := <-zoomCh:
			if !ok {
				zoomCh = nil
				continue
			}
			if zoomed != v.rexZoomed {
				v.rexZoomed = zoomed
				v.writeStr(v.renderChrome())
			}

		case gres := <-v.grabDoneCh:
			if gres.gen != v.grabGen {
				continue
			}
			v.grabDelivering = false
			// Revalidate document generation at the final clipboard boundary before emitting OSC 52.
			if gres.clipboardMsg != "" && v.cdp != nil && v.cdp.DocGen(gres.sessionID) == gres.docGen {
				// Raw OSC 52: tmux handles it natively with set-clipboard without passthrough.
				v.writeStr(EncodeOSC52Clipboard(gres.clipboardMsg))
				v.statusText = gres.status
			} else if gres.clipboardMsg != "" {
				v.statusText = "live"
			} else {
				v.statusText = gres.status
			}
			v.syncChromeLayout()
			v.writeStr(v.renderChrome())

		case zres := <-v.zoomDoneCh:
			v.zoomInFlight = false
			if zres.gen == v.tabGen && zres.err == nil {
				v.pageScale = zres.scale
			}
			v.flushPendingZoom()

		case nv, ok := <-v.nativeEvents:
			if !ok {
				// Retire failed/exited helper so focus/blur never touch it again.
				v.nativeEvents = nil
				v.nativeScroll = nil
				v.wheelX.lastNativeAt = [2]time.Time{}
				v.wheelY.lastNativeAt = [2]time.Time{}
				v.flushHeldSGRWheel()
				continue
			}
			v.handleNativeEvent(nv)

		case <-v.sgrWheelTimer.C:
			v.flushHeldSGRWheel()

		case <-v.escTimer.C:
			if v.pixelMouse || !v.parser.HasPendingEscape() {
				continue
			}
			pendingAt := v.parser.PendingEscapeAt()
			select {
			case nextChunk := <-stdinCh:
				if !pendingAt.IsZero() && nextChunk.at.Sub(pendingAt) <= loneEscFlushDelay {
					if exitNow, perr := v.processStdinChunk(nextChunk); exitNow || perr != nil {
						return perr
					}
					continue
				}
				if flushed := v.parser.FlushPendingEscape(); len(flushed) > 0 {
					if exitNow, perr := v.handleInputEvents(flushed, pendingAt); exitNow || perr != nil {
						return perr
					}
				}
				if exitNow, perr := v.processStdinChunk(nextChunk); exitNow || perr != nil {
					return perr
				}
			default:
				if flushed := v.parser.FlushPendingEscape(); len(flushed) > 0 {
					if exitNow, perr := v.handleInputEvents(flushed, pendingAt); exitNow || perr != nil {
						return perr
					}
				}
			}

		case <-v.frameTimer.C:
			if v.pendingFrame != nil && !v.paused {
				f := v.pendingFrame
				fsid := v.pendingFrameSession
				fgen := v.pendingFrameDocGen
				v.pendingFrame = nil
				v.pendingFrameSession = ""
				v.pendingFrameDocGen = 0
				if err := v.paintScreencastFrame(f, fsid, fgen); err != nil {
					return err
				}
			}

		case <-resizeCh:
			v.applyResize(v.getSize(), false)

		case <-v.fitTimer.C:
			if !v.connected {
				v.pendingFit = true
				continue
			}
			v.pendingFit = false
			v.fitDisplay()
			if !v.paused {
				if !v.restartStream() {
					continue
				}
			}
			v.clearKittyDisplay()
			if v.paused && v.lastImg != nil {
				_, _ = v.renderImage(v.lastImg)
			} else {
				v.writeStr(v.renderChrome())
			}

		case chunk := <-stdinCh:
			if exitNow, perr := v.processStdinChunk(chunk); exitNow || perr != nil {
				return perr
			}

		case <-v.reconnectTimer.C:
			if v.connected {
				continue
			}
			v.reconnectAttempt++
			go func() {
				c, derr := dialViaReconnect(v.redialCtx, v.opts)
				select {
				case v.redialCh <- redialResult{client: c, err: derr}:
				case <-v.redialCtx.Done():
					if c != nil {
						_ = c.Close()
					}
				}
			}()

		case res := <-v.redialCh:
			if err := v.handleRedialResult(res); err != nil {
				return err
			}
			if !v.connected && errors.Is(res.err, ErrSessionGone) {
				return nil
			}
			if v.exitedCleanly {
				return nil
			}

		case <-v.cdpNotify:
			// Pop ONE event per select iteration so continuous frames never starve stdin/timers;
			// mailbox.pop() re-signals notify whenever additional events or closure remain.
			ev, hasEv, closed := v.cdp.PopEvent()
			if hasEv {
				exitNow, err := v.handleCDPEvent(ev)
				if exitNow || err != nil {
					return err
				}
			} else if closed {
				if v.handleStreamClosed(nil) {
					continue
				}
				return nil
			}
		}
	}
}

func stoppedTimer() *time.Timer {
	t := time.NewTimer(time.Hour)
	t.Stop()
	return t
}

func (v *viewer) connectInitial() error {
	dialCtx, dialCancel := context.WithTimeout(v.ctx, dialTimeout)
	cdp, err := DialCDP(dialCtx, v.opts.CDPURL, v.opts.CDPHeaders)
	dialCancel()
	if err != nil && v.opts.Reconnect != nil {
		delay := reconnectInitialDelay
		for attempt := 1; err != nil && attempt <= initialConnectRetries && v.ctx.Err() == nil && !errors.Is(err, ErrSessionGone); attempt++ {
			v.writeOSC(EncodeOSC7501(StatusReport{
				State:    StateWorking,
				Progress: -1,
				Msg:      fmt.Sprintf("Retrying browser connection (%d/%d)", attempt, initialConnectRetries),
			}))
			select {
			case <-v.ctx.Done():
			case <-time.After(delay):
			}
			if v.ctx.Err() != nil {
				break
			}
			cdp, err = dialViaReconnect(v.ctx, v.opts)
			delay = nextReconnectDelay(delay)
		}
	}
	if err != nil {
		return err
	}
	v.cdp = cdp
	v.cdpNotify = cdp.Notify()
	v.connected = true
	v.canReconnect = v.opts.Reconnect != nil
	return nil
}

func (v *viewer) startStdinPump() (<-chan stdinChunk, <-chan error, func()) {
	var src io.Reader = v.opts.Stdin
	cr, crErr := cancelreader.NewReader(v.opts.Stdin)
	if crErr == nil {
		src = cr
	}
	ch := make(chan stdinChunk, 32)
	errCh := make(chan error, 1)
	done := make(chan struct{})
	go func() {
		defer close(done)
		buf := make([]byte, 4096)
		for {
			n, rerr := src.Read(buf)
			if n > 0 {
				arrival := time.Now()
				chunk := make([]byte, n)
				copy(chunk, buf[:n])
				select {
				case ch <- stdinChunk{data: chunk, at: arrival}:
				case <-v.ctx.Done():
					return
				}
			}
			if rerr != nil {
				select {
				case errCh <- rerr:
				case <-v.ctx.Done():
				}
				return
			}
		}
	}()
	stop := func() {
		if cr == nil {
			return
		}
		cr.Cancel()
		select {
		case <-done:
		case <-time.After(250 * time.Millisecond):
		}
		_ = cr.Close()
	}
	return ch, errCh, stop
}

func (v *viewer) effectiveChromeRows() int {
	if !v.opts.NoChrome || v.showLiveLink || v.urlEditMode || v.grabActive {
		return 1
	}
	return 0
}

func (v *viewer) renderChrome() string {
	if v.chromeRows == 0 {
		return ""
	}
	reserveRight := 0
	if v.rexZoomed && v.layout.Term.Cols > termctl.RexZoomReserveCols+10 {
		reserveRight = termctl.RexZoomReserveCols
	}
	usableCols := v.layout.Term.Cols - reserveRight

	var plainLine string
	var linkSuffix string
	if v.urlEditMode {
		plainLine = fmt.Sprintf(" URL: %s█  (Enter: go · Esc: cancel)", v.urlBuf.String())
	} else {
		u := v.currentURL
		if u == "" {
			u = displaySessionLabel(v.opts.SessionID, v.opts.SessionName)
		}
		hint := "Ctrl+] l:url g:grab r:reload [/]:nav t:tab o:live q:detach x:delete"
		if v.parser.AwaitingCommand() {
			hint = "[CMD] l:url g:grab r:reload [:back ]:fwd t:tab o:live p:pause q:detach x:delete"
		} else if v.grabActive {
			hint = "[GRAB] click element to send to agent · Esc cancel"
		} else if v.showLiveLink && v.opts.LiveViewURL != "" {
			hint = "OSC 52 · "
			linkSuffix = EncodeOSC8Link(v.opts.LiveViewURL, "[Open Live View]")
		} else if v.paused {
			hint = "[PAUSED] Ctrl+] p:resume o:live q:detach"
		}
		plainLine = fmt.Sprintf(" %s | %s | %dfps | %s", truncateDisplayWidth(SanitizeSingleLine(u), 56), v.statusText, v.measuredFPS, hint)
	}

	linkWidth := 0
	if linkSuffix != "" {
		linkWidth = runewidth.StringWidth("[Open Live View]")
	}
	maxPlain := usableCols - linkWidth
	if maxPlain < 0 {
		maxPlain = 0
		linkSuffix = ""
		linkWidth = 0
	}
	plainLine = truncateDisplayWidth(plainLine, maxPlain)
	usedCols := runewidth.StringWidth(plainLine) + linkWidth
	pad := ""
	if padN := v.layout.Term.Cols - usedCols; padN > 0 {
		pad = strings.Repeat(" ", padN)
	}
	return "\x1b[1;1H\x1b[48;5;236m\x1b[38;5;255m" + plainLine + linkSuffix + pad + "\x1b[0m"
}

func truncateDisplayWidth(s string, maxCols int) string {
	if maxCols <= 0 {
		return ""
	}
	if runewidth.StringWidth(s) <= maxCols {
		return s
	}
	return runewidth.Truncate(s, maxCols, "")
}

func (v *viewer) clearKittyDisplay() {
	v.writeStr("\x1b[2J")
	if v.renderer == RendererKitty {
		if v.tileGrid != nil {
			v.writeStr(v.tileGrid.Reset())
		}
		_, _ = v.opts.Stdout.Write(v.payloadWriter.DeleteImage(v.baseImageID))
	}
}

func (v *viewer) syncChromeLayout() {
	wantRows := v.effectiveChromeRows()
	if wantRows == v.chromeRows {
		return
	}
	v.chromeRows = wantRows
	v.layout = ComputeLayout(v.termSize, v.vpW, v.vpH, v.chromeRows)
	v.clearKittyDisplay()
	if v.lastImg != nil {
		_, _ = v.renderImage(v.lastImg)
	} else {
		v.writeStr(v.renderChrome())
	}
}

func (v *viewer) resetFrameThrottle() {
	v.lastFrameAt = time.Time{}
	v.pendingFrame = nil
	v.frameTimer.Stop()
}

func (v *viewer) resetCursor() {
	v.writeOSC(v.cursorTracker.Reset())
}

func (v *viewer) clearGrabGesture() {
	v.grabSwallowButton = ""
	v.grabSuppressUntil = time.Time{}
	v.grabFailCutoff = time.Time{}
}

func (v *viewer) armDocFrameGate() {
	v.awaitingDocFrame = true
	v.pendingFrame = nil
	v.pendingFrameSession = ""
	v.pendingFrameDocGen = 0
	if v.frameTimer != nil {
		v.frameTimer.Stop()
	}
}

func (v *viewer) cancelPendingGrab() {
	v.grabGen++
	if v.grabCancel != nil {
		v.grabCancel()
		v.grabCancel = nil
	}
	if v.grabDelivering {
		v.grabDelivering = false
		if v.statusText == "sending element..." {
			v.statusText = "live"
		}
		v.syncChromeLayout()
		v.writeStr(v.renderChrome())
	}
}

func (v *viewer) teardownGrab() {
	v.cancelPendingGrab()
	v.clearGrabGesture()
	if !v.grabActive {
		return
	}
	v.grabActive = false
	v.grabSession = ""
	v.grabDocGen = 0
	v.grabDocCtx = nil
	if v.connected && v.cdp != nil {
		// Use an independent timeout so teardown still removes the highlight on ctx cancel/exit.
		cctx, cancel := context.WithTimeout(context.Background(), inputRPCTimeout)
		_ = v.cdp.CancelGrab(cctx)
		cancel()
	}
}

func (v *viewer) resetTabDisplay() {
	v.resetFrameThrottle()
	v.teardownGrab()
	v.resetCursor()
	v.tabGen++
	v.lastImg = nil
	v.awaitingTabFrame = true
	v.awaitingDocFrame = false
	v.paintedSession = ""
	v.paintedDocGen = 0
	v.docInputReadyAt = time.Time{}
	v.mouseDownButton = ""
	v.mouseDownClickCount = 1
	v.clickStreak = 0
	v.hasMousePos = false
	v.lastMouseAt = time.Time{}
	v.wheelX.clear()
	v.wheelY.clear()
	v.pageScale = 1.0
	v.pendingZoomFactor = 1.0
	v.sgrWheelTimer.Stop()
	v.sgrWheelArmed = false
	v.syncChromeLayout()
	v.clearKittyDisplay()
}

func (v *viewer) restartStream() bool {
	_ = v.withRPC(rpcTimeout, v.cdp.StopScreencast)
	if err := v.startStream(); err != nil {
		if v.canReconnect {
			v.loseConnection()
		} else {
			v.statusText = "stream failed"
			v.writeStr(v.renderChrome())
		}
		return false
	}
	return true
}

func (v *viewer) fitDisplay() {
	if !v.fitViewport || v.layout.AvailW < 64 || v.layout.AvailH < 64 {
		return
	}
	wantW, wantH := v.layout.AvailW, v.layout.AvailH
	resize := func(screenW, screenH int) bool {
		if screenW == v.displayW && screenH == v.displayH {
			return true
		}
		if err := v.withRPC(resizeTimeout, func(rctx context.Context) error {
			return v.opts.ResizeViewport(rctx, screenW, screenH)
		}); err != nil {
			v.statusText = "viewport resize failed"
			return false
		}
		v.displayW, v.displayH = screenW, screenH
		return true
	}
	if !resize(wantW, wantH+v.displayChromeH) {
		return
	}
	var pageW, pageH int
	_ = v.withRPC(rpcTimeout, func(rctx context.Context) error {
		var merr error
		pageW, pageH, merr = v.cdp.GetLayoutMetrics(rctx)
		return merr
	})
	if pageW == v.displayW && pageH > 0 && pageH != wantH {
		if overhead := v.displayH - pageH; overhead >= 0 && overhead != v.displayChromeH {
			v.displayChromeH = overhead
			if resize(wantW, wantH+v.displayChromeH) {
				_ = v.withRPC(rpcTimeout, func(rctx context.Context) error {
					var merr error
					pageW, pageH, merr = v.cdp.GetLayoutMetrics(rctx)
					return merr
				})
			}
		}
	}
	if pageW > 0 && pageH > 0 {
		v.vpW, v.vpH = pageW, pageH
		v.layout = ComputeLayout(v.termSize, v.vpW, v.vpH, v.chromeRows)
	}
}

func (v *viewer) startStreamOn(sessionID string) error {
	return v.withRPC(rpcTimeout, func(rctx context.Context) error {
		return v.cdp.StartScreencastOn(rctx, sessionID, v.opts.Quality, v.layout.DrawW, v.layout.DrawH)
	})
}

func (v *viewer) startStream() error {
	v.resetFrameThrottle()
	sid, _ := v.cdp.CurrentSession()
	return v.startStreamOn(sid)
}

func (v *viewer) renderImage(img image.Image) (time.Duration, error) {
	var body []byte
	var err error
	v.payloadWriter.BeginBatch()
	written := false
	defer func() {
		v.payloadWriter.EndBatch(written)
	}()

	if v.renderer == RendererKitty {
		if v.tileGrid != nil {
			fullFn := func(rgb []byte, w, h int) ([]byte, error) {
				return v.payloadWriter.EncodeKittyImage(
					v.baseImageID, kittyPlaceID, rgb, w, h,
					v.layout.StartCol, v.layout.StartRow, v.layout.DrawCols, v.layout.DrawRows, 0, 0,
				)
			}
			tileFn := func(imageID int, rgb []byte, w, h, startCol, startRow, drawCols, drawRows, offsetX, offsetY int) ([]byte, error) {
				return v.payloadWriter.EncodeKittyImage(
					imageID, kittyPlaceID, rgb, w, h,
					startCol, startRow, drawCols, drawRows, offsetX, offsetY,
				)
			}
			var stats TileFrameStats
			body, stats, err = v.tileGrid.RenderDiff(img, v.layout, fullFn, tileFn)
			if err != nil {
				return 0, err
			}
			if stats.Throttled {
				return stats.RetryAfter, nil
			}
			if stats.Skipped {
				return 0, nil
			}
		} else {
			rgb, w, h := ImageToRGB24(img)
			body, err = v.payloadWriter.EncodeKittyImage(
				v.baseImageID, kittyPlaceID, rgb, w, h,
				v.layout.StartCol, v.layout.StartRow, v.layout.DrawCols, v.layout.DrawRows, 0, 0,
			)
			if err != nil {
				return 0, err
			}
		}
	} else {
		body = RenderHalfblock(img, v.layout)
	}

	var combined bytes.Buffer
	if chrome := v.renderChrome(); chrome != "" {
		combined.WriteString(chrome)
	}
	combined.Write(body)
	if _, err = v.opts.Stdout.Write(WrapSyncOutput(combined.Bytes())); err != nil {
		if v.tileGrid != nil {
			v.tileGrid.Invalidate()
		}
		return 0, err
	}
	written = true
	return 0, nil
}

func (v *viewer) paintScreencastFrame(frame *ScreencastFrame, sessionID string, docGen uint64) error {
	// Discard stale pre-navigation frames so an old throttled frame can never reopen
	// awaitingDocFrame after the CDP reader has already advanced to a newer document.
	if v.cdp != nil && sessionID != "" && docGen > 0 {
		curSid, _ := v.cdp.CurrentSession()
		if curSid != sessionID || v.cdp.DocGen(curSid) != docGen {
			return nil
		}
	}
	now := time.Now()
	v.lastFrameAt = now
	if frame.Metadata.PageScaleFactor > 0 {
		v.pageScale = frame.Metadata.PageScaleFactor
	}
	if frame.Metadata.DeviceWidth > 0 && frame.Metadata.DeviceHeight > 0 {
		nw := int(frame.Metadata.DeviceWidth)
		nh := int(frame.Metadata.DeviceHeight)
		if nw != v.vpW || nh != v.vpH {
			v.vpW, v.vpH = nw, nh
			v.layout = ComputeLayout(v.termSize, v.vpW, v.vpH, v.chromeRows)
			v.clearKittyDisplay()
		}
	}
	img, _, err := image.Decode(bytes.NewReader(frame.Data))
	if err != nil {
		return nil
	}
	retryAfter, err := v.renderImage(img)
	if err != nil {
		return err
	}
	if retryAfter > 0 {
		v.pendingFrame = frame
		v.pendingFrameSession = sessionID
		v.pendingFrameDocGen = docGen
		v.frameTimer.Reset(retryAfter)
		return nil
	}
	v.lastImg = img
	v.paintedSession = sessionID
	v.paintedDocGen = docGen
	v.frameCount++
	if now.Sub(v.fpsWindowStart) >= time.Second {
		v.measuredFPS = v.frameCount
		v.frameCount = 0
		v.fpsWindowStart = now
	}
	if v.awaitingTabFrame {
		v.awaitingTabFrame = false
		v.tabInputReadyAt = time.Now()
	}
	if v.awaitingDocFrame {
		v.awaitingDocFrame = false
		v.docInputReadyAt = time.Now()
	}
	return nil
}

func (v *viewer) applyResize(newSize TermSize, fromInBand bool) {
	if newSize.Cols <= 0 || newSize.Rows <= 0 {
		return
	}
	// Prefer valid in-band pixel geometry over a racing SIGWINCH ioctl with zero pixels.
	if fromInBand && newSize.PixelW > 0 && newSize.PixelH > 0 {
		v.inBandSized = true
	} else if !fromInBand && v.inBandSized && (newSize.PixelW == 0 || newSize.PixelH == 0) &&
		newSize.Cols == v.termSize.Cols && newSize.Rows == v.termSize.Rows {
		return
	}
	if newSize == v.termSize {
		return
	}
	v.termSize = newSize
	v.layout = ComputeLayout(v.termSize, v.vpW, v.vpH, v.chromeRows)
	v.clearKittyDisplay()
	if v.recheckZoom != nil {
		v.recheckZoom()
	}
	if v.fitViewport {
		v.fitTimer.Reset(resizeDebounce)
	} else if v.connected && !v.paused {
		if !v.restartStream() {
			return
		}
	}
	if v.lastImg != nil {
		_, _ = v.renderImage(v.lastImg)
	} else {
		v.writeStr(v.renderChrome())
	}
}

func (v *viewer) scheduleReplyFlush(now time.Time) {
	if v.replyFilter == nil || v.replyFlushTimer == nil {
		return
	}
	deadline := v.replyFilter.NextDeadline()
	if deadline.IsZero() {
		v.replyFlushTimer.Stop()
		return
	}
	wait := deadline.Sub(now)
	if wait < 0 {
		wait = 0
	}
	v.replyFlushTimer.Reset(wait)
}

func (v *viewer) processStdinChunk(chunk stdinChunk) (bool, error) {
	data := chunk.data
	if v.replyFilter != nil {
		data = v.replyFilter.Filter(data, chunk.at)
		v.scheduleReplyFlush(chunk.at)
		if len(data) == 0 {
			return false, nil
		}
	}
	return v.processFilteredBytes(data, chunk.at)
}

func (v *viewer) processFilteredBytes(data []byte, at time.Time) (bool, error) {
	v.escTimer.Stop()
	events := v.parser.FeedAt(data, at, false)
	exitNow, err := v.handleInputEvents(events, at)
	if exitNow || err != nil {
		return exitNow, err
	}
	if !v.pixelMouse && v.parser.HasPendingEscape() {
		wait := loneEscFlushDelay
		if pendingAt := v.parser.PendingEscapeAt(); !pendingAt.IsZero() {
			if elapsed := time.Since(pendingAt); elapsed >= loneEscFlushDelay {
				wait = 0
			} else {
				wait = loneEscFlushDelay - elapsed
			}
		}
		v.escTimer.Reset(wait)
	}
	return false, nil
}

func (v *viewer) eventBlockedForTab(ev InputEvent, fallbackAt time.Time) bool {
	if v.awaitingTabFrame || v.awaitingDocFrame {
		return true
	}
	started := ev.StartedAt
	if started.IsZero() {
		started = fallbackAt
	}
	if !v.tabInputReadyAt.IsZero() && started.Before(v.tabInputReadyAt) {
		return true
	}
	if !v.docInputReadyAt.IsZero() && started.Before(v.docInputReadyAt) {
		return true
	}
	return false
}

func (v *viewer) handleInputEvents(events []InputEvent, fallbackAt time.Time) (bool, error) {
	events = coalesceMouseMoves(events)
	chromeDirty := false

	for _, ev := range events {
		// Terminal focus and resize events always run before input modes or disconnect gates.
		switch ev.Kind {
		case EventFocus:
			v.focused = ev.Focused
			v.explicitlyBlurred = !ev.Focused
			if !ev.Focused {
				v.clearGrabGesture()
				v.hasMousePos = false
				v.lastMouseAt = time.Time{}
				v.wheelX.clear()
				v.wheelY.clear()
				v.pendingZoomFactor = 1.0
				v.sgrWheelTimer.Stop()
				v.sgrWheelArmed = false
			}
			if v.nativeScroll != nil {
				v.nativeScroll.SetFocused(ev.Focused)
			}
			continue
		case EventResize:
			v.applyResize(ev.ResizeSize, true)
			continue
		}

		if v.urlEditMode {
			done, submitted := handleURLEditEvent(ev, &v.urlBuf, &v.urlSelected)
			if done {
				v.urlEditMode = false
				v.urlSelected = false
				v.syncChromeLayout()
				if submitted && v.connected {
					if target := normalizeNavURL(v.urlBuf.String()); target != "" {
						v.isLoading = true
						v.statusText = "loading"
						v.writeOSC(EncodeOSC7501(StatusReport{
							State:    StateWorking,
							Progress: -1,
							Msg:      "Loading " + target,
						}))
						if nerr := v.withRPC(rpcTimeout, func(rctx context.Context) error {
							return v.cdp.Navigate(rctx, target)
						}); nerr != nil {
							v.isLoading = false
							v.statusText = "navigate failed"
						}
					}
				}
			}
			chromeDirty = true
			continue
		}

		if !v.connected && !commandAllowedWhileDisconnected(ev) {
			continue
		}

		switch ev.Kind {
		case EventCommand:
			exitNow, dirty := v.handleCommand(ev.Command)
			if exitNow {
				return true, nil
			}
			if dirty {
				chromeDirty = true
			}
		case EventMouse:
			v.handleMouse(ev, fallbackAt)
		case EventKey:
			if v.grabActive {
				if ev.Key == "Escape" && ev.KeyEventType != "keyUp" {
					v.teardownGrab()
					v.statusText = "live"
					v.syncChromeLayout()
					chromeDirty = true
				}
				continue
			}
			if v.eventBlockedForTab(ev, fallbackAt) {
				continue
			}
			_ = v.withRPC(inputRPCTimeout, func(rctx context.Context) error {
				return v.cdp.DispatchKeyEvent(rctx, ev)
			})
		case EventPaste:
			if v.grabActive || v.eventBlockedForTab(ev, fallbackAt) {
				continue
			}
			if ev.PasteText != "" {
				_ = v.withRPC(inputRPCTimeout, func(rctx context.Context) error {
					return v.cdp.InsertText(rctx, ev.PasteText)
				})
			}
		}
	}

	if chromeDirty || v.parser.AwaitingCommand() {
		v.writeStr(v.renderChrome())
	}
	return false, nil
}

func (v *viewer) handleCommand(cmd byte) (exitNow bool, chromeDirty bool) {
	hadLiveLink := v.showLiveLink
	v.showLiveLink = false

	switch cmd {
	case 'q', 'Q':
		v.exitedCleanly = true
		return true, false
	case 'x', 'X':
		if v.opts.OnDelete != nil {
			if derr := v.withRPC(10*time.Second, v.opts.OnDelete); derr != nil {
				v.statusText = "delete failed"
				return false, true
			}
		}
		v.deletedSession = true
		v.exitedCleanly = true
		return true, false
	case 'l', 'L':
		v.teardownGrab()
		v.urlEditMode = true
		v.urlSelected = true
		v.urlBuf.Reset()
		v.urlBuf.WriteString(v.currentURL)
		v.syncChromeLayout()
		chromeDirty = true
	case 'g', 'G':
		if v.grabActive {
			v.teardownGrab()
			v.statusText = "live"
			v.syncChromeLayout()
		} else if v.paused {
			v.grabFailCutoff = time.Now()
			v.statusText = "unpause to grab"
		} else if v.awaitingTabFrame || v.awaitingDocFrame || v.lastImg == nil || v.paintedDocGen == 0 {
			v.grabFailCutoff = time.Now()
			v.statusText = "wait for page paint"
		} else if curSid, _ := v.cdp.CurrentSession(); curSid != v.paintedSession || v.cdp.DocGen(curSid) != v.paintedDocGen {
			// A navigation arrived in the CDP reader before its new frame painted.
			v.armDocFrameGate()
			v.grabFailCutoff = time.Now()
			v.statusText = "wait for page paint"
		} else {
			v.cancelPendingGrab()
			v.clearGrabGesture()
			expectedGen := v.paintedDocGen
			expectedSid := v.paintedSession
			var sid string
			var docGen uint64
			var docCtx context.Context
			err := v.withRPC(rpcTimeout, func(rctx context.Context) error {
				var serr error
				sid, docGen, docCtx, serr = v.cdp.StartGrab(rctx)
				return serr
			})
			// Re-check session and generation on EVERY return (including error) so a navigation
			// processed mid-RPC immediately arms awaitingDocFrame and drops stale pending frames
			// before any queued click in the same stdin chunk can reach DispatchMouseEvent.
			curSid, _ := v.cdp.CurrentSession()
			if curSid != expectedSid || v.cdp.DocGen(curSid) != expectedGen {
				if err == nil {
					_ = v.withRPC(inputRPCTimeout, v.cdp.CancelGrab)
				}
				v.armDocFrameGate()
				v.grabFailCutoff = time.Now()
				v.statusText = "wait for page paint"
			} else if err != nil {
				// Arm failed without a generation change: discard presses that already arrived
				// while the user expected picker mode, without blocking later deliberate clicks.
				v.grabFailCutoff = time.Now()
				v.statusText = "grab failed"
			} else {
				v.pendingZoomFactor = 1.0
				v.grabActive = true
				v.grabSession = sid
				v.grabDocGen = docGen
				v.grabDocCtx = docCtx
				v.statusText = "grab: click element"
				v.syncChromeLayout()
			}
		}
		chromeDirty = true
	case 'r', 'R':
		v.statusText = "reloading"
		_ = v.withRPC(rpcTimeout, v.cdp.Reload)
		chromeDirty = true
	case '[':
		_ = v.withRPC(rpcTimeout, func(rctx context.Context) error {
			return v.cdp.NavigateHistoryDelta(rctx, -1)
		})
	case ']':
		_ = v.withRPC(rpcTimeout, func(rctx context.Context) error {
			return v.cdp.NavigateHistoryDelta(rctx, 1)
		})
	case 't', 'T':
		v.handleTabSwitch()
		chromeDirty = true
	case 'p', 'P':
		if !v.paused {
			v.paused = true
			v.pendingZoomFactor = 1.0
			v.teardownGrab()
			v.resetFrameThrottle()
			_ = v.withRPC(rpcTimeout, v.cdp.StopScreencast)
			v.statusText = "paused"
			v.syncChromeLayout()
		} else if err := v.startStream(); err != nil {
			// Keep paused=true when resume fails so grab stays gated on the stale image.
			v.statusText = "resume failed"
		} else {
			v.paused = false
			v.armDocFrameGate()
			v.statusText = "live"
		}
		chromeDirty = true
	case 'o', 'O':
		if v.opts.LiveViewURL == "" {
			v.statusText = "no live view URL (headless)"
			chromeDirty = true
		} else {
			opened := false
			if !v.rexSession && !v.remoteSession && v.opts.OnOpenLive != nil {
				if oerr := v.opts.OnOpenLive(v.opts.LiveViewURL); oerr == nil {
					opened = true
					v.statusText = "opened live view"
				}
			}
			if !opened {
				// Raw OSC 52 works natively inside tmux (set-clipboard) even when passthrough is off.
				v.writeStr(EncodeOSC52Clipboard(v.opts.LiveViewURL))
				v.showLiveLink = true
				v.statusText = "live view"
				v.syncChromeLayout()
			}
			chromeDirty = true
		}
	}

	if hadLiveLink && !v.showLiveLink {
		v.syncChromeLayout()
	}
	return false, chromeDirty
}

func (v *viewer) handleTabSwitch() {
	// Cancel any in-flight grab delivery immediately before switch RPCs start.
	v.cancelPendingGrab()
	var prep *PreparedPage
	perr := v.withRPC(rpcTimeout, func(rctx context.Context) error {
		var cerr error
		prep, cerr = v.cdp.PrepareNextPage(rctx)
		return cerr
	})
	if perr != nil {
		v.statusText = "tab switch failed"
		return
	}
	if prep == nil {
		return
	}
	// Tear down any grab overlay on the old tab before promoting and detaching it.
	wasGrab := v.grabActive
	if wasGrab {
		v.teardownGrab()
	}
	if serr := v.startStreamOn(prep.SessionID); serr != nil {
		_ = v.withRPC(rpcTimeout, func(rctx context.Context) error {
			v.cdp.AbortPreparedPage(rctx, prep)
			return nil
		})
		v.syncChromeLayout()
		v.statusText = "tab switch failed"
		return
	}
	var committed bool
	_ = v.withRPC(rpcTimeout, func(rctx context.Context) error {
		committed = v.cdp.CommitPreparedPage(rctx, prep)
		return nil
	})
	if !committed {
		v.syncChromeLayout()
		v.statusText = "tab switch failed"
		return
	}
	v.paused = false
	v.isLoading = false
	v.resetTabDisplay()
	v.statusText = "live"
	v.writeOSC(EncodeOSC7501(StatusReport{
		State:    StateIdle,
		Progress: -1,
		Msg:      displaySessionLabel(v.opts.SessionID, v.opts.SessionName),
	}))
}

func (v *viewer) scrollBlocked() bool {
	return !v.connected || v.awaitingTabFrame || v.awaitingDocFrame || v.grabActive || v.paused
}

func (v *viewer) holdSGRWheelAxis(axis *wheelAxisState, delta float64, ev InputEvent, bx, by float64, isX bool, now time.Time) {
	if delta == 0 {
		return
	}
	dir := wheelDirIdx(delta)
	if !axis.lastNativeAt[dir].IsZero() && now.Sub(axis.lastNativeAt[dir]) < nativeScrollFresh {
		return
	}
	if axis.held != nil {
		var sum float64
		if isX {
			axis.held.ev.DeltaX += delta
			sum = axis.held.ev.DeltaX
		} else {
			axis.held.ev.DeltaY += delta
			sum = axis.held.ev.DeltaY
		}
		if sum == 0 {
			// Reversal netted to zero inside the hold: drop the hold rather than dispatching
			// or remembering a zero wheel delta.
			axis.held = nil
			if v.wheelX.held == nil && v.wheelY.held == nil && v.sgrWheelArmed {
				v.sgrWheelTimer.Stop()
				v.sgrWheelArmed = false
			}
			return
		}
		axis.held.bx = bx
		axis.held.by = by
	} else {
		axisEv := ev
		if isX {
			axisEv.DeltaX, axisEv.DeltaY = delta, 0
		} else {
			axisEv.DeltaX, axisEv.DeltaY = 0, delta
		}
		axis.held = &pendingSGRWheel{ev: axisEv, bx: bx, by: by}
	}
	if !v.sgrWheelArmed {
		v.sgrWheelArmed = true
		v.sgrWheelTimer.Reset(sgrWheelHoldDelay)
	}
}

func (v *viewer) withinGrabSuppress(ev InputEvent, eventAt time.Time) bool {
	if v.grabSuppressUntil.IsZero() || eventAt.After(v.grabSuppressUntil) || ev.IsPixels != v.grabSuppressPixels {
		return false
	}
	// Compare terminal coordinates so --no-chrome row-1 show/hide never shifts the match box.
	limit := doubleClickMaxDist
	if !ev.IsPixels {
		limit = 1.5
	}
	return math.Hypot(float64(ev.X-v.grabSuppressX), float64(ev.Y-v.grabSuppressY)) <= limit
}

func (v *viewer) armGrabGesture(ev InputEvent, eventAt time.Time) {
	v.grabSwallowButton = ev.MouseButton
	v.grabSuppressUntil = eventAt.Add(doubleClickMaxGap)
	v.grabSuppressPixels = ev.IsPixels
	v.grabSuppressX, v.grabSuppressY = ev.X, ev.Y
}

func (v *viewer) handleMouse(ev InputEvent, fallbackAt time.Time) {
	eventAt := ev.StartedAt
	if eventAt.IsZero() {
		eventAt = fallbackAt
	}
	// Consume any pending pick-gesture release matching the swallowed button before
	// coordinate/paint gates so a release outside the image clears state cleanly.
	if v.grabSwallowButton != "" && ev.MouseAction == "mouseReleased" &&
		(ev.MouseButton == v.grabSwallowButton || ev.MouseButton == "none") {
		v.grabSwallowButton = ""
		return
	}
	// Suppress repeat left clicks at the just-picked terminal position within the
	// double-click window (invariant to --no-chrome layout shifts), and discard clicks
	// that were already queued when a grab arm failed or navigation disarmed grab. Any
	// later unrelated press clears the entire grab gesture so a lost up never eats a release.
	if ev.MouseAction == "mousePressed" {
		if !v.grabFailCutoff.IsZero() {
			if !eventAt.After(v.grabFailCutoff) {
				v.armGrabGesture(ev, eventAt)
				return
			}
			v.grabFailCutoff = time.Time{}
		}
		if ev.MouseButton == "left" && v.withinGrabSuppress(ev, eventAt) {
			v.grabSwallowButton = "left"
			return
		}
		if !v.grabActive {
			v.clearGrabGesture()
		}
	} else if !v.grabSuppressUntil.IsZero() && eventAt.After(v.grabSuppressUntil) {
		v.grabSuppressUntil = time.Time{}
	}

	if v.eventBlockedForTab(ev, fallbackAt) {
		if ev.MouseAction == "mousePressed" {
			v.armGrabGesture(ev, eventAt)
		}
		return
	}
	var bx, by float64
	var ok bool
	if ev.IsPixels {
		bx, by, ok = MapPixelToViewport(v.layout, ev.X, ev.Y)
	} else {
		bx, by, ok = MapCellToViewport(v.layout, ev.X, ev.Y)
	}
	if !ok && ev.MouseAction == "mouseReleased" && v.mouseDownButton != "" {
		if ev.IsPixels {
			bx, by, ok = MapPixelToViewportClamped(v.layout, ev.X, ev.Y)
		} else {
			bx, by, ok = MapCellToViewportClamped(v.layout, ev.X, ev.Y)
		}
		if ok && ev.MouseButton == "none" {
			ev.MouseButton = v.mouseDownButton
		}
	}
	if !ok {
		// Pointer left the image area (e.g. onto row-1 chrome or letterbox): clear hover.
		v.hasMousePos = false
		v.lastMouseAt = time.Time{}
		return
	}
	v.lastMouseX, v.lastMouseY = bx, by
	v.lastMouseAt = time.Now()
	v.hasMousePos = true
	if !v.focused && !v.explicitlyBlurred && v.nativeScroll != nil {
		// Only infer focus when the terminal has never reported an explicit blur.
		v.focused = true
		v.nativeScroll.SetFocused(true)
	}

	// Grab mode intercepts pointer events in Go so zero real presses/releases reach the page.
	if v.grabActive {
		switch ev.MouseAction {
		case "mouseMoved":
			_ = v.withRPC(inputRPCTimeout, func(rctx context.Context) error {
				return v.cdp.HoverGrab(rctx, bx, by)
			})
		case "mousePressed":
			if ev.MouseButton != "left" {
				return
			}
			v.armGrabGesture(ev, eventAt)
			sid := v.grabSession
			docGen := v.grabDocGen
			docCtx := v.grabDocCtx
			v.grabActive = false
			v.grabSession = ""
			v.grabDocGen = 0
			v.grabDocCtx = nil
			var el GrabbedElement
			var picked bool
			err := v.withRPC(rpcTimeout, func(rctx context.Context) error {
				var perr error
				el, picked, perr = v.cdp.PickGrab(rctx, bx, by)
				return perr
			})
			if err != nil || !picked {
				v.statusText = "live"
				v.syncChromeLayout()
				v.writeStr(v.renderChrome())
				return
			}
			v.startAsyncGrabDelivery(el, sid, docGen, docCtx)
		}
		return
	}

	if ev.MouseAction == "mouseWheel" {
		if v.scrollBlocked() {
			return
		}
		if v.nativeEvents != nil && v.focused {
			now := time.Now()
			v.holdSGRWheelAxis(&v.wheelX, ev.DeltaX, ev, bx, by, true, now)
			v.holdSGRWheelAxis(&v.wheelY, ev.DeltaY, ev, bx, by, false, now)
			return
		}
	}

	clickCount := 1
	switch ev.MouseAction {
	case "mousePressed":
		if ev.MouseButton == v.lastClickButton &&
			eventAt.Sub(v.lastClickAt) <= doubleClickMaxGap &&
			math.Hypot(bx-v.lastClickX, by-v.lastClickY) <= doubleClickMaxDist {
			if v.clickStreak < 3 {
				v.clickStreak++
			}
		} else {
			v.clickStreak = 1
		}
		v.lastClickAt = eventAt
		v.lastClickX, v.lastClickY = bx, by
		v.lastClickButton = ev.MouseButton
		v.mouseDownButton = ev.MouseButton
		v.mouseDownClickCount = v.clickStreak
		clickCount = v.clickStreak
	case "mouseReleased":
		clickCount = v.mouseDownClickCount
		v.mouseDownButton = ""
		v.mouseDownClickCount = 1
	}
	_ = v.withRPC(inputRPCTimeout, func(rctx context.Context) error {
		return v.cdp.DispatchMouseEvent(rctx, ev, bx, by, clickCount)
	})
}

func (v *viewer) flushWheelAxis(axis *wheelAxisState, isX bool, now time.Time) {
	if axis.held == nil {
		return
	}
	w := axis.held
	axis.held = nil
	if v.scrollBlocked() {
		return
	}
	delta := w.ev.DeltaY
	if isX {
		delta = w.ev.DeltaX
	}
	if delta == 0 {
		return
	}
	axis.lastSGRAt[wheelDirIdx(delta)] = now
	_ = v.withRPC(inputRPCTimeout, func(rctx context.Context) error {
		return v.cdp.DispatchMouseEvent(rctx, w.ev, w.bx, w.by, 1)
	})
}

func (v *viewer) flushHeldSGRWheel() {
	v.sgrWheelArmed = false
	if v.scrollBlocked() {
		v.wheelX.held = nil
		v.wheelY.held = nil
		return
	}
	now := time.Now()
	v.flushWheelAxis(&v.wheelX, true, now)
	v.flushWheelAxis(&v.wheelY, false, now)
}

func (v *viewer) reconcileNativeAxis(axis *wheelAxisState, delta float64, isX bool, now time.Time) float64 {
	if delta == 0 {
		return 0
	}
	dir := wheelDirIdx(delta)
	// Step 1: check a recently-flushed SGR fallback in this direction FIRST and return
	// immediately on match so one native event reconciles at most one batch and leaves
	// any newer hold untouched.
	if !axis.lastSGRAt[dir].IsZero() && now.Sub(axis.lastSGRAt[dir]) < nativeScrollFresh {
		axis.lastSGRAt[dir] = time.Time{}
		axis.lastNativeAt[dir] = now
		return 0
	}
	// Step 2: reconcile against a currently held SGR batch on this axis.
	if axis.held != nil {
		heldDelta := axis.held.ev.DeltaY
		if isX {
			heldDelta = axis.held.ev.DeltaX
		}
		if heldDelta == 0 || (heldDelta > 0) == (delta > 0) {
			axis.held = nil
		} else {
			v.flushWheelAxis(axis, isX, now)
		}
	}
	axis.lastNativeAt[dir] = now
	return delta
}

func (v *viewer) handleNativeEvent(nv NativeInputEvent) {
	if v.scrollBlocked() || !v.focused || !v.hasMousePos || time.Since(v.lastMouseAt) > 2*time.Second {
		return
	}
	switch nv.Kind {
	case NativeScroll:
		now := time.Now()
		dx, dy := ScrollToCDPWheel(nv)
		dx = v.reconcileNativeAxis(&v.wheelX, dx, true, now)
		dy = v.reconcileNativeAxis(&v.wheelY, dy, false, now)
		if v.wheelX.held == nil && v.wheelY.held == nil && v.sgrWheelArmed {
			v.sgrWheelTimer.Stop()
			v.sgrWheelArmed = false
		}
		if dx == 0 && dy == 0 {
			return
		}
		_ = v.withRPC(inputRPCTimeout, func(rctx context.Context) error {
			return v.cdp.DispatchMouseEvent(rctx, InputEvent{
				Kind:        EventMouse,
				MouseAction: "mouseWheel",
				MouseButton: "none",
				DeltaX:      dx,
				DeltaY:      dy,
			}, v.lastMouseX, v.lastMouseY, 1)
		})
	case NativeZoom:
		if v.pendingZoomFactor <= 0 {
			v.pendingZoomFactor = 1.0
		}
		if factor := 1.0 + nv.Magnification; factor > 0 {
			v.pendingZoomFactor *= factor
		}
		v.flushPendingZoom()
	}
}

func (v *viewer) flushPendingZoom() {
	if v.zoomInFlight || v.pendingZoomFactor <= 0 || math.Abs(v.pendingZoomFactor-1.0) < 1e-4 {
		return
	}
	if v.scrollBlocked() || !v.focused {
		v.pendingZoomFactor = 1.0
		return
	}
	factor := v.pendingZoomFactor
	v.pendingZoomFactor = 1.0
	nextScale := ClampPageScale(v.pageScale, factor-1.0)
	if nextScale == v.pageScale {
		return
	}
	v.zoomInFlight = true
	gen := v.tabGen
	cdp := v.cdp
	sid, _ := cdp.CurrentSession()
	go func() {
		rctx, cancel := context.WithTimeout(v.ctx, inputRPCTimeout)
		defer cancel()
		err := cdp.SetPageScaleFactorOn(rctx, sid, nextScale)
		select {
		case v.zoomDoneCh <- zoomResultMsg{gen: gen, scale: nextScale, err: err}:
		case <-v.ctx.Done():
		}
	}()
}

func (v *viewer) loseConnection() {
	if !v.connected {
		return
	}
	_ = v.cdp.Close()
	v.connected = false
	v.cdpNotify = nil
	v.isLoading = false
	v.resetCursor()
	if v.urlEditMode {
		v.urlEditMode = false
		v.urlSelected = false
		v.syncChromeLayout()
	}
	v.cancelPendingGrab()
	v.clearGrabGesture()
	if v.grabActive {
		v.grabActive = false
		v.grabSession = ""
		v.grabDocGen = 0
		v.grabDocCtx = nil
		v.syncChromeLayout()
	}
	v.reconnectAttempt = 0
	v.reconnectDelay = reconnectInitialDelay
	v.resetFrameThrottle()
	v.statusText = "reconnecting"
	v.writeOSC(EncodeOSC7501(StatusReport{
		State:    StateWorking,
		Progress: -1,
		Msg:      "Reconnecting to browser " + displaySessionLabel(v.opts.SessionID, v.opts.SessionName),
	}))
	v.writeStr(v.renderChrome())
	v.reconnectTimer.Reset(v.reconnectDelay)
}

func (v *viewer) handleStreamClosed(closedErr error) (reconnecting bool) {
	if v.canReconnect {
		v.loseConnection()
		return true
	}
	if closedErr != nil {
		v.writeOSC(EncodeOSC7501(StatusReport{State: StateError, Msg: "Browser disconnected"}))
	} else {
		v.writeOSC(EncodeOSC7501(StatusReport{State: StateError, Msg: "Browser session closed"}))
	}
	return false
}

func (v *viewer) handleRedialResult(res redialResult) error {
	if res.err != nil {
		if errors.Is(res.err, ErrSessionGone) {
			v.writeOSC(EncodeOSC7501(StatusReport{State: StateError, Msg: "Browser session closed"}))
			return nil
		}
		if v.ctx.Err() != nil {
			v.exitedCleanly = true
			return nil
		}
		v.statusText = fmt.Sprintf("reconnecting (attempt %d)", v.reconnectAttempt+1)
		v.writeStr(v.renderChrome())
		v.reconnectDelay = nextReconnectDelay(v.reconnectDelay)
		v.reconnectTimer.Reset(v.reconnectDelay)
		return nil
	}
	v.cdp = res.client
	v.cdpNotify = v.cdp.Notify()
	v.connected = true
	// Clear stale image and gate input until the reconnected tab paints fresh pixels.
	v.resetTabDisplay()
	if v.pendingFit {
		v.pendingFit = false
		v.fitDisplay()
	}
	if v.paused {
		v.markLive()
		v.statusText = "paused"
		v.writeStr(v.renderChrome())
		return nil
	}
	if serr := v.startStream(); serr != nil {
		v.loseConnection()
		return nil
	}
	v.markLive()
	return nil
}

func (v *viewer) markLive() {
	v.statusText = "live"
	idleMsg := v.currentURL
	if idleMsg == "" {
		idleMsg = displaySessionLabel(v.opts.SessionID, v.opts.SessionName)
	}
	v.writeOSC(EncodeOSC7501(StatusReport{
		State:    StateIdle,
		Progress: -1,
		Msg:      idleMsg,
	}))
	v.writeStr(v.renderChrome())
}

func (v *viewer) handleCDPEvent(ev CDPEvent) (bool, error) {
	if ev.Closed != nil {
		if v.handleStreamClosed(ev.Closed) {
			return false, nil
		}
		return true, fmt.Errorf("CDP stream closed: %w", ev.Closed)
	}

	curSess, curTarget := v.cdp.CurrentSession()
	if ev.DetachedSessionID != "" || ev.DetachedTargetID != "" {
		matches := false
		if ev.DetachedSessionID != "" {
			matches = ev.DetachedSessionID == curSess
		} else {
			matches = ev.DetachedTargetID == curTarget
		}
		if !matches {
			return false, nil
		}
		v.paused = false
		v.isLoading = false
		v.resetTabDisplay()
		v.statusText = "reattaching tab"
		v.writeStr(v.renderChrome())
		if rerr := v.withRPC(rpcTimeout, v.cdp.AttachActivePage); rerr != nil {
			if v.canReconnect {
				v.loseConnection()
				return false, nil
			}
			v.writeOSC(EncodeOSC7501(StatusReport{State: StateError, Msg: "Tab closed"}))
			return true, fmt.Errorf("reattach after tab close: %w", rerr)
		}
		if serr := v.startStream(); serr != nil {
			if v.canReconnect {
				v.loseConnection()
				return false, nil
			}
			v.statusText = "stream failed"
			v.writeOSC(EncodeOSC7501(StatusReport{State: StateError, Msg: "Screencast restart failed"}))
			v.writeStr(v.renderChrome())
			return true, fmt.Errorf("restart screencast after tab close: %w", serr)
		}
		v.markLive()
		return false, nil
	}

	if ev.SessionID != "" && curSess != "" && ev.SessionID != curSess {
		return false, nil
	}

	if ev.URL != "" {
		v.currentURL = ev.URL
		if ev.Navigated {
			v.resetCursor()
			v.armDocFrameGate()
			v.wheelX.clear()
			v.wheelY.clear()
			if v.sgrWheelTimer != nil {
				v.sgrWheelTimer.Stop()
			}
			v.sgrWheelArmed = false
			v.pendingZoomFactor = 1.0
			v.cancelPendingGrab()
			// Preserve short-lived physical grabSwallowButton/grabSuppressUntil across
			// navigation so a double-click split by a redirect never clicks the new page.
			if v.grabActive {
				v.grabActive = false
				v.grabSession = ""
				v.grabDocGen = 0
				v.grabDocCtx = nil
				v.grabFailCutoff = time.Now()
				v.syncChromeLayout()
			}
		}
		v.writeStr(EncodeOSC2Title(formatTabTitle(ev.Title, ev.URL, v.opts.SessionName)))
		if !v.isLoading {
			v.writeOSC(EncodeOSC7501(StatusReport{
				State:    StateIdle,
				Progress: -1,
				Msg:      v.currentURL,
			}))
		}
	}

	if ev.CursorShape != "" {
		v.writeOSC(v.cursorTracker.Update(ev.CursorShape))
	}

	if ev.Dialog != nil {
		v.statusText = "dialog: " + ev.Dialog.Type
		v.writeOSC(EncodeOSC7501(StatusReport{
			State:    StateBlocked,
			Kind:     KindQuestion,
			Progress: -1,
			Msg:      "Browser dialog: " + ev.Dialog.Message,
		}))
		v.writeStr(v.renderChrome())
	}

	if ev.Loading != nil {
		v.isLoading = *ev.Loading
		// While paused the stream stays stopped, so keep "paused" in the status bar; Rex still
		// gets the page's working/idle state.
		if v.isLoading {
			if !v.paused {
				v.statusText = "loading"
			}
			v.writeOSC(EncodeOSC7501(StatusReport{
				State:    StateWorking,
				Progress: -1,
				Msg:      "Loading " + v.currentURL,
			}))
		} else {
			if !v.paused {
				v.statusText = "live"
			}
			v.writeOSC(EncodeOSC7501(StatusReport{
				State:    StateIdle,
				Progress: -1,
				Msg:      v.currentURL,
			}))
		}
		v.writeStr(v.renderChrome())
	}

	if ev.Frame != nil {
		_ = v.withRPC(inputRPCTimeout, func(rctx context.Context) error {
			return v.cdp.AckScreencastFrame(rctx, ev.Frame.SessionID)
		})
		if v.paused {
			return false, nil
		}
		now := time.Now()
		if !v.lastFrameAt.IsZero() && now.Sub(v.lastFrameAt) < v.minFrameInterval {
			v.pendingFrame = ev.Frame
			v.pendingFrameSession = ev.SessionID
			v.pendingFrameDocGen = ev.DocGen
			v.frameTimer.Reset(v.minFrameInterval - now.Sub(v.lastFrameAt))
			return false, nil
		}
		v.pendingFrame = nil
		v.pendingFrameSession = ""
		v.pendingFrameDocGen = 0
		v.frameTimer.Stop()
		if err := v.paintScreencastFrame(ev.Frame, ev.SessionID, ev.DocGen); err != nil {
			return true, err
		}
	}
	return false, nil
}

// startAsyncGrabDelivery derives its context directly from docCtx (cancelled synchronously
// in the CDP reader on navigation/context loss/detach/EOF) and links viewer shutdown separately,
// passing a synchronous generation check right to the SendText boundary.
func (v *viewer) startAsyncGrabDelivery(el GrabbedElement, sessionID string, docGen uint64, docCtx context.Context) {
	v.cancelPendingGrab()
	gen := v.grabGen
	parentCtx := docCtx
	if parentCtx == nil {
		parentCtx = v.ctx
	}
	gctx, cancel := context.WithCancel(parentCtx)
	var stopViewerWatch func() bool
	if parentCtx != v.ctx {
		stopViewerWatch = context.AfterFunc(v.ctx, cancel)
	}
	v.grabCancel = cancel
	v.grabDelivering = true
	cdp := v.cdp
	grabTerm := v.grabTerm
	grabDir := v.opts.GrabDir

	v.statusText = "sending element..."
	v.writeStr(v.renderChrome())

	go func() {
		defer func() {
			if stopViewerWatch != nil {
				stopViewerWatch()
			}
			cancel()
		}()
		valid := func() bool {
			return gctx.Err() == nil && cdp.DocGen(sessionID) == docGen
		}
		var shotPath string
		if valid() {
			if cx, cy, cw, ch, ok := ClipForElement(el.Rect); ok {
				capCtx, capCancel := context.WithTimeout(gctx, 3*time.Second)
				pngBytes, err := cdp.CaptureScreenshotClipOn(capCtx, sessionID, cx, cy, cw, ch)
				capCancel()
				if err == nil && len(pngBytes) > 0 && valid() {
					shotPath, _ = SaveGrabScreenshot(pngBytes, grabDir)
				}
			}
		}
		if !valid() {
			select {
			case v.grabDoneCh <- grabResultMsg{gen: gen, sessionID: sessionID, docGen: docGen, status: "live"}:
			case <-v.ctx.Done():
			}
			return
		}
		msg := grabResultMsg{gen: gen, sessionID: sessionID, docGen: docGen}
		if grabTerm != nil {
			delCtx, delCancel := context.WithTimeout(gctx, 5*time.Second)
			dest, sent := DeliverGrabbedElement(delCtx, grabTerm, el, shotPath, valid)
			delCancel()
			if sent {
				msg.status = dest
			}
		}
		if !valid() {
			select {
			case v.grabDoneCh <- grabResultMsg{gen: gen, sessionID: sessionID, docGen: docGen, status: "live"}:
			case <-v.ctx.Done():
			}
			return
		}
		if msg.status == "" {
			msg.clipboardMsg = FormatGrabPrompt(el, shotPath)
			msg.status = "element ready (OSC 52)"
		}
		select {
		case v.grabDoneCh <- msg:
		case <-v.ctx.Done():
		}
	}()
}

// coalesceMouseMoves drops a pointer move when the very next event is another move.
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
