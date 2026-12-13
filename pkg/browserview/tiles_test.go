package browserview

import (
	"bytes"
	"errors"
	"fmt"
	"image"
	"image/color"
	"image/jpeg"
	"math"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func tileEnv(m map[string]string) func(string) string {
	return func(k string) string { return m[k] }
}

// tileTestImage is a deterministic gradient, so every tile has distinct content.
func tileTestImage(w, h int) *image.RGBA {
	img := image.NewRGBA(image.Rect(0, 0, w, h))
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			img.SetRGBA(x, y, color.RGBA{R: uint8(40 + x%160), G: uint8(40 + y%160), B: uint8(40 + (x+y)%160), A: 255})
		}
	}
	return img
}

func tileCloneImage(src *image.RGBA) *image.RGBA {
	dst := image.NewRGBA(src.Rect)
	copy(dst.Pix, src.Pix)
	return dst
}

func tileFillRect(img *image.RGBA, r image.Rectangle, c color.RGBA) {
	for y := r.Min.Y; y < r.Max.Y; y++ {
		for x := r.Min.X; x < r.Max.X; x++ {
			img.SetRGBA(x, y, c)
		}
	}
}

// tileShift adds delta to every channel of every pixel in r.
func tileShift(img *image.RGBA, r image.Rectangle, delta int) {
	for y := r.Min.Y; y < r.Max.Y; y++ {
		for x := r.Min.X; x < r.Max.X; x++ {
			c := img.RGBAAt(x, y)
			c.R, c.G, c.B = uint8(int(c.R)+delta), uint8(int(c.G)+delta), uint8(int(c.B)+delta)
			img.SetRGBA(x, y, c)
		}
	}
}

// tileNativeLayout shows a (drawCols*cw) x (drawRows*ch) frame 1:1 starting at the given cell.
func tileNativeLayout(drawCols, drawRows, cw, ch, startCol, startRow int) Layout {
	return Layout{
		CellW: float64(cw), CellH: float64(ch),
		StartCol: startCol, StartRow: startRow,
		DrawCols: drawCols, DrawRows: drawRows,
		OffX: (startCol - 1) * cw, OffY: (startRow - 1) * ch,
		DrawW: drawCols * cw, DrawH: drawRows * ch,
	}
}

type tileCall struct {
	id, w, h           int
	startCol, startRow int
	drawCols, drawRows int
	offsetX, offsetY   int
	rgb                []byte
}

type tileRecorder struct {
	fulls   int
	calls   []tileCall
	fullErr error
	tileErr error
}

func (r *tileRecorder) full(rgb []byte, w, h int) ([]byte, error) {
	if r.fullErr != nil {
		return nil, r.fullErr
	}
	r.fulls++
	return fmt.Appendf(nil, "<full %dx%d>", w, h), nil
}

func (r *tileRecorder) tile(id int, rgb []byte, w, h, startCol, startRow, drawCols, drawRows, offsetX, offsetY int) ([]byte, error) {
	if r.tileErr != nil {
		return nil, r.tileErr
	}
	r.calls = append(r.calls, tileCall{id, w, h, startCol, startRow, drawCols, drawRows, offsetX, offsetY, bytes.Clone(rgb)})
	return fmt.Appendf(nil, "<tile %d>", id), nil
}

func (r *tileRecorder) ids() []int {
	ids := make([]int, len(r.calls))
	for i, c := range r.calls {
		ids[i] = c.id
	}
	return ids
}

func tileDelete(ids ...int) string {
	var s string
	for _, id := range ids {
		s += fmt.Sprintf("\x1b_Ga=d,d=I,i=%d,q=2\x1b\\", id)
	}
	return s
}

// tileSubRGB cuts the tightly packed RGB24 of r out of img.
func tileSubRGB(img image.Image, r image.Rectangle) []byte {
	rgb, w, _ := ImageToRGB24(img)
	out := make([]byte, 0, r.Dx()*r.Dy()*3)
	for y := r.Min.Y; y < r.Max.Y; y++ {
		out = append(out, rgb[(y*w+r.Min.X)*3:(y*w+r.Max.X)*3]...)
	}
	return out
}

func requireTilesCoverFrameOnce(t *testing.T, tiles []Tile, frameW, frameH int) {
	t.Helper()
	require.NotEmpty(t, tiles)
	hits := make([]uint8, frameW*frameH)
	for i, tl := range tiles {
		require.Equal(t, FirstTileImageID+i, tl.ID)
		require.Positive(t, tl.W, "tile %d", i)
		require.Positive(t, tl.H, "tile %d", i)
		require.True(t, tl.X >= 0 && tl.Y >= 0 && tl.X+tl.W <= frameW && tl.Y+tl.H <= frameH, "tile %d outside the frame: %+v", i, tl)
		for y := tl.Y; y < tl.Y+tl.H; y++ {
			for x := tl.X; x < tl.X+tl.W; x++ {
				hits[y*frameW+x]++
			}
		}
	}
	for i, n := range hits {
		if n != 1 {
			t.Fatalf("frame pixel (%d,%d) is covered %d times", i%frameW, i/frameW, n)
		}
	}
}

// requireTilesCoverCellsOnce checks that cell-aligned tiles fill the draw area cell for cell.
func requireTilesCoverCellsOnce(t *testing.T, tiles []Tile, l Layout) {
	t.Helper()
	hits := make([]uint8, l.DrawCols*l.DrawRows)
	for i, tl := range tiles {
		require.Zero(t, tl.OffsetX, "tile %d", i)
		require.Zero(t, tl.OffsetY, "tile %d", i)
		require.Positive(t, tl.DrawCols, "tile %d", i)
		require.Positive(t, tl.DrawRows, "tile %d", i)
		c0, r0 := tl.StartCol-l.StartCol, tl.StartRow-l.StartRow
		require.True(t, c0 >= 0 && r0 >= 0 && c0+tl.DrawCols <= l.DrawCols && r0+tl.DrawRows <= l.DrawRows, "tile %d outside the draw area: %+v", i, tl)
		for r := r0; r < r0+tl.DrawRows; r++ {
			for c := c0; c < c0+tl.DrawCols; c++ {
				hits[r*l.DrawCols+c]++
			}
		}
	}
	for i, n := range hits {
		if n != 1 {
			t.Fatalf("cell (%d,%d) is covered %d times", i%l.DrawCols, i/l.DrawCols, n)
		}
	}
}

func TestParseTileMode(t *testing.T) {
	cases := map[string]TileMode{
		"":       TileModeAuto,
		"auto":   TileModeAuto,
		"bogus":  TileModeAuto,
		"on":     TileModeOn,
		" ON ":   TileModeOn,
		"1":      TileModeOn,
		"off":    TileModeOff,
		"Off":    TileModeOff,
		"false":  TileModeOff,
		"0":      TileModeOff,
		"auto\n": TileModeAuto,
	}
	for value, want := range cases {
		assert.Equal(t, want, ParseTileMode(tileEnv(map[string]string{"KERNEL_BROWSER_TILES": value})), "value %q", value)
	}
	assert.Equal(t, TileModeAuto, ParseTileMode(nil))
}

func TestTilesEnabled(t *testing.T) {
	rex := tileEnv(map[string]string{"TERM_PROGRAM": "rex"})
	kitty := tileEnv(map[string]string{"TERM": "xterm-kitty", "KITTY_WINDOW_ID": "1"})
	ghostty := tileEnv(map[string]string{"TERM_PROGRAM": "ghostty"})
	wezterm := tileEnv(map[string]string{"TERM_PROGRAM": "WezTerm"})
	tmux := tileEnv(map[string]string{"TERM_PROGRAM": "ghostty", "TMUX": "/tmp/tmux-501/default,1,0"})
	tmuxTerm := tileEnv(map[string]string{"REX_BLOCK": "block:1", "TERM": "tmux-256color"})

	assert.True(t, TilesEnabled(TileModeAuto, RendererKitty, rex))
	assert.True(t, TilesEnabled(TileModeAuto, RendererKitty, tileEnv(map[string]string{"REX_BLOCK": "block:1"})))
	assert.True(t, TilesEnabled(TileModeAuto, RendererKitty, kitty))
	assert.True(t, TilesEnabled(TileModeAuto, RendererKitty, ghostty))
	assert.False(t, TilesEnabled(TileModeAuto, RendererKitty, wezterm))
	assert.False(t, TilesEnabled(TileModeAuto, RendererKitty, tmux))
	assert.False(t, TilesEnabled(TileModeAuto, RendererKitty, tmuxTerm))
	assert.False(t, TilesEnabled(TileModeAuto, RendererKitty, nil))
	assert.False(t, TilesEnabled(TileModeAuto, RendererHalfblock, rex), "half-blocks cannot overlay images")

	assert.True(t, TilesEnabled(TileModeOn, RendererKitty, wezterm))
	assert.True(t, TilesEnabled(TileModeOn, RendererKitty, tmux))
	assert.False(t, TilesEnabled(TileModeOn, RendererHalfblock, rex))
	assert.False(t, TilesEnabled(TileModeOff, RendererKitty, rex))
}

func TestTilePxFor(t *testing.T) {
	none := tileEnv(nil)

	assert.Equal(t, 256, TilePxFor(false, 1920, 1080, none))
	assert.Equal(t, 256, TilePxFor(true, 1512, 982, none))
	assert.Equal(t, 256, TilePxFor(true, 3024, 1964, none), "the baseline itself is not scaled")
	assert.Equal(t, 256, TilePxFor(true, 0, 0, none))
	assert.Equal(t, 416, TilePxFor(true, 5120, 2880, nil), "a nil getenv reads no override")

	// 5K on Rex: sqrt(5120*2880 / (3024*1964)) = 1.5757, 256*1.5757 = 403.4, next multiple of 16.
	assert.Equal(t, 416, TilePxFor(true, 5120, 2880, none))
	assert.Equal(t, 256, TilePxFor(false, 5120, 2880, none), "only Rex scales tiles with the window")
	assert.Equal(t, 272, TilePxFor(true, 3025, 1964, none), "any growth rounds up to the next multiple of 16")
	assert.Equal(t, 2048, TilePxFor(true, 100000, 100000, none))

	px := func(v string) int {
		return TilePxFor(true, 5120, 2880, tileEnv(map[string]string{"KERNEL_BROWSER_TILE_PX": v}))
	}
	assert.Equal(t, 128, px("128"))
	assert.Equal(t, 304, px(" 300 "), "rounded up to a multiple of 16")
	assert.Equal(t, 64, px("10"))
	assert.Equal(t, 64, px("-4"))
	assert.Equal(t, 2048, px("5000"))
	assert.Equal(t, 2048, px("2040"))
	assert.Equal(t, 416, px("big"), "an unreadable override is ignored")
	assert.Equal(t, 416, px(""))

	count := func(w, h int) int {
		return len(layoutTiles(w, h, TilePxFor(true, w, h, none), tileNativeLayout(w, h, 1, 1, 1, 1)))
	}
	assert.LessOrEqual(t, count(5120, 2880), count(3024, 1964)+13, "a 5K window needs about as many tiles as the baseline")
	assert.Less(t, count(5120, 2880), len(layoutTiles(5120, 2880, DefaultTilePx, tileNativeLayout(5120, 2880, 1, 1, 1, 1))))
}

func TestLayoutTilesNativeCoversFrameExactlyOnce(t *testing.T) {
	const cw, ch = 10, 20
	l := tileNativeLayout(60, 15, cw, ch, 3, 2)
	tiles := layoutTiles(600, 300, 256, l)

	require.Len(t, tiles, 3*2)
	requireTilesCoverFrameOnce(t, tiles, 600, 300)
	assert.Equal(t, Tile{ID: FirstTileImageID, W: 256, H: 256, StartCol: 3, StartRow: 2}, tiles[0])
	last := tiles[5]
	assert.Equal(t, [4]int{512, 256, 88, 44}, [4]int{last.X, last.Y, last.W, last.H}, "the last tile is clipped to the frame")

	for i, tl := range tiles {
		assert.Zero(t, tl.DrawCols, "tile %d is shown at native size", i)
		assert.Zero(t, tl.DrawRows, "tile %d is shown at native size", i)
		assert.Less(t, tl.OffsetX, cw)
		assert.Less(t, tl.OffsetY, ch)
		assert.Equal(t, l.OffX+tl.X, (tl.StartCol-1)*cw+tl.OffsetX, "tile %d lands on its frame pixel column", i)
		assert.Equal(t, l.OffY+tl.Y, (tl.StartRow-1)*ch+tl.OffsetY, "tile %d lands on its frame pixel row", i)
	}
	// Frame x=256 is terminal pixel 276: 27 whole cells of 10px, then 6px into cell 28.
	assert.Equal(t, 28, tiles[1].StartCol)
	assert.Equal(t, 6, tiles[1].OffsetX)
	// Frame y=256 is terminal pixel 276: 13 whole cells of 20px, then 16px into cell 14.
	assert.Equal(t, 14, tiles[3].StartRow)
	assert.Equal(t, 16, tiles[3].OffsetY)
}

func TestLayoutTilesScaledCoversFrameAndCellsExactlyOnce(t *testing.T) {
	cases := []struct {
		name           string
		frameW, frameH int
		tilePx         int
		layout         Layout
	}{
		{
			name:   "downscaled",
			frameW: 1280, frameH: 800, tilePx: 256,
			layout: Layout{CellW: 9, CellH: 18, StartCol: 4, StartRow: 2, DrawCols: 100, DrawRows: 40, OffX: 27, OffY: 18, DrawW: 900, DrawH: 720},
		},
		{
			name:   "upscaled",
			frameW: 640, frameH: 400, tilePx: 64,
			layout: Layout{CellW: 10, CellH: 20, StartCol: 1, StartRow: 2, DrawCols: 128, DrawRows: 40, OffY: 20, DrawW: 1280, DrawH: 800},
		},
		{
			name:   "fractional cells at matching pixel size",
			frameW: 850, frameH: 510, tilePx: 256,
			layout: Layout{CellW: 8.5, CellH: 17, StartCol: 1, StartRow: 2, DrawCols: 100, DrawRows: 30, OffY: 17, DrawW: 850, DrawH: 510},
		},
		{
			name:   "frame is not a multiple of the cell grid",
			frameW: 1277, frameH: 799, tilePx: 256,
			layout: Layout{CellW: 7, CellH: 15, StartCol: 2, StartRow: 3, DrawCols: 183, DrawRows: 53, OffX: 7, OffY: 30, DrawW: 1281, DrawH: 795},
		},
		{
			name:   "fewer frame pixels than cells",
			frameW: 50, frameH: 30, tilePx: 16,
			layout: Layout{CellW: 8, CellH: 16, StartCol: 1, StartRow: 1, DrawCols: 120, DrawRows: 45, DrawW: 960, DrawH: 720},
		},
		{
			name:   "one pixel",
			frameW: 1, frameH: 1, tilePx: 256,
			layout: Layout{CellW: 8, CellH: 16, StartCol: 1, StartRow: 1, DrawCols: 80, DrawRows: 24, DrawW: 640, DrawH: 384},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			l := tc.layout
			tiles := layoutTiles(tc.frameW, tc.frameH, tc.tilePx, l)
			requireTilesCoverFrameOnce(t, tiles, tc.frameW, tc.frameH)
			requireTilesCoverCellsOnce(t, tiles, l)

			for i, tl := range tiles {
				c0, r0 := tl.StartCol-l.StartCol, tl.StartRow-l.StartRow
				exactX := float64(c0) * float64(tc.frameW) / float64(l.DrawCols)
				exactY := float64(r0) * float64(tc.frameH) / float64(l.DrawRows)
				assert.LessOrEqual(t, math.Abs(float64(tl.X)-exactX), 0.5, "tile %d is off its proportional column", i)
				assert.LessOrEqual(t, math.Abs(float64(tl.Y)-exactY), 0.5, "tile %d is off its proportional row", i)
				assert.LessOrEqual(t, tl.W, tc.tilePx*3/2+1, "tile %d outgrew the tile size", i)
				assert.LessOrEqual(t, tl.H, tc.tilePx*3/2+1, "tile %d outgrew the tile size", i)
			}
		})
	}
}

func TestLayoutTilesScaledSpansStayNearTheTileSize(t *testing.T) {
	// 1280 frame pixels over 100 columns is 12.8px per column, so a 256px tile is 20 columns.
	// 800 over 40 rows is 20px per row, so 256px rounds to 13 rows of 260px.
	l := Layout{CellW: 9, CellH: 18, StartCol: 4, StartRow: 2, DrawCols: 100, DrawRows: 40, OffX: 27, OffY: 18, DrawW: 900, DrawH: 720}
	tiles := layoutTiles(1280, 800, 256, l)

	require.Len(t, tiles, 5*4)
	assert.Equal(t, Tile{ID: FirstTileImageID, W: 256, H: 260, StartCol: 4, StartRow: 2, DrawCols: 20, DrawRows: 13}, tiles[0])
	assert.Equal(t, Tile{ID: FirstTileImageID + 6, X: 256, Y: 260, W: 256, H: 260, StartCol: 24, StartRow: 15, DrawCols: 20, DrawRows: 13}, tiles[6])
	assert.Equal(t, Tile{ID: FirstTileImageID + 19, X: 1024, Y: 780, W: 256, H: 20, StartCol: 84, StartRow: 41, DrawCols: 20, DrawRows: 1}, tiles[19])
}

func TestLayoutTilesFollowsComputeLayout(t *testing.T) {
	// A 9x18 cell terminal: the 1280x800 viewport letterboxes into 160 columns by 50 rows.
	term := TermSize{Cols: 213, Rows: 51, PixelW: 1917, PixelH: 918}
	l := ComputeLayout(term, 1280, 800, 1)
	require.Equal(t, 9.0, l.CellW)
	require.Equal(t, 18.0, l.CellH)

	scaled := layoutTiles(1280, 800, DefaultTilePx, l)
	requireTilesCoverFrameOnce(t, scaled, 1280, 800)
	requireTilesCoverCellsOnce(t, scaled, l)

	native := layoutTiles(l.DrawW, l.DrawH, DefaultTilePx, l)
	requireTilesCoverFrameOnce(t, native, l.DrawW, l.DrawH)
	for _, tl := range native {
		assert.Zero(t, tl.DrawCols)
		assert.Equal(t, l.OffX+tl.X, (tl.StartCol-1)*9+tl.OffsetX)
		assert.Equal(t, l.OffY+tl.Y, (tl.StartRow-1)*18+tl.OffsetY)
	}
	assert.Equal(t, l.StartCol, native[0].StartCol)
	assert.Equal(t, l.StartRow, native[0].StartRow)
}

func TestLayoutTilesWithoutDrawAreaIsOneTile(t *testing.T) {
	tiles := layoutTiles(300, 200, 64, Layout{StartCol: 1, StartRow: 1})
	require.Len(t, tiles, 1)
	requireTilesCoverFrameOnce(t, tiles, 300, 200)
}

func TestRenderDiffFirstFrameIsFullThenUnchangedFrameIsSkipped(t *testing.T) {
	l := tileNativeLayout(40, 12, 8, 16, 3, 2)
	img := tileTestImage(320, 192)
	g := NewTileGrid(64, false, 0)
	rec := &tileRecorder{}

	payload, stats, err := g.RenderDiff(img, l, rec.full, rec.tile)
	require.NoError(t, err)
	assert.Equal(t, "<full 320x192>", string(payload))
	assert.Equal(t, TileFrameStats{FullFrame: true, TotalTiles: 15, DirtyTiles: 15, RawBytes: 320 * 192 * 3}, stats)
	requireTilesCoverFrameOnce(t, g.Tiles(), 320, 192)

	payload, stats, err = g.RenderDiff(tileCloneImage(img), l, rec.full, rec.tile)
	require.NoError(t, err)
	assert.Empty(t, payload, "an unchanged frame sends zero bytes")
	assert.Equal(t, TileFrameStats{Skipped: true, TotalTiles: 15}, stats)
	assert.Equal(t, 1, rec.fulls)
	assert.Empty(t, rec.calls)
}

func TestRenderDiffSendsOnlyTheTilesASmallChangeTouches(t *testing.T) {
	l := tileNativeLayout(40, 12, 8, 16, 3, 2)
	img := tileTestImage(320, 192)
	g := NewTileGrid(64, false, 0)
	rec := &tileRecorder{}
	_, _, err := g.RenderDiff(img, l, rec.full, rec.tile)
	require.NoError(t, err)

	// 10x10 pixels inside the tile at column 1, row 1 (index 1*5+1).
	next := tileCloneImage(img)
	tileFillRect(next, image.Rect(70, 70, 80, 80), color.RGBA{R: 255, A: 255})
	payload, stats, err := g.RenderDiff(next, l, rec.full, rec.tile)
	require.NoError(t, err)
	assert.Equal(t, "<tile 100006>", string(payload))
	assert.Equal(t, TileFrameStats{TotalTiles: 15, DirtyTiles: 1, SentTiles: 1, RawBytes: 64 * 64 * 3}, stats)
	require.Len(t, rec.calls, 1)
	call := rec.calls[0]
	assert.Equal(t, 64, call.w)
	assert.Equal(t, 64, call.h)
	// Frame (64,64) is terminal pixel (16+64, 16+64) = (80,80): cell (11,6) with no remainder.
	assert.Equal(t, [6]int{11, 6, 0, 0, 0, 0}, [6]int{call.startCol, call.startRow, call.drawCols, call.drawRows, call.offsetX, call.offsetY})
	assert.Equal(t, tileSubRGB(next, image.Rect(64, 64, 128, 128)), call.rgb, "the tile carries exactly its own pixels")

	// A change across a tile corner dirties the four tiles around it and nothing else.
	rec.calls = nil
	corner := tileCloneImage(next)
	tileFillRect(corner, image.Rect(190, 126, 194, 130), color.RGBA{B: 255, A: 255})
	payload, stats, err = g.RenderDiff(corner, l, rec.full, rec.tile)
	require.NoError(t, err)
	assert.Equal(t, []int{100007, 100008, 100012, 100013}, rec.ids())
	assert.Equal(t, "<tile 100007><tile 100008><tile 100012><tile 100013>", string(payload))
	assert.Equal(t, 4, stats.SentTiles)
	assert.Equal(t, 1, rec.fulls)

	// The last column is clipped to the frame, and the changed tiles are now what is shown.
	rec.calls = nil
	edge := tileCloneImage(corner)
	tileFillRect(edge, image.Rect(319, 191, 320, 192), color.RGBA{G: 255, A: 255})
	_, _, err = g.RenderDiff(edge, l, rec.full, rec.tile)
	require.NoError(t, err)
	require.Equal(t, []int{100014}, rec.ids())
	assert.Equal(t, tileSubRGB(edge, image.Rect(256, 128, 320, 192)), rec.calls[0].rgb)

	_, stats, err = g.RenderDiff(tileCloneImage(edge), l, rec.full, rec.tile)
	require.NoError(t, err)
	assert.True(t, stats.Skipped)
}

func TestRenderDiffPlacesNativeTilesWithSubCellOffsets(t *testing.T) {
	// 10x20 cells and 64px tiles: tile edges fall inside cells.
	l := tileNativeLayout(32, 8, 10, 20, 2, 3)
	img := tileTestImage(320, 160)
	g := NewTileGrid(64, false, 0)
	rec := &tileRecorder{}
	_, _, err := g.RenderDiff(img, l, rec.full, rec.tile)
	require.NoError(t, err)

	next := tileCloneImage(img)
	tileFillRect(next, image.Rect(200, 140, 210, 150), color.RGBA{R: 255, A: 255})
	_, _, err = g.RenderDiff(next, l, rec.full, rec.tile)
	require.NoError(t, err)
	require.Len(t, rec.calls, 1)
	call := rec.calls[0]
	// Tile (3,2) starts at frame (192,128), terminal pixel (10+192, 40+128) = (202,168):
	// column 202/10 = 20 remainder 2, row 168/20 = 8 remainder 8.
	assert.Equal(t, 100013, call.id)
	assert.Equal(t, [4]int{64, 32, 21, 9}, [4]int{call.w, call.h, call.startCol, call.startRow})
	assert.Equal(t, [4]int{0, 0, 2, 8}, [4]int{call.drawCols, call.drawRows, call.offsetX, call.offsetY})
}

func TestRenderDiffPlacesScaledTilesOnCellBoundaries(t *testing.T) {
	// 400x300 shown in 50x25 cells: 8px per column and 12px per row, so a 64px tile is 8 columns
	// by 5 rows (60px).
	l := Layout{CellW: 9, CellH: 18, StartCol: 3, StartRow: 2, DrawCols: 50, DrawRows: 25, OffX: 18, OffY: 18, DrawW: 450, DrawH: 450}
	img := tileTestImage(400, 300)
	g := NewTileGrid(64, false, 0)
	rec := &tileRecorder{}
	_, stats, err := g.RenderDiff(img, l, rec.full, rec.tile)
	require.NoError(t, err)
	assert.Equal(t, 7*5, stats.TotalTiles)
	requireTilesCoverFrameOnce(t, g.Tiles(), 400, 300)
	requireTilesCoverCellsOnce(t, g.Tiles(), l)

	next := tileCloneImage(img)
	next.SetRGBA(70, 65, color.RGBA{R: 255, A: 255})
	payload, _, err := g.RenderDiff(next, l, rec.full, rec.tile)
	require.NoError(t, err)
	assert.Equal(t, "<tile 100008>", string(payload))
	require.Len(t, rec.calls, 1)
	call := rec.calls[0]
	assert.Equal(t, [2]int{64, 60}, [2]int{call.w, call.h})
	assert.Equal(t, [6]int{3 + 8, 2 + 5, 8, 5, 0, 0}, [6]int{call.startCol, call.startRow, call.drawCols, call.drawRows, call.offsetX, call.offsetY})
	assert.Equal(t, tileSubRGB(next, image.Rect(64, 60, 128, 120)), call.rgb)

	// The last column of tiles is the 2 leftover columns, 16 frame pixels wide.
	rec.calls = nil
	last := tileCloneImage(next)
	last.SetRGBA(399, 0, color.RGBA{G: 255, A: 255})
	_, _, err = g.RenderDiff(last, l, rec.full, rec.tile)
	require.NoError(t, err)
	require.Len(t, rec.calls, 1)
	call = rec.calls[0]
	assert.Equal(t, 100006, call.id)
	assert.Equal(t, [6]int{16, 60, 3 + 48, 2, 2, 5}, [6]int{call.w, call.h, call.startCol, call.startRow, call.drawCols, call.drawRows})
}

func TestRenderDiffIgnoresJPEGNoiseWithinTolerance(t *testing.T) {
	l := tileNativeLayout(40, 12, 8, 16, 1, 1)
	img := tileTestImage(320, 192)
	g := NewTileGrid(64, false, 0)
	rec := &tileRecorder{}
	_, _, err := g.RenderDiff(img, l, rec.full, rec.tile)
	require.NoError(t, err)

	brighter := tileCloneImage(img)
	tileShift(brighter, brighter.Rect, DefaultTileTolerance)
	_, stats, err := g.RenderDiff(brighter, l, rec.full, rec.tile)
	require.NoError(t, err)
	assert.True(t, stats.Skipped, "a shift of the tolerance in every channel is noise")

	darker := tileCloneImage(img)
	tileShift(darker, darker.Rect, -DefaultTileTolerance)
	_, stats, err = g.RenderDiff(darker, l, rec.full, rec.tile)
	require.NoError(t, err)
	assert.True(t, stats.Skipped)
	assert.Empty(t, rec.calls)

	// One channel of one pixel one step past the tolerance dirties its tile, and only that tile.
	over := tileCloneImage(img)
	c := over.RGBAAt(301, 5)
	c.G += DefaultTileTolerance + 1
	over.SetRGBA(301, 5, c)
	_, stats, err = g.RenderDiff(over, l, rec.full, rec.tile)
	require.NoError(t, err)
	assert.Equal(t, 1, stats.SentTiles)
	assert.Equal(t, []int{100004}, rec.ids())

	under := tileCloneImage(over)
	c = under.RGBAAt(2, 190)
	c.B -= DefaultTileTolerance + 1
	under.SetRGBA(2, 190, c)
	_, stats, err = g.RenderDiff(under, l, rec.full, rec.tile)
	require.NoError(t, err)
	assert.Equal(t, 1, stats.SentTiles)
	assert.Equal(t, []int{100004, 100010}, rec.ids())
}

func TestTileRowExceeds(t *testing.T) {
	// 30 bytes: three 8-byte words and a 6-byte tail.
	base := bytes.Repeat([]byte{100}, 30)
	with := func(at int, v byte) []byte {
		row := bytes.Clone(base)
		row[at] = v
		return row
	}
	assert.False(t, tileRowExceeds(base, bytes.Clone(base), 4))
	for _, at := range []int{0, 7, 8, 23, 24, 29} {
		assert.False(t, tileRowExceeds(with(at, 104), base, 4), "byte %d, +4", at)
		assert.False(t, tileRowExceeds(with(at, 96), base, 4), "byte %d, -4", at)
		assert.True(t, tileRowExceeds(with(at, 105), base, 4), "byte %d, +5", at)
		assert.True(t, tileRowExceeds(with(at, 95), base, 4), "byte %d, -5", at)
	}
}

func TestRenderDiffNoiseDoesNotAccumulateUnseen(t *testing.T) {
	// Each frame is within tolerance of the one before, but the second is not within tolerance
	// of what is on screen.
	l := tileNativeLayout(40, 12, 8, 16, 1, 1)
	img := tileTestImage(320, 192)
	g := NewTileGrid(64, false, 0)
	rec := &tileRecorder{}
	_, _, err := g.RenderDiff(img, l, rec.full, rec.tile)
	require.NoError(t, err)

	area := image.Rect(0, 0, 32, 32)
	step1 := tileCloneImage(img)
	tileShift(step1, area, 3)
	_, stats, err := g.RenderDiff(step1, l, rec.full, rec.tile)
	require.NoError(t, err)
	assert.True(t, stats.Skipped)

	step2 := tileCloneImage(step1)
	tileShift(step2, area, 3)
	_, stats, err = g.RenderDiff(step2, l, rec.full, rec.tile)
	require.NoError(t, err)
	assert.Equal(t, 1, stats.SentTiles)
	assert.Equal(t, []int{100000}, rec.ids())
}

func TestRenderDiffToleranceIsConfigurable(t *testing.T) {
	l := tileNativeLayout(40, 12, 8, 16, 1, 1)
	img := tileTestImage(320, 192)
	off1 := tileCloneImage(img)
	tileShift(off1, image.Rect(0, 0, 8, 8), 1)
	off20 := tileCloneImage(img)
	tileShift(off20, image.Rect(0, 0, 8, 8), 20)

	exact := NewTileGrid(64, false, 0)
	exact.SetTolerance(0)
	rec := &tileRecorder{}
	_, _, err := exact.RenderDiff(img, l, rec.full, rec.tile)
	require.NoError(t, err)
	_, stats, err := exact.RenderDiff(off1, l, rec.full, rec.tile)
	require.NoError(t, err)
	assert.Equal(t, 1, stats.SentTiles, "with no tolerance a single step counts")

	loose := NewTileGrid(64, false, 0)
	loose.SetTolerance(20)
	_, _, err = loose.RenderDiff(img, l, rec.full, rec.tile)
	require.NoError(t, err)
	_, stats, err = loose.RenderDiff(off20, l, rec.full, rec.tile)
	require.NoError(t, err)
	assert.True(t, stats.Skipped)
}

func TestRenderDiffOnDecodedJPEGFramesSendsOnlyTheChangedTile(t *testing.T) {
	decode := func(src image.Image) image.Image {
		var buf bytes.Buffer
		require.NoError(t, jpeg.Encode(&buf, src, &jpeg.Options{Quality: 80}))
		img, err := jpeg.Decode(&buf)
		require.NoError(t, err)
		require.IsType(t, &image.YCbCr{}, img)
		return img
	}
	l := tileNativeLayout(40, 12, 8, 16, 1, 1)
	base := tileTestImage(320, 192)
	g := NewTileGrid(64, false, 0)
	rec := &tileRecorder{}
	_, _, err := g.RenderDiff(decode(base), l, rec.full, rec.tile)
	require.NoError(t, err)

	_, stats, err := g.RenderDiff(decode(base), l, rec.full, rec.tile)
	require.NoError(t, err)
	assert.True(t, stats.Skipped)

	changed := tileCloneImage(base)
	tileFillRect(changed, image.Rect(150, 90, 170, 110), color.RGBA{R: 250, G: 250, B: 250, A: 255})
	_, stats, err = g.RenderDiff(decode(changed), l, rec.full, rec.tile)
	require.NoError(t, err)
	assert.Equal(t, 1, stats.SentTiles)
	assert.Equal(t, []int{100007}, rec.ids(), "compression noise stays inside the tile that changed")
}

func TestRenderDiffFallsBackToFullFrameAbove70Percent(t *testing.T) {
	// 640x128 with 64px tiles is 20 equal tiles, so 14 dirty tiles are exactly 70%.
	l := tileNativeLayout(80, 8, 8, 16, 1, 2)
	img := tileTestImage(640, 128)
	dirtyTiles := func(src *image.RGBA, n int) *image.RGBA {
		out := tileCloneImage(src)
		for i := 0; i < n; i++ {
			x, y := (i%10)*64, (i/10)*64
			tileShift(out, image.Rect(x, y, x+4, y+4), 60)
		}
		return out
	}
	g := NewTileGrid(64, false, 0)
	rec := &tileRecorder{}
	_, _, err := g.RenderDiff(img, l, rec.full, rec.tile)
	require.NoError(t, err)

	at70 := dirtyTiles(img, 14)
	_, stats, err := g.RenderDiff(at70, l, rec.full, rec.tile)
	require.NoError(t, err)
	assert.False(t, stats.FullFrame, "exactly 70% still goes out as tiles")
	assert.Equal(t, 14, stats.SentTiles)
	assert.Len(t, rec.calls, 14)
	assert.Equal(t, 1, rec.fulls)

	// 15 of 20 tiles is 75%: one full frame, after deleting the 14 tiles drawn over the old one.
	rec.calls = nil
	payload, stats, err := g.RenderDiff(dirtyTiles(at70, 15), l, rec.full, rec.tile)
	require.NoError(t, err)
	assert.Equal(t, TileFrameStats{FullFrame: true, TotalTiles: 20, DirtyTiles: 15, RawBytes: 640 * 128 * 3}, stats)
	assert.Empty(t, rec.calls)
	assert.Equal(t, 2, rec.fulls)
	var stale []int
	for i := 0; i < 14; i++ {
		stale = append(stale, FirstTileImageID+i)
	}
	assert.Equal(t, tileDelete(stale...)+"<full 640x128>", string(payload))

	// No tile is left over the full frame, so the next fallback has nothing to delete.
	payload, stats, err = g.RenderDiff(dirtyTiles(dirtyTiles(at70, 15), 20), l, rec.full, rec.tile)
	require.NoError(t, err)
	assert.True(t, stats.FullFrame)
	assert.Equal(t, "<full 640x128>", string(payload))
}

func TestRenderDiffWithoutTileFunctionSendsFullFrames(t *testing.T) {
	l := tileNativeLayout(40, 12, 8, 16, 1, 1)
	img := tileTestImage(320, 192)
	g := NewTileGrid(64, false, 0)
	rec := &tileRecorder{}
	_, _, err := g.RenderDiff(img, l, rec.full, nil)
	require.NoError(t, err)

	_, stats, err := g.RenderDiff(tileCloneImage(img), l, rec.full, nil)
	require.NoError(t, err)
	assert.True(t, stats.Skipped)

	next := tileCloneImage(img)
	next.SetRGBA(5, 5, color.RGBA{R: 255, A: 255})
	_, stats, err = g.RenderDiff(next, l, rec.full, nil)
	require.NoError(t, err)
	assert.True(t, stats.FullFrame)
	assert.Equal(t, 1, stats.DirtyTiles)
	assert.Equal(t, 2, rec.fulls)
}

func TestRenderDiffResetsOnResizeAndLayoutChange(t *testing.T) {
	l := tileNativeLayout(40, 12, 8, 16, 3, 2)
	img := tileTestImage(320, 192)
	g := NewTileGrid(64, false, 0)
	rec := &tileRecorder{}
	_, _, err := g.RenderDiff(img, l, rec.full, rec.tile)
	require.NoError(t, err)
	next := tileCloneImage(img)
	tileFillRect(next, image.Rect(0, 0, 4, 4), color.RGBA{R: 255, A: 255})
	tileFillRect(next, image.Rect(300, 180, 304, 184), color.RGBA{R: 255, A: 255})
	_, stats, err := g.RenderDiff(next, l, rec.full, rec.tile)
	require.NoError(t, err)
	require.Equal(t, 2, stats.SentTiles)

	// A frame of another size: old tiles are deleted and the grid is rebuilt for the new frame.
	bigLayout := tileNativeLayout(48, 16, 8, 16, 1, 2)
	big := tileTestImage(384, 256)
	payload, stats, err := g.RenderDiff(big, bigLayout, rec.full, rec.tile)
	require.NoError(t, err)
	assert.Equal(t, tileDelete(100000, 100014)+"<full 384x256>", string(payload))
	assert.Equal(t, TileFrameStats{FullFrame: true, TotalTiles: 6 * 4, DirtyTiles: 6 * 4, RawBytes: 384 * 256 * 3}, stats)
	requireTilesCoverFrameOnce(t, g.Tiles(), 384, 256)

	bigNext := tileCloneImage(big)
	tileFillRect(bigNext, image.Rect(380, 250, 384, 256), color.RGBA{R: 255, A: 255})
	_, stats, err = g.RenderDiff(bigNext, bigLayout, rec.full, rec.tile)
	require.NoError(t, err)
	require.Equal(t, 1, stats.SentTiles)
	assert.Equal(t, 100023, rec.calls[len(rec.calls)-1].id)

	// The same frame under a layout that moved: a full frame again, never a skip.
	moved := tileNativeLayout(48, 16, 8, 16, 5, 2)
	payload, stats, err = g.RenderDiff(tileCloneImage(bigNext), moved, rec.full, rec.tile)
	require.NoError(t, err)
	assert.True(t, stats.FullFrame)
	assert.Equal(t, tileDelete(100023)+"<full 384x256>", string(payload))
	assert.Equal(t, 5, g.Tiles()[0].StartCol)

	_, stats, err = g.RenderDiff(tileCloneImage(bigNext), moved, rec.full, rec.tile)
	require.NoError(t, err)
	assert.True(t, stats.Skipped)
}

func TestResetDeletesTilesAndForgetsTheFrame(t *testing.T) {
	l := tileNativeLayout(40, 12, 8, 16, 1, 1)
	img := tileTestImage(320, 192)
	g := NewTileGrid(64, false, 0)
	rec := &tileRecorder{}
	assert.Empty(t, g.Reset(), "nothing to delete before the first frame")

	_, _, err := g.RenderDiff(img, l, rec.full, rec.tile)
	require.NoError(t, err)
	assert.Empty(t, g.Reset(), "a full frame alone leaves no tile images")

	_, _, err = g.RenderDiff(img, l, rec.full, rec.tile)
	require.NoError(t, err)
	next := tileCloneImage(img)
	tileFillRect(next, image.Rect(130, 10, 140, 20), color.RGBA{R: 255, A: 255})
	tileFillRect(next, image.Rect(10, 130, 20, 140), color.RGBA{R: 255, A: 255})
	_, _, err = g.RenderDiff(next, l, rec.full, rec.tile)
	require.NoError(t, err)
	require.Equal(t, []int{100002, 100010}, rec.ids())

	assert.Equal(t, "\x1b_Ga=d,d=I,i=100002,q=2\x1b\\\x1b_Ga=d,d=I,i=100010,q=2\x1b\\", g.Reset())
	assert.Empty(t, g.Tiles())
	assert.Empty(t, g.Reset(), "tiles are deleted once")

	fulls := rec.fulls
	payload, stats, err := g.RenderDiff(tileCloneImage(next), l, rec.full, rec.tile)
	require.NoError(t, err)
	assert.True(t, stats.FullFrame, "the frame after a reset is sent whole even if it did not change")
	assert.Equal(t, "<full 320x192>", string(payload))
	assert.Equal(t, fulls+1, rec.fulls)
}

func TestSequenceWrapperWrapsEveryDelete(t *testing.T) {
	l := tileNativeLayout(40, 12, 8, 16, 1, 1)
	img := tileTestImage(320, 192)
	g := NewTileGrid(64, false, 0)
	g.SetSequenceWrapper(func(seq []byte) []byte { return append(append([]byte("["), seq...), ']') })
	rec := &tileRecorder{}
	_, _, err := g.RenderDiff(img, l, rec.full, rec.tile)
	require.NoError(t, err)
	next := tileCloneImage(img)
	tileFillRect(next, image.Rect(0, 0, 4, 4), color.RGBA{R: 255, A: 255})
	tileFillRect(next, image.Rect(64, 0, 68, 4), color.RGBA{R: 255, A: 255})
	_, _, err = g.RenderDiff(next, l, rec.full, rec.tile)
	require.NoError(t, err)

	assert.Equal(t, "["+tileDelete(100000)+"]["+tileDelete(100001)+"]", g.Reset())
}

func TestRenderDiffErrorsLeaveTheGridConsistent(t *testing.T) {
	l := tileNativeLayout(40, 12, 8, 16, 1, 1)
	img := tileTestImage(320, 192)
	g := NewTileGrid(64, false, 0)
	rec := &tileRecorder{}

	_, _, err := g.RenderDiff(nil, l, rec.full, rec.tile)
	require.Error(t, err)
	_, _, err = g.RenderDiff(img, l, nil, rec.tile)
	require.Error(t, err)
	_, _, err = g.RenderDiff(image.NewRGBA(image.Rect(0, 0, 0, 0)), l, rec.full, rec.tile)
	require.Error(t, err)

	boom := errors.New("boom")
	rec.fullErr = boom
	_, _, err = g.RenderDiff(img, l, rec.full, rec.tile)
	require.ErrorIs(t, err, boom)
	rec.fullErr = nil
	_, stats, err := g.RenderDiff(img, l, rec.full, rec.tile)
	require.NoError(t, err)
	assert.True(t, stats.FullFrame, "a failed first frame is not remembered as shown")

	// A tile that fails to encode is not recorded as shown, so it goes out with the next frame.
	next := tileCloneImage(img)
	tileFillRect(next, image.Rect(0, 0, 4, 4), color.RGBA{R: 255, A: 255})
	rec.tileErr = boom
	payload, _, err := g.RenderDiff(next, l, rec.full, rec.tile)
	require.ErrorIs(t, err, boom)
	assert.Empty(t, payload)
	rec.tileErr = nil
	_, stats, err = g.RenderDiff(next, l, rec.full, rec.tile)
	require.NoError(t, err)
	assert.Equal(t, 1, stats.SentTiles)

	// A failed full frame keeps the tile on record so the retry still deletes it.
	all := tileCloneImage(next)
	tileShift(all, all.Rect, 50)
	rec.fullErr = boom
	_, _, err = g.RenderDiff(all, l, rec.full, rec.tile)
	require.ErrorIs(t, err, boom)
	rec.fullErr = nil
	payload, stats, err = g.RenderDiff(all, l, rec.full, rec.tile)
	require.NoError(t, err)
	assert.True(t, stats.FullFrame)
	assert.Equal(t, tileDelete(100000)+"<full 320x192>", string(payload))
}

func TestRenderDiffPacesRexToItsByteRate(t *testing.T) {
	l := tileNativeLayout(40, 12, 8, 16, 1, 1)
	img := tileTestImage(320, 192)
	g := NewTileGrid(64, true, 0)
	clock := time.Unix(1_700_000_000, 0)
	g.now = func() time.Time { return clock }
	rec := &tileRecorder{}

	_, stats, err := g.RenderDiff(img, l, rec.full, rec.tile)
	require.NoError(t, err)
	require.True(t, stats.FullFrame)
	// 320*192*3 = 184320 bytes at 500MB/s take 368.64 microseconds.
	const fullPace = 368640 * time.Nanosecond

	next := tileCloneImage(img)
	tileFillRect(next, image.Rect(0, 0, 4, 4), color.RGBA{R: 255, A: 255})
	clock = clock.Add(100 * time.Microsecond)
	payload, stats, err := g.RenderDiff(next, l, rec.full, rec.tile)
	require.NoError(t, err)
	assert.Empty(t, payload)
	assert.Equal(t, TileFrameStats{Throttled: true, RetryAfter: fullPace - 100*time.Microsecond, TotalTiles: 15, DirtyTiles: 1}, stats)
	assert.Empty(t, rec.calls)

	_, stats, err = g.RenderDiff(tileCloneImage(img), l, rec.full, rec.tile)
	require.NoError(t, err)
	assert.True(t, stats.Skipped, "an unchanged frame needs no retry")
	assert.False(t, stats.Throttled)

	// Once the budget has passed, the deferred change goes out.
	clock = clock.Add(stats.RetryAfter + fullPace)
	payload, stats, err = g.RenderDiff(next, l, rec.full, rec.tile)
	require.NoError(t, err)
	assert.Equal(t, "<tile 100000>", string(payload))
	assert.Equal(t, 1, stats.SentTiles)

	// A layout change is sent at once even inside the budget.
	moved := tileNativeLayout(40, 12, 8, 16, 2, 1)
	_, stats, err = g.RenderDiff(next, moved, rec.full, rec.tile)
	require.NoError(t, err)
	assert.True(t, stats.FullFrame)
	assert.False(t, stats.Throttled)
}

func TestRenderDiffPaceIsCappedAndOptional(t *testing.T) {
	l := tileNativeLayout(40, 12, 8, 16, 1, 1)
	img := tileTestImage(320, 192)
	next := tileCloneImage(img)
	tileFillRect(next, image.Rect(0, 0, 4, 4), color.RGBA{R: 255, A: 255})
	rec := &tileRecorder{}

	// At 1KB/s the frame would take three minutes. The wait is capped at 200ms.
	slow := NewTileGrid(64, false, 1000)
	clock := time.Unix(1_700_000_000, 0)
	slow.now = func() time.Time { return clock }
	_, _, err := slow.RenderDiff(img, l, rec.full, rec.tile)
	require.NoError(t, err)
	clock = clock.Add(199 * time.Millisecond)
	_, stats, err := slow.RenderDiff(next, l, rec.full, rec.tile)
	require.NoError(t, err)
	assert.True(t, stats.Throttled)
	assert.Equal(t, time.Millisecond, stats.RetryAfter)
	clock = clock.Add(time.Millisecond)
	_, stats, err = slow.RenderDiff(next, l, rec.full, rec.tile)
	require.NoError(t, err)
	assert.Equal(t, 1, stats.SentTiles)

	for name, g := range map[string]*TileGrid{
		"other terminals are not paced": NewTileGrid(64, false, 0),
		"a negative rate lifts the cap": NewTileGrid(64, true, -1),
	} {
		frozen := time.Unix(1_700_000_000, 0)
		g.now = func() time.Time { return frozen }
		_, _, err := g.RenderDiff(img, l, rec.full, rec.tile)
		require.NoError(t, err)
		_, stats, err := g.RenderDiff(next, l, rec.full, rec.tile)
		require.NoError(t, err)
		assert.Equal(t, 1, stats.SentTiles, name)
	}
}

func TestTileGridSizesTilesPerFrame(t *testing.T) {
	rec := &tileRecorder{}
	big := image.NewRGBA(image.Rect(0, 0, 5120, 2880))
	bigLayout := tileNativeLayout(5120, 2880, 1, 1, 1, 1)

	rex := NewTileGrid(0, true, 0)
	_, stats, err := rex.RenderDiff(big, bigLayout, rec.full, rec.tile)
	require.NoError(t, err)
	assert.Equal(t, 416, rex.Tiles()[0].W, "Rex gets larger tiles for a 5K frame")
	assert.Equal(t, 13*7, stats.TotalTiles)

	small := image.NewRGBA(image.Rect(0, 0, 640, 480))
	_, _, err = rex.RenderDiff(small, tileNativeLayout(640, 480, 1, 1, 1, 1), rec.full, rec.tile)
	require.NoError(t, err)
	assert.Equal(t, 256, rex.Tiles()[0].W, "and the default again once the frame shrinks")

	other := NewTileGrid(0, false, 0)
	_, stats, err = other.RenderDiff(big, bigLayout, rec.full, rec.tile)
	require.NoError(t, err)
	assert.Equal(t, 20*12, stats.TotalTiles)

	custom := NewTileGrid(0, true, 0)
	custom.SetTilePxFunc(func(w, h int) int {
		return TilePxFor(true, w, h, tileEnv(map[string]string{"KERNEL_BROWSER_TILE_PX": "512"}))
	})
	_, stats, err = custom.RenderDiff(big, bigLayout, rec.full, rec.tile)
	require.NoError(t, err)
	assert.Equal(t, 10*6, stats.TotalTiles)

	fixed := NewTileGrid(128, true, 0)
	_, stats, err = fixed.RenderDiff(big, bigLayout, rec.full, rec.tile)
	require.NoError(t, err)
	assert.Equal(t, 40*23, stats.TotalTiles, "a fixed edge is not scaled")
}

func TestTileGridIsSafeForConcurrentUse(t *testing.T) {
	l := tileNativeLayout(40, 12, 8, 16, 1, 1)
	base := tileTestImage(320, 192)
	frames := make([]*image.RGBA, 8)
	for i := range frames {
		frames[i] = tileCloneImage(base)
		tileFillRect(frames[i], image.Rect(i*40, 0, i*40+8, 8), color.RGBA{R: 255, A: 255})
	}
	g := NewTileGrid(64, true, 0)
	full := func(rgb []byte, w, h int) ([]byte, error) { return []byte("F"), nil }
	tile := func(id int, rgb []byte, w, h, startCol, startRow, drawCols, drawRows, offsetX, offsetY int) ([]byte, error) {
		return []byte("T"), nil
	}

	var wg sync.WaitGroup
	for w := 0; w < 4; w++ {
		wg.Add(1)
		go func(w int) {
			defer wg.Done()
			for i := 0; i < 50; i++ {
				_, _, err := g.RenderDiff(frames[(w+i)%len(frames)], l, full, tile)
				assert.NoError(t, err)
				switch i % 10 {
				case 3:
					g.Reset()
				case 5:
					g.SetTolerance(i % 6)
				case 7:
					g.Tiles()
				}
			}
		}(w)
	}
	wg.Wait()
}
