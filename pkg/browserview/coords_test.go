package browserview

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestComputeLayoutAndMapping(t *testing.T) {
	// 100x40 terminal, 1000x800 pixels => 10x20 px per cell.
	// With 1 chrome row, image area is 1000x780 (rows 2..40).
	// Browser viewport 1280x640 (2:1) fits at width 1000, height 500 => 100 cols x 25 rows.
	// Vertical padding = (39 - 25) / 2 = 7 rows => starts at row 1 + 7 + 1 = 9 (OffY = 8*20 = 160).
	term := TermSize{Cols: 100, Rows: 40, PixelW: 1000, PixelH: 800}
	l := ComputeLayout(term, 1280, 640, 1)

	assert.Equal(t, 1, l.StartCol)
	assert.Equal(t, 9, l.StartRow)
	assert.Equal(t, 100, l.DrawCols)
	assert.Equal(t, 25, l.DrawRows)
	assert.Equal(t, 0, l.OffX)
	assert.Equal(t, 160, l.OffY)
	assert.Equal(t, 1000, l.AvailW)
	assert.Equal(t, 780, l.AvailH)
	assert.Equal(t, 1000, l.DrawW)
	assert.Equal(t, 500, l.DrawH)

	// Click in chrome bar (py=10) -> out of bounds.
	_, _, ok := MapPixelToViewport(l, 500, 10)
	assert.False(t, ok)

	// Click in top letterbox margin (py=100) -> out of bounds.
	_, _, ok = MapPixelToViewport(l, 500, 100)
	assert.False(t, ok)

	// Top-left pixel of image (1-indexed: px=1, py=161) -> (0, 0).
	bx, by, ok := MapPixelToViewport(l, 1, 161)
	require.True(t, ok)
	assert.InDelta(t, 0, bx, 0.01)
	assert.InDelta(t, 0, by, 0.01)

	// Center pixel (px=501, py=411) -> (640, 320).
	bx, by, ok = MapPixelToViewport(l, 501, 411)
	require.True(t, ok)
	assert.InDelta(t, 640, bx, 0.5)
	assert.InDelta(t, 320, by, 0.5)

	// SGR-1006 cell click at top-left image cell (col=1, row=9).
	bx, by, ok = MapCellToViewport(l, 1, 9)
	require.True(t, ok)
	assert.Greater(t, bx, 0.0)
	assert.Greater(t, by, 0.0)

	// Cell click in chrome row (row=1) -> out of bounds.
	_, _, ok = MapCellToViewport(l, 5, 1)
	assert.False(t, ok)

	// Clamped release in chrome row clamps y to top edge (0) while preserving x.
	bx, by, ok = MapPixelToViewportClamped(l, 501, 5)
	require.True(t, ok)
	assert.InDelta(t, 640, bx, 0.5)
	assert.InDelta(t, 0, by, 0.01)
}
