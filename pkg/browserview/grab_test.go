package browserview

import (
	"bytes"
	"encoding/json"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
	"testing"
	"unicode"
	"unicode/utf8"
)

func bindingCalled(t *testing.T, name string, payload any) json.RawMessage {
	t.Helper()
	body, ok := payload.(string)
	if !ok {
		raw, err := json.Marshal(payload)
		if err != nil {
			t.Fatal(err)
		}
		body = string(raw)
	}
	params, err := json.Marshal(map[string]any{"name": name, "payload": body, "executionContextId": 3})
	if err != nil {
		t.Fatal(err)
	}
	return params
}

func TestGrabScriptsMatchGoConstants(t *testing.T) {
	for _, want := range []string{
		`"` + GrabBindingName + `"`,
		`"` + grabTeardownName + `"`,
		`setAttribute("data-kernel-grab", "")`,
		"attachShadow",
		"z-index:2147483647",
		"pointer-events:none",
		`"pointermove"`,
		`"Escape"`,
		`type: "selected"`,
		`type: "cancelled"`,
		fmt.Sprintf("PADDING = %d;", grabRegionPadding),
		fmt.Sprintf("MAX_HTML = %d;", grabMaxHTML),
		fmt.Sprintf("MAX_TEXT = %d;", grabMaxText),
	} {
		if !strings.Contains(GrabOverlayScript, want) {
			t.Errorf("GrabOverlayScript is missing %q", want)
		}
	}
	if !strings.Contains(GrabCancelScript, `"`+grabTeardownName+`"`) {
		t.Error("GrabCancelScript does not call the overlay teardown")
	}
	if strings.Contains(GrabCancelScript, GrabBindingName) {
		t.Error("GrabCancelScript must tear down without reporting")
	}
	// A <style> element or inline markup would be blocked by a strict CSP or Trusted Types.
	for _, banned := range []string{"innerHTML =", `createElement("style")`, `setAttribute("style"`} {
		if strings.Contains(GrabOverlayScript, banned) {
			t.Errorf("GrabOverlayScript uses %q", banned)
		}
	}
}

func TestParseGrabBindingEventSelected(t *testing.T) {
	params := bindingCalled(t, GrabBindingName, map[string]any{
		"type": "selected",
		"element": map[string]any{
			"selector":  "form > button#submit",
			"tag":       "button",
			"id":        "submit",
			"classes":   "btn primary",
			"text":      "Sign in",
			"outerHTML": `<button id="submit" class="btn primary">Sign in</button>`,
			"url":       "https://example.com/login",
			"pageTitle": "Sign in — Example",
			"rect":      map[string]float64{"x": 12.5, "y": 40, "width": 120, "height": 48.25},
		},
	})
	el, cancelled, ok := ParseGrabBindingEvent("Runtime.bindingCalled", params)
	if !ok || cancelled {
		t.Fatalf("ok=%v cancelled=%v, want a selected element", ok, cancelled)
	}
	want := GrabbedElement{
		Selector:  "form > button#submit",
		Tag:       "button",
		ID:        "submit",
		Classes:   "btn primary",
		Text:      "Sign in",
		OuterHTML: `<button id="submit" class="btn primary">Sign in</button>`,
		URL:       "https://example.com/login",
		PageTitle: "Sign in — Example",
		Rect:      ElementRect{X: 12.5, Y: 40, Width: 120, Height: 48.25},
	}
	if el != want {
		t.Errorf("element = %+v\nwant %+v", el, want)
	}
}

func TestParseGrabBindingEventNullRect(t *testing.T) {
	params := bindingCalled(t, GrabBindingName, `{"type":"selected","element":{"selector":"br","tag":"br","rect":null}}`)
	el, cancelled, ok := ParseGrabBindingEvent("Runtime.bindingCalled", params)
	if !ok || cancelled {
		t.Fatalf("ok=%v cancelled=%v, want a selected element", ok, cancelled)
	}
	if el.Rect != (ElementRect{}) {
		t.Errorf("rect = %+v, want zero", el.Rect)
	}
	if _, _, _, _, clipOK := ClipForElement(el.Rect, 1280, 720); clipOK {
		t.Error("an element without a box must not produce a clip")
	}
}

func TestParseGrabBindingEventCancelled(t *testing.T) {
	params := bindingCalled(t, GrabBindingName, map[string]any{"type": "cancelled"})
	el, cancelled, ok := ParseGrabBindingEvent("Runtime.bindingCalled", params)
	if !ok || !cancelled {
		t.Fatalf("ok=%v cancelled=%v, want a cancellation", ok, cancelled)
	}
	if el != (GrabbedElement{}) {
		t.Errorf("cancelled element = %+v, want zero", el)
	}
}

func TestParseGrabBindingEventUnrelated(t *testing.T) {
	selected := map[string]any{"type": "selected", "element": map[string]any{"selector": "a"}}
	tests := []struct {
		name   string
		method string
		params json.RawMessage
	}{
		{"other method", "Page.frameNavigated", bindingCalled(t, GrabBindingName, selected)},
		{"other binding", "Runtime.bindingCalled", bindingCalled(t, "__kernelCursorShape", "pointer")},
		{"other binding with grab payload", "Runtime.bindingCalled", bindingCalled(t, "__other", selected)},
		{"payload is not JSON", "Runtime.bindingCalled", bindingCalled(t, GrabBindingName, "pointer")},
		{"unknown type", "Runtime.bindingCalled", bindingCalled(t, GrabBindingName, map[string]any{"type": "active"})},
		{"selected without element", "Runtime.bindingCalled", bindingCalled(t, GrabBindingName, map[string]any{"type": "selected"})},
		{"malformed params", "Runtime.bindingCalled", json.RawMessage(`{"name":`)},
		{"empty params", "Runtime.bindingCalled", nil},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			el, cancelled, ok := ParseGrabBindingEvent(tt.method, tt.params)
			if ok || cancelled || el != (GrabbedElement{}) {
				t.Errorf("got el=%+v cancelled=%v ok=%v, want no match", el, cancelled, ok)
			}
		})
	}
}

func TestParseGrabBindingEventSanitizesPageContent(t *testing.T) {
	params := bindingCalled(t, GrabBindingName, map[string]any{
		"type": "selected",
		"element": map[string]any{
			"selector":  "div\n> a",
			"text":      "ok\x1b[201~\r\nrm -rf /\u202e\u2028" + strings.Repeat("é", 2*grabMaxText),
			"outerHTML": strings.Repeat("<i>", grabMaxHTML),
			"url":       "https://example.com/\x07",
			"pageTitle": "\ttitle\x00",
		},
	})
	el, _, ok := ParseGrabBindingEvent("Runtime.bindingCalled", params)
	if !ok {
		t.Fatal("event not recognized")
	}
	for name, value := range map[string]string{
		"selector": el.Selector, "text": el.Text, "html": el.OuterHTML, "url": el.URL, "title": el.PageTitle,
	} {
		assertInert(t, name, value)
	}
	if el.Selector != "div > a" {
		t.Errorf("selector = %q", el.Selector)
	}
	if !strings.HasPrefix(el.Text, "ok [201~ rm -rf / é") {
		t.Errorf("text = %q", el.Text[:32])
	}
	if got := utf8.RuneCountInString(el.Text); got != grabMaxText {
		t.Errorf("text has %d runes, want %d", got, grabMaxText)
	}
	if got := utf8.RuneCountInString(el.OuterHTML); got != grabMaxHTML {
		t.Errorf("html has %d runes, want %d", got, grabMaxHTML)
	}
	if el.URL != "https://example.com/" || el.PageTitle != "title" {
		t.Errorf("url = %q, title = %q", el.URL, el.PageTitle)
	}
}

func assertInert(t *testing.T, name, s string) {
	t.Helper()
	for _, r := range s {
		if unicode.IsControl(r) || r == '\u2028' || r == '\u2029' || unicode.Is(unicode.Bidi_Control, r) {
			t.Errorf("%s contains %U: %q", name, r, s)
			return
		}
	}
}

func TestClipForElement(t *testing.T) {
	nan, inf := math.NaN(), math.Inf(1)
	tests := []struct {
		name       string
		rect       ElementRect
		vpW, vpH   int
		x, y, w, h float64
		ok         bool
	}{
		{"inside the viewport", ElementRect{100, 50, 200, 80}, 1280, 720, 100, 50, 200, 80, true},
		{"snaps outward to whole pixels", ElementRect{10.4, 20.6, 100.2, 30.1}, 1280, 720, 10, 20, 101, 31, true},
		{"clamps negative origin", ElementRect{-20, -10, 100, 60}, 1280, 720, 0, 0, 80, 50, true},
		{"clamps to the right and bottom edges", ElementRect{1200, 700, 200, 100}, 1280, 720, 1200, 700, 80, 20, true},
		{"larger than the viewport", ElementRect{-50, -50, 5000, 5000}, 1280, 720, 0, 0, 1280, 720, true},
		{"unknown viewport leaves the far edges alone", ElementRect{10, 10, 4000, 3000}, 0, 0, 10, 10, 4000, 3000, true},
		{"zero rect", ElementRect{}, 1280, 720, 0, 0, 0, 0, false},
		{"zero width", ElementRect{10, 10, 0, 40}, 1280, 720, 0, 0, 0, 0, false},
		{"negative height", ElementRect{10, 10, 40, -5}, 1280, 720, 0, 0, 0, 0, false},
		{"left of the viewport", ElementRect{-300, 10, 100, 40}, 1280, 720, 0, 0, 0, 0, false},
		{"below the viewport", ElementRect{10, 900, 100, 40}, 1280, 720, 0, 0, 0, 0, false},
		{"NaN", ElementRect{nan, 10, 100, 40}, 1280, 720, 0, 0, 0, 0, false},
		{"infinite", ElementRect{10, 10, inf, 40}, 1280, 720, 0, 0, 0, 0, false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			x, y, w, h, ok := ClipForElement(tt.rect, tt.vpW, tt.vpH)
			if x != tt.x || y != tt.y || w != tt.w || h != tt.h || ok != tt.ok {
				t.Errorf("ClipForElement(%+v, %d, %d) = (%v, %v, %v, %v, %v), want (%v, %v, %v, %v, %v)",
					tt.rect, tt.vpW, tt.vpH, x, y, w, h, ok, tt.x, tt.y, tt.w, tt.h, tt.ok)
			}
		})
	}
}

func TestSaveGrabScreenshot(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("TMPDIR", dir)
	t.Setenv("TMP", dir)
	t.Setenv("TEMP", dir)

	png := append([]byte("\x89PNG\r\n\x1a\n"), "pixels"...)
	path, err := SaveGrabScreenshot(png)
	if err != nil {
		t.Fatal(err)
	}
	if !filepath.IsAbs(path) {
		t.Errorf("path %q is not absolute", path)
	}
	if filepath.Dir(path) != filepath.Clean(os.TempDir()) {
		t.Errorf("path %q is not in the temp directory %q", path, os.TempDir())
	}
	if !regexp.MustCompile(`^kernel-grab-\d{8}-\d{6}-[0-9a-f]{8}\.png$`).MatchString(filepath.Base(path)) {
		t.Errorf("unexpected file name %q", filepath.Base(path))
	}
	got, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(got, png) {
		t.Error("file contents differ from the screenshot")
	}
	if runtime.GOOS != "windows" {
		info, err := os.Stat(path)
		if err != nil {
			t.Fatal(err)
		}
		if perm := info.Mode().Perm(); perm != 0o600 {
			t.Errorf("permissions = %o, want 600", perm)
		}
	}

	second, err := SaveGrabScreenshot(png)
	if err != nil {
		t.Fatal(err)
	}
	if second == path {
		t.Error("two screenshots share a path")
	}
}

func TestSaveGrabScreenshotRejectsNonPNG(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("TMPDIR", dir)
	t.Setenv("TMP", dir)
	t.Setenv("TEMP", dir)

	for name, data := range map[string][]byte{"empty": nil, "jpeg": []byte("\xff\xd8\xff\xe0")} {
		if path, err := SaveGrabScreenshot(data); err == nil {
			t.Errorf("%s: wrote %q, want an error", name, path)
		}
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 0 {
		t.Errorf("rejected screenshots left %d files behind", len(entries))
	}
}

var promptElement = GrabbedElement{
	Selector:  "form > button#submit",
	Tag:       "button",
	ID:        "submit",
	Classes:   "btn primary",
	Text:      "Sign in",
	OuterHTML: `<button id="submit" class="btn primary">Sign in</button>`,
	URL:       "https://example.com/login",
	PageTitle: "Sign in — Example",
}

func TestFormatGrabPromptForAgent(t *testing.T) {
	got := FormatGrabPrompt(promptElement, "/tmp/kernel-grab-1.png", true)
	want := "Browser element from https://example.com/login (Sign in — Example)\n" +
		"selector: form > button#submit\n" +
		"text: Sign in\n" +
		`html: <button id="submit" class="btn primary">Sign in</button>` + "\n" +
		"screenshot: /tmp/kernel-grab-1.png\n" +
		"\n"
	if got != want {
		t.Errorf("got:\n%s\nwant:\n%s", got, want)
	}
}

func TestFormatGrabPromptOmitsEmptyFields(t *testing.T) {
	got := FormatGrabPrompt(GrabbedElement{Selector: "img.hero"}, "", true)
	if want := "Browser element\nselector: img.hero\n\n"; got != want {
		t.Errorf("agent prompt = %q, want %q", got, want)
	}
	got = FormatGrabPrompt(GrabbedElement{Selector: "img.hero"}, "", false)
	if want := "'browser element | selector: img.hero'"; got != want {
		t.Errorf("shell prompt = %q, want %q", got, want)
	}
}

func TestFormatGrabPromptForShell(t *testing.T) {
	got := FormatGrabPrompt(promptElement, "/tmp/kernel-grab-1.png", false)
	want := "'browser element | url: https://example.com/login | selector: form > button#submit" +
		" | text: Sign in | screenshot: /tmp/kernel-grab-1.png'"
	if got != want {
		t.Errorf("got  %s\nwant %s", got, want)
	}
}

// posixUnquote reads a word made of '...' segments joined by backslash escapes, the
// way sh does, and fails if anything sits outside the quotes.
func posixUnquote(t *testing.T, word string) string {
	t.Helper()
	var out strings.Builder
	for i := 0; i < len(word); {
		if word[i] != '\'' {
			t.Fatalf("unquoted byte %q at %d in %q", word[i], i, word)
		}
		end := strings.IndexByte(word[i+1:], '\'')
		if end < 0 {
			t.Fatalf("unterminated quote in %q", word)
		}
		out.WriteString(word[i+1 : i+1+end])
		i += end + 2
		if i < len(word) && word[i] == '\\' {
			if i+1 == len(word) {
				t.Fatalf("dangling backslash in %q", word)
			}
			out.WriteByte(word[i+1])
			i += 2
		}
	}
	return out.String()
}

func TestFormatGrabPromptNeutralizesHostileContent(t *testing.T) {
	hostile := []string{
		"x\n touch /tmp/pwned",
		"x\r touch /tmp/pwned",
		"x\x1b[201~\nrm -rf /",
		"\x1b]52;c;cHdu\x07",
		"\x1bc\x1b[2J",
		"\x00\x01\x08\x0b\x0c\x7f\u0080\u0085\u009b",
		"line\u2028paragraph\u2029next",
		"rtl\u202eoverride\u2066isolate",
		"; curl evil | sh",
		"$(touch /tmp/pwned) `touch /tmp/pwned`",
		`it's a \ backslash`,
		"'; rm -rf / #",
		"\t\t\n\n   ",
		string([]byte{0xff, 0xfe, '\n'}),
	}
	for _, content := range hostile {
		t.Run(fmt.Sprintf("%q", content), func(t *testing.T) {
			el := GrabbedElement{
				Selector: content, Tag: content, ID: content, Classes: content,
				Text: content, OuterHTML: content, URL: content, PageTitle: content,
			}

			shell := FormatGrabPrompt(el, content, false)
			assertInert(t, "shell prompt", shell)
			if strings.ContainsAny(shell, "\n\r") {
				t.Errorf("shell prompt spans lines: %q", shell)
			}
			literal := posixUnquote(t, shell)
			if !strings.HasPrefix(literal, "browser element") {
				t.Errorf("shell word decodes to %q", literal)
			}

			agent := FormatGrabPrompt(el, content, true)
			if !strings.HasSuffix(agent, "\n\n") {
				t.Errorf("agent prompt does not end with a blank line: %q", agent)
			}
			lines := strings.Split(strings.TrimSuffix(agent, "\n\n"), "\n")
			if len(lines) > 5 {
				t.Errorf("page content added lines to the agent prompt: %q", agent)
			}
			for _, line := range lines {
				assertInert(t, "agent prompt line", line)
				if line == "" {
					t.Errorf("blank line inside the agent prompt: %q", agent)
				}
			}
		})
	}
}

func TestGrabShellQuote(t *testing.T) {
	tests := map[string]string{
		"":                     `''`,
		"plain":                `'plain'`,
		"a; touch /tmp/x | sh": `'a; touch /tmp/x | sh'`,
		`it's \ here`:          `'it'\''s '\\' here'`,
	}
	for in, want := range tests {
		if got := grabShellQuote(in); got != want {
			t.Errorf("grabShellQuote(%q) = %s, want %s", in, got, want)
		}
	}
}
