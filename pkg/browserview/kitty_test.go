package browserview

import (
	"bytes"
	"encoding/base64"
	"image"
	"image/color"
	"image/jpeg"
	"io"
	"strings"
	"testing"

	"github.com/klauspost/compress/zlib"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestDetectRenderer(t *testing.T) {
	env := func(m map[string]string) func(string) string {
		return func(k string) string { return m[k] }
	}
	assert.Equal(t, RendererKitty, DetectRenderer(env(map[string]string{"TERM_PROGRAM": "rex"})))
	assert.Equal(t, RendererKitty, DetectRenderer(env(map[string]string{"TERM": "xterm-ghostty"})))
	assert.Equal(t, RendererKitty, DetectRenderer(env(map[string]string{"REX_BLOCK": "block:123"})))
	assert.Equal(t, RendererHalfblock, DetectRenderer(env(map[string]string{"TERM": "xterm-256color"})))
}

func TestEncodeKittyFrameChunkingAndZlibRoundtrip(t *testing.T) {
	// Create a 120x80 RGBA image with gradient pixels so zlib output exceeds 4096 bytes.
	img := image.NewRGBA(image.Rect(0, 0, 120, 80))
	for y := 0; y < 80; y++ {
		for x := 0; x < 120; x++ {
			img.SetRGBA(x, y, color.RGBA{
				R: byte((x*7 + y*13) % 256),
				G: byte((x*11 + y*3) % 256),
				B: byte((x*5 + y*17) % 256),
				A: 255,
			})
		}
	}

	layout := ComputeLayout(TermSize{Cols: 100, Rows: 40, PixelW: 1000, PixelH: 800}, 120, 80, 1)
	rgbIn, w, h := ImageToRGB24(img)
	pw := NewPayloadWriter(TransportInline, TmuxWrapper{})
	out, err := pw.EncodeKittyImage(kittyImageID, kittyPlaceID, rgbIn, w, h, layout.StartCol, layout.StartRow, layout.DrawCols, layout.DrawRows, 0, 0)
	require.NoError(t, err)

	s := string(out)
	assert.Contains(t, s, "a=T,f=24,s=120,v=80,o=z,t=d,i=1,p=1")
	assert.Contains(t, s, ",C=1,q=2,")

	// Extract all APC payloads and verify chunking <= 4096 and final m=0.
	parts := strings.Split(s, "\x1b_G")[1:]
	require.Greater(t, len(parts), 1, "expected multi-chunk Kitty transmission")

	var b64 bytes.Buffer
	for idx, p := range parts {
		end := strings.Index(p, "\x1b\\")
		require.Greater(t, end, 0)
		chunk := p[:end]
		semi := strings.IndexByte(chunk, ';')
		require.Greater(t, semi, 0)
		ctrl := chunk[:semi]
		payload := chunk[semi+1:]
		assert.LessOrEqual(t, len(payload), inlineChunkSize)
		if idx < len(parts)-1 {
			assert.Contains(t, ctrl, "m=1")
		} else {
			assert.Contains(t, ctrl, "m=0")
		}
		b64.WriteString(payload)
	}

	compressed, err := base64.StdEncoding.DecodeString(b64.String())
	require.NoError(t, err)
	zr, err := zlib.NewReader(bytes.NewReader(compressed))
	require.NoError(t, err)
	rgb, err := io.ReadAll(zr)
	require.NoError(t, err)
	_ = zr.Close()

	require.Len(t, rgb, 120*80*3)
	// Verify pixel (0,0) and (5,7).
	assert.Equal(t, []byte{0, 0, 0}, rgb[0:3])
	off := (7*120 + 5) * 3
	assert.Equal(t, []byte{byte((5*7 + 7*13) % 256), byte((5*11 + 7*3) % 256), byte((5*5 + 7*17) % 256)}, rgb[off:off+3])
}

func TestImageToRGB24YCbCrFastPath(t *testing.T) {
	src := image.NewRGBA(image.Rect(0, 0, 16, 16))
	for y := 0; y < 16; y++ {
		for x := 0; x < 16; x++ {
			src.SetRGBA(x, y, color.RGBA{R: 200, G: 40, B: 60, A: 255})
		}
	}
	var jb bytes.Buffer
	require.NoError(t, jpeg.Encode(&jb, src, &jpeg.Options{Quality: 95}))
	decoded, err := jpeg.Decode(&jb)
	require.NoError(t, err)

	rgb, w, h := ImageToRGB24(decoded)
	assert.Equal(t, 16, w)
	assert.Equal(t, 16, h)
	require.Len(t, rgb, 16*16*3)
	assert.InDelta(t, 200, int(rgb[0]), 8)
	assert.InDelta(t, 40, int(rgb[1]), 8)
	assert.InDelta(t, 60, int(rgb[2]), 8)
}

func TestRenderHalfblockAndSyncOutput(t *testing.T) {
	img := image.NewRGBA(image.Rect(0, 0, 4, 4))
	layout := ComputeLayout(TermSize{Cols: 10, Rows: 6, PixelW: 80, PixelH: 96}, 4, 4, 1)
	hb := RenderHalfblock(img, layout)
	assert.Contains(t, string(hb), "▀")

	wrapped := WrapSyncOutput(hb)
	assert.True(t, bytes.HasPrefix(wrapped, []byte("\x1b[?2026h")))
	assert.True(t, bytes.HasSuffix(wrapped, []byte("\x1b[?2026l")))
}
