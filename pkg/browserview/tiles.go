package browserview

import (
	"bytes"
	"encoding/binary"
	"errors"
	"fmt"
	"image"
	"math"
	"strconv"
	"strings"
	"sync"
	"time"
)

const (
	// FirstTileImageID is the Kitty image ID of tile 0. Tile IDs are FirstTileImageID+index, far
	// from the full-frame image ID, and sort above it so tiles draw over the full frame at equal z.
	FirstTileImageID = 100000
	// DefaultTilePx is the tile edge in frame pixels. It is a multiple of 16 so tile edges fall on
	// JPEG MCU boundaries and a change in one tile does not leak compression noise into the next.
	DefaultTilePx = 256
	// DefaultTileTolerance is the per-channel difference treated as JPEG recompression noise.
	DefaultTileTolerance = 4
	// RexImageBytesPerSec is how much raw image data Rex is asked to ingest per second.
	RexImageBytesPerSec = 500_000_000

	minTilePx = 64
	maxTilePx = 2048

	// Rex frames larger than this baseline get proportionally larger tiles, keeping the tile
	// count roughly constant as the window grows.
	tileBaselineW = 3024
	tileBaselineH = 1964

	tileFullFramePercent = 70
	tileMaxPace          = 200 * time.Millisecond
)

// TileMode selects whether frames are sent as dirty tiles or always as a full image.
type TileMode string

const (
	TileModeAuto TileMode = "auto"
	TileModeOn   TileMode = "on"
	TileModeOff  TileMode = "off"
)

// ParseTileMode reads KERNEL_BROWSER_TILES (auto, on or off). Anything else means auto.
func ParseTileMode(getenv func(string) string) TileMode {
	if getenv == nil {
		return TileModeAuto
	}
	switch strings.ToLower(strings.TrimSpace(getenv("KERNEL_BROWSER_TILES"))) {
	case "on", "1", "true", "yes":
		return TileModeOn
	case "off", "0", "false", "no":
		return TileModeOff
	}
	return TileModeAuto
}

// TilesEnabled resolves mode for the active renderer. Tiles need Kitty graphics, so they are
// never used with half-blocks. Auto enables them in Rex, Kitty and Ghostty outside tmux.
func TilesEnabled(mode TileMode, renderer RendererMode, getenv func(string) string) bool {
	if renderer != RendererKitty || mode == TileModeOff {
		return false
	}
	if mode == TileModeOn {
		return true
	}
	if getenv == nil {
		return false
	}
	term := strings.ToLower(strings.TrimSpace(getenv("TERM")))
	if getenv("TMUX") != "" || strings.HasPrefix(term, "tmux") || strings.HasPrefix(term, "screen") {
		return false
	}
	if IsRexSession(getenv) || getenv("KITTY_WINDOW_ID") != "" || getenv("GHOSTTY_RESOURCES_DIR") != "" {
		return true
	}
	switch strings.ToLower(strings.TrimSpace(getenv("TERM_PROGRAM"))) {
	case "kitty", "ghostty":
		return true
	}
	return strings.Contains(term, "rex") || strings.Contains(term, "kitty") || strings.Contains(term, "ghostty")
}

// TilePxFor returns the tile edge in frame pixels for a frameW x frameH frame.
//
// KERNEL_BROWSER_TILE_PX overrides it, clamped to 64..2048 and rounded up to a multiple of 16.
// Otherwise the edge is 256, except that Rex frames with more pixels than 3024x1964 scale it by
// sqrt(area / (3024*1964)), rounded up to a multiple of 16.
func TilePxFor(isRex bool, frameW, frameH int, getenv func(string) string) int {
	if getenv != nil {
		if px, err := strconv.Atoi(strings.TrimSpace(getenv("KERNEL_BROWSER_TILE_PX"))); err == nil {
			return tileRoundUp16(min(max(px, minTilePx), maxTilePx))
		}
	}
	if !isRex || frameW <= 0 || frameH <= 0 {
		return DefaultTilePx
	}
	growth := math.Sqrt(float64(frameW) * float64(frameH) / (tileBaselineW * tileBaselineH))
	if growth <= 1 {
		return DefaultTilePx
	}
	px := int(math.Ceil(DefaultTilePx * growth))
	return tileRoundUp16(min(max(px, minTilePx), maxTilePx))
}

func tileRoundUp16(px int) int {
	return (px + 15) / 16 * 16
}

// TileTransmitFn encodes one tile as a Kitty transmit-and-place command.
//
// rgb is w x h tightly packed RGB24 and is only valid until the function returns. The cursor
// goes to the 1-indexed cell (startCol, startRow) and the tile's top-left corner sits
// (offsetX, offsetY) pixels inside that cell (Kitty X=/Y=). drawCols and drawRows are the cell
// rectangle to scale the tile into (Kitty c=/r=). Both are 0 when the tile is shown at its native
// pixel size, in which case c=/r= must be omitted or sent as 0.
type TileTransmitFn func(imageID int, rgb []byte, w, h, startCol, startRow, drawCols, drawRows, offsetX, offsetY int) ([]byte, error)

// Tile is one piece of the grid: a rectangle of the frame and where it goes in the terminal.
type Tile struct {
	ID int

	// Source rectangle in frame pixels.
	X, Y, W, H int

	// Terminal placement, with the same meaning as the TileTransmitFn arguments.
	StartCol, StartRow int
	DrawCols, DrawRows int
	OffsetX, OffsetY   int
}

// TileFrameStats describes what one RenderDiff call did.
type TileFrameStats struct {
	// FullFrame is set when the whole frame went out through the full-frame function.
	FullFrame bool
	// Skipped is set when nothing visible changed. The payload is empty.
	Skipped bool
	// Throttled is set when the frame changed but the terminal is still ingesting the last one.
	// The payload is empty and nothing was recorded as shown: render the same or a newer frame
	// again after RetryAfter.
	Throttled  bool
	RetryAfter time.Duration

	TotalTiles int
	DirtyTiles int
	SentTiles  int
	// RawBytes is the RGB24 data handed to the transmit functions.
	RawBytes int
}

// TileGrid turns a stream of frames into the smallest Kitty update for each one: nothing when
// the frame is unchanged, only the tiles that differ when the change is local, and one full
// image when most of the frame changed.
//
// # Tile placement
//
// The full frame is placed with its top-left corner on cell (layout.StartCol, layout.StartRow)
// and the terminal scales it into layout.DrawCols x layout.DrawRows cells. A tile drawn over it
// has to cover exactly the pixels that part of the full frame covers. Terminals agree on two ways
// to place an image: at native size with a pixel offset inside the start cell (X=/Y=, no c=/r=),
// or scaled into a whole-cell rectangle (c=/r=, no offset). An offset together with c=/r= is not
// portable. Kitty keeps the far edge on a cell boundary while Ghostty and Rex move the whole
// rectangle by the offset. The grid therefore uses one of two layouts and never mixes the forms.
//
// Native layout, when the frame is shown 1:1. That is the case when the cell size is a whole
// number of pixels, frameW == DrawW == DrawCols*CellW, frameH == DrawH == DrawRows*CellH, and
// (OffX, OffY) is the pixel origin of the start cell. Tiles are a plain tilePx grid over the
// frame. The tile at frame pixel (tx, ty) lands on terminal pixel (px, py) = (OffX+tx, OffY+ty):
//
//	startCol = px / CellW + 1      offsetX = px % CellW
//	startRow = py / CellH + 1      offsetY = py % CellH
//	drawCols = drawRows = 0        (native size)
//
// Cell-aligned layout, when the terminal scales the frame. Tile edges are cell boundaries of the
// draw area instead of multiples of tilePx. A tile spans kc = round(tilePx * DrawCols / frameW)
// columns and kr = round(tilePx * DrawRows / frameH) rows, so its source stays close to tilePx
// square. Column boundary c of the draw area maps to the frame pixel
//
//	bx(c) = round(c * frameW / DrawCols)      with bx(0) = 0 and bx(DrawCols) = frameW
//
// and rows map the same way through by(r). The tile over columns [c0, c1) and rows [r0, r1) has
//
//	source   = [bx(c0), bx(c1)) x [by(r0), by(r1))
//	startCol = StartCol + c0       drawCols = c1 - c0       offsetX = 0
//	startRow = StartRow + r0       drawRows = r1 - r0       offsetY = 0
//
// Neighbouring tiles share boundaries in both spaces, so the frame and the draw area are each
// covered exactly once. A source edge is at most half a frame pixel away from its exact
// proportional position. Boundaries that would leave a tile without source pixels are dropped.
//
// # Use
//
// A grid tracks what the terminal currently shows. Call Reset whenever the screen is cleared or
// the images are deleted by other means, otherwise an unchanged frame is skipped and the screen
// stays empty. Methods are safe for concurrent use. The transmit functions run with the grid
// locked and must not call back into it.
type TileGrid struct {
	mu sync.Mutex

	tilePx         int
	tilePxFn       func(frameW, frameH int) int
	isRex          bool
	maxBytesPerSec float64
	tolerance      int
	wrap           func([]byte) []byte
	now            func() time.Time

	// shown holds the RGB24 pixels on screen. A tile skipped as noise keeps its old pixels here,
	// so slow drift adds up against what is displayed rather than against the previous frame.
	shown  []byte
	frameW int
	frameH int
	layout Layout
	tiles  []Tile
	// active marks the tiles whose image exists in the terminal.
	active []bool

	scratch   []byte
	notBefore time.Time
}

// NewTileGrid returns an empty grid.
//
// tilePx fixes the tile edge. Zero or less sizes tiles per frame with TilePxFor. maxBytesPerSec
// caps how fast image data is sent: zero means RexImageBytesPerSec when identityRex and no cap
// otherwise, a negative value means no cap.
func NewTileGrid(tilePx int, identityRex bool, maxBytesPerSec float64) *TileGrid {
	if maxBytesPerSec == 0 && identityRex {
		maxBytesPerSec = RexImageBytesPerSec
	}
	return &TileGrid{
		tilePx:         tilePx,
		isRex:          identityRex,
		maxBytesPerSec: maxBytesPerSec,
		tolerance:      DefaultTileTolerance,
		now:            time.Now,
	}
}

// SetTolerance sets the largest per-channel difference that is ignored when comparing a tile
// with what is on screen. Zero makes any change count.
func (g *TileGrid) SetTolerance(perChannel int) {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.tolerance = min(max(perChannel, 0), 255)
}

// SetTilePxFunc sets how the tile edge is chosen for a frame size when NewTileGrid was given no
// fixed edge, for example to honor KERNEL_BROWSER_TILE_PX through TilePxFor.
func (g *TileGrid) SetTilePxFunc(fn func(frameW, frameH int) int) {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.tilePxFn = fn
}

// SetSequenceWrapper sets a function applied to every delete command the grid emits, such as a
// tmux passthrough wrapper. Output of the transmit functions is not wrapped.
func (g *TileGrid) SetSequenceWrapper(wrap func([]byte) []byte) {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.wrap = wrap
}

// Tiles returns a copy of the current tile geometry. It is empty before the first frame and
// after Reset.
func (g *TileGrid) Tiles() []Tile {
	g.mu.Lock()
	defer g.mu.Unlock()
	return append([]Tile(nil), g.tiles...)
}

// RenderDiff returns the bytes that bring the terminal from what it shows to img.
//
// The first frame, a frame of a different size and a frame under a different layout are sent
// whole through fullFrameFn after deleting any tiles on screen. So is a frame whose dirty tiles
// cover more than 70% of it, which is cheaper as one image than as dozens. Otherwise each dirty
// tile goes through tileFn, and a frame with no dirty tile returns an empty payload.
//
// The payload is not wrapped in synchronized output. Neither function may keep rgb. When either
// returns an error the grid is left as it was, so the next frame is diffed against the same
// shown pixels.
func (g *TileGrid) RenderDiff(img image.Image, layout Layout, fullFrameFn func(rgb []byte, w, h int) ([]byte, error), tileFn TileTransmitFn) (payload []byte, stats TileFrameStats, err error) {
	if img == nil || fullFrameFn == nil {
		return nil, stats, errors.New("tile grid needs an image and a full-frame function")
	}
	rgb, w, h := ImageToRGB24(img)
	if w <= 0 || h <= 0 {
		return nil, stats, fmt.Errorf("empty image dimensions %dx%d", w, h)
	}

	g.mu.Lock()
	defer g.mu.Unlock()

	reset := g.shown == nil || w != g.frameW || h != g.frameH || layout != g.layout
	tiles := g.tiles
	if reset {
		tiles = layoutTiles(w, h, g.tilePxLocked(w, h), layout)
	}
	stats.TotalTiles = len(tiles)

	var dirty []int
	full := reset
	if reset {
		stats.DirtyTiles = len(tiles)
	} else {
		var dirtyArea int64
		for i, t := range tiles {
			if tileDirty(rgb, g.shown, w, t, g.tolerance) {
				dirty = append(dirty, i)
				dirtyArea += int64(t.W) * int64(t.H)
			}
		}
		stats.DirtyTiles = len(dirty)
		if len(dirty) == 0 {
			stats.Skipped = true
			return nil, stats, nil
		}
		full = tileFn == nil || dirtyArea*100 > int64(w)*int64(h)*tileFullFramePercent
	}

	// A reset frame is never deferred: the caller has usually just cleared the screen.
	now := g.now()
	if !reset && g.maxBytesPerSec > 0 && now.Before(g.notBefore) {
		stats.Throttled = true
		stats.RetryAfter = g.notBefore.Sub(now)
		return nil, stats, nil
	}

	if full {
		body, err := fullFrameFn(rgb, w, h)
		if err != nil {
			return nil, stats, err
		}
		payload = append(g.deleteActiveLocked(), body...)
		g.shown = rgb
		g.frameW, g.frameH, g.layout = w, h, layout
		g.tiles = tiles
		g.active = make([]bool, len(tiles))
		stats.FullFrame = true
		stats.RawBytes = len(rgb)
		g.chargeLocked(now, stats.RawBytes)
		return payload, stats, nil
	}

	for _, i := range dirty {
		t := tiles[i]
		sub := g.tilePixelsLocked(rgb, w, t)
		body, err := tileFn(t.ID, sub, t.W, t.H, t.StartCol, t.StartRow, t.DrawCols, t.DrawRows, t.OffsetX, t.OffsetY)
		if err != nil {
			return nil, stats, err
		}
		payload = append(payload, body...)
		stats.RawBytes += len(sub)
	}
	for _, i := range dirty {
		t := tiles[i]
		rowBytes := t.W * 3
		for y := t.Y; y < t.Y+t.H; y++ {
			off := (y*w + t.X) * 3
			copy(g.shown[off:off+rowBytes], rgb[off:off+rowBytes])
		}
		g.active[i] = true
	}
	stats.SentTiles = len(dirty)
	g.chargeLocked(now, stats.RawBytes)
	return payload, stats, nil
}

// Reset forgets the shown frame and returns the Kitty commands that delete every tile image in
// the terminal. The next RenderDiff sends a full frame.
func (g *TileGrid) Reset() string {
	g.mu.Lock()
	defer g.mu.Unlock()
	seq := g.deleteActiveLocked()
	g.shown, g.tiles, g.active = nil, nil, nil
	g.frameW, g.frameH = 0, 0
	g.layout = Layout{}
	return string(seq)
}

func (g *TileGrid) deleteActiveLocked() []byte {
	var out []byte
	for i, on := range g.active {
		if !on {
			continue
		}
		seq := fmt.Appendf(nil, "\x1b_Ga=d,d=I,i=%d,q=2\x1b\\", g.tiles[i].ID)
		if g.wrap != nil {
			seq = g.wrap(seq)
		}
		out = append(out, seq...)
		g.active[i] = false
	}
	return out
}

func (g *TileGrid) tilePxLocked(frameW, frameH int) int {
	px := g.tilePx
	if px <= 0 {
		if g.tilePxFn != nil {
			px = g.tilePxFn(frameW, frameH)
		} else {
			px = TilePxFor(g.isRex, frameW, frameH, nil)
		}
	}
	return min(max(px, 16), maxTilePx)
}

// chargeLocked reserves the time the terminal needs to ingest n bytes before the next update.
func (g *TileGrid) chargeLocked(now time.Time, n int) {
	if g.maxBytesPerSec <= 0 {
		return
	}
	pace := tileMaxPace
	if secs := float64(n) / g.maxBytesPerSec; secs < tileMaxPace.Seconds() {
		pace = time.Duration(secs * float64(time.Second))
	}
	g.notBefore = now.Add(pace)
}

func (g *TileGrid) tilePixelsLocked(rgb []byte, frameW int, t Tile) []byte {
	n := t.W * t.H * 3
	if cap(g.scratch) < n {
		g.scratch = make([]byte, n)
	}
	buf := g.scratch[:n]
	rowBytes := t.W * 3
	for y := 0; y < t.H; y++ {
		off := ((t.Y+y)*frameW + t.X) * 3
		copy(buf[y*rowBytes:(y+1)*rowBytes], rgb[off:off+rowBytes])
	}
	return buf
}

// tileDirty reports whether any channel of the tile differs between cur and shown by more
// than tol.
func tileDirty(cur, shown []byte, frameW int, t Tile, tol int) bool {
	rowBytes := t.W * 3
	for y := t.Y; y < t.Y+t.H; y++ {
		off := (y*frameW + t.X) * 3
		a, b := cur[off:off+rowBytes], shown[off:off+rowBytes]
		if bytes.Equal(a, b) {
			continue
		}
		if tol <= 0 || tileRowExceeds(a, b, tol) {
			return true
		}
	}
	return false
}

func tileRowExceeds(a, b []byte, tol int) bool {
	b = b[:len(a)]
	i := 0
	for ; i+8 <= len(a); i += 8 {
		if binary.LittleEndian.Uint64(a[i:]) == binary.LittleEndian.Uint64(b[i:]) {
			continue
		}
		for j := i; j < i+8; j++ {
			if d := int(a[j]) - int(b[j]); d > tol || d < -tol {
				return true
			}
		}
	}
	for ; i < len(a); i++ {
		if d := int(a[i]) - int(b[i]); d > tol || d < -tol {
			return true
		}
	}
	return false
}

// layoutTiles splits a frameW x frameH frame into tiles and works out where each goes in the
// terminal. See TileGrid for the math.
func layoutTiles(frameW, frameH, tilePx int, l Layout) []Tile {
	var tiles []Tile
	add := func(t Tile) {
		t.ID = FirstTileImageID + len(tiles)
		tiles = append(tiles, t)
	}

	if cw, ch, ok := tileNativeCell(frameW, frameH, l); ok {
		for y := 0; y < frameH; y += tilePx {
			for x := 0; x < frameW; x += tilePx {
				px, py := l.OffX+x, l.OffY+y
				add(Tile{
					X: x, Y: y, W: min(tilePx, frameW-x), H: min(tilePx, frameH-y),
					StartCol: px/cw + 1, StartRow: py/ch + 1,
					OffsetX: px % cw, OffsetY: py % ch,
				})
			}
		}
		return tiles
	}

	// A layout without a draw area cannot be tiled. One tile over the whole frame keeps the diff
	// working and always falls back to a full frame.
	if l.DrawCols < 1 || l.DrawRows < 1 {
		add(Tile{W: frameW, H: frameH, StartCol: l.StartCol, StartRow: l.StartRow, DrawCols: max(l.DrawCols, 1), DrawRows: max(l.DrawRows, 1)})
		return tiles
	}

	cols, xs := tileCellCuts(l.DrawCols, tilePx, frameW)
	rows, ys := tileCellCuts(l.DrawRows, tilePx, frameH)
	for j := 0; j+1 < len(rows); j++ {
		for i := 0; i+1 < len(cols); i++ {
			add(Tile{
				X: xs[i], Y: ys[j], W: xs[i+1] - xs[i], H: ys[j+1] - ys[j],
				StartCol: l.StartCol + cols[i], StartRow: l.StartRow + rows[j],
				DrawCols: cols[i+1] - cols[i], DrawRows: rows[j+1] - rows[j],
			})
		}
	}
	return tiles
}

// tileNativeCell returns the whole-pixel cell size when the terminal shows the frame 1:1.
func tileNativeCell(frameW, frameH int, l Layout) (cw, ch int, ok bool) {
	cw, ch = int(l.CellW), int(l.CellH)
	if cw < 1 || ch < 1 || float64(cw) != l.CellW || float64(ch) != l.CellH {
		return 0, 0, false
	}
	if l.StartCol < 1 || l.StartRow < 1 || l.DrawCols < 1 || l.DrawRows < 1 {
		return 0, 0, false
	}
	ok = frameW == l.DrawW && frameH == l.DrawH &&
		frameW == l.DrawCols*cw && frameH == l.DrawRows*ch &&
		l.OffX == (l.StartCol-1)*cw && l.OffY == (l.StartRow-1)*ch
	return cw, ch, ok
}

// tileCellCuts splits cells draw-area cells, which show srcPx frame pixels, into runs whose
// source is about tilePx wide. It returns the cell boundaries and the frame pixel each maps to.
// Both start at 0, end at (cells, srcPx) and strictly increase.
func tileCellCuts(cells, tilePx, srcPx int) (cellCuts, pxCuts []int) {
	step := min(max((2*tilePx*cells+srcPx)/(2*srcPx), 1), cells)
	cellCuts, pxCuts = []int{0}, []int{0}
	for c := step; c < cells; c += step {
		px := (2*c*srcPx + cells) / (2 * cells)
		if px <= pxCuts[len(pxCuts)-1] || px >= srcPx {
			continue
		}
		cellCuts = append(cellCuts, c)
		pxCuts = append(pxCuts, px)
	}
	return append(cellCuts, cells), append(pxCuts, srcPx)
}
