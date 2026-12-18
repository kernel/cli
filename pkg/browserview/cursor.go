package browserview

import (
	_ "embed"
	"encoding/json"
	"strings"
)

const (
	cursorBindingName = "__kernelCursorShape"
	isolatedWorldName = "kernel-browserview"
)

//go:embed cursor_watcher.js
var cursorWatcherScript string

var allowedCursorShapes = map[string]struct{}{
	"default": {}, "pointer": {}, "text": {}, "vertical-text": {},
	"crosshair": {}, "move": {}, "grab": {}, "grabbing": {},
	"not-allowed": {}, "no-drop": {}, "wait": {}, "progress": {},
	"help": {}, "context-menu": {}, "cell": {}, "copy": {},
	"alias": {}, "all-scroll": {}, "col-resize": {}, "row-resize": {},
	"n-resize": {}, "s-resize": {}, "e-resize": {}, "w-resize": {},
	"ne-resize": {}, "nw-resize": {}, "se-resize": {}, "sw-resize": {},
	"ew-resize": {}, "ns-resize": {}, "nesw-resize": {}, "nwse-resize": {},
	"zoom-in": {}, "zoom-out": {},
}

// NormalizeCursorShape maps a CSS cursor declaration (including url(...) fallback chains)
// onto a fixed OSC 22 pointer shape allowlist so untrusted pages cannot inject escapes.
func NormalizeCursorShape(cssCursor string) string {
	s := strings.TrimSpace(cssCursor)
	if s == "" {
		return "default"
	}
	if i := strings.LastIndexByte(s, ','); i >= 0 {
		s = strings.TrimSpace(s[i+1:])
	} else if i := strings.LastIndexByte(s, ')'); i >= 0 {
		s = strings.TrimSpace(s[i+1:])
	}
	s = strings.ToLower(s)
	if _, ok := allowedCursorShapes[s]; ok {
		return s
	}
	return "default"
}

// MapCursorShapeForTerminal maps shapes that standalone macOS Ghostty does not draw
// directly to their nearest supported equivalent.
func MapCursorShapeForTerminal(shape string, isGhosttyMacOS bool) string {
	shape = NormalizeCursorShape(shape)
	if !isGhosttyMacOS {
		return shape
	}
	switch shape {
	case "nw-resize", "ne-resize":
		return "n-resize"
	case "sw-resize", "se-resize":
		return "s-resize"
	case "nwse-resize", "nesw-resize":
		return "ns-resize"
	default:
		return shape
	}
}

func encodeOSC22Cursor(shape string, isGhosttyMacOS bool) string {
	return "\x1b]22;" + MapCursorShapeForTerminal(shape, isGhosttyMacOS) + "\x1b\\"
}

func restoreOSC22Cursor() string {
	return "\x1b]22;text\x1b\\"
}

// cursorTracker deduplicates OSC 22 cursor updates on the single viewer goroutine.
type cursorTracker struct {
	ghosttyMacOS bool
	current      string
	dirty        bool
}

func newCursorTracker(isGhosttyMacOS bool) *cursorTracker {
	return &cursorTracker{ghosttyMacOS: isGhosttyMacOS}
}

func (c *cursorTracker) Update(shape string) string {
	drawn := MapCursorShapeForTerminal(shape, c.ghosttyMacOS)
	if drawn == c.current && c.dirty {
		return ""
	}
	c.current = drawn
	c.dirty = true
	return "\x1b]22;" + drawn + "\x1b\\"
}

func (c *cursorTracker) Reset() string {
	if !c.dirty {
		return ""
	}
	c.dirty = false
	c.current = ""
	return restoreOSC22Cursor()
}

type cdpBindingCall struct {
	Name               string `json:"name"`
	Payload            string `json:"payload"`
	ExecutionContextID int    `json:"executionContextId"`
}

func decodeBindingCall(params json.RawMessage) (cdpBindingCall, bool) {
	var call cdpBindingCall
	if err := json.Unmarshal(params, &call); err != nil || call.Name == "" {
		return cdpBindingCall{}, false
	}
	return call, true
}
