package browserview

import (
	"bytes"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"strings"
	"time"
	"unicode"
)

// GrabBindingName is the Runtime.addBinding name the element picker reports through.
const GrabBindingName = "__kernelElementGrab"

const (
	grabTeardownName  = "__kernelGrabTeardown"
	grabRegionPadding = 8
	grabMaxHTML       = 2048
	grabMaxText       = 512
	grabMaxSelector   = 512
	grabMaxURL        = 2048
	grabMaxLabel      = 256
)

// GrabOverlayScript starts the element picker in the page: it highlights the element
// under the pointer, and on click removes itself and reports the element through
// GrabBindingName as {"type":"selected","element":{...}}. Escape reports
// {"type":"cancelled"}. Register the binding before evaluating it. Evaluating it again
// restarts the picker.
//
// The overlay is styled through CSSOM only, so it works under a strict
// Content-Security-Policy. The selected message is held back until the page has
// repainted without the overlay, so a screenshot taken on receipt does not include it.
// Pointer events over an iframe go to its own document, so iframe content cannot be
// picked.
const GrabOverlayScript = `(() => {
  const BINDING = "` + GrabBindingName + `";
  const TEARDOWN = "` + grabTeardownName + `";
  const PADDING = 8;
  const MAX_HTML = 2048;
  const MAX_TEXT = 512;
  const BLOCKED = ["pointerdown", "pointerup", "mousedown", "mouseup", "dblclick", "auxclick", "contextmenu"];

  if (typeof window[TEARDOWN] === "function") window[TEARDOWN]();

  const host = document.createElement("div");
  host.setAttribute("data-kernel-grab", "");
  host.style.cssText = "all:initial;position:fixed;inset:0;z-index:2147483647;pointer-events:none;";
  const shadow = host.attachShadow({ mode: "closed" });
  const box = document.createElement("div");
  box.style.cssText =
    "position:fixed;display:none;box-sizing:border-box;pointer-events:none;border-radius:3px;" +
    "border:2px solid #3b82f6;background:rgba(59,130,246,0.18);";
  const label = document.createElement("div");
  label.style.cssText =
    "position:fixed;display:none;pointer-events:none;max-width:70vw;padding:2px 6px;border-radius:3px;" +
    "background:#111827;color:#f9fafb;font:12px/16px ui-monospace,Menlo,Consolas,monospace;" +
    "white-space:nowrap;overflow:hidden;text-overflow:ellipsis;";
  shadow.append(box, label);
  document.documentElement.appendChild(host);

  let current = null;
  let frame = 0;

  const clip = (value, max) => {
    const text = String(value == null ? "" : value);
    return text.length > max ? text.slice(0, max) : text;
  };
  const classesOf = (el) => (el.getAttribute("class") || "").trim().split(/\s+/).filter(Boolean);
  const escapeIdent = (ident) =>
    window.CSS && CSS.escape ? CSS.escape(ident) : ident.replace(/[^a-zA-Z0-9_-]/g, "\\$&");

  const describe = (el) => {
    let out = el.localName;
    if (el.id) out += "#" + el.id;
    const classes = classesOf(el).slice(0, 3);
    if (classes.length) out += "." + classes.join(".");
    return out;
  };

  const matchesOnly = (root, selector, el) => {
    try {
      const found = root.querySelectorAll(selector);
      return found.length === 1 && found[0] === el;
    } catch (_) {
      return false;
    }
  };

  const selectorFor = (el) => {
    const root = el.getRootNode();
    const parts = [];
    for (let node = el; node && node.nodeType === 1; node = node.parentElement) {
      if (node.id) {
        const byId = "#" + escapeIdent(node.id);
        if (matchesOnly(root, byId, node)) {
          parts.unshift(byId);
          break;
        }
      }
      let part = escapeIdent(node.localName);
      const classes = classesOf(node).filter((name) => name.length <= 32).slice(0, 2);
      if (classes.length) part += "." + classes.map(escapeIdent).join(".");
      const siblings = node.parentNode ? Array.from(node.parentNode.children || []) : [];
      const twin = siblings.some((other) => {
        try {
          return other !== node && other.matches(part);
        } catch (_) {
          return true;
        }
      });
      if (twin) {
        const sameType = siblings.filter((other) => other.localName === node.localName);
        part += ":nth-of-type(" + (sameType.indexOf(node) + 1) + ")";
      }
      parts.unshift(part);
      if (matchesOnly(root, parts.join(" > "), el)) break;
    }
    return parts.join(" > ");
  };

  const regionOf = (el) => {
    const bounds = el.getBoundingClientRect();
    if (bounds.width === 0 && bounds.height === 0) return null;
    const x = Math.max(0, bounds.left - PADDING);
    const y = Math.max(0, bounds.top - PADDING);
    const right = Math.min(window.innerWidth, bounds.right + PADDING);
    const bottom = Math.min(window.innerHeight, bounds.bottom + PADDING);
    return right - x >= 1 && bottom - y >= 1 ? { x, y, width: right - x, height: bottom - y } : null;
  };

  const capture = (el) => ({
    selector: selectorFor(el),
    tag: el.localName,
    id: el.id || "",
    classes: classesOf(el).join(" "),
    text: clip((el.innerText == null ? el.textContent || "" : el.innerText).trim(), MAX_TEXT),
    outerHTML: clip(el.outerHTML, MAX_HTML),
    url: location.href,
    pageTitle: document.title,
    rect: regionOf(el),
  });

  const draw = () => {
    frame = 0;
    if (!current || !current.isConnected) {
      box.style.display = label.style.display = "none";
      return;
    }
    const bounds = current.getBoundingClientRect();
    box.style.display = "block";
    box.style.left = bounds.left + "px";
    box.style.top = bounds.top + "px";
    box.style.width = bounds.width + "px";
    box.style.height = bounds.height + "px";
    label.textContent = describe(current) + "  " + Math.round(bounds.width) + "x" + Math.round(bounds.height);
    label.style.display = "block";
    const height = label.offsetHeight;
    const above = bounds.top - height - 4;
    const below = Math.min(bounds.bottom + 4, window.innerHeight - height);
    label.style.top = Math.max(0, above >= 0 ? above : below) + "px";
    label.style.left = Math.max(0, Math.min(bounds.left, window.innerWidth - label.offsetWidth)) + "px";
  };
  const schedule = () => {
    if (!frame) frame = requestAnimationFrame(draw);
  };

  const targetOf = (event) => {
    const path = event.composedPath ? event.composedPath() : [];
    const node = path.length ? path[0] : event.target;
    const el = node && node.nodeType === 1 ? node : node && node.parentElement;
    return el && el !== host ? el : null;
  };
  const swallow = (event) => {
    event.preventDefault();
    event.stopPropagation();
    event.stopImmediatePropagation();
  };
  const emit = (message) => {
    const send = window[BINDING];
    if (typeof send === "function") send(JSON.stringify(message));
  };

  const onMove = (event) => {
    const el = targetOf(event);
    if (el) current = el;
    schedule();
  };
  const onClick = (event) => {
    swallow(event);
    const el = targetOf(event) || current;
    if (!el) return;
    const message = { type: "selected", element: capture(el) };
    teardown();
    let sent = false;
    const send = () => {
      if (sent) return;
      sent = true;
      emit(message);
    };
    requestAnimationFrame(() => requestAnimationFrame(send));
    setTimeout(send, 150);
  };
  const onKey = (event) => {
    if (event.key !== "Escape") return;
    swallow(event);
    teardown();
    emit({ type: "cancelled" });
  };

  const listeners = [
    ["pointermove", onMove],
    ["click", onClick],
    ["keydown", onKey],
    ["scroll", schedule],
    ["resize", schedule],
  ].concat(BLOCKED.map((type) => [type, swallow]));

  function teardown() {
    for (const [type, listener] of listeners) window.removeEventListener(type, listener, true);
    if (frame) cancelAnimationFrame(frame);
    host.remove();
    if (window[TEARDOWN] === teardown) delete window[TEARDOWN];
  }

  for (const [type, listener] of listeners) window.addEventListener(type, listener, true);
  window[TEARDOWN] = teardown;
  return "active";
})()`

// GrabCancelScript removes the element picker without reporting anything. It is a
// no-op when the picker is not running.
const GrabCancelScript = `(() => {
  const teardown = window["` + grabTeardownName + `"];
  if (typeof teardown === "function") teardown();
})()`

// ElementRect is a rectangle in CSS pixels relative to the viewport.
type ElementRect struct {
	X      float64 `json:"x"`
	Y      float64 `json:"y"`
	Width  float64 `json:"width"`
	Height float64 `json:"height"`
}

// GrabbedElement describes the element the user picked. Every string is a single line
// with control characters removed, so it is safe to print or send to another pane.
//
// Rect is the region to screenshot: the element's bounds padded by 8px and clamped to
// the viewport. It is zero when the element has no visible box.
type GrabbedElement struct {
	Selector  string      `json:"selector"`
	Tag       string      `json:"tag"`
	ID        string      `json:"id"`
	Classes   string      `json:"classes"`
	Text      string      `json:"text"`
	OuterHTML string      `json:"outerHTML"`
	URL       string      `json:"url"`
	PageTitle string      `json:"pageTitle"`
	Rect      ElementRect `json:"rect"`
}

// ParseGrabBindingEvent decodes a Runtime.bindingCalled event for GrabBindingName. ok
// is false for any other event or a malformed payload. cancelled reports that the user
// dismissed the picker, in which case el is empty.
//
// Page scripts can call the binding too, so only act on an event while the picker is
// running, and treat el as untrusted page content.
func ParseGrabBindingEvent(method string, params json.RawMessage) (el GrabbedElement, cancelled bool, ok bool) {
	if method != "Runtime.bindingCalled" {
		return GrabbedElement{}, false, false
	}
	var call struct {
		Name    string `json:"name"`
		Payload string `json:"payload"`
	}
	if err := json.Unmarshal(params, &call); err != nil || call.Name != GrabBindingName {
		return GrabbedElement{}, false, false
	}
	var message struct {
		Type    string          `json:"type"`
		Element *GrabbedElement `json:"element"`
	}
	if err := json.Unmarshal([]byte(call.Payload), &message); err != nil {
		return GrabbedElement{}, false, false
	}
	switch message.Type {
	case "cancelled":
		return GrabbedElement{}, true, true
	case "selected":
		if message.Element == nil {
			return GrabbedElement{}, false, false
		}
		return sanitizeGrabbedElement(*message.Element), false, true
	}
	return GrabbedElement{}, false, false
}

// ClipForElement turns a GrabbedElement.Rect into a Page.captureScreenshot clip. The
// rect already carries the picker's 8px padding, so none is added here: the clip is
// snapped outward to whole pixels and clamped to a vpW x vpH viewport. A non-positive
// viewport dimension leaves that axis unclamped. ok is false when nothing is left to
// capture.
func ClipForElement(rect ElementRect, vpW, vpH int) (x, y, w, h float64, ok bool) {
	for _, v := range []float64{rect.X, rect.Y, rect.Width, rect.Height} {
		if math.IsNaN(v) || math.IsInf(v, 0) {
			return 0, 0, 0, 0, false
		}
	}
	left := math.Max(0, math.Floor(rect.X))
	top := math.Max(0, math.Floor(rect.Y))
	right := math.Ceil(rect.X + rect.Width)
	bottom := math.Ceil(rect.Y + rect.Height)
	if vpW > 0 {
		right = math.Min(right, float64(vpW))
	}
	if vpH > 0 {
		bottom = math.Min(bottom, float64(vpH))
	}
	if right-left < 1 || bottom-top < 1 {
		return 0, 0, 0, 0, false
	}
	return left, top, right - left, bottom - top, true
}

var grabPNGSignature = []byte("\x89PNG\r\n\x1a\n")

// SaveGrabScreenshot writes a PNG to a new owner-only file in the temp directory and
// returns its absolute path.
func SaveGrabScreenshot(pngBytes []byte) (string, error) {
	if !bytes.HasPrefix(pngBytes, grabPNGSignature) {
		return "", errors.New("screenshot is not a PNG")
	}
	dir, err := filepath.Abs(os.TempDir())
	if err != nil {
		return "", err
	}
	var suffix [4]byte
	if _, err := rand.Read(suffix[:]); err != nil {
		return "", err
	}
	name := fmt.Sprintf("kernel-grab-%s-%s.png", time.Now().Format("20060102-150405"), hex.EncodeToString(suffix[:]))
	path := filepath.Join(dir, name)
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return "", err
	}
	_, err = f.Write(pngBytes)
	if closeErr := f.Close(); err == nil {
		err = closeErr
	}
	if err != nil {
		os.Remove(path)
		return "", err
	}
	return path, nil
}

// FormatGrabPrompt renders the element as text to type into another pane.
// screenshotPath may be empty.
//
// For a coding agent the result is a short labelled block followed by a blank line.
// It contains newlines, so send it as a bracketed paste; it never submits itself. For
// any other pane the result is one single-quoted shell word with no line breaks, which
// is inert at a shell prompt.
func FormatGrabPrompt(el GrabbedElement, screenshotPath string, isAgent bool) string {
	el = sanitizeGrabbedElement(el)
	screenshotPath = grabCleanText(screenshotPath, grabMaxURL)

	type field struct{ label, value string }
	fields := []field{{"selector", el.Selector}, {"text", el.Text}}
	if isAgent {
		// Markup would bury a shell prompt; there the selector and screenshot suffice.
		fields = append(fields, field{"html", el.OuterHTML})
	}
	fields = append(fields, field{"screenshot", screenshotPath})

	if !isAgent {
		parts := []string{"browser element"}
		if el.URL != "" {
			parts = append(parts, "url: "+el.URL)
		}
		for _, f := range fields {
			if f.value != "" {
				parts = append(parts, f.label+": "+f.value)
			}
		}
		return grabShellQuote(strings.Join(parts, " | "))
	}

	var b strings.Builder
	b.WriteString("Browser element")
	if el.URL != "" {
		b.WriteString(" from " + el.URL)
	}
	if el.PageTitle != "" {
		b.WriteString(" (" + el.PageTitle + ")")
	}
	b.WriteByte('\n')
	for _, f := range fields {
		if f.value != "" {
			b.WriteString(f.label + ": " + f.value + "\n")
		}
	}
	b.WriteByte('\n')
	return b.String()
}

func sanitizeGrabbedElement(el GrabbedElement) GrabbedElement {
	el.Selector = grabCleanText(el.Selector, grabMaxSelector)
	el.Tag = grabCleanText(el.Tag, grabMaxLabel)
	el.ID = grabCleanText(el.ID, grabMaxLabel)
	el.Classes = grabCleanText(el.Classes, grabMaxSelector)
	el.Text = grabCleanText(el.Text, grabMaxText)
	el.OuterHTML = grabCleanText(el.OuterHTML, grabMaxHTML)
	el.URL = grabCleanText(el.URL, grabMaxURL)
	el.PageTitle = grabCleanText(el.PageTitle, grabMaxLabel)
	return el
}

// grabCleanText flattens text to one line of at most maxRunes runes. Control
// characters (ESC, CR, LF, C1) and bidi overrides become spaces so page content cannot
// end a bracketed paste, press Enter, or reorder what the user sees before sending.
func grabCleanText(s string, maxRunes int) string {
	s = strings.Map(func(r rune) rune {
		if unicode.IsControl(r) || unicode.Is(unicode.Bidi_Control, r) {
			return ' '
		}
		return r
	}, s)
	return strings.TrimSpace(truncateRunes(strings.Join(strings.Fields(s), " "), maxRunes))
}

// grabShellQuote single-quotes s for POSIX shells and fish, which unlike POSIX
// treats a backslash inside single quotes as an escape.
func grabShellQuote(s string) string {
	return "'" + strings.NewReplacer(`'`, `'\''`, `\`, `'\\'`).Replace(s) + "'"
}
