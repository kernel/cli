package browserview

import (
	"bytes"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"
)

// CDP Input.dispatch* modifier bitmask values.
const (
	CDPModAlt   = 1
	CDPModCtrl  = 2
	CDPModMeta  = 4
	CDPModShift = 8
)

const commandPrefixByte = 0x1d // Ctrl+]

type InputEventKind int

const (
	EventKey InputEventKind = iota
	EventMouse
	EventPaste
	EventFocus
	EventCommand
	EventResize
)

type InputEvent struct {
	Kind      InputEventKind
	StartedAt time.Time

	// Key fields
	Key                   string
	Code                  string
	Text                  string
	WindowsVirtualKeyCode int
	Modifiers             int
	KeyEventType          string // "keyDown", "keyUp", "rawKeyDown"

	// Mouse fields
	MouseAction string // "mousePressed", "mouseReleased", "mouseMoved", "mouseWheel"
	MouseButton string // "left", "middle", "right", "none"
	X           int
	Y           int
	IsPixels    bool
	DeltaX      float64
	DeltaY      float64

	// Paste / Focus / Command / In-band Resize
	PasteText  string
	Focused    bool
	Command    byte
	ResizeSize TermSize
}

// InputParser incrementally decodes raw terminal stdin bytes (SGR mouse,
// Kitty keyboard, legacy VT keys, bracketed paste, focus, and Ctrl+] commands).
type InputParser struct {
	pixelMouse    bool
	buf           []byte
	bufStartAt    time.Time
	inPaste       bool
	pasteStartAt  time.Time
	pasteBuf      bytes.Buffer
	awaitCommand  bool
	pressedButton string
}

func NewInputParser(pixelMouse bool) *InputParser {
	return &InputParser{
		pixelMouse:    pixelMouse,
		pressedButton: "none",
	}
}

// Feed appends raw stdin bytes and returns all complete InputEvents parsed so far.
// If flushLoneEsc is true, a trailing lone ESC byte is emitted as an Escape key.
func (p *InputParser) Feed(data []byte, flushLoneEsc bool) []InputEvent {
	return p.FeedAt(data, time.Time{}, flushLoneEsc)
}

// FeedAt appends raw stdin bytes stamped with their arrival time and returns all
// complete InputEvents parsed so far, preserving each logical event's start timestamp
// even when multi-byte sequences or bracketed pastes span multiple reads.
func (p *InputParser) FeedAt(data []byte, at time.Time, flushLoneEsc bool) []InputEvent {
	hadBuffered := len(p.buf) > 0
	p.buf = append(p.buf, data...)
	if !hadBuffered && len(p.buf) > 0 {
		p.bufStartAt = at
	}
	var events []InputEvent

	eventStart := func() time.Time {
		if !p.bufStartAt.IsZero() {
			return p.bufStartAt
		}
		return at
	}
	advance := func(n int) {
		p.buf = p.buf[n:]
		if len(p.buf) == 0 {
			p.bufStartAt = time.Time{}
		} else {
			p.bufStartAt = at
		}
	}

	for len(p.buf) > 0 {
		if p.inPaste {
			endIdx := bytes.Index(p.buf, []byte("\x1b[201~"))
			if endIdx >= 0 {
				p.pasteBuf.Write(p.buf[:endIdx])
				advance(endIdx + 6)
				p.inPaste = false
				started := p.pasteStartAt
				p.pasteStartAt = time.Time{}
				events = append(events, InputEvent{
					Kind:      EventPaste,
					StartedAt: started,
					PasteText: p.pasteBuf.String(),
				})
				p.pasteBuf.Reset()
				continue
			}
			if len(p.buf) > 5 {
				p.pasteBuf.Write(p.buf[:len(p.buf)-5])
				p.buf = p.buf[len(p.buf)-5:]
			}
			break
		}

		if p.buf[0] == 0x1b {
			if len(p.buf) == 1 {
				if flushLoneEsc {
					started := eventStart()
					advance(1)
					p.awaitCommand = false
					ev := makeSpecialKey("Escape", "Escape", 27, 0, "rawKeyDown")
					ev.StartedAt = started
					events = append(events, ev)
				}
				break
			}
			started := eventStart()
			consumed, ev, moreNeeded := p.parseEscape(p.buf, started)
			if moreNeeded {
				break
			}
			advance(consumed)
			if ev != nil {
				ev.StartedAt = started
				if p.handleCommandIntercept(ev, &events) {
					continue
				}
				events = append(events, *ev)
			}
			continue
		}

		// Plain byte or UTF-8 rune.
		b := p.buf[0]
		if b == commandPrefixByte {
			started := eventStart()
			advance(1)
			if p.awaitCommand {
				p.awaitCommand = false
				ev := makeCtrlKey(']')
				ev.StartedAt = started
				events = append(events, ev)
			} else {
				p.awaitCommand = true
			}
			continue
		}

		if b < 0x20 || b == 0x7f {
			started := eventStart()
			advance(1)
			ev := parseControlByte(b)
			ev.StartedAt = started
			if p.handleCommandIntercept(&ev, &events) {
				continue
			}
			events = append(events, ev)
			continue
		}

		if !utf8.FullRune(p.buf) {
			if len(p.buf) >= 4 {
				advance(1)
				continue
			}
			break
		}
		started := eventStart()
		r, size := utf8.DecodeRune(p.buf)
		advance(size)
		if p.awaitCommand {
			p.awaitCommand = false
			if r < 128 {
				events = append(events, InputEvent{Kind: EventCommand, StartedAt: started, Command: byte(r)})
				continue
			}
		}
		ev := makeRuneKey(r, 0, "keyDown")
		ev.StartedAt = started
		events = append(events, ev)
	}

	return events
}

// HasPendingEscape reports whether a lone leading ESC byte is buffered awaiting possible continuation bytes.
func (p *InputParser) HasPendingEscape() bool {
	return !p.inPaste && len(p.buf) == 1 && p.buf[0] == 0x1b
}

// PendingEscapeAt returns the arrival timestamp of the buffered lone ESC byte, or zero if none.
func (p *InputParser) PendingEscapeAt() time.Time {
	if !p.HasPendingEscape() {
		return time.Time{}
	}
	return p.bufStartAt
}

// FlushPendingEscape flushes a buffered lone ESC byte as a standalone Escape key event.
func (p *InputParser) FlushPendingEscape() []InputEvent {
	if !p.HasPendingEscape() {
		return nil
	}
	started := p.bufStartAt
	p.buf = p.buf[:0]
	p.bufStartAt = time.Time{}
	p.awaitCommand = false
	ev := makeSpecialKey("Escape", "Escape", 27, 0, "rawKeyDown")
	ev.StartedAt = started
	return []InputEvent{ev}
}

// AwaitingCommand reports whether Ctrl+] was just pressed and the next key is a local command.
func (p *InputParser) AwaitingCommand() bool {
	return p.awaitCommand
}

func (p *InputParser) handleCommandIntercept(ev *InputEvent, events *[]InputEvent) bool {
	if ev.Kind != EventKey {
		return false
	}
	// Detect Ctrl+] arriving via Kitty keyboard protocol (keycode 93 with Ctrl).
	if ev.Key == "]" && ev.Modifiers == CDPModCtrl && ev.KeyEventType != "keyUp" {
		if p.awaitCommand {
			p.awaitCommand = false
			return false
		}
		p.awaitCommand = true
		return true
	}
	if !p.awaitCommand {
		return false
	}
	if ev.KeyEventType == "keyUp" {
		return true
	}
	p.awaitCommand = false
	if len(ev.Key) == 1 {
		*events = append(*events, InputEvent{Kind: EventCommand, Command: ev.Key[0]})
		return true
	}
	return false
}

func (p *InputParser) parseEscape(buf []byte, started time.Time) (consumed int, ev *InputEvent, moreNeeded bool) {
	if len(buf) < 2 {
		return 0, nil, true
	}
	switch buf[1] {
	case '[':
		return p.parseCSI(buf, started)
	case 'O':
		if len(buf) < 3 {
			return 0, nil, true
		}
		k := parseSS3(buf[2])
		return 3, k, false
	default:
		// Alt+<char>
		r, size := utf8.DecodeRune(buf[1:])
		if !utf8.FullRune(buf[1:]) {
			return 0, nil, true
		}
		ke := makeRuneKey(r, CDPModAlt, "keyDown")
		return 1 + size, &ke, false
	}
}

func (p *InputParser) parseCSI(buf []byte, started time.Time) (consumed int, ev *InputEvent, moreNeeded bool) {
	// CSI is ESC [ <params/intermediates 0x20..0x3f> <final 0x40..0x7e>
	i := 2
	for i < len(buf) {
		b := buf[i]
		if b >= 0x40 && b <= 0x7e {
			final := b
			params := string(buf[2:i])
			consumed = i + 1

			if final == '~' && params == "200" {
				p.inPaste = true
				p.pasteStartAt = started
				p.pasteBuf.Reset()
				return consumed, nil, false
			}
			if final == 'I' && params == "" {
				return consumed, &InputEvent{Kind: EventFocus, Focused: true}, false
			}
			if final == 'O' && params == "" {
				return consumed, &InputEvent{Kind: EventFocus, Focused: false}, false
			}
			if final == 't' && strings.HasPrefix(params, "48;") {
				if sz, ok := ParseInBandResize(params); ok {
					return consumed, &InputEvent{Kind: EventResize, ResizeSize: sz}, false
				}
				return consumed, nil, false
			}
			if (final == 'M' || final == 'm') && strings.HasPrefix(params, "<") {
				return consumed, p.parseSGRMouse(params[1:], final == 'M'), false
			}
			if final == 'u' {
				return consumed, parseKittyKey(params), false
			}
			return consumed, parseLegacyCSI(params, final), false
		}
		if b < 0x20 || b > 0x3f {
			return i + 1, nil, false
		}
		i++
		if i > 64 {
			return i, nil, false
		}
	}
	return 0, nil, true
}

func (p *InputParser) parseSGRMouse(params string, pressed bool) *InputEvent {
	parts := strings.Split(params, ";")
	if len(parts) != 3 {
		return nil
	}
	cb, err1 := strconv.Atoi(parts[0])
	cx, err2 := strconv.Atoi(parts[1])
	cy, err3 := strconv.Atoi(parts[2])
	if err1 != nil || err2 != nil || err3 != nil {
		return nil
	}

	mods := 0
	if cb&4 != 0 {
		mods |= CDPModShift
	}
	if cb&8 != 0 {
		mods |= CDPModAlt
	}
	if cb&16 != 0 {
		mods |= CDPModCtrl
	}

	ev := &InputEvent{
		Kind:      EventMouse,
		X:         cx,
		Y:         cy,
		IsPixels:  p.pixelMouse,
		Modifiers: mods,
	}

	if cb&64 != 0 {
		ev.MouseAction = "mouseWheel"
		ev.MouseButton = "none"
		switch cb & 3 {
		case 0:
			ev.DeltaY = -120
		case 1:
			ev.DeltaY = 120
		case 2:
			ev.DeltaX = -120
		case 3:
			ev.DeltaX = 120
		}
		return ev
	}

	btnCode := cb & 3
	button := "none"
	switch btnCode {
	case 0:
		button = "left"
	case 1:
		button = "middle"
	case 2:
		button = "right"
	}

	if cb&32 != 0 {
		ev.MouseAction = "mouseMoved"
		if button == "none" {
			ev.MouseButton = p.pressedButton
		} else {
			ev.MouseButton = button
		}
		return ev
	}

	if pressed {
		ev.MouseAction = "mousePressed"
		ev.MouseButton = button
		p.pressedButton = button
	} else {
		ev.MouseAction = "mouseReleased"
		ev.MouseButton = button
		p.pressedButton = "none"
	}
	return ev
}

func parseKittyKey(params string) *InputEvent {
	fields := strings.Split(params, ";")
	if len(fields) == 0 || fields[0] == "" {
		return nil
	}
	keyParts := strings.Split(fields[0], ":")
	codepoint, err := strconv.Atoi(keyParts[0])
	if err != nil || codepoint <= 0 {
		return nil
	}
	shifted := 0
	if len(keyParts) >= 2 && keyParts[1] != "" {
		shifted, _ = strconv.Atoi(keyParts[1])
	}

	mods, evType := parseKittyModAndType(fields, "keyDown")

	switch codepoint {
	case 13:
		k := makeSpecialKey("Enter", "Enter", 13, mods, evType)
		if evType != "keyUp" && mods == 0 {
			k.Text = "\r"
		}
		return &k
	case 9:
		k := makeSpecialKey("Tab", "Tab", 9, mods, evType)
		return &k
	case 27:
		k := makeSpecialKey("Escape", "Escape", 27, mods, evType)
		return &k
	case 127, 8:
		k := makeSpecialKey("Backspace", "Backspace", 8, mods, evType)
		return &k
	case 57350:
		k := makeSpecialKey("Escape", "Escape", 27, mods, evType)
		return &k
	case 57351:
		k := makeSpecialKey("Enter", "Enter", 13, mods, evType)
		return &k
	case 57352:
		k := makeSpecialKey("Tab", "Tab", 9, mods, evType)
		return &k
	case 57353:
		k := makeSpecialKey("Backspace", "Backspace", 8, mods, evType)
		return &k
	case 57354:
		k := makeSpecialKey("Insert", "Insert", 45, mods, evType)
		return &k
	case 57355:
		k := makeSpecialKey("Delete", "Delete", 46, mods, evType)
		return &k
	case 57356:
		k := makeSpecialKey("ArrowLeft", "ArrowLeft", 37, mods, evType)
		return &k
	case 57357:
		k := makeSpecialKey("ArrowRight", "ArrowRight", 39, mods, evType)
		return &k
	case 57358:
		k := makeSpecialKey("ArrowUp", "ArrowUp", 38, mods, evType)
		return &k
	case 57359:
		k := makeSpecialKey("ArrowDown", "ArrowDown", 40, mods, evType)
		return &k
	case 57360:
		k := makeSpecialKey("PageUp", "PageUp", 33, mods, evType)
		return &k
	case 57361:
		k := makeSpecialKey("PageDown", "PageDown", 34, mods, evType)
		return &k
	case 57362:
		k := makeSpecialKey("Home", "Home", 36, mods, evType)
		return &k
	case 57363:
		k := makeSpecialKey("End", "End", 35, mods, evType)
		return &k
	}

	// Ignore standalone modifier key presses (57441..57454).
	if codepoint >= 57441 && codepoint <= 57454 {
		return nil
	}

	r := rune(codepoint)
	if mods&CDPModShift != 0 && shifted > 0 {
		r = rune(shifted)
	}
	k := makeRuneKey(r, mods, evType)
	return &k
}

func parseKittyModAndType(fields []string, defaultDown string) (mods int, evType string) {
	evType = defaultDown
	if len(fields) < 2 || fields[1] == "" {
		return 0, evType
	}
	modParts := strings.Split(fields[1], ":")
	if m, err := strconv.Atoi(modParts[0]); err == nil && m > 0 {
		mods = kittyModsToCDP(m - 1)
	}
	if len(modParts) >= 2 {
		switch modParts[1] {
		case "3":
			evType = "keyUp"
		case "2", "1":
			evType = defaultDown
		}
	}
	return mods, evType
}

func kittyModsToCDP(bits int) int {
	out := 0
	if bits&1 != 0 {
		out |= CDPModShift
	}
	if bits&2 != 0 {
		out |= CDPModAlt
	}
	if bits&4 != 0 {
		out |= CDPModCtrl
	}
	if bits&8 != 0 {
		out |= CDPModMeta
	}
	return out
}

func parseLegacyCSI(params string, final byte) *InputEvent {
	mods := 0
	evType := "rawKeyDown"
	code := 0
	if params != "" {
		parts := strings.Split(params, ";")
		code, _ = strconv.Atoi(strings.Split(parts[0], ":")[0])
		mods, evType = parseKittyModAndType(parts, "rawKeyDown")
	}

	switch final {
	case 'A':
		k := makeSpecialKey("ArrowUp", "ArrowUp", 38, mods, evType)
		return &k
	case 'B':
		k := makeSpecialKey("ArrowDown", "ArrowDown", 40, mods, evType)
		return &k
	case 'C':
		k := makeSpecialKey("ArrowRight", "ArrowRight", 39, mods, evType)
		return &k
	case 'D':
		k := makeSpecialKey("ArrowLeft", "ArrowLeft", 37, mods, evType)
		return &k
	case 'H':
		k := makeSpecialKey("Home", "Home", 36, mods, evType)
		return &k
	case 'F':
		k := makeSpecialKey("End", "End", 35, mods, evType)
		return &k
	case 'Z':
		k := makeSpecialKey("Tab", "Tab", 9, mods|CDPModShift, evType)
		return &k
	case '~':
		switch code {
		case 1, 7:
			k := makeSpecialKey("Home", "Home", 36, mods, evType)
			return &k
		case 2:
			k := makeSpecialKey("Insert", "Insert", 45, mods, evType)
			return &k
		case 3:
			k := makeSpecialKey("Delete", "Delete", 46, mods, evType)
			return &k
		case 4, 8:
			k := makeSpecialKey("End", "End", 35, mods, evType)
			return &k
		case 5:
			k := makeSpecialKey("PageUp", "PageUp", 33, mods, evType)
			return &k
		case 6:
			k := makeSpecialKey("PageDown", "PageDown", 34, mods, evType)
			return &k
		}
	}
	return nil
}

func parseSS3(b byte) *InputEvent {
	switch b {
	case 'A':
		k := makeSpecialKey("ArrowUp", "ArrowUp", 38, 0, "rawKeyDown")
		return &k
	case 'B':
		k := makeSpecialKey("ArrowDown", "ArrowDown", 40, 0, "rawKeyDown")
		return &k
	case 'C':
		k := makeSpecialKey("ArrowRight", "ArrowRight", 39, 0, "rawKeyDown")
		return &k
	case 'D':
		k := makeSpecialKey("ArrowLeft", "ArrowLeft", 37, 0, "rawKeyDown")
		return &k
	case 'H':
		k := makeSpecialKey("Home", "Home", 36, 0, "rawKeyDown")
		return &k
	case 'F':
		k := makeSpecialKey("End", "End", 35, 0, "rawKeyDown")
		return &k
	}
	return nil
}

func parseControlByte(b byte) InputEvent {
	switch b {
	case '\r', '\n':
		k := makeSpecialKey("Enter", "Enter", 13, 0, "keyDown")
		k.Text = "\r"
		return k
	case '\t':
		return makeSpecialKey("Tab", "Tab", 9, 0, "rawKeyDown")
	case 0x7f, 0x08:
		return makeSpecialKey("Backspace", "Backspace", 8, 0, "rawKeyDown")
	default:
		// Ctrl+A (1) .. Ctrl+Z (26)
		if b >= 1 && b <= 26 {
			return makeCtrlKey(rune('a' + b - 1))
		}
		return makeSpecialKey("Unidentified", "", int(b), CDPModCtrl, "rawKeyDown")
	}
}

func makeCtrlKey(ch rune) InputEvent {
	vk := int(ch)
	if ch >= 'a' && ch <= 'z' {
		vk = int(ch - 'a' + 'A')
	}
	return InputEvent{
		Kind:                  EventKey,
		Key:                   string(ch),
		Code:                  keyCodeForRune(ch),
		WindowsVirtualKeyCode: vk,
		Modifiers:             CDPModCtrl,
		KeyEventType:          "rawKeyDown",
	}
}

func makeSpecialKey(key, code string, vk, mods int, evType string) InputEvent {
	return InputEvent{
		Kind:                  EventKey,
		Key:                   key,
		Code:                  code,
		WindowsVirtualKeyCode: vk,
		Modifiers:             mods,
		KeyEventType:          evType,
	}
}

func makeRuneKey(r rune, mods int, evType string) InputEvent {
	s := string(r)
	text := s
	if evType == "keyUp" || mods&(CDPModCtrl|CDPModAlt|CDPModMeta) != 0 {
		text = ""
		if evType == "keyDown" {
			evType = "rawKeyDown"
		}
	}
	return InputEvent{
		Kind:                  EventKey,
		Key:                   s,
		Code:                  keyCodeForRune(r),
		Text:                  text,
		WindowsVirtualKeyCode: vkForRune(r),
		Modifiers:             mods,
		KeyEventType:          evType,
	}
}

func keyCodeForRune(r rune) string {
	if r >= 'a' && r <= 'z' {
		return "Key" + string(r-'a'+'A')
	}
	if r >= 'A' && r <= 'Z' {
		return "Key" + string(r)
	}
	if r >= '0' && r <= '9' {
		return "Digit" + string(r)
	}
	if r == ' ' {
		return "Space"
	}
	return ""
}

func vkForRune(r rune) int {
	if r >= 'a' && r <= 'z' {
		return int(r - 'a' + 'A')
	}
	if (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9') || r == ' ' {
		return int(r)
	}
	return 0
}
