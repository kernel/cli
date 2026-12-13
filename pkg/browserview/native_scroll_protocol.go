package browserview

import (
	"bufio"
	"context"
	"errors"
	"io"
	"math"
	"strconv"
	"strings"
	"sync"
	"time"
)

type NativeInputKind int

const (
	NativeScroll NativeInputKind = iota
	NativeZoom
	NativeScale
)

// NativeInputEvent is one line of output from the macOS trackpad helper.
// DeltaX/DeltaY carry AppKit scrollingDelta values, Phase/Momentum carry the
// raw NSEvent.Phase bitmasks, and X/Y are the cursor position in global
// display points (origin top-left).
type NativeInputEvent struct {
	Kind          NativeInputKind
	DeltaX        float64
	DeltaY        float64
	Magnification float64
	Scale         float64
	X             float64
	Y             float64
	Precise       bool
	Phase         uint32
	Momentum      uint32
}

const (
	MinPageScale = 0.5
	MaxPageScale = 3.0

	// Chromium scrolls 40 CSS pixels per line for non-precise Cocoa wheel events.
	wheelLinePixels = 40
)

// ParseNativeHelperLine decodes one helper stdout line:
//
//	s <deltaY> <deltaX> <precise:0|1> <phase> <momentum> <x> <y>
//	z <magnification> <x> <y>
//	scale <factor>
func ParseNativeHelperLine(line string) (NativeInputEvent, bool) {
	fields := strings.Fields(line)
	if len(fields) == 0 {
		return NativeInputEvent{}, false
	}
	switch fields[0] {
	case "s":
		if len(fields) != 8 || (fields[3] != "0" && fields[3] != "1") {
			return NativeInputEvent{}, false
		}
		nums, ok := parseFiniteFloats(fields[1], fields[2], fields[6], fields[7])
		if !ok {
			return NativeInputEvent{}, false
		}
		phase, err := strconv.ParseUint(fields[4], 10, 32)
		if err != nil {
			return NativeInputEvent{}, false
		}
		momentum, err := strconv.ParseUint(fields[5], 10, 32)
		if err != nil {
			return NativeInputEvent{}, false
		}
		return NativeInputEvent{
			Kind:     NativeScroll,
			DeltaY:   nums[0],
			DeltaX:   nums[1],
			Precise:  fields[3] == "1",
			Phase:    uint32(phase),
			Momentum: uint32(momentum),
			X:        nums[2],
			Y:        nums[3],
		}, true
	case "z":
		if len(fields) != 4 {
			return NativeInputEvent{}, false
		}
		nums, ok := parseFiniteFloats(fields[1], fields[2], fields[3])
		if !ok {
			return NativeInputEvent{}, false
		}
		return NativeInputEvent{Kind: NativeZoom, Magnification: nums[0], X: nums[1], Y: nums[2]}, true
	case "scale":
		if len(fields) != 2 {
			return NativeInputEvent{}, false
		}
		nums, ok := parseFiniteFloats(fields[1])
		if !ok || nums[0] <= 0 {
			return NativeInputEvent{}, false
		}
		return NativeInputEvent{Kind: NativeScale, Scale: nums[0]}, true
	}
	return NativeInputEvent{}, false
}

func parseFiniteFloats(fields ...string) ([]float64, bool) {
	out := make([]float64, len(fields))
	for i, f := range fields {
		v, err := strconv.ParseFloat(f, 64)
		if err != nil || math.IsNaN(v) || math.IsInf(v, 0) {
			return nil, false
		}
		out[i] = v
	}
	return out, true
}

// ShouldEnableNativeScroll reports whether the macOS AppKit smooth-scroll helper should
// start. Because macOS global NSEvent monitors cannot verify individual split-pane bounds
// inside a multi-pane terminal window, native scroll is opt-in (KERNEL_BROWSER_NATIVE_SCROLL=1)
// and standard pane-scoped SGR wheel events are used by default.
func ShouldEnableNativeScroll(goos string, enabled bool, getenv func(string) string) bool {
	if goos != "darwin" || !enabled || getenv == nil {
		return false
	}
	if isRemoteEnv(getenv) {
		return false
	}
	switch strings.ToLower(strings.TrimSpace(getenv("KERNEL_BROWSER_NATIVE_SCROLL"))) {
	case "1", "true", "on", "yes":
		return true
	default:
		return false
	}
}

// ScrollToCDPWheel converts an AppKit scroll event into Input.dispatchMouseEvent
// wheel deltas in CSS pixels. AppKit deltas are positive when content moves
// down/right (scrolling toward the top/left); web wheel deltas are the opposite.
func ScrollToCDPWheel(ev NativeInputEvent) (deltaX, deltaY float64) {
	unit := 1.0
	if !ev.Precise {
		unit = wheelLinePixels
	}
	// Subtract from zero rather than negate so an idle axis stays +0.
	return 0 - ev.DeltaX*unit, 0 - ev.DeltaY*unit
}

// ClampPageScale applies an AppKit magnification delta (fractional change, as
// in NSEvent.magnification) to the current page scale factor and clamps the
// result to [MinPageScale, MaxPageScale].
func ClampPageScale(current, magnification float64) float64 {
	if math.IsNaN(current) || math.IsInf(current, 0) || current <= 0 {
		current = 1
	}
	if math.IsNaN(magnification) || math.IsInf(magnification, 0) {
		magnification = 0
	}
	return math.Min(MaxPageScale, math.Max(MinPageScale, current*(1+magnification)))
}

const (
	nativeEventBuffer = 256
	nativeCloseGrace  = 500 * time.Millisecond
	nativeKillWait    = 2 * time.Second
)

// nativeHelperProc is a running helper: line protocol on stdin/stdout, and
// wait (optional) reaps the process once stdout reaches EOF.
type nativeHelperProc struct {
	stdin  io.WriteCloser
	stdout io.Reader
	wait   func() error
}

// nativeHelperLauncher starts the helper. Cancelling ctx must kill it.
type nativeHelperLauncher func(ctx context.Context) (*nativeHelperProc, error)

// nativeHelperSession drives the helper line protocol. It launches the helper
// in the background, so a slow first launch never blocks the caller, and
// closes events when the launch fails or the helper exits.
type nativeHelperSession struct {
	events chan NativeInputEvent
	done   chan struct{}
	cancel context.CancelFunc

	mu      sync.Mutex
	stdin   io.WriteCloser
	focused bool
	closed  bool

	closeOnce sync.Once
	closeErr  error
}

func startNativeHelperSession(ctx context.Context, launch nativeHelperLauncher) *nativeHelperSession {
	ctx, cancel := context.WithCancel(ctx)
	s := &nativeHelperSession{
		events: make(chan NativeInputEvent, nativeEventBuffer),
		done:   make(chan struct{}),
		cancel: cancel,
	}
	go s.run(ctx, launch)
	return s
}

func (s *nativeHelperSession) run(ctx context.Context, launch nativeHelperLauncher) {
	defer close(s.done)
	proc, err := launch(ctx)
	if err != nil {
		close(s.events)
		return
	}
	s.attach(proc.stdin)
	scanner := bufio.NewScanner(proc.stdout)
	for scanner.Scan() {
		if ev, ok := ParseNativeHelperLine(scanner.Text()); ok {
			s.push(ev)
		}
	}
	s.detach()
	close(s.events)
	if proc.wait != nil {
		_ = proc.wait()
	}
}

// push never blocks the reader: when the consumer falls behind, the oldest
// queued event is dropped so the helper is never back-pressured.
func (s *nativeHelperSession) push(ev NativeInputEvent) {
	for {
		select {
		case s.events <- ev:
			return
		default:
		}
		select {
		case <-s.events:
		default:
		}
	}
}

func (s *nativeHelperSession) attach(stdin io.WriteCloser) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		_ = stdin.Close()
		return
	}
	s.stdin = stdin
	if s.focused {
		_, _ = io.WriteString(stdin, "arm 1\n")
	}
}

func (s *nativeHelperSession) detach() {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.stdin != nil {
		_ = s.stdin.Close()
		s.stdin = nil
	}
}

func (s *nativeHelperSession) setFocused(focused bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed || s.focused == focused {
		return
	}
	s.focused = focused
	if !focused {
		// Drop any queued scroll/zoom backlog on blur so gestures cannot leak after losing focus.
		s.drain()
	}
	if s.stdin == nil {
		return
	}
	line := "arm 0\n"
	if focused {
		line = "arm 1\n"
	}
	_, _ = io.WriteString(s.stdin, line)
}

func (s *nativeHelperSession) drain() {
	for {
		select {
		case _, ok := <-s.events:
			if !ok {
				return
			}
		default:
			return
		}
	}
}

// close asks the helper to exit by closing its stdin, then kills it if it has
// not exited within the grace period.
func (s *nativeHelperSession) close() error {
	s.closeOnce.Do(func() {
		s.mu.Lock()
		s.closed = true
		stdin := s.stdin
		s.stdin = nil
		s.mu.Unlock()

		if stdin != nil {
			_ = stdin.Close()
		} else {
			s.cancel()
		}
		if !s.waitDone(nativeCloseGrace) {
			s.cancel()
			if !s.waitDone(nativeKillWait) {
				s.closeErr = errors.New("native scroll helper did not exit")
			}
		}
		s.cancel()
	})
	return s.closeErr
}

func (s *nativeHelperSession) waitDone(d time.Duration) bool {
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-s.done:
		return true
	case <-t.C:
		return false
	}
}
