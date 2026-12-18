package browserview

import (
	"bytes"
	"encoding/base64"
	"errors"
	"fmt"
	"io"
	"os"
	"strconv"
	"strings"
	"time"
)

// TermIdentity is the terminal emulator the viewer is drawing into.
type TermIdentity int

const (
	IdentityUnknown TermIdentity = iota
	IdentityRex
	IdentityGhostty
	IdentityLibGhostty
	IdentityKitty
	IdentityWezTerm
)

func (i TermIdentity) String() string {
	switch i {
	case IdentityRex:
		return "rex"
	case IdentityGhostty:
		return "ghostty"
	case IdentityLibGhostty:
		return "libghostty"
	case IdentityKitty:
		return "kitty"
	case IdentityWezTerm:
		return "wezterm"
	default:
		return "unknown"
	}
}

// IsRex reports whether the terminal is Rex.
func (i TermIdentity) IsRex() bool {
	return i == IdentityRex
}

// IsGhostty reports whether the terminal is the Ghostty application itself,
// not another terminal embedding libghostty.
func (i TermIdentity) IsGhostty() bool {
	return i == IdentityGhostty
}

// Capabilities describes what the attached terminal supports.
type Capabilities struct {
	Identity TermIdentity
	// PixelMouse is SGR pixel mouse reporting (DEC private mode 1016).
	PixelMouse bool
	// InBandResize is in-band window resize reports (DEC private mode 2048).
	InBandResize bool
	Transport    FrameTransport
	// Tmux means graphics sequences must be wrapped in tmux passthrough.
	Tmux bool
	// TimedOut is true when any probe step did not receive its DA1 sentinel before
	// deadline, meaning late replies may still arrive on stdin.
	TimedOut bool
}

// TimeoutReader is an optional interface for the probe input. ReadTimeout waits
// at most timeout for input and returns 0 bytes (with a nil error or one matching
// os.ErrDeadlineExceeded) when none arrived. Implement it on readers that cannot
// honor SetReadDeadline, such as one fed by an existing stdin pump.
type TimeoutReader interface {
	ReadTimeout(p []byte, timeout time.Duration) (n int, err error)
}

const (
	probeStepTimeout = 120 * time.Millisecond
	// Replies cross the network once per direction over SSH.
	probeRemoteFactor = 3

	probeShmImageID  = 4201
	probeFileImageID = 4202

	framesEnvVar = "KERNEL_BROWSER_FRAMES"
)

// ParseXTVersion finds an XTVERSION reply (ESC P > | name version ESC \) in buf.
// ok is false until a complete reply is present; a reply from a terminal that is
// not specifically recognized yields IdentityUnknown with ok true.
func ParseXTVersion(buf []byte) (TermIdentity, bool) {
	identity, _, _, ok := findXTVersion(buf)
	return identity, ok
}

func findXTVersion(buf []byte) (identity TermIdentity, start, end int, ok bool) {
	start = bytes.Index(buf, []byte("\x1bP>|"))
	if start < 0 {
		return IdentityUnknown, 0, 0, false
	}
	body := buf[start+4:]
	n := bytes.Index(body, []byte("\x1b\\"))
	if n < 0 {
		return IdentityUnknown, 0, 0, false
	}
	return identityFromName(string(body[:n])), start, start + 4 + n + 2, true
}

// identityFromName maps a version string such as "kitty(0.48.0)", "ghostty 1.4.0"
// or "WezTerm 20240203-110809-5046fc22" to an identity by its leading letters.
func identityFromName(text string) TermIdentity {
	text = strings.TrimSpace(text)
	n := 0
	for n < len(text) && (text[n]|0x20) >= 'a' && (text[n]|0x20) <= 'z' {
		n++
	}
	switch strings.ToLower(text[:n]) {
	case "rex":
		return IdentityRex
	case "ghostty":
		return IdentityGhostty
	case "libghostty":
		return IdentityLibGhostty
	case "kitty":
		return IdentityKitty
	case "wezterm":
		return IdentityWezTerm
	}
	return IdentityUnknown
}

// ParseDECRQM1016 finds the DECRPM reply to CSI ? 1016 $ p in buf
// (CSI ? 1016 ; Pm $ y). The mode is supported when the terminal reports it set
// or reset; Pm 0 (not recognized) and 4 (permanently reset) mean unsupported.
func ParseDECRQM1016(buf []byte) (supported bool, ok bool) {
	pm, _, _, ok := findDECRPM(buf, 1016)
	return decrpmSupported(pm), ok
}

func decrpmSupported(pm int) bool {
	return pm >= 1 && pm <= 3
}

func findDECRPM(buf []byte, mode int) (pm, start, end int, ok bool) {
	opening := fmt.Appendf(nil, "\x1b[?%d;", mode)
	for from := 0; ; {
		at := bytes.Index(buf[from:], opening)
		if at < 0 {
			return 0, 0, 0, false
		}
		start = from + at
		i := start + len(opening)
		digits := i
		for i < len(buf) && buf[i] >= '0' && buf[i] <= '9' {
			i++
		}
		if i > digits && i-digits <= 2 && bytes.HasPrefix(buf[i:], []byte("$y")) {
			pm, _ = strconv.Atoi(string(buf[digits:i]))
			return pm, start, i + 2, true
		}
		from = start + len(opening)
	}
}

// tmux with extended-keys on re-encodes the ESC _ and ESC \ framing a relayed
// reply as alt+_ and alt+\ key presses.
var (
	kittyReplyStarts = [][]byte{[]byte("\x1b_"), []byte("\x1b[27;3;95~"), []byte("\x1b[95;3u")}
	kittyReplyEnds   = [][]byte{[]byte("\x1b\\"), []byte("\x1b[27;3;92~"), []byte("\x1b[92;3u")}
)

// ParseKittyQueryReply finds the terminal's answer to a Kitty graphics query for
// imageID (ESC _ G i=<id> ; OK ESC \ or an error such as ENOENT:...). ok is false
// until a complete reply for that id is present.
func ParseKittyQueryReply(buf []byte, imageID int) (accepted bool, ok bool) {
	accepted, _, _, ok = findKittyReply(buf, imageID)
	return accepted, ok
}

func findKittyReply(buf []byte, imageID int) (accepted bool, start, end int, ok bool) {
	needle := fmt.Appendf(nil, "Gi=%d", imageID)
	for from := 0; ; {
		at := bytes.Index(buf[from:], needle)
		if at < 0 {
			return false, 0, 0, false
		}
		at += from
		from = at + len(needle)
		start = -1
		for _, opening := range kittyReplyStarts {
			if bytes.HasSuffix(buf[:at], opening) {
				start = at - len(opening)
			}
		}
		if start < 0 || from >= len(buf) || (buf[from] != ';' && buf[from] != ',') {
			continue
		}
		semi := bytes.IndexByte(buf[from:], ';')
		if semi < 0 || bytes.IndexByte(buf[from:from+semi], 0x1b) >= 0 {
			continue
		}
		message := buf[from+semi+1:]
		closing := -1
		for _, terminator := range kittyReplyEnds {
			if i := bytes.Index(message, terminator); i >= 0 && (closing < 0 || i+len(terminator) < closing) {
				closing = i + len(terminator)
			}
		}
		if closing < 0 {
			continue
		}
		return bytes.HasPrefix(message, []byte("OK")), start, from + semi + 1 + closing, true
	}
}

// ParseInBandResize parses the parameters of an in-band resize report
// (CSI 48 ; rows ; cols ; height_px ; width_px t), sent by terminals after
// CSI ? 2048 h. The pixel sizes are zero when the terminal does not know them.
func ParseInBandResize(params string) (TermSize, bool) {
	params = strings.TrimSuffix(strings.TrimPrefix(params, "\x1b["), "t")
	fields := strings.Split(params, ";")
	if len(fields) != 5 {
		return TermSize{}, false
	}
	var values [5]int
	for i, field := range fields {
		// Sub-parameters (48;30:1;...) carry nothing the viewer uses.
		field, _, _ = strings.Cut(field, ":")
		v, err := strconv.Atoi(field)
		if err != nil || v < 0 {
			return TermSize{}, false
		}
		values[i] = v
	}
	if values[0] != 48 || values[1] == 0 || values[2] == 0 {
		return TermSize{}, false
	}
	return TermSize{Rows: values[1], Cols: values[2], PixelH: values[3], PixelW: values[4]}, true
}

// ProbeTerminal queries the terminal for its identity (XTVERSION), pixel mouse and
// in-band resize support (DECRQM), and the fastest Kitty graphics medium it can
// read from this machine (shared memory, then a temp file, else inline). Anything
// left unanswered falls back to environment heuristics. KERNEL_BROWSER_FRAMES
// (shm, file, inline) overrides the medium.
//
// The terminal must be in raw mode and nothing else may read in while the probe
// runs. Each probe waits at most a few hundred milliseconds and ends as soon as
// the terminal answers. No goroutine is started and no read outlives the call:
// in is only read when it implements TimeoutReader, honors SetReadDeadline, or
// exposes a selectable Fd; otherwise, or when in or out is nil, the terminal is
// not queried at all. unread holds input received during the probe that was not
// a probe reply, for the caller to feed to its input parser.
func ProbeTerminal(in io.Reader, out io.Writer, getenv func(string) string) (caps Capabilities, unread []byte) {
	if getenv == nil {
		getenv = func(string) string { return "" }
	}
	wrapper := NewTmuxWrapper(getenv)
	remote := isRemoteEnv(getenv)
	forced, isForced := ParseFrameTransport(getenv(framesEnvVar))
	envIdentity := identityFromEnv(getenv)

	var answers probeAnswers
	var timedOut bool
	if src := newProbeSource(in); src != nil && out != nil {
		step := probeStepTimeout
		if remote {
			step *= probeRemoteFactor
		}
		session := probeSession{src: src, out: out, wrapper: wrapper, step: step}
		session.probeModes()
		if !session.answers.deviceAttributes {
			timedOut = true
		}
		identity := session.answers.identity
		if identity == IdentityUnknown {
			identity = envIdentity
		}
		// Skip Kitty medium queries inside tmux (halfblock is used there) and over SSH.
		if !isForced && !remote && !wrapper.Enabled && identity != IdentityUnknown && session.answers.deviceAttributes {
			session.answers.deviceAttributes = false
			session.probeMedium()
			if !session.answers.deviceAttributes && !(session.answers.shmAnswered && session.answers.fileAnswered) {
				timedOut = true
			}
		}
		src.release()
		answers, unread = session.answers, session.buf
	}

	caps = Capabilities{
		Identity: answers.identity,
		Tmux:     wrapper.Enabled,
		TimedOut: timedOut,
	}
	if caps.Identity == IdentityUnknown {
		caps.Identity = envIdentity
	}
	known := caps.Identity != IdentityUnknown

	caps.PixelMouse = known && !wrapper.Enabled
	if answers.pixelMouseOK {
		caps.PixelMouse = answers.pixelMouse
	}

	switch caps.Identity {
	case IdentityRex, IdentityGhostty, IdentityLibGhostty, IdentityKitty:
		caps.InBandResize = !wrapper.Enabled
	}
	if answers.inBandResizeOK {
		caps.InBandResize = answers.inBandResize
	}

	switch {
	case isForced:
		caps.Transport = forced
		if forced == TransportShm && shmPayloadDir() == "" {
			caps.Transport = TransportFile
		}
	case answers.shmAccepted:
		caps.Transport = TransportShm
	case answers.fileAccepted:
		caps.Transport = TransportFile
	default:
		caps.Transport = TransportInline
	}
	return caps, unread
}

// lateReplyFilter strips late or split terminal probe replies (XTVERSION, DECRQM,
// DA1, and Kitty query replies) from early stdin chunks after a probe timed out,
// so delayed answers never turn into Alt-key or printable browser keystrokes.
type lateReplyFilter struct {
	until   time.Time
	pending []byte
	heldAt  time.Time
}

func newLateReplyFilter(active bool, now time.Time) *lateReplyFilter {
	if !active {
		return nil
	}
	return &lateReplyFilter{until: now.Add(1500 * time.Millisecond)}
}

// Filter strips complete probe replies and holds any trailing incomplete reply
// prefix (including a lone trailing ESC for up to loneEscFlushDelay) until it
// completes or expires.
func (f *lateReplyFilter) Filter(chunk []byte, now time.Time) []byte {
	if f == nil {
		return chunk
	}
	if !now.Before(f.until) {
		if len(f.pending) == 0 {
			return chunk
		}
		out := append(f.pending, chunk...)
		f.pending = nil
		f.heldAt = time.Time{}
		return out
	}
	hadPending := len(f.pending) > 0
	prevHeldAt := f.heldAt
	buf := append(f.pending, chunk...)
	f.pending = nil
	f.heldAt = time.Time{}

	buf = extractProbeReplies(buf, nil)

	if tail := trailingProbePrefix(buf); tail >= 0 && len(buf)-tail <= 128 {
		f.pending = append([]byte(nil), buf[tail:]...)
		if hadPending && tail == 0 && !prevHeldAt.IsZero() {
			f.heldAt = prevHeldAt
		} else {
			f.heldAt = now
		}
		return buf[:tail]
	}
	return buf
}

// NextDeadline returns when the currently held prefix should flush, or zero if nothing is held.
func (f *lateReplyFilter) NextDeadline() time.Time {
	if f == nil || len(f.pending) == 0 {
		return time.Time{}
	}
	if len(f.pending) == 1 && f.pending[0] == 0x1b && !f.heldAt.IsZero() {
		d := f.heldAt.Add(loneEscFlushDelay)
		if d.Before(f.until) {
			return d
		}
	}
	return f.until
}

// Flush returns any held bytes whose deadline has passed along with their original arrival time.
func (f *lateReplyFilter) Flush(now time.Time) ([]byte, time.Time) {
	if f == nil || len(f.pending) == 0 {
		return nil, time.Time{}
	}
	deadline := f.NextDeadline()
	if !deadline.IsZero() && !now.Before(deadline) {
		out := f.pending
		at := f.heldAt
		if at.IsZero() {
			at = now
		}
		f.pending = nil
		f.heldAt = time.Time{}
		return out, at
	}
	return nil, time.Time{}
}

func trailingProbePrefix(buf []byte) int {
	loneEsc := -1
	for i := len(buf) - 1; i >= 0 && len(buf)-i <= 128; i-- {
		if buf[i] != 0x1b {
			continue
		}
		tail := buf[i:]
		if len(tail) == 1 {
			// Remember a trailing ESC, but keep scanning in case it is the first byte
			// of a split ST (`ESC` + `\`) terminating an earlier DCS/APC reply.
			loneEsc = i
			continue
		}
		switch tail[1] {
		case 'P', '_':
			if !bytes.Contains(tail[2:], []byte("\x1b\\")) {
				return i
			}
			return loneEsc
		case '[':
			if len(tail) == 2 || tail[2] == '?' {
				if !bytes.HasSuffix(tail, []byte("$y")) && (len(tail) < 4 || tail[len(tail)-1] < 0x40 || tail[len(tail)-1] > 0x7e) {
					return i
				}
				return loneEsc
			}
		}
	}
	return loneEsc
}

// isRemoteEnv reports whether standard SSH environment variables are set.
func isRemoteEnv(getenv func(string) string) bool {
	return getenv("SSH_CONNECTION") != "" || getenv("SSH_TTY") != "" || getenv("SSH_CLIENT") != ""
}

// identityFromEnv guesses the terminal from the environment it exports.
func identityFromEnv(getenv func(string) string) TermIdentity {
	termProg := strings.ToLower(strings.TrimSpace(getenv("TERM_PROGRAM")))
	term := strings.ToLower(strings.TrimSpace(getenv("TERM")))
	switch {
	case termProg == "rex" || getenv("REX_BLOCK") != "" || strings.Contains(term, "rex"):
		return IdentityRex
	case termProg == "ghostty" || strings.Contains(term, "ghostty") || getenv("GHOSTTY_RESOURCES_DIR") != "":
		return IdentityGhostty
	case termProg == "kitty" || strings.Contains(term, "kitty") || getenv("KITTY_WINDOW_ID") != "":
		return IdentityKitty
	case termProg == "wezterm" || strings.Contains(term, "wezterm") || getenv("WEZTERM_PANE") != "":
		return IdentityWezTerm
	}
	return IdentityUnknown
}

type probeAnswers struct {
	identity TermIdentity

	pixelMouse, pixelMouseOK     bool
	inBandResize, inBandResizeOK bool

	shmAccepted, shmAnswered   bool
	fileAccepted, fileAnswered bool

	// deviceAttributes is set by the DA1 reply every terminal sends. It is queried
	// last, so once it arrives no earlier query is still going to be answered.
	deviceAttributes bool
}

type probeSession struct {
	src     probeSource
	out     io.Writer
	wrapper TmuxWrapper
	step    time.Duration
	answers probeAnswers
	// buf holds input not (yet) recognized as a probe reply.
	buf []byte
}

func (s *probeSession) probeModes() {
	if _, err := io.WriteString(s.out, "\x1b[>0q\x1b[?1016$p\x1b[?2048$p\x1b[c"); err != nil {
		return
	}
	s.collect(2*s.step, func() bool { return s.answers.deviceAttributes })
}

func (s *probeSession) probeMedium() {
	suffix := "probe-" + strconv.FormatUint(payloadSeq.Add(1), 10)
	pixel := []byte{0, 0, 0}
	var query []byte
	wantShm, wantFile := false, false

	if dir := shmPayloadDir(); dir != "" {
		path, name := payloadLocation(TransportShm, dir, "", suffix)
		if writePayloadFile(path, pixel) == nil {
			defer func() { _ = os.Remove(path) }()
			query = s.wrapper.appendWrapped(query, kittyMediumQuery(probeShmImageID, 's', name))
			wantShm = true
		}
	}
	path, name := payloadLocation(TransportFile, "", os.TempDir(), suffix)
	if writePayloadFile(path, pixel) == nil {
		defer func() { _ = os.Remove(path) }()
		query = s.wrapper.appendWrapped(query, kittyMediumQuery(probeFileImageID, 't', name))
		wantFile = true
	}
	if !wantShm && !wantFile {
		return
	}

	answered := func() bool {
		return (!wantShm || s.answers.shmAnswered) && (!wantFile || s.answers.fileAnswered)
	}
	done := answered
	if !s.wrapper.Enabled {
		// Under tmux a DA1 query would be answered by tmux itself, ahead of the
		// replies relayed from the outer terminal, so it cannot end the wait there.
		query = append(query, "\x1b[c"...)
		s.answers.deviceAttributes = false
		done = func() bool { return s.answers.deviceAttributes }
	}
	if _, err := s.out.Write(query); err != nil {
		return
	}
	s.collect(s.step, done)
}

func kittyMediumQuery(imageID int, medium byte, name string) []byte {
	return fmt.Appendf(nil, "\x1b_Gi=%d,a=q,t=%c,f=24,s=1,v=1;%s\x1b\\",
		imageID, medium, base64.StdEncoding.EncodeToString([]byte(name)))
}

// collect reads replies until done reports true, the timeout passes, or the
// input fails.
func (s *probeSession) collect(timeout time.Duration, done func() bool) {
	deadline := time.Now().Add(timeout)
	var chunk [1024]byte
	for !done() {
		n, err := s.src.read(chunk[:], deadline)
		if n > 0 {
			s.buf = append(s.buf, chunk[:n]...)
			s.extractReplies()
		}
		if err != nil || n == 0 {
			return
		}
	}
}

// extractReplies records every complete probe reply in buf and removes it,
// leaving unrelated input in place.
func (s *probeSession) extractReplies() {
	s.buf = extractProbeReplies(s.buf, &s.answers)
}

func extractProbeReplies(buf []byte, answers *probeAnswers) []byte {
	for {
		var start, end int
		if identity, a, b, ok := findXTVersion(buf); ok {
			if answers != nil && answers.identity == IdentityUnknown {
				answers.identity = identity
			}
			start, end = a, b
		} else if pm, a, b, ok := findDECRPM(buf, 1016); ok {
			if answers != nil {
				answers.pixelMouse, answers.pixelMouseOK = decrpmSupported(pm), true
			}
			start, end = a, b
		} else if pm, a, b, ok := findDECRPM(buf, 2048); ok {
			if answers != nil {
				answers.inBandResize, answers.inBandResizeOK = decrpmSupported(pm), true
			}
			start, end = a, b
		} else if accepted, a, b, ok := findKittyReply(buf, probeShmImageID); ok {
			if answers != nil {
				answers.shmAccepted, answers.shmAnswered = accepted, true
			}
			start, end = a, b
		} else if accepted, a, b, ok := findKittyReply(buf, probeFileImageID); ok {
			if answers != nil {
				answers.fileAccepted, answers.fileAnswered = accepted, true
			}
			start, end = a, b
		} else if a, b, ok := findDeviceAttributes(buf); ok {
			if answers != nil {
				answers.deviceAttributes = true
			}
			start, end = a, b
		} else {
			return buf
		}
		buf = append(buf[:start], buf[end:]...)
	}
}

// findDeviceAttributes finds a primary device attributes reply (CSI ? Ps ; ... c).
func findDeviceAttributes(buf []byte) (start, end int, ok bool) {
	for from := 0; ; {
		at := bytes.Index(buf[from:], []byte("\x1b[?"))
		if at < 0 {
			return 0, 0, false
		}
		start = from + at
		i := start + 3
		for i < len(buf) && (buf[i] == ';' || (buf[i] >= '0' && buf[i] <= '9')) {
			i++
		}
		if i > start+3 && i < len(buf) && buf[i] == 'c' {
			return start, i + 1, true
		}
		from = start + 3
	}
}

// probeSource reads terminal replies without ever blocking past a deadline.
type probeSource interface {
	// read returns 0, nil when the deadline passes with no input.
	read(p []byte, deadline time.Time) (int, error)
	release()
}

func newProbeSource(in io.Reader) probeSource {
	if in == nil {
		return nil
	}
	if r, ok := in.(TimeoutReader); ok {
		return timeoutSource{r}
	}
	if d, ok := in.(readDeadliner); ok && d.SetReadDeadline(time.Time{}) == nil {
		return deadlineSource{d}
	}
	if f, ok := in.(interface {
		io.Reader
		Fd() uintptr
	}); ok {
		fd := f.Fd()
		if _, err := waitReadable(fd, 0); err == nil {
			return selectSource{r: f, fd: fd}
		}
	}
	return nil
}

type readDeadliner interface {
	io.Reader
	SetReadDeadline(time.Time) error
}

type timeoutSource struct{ r TimeoutReader }

func (s timeoutSource) read(p []byte, deadline time.Time) (int, error) {
	remaining := time.Until(deadline)
	if remaining <= 0 {
		return 0, nil
	}
	n, err := s.r.ReadTimeout(p, remaining)
	if errors.Is(err, os.ErrDeadlineExceeded) {
		err = nil
	}
	return n, err
}

func (timeoutSource) release() {}

type deadlineSource struct{ r readDeadliner }

func (s deadlineSource) read(p []byte, deadline time.Time) (int, error) {
	if err := s.r.SetReadDeadline(deadline); err != nil {
		return 0, err
	}
	n, err := s.r.Read(p)
	if errors.Is(err, os.ErrDeadlineExceeded) {
		err = nil
	}
	return n, err
}

func (s deadlineSource) release() {
	_ = s.r.SetReadDeadline(time.Time{})
}

type selectSource struct {
	r  io.Reader
	fd uintptr
}

func (s selectSource) read(p []byte, deadline time.Time) (int, error) {
	remaining := time.Until(deadline)
	if remaining <= 0 {
		return 0, nil
	}
	ready, err := waitReadable(s.fd, remaining)
	if err != nil || !ready {
		return 0, err
	}
	return s.r.Read(p)
}

func (selectSource) release() {}
