package browserview

import (
	"bytes"
	"context"
	_ "embed"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"
	"unicode"

	"github.com/kernel/cli/pkg/termctl"
)

const (
	grabMaxSavedShots = 10
	grabMaxHTML       = 2048
	grabMaxText       = 512
	grabMaxSelector   = 512
	grabMaxURL        = 2048
	grabMaxLabel      = 256
)

//go:embed grab_overlay.js
var grabOverlayScript string

func buildGrabInstallScript(ownerID string) string {
	return fmt.Sprintf("(%s)(%q)", strings.TrimSpace(grabOverlayScript), ownerID)
}

func buildGrabCancelScript(ownerID string) string {
	return fmt.Sprintf(`(() => { const o = window.__kernelGrabOwners && window.__kernelGrabOwners[%q]; if (o && typeof o.teardown === "function") { try { o.teardown(); } catch (_) {} } for (const el of Array.from(document.querySelectorAll('[data-kernel-grab-owner="%s"]'))) { if (el.parentNode) el.parentNode.removeChild(el); } })()`, ownerID, ownerID)
}

func buildGrabHoverScript(ownerID string, x, y float64) string {
	return fmt.Sprintf(`(() => { const o = window.__kernelGrabOwners && window.__kernelGrabOwners[%q]; if (o && typeof o.hover === "function") { o.hover(%.2f, %.2f); } })()`, ownerID, x, y)
}

func buildGrabPickScript(ownerID string, x, y float64) string {
	return fmt.Sprintf(`(() => { const o = window.__kernelGrabOwners && window.__kernelGrabOwners[%q]; return o && typeof o.pick === "function" ? o.pick(%.2f, %.2f) : ""; })()`, ownerID, x, y)
}

// ElementRect is a document-coordinate bounding box ready for Page.captureScreenshot({clip}).
type ElementRect struct {
	X      float64 `json:"x"`
	Y      float64 `json:"y"`
	Width  float64 `json:"width"`
	Height float64 `json:"height"`
}

// GrabbedElement describes the DOM element selected via Ctrl+] g.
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

func parseGrabbedElement(raw string) (GrabbedElement, bool) {
	if strings.TrimSpace(raw) == "" {
		return GrabbedElement{}, false
	}
	var e GrabbedElement
	if err := json.Unmarshal([]byte(raw), &e); err != nil || e.Selector == "" {
		return GrabbedElement{}, false
	}
	e.Selector = grabCleanText(e.Selector, grabMaxSelector)
	e.Tag = grabCleanText(e.Tag, 64)
	e.ID = grabCleanText(e.ID, grabMaxLabel)
	e.Classes = grabCleanText(e.Classes, grabMaxLabel)
	e.Text = grabCleanText(e.Text, grabMaxText)
	e.OuterHTML = grabCleanText(e.OuterHTML, grabMaxHTML)
	e.URL = grabCleanText(e.URL, grabMaxURL)
	e.PageTitle = grabCleanText(e.PageTitle, grabMaxLabel)
	return e, true
}

// ClipForElement validates and snaps a document-coordinate ElementRect for Page.captureScreenshot.
func ClipForElement(rect ElementRect) (x, y, w, h float64, ok bool) {
	for _, v := range []float64{rect.X, rect.Y, rect.Width, rect.Height} {
		if math.IsNaN(v) || math.IsInf(v, 0) {
			return 0, 0, 0, 0, false
		}
	}
	if rect.Width < 1 || rect.Height < 1 {
		return 0, 0, 0, 0, false
	}
	x = math.Floor(math.Max(0, rect.X))
	y = math.Floor(math.Max(0, rect.Y))
	w = math.Ceil(rect.Width)
	h = math.Ceil(rect.Height)
	if w < 1 || h < 1 {
		return 0, 0, 0, 0, false
	}
	return x, y, w, h, true
}

var pngMagic = []byte{0x89, 'P', 'N', 'G', '\r', '\n', 0x1a, '\n'}

// defaultGrabDir returns a user-private cache directory (~/.cache/kernel/grabs on Linux,
// ~/Library/Caches/kernel/grabs on macOS) rather than a predictable shared /tmp path.
func defaultGrabDir() (string, error) {
	cacheDir, err := os.UserCacheDir()
	if err != nil || cacheDir == "" {
		return "", fmt.Errorf("resolve user cache dir: %w", err)
	}
	return filepath.Join(cacheDir, "kernel", "grabs"), nil
}

// SaveGrabScreenshot writes a cropped PNG into dir (default user-private cache dir),
// verifying the directory is not a symlink and has private 0700 permissions before
// creating an exclusive 0600 file and pruning older screenshots beyond grabMaxSavedShots.
func SaveGrabScreenshot(pngBytes []byte, dir string) (string, error) {
	if len(pngBytes) < len(pngMagic) || !bytes.Equal(pngBytes[:len(pngMagic)], pngMagic) {
		return "", errors.New("invalid PNG screenshot payload")
	}
	if dir == "" {
		var err error
		dir, err = defaultGrabDir()
		if err != nil {
			return "", err
		}
	}
	if err := ensurePrivateGrabDir(dir); err != nil {
		return "", err
	}
	f, err := os.CreateTemp(dir, "kernel-grab-*.png")
	if err != nil {
		return "", err
	}
	path := f.Name()
	_ = f.Chmod(0o600)
	if _, err := f.Write(pngBytes); err != nil {
		_ = f.Close()
		_ = os.Remove(path)
		return "", err
	}
	if err := f.Close(); err != nil {
		_ = os.Remove(path)
		return "", err
	}
	pruneOldGrabScreenshots(dir, filepath.Base(path), grabMaxSavedShots)
	return path, nil
}

func ensurePrivateGrabDir(dir string) error {
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	info, err := os.Lstat(dir)
	if err != nil {
		return err
	}
	if info.Mode()&os.ModeSymlink != 0 || !info.IsDir() {
		return fmt.Errorf("grab directory %s must be a real directory", dir)
	}
	if err := verifyDirOwnership(info); err != nil {
		return err
	}
	if info.Mode().Perm()&0o077 != 0 {
		if err := os.Chmod(dir, 0o700); err != nil {
			return fmt.Errorf("tighten grab directory permissions: %w", err)
		}
	}
	return nil
}

func pruneOldGrabScreenshots(dir, keepName string, keep int) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return
	}
	type fileAge struct {
		name  string
		mtime time.Time
	}
	var matches []fileAge
	for _, e := range entries {
		if e.IsDir() || e.Name() == keepName || !strings.HasPrefix(e.Name(), "kernel-grab-") || !strings.HasSuffix(e.Name(), ".png") {
			continue
		}
		if info, ierr := e.Info(); ierr == nil && info.Mode().IsRegular() {
			matches = append(matches, fileAge{name: e.Name(), mtime: info.ModTime()})
		}
	}
	limit := keep - 1
	if limit < 0 || len(matches) <= limit {
		return
	}
	sort.Slice(matches, func(i, j int) bool { return matches[i].mtime.Before(matches[j].mtime) })
	for _, old := range matches[:len(matches)-limit] {
		_ = os.Remove(filepath.Join(dir, old.name))
	}
}

// FormatGrabPrompt builds a single-line prompt describing the grabbed element and optional
// screenshot path. Single-line output with zero CR/LF ensures pasting can never execute a
// command even if the target pane changed right before delivery.
func FormatGrabPrompt(el GrabbedElement, screenshotPath string) string {
	parts := make([]string, 0, 5)
	if sel := grabCleanText(el.Selector, grabMaxSelector); sel != "" {
		parts = append(parts, "element: "+sel)
	}
	if u := grabCleanText(el.URL, grabMaxURL); u != "" {
		parts = append(parts, "url: "+u)
	}
	if txt := grabCleanText(el.Text, 160); txt != "" {
		parts = append(parts, fmt.Sprintf("text: %q", txt))
	} else if html := grabCleanText(el.OuterHTML, 240); html != "" {
		parts = append(parts, "html: "+html)
	}
	if shot := grabCleanText(screenshotPath, grabMaxURL); shot != "" {
		parts = append(parts, "screenshot: "+shot)
	}
	return strings.Join(parts, " | ")
}

// DeliverGrabbedElement sends a grabbed element only to a verified coding agent running
// in an adjacent pane of the same tab. Fails closed on any re-verification error, tab/TTY
// change, agent mismatch, or stale document check at the SendText boundary.
func DeliverGrabbedElement(ctx context.Context, term termctl.Terminal, el GrabbedElement, screenshotPath string, stillValid ...func() bool) (label string, sent bool) {
	checkValid := func() bool {
		if ctx.Err() != nil {
			return false
		}
		for _, fn := range stillValid {
			if fn != nil && !fn() {
				return false
			}
		}
		return true
	}
	if term == nil || !checkValid() {
		return "", false
	}
	self, err := term.CurrentPane(ctx)
	if err != nil || self == nil {
		return "", false
	}
	neighbors, err := term.AdjacentPanes(ctx, *self)
	if err != nil || len(neighbors) == 0 {
		return "", false
	}
	target, agentName := termctl.PickAdjacentAgentPane(*self, neighbors)
	if target == nil || agentName == "" {
		return "", false
	}
	// Fail closed: re-verify the exact same pane, tab, TTY, and coding agent right before paste.
	fresh, ferr := term.AdjacentPanes(ctx, *self)
	if ferr != nil {
		return "", false
	}
	verified := false
	for _, p := range fresh {
		if p.ID == target.ID &&
			p.Tab == target.Tab &&
			p.TTY == target.TTY &&
			termctl.DetectCodingAgent(p.Command) == agentName {
			verified = true
			break
		}
	}
	if !verified || !checkValid() {
		return "", false
	}
	prompt := FormatGrabPrompt(el, screenshotPath)
	if prompt == "" || !checkValid() {
		return "", false
	}
	if err := term.SendText(ctx, target.ID, prompt); err != nil {
		return "", false
	}
	return "sent to " + agentName, true
}

func grabCleanText(s string, maxRunes int) string {
	s = strings.Map(func(r rune) rune {
		if unicode.IsControl(r) || unicode.Is(unicode.Bidi_Control, r) {
			return ' '
		}
		return r
	}, s)
	return strings.TrimSpace(truncateRunes(strings.Join(strings.Fields(s), " "), maxRunes))
}
