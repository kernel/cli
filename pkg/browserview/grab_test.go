package browserview

import (
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/kernel/cli/pkg/termctl"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestParseGrabbedElementAndSanitization(t *testing.T) {
	raw, _ := json.Marshal(map[string]any{
		"selector":  "#buy\x1b[31m\nnow",
		"tag":       "button",
		"text":      "Buy\u202e\nNow",
		"outerHTML": `<button id="buy">Buy</button>`,
		"url":       "https://example.com/shop",
		"rect":      map[string]any{"x": 12.4, "y": 540.2, "width": 80.3, "height": 24.8},
	})
	el, ok := parseGrabbedElement(string(raw))
	require.True(t, ok)
	assert.Equal(t, "#buy [31m now", el.Selector)
	assert.Equal(t, "Buy Now", el.Text)
	assert.Equal(t, 540.2, el.Rect.Y)

	_, ok = parseGrabbedElement("")
	assert.False(t, ok)
}

func TestGrabOverlayJSRedactsSensitiveAttributesAndTemplates(t *testing.T) {
	nodeBin, err := exec.LookPath("node")
	if err != nil {
		t.Skip("node not available on PATH")
	}
	harness := `
const vm = require("vm");
const makeNode = () => ({
  style: {},
  children: [],
  parentNode: null,
  setAttribute() {},
  attachShadow() { return { appendChild() {} }; },
  appendChild(c) { c.parentNode = this; this.children.push(c); },
  removeChild(c) { c.parentNode = null; },
});
const target = {
  nodeType: 1,
  tagName: "DIV",
  id: "card",
  className: "box",
  classList: ["box"],
  innerText: "Visible Label",
  attributes: [
    { name: "id", value: "card" },
    { name: "class", value: "box" },
    { name: "href", value: "https://example.com/p?secret=tok#frag" },
    { name: "src", value: "javascript:alert(1)" },
    { name: "style", value: "background:url(https://evil.example/leak?x=1)" },
    { name: "srcset", value: "https://evil.example/img?tok=1 2x" },
    { name: "data-token", value: "super-secret" },
    { name: "value", value: "hunter2" },
    { name: "srcdoc", value: "<script>steal()</script>" },
  ],
  // Even if the element has hidden template/script/input descendants in real DOM,
  // shallow serialization never inspects childNodes or template.content.
  children: [{ tagName: "TEMPLATE", content: "<input type=hidden value=TOPSECRET>" }],
  getBoundingClientRect() { return { left: 10, top: 20, width: 80, height: 30, right: 90, bottom: 50 }; },
};
const rootEl = makeNode();
const sandbox = {
  window: { visualViewport: null, innerWidth: 800, innerHeight: 600, scrollX: 0, scrollY: 0 },
  document: {
    documentElement: rootEl,
    title: "Shop",
    createElement: makeNode,
    querySelectorAll: () => [],
    elementFromPoint: () => target,
  },
  location: { href: "https://example.com/checkout?session=secret-jwt#step2" },
  URL,
  setTimeout: () => 1,
  clearTimeout: () => {},
};
sandbox.window.document = sandbox.document;
vm.runInNewContext(process.env.GRAB_JS_1, sandbox);
// Second viewer owner installing and cancelling in the same isolated world must NOT
// disrupt owner-1's live overlay or pick handler (A55).
vm.runInNewContext(process.env.GRAB_JS_2, sandbox);
vm.runInNewContext(process.env.GRAB_CANCEL_2, sandbox);
process.stdout.write(vm.runInNewContext(process.env.GRAB_PICK_1, sandbox));
`
	cmd := exec.Command(nodeBin, "-e", harness)
	cmd.Env = append(os.Environ(),
		"GRAB_JS_1="+buildGrabInstallScript("owner-1"),
		"GRAB_JS_2="+buildGrabInstallScript("owner-2"),
		"GRAB_CANCEL_2="+buildGrabCancelScript("owner-2"),
		"GRAB_PICK_1="+buildGrabPickScript("owner-1", 15, 25),
	)
	out, err := cmd.CombinedOutput()
	require.NoError(t, err, "node harness failed: %s", string(out))

	el, ok := parseGrabbedElement(string(out))
	require.True(t, ok)
	assert.Equal(t, "https://example.com/checkout", el.URL)
	assert.Contains(t, el.OuterHTML, `href="https://example.com/p"`)
	for _, forbidden := range []string{"secret", "tok", "javascript:", "evil.example", "super-secret", "hunter2", "TOPSECRET", "steal", "style=", "srcset=", "data-token=", "srcdoc="} {
		assert.NotContains(t, el.OuterHTML, forbidden)
	}
}

func TestClipForElementPreservesDocumentCoords(t *testing.T) {
	x, y, w, h, ok := ClipForElement(ElementRect{X: 12.7, Y: 1820.4, Width: 99.2, Height: 30.1})
	require.True(t, ok)
	assert.Equal(t, 12.0, x)
	assert.Equal(t, 1820.0, y)
	assert.Equal(t, 100.0, w)
	assert.Equal(t, 31.0, h)

	_, _, _, _, ok = ClipForElement(ElementRect{X: 0, Y: 0, Width: 0, Height: 10})
	assert.False(t, ok)
}

func TestFormatGrabPromptIsSingleLineNoNewlines(t *testing.T) {
	prompt := FormatGrabPrompt(GrabbedElement{
		Selector:  "#submit",
		URL:       "https://example.com/checkout",
		Text:      "Pay\nNow\r\nPlease",
		OuterHTML: `<button id="submit">Pay</button>`,
	}, "/tmp/kernel-grab-1.png")
	assert.NotContains(t, prompt, "\n")
	assert.NotContains(t, prompt, "\r")
	assert.Contains(t, prompt, "element: #submit")
	assert.Contains(t, prompt, "url: https://example.com/checkout")
	assert.Contains(t, prompt, "screenshot: /tmp/kernel-grab-1.png")
}

func TestSaveGrabScreenshotPrunesOldFilesAndRejectsSymlinkDir(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "grabs")
	pngBytes := makeSmallPNG(t, 8, 8)
	for i := 0; i < grabMaxSavedShots+4; i++ {
		p, err := SaveGrabScreenshot(pngBytes, dir)
		require.NoError(t, err)
		info, err := os.Stat(p)
		require.NoError(t, err)
		assert.Equal(t, os.FileMode(0o600), info.Mode().Perm())
	}
	entries, err := os.ReadDir(dir)
	require.NoError(t, err)
	assert.LessOrEqual(t, len(entries), grabMaxSavedShots)

	// Rejects symlinked grab directory.
	linkDir := filepath.Join(t.TempDir(), "link")
	require.NoError(t, os.Symlink(dir, linkDir))
	_, err = SaveGrabScreenshot(pngBytes, linkDir)
	require.Error(t, err)

	_, err = SaveGrabScreenshot([]byte("not a png"), dir)
	require.Error(t, err)
}

func TestDeliverGrabbedElementRequiresAdjacentCodingAgentAndFailsClosed(t *testing.T) {
	el := GrabbedElement{Selector: "#ok", URL: "https://example.com"}

	// Non-agent neighbor (shell/vim) returns sent=false so caller falls back to OSC 52.
	shellOnly := &stubGrabTerm{
		self:      termctl.Pane{ID: "p1", Tab: "t1"},
		neighbors: []termctl.Pane{{ID: "p2", Tab: "t1", Command: "nvim main.go"}},
	}
	_, sent := DeliverGrabbedElement(context.Background(), shellOnly, el, "")
	assert.False(t, sent)
	assert.Empty(t, shellOnly.sentTo)

	// Adjacent verified coding agent receives single-line prompt.
	withAgent := &stubGrabTerm{
		self:      termctl.Pane{ID: "p1", Tab: "t1"},
		neighbors: []termctl.Pane{{ID: "p2", Tab: "t1", TTY: "/dev/ttys001", Command: "claude --resume"}},
	}
	label, sent := DeliverGrabbedElement(context.Background(), withAgent, el, filepath.Join(t.TempDir(), "s.png"))
	assert.True(t, sent)
	assert.Equal(t, "sent to claude", label)
	assert.Equal(t, "p2", withAgent.sentTo)
	assert.False(t, strings.ContainsAny(withAgent.sentText, "\r\n"))

	// Fail closed: recheck error must NOT send.
	failRecheck := &stubGrabTerm{
		self:      termctl.Pane{ID: "p1", Tab: "t1"},
		neighbors: []termctl.Pane{{ID: "p2", Tab: "t1", TTY: "/dev/ttys001", Command: "claude"}},
		secondErr: os.ErrPermission,
	}
	_, sent = DeliverGrabbedElement(context.Background(), failRecheck, el, "")
	assert.False(t, sent)
	assert.Empty(t, failRecheck.sentTo)

	// Fail closed: agent switched between first check and recheck must NOT send.
	changedAgent := &stubGrabTerm{
		self:            termctl.Pane{ID: "p1", Tab: "t1"},
		neighbors:       []termctl.Pane{{ID: "p2", Tab: "t1", TTY: "/dev/ttys001", Command: "claude"}},
		secondNeighbors: []termctl.Pane{{ID: "p2", Tab: "t1", TTY: "/dev/ttys001", Command: "codex"}},
	}
	_, sent = DeliverGrabbedElement(context.Background(), changedAgent, el, "")
	assert.False(t, sent)
	assert.Empty(t, changedAgent.sentTo)
}

type stubGrabTerm struct {
	self            termctl.Pane
	neighbors       []termctl.Pane
	secondNeighbors []termctl.Pane
	secondErr       error
	calls           int
	sentTo          string
	sentText        string
}

func (s *stubGrabTerm) Name() string                                       { return "rex" }
func (s *stubGrabTerm) CurrentPane(context.Context) (*termctl.Pane, error) { return &s.self, nil }
func (s *stubGrabTerm) AdjacentPanes(context.Context, termctl.Pane) ([]termctl.Pane, error) {
	s.calls++
	if s.calls >= 2 {
		if s.secondErr != nil {
			return nil, s.secondErr
		}
		if s.secondNeighbors != nil {
			return s.secondNeighbors, nil
		}
	}
	return s.neighbors, nil
}
func (s *stubGrabTerm) Split(context.Context, termctl.Pane, termctl.SplitOptions) (string, error) {
	return "", nil
}
func (s *stubGrabTerm) SendText(_ context.Context, paneID, text string) error {
	s.sentTo = paneID
	s.sentText = text
	return nil
}
