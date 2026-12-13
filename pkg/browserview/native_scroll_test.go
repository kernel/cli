package browserview

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"math"
	"os"
	"runtime"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestParseNativeHelperLine(t *testing.T) {
	tests := []struct {
		line string
		want NativeInputEvent
	}{
		{
			line: "s -12.5 3.25 1 2 0 640.5 480",
			want: NativeInputEvent{Kind: NativeScroll, DeltaY: -12.5, DeltaX: 3.25, Precise: true, Phase: 2, X: 640.5, Y: 480},
		},
		{
			line: "s 1.0 0.0 0 0 0 10 20",
			want: NativeInputEvent{Kind: NativeScroll, DeltaY: 1, X: 10, Y: 20},
		},
		{
			line: "s 0.5 -0.25 1 0 4 -100 -50",
			want: NativeInputEvent{Kind: NativeScroll, DeltaY: 0.5, DeltaX: -0.25, Precise: true, Momentum: 4, X: -100, Y: -50},
		},
		{
			line: "  s 1e-05 2 1 1 0 0 0\r",
			want: NativeInputEvent{Kind: NativeScroll, DeltaY: 1e-05, DeltaX: 2, Precise: true, Phase: 1},
		},
		{
			line: "z 0.0125 300 200.5",
			want: NativeInputEvent{Kind: NativeZoom, Magnification: 0.0125, X: 300, Y: 200.5},
		},
		{
			line: "z -0.2 0 0",
			want: NativeInputEvent{Kind: NativeZoom, Magnification: -0.2},
		},
		{
			line: "scale 2.0",
			want: NativeInputEvent{Kind: NativeScale, Scale: 2},
		},
	}
	for _, tt := range tests {
		t.Run(tt.line, func(t *testing.T) {
			got, ok := ParseNativeHelperLine(tt.line)
			require.True(t, ok)
			assert.Equal(t, tt.want, got)
		})
	}
}

func TestParseNativeHelperLineRejectsMalformed(t *testing.T) {
	lines := []string{
		"",
		"   ",
		"x 1 2 3",
		"S 1 2 1 0 0 3 4",
		"s",
		"s 1 2 1 0 0 3",
		"s 1 2 1 0 0 3 4 5",
		"s one 2 1 0 0 3 4",
		"s 1 two 1 0 0 3 4",
		"s 1 2 2 0 0 3 4",
		"s 1 2 true 0 0 3 4",
		"s 1 2 1 -1 0 3 4",
		"s 1 2 1 0 4294967296 3 4",
		"s 1 2 1 0.5 0 3 4",
		"s 1 2 1 0 0 x 4",
		"s NaN 2 1 0 0 3 4",
		"s 1 Inf 1 0 0 3 4",
		"z",
		"z 0.1",
		"z 0.1 2",
		"z 0.1 2 3 4",
		"z abc 2 3",
		"z NaN 2 3",
		"scale",
		"scale two",
		"scale 0",
		"scale -2",
		"scale +Inf",
		"scale 2 2",
		"m 10 20",
	}
	for _, line := range lines {
		t.Run(line, func(t *testing.T) {
			got, ok := ParseNativeHelperLine(line)
			assert.False(t, ok)
			assert.Equal(t, NativeInputEvent{}, got)
		})
	}
}

func TestShouldEnableNativeScroll(t *testing.T) {
	env := func(vars map[string]string) func(string) string {
		return func(key string) string { return vars[key] }
	}
	tests := []struct {
		name    string
		goos    string
		enabled bool
		vars    map[string]string
		want    bool
	}{
		{name: "local darwin off by default", goos: "darwin", enabled: true, want: false},
		{name: "explicit opt-in value", goos: "darwin", enabled: true, vars: map[string]string{"KERNEL_BROWSER_NATIVE_SCROLL": "1"}, want: true},
		{name: "ssh overrides opt-in", goos: "darwin", enabled: true, vars: map[string]string{"KERNEL_BROWSER_NATIVE_SCROLL": "1", "SSH_CONNECTION": "10.0.0.1 5000 10.0.0.2 22"}, want: false},
		{name: "disabled by caller", goos: "darwin", enabled: false, want: false},
		{name: "env opt-out", goos: "darwin", enabled: true, vars: map[string]string{"KERNEL_BROWSER_NATIVE_SCROLL": "0"}, want: false},
		{name: "linux", goos: "linux", enabled: true, want: false},
		{name: "windows", goos: "windows", enabled: true, want: false},
		{name: "ssh connection", goos: "darwin", enabled: true, vars: map[string]string{"SSH_CONNECTION": "10.0.0.1 5000 10.0.0.2 22"}, want: false},
		{name: "ssh tty", goos: "darwin", enabled: true, vars: map[string]string{"SSH_TTY": "/dev/ttys003"}, want: false},
		{name: "ssh client", goos: "darwin", enabled: true, vars: map[string]string{"SSH_CLIENT": "10.0.0.1 5000 22"}, want: false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			assert.Equal(t, tt.want, ShouldEnableNativeScroll(tt.goos, tt.enabled, env(tt.vars)))
		})
	}
}

func TestScrollToCDPWheel(t *testing.T) {
	tests := []struct {
		name         string
		ev           NativeInputEvent
		wantX, wantY float64
	}{
		{name: "precise content-down scrolls up", ev: NativeInputEvent{DeltaY: 12.5, Precise: true}, wantY: -12.5},
		{name: "precise content-up scrolls down", ev: NativeInputEvent{DeltaY: -3, Precise: true}, wantY: 3},
		{name: "precise horizontal", ev: NativeInputEvent{DeltaX: 4, DeltaY: -1, Precise: true}, wantX: -4, wantY: 1},
		{name: "wheel line scrolls down", ev: NativeInputEvent{DeltaY: -1}, wantY: 40},
		{name: "wheel accelerated lines scroll up", ev: NativeInputEvent{DeltaY: 2.5}, wantY: -100},
		{name: "wheel horizontal line", ev: NativeInputEvent{DeltaX: -1}, wantX: 40},
		{name: "idle", ev: NativeInputEvent{Precise: true}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			dx, dy := ScrollToCDPWheel(tt.ev)
			assert.InDelta(t, tt.wantX, dx, 1e-9)
			assert.InDelta(t, tt.wantY, dy, 1e-9)
		})
	}

	dx, dy := ScrollToCDPWheel(NativeInputEvent{DeltaY: -2, Precise: true})
	assert.False(t, math.Signbit(dx), "idle axis must not become negative zero")
	assert.Equal(t, 2.0, dy)
}

func TestClampPageScale(t *testing.T) {
	nan, inf := math.NaN(), math.Inf(1)
	tests := []struct {
		name                   string
		current, magnification float64
		want                   float64
	}{
		{name: "zoom in", current: 1, magnification: 0.1, want: 1.1},
		{name: "zoom out", current: 2, magnification: -0.25, want: 1.5},
		{name: "no change", current: 1.75, magnification: 0, want: 1.75},
		{name: "upper clamp", current: 2.9, magnification: 0.5, want: 3},
		{name: "lower clamp", current: 0.6, magnification: -0.5, want: 0.5},
		{name: "collapse clamps to min", current: 1, magnification: -1.5, want: 0.5},
		{name: "already above max", current: 10, magnification: 0, want: 3},
		{name: "unset current", current: 0, magnification: 0.2, want: 1.2},
		{name: "negative current", current: -2, magnification: 0, want: 1},
		{name: "nan current", current: nan, magnification: 0.5, want: 1.5},
		{name: "inf current", current: inf, magnification: 0, want: 1},
		{name: "nan magnification", current: 2, magnification: nan, want: 2},
		{name: "inf magnification", current: 2, magnification: inf, want: 2},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			assert.InDelta(t, tt.want, ClampPageScale(tt.current, tt.magnification), 1e-9)
		})
	}
}

// fakeHelper stands in for the helper process: it records control lines
// written to its stdin and lets the test write protocol lines to its stdout.
type fakeHelper struct {
	stdinR   *io.PipeReader
	stdinW   *io.PipeWriter
	stdoutR  *io.PipeReader
	stdoutW  *io.PipeWriter
	commands chan string
	stdinEOF chan struct{}
	killed   chan struct{}
}

// newFakeHelper returns a helper that exits when its stdin closes (like the
// real one) unless hang is set, in which case only a kill stops it.
func newFakeHelper(hang bool) *fakeHelper {
	h := &fakeHelper{
		commands: make(chan string, 64),
		stdinEOF: make(chan struct{}),
		killed:   make(chan struct{}),
	}
	h.stdinR, h.stdinW = io.Pipe()
	h.stdoutR, h.stdoutW = io.Pipe()
	go func() {
		scanner := bufio.NewScanner(h.stdinR)
		for scanner.Scan() {
			h.commands <- scanner.Text()
		}
		close(h.stdinEOF)
		if !hang {
			h.exit()
		}
	}()
	return h
}

func (h *fakeHelper) exit() {
	_ = h.stdoutW.Close()
	_ = h.stdinR.Close()
}

func (h *fakeHelper) emit(t *testing.T, line string) {
	t.Helper()
	_, err := io.WriteString(h.stdoutW, line+"\n")
	require.NoError(t, err)
}

func (h *fakeHelper) launcher() nativeHelperLauncher {
	return func(ctx context.Context) (*nativeHelperProc, error) {
		go func() {
			<-ctx.Done()
			close(h.killed)
			h.exit()
		}()
		return &nativeHelperProc{stdin: h.stdinW, stdout: h.stdoutR}, nil
	}
}

func (h *fakeHelper) expectCommand(t *testing.T, want string) {
	t.Helper()
	select {
	case got := <-h.commands:
		require.Equal(t, want, got)
	case <-time.After(2 * time.Second):
		t.Fatalf("timed out waiting for command %q", want)
	}
}

func (h *fakeHelper) expectNoCommand(t *testing.T) {
	t.Helper()
	select {
	case got := <-h.commands:
		t.Fatalf("unexpected command %q", got)
	case <-time.After(50 * time.Millisecond):
	}
}

func recvNativeEvent(t *testing.T, ch <-chan NativeInputEvent) NativeInputEvent {
	t.Helper()
	select {
	case ev, ok := <-ch:
		require.True(t, ok, "events channel closed")
		return ev
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for native event")
		return NativeInputEvent{}
	}
}

func requireEventsClosed(t *testing.T, ch <-chan NativeInputEvent) {
	t.Helper()
	deadline := time.After(2 * time.Second)
	for {
		select {
		case _, ok := <-ch:
			if !ok {
				return
			}
		case <-deadline:
			t.Fatal("events channel was not closed")
		}
	}
}

func TestNativeHelperSessionDeliversEventsAndArms(t *testing.T) {
	h := newFakeHelper(false)
	s := startNativeHelperSession(context.Background(), h.launcher())

	h.emit(t, "scale 2.0")
	h.emit(t, "garbage line")
	h.emit(t, "s -4.0 0.0 1 2 0 100.0 200.0")
	h.emit(t, "s nope")
	h.emit(t, "z 0.05 100.0 200.0")

	assert.Equal(t, NativeInputEvent{Kind: NativeScale, Scale: 2}, recvNativeEvent(t, s.events))
	assert.Equal(t, NativeInputEvent{Kind: NativeScroll, DeltaY: -4, Precise: true, Phase: 2, X: 100, Y: 200}, recvNativeEvent(t, s.events))
	assert.Equal(t, NativeInputEvent{Kind: NativeZoom, Magnification: 0.05, X: 100, Y: 200}, recvNativeEvent(t, s.events))

	s.setFocused(false)
	h.expectNoCommand(t)
	s.setFocused(true)
	h.expectCommand(t, "arm 1")
	s.setFocused(true)
	h.expectNoCommand(t)
	s.setFocused(false)
	h.expectCommand(t, "arm 0")

	require.NoError(t, s.close())
	select {
	case <-h.stdinEOF:
	case <-time.After(2 * time.Second):
		t.Fatal("close did not close helper stdin")
	}
	requireEventsClosed(t, s.events)
	select {
	case <-h.killed:
	case <-time.After(2 * time.Second):
		t.Fatal("close did not release the helper context")
	}

	require.NoError(t, s.close(), "close is idempotent")
	s.setFocused(true)
	h.expectNoCommand(t)
}

func TestNativeHelperSessionAppliesFocusSetBeforeLaunch(t *testing.T) {
	h := newFakeHelper(false)
	release := make(chan struct{})
	launch := h.launcher()
	s := startNativeHelperSession(context.Background(), func(ctx context.Context) (*nativeHelperProc, error) {
		<-release
		return launch(ctx)
	})

	s.setFocused(true)
	h.expectNoCommand(t)
	close(release)
	h.expectCommand(t, "arm 1")
	require.NoError(t, s.close())
}

func TestNativeHelperSessionLaunchFailureClosesEvents(t *testing.T) {
	s := startNativeHelperSession(context.Background(), func(context.Context) (*nativeHelperProc, error) {
		return nil, errors.New("swiftc failed")
	})
	requireEventsClosed(t, s.events)
	s.setFocused(true)
	require.NoError(t, s.close())
}

func TestNativeHelperSessionCloseAbortsPendingLaunch(t *testing.T) {
	s := startNativeHelperSession(context.Background(), func(ctx context.Context) (*nativeHelperProc, error) {
		<-ctx.Done()
		return nil, ctx.Err()
	})
	start := time.Now()
	require.NoError(t, s.close())
	assert.Less(t, time.Since(start), nativeCloseGrace)
	requireEventsClosed(t, s.events)
}

func TestNativeHelperSessionKillsHungHelper(t *testing.T) {
	h := newFakeHelper(true)
	s := startNativeHelperSession(context.Background(), h.launcher())
	h.emit(t, "scale 1.0")
	recvNativeEvent(t, s.events)

	require.NoError(t, s.close())
	select {
	case <-h.killed:
	default:
		t.Fatal("hung helper was not killed")
	}
	requireEventsClosed(t, s.events)
}

func TestNativeHelperSessionHelperExitClosesEvents(t *testing.T) {
	h := newFakeHelper(false)
	s := startNativeHelperSession(context.Background(), h.launcher())
	h.emit(t, "scale 2.0")
	h.exit()

	assert.Equal(t, NativeScale, recvNativeEvent(t, s.events).Kind)
	requireEventsClosed(t, s.events)
	s.setFocused(true)
	require.NoError(t, s.close())
}

func TestNativeHelperSessionParentContextStopsHelper(t *testing.T) {
	h := newFakeHelper(true)
	ctx, cancel := context.WithCancel(context.Background())
	s := startNativeHelperSession(ctx, h.launcher())
	h.emit(t, "scale 2.0")
	recvNativeEvent(t, s.events)

	cancel()
	requireEventsClosed(t, s.events)
	require.NoError(t, s.close())
}

func TestNativeHelperSessionDropsOldestWhenConsumerStalls(t *testing.T) {
	h := newFakeHelper(false)
	s := startNativeHelperSession(context.Background(), h.launcher())

	const extra = 10
	total := nativeEventBuffer + extra
	for i := 0; i < total; i++ {
		h.emit(t, fmt.Sprintf("s %d 0 1 0 0 0 0", i))
	}
	h.exit()
	<-s.done

	var got []float64
	for ev := range s.events {
		got = append(got, ev.DeltaY)
	}
	require.Len(t, got, nativeEventBuffer)
	assert.Equal(t, float64(extra), got[0])
	assert.Equal(t, float64(total-1), got[len(got)-1])
	require.NoError(t, s.close())
}

func TestNativeHelperSessionConcurrentUse(t *testing.T) {
	h := newFakeHelper(false)
	go func() {
		for range h.commands {
		}
	}()
	s := startNativeHelperSession(context.Background(), h.launcher())

	var wg sync.WaitGroup
	for i := 0; i < 4; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			for j := 0; j < 200; j++ {
				s.setFocused((i+j)%2 == 0)
			}
		}(i)
	}
	wg.Add(1)
	go func() {
		defer wg.Done()
		for range s.events {
		}
	}()
	for i := 0; i < 50; i++ {
		h.emit(t, "s 1 0 1 0 0 0 0")
	}
	require.NoError(t, s.close())
	require.NoError(t, s.close())
	wg.Wait()
}

func TestStartNativeScrollDisabledReturnsNilClient(t *testing.T) {
	noEnv := func(string) string { return "" }
	overSSH := func(key string) string {
		if key == "SSH_CONNECTION" {
			return "10.0.0.1 5000 10.0.0.2 22"
		}
		return ""
	}
	optOut := func(key string) string {
		if key == "KERNEL_BROWSER_NATIVE_SCROLL" {
			return "0"
		}
		return ""
	}
	cases := []struct {
		name    string
		enabled bool
		getenv  func(string) string
	}{
		{"disabled", false, noEnv},
		{"ssh", true, overSSH},
		{"opt-out", true, optOut},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			client, err := StartNativeScroll(context.Background(), tc.enabled, tc.getenv)
			require.NoError(t, err)
			require.Nil(t, client)
			assert.Nil(t, client.Events())
			client.SetFocused(true)
			assert.NoError(t, client.Close())
		})
	}
}

// TestNativeScrollHelperEndToEnd compiles and runs the real Swift helper. It
// needs macOS with the Xcode Command Line Tools, so it is opt-in:
//
//	KERNEL_TEST_NATIVE_SCROLL=1 go test ./pkg/browserview -run NativeScrollHelperEndToEnd -v
func TestNativeScrollHelperEndToEnd(t *testing.T) {
	if runtime.GOOS != "darwin" || os.Getenv("KERNEL_TEST_NATIVE_SCROLL") != "1" {
		t.Skip("set KERNEL_TEST_NATIVE_SCROLL=1 on macOS to run")
	}
	t.Setenv("HOME", t.TempDir())
	optInEnv := func(k string) string {
		if k == "KERNEL_BROWSER_NATIVE_SCROLL" {
			return "1"
		}
		return ""
	}

	for _, run := range []string{"compile", "cached"} {
		start := time.Now()
		client, err := StartNativeScroll(context.Background(), true, optInEnv)
		require.NoError(t, err)
		require.NotNil(t, client, "swiftc and the Command Line Tools are required")

		select {
		case ev, ok := <-client.Events():
			require.True(t, ok, "%s: helper failed to start", run)
			assert.Equal(t, NativeScale, ev.Kind)
			assert.Greater(t, ev.Scale, 0.0)
		case <-time.After(30 * time.Second):
			t.Fatalf("%s: no scale event from helper", run)
		}
		t.Logf("%s: first event after %s", run, time.Since(start).Round(time.Millisecond))

		client.SetFocused(true)
		client.SetFocused(false)
		require.NoError(t, client.Close())
		requireEventsClosed(t, client.Events())
	}
}
