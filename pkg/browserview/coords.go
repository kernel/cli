package browserview

import "math"

// TermSize holds terminal cell and pixel dimensions.
type TermSize struct {
	Cols   int
	Rows   int
	PixelW int
	PixelH int
}

// Layout describes where the chrome bar and letterboxed browser image sit inside the terminal.
type Layout struct {
	Term       TermSize
	ChromeRows int
	CellW      float64
	CellH      float64
	ChromePx   int

	// Cell placement (1-indexed cursor position and target cell rectangle for Kitty c=/r=).
	StartCol int
	StartRow int
	DrawCols int
	DrawRows int

	// Full pixel size available for the image area below chromeRows (used by --fit-viewport).
	AvailW int
	AvailH int

	// Pixel bounds of the drawn image inside the terminal (0-indexed from top-left of pane).
	OffX  int
	OffY  int
	DrawW int
	DrawH int

	// Browser logical CSS viewport dimensions.
	ViewportW int
	ViewportH int
}

// ComputeLayout fits a browser viewport (vpW x vpH) into the terminal pane below chromeRows,
// preserving aspect ratio (letterboxing) and aligning cleanly to cell boundaries.
func ComputeLayout(term TermSize, vpW, vpH, chromeRows int) Layout {
	if term.Cols <= 0 {
		term.Cols = 80
	}
	if term.Rows <= 0 {
		term.Rows = 24
	}
	if chromeRows < 0 {
		chromeRows = 0
	}
	if chromeRows >= term.Rows {
		chromeRows = term.Rows - 1
	}
	if vpW <= 0 {
		vpW = 1280
	}
	if vpH <= 0 {
		vpH = 800
	}

	cellW := 8.0
	cellH := 16.0
	if term.PixelW > 0 && term.PixelH > 0 {
		cellW = float64(term.PixelW) / float64(term.Cols)
		cellH = float64(term.PixelH) / float64(term.Rows)
	} else {
		term.PixelW = int(math.Round(float64(term.Cols) * cellW))
		term.PixelH = int(math.Round(float64(term.Rows) * cellH))
	}

	availCols := term.Cols
	availRows := term.Rows - chromeRows
	if availRows < 1 {
		availRows = 1
	}

	chromePx := int(math.Round(float64(chromeRows) * cellH))
	availW := float64(availCols) * cellW
	availH := float64(availRows) * cellH

	scale := math.Min(availW/float64(vpW), availH/float64(vpH))
	if scale <= 0 {
		scale = 1
	}

	rawDrawW := float64(vpW) * scale
	rawDrawH := float64(vpH) * scale

	drawCols := int(math.Round(rawDrawW / cellW))
	drawRows := int(math.Round(rawDrawH / cellH))
	if drawCols < 1 {
		drawCols = 1
	}
	if drawCols > availCols {
		drawCols = availCols
	}
	if drawRows < 1 {
		drawRows = 1
	}
	if drawRows > availRows {
		drawRows = availRows
	}

	padCols := (availCols - drawCols) / 2
	padRows := (availRows - drawRows) / 2

	startCol := padCols + 1
	startRow := chromeRows + padRows + 1

	offX := int(math.Round(float64(padCols) * cellW))
	offY := int(math.Round(float64(chromeRows+padRows) * cellH))
	drawW := int(math.Round(float64(drawCols) * cellW))
	drawH := int(math.Round(float64(drawRows) * cellH))

	return Layout{
		Term:       term,
		ChromeRows: chromeRows,
		CellW:      cellW,
		CellH:      cellH,
		ChromePx:   chromePx,
		StartCol:   startCol,
		StartRow:   startRow,
		DrawCols:   drawCols,
		DrawRows:   drawRows,
		AvailW:     int(math.Round(availW)),
		AvailH:     int(math.Round(availH)),
		OffX:       offX,
		OffY:       offY,
		DrawW:      drawW,
		DrawH:      drawH,
		ViewportW:  vpW,
		ViewportH:  vpH,
	}
}

// MapPixelToViewport converts terminal pixel coordinates (1-indexed or 0-indexed from top-left;
// SGR-1016 uses 1-indexed pixels so we treat inputs as 0-based after subtracting 1 if >= 1)
// into browser CSS viewport coordinates.
func MapPixelToViewport(l Layout, px, py int) (bx, by float64, ok bool) {
	if l.DrawW <= 0 || l.DrawH <= 0 || l.ViewportW <= 0 || l.ViewportH <= 0 {
		return 0, 0, false
	}
	// SGR-1016 reports 1-based pixel coordinates.
	relX := float64(px-1) - float64(l.OffX)
	relY := float64(py-1) - float64(l.OffY)
	if relX < 0 || relY < 0 || relX >= float64(l.DrawW) || relY >= float64(l.DrawH) {
		return 0, 0, false
	}
	bx = (relX / float64(l.DrawW)) * float64(l.ViewportW)
	by = (relY / float64(l.DrawH)) * float64(l.ViewportH)
	return bx, by, true
}

// MapCellToViewport converts 1-indexed terminal cell coordinates (SGR-1006)
// into browser CSS viewport coordinates using the center of the clicked cell.
func MapCellToViewport(l Layout, col, row int) (bx, by float64, ok bool) {
	if col < 1 || row < 1 || l.CellW <= 0 || l.CellH <= 0 {
		return 0, 0, false
	}
	px := int(math.Round((float64(col)-0.5)*l.CellW)) + 1
	py := int(math.Round((float64(row)-0.5)*l.CellH)) + 1
	return MapPixelToViewport(l, px, py)
}

// MapPixelToViewportClamped maps terminal pixel coordinates into browser CSS viewport
// coordinates, clamping out-of-bounds coordinates to the viewport edges (used for mouseup
// after dragging outside the image region).
func MapPixelToViewportClamped(l Layout, px, py int) (bx, by float64, ok bool) {
	if l.DrawW <= 0 || l.DrawH <= 0 || l.ViewportW <= 0 || l.ViewportH <= 0 {
		return 0, 0, false
	}
	relX := clampFloat(float64(px-1)-float64(l.OffX), 0, float64(l.DrawW-1))
	relY := clampFloat(float64(py-1)-float64(l.OffY), 0, float64(l.DrawH-1))
	bx = (relX / float64(l.DrawW)) * float64(l.ViewportW)
	by = (relY / float64(l.DrawH)) * float64(l.ViewportH)
	return bx, by, true
}

// MapCellToViewportClamped converts 1-indexed terminal cell coordinates into clamped browser coordinates.
func MapCellToViewportClamped(l Layout, col, row int) (bx, by float64, ok bool) {
	if l.CellW <= 0 || l.CellH <= 0 {
		return 0, 0, false
	}
	px := int(math.Round((float64(col)-0.5)*l.CellW)) + 1
	py := int(math.Round((float64(row)-0.5)*l.CellH)) + 1
	return MapPixelToViewportClamped(l, px, py)
}

func clampFloat(v, minV, maxV float64) float64 {
	if v < minV {
		return minV
	}
	if v > maxV {
		return maxV
	}
	return v
}
