package browserview

import (
	"encoding/json"
	"strings"
	"sync"
)

// CursorBindingName is the Runtime.addBinding name CursorWatcherScript reports to.
const CursorBindingName = "__kernelCursorShape"

const (
	cursorShapeDefault   = "default"
	cursorBindingMethod  = "Runtime.bindingCalled"
	cursorMaxKeywordSize = 32
)

// NormalizeCursorShape maps a CSS cursor value to an OSC 22 pointer shape name.
// Image cursors resolve to their trailing keyword fallback. The result always comes
// from a fixed set of names, so page-controlled input is safe to embed in an escape
// sequence. Values with no terminal equivalent (auto, none, unknown) become "default".
func NormalizeCursorShape(cssCursor string) string {
	s := cssCursor
	if i := strings.LastIndexByte(s, ')'); i >= 0 {
		s = s[i+1:]
	}
	if i := strings.LastIndexByte(s, ','); i >= 0 {
		s = s[i+1:]
	}
	s = strings.TrimSpace(s)
	if len(s) > cursorMaxKeywordSize {
		return cursorShapeDefault
	}
	switch s = strings.ToLower(s); s {
	case "default", "pointer", "text", "vertical-text", "crosshair", "move",
		"grab", "grabbing", "not-allowed", "no-drop", "wait", "progress", "help",
		"context-menu", "cell", "copy", "alias", "all-scroll",
		"col-resize", "row-resize",
		"n-resize", "s-resize", "e-resize", "w-resize",
		"ne-resize", "nw-resize", "se-resize", "sw-resize",
		"ew-resize", "ns-resize", "nesw-resize", "nwse-resize",
		"zoom-in", "zoom-out":
		return s
	}
	return cursorShapeDefault
}

// MapCursorShapeForTerminal returns the shape the terminal can actually draw.
// Ghostty on macOS has no diagonal resize cursors, so they map to the nearest
// vertical one.
func MapCursorShapeForTerminal(shape string, isGhosttyMacOS bool) string {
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
	}
	return shape
}

// EncodeOSC22Cursor returns the OSC 22 sequence that sets the terminal's mouse
// pointer to the given CSS cursor value.
func EncodeOSC22Cursor(shape string, isGhosttyMacOS bool) string {
	return osc22(MapCursorShapeForTerminal(NormalizeCursorShape(shape), isGhosttyMacOS))
}

// RestoreOSC22Cursor returns the OSC 22 sequence that puts the pointer back to the
// I-beam terminals show over text.
func RestoreOSC22Cursor() string {
	return osc22("text")
}

func osc22(shape string) string {
	return "\x1b]22;" + shape + "\x1b\\"
}

// CursorTracker turns a stream of cursor shapes into the minimal stream of OSC 22
// writes. The zero value is ready to use and targets terminals that draw every
// shape. It is safe for concurrent use.
type CursorTracker struct {
	mu           sync.Mutex
	ghosttyMacOS bool
	drawn        string
	written      bool
}

func NewCursorTracker(isGhosttyMacOS bool) *CursorTracker {
	return &CursorTracker{ghosttyMacOS: isGhosttyMacOS}
}

// Update returns the OSC 22 sequence for shape, or "" when the terminal is already
// showing it.
func (t *CursorTracker) Update(shape string) string {
	drawn := MapCursorShapeForTerminal(NormalizeCursorShape(shape), t.ghosttyMacOS)
	t.mu.Lock()
	defer t.mu.Unlock()
	if drawn == t.drawn {
		return ""
	}
	t.drawn = drawn
	t.written = true
	return osc22(drawn)
}

// Reset returns the sequence that restores the terminal's own pointer, or "" if
// Update never changed it. The next Update emits again.
func (t *CursorTracker) Reset() string {
	t.mu.Lock()
	defer t.mu.Unlock()
	if !t.written {
		return ""
	}
	t.drawn = ""
	t.written = false
	return RestoreOSC22Cursor()
}

// ParseCursorBindingEvent extracts the cursor shape from a Runtime.bindingCalled
// event raised by CursorWatcherScript. ok is false for any other event.
func ParseCursorBindingEvent(method string, params json.RawMessage) (shape string, ok bool) {
	if method != cursorBindingMethod {
		return "", false
	}
	var ev struct {
		Name    string `json:"name"`
		Payload string `json:"payload"`
	}
	if err := json.Unmarshal(params, &ev); err != nil || ev.Name != CursorBindingName {
		return "", false
	}
	return NormalizeCursorShape(ev.Payload), true
}

// CursorWatcherScript reports the CSS cursor under the pointer through the
// CursorBindingName binding, once per change. Install it in every frame with
// Page.addScriptToEvaluateOnNewDocument (and Runtime.evaluate for the current
// document) after Runtime.addBinding; it works in the main world or an isolated one.
//
// A keyword of "auto" is resolved the way Chromium does: pointer over links, text
// over editable content and selectable text, default elsewhere.
const CursorWatcherScript = `(() => {
  try {
    if (window.__kernelCursorInstalled) return;
    window.__kernelCursorInstalled = true;

    const TEXT_INPUT = /^(text|search|url|tel|email|password|number)$/;
    let last = null;
    let pending = null;
    let queued = false;

    const overText = (el, x, y) => {
      if (getComputedStyle(el).userSelect === 'none') return false;
      let node;
      let offset;
      if (document.caretPositionFromPoint) {
        const pos = document.caretPositionFromPoint(x, y);
        if (!pos) return false;
        node = pos.offsetNode;
        offset = pos.offset;
      } else if (document.caretRangeFromPoint) {
        const caret = document.caretRangeFromPoint(x, y);
        if (!caret) return false;
        node = caret.startContainer;
        offset = caret.startOffset;
      } else {
        return false;
      }
      if (!node || node.nodeType !== 3 || node.parentNode !== el) return false;
      const range = document.createRange();
      range.setStart(node, Math.max(0, offset - 1));
      range.setEnd(node, Math.min(node.length, offset + 1));
      for (const r of range.getClientRects()) {
        if (x >= r.left - 1 && x <= r.right + 1 && y >= r.top && y <= r.bottom) return true;
      }
      return false;
    };

    const resolve = (el, x, y) => {
      const cursor = getComputedStyle(el).cursor || 'auto';
      if (cursor !== 'auto') return cursor;
      if (el.isContentEditable) return 'text';
      const control = el.closest('a,area,button,input,textarea,select,summary,[role=button]');
      if (control) {
        const tag = control.localName;
        const link = tag === 'a' || tag === 'area';
        if (link && control.hasAttribute('href')) return 'pointer';
        if (tag === 'textarea') return 'text';
        if (tag === 'input') return TEXT_INPUT.test(control.type) ? 'text' : 'default';
        if (!link) return 'default';
      }
      return overText(el, x, y) ? 'text' : 'default';
    };

    const flush = () => {
      if (!queued) return;
      queued = false;
      try {
        const move = pending;
        pending = null;
        const el = move && move.el;
        if (!el || el.nodeType !== 1) return;
        if (el.localName === 'iframe' || el.localName === 'frame') {
          last = null;
          return;
        }
        const cursor = resolve(el, move.x, move.y);
        if (cursor === last) return;
        const report = window.` + CursorBindingName + `;
        if (typeof report !== 'function') return;
        report(cursor);
        last = cursor;
      } catch (_) {}
    };

    const onPointer = (ev) => {
      try {
        const path = ev.composedPath ? ev.composedPath() : null;
        pending = { el: (path && path[0]) || ev.target, x: ev.clientX, y: ev.clientY };
        if (queued) return;
        queued = true;
        requestAnimationFrame(flush);
        setTimeout(flush, 50);
      } catch (_) {}
    };

    const onLeave = (ev) => {
      if (!ev.relatedTarget) last = null;
    };

    const opts = { capture: true, passive: true };
    for (const type of ['pointermove', 'pointerover', 'pointerdown', 'pointerup']) {
      window.addEventListener(type, onPointer, opts);
    }
    window.addEventListener('pointerout', onLeave, opts);
  } catch (_) {}
})();`
