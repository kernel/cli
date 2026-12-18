//go:build unix

package browserview

import (
	"context"
	"sync"
	"sync/atomic"
	"syscall"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

func TestFitViewportDebouncesPaneResizes(t *testing.T) {
	srv := newFlakyCDPServer(t, 0)

	var size atomic.Value
	size.Store(TermSize{Cols: 80, Rows: 24, PixelW: 800, PixelH: 480})

	var mu sync.Mutex
	var resizes [][2]int
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	h := runViewer(t, ctx, srv.wsURL(), func(o *Options) {
		o.FitViewport = true
		o.SizeFunc = func() TermSize { return size.Load().(TermSize) }
		o.ResizeViewport = func(_ context.Context, w, hgt int) error {
			mu.Lock()
			resizes = append(resizes, [2]int{w, hgt})
			mu.Unlock()
			srv.setLayout(w, hgt-defaultDisplayChromeHeight)
			return nil
		}
	})
	require.Eventually(t, func() bool { return srv.screencasts.Load() >= 1 }, 2*time.Second, 10*time.Millisecond)

	// A drag-resize burst: several sizes in quick succession.
	for _, px := range []int{900, 950, 1000} {
		size.Store(TermSize{Cols: px / 10, Rows: 30, PixelW: px, PixelH: 600})
		require.NoError(t, syscall.Kill(syscall.Getpid(), syscall.SIGWINCH))
		time.Sleep(50 * time.Millisecond)
	}

	require.Eventually(t, func() bool {
		mu.Lock()
		defer mu.Unlock()
		return len(resizes) == 2
	}, 2*time.Second, 10*time.Millisecond)
	time.Sleep(resizeDebounce + 100*time.Millisecond)
	h.quit(t)

	mu.Lock()
	defer mu.Unlock()
	// Initial fit plus exactly one debounced fit for the final 1000x600 pane (580px below the status bar).
	require.Equal(t, [][2]int{
		{800, 460 + defaultDisplayChromeHeight},
		{1000, 580 + defaultDisplayChromeHeight},
	}, resizes)
}
