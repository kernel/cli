//go:build !unix

package browserview

import (
	"os"
	"time"

	"golang.org/x/term"
)

func verifyDirOwnership(os.FileInfo) error { return nil }

func queryTermSize(fd int) TermSize {
	cols, rows, err := term.GetSize(fd)
	if err != nil || cols <= 0 || rows <= 0 {
		return TermSize{Cols: 80, Rows: 24}
	}
	return TermSize{Cols: cols, Rows: rows}
}

func watchResize() (<-chan struct{}, func()) {
	out := make(chan struct{}, 2)
	done := make(chan struct{})
	go func() {
		ticker := time.NewTicker(500 * time.Millisecond)
		defer ticker.Stop()
		defer close(out)
		for {
			select {
			case <-done:
				return
			case <-ticker.C:
				select {
				case out <- struct{}{}:
				default:
				}
			}
		}
	}()
	return out, func() {
		close(done)
	}
}
