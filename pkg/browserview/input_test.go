package browserview

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestInputParserSGRPixelMouse(t *testing.T) {
	p := NewInputParser(true)

	// Left press at pixel (412, 230) with Shift (cb=4), drag motion (cb=32), release (m), wheel down (cb=65).
	raw := "\x1b[<4;412;230M\x1b[<32;450;240M\x1b[<0;450;240m\x1b[<65;450;240M"
	events := p.Feed([]byte(raw), false)
	require.Len(t, events, 4)

	assert.Equal(t, EventMouse, events[0].Kind)
	assert.Equal(t, "mousePressed", events[0].MouseAction)
	assert.Equal(t, "left", events[0].MouseButton)
	assert.Equal(t, CDPModShift, events[0].Modifiers)
	assert.Equal(t, 412, events[0].X)
	assert.Equal(t, 230, events[0].Y)
	assert.True(t, events[0].IsPixels)

	assert.Equal(t, "mouseMoved", events[1].MouseAction)
	assert.Equal(t, "left", events[1].MouseButton)

	assert.Equal(t, "mouseReleased", events[2].MouseAction)
	assert.Equal(t, "left", events[2].MouseButton)

	assert.Equal(t, "mouseWheel", events[3].MouseAction)
	assert.Equal(t, float64(120), events[3].DeltaY)
}

func TestInputParserKittyKeyboardAndCommandPrefix(t *testing.T) {
	p := NewInputParser(true)

	// Enter (13u), Ctrl+C (99;5u), Shift+A (97:65;2u), keyUp (97;1:3u).
	events := p.Feed([]byte("\x1b[13u\x1b[99;5u\x1b[97:65;2u\x1b[97;1:3u"), false)
	require.Len(t, events, 4)

	assert.Equal(t, "Enter", events[0].Key)
	assert.Equal(t, "\r", events[0].Text)

	assert.Equal(t, "c", events[1].Key)
	assert.Equal(t, CDPModCtrl, events[1].Modifiers)
	assert.Equal(t, "rawKeyDown", events[1].KeyEventType)

	assert.Equal(t, "A", events[2].Key)
	assert.Equal(t, "A", events[2].Text)
	assert.Equal(t, CDPModShift, events[2].Modifiers)

	assert.Equal(t, "keyUp", events[3].KeyEventType)

	// Ctrl+] via Kitty protocol (93;5u) followed by 'q' emits EventCommand{'q'}.
	cmdEvents := p.Feed([]byte("\x1b[93;5uq"), false)
	require.Len(t, cmdEvents, 1)
	assert.Equal(t, EventCommand, cmdEvents[0].Kind)
	assert.Equal(t, byte('q'), cmdEvents[0].Command)

	// Legacy Ctrl+] (0x1d) twice forwards literal Ctrl+] to browser.
	passEvents := p.Feed([]byte{0x1d, 0x1d}, false)
	require.Len(t, passEvents, 1)
	assert.Equal(t, EventKey, passEvents[0].Kind)
	assert.Equal(t, "]", passEvents[0].Key)
	assert.Equal(t, CDPModCtrl, passEvents[0].Modifiers)
}

func TestInputParserBracketedPasteChunked(t *testing.T) {
	p := NewInputParser(true)

	assert.Empty(t, p.Feed([]byte("\x1b[200~hello "), false))
	assert.Empty(t, p.Feed([]byte("world\x1b[20"), false))
	events := p.Feed([]byte("1~"), false)
	require.Len(t, events, 1)
	assert.Equal(t, EventPaste, events[0].Kind)
	assert.Equal(t, "hello world", events[0].PasteText)
}

func TestInputParserLegacyCSIKittyEventTypes(t *testing.T) {
	p := NewInputParser(true)

	// ArrowUp press (1;1:1A), ArrowUp release (1;1:3A), Ctrl+ArrowRight repeat (1;5:2C), Delete release (3;1:3~).
	events := p.Feed([]byte("\x1b[1;1:1A\x1b[1;1:3A\x1b[1;5:2C\x1b[3;1:3~"), false)
	require.Len(t, events, 4)

	assert.Equal(t, "ArrowUp", events[0].Key)
	assert.Equal(t, "rawKeyDown", events[0].KeyEventType)

	assert.Equal(t, "ArrowUp", events[1].Key)
	assert.Equal(t, "keyUp", events[1].KeyEventType)

	assert.Equal(t, "ArrowRight", events[2].Key)
	assert.Equal(t, CDPModCtrl, events[2].Modifiers)
	assert.Equal(t, "rawKeyDown", events[2].KeyEventType)

	assert.Equal(t, "Delete", events[3].Key)
	assert.Equal(t, "keyUp", events[3].KeyEventType)
}
