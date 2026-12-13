package browserview

import (
	"encoding/json"
	"strings"
	"sync"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestNormalizeCursorShapeKeywords(t *testing.T) {
	passthrough := []string{
		"default", "pointer", "text", "vertical-text", "crosshair", "move",
		"grab", "grabbing", "not-allowed", "no-drop", "wait", "progress", "help",
		"context-menu", "cell", "copy", "alias", "all-scroll",
		"col-resize", "row-resize",
		"n-resize", "s-resize", "e-resize", "w-resize",
		"ne-resize", "nw-resize", "se-resize", "sw-resize",
		"ew-resize", "ns-resize", "nesw-resize", "nwse-resize",
		"zoom-in", "zoom-out",
	}
	for _, shape := range passthrough {
		assert.Equal(t, shape, NormalizeCursorShape(shape))
	}

	for in, want := range map[string]string{
		"auto":           "default",
		"none":           "default",
		"":               "default",
		"   ":            "default",
		"bogus":          "default",
		"-webkit-nope":   "default",
		"pointer text":   "default",
		"  Pointer\n":    "pointer",
		"NWSE-RESIZE":    "nwse-resize",
		"\tcol-resize  ": "col-resize",
	} {
		assert.Equal(t, want, NormalizeCursorShape(in), "input %q", in)
	}
}

func TestNormalizeCursorShapeImageFallback(t *testing.T) {
	for in, want := range map[string]string{
		`url("hand.cur"), pointer`:                               "pointer",
		`url(hand.cur),pointer`:                                  "pointer",
		`url("a.png") 4 12, url(b.cur), grab`:                    "grab",
		`url("data:image/png;base64,AA,BB") 2 2, zoom-in`:        "zoom-in",
		`url("https://example.com/c.svg?a=1,2"), auto`:           "default",
		`image-set(url("a.png") 1x, url("b.png") 2x) 0 0, MOVE`:  "move",
		`url("a.png"), not-a-cursor`:                             "default",
		`url("a.png")`:                                           "default",
		`url("a.png") 4 4`:                                       "default",
		`url("pointer")`:                                         "default",
		`url("a.png"), `:                                         "default",
		`url("a.png"), pointer, `:                                "default",
		`url("a.png"), ` + strings.Repeat("pointer", 1024) + ` `: "default",
	} {
		assert.Equal(t, want, NormalizeCursorShape(in), "input %q", in)
	}
}

func TestNormalizeCursorShapeNeverEmitsControlBytes(t *testing.T) {
	for _, in := range []string{
		"pointer\x1b]52;c;AAAA\x07",
		"\x1b]0;owned\x1b\\",
		"text\x1b\\\x1b]22;wait",
		"pointer\x00",
		"p\u00f6inter",
	} {
		assert.Equal(t, "default", NormalizeCursorShape(in), "input %q", in)
		assert.Equal(t, "\x1b]22;default\x1b\\", EncodeOSC22Cursor(in, false), "input %q", in)
	}
}

func TestMapCursorShapeForTerminal(t *testing.T) {
	ghostty := map[string]string{
		"nw-resize":   "n-resize",
		"ne-resize":   "n-resize",
		"sw-resize":   "s-resize",
		"se-resize":   "s-resize",
		"nwse-resize": "ns-resize",
		"nesw-resize": "ns-resize",
		"ew-resize":   "ew-resize",
		"ns-resize":   "ns-resize",
		"n-resize":    "n-resize",
		"col-resize":  "col-resize",
		"pointer":     "pointer",
		"default":     "default",
	}
	for in, want := range ghostty {
		assert.Equal(t, want, MapCursorShapeForTerminal(in, true), "ghostty/macOS %q", in)
		assert.Equal(t, in, MapCursorShapeForTerminal(in, false), "other terminals %q", in)
	}
}

func TestEncodeOSC22Cursor(t *testing.T) {
	assert.Equal(t, "\x1b]22;pointer\x1b\\", EncodeOSC22Cursor("pointer", false))
	assert.Equal(t, "\x1b]22;default\x1b\\", EncodeOSC22Cursor("auto", false))
	assert.Equal(t, "\x1b]22;grab\x1b\\", EncodeOSC22Cursor(`url("g.png") 8 8, grab`, false))
	assert.Equal(t, "\x1b]22;se-resize\x1b\\", EncodeOSC22Cursor("se-resize", false))
	assert.Equal(t, "\x1b]22;s-resize\x1b\\", EncodeOSC22Cursor("se-resize", true))
	assert.Equal(t, "\x1b]22;ns-resize\x1b\\", EncodeOSC22Cursor(`url(x.cur), nesw-resize`, true))
	assert.Equal(t, "\x1b]22;text\x1b\\", RestoreOSC22Cursor())
}

func TestCursorTrackerDedupesRepeatedShapes(t *testing.T) {
	tr := NewCursorTracker(false)

	assert.Equal(t, "\x1b]22;default\x1b\\", tr.Update("auto"))
	assert.Empty(t, tr.Update("default"))
	assert.Empty(t, tr.Update("none"))
	assert.Equal(t, "\x1b]22;pointer\x1b\\", tr.Update("pointer"))
	assert.Empty(t, tr.Update("pointer"))
	assert.Empty(t, tr.Update(`url("hand.cur"), pointer`))
	assert.Equal(t, "\x1b]22;text\x1b\\", tr.Update("text"))
	assert.Equal(t, "\x1b]22;pointer\x1b\\", tr.Update("pointer"))
}

func TestCursorTrackerDedupesOnDrawnShape(t *testing.T) {
	ghostty := NewCursorTracker(true)
	assert.Equal(t, "\x1b]22;n-resize\x1b\\", ghostty.Update("nw-resize"))
	assert.Empty(t, ghostty.Update("ne-resize"))
	assert.Empty(t, ghostty.Update("n-resize"))
	assert.Equal(t, "\x1b]22;ns-resize\x1b\\", ghostty.Update("nesw-resize"))

	var other CursorTracker
	assert.Equal(t, "\x1b]22;nw-resize\x1b\\", other.Update("nw-resize"))
	assert.Equal(t, "\x1b]22;ne-resize\x1b\\", other.Update("ne-resize"))
}

func TestCursorTrackerReset(t *testing.T) {
	var tr CursorTracker
	assert.Empty(t, tr.Reset(), "untouched pointer needs no restore")

	require.NotEmpty(t, tr.Update("pointer"))
	assert.Empty(t, tr.Update("pointer"))
	assert.Equal(t, "\x1b]22;text\x1b\\", tr.Reset())
	assert.Empty(t, tr.Reset(), "restore is emitted once")

	assert.Equal(t, "\x1b]22;pointer\x1b\\", tr.Update("pointer"), "shape is re-sent after a restore")
	assert.Equal(t, "\x1b]22;text\x1b\\", tr.Reset())

	assert.Equal(t, "\x1b]22;text\x1b\\", tr.Update("text"), "text is written even though it matches the restored shape")
	assert.Equal(t, "\x1b]22;text\x1b\\", tr.Reset())
}

func TestCursorTrackerConcurrentUse(t *testing.T) {
	tr := NewCursorTracker(false)
	shapes := []string{"pointer", "text", "default", "grab"}
	valid := map[string]bool{"": true, RestoreOSC22Cursor(): true}
	for _, s := range shapes {
		valid[EncodeOSC22Cursor(s, false)] = true
	}

	var wg sync.WaitGroup
	for g := range 8 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for i := range 500 {
				var seq string
				if i%50 == 49 {
					seq = tr.Reset()
				} else {
					seq = tr.Update(shapes[(g+i)%len(shapes)])
				}
				assert.True(t, valid[seq], "unexpected sequence %q", seq)
			}
		}()
	}
	wg.Wait()

	require.NotEmpty(t, tr.Update("crosshair"))
	assert.Equal(t, RestoreOSC22Cursor(), tr.Reset())
	assert.Empty(t, tr.Reset())
}

func TestParseCursorBindingEvent(t *testing.T) {
	params := func(name, payload string) json.RawMessage {
		raw, err := json.Marshal(map[string]any{"name": name, "payload": payload, "executionContextId": 7})
		require.NoError(t, err)
		return raw
	}

	shape, ok := ParseCursorBindingEvent("Runtime.bindingCalled", params(CursorBindingName, "pointer"))
	assert.True(t, ok)
	assert.Equal(t, "pointer", shape)

	shape, ok = ParseCursorBindingEvent("Runtime.bindingCalled", params(CursorBindingName, `url("a.png") 2 2, grab`))
	assert.True(t, ok)
	assert.Equal(t, "grab", shape)

	shape, ok = ParseCursorBindingEvent("Runtime.bindingCalled", params(CursorBindingName, "auto"))
	assert.True(t, ok)
	assert.Equal(t, "default", shape)

	shape, ok = ParseCursorBindingEvent("Runtime.bindingCalled", params(CursorBindingName, "\x1b]52;c;AAAA\x07"))
	assert.True(t, ok)
	assert.Equal(t, "default", shape)

	for name, tc := range map[string]struct {
		method string
		params json.RawMessage
	}{
		"other binding":   {"Runtime.bindingCalled", params("__kernelElementGrab", "pointer")},
		"other method":    {"Runtime.consoleAPICalled", params(CursorBindingName, "pointer")},
		"empty method":    {"", params(CursorBindingName, "pointer")},
		"missing name":    {"Runtime.bindingCalled", json.RawMessage(`{"payload":"pointer"}`)},
		"non-string":      {"Runtime.bindingCalled", json.RawMessage(`{"name":"__kernelCursorShape","payload":7}`)},
		"malformed":       {"Runtime.bindingCalled", json.RawMessage(`{"name":`)},
		"nil params":      {"Runtime.bindingCalled", nil},
		"non-object json": {"Runtime.bindingCalled", json.RawMessage(`"pointer"`)},
	} {
		shape, ok := ParseCursorBindingEvent(tc.method, tc.params)
		assert.False(t, ok, name)
		assert.Empty(t, shape, name)
	}
}

func TestCursorWatcherScriptContract(t *testing.T) {
	assert.Equal(t, "__kernelCursorShape", CursorBindingName)
	for _, want := range []string{
		"if (window.__kernelCursorInstalled) return;",
		"window.__kernelCursorInstalled = true;",
		"window." + CursorBindingName,
		"'pointermove'",
		"passive: true",
		"requestAnimationFrame(flush)",
		"getComputedStyle(el).cursor",
		"el.closest('a,area,button,input,textarea,select,summary,[role=button]')",
	} {
		assert.Contains(t, CursorWatcherScript, want)
	}
	assert.True(t, strings.HasPrefix(CursorWatcherScript, "(() => {"))
	assert.True(t, strings.HasSuffix(CursorWatcherScript, "})();"))
}
