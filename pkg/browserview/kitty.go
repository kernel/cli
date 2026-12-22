package browserview

import (
	"bytes"
	"fmt"
	"image"
)

const (
	kittyImageID = 1
	kittyPlaceID = 1
)

type RendererMode string

const (
	RendererAuto      RendererMode = "auto"
	RendererKitty     RendererMode = "kitty"
	RendererHalfblock RendererMode = "halfblock"
)

// DetectRenderer picks Kitty Graphics Protocol for terminals known to support it
// (Rex, Ghostty, Kitty, WezTerm) and falls back to 24-bit Unicode half-blocks elsewhere.
func DetectRenderer(getenv func(string) string) RendererMode {
	if identityFromEnv(getenv) != IdentityUnknown {
		return RendererKitty
	}
	return RendererHalfblock
}

// ImageToRGB24 extracts a tightly packed RGB24 byte slice from any image.Image.
func ImageToRGB24(img image.Image) (rgb []byte, w, h int) {
	b := img.Bounds()
	w, h = b.Dx(), b.Dy()
	rgb = make([]byte, w*h*3)
	off := 0

	switch src := img.(type) {
	case *image.RGBA:
		for y := b.Min.Y; y < b.Max.Y; y++ {
			row := src.Pix[(y-src.Rect.Min.Y)*src.Stride:]
			for x := 0; x < w; x++ {
				p := (x + b.Min.X - src.Rect.Min.X) * 4
				rgb[off] = row[p]
				rgb[off+1] = row[p+1]
				rgb[off+2] = row[p+2]
				off += 3
			}
		}
	case *image.NRGBA:
		for y := b.Min.Y; y < b.Max.Y; y++ {
			row := src.Pix[(y-src.Rect.Min.Y)*src.Stride:]
			for x := 0; x < w; x++ {
				p := (x + b.Min.X - src.Rect.Min.X) * 4
				rgb[off] = row[p]
				rgb[off+1] = row[p+1]
				rgb[off+2] = row[p+2]
				off += 3
			}
		}
	case *image.YCbCr:
		// Fast path for JPEG-decoded images (image/jpeg produces *image.YCbCr).
		for y := b.Min.Y; y < b.Max.Y; y++ {
			for x := b.Min.X; x < b.Max.X; x++ {
				yi := src.YOffset(x, y)
				ci := src.COffset(x, y)
				yy := int32(src.Y[yi]) * 0x10101
				cb := int32(src.Cb[ci]) - 128
				cr := int32(src.Cr[ci]) - 128

				r := (yy + 91881*cr) >> 16
				g := (yy - 22554*cb - 46802*cr) >> 16
				bl := (yy + 116130*cb) >> 16

				rgb[off] = clampByte(r)
				rgb[off+1] = clampByte(g)
				rgb[off+2] = clampByte(bl)
				off += 3
			}
		}
	default:
		for y := b.Min.Y; y < b.Max.Y; y++ {
			for x := b.Min.X; x < b.Max.X; x++ {
				r, g, bl, _ := img.At(x, y).RGBA()
				rgb[off] = byte(r >> 8)
				rgb[off+1] = byte(g >> 8)
				rgb[off+2] = byte(bl >> 8)
				off += 3
			}
		}
	}
	return rgb, w, h
}

func clampByte(v int32) byte {
	if v < 0 {
		return 0
	}
	if v > 255 {
		return 255
	}
	return byte(v)
}

// RenderHalfblock renders img using 24-bit ANSI upper half-block characters (▀)
// as a universal fallback for terminals without Kitty Graphics support.
func RenderHalfblock(img image.Image, layout Layout) []byte {
	rgb, w, h := ImageToRGB24(img)
	if w <= 0 || h <= 0 || layout.DrawCols <= 0 || layout.DrawRows <= 0 {
		return nil
	}
	cols := layout.DrawCols
	rows := layout.DrawRows
	var out bytes.Buffer
	out.Grow(cols * rows * 28)

	for r := 0; r < rows; r++ {
		fmt.Fprintf(&out, "\x1b[%d;%dH", layout.StartRow+r, layout.StartCol)
		yTop := (r * 2) * h / (rows * 2)
		yBot := (r*2 + 1) * h / (rows * 2)
		if yTop >= h {
			yTop = h - 1
		}
		if yBot >= h {
			yBot = h - 1
		}
		for c := 0; c < cols; c++ {
			x := c * w / cols
			if x >= w {
				x = w - 1
			}
			tOff := (yTop*w + x) * 3
			bOff := (yBot*w + x) * 3
			fmt.Fprintf(&out, "\x1b[38;2;%d;%d;%dm\x1b[48;2;%d;%d;%dm▀",
				rgb[tOff], rgb[tOff+1], rgb[tOff+2],
				rgb[bOff], rgb[bOff+1], rgb[bOff+2],
			)
		}
		out.WriteString("\x1b[0m")
	}
	return out.Bytes()
}

// WrapSyncOutput brackets frame output in DEC mode 2026 synchronized update sequences.
func WrapSyncOutput(payload []byte) []byte {
	var out bytes.Buffer
	out.Grow(len(payload) + 16)
	out.WriteString("\x1b[?2026h")
	out.Write(payload)
	out.WriteString("\x1b[?2026l")
	return out.Bytes()
}
