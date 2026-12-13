package browserview

import (
	"bytes"
	"encoding/base64"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"
)

func TestTermIdentity(t *testing.T) {
	names := map[TermIdentity]string{
		IdentityUnknown:    "unknown",
		IdentityRex:        "rex",
		IdentityGhostty:    "ghostty",
		IdentityLibGhostty: "libghostty",
		IdentityKitty:      "kitty",
		IdentityWezTerm:    "wezterm",
		TermIdentity(99):   "unknown",
	}
	for identity, want := range names {
		if got := identity.String(); got != want {
			t.Errorf("TermIdentity(%d).String() = %q, want %q", int(identity), got, want)
		}
		if got := identity.IsRex(); got != (identity == IdentityRex) {
			t.Errorf("%v.IsRex() = %v", identity, got)
		}
		if got := identity.IsGhostty(); got != (identity == IdentityGhostty) {
			t.Errorf("%v.IsGhostty() = %v", identity, got)
		}
	}
	var zero TermIdentity
	if zero != IdentityUnknown {
		t.Fatal("the zero TermIdentity must be unknown")
	}
}

func TestParseXTVersion(t *testing.T) {
	cases := []struct {
		name string
		buf  string
		want TermIdentity
		ok   bool
	}{
		{"rex", "\x1bP>|rex 0.1.0-1793377904-ge6592f\x1b\\", IdentityRex, true},
		{"ghostty", "\x1bP>|ghostty 1.4.0\x1b\\", IdentityGhostty, true},
		{"kitty parenthesized", "\x1bP>|kitty(0.48.0)\x1b\\", IdentityKitty, true},
		{"kitty spaced", "\x1bP>|kitty 0.48.0\x1b\\", IdentityKitty, true},
		{"wezterm", "\x1bP>|WezTerm 20240203-110809-5046fc22\x1b\\", IdentityWezTerm, true},
		{"libghostty", "\x1bP>|libghostty\x1b\\", IdentityLibGhostty, true},
		{"libghostty is not ghostty", "\x1bP>|libghostty 0.2\x1b\\", IdentityLibGhostty, true},
		{"surrounded by input", "ab\x1b[?1016;2$y\x1bP>|rex 0.1.0\x1b\\\x1b[?62;c", IdentityRex, true},
		{"tmux answers for itself", "\x1bP>|tmux 3.4\x1b\\", IdentityUnknown, true},
		{"xterm", "\x1bP>|XTerm(388)\x1b\\", IdentityUnknown, true},
		{"name must match exactly", "\x1bP>|rexx 1.0\x1b\\", IdentityUnknown, true},
		{"empty body", "\x1bP>|\x1b\\", IdentityUnknown, true},
		{"unterminated", "\x1bP>|kitty(0.48", IdentityUnknown, false},
		{"other DCS", "\x1bP1$r0m\x1b\\", IdentityUnknown, false},
		{"keys only", "hello", IdentityUnknown, false},
		{"empty", "", IdentityUnknown, false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, ok := ParseXTVersion([]byte(tc.buf))
			if got != tc.want || ok != tc.ok {
				t.Fatalf("ParseXTVersion(%q) = %v, %v; want %v, %v", tc.buf, got, ok, tc.want, tc.ok)
			}
		})
	}
}

func TestFindXTVersionSpansOnlyTheReply(t *testing.T) {
	buf := []byte("before\x1bP>|ghostty 1.2.0\x1b\\after")
	identity, start, end, ok := findXTVersion(buf)
	if !ok || identity != IdentityGhostty {
		t.Fatalf("findXTVersion = %v, %v", identity, ok)
	}
	if rest := string(buf[:start]) + string(buf[end:]); rest != "beforeafter" {
		t.Fatalf("reply span left %q", rest)
	}
}

func TestParseDECRQM1016(t *testing.T) {
	cases := []struct {
		name          string
		buf           string
		supported, ok bool
	}{
		{"set", "\x1b[?1016;1$y", true, true},
		{"reset", "\x1b[?1016;2$y", true, true},
		{"permanently set", "\x1b[?1016;3$y", true, true},
		{"not recognized", "\x1b[?1016;0$y", false, true},
		{"permanently reset", "\x1b[?1016;4$y", false, true},
		{"after other replies", "\x1bP>|kitty(0.48.0)\x1b\\\x1b[?2048;2$y\x1b[?1016;2$yx", true, true},
		{"another mode", "\x1b[?1015;1$y", false, false},
		{"mode with 1016 prefix", "\x1b[?10160;1$y", false, false},
		{"missing value", "\x1b[?1016;$y", false, false},
		{"truncated", "\x1b[?1016;1", false, false},
		{"truncated final", "\x1b[?1016;1$", false, false},
		{"mode set sequence", "\x1b[?1016h", false, false},
		{"empty", "", false, false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			supported, ok := ParseDECRQM1016([]byte(tc.buf))
			if supported != tc.supported || ok != tc.ok {
				t.Fatalf("ParseDECRQM1016(%q) = %v, %v; want %v, %v", tc.buf, supported, ok, tc.supported, tc.ok)
			}
		})
	}
}

func TestFindDECRPMSkipsMalformedCandidates(t *testing.T) {
	buf := []byte("\x1b[?1016;9x\x1b[?1016;2$ytail")
	pm, start, end, ok := findDECRPM(buf, 1016)
	if !ok || pm != 2 {
		t.Fatalf("findDECRPM = %d, %v", pm, ok)
	}
	if rest := string(buf[:start]) + string(buf[end:]); rest != "\x1b[?1016;9xtail" {
		t.Fatalf("reply span left %q", rest)
	}
}

func TestParseKittyQueryReply(t *testing.T) {
	cases := []struct {
		name         string
		buf          string
		id           int
		accepted, ok bool
	}{
		{"ok", "\x1b_Gi=31;OK\x1b\\", 31, true, true},
		{"error", "\x1b_Gi=31;ENOENT:No such file\x1b\\", 31, false, true},
		{"error after noise", "noise\x1b_Gi=31;EBADF:could not open\x1b\\", 31, false, true},
		{"extra keys", "\x1b_Gi=31,p=2;OK\x1b\\", 31, true, true},
		{"other id", "\x1b_Gi=32;OK\x1b\\", 31, false, false},
		{"id is a prefix of the reply id", "\x1b_Gi=310;OK\x1b\\", 31, false, false},
		{"matching id after a longer one", "\x1b_Gi=310;OK\x1b\\\x1b_Gi=31;EINVAL\x1b\\", 31, false, true},
		{"partial message", "\x1b_Gi=31;O", 31, false, false},
		{"partial terminator", "\x1b_Gi=31;OK\x1b", 31, false, false},
		{"not an APC", "Gi=31;OK\x1b\\", 31, false, false},
		{"mode report", "\x1b[?1016;1$y", 31, false, false},
		{"tmux modifyOtherKeys framing", "\x1b[27;3;95~Gi=31;OK\x1b[27;3;92~", 31, true, true},
		{"tmux CSI u framing", "\x1b[95;3uGi=31;OK\x1b[92;3u", 31, true, true},
		{"OK must lead the message", "\x1b_Gi=31;NOK\x1b\\", 31, false, true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			accepted, ok := ParseKittyQueryReply([]byte(tc.buf), tc.id)
			if accepted != tc.accepted || ok != tc.ok {
				t.Fatalf("ParseKittyQueryReply(%q, %d) = %v, %v; want %v, %v", tc.buf, tc.id, accepted, ok, tc.accepted, tc.ok)
			}
		})
	}
}

func TestFindKittyReplySpansOnlyTheReply(t *testing.T) {
	for _, reply := range []string{
		"\x1b_Gi=299;OK\x1b\\",
		"\x1b[27;3;95~Gi=299;OK\x1b[27;3;92~",
		"\x1b[95;3uGi=299;OK\x1b[92;3u",
	} {
		for end := 0; end < len(reply); end++ {
			if _, ok := ParseKittyQueryReply([]byte(reply[:end]), 299); ok {
				t.Fatalf("truncated reply %q parsed as complete", reply[:end])
			}
		}
		buf := []byte("\x1b[Abefore" + reply + "after")
		accepted, start, end, ok := findKittyReply(buf, 299)
		if !ok || !accepted {
			t.Fatalf("findKittyReply(%q) = %v, %v", buf, accepted, ok)
		}
		if rest := string(buf[:start]) + string(buf[end:]); rest != "\x1b[Abeforeafter" {
			t.Fatalf("reply span for %q left %q", reply, rest)
		}
	}
}

func TestParseInBandResize(t *testing.T) {
	cases := []struct {
		name   string
		params string
		want   TermSize
		ok     bool
	}{
		{"report", "48;30;100;630;1000", TermSize{Rows: 30, Cols: 100, PixelH: 630, PixelW: 1000}, true},
		{"full sequence", "\x1b[48;30;100;630;1000t", TermSize{Rows: 30, Cols: 100, PixelH: 630, PixelW: 1000}, true},
		{"sub-parameters", "48;30:1;100;630;1000", TermSize{Rows: 30, Cols: 100, PixelH: 630, PixelW: 1000}, true},
		{"unknown pixel size", "48;30;100;0;0", TermSize{Rows: 30, Cols: 100}, true},
		{"cell size report", "6;21;10", TermSize{}, false},
		{"text area report", "4;630;1000", TermSize{}, false},
		{"wrong leader", "8;30;100;630;1000", TermSize{}, false},
		{"zero rows", "48;0;100;630;1000", TermSize{}, false},
		{"zero cols", "48;30;0;630;1000", TermSize{}, false},
		{"too few fields", "48;30;100;630", TermSize{}, false},
		{"too many fields", "48;30;100;630;1000;1", TermSize{}, false},
		{"negative", "48;30;-100;630;1000", TermSize{}, false},
		{"not a number", "48;30;abc;630;1000", TermSize{}, false},
		{"empty field", "48;30;;630;1000", TermSize{}, false},
		{"empty", "", TermSize{}, false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, ok := ParseInBandResize(tc.params)
			if got != tc.want || ok != tc.ok {
				t.Fatalf("ParseInBandResize(%q) = %+v, %v; want %+v, %v", tc.params, got, ok, tc.want, tc.ok)
			}
		})
	}
}

func TestFindDeviceAttributes(t *testing.T) {
	cases := []struct {
		buf  string
		rest string
		ok   bool
	}{
		{"\x1b[?62;22c", "", true},
		{"\x1b[?1;2c", "", true},
		{"x\x1b[?1016;1$y\x1b[?6cy", "x\x1b[?1016;1$yy", true},
		{"\x1b[?1016;1$y", "", false},
		{"\x1b[?1u", "", false},
		{"\x1b[?c", "", false},
		{"\x1b[?62;22", "", false},
		{"\x1b[c", "", false},
	}
	for _, tc := range cases {
		start, end, ok := findDeviceAttributes([]byte(tc.buf))
		if ok != tc.ok {
			t.Errorf("findDeviceAttributes(%q) ok = %v, want %v", tc.buf, ok, tc.ok)
			continue
		}
		if ok && tc.buf[:start]+tc.buf[end:] != tc.rest {
			t.Errorf("findDeviceAttributes(%q) left %q, want %q", tc.buf, tc.buf[:start]+tc.buf[end:], tc.rest)
		}
	}
}

func TestIdentityFromEnv(t *testing.T) {
	cases := []struct {
		env  map[string]string
		want TermIdentity
	}{
		{map[string]string{"TERM_PROGRAM": "rex"}, IdentityRex},
		{map[string]string{"REX_BLOCK": "blk_1", "TERM_PROGRAM": "ghostty"}, IdentityRex},
		{map[string]string{"TERM_PROGRAM": "ghostty"}, IdentityGhostty},
		{map[string]string{"TERM": "xterm-ghostty"}, IdentityGhostty},
		{map[string]string{"TERM": "xterm-kitty"}, IdentityKitty},
		{map[string]string{"TERM_PROGRAM": "tmux", "KITTY_WINDOW_ID": "3"}, IdentityKitty},
		{map[string]string{"TERM_PROGRAM": "WezTerm"}, IdentityWezTerm},
		{map[string]string{"TERM_PROGRAM": "Apple_Terminal", "TERM": "xterm-256color"}, IdentityUnknown},
		{map[string]string{}, IdentityUnknown},
	}
	for _, tc := range cases {
		if got := identityFromEnv(envFrom(tc.env)); got != tc.want {
			t.Errorf("identityFromEnv(%v) = %v, want %v", tc.env, got, tc.want)
		}
	}
}

// fakeTerm is the terminal end of a pair of pipes. It answers the probe
// queries the way a terminal emulator (optionally behind tmux) would.
type fakeTerm struct {
	t   *testing.T
	cfg fakeTermConfig

	// in and out are the program's side: it reads replies from in and writes queries to out.
	in  *os.File
	out *os.File

	replyW *os.File
	queryR *os.File
	done   chan struct{}

	mu      sync.Mutex
	raw     []byte
	queries []string
	typed   bool
}

type fakeTermConfig struct {
	silent    bool
	xtversion string
	mode1016  string
	mode2048  string
	// graphics makes the terminal answer Kitty graphics queries at all.
	graphics   bool
	acceptShm  bool
	acceptFile bool
	// tmux drops graphics queries that are not wrapped in passthrough and
	// answers the rest as tmux itself.
	tmux bool
	// keyFraming re-encodes graphics reply framing the way tmux extended-keys does.
	keyFraming bool
	// typeahead is user input that arrives interleaved with the replies.
	typeahead string
}

func newFakeTerm(t *testing.T, cfg fakeTermConfig) *fakeTerm {
	t.Helper()
	in, replyW, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	queryR, out, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	f := &fakeTerm{t: t, cfg: cfg, in: in, out: out, replyW: replyW, queryR: queryR, done: make(chan struct{})}
	go f.serve()
	t.Cleanup(func() {
		_ = out.Close()
		<-f.done
		_ = in.Close()
		_ = replyW.Close()
		_ = queryR.Close()
	})
	return f
}

func (f *fakeTerm) serve() {
	defer close(f.done)
	var buf []byte
	chunk := make([]byte, 4096)
	for {
		n, err := f.queryR.Read(chunk)
		f.mu.Lock()
		f.raw = append(f.raw, chunk[:n]...)
		f.mu.Unlock()
		buf = append(buf, chunk[:n]...)
		for {
			query, relayed, rest, ok := nextQuery(buf)
			if !ok {
				break
			}
			buf = rest
			f.mu.Lock()
			f.queries = append(f.queries, query)
			f.mu.Unlock()
			f.answer(query, relayed)
		}
		if err != nil {
			return
		}
	}
}

// nextQuery splits one complete escape sequence off the front of buf, undoing
// tmux passthrough.
func nextQuery(buf []byte) (query string, relayed bool, rest []byte, ok bool) {
	switch {
	case bytes.HasPrefix(buf, []byte("\x1bPtmux;")):
		var inner []byte
		for i := len("\x1bPtmux;"); i+1 < len(buf); i++ {
			if buf[i] != 0x1b {
				inner = append(inner, buf[i])
				continue
			}
			if buf[i+1] == '\\' {
				return string(inner), true, buf[i+2:], true
			}
			inner = append(inner, 0x1b)
			i++
		}
	case bytes.HasPrefix(buf, []byte("\x1b_")):
		if end := bytes.Index(buf, []byte("\x1b\\")); end >= 0 {
			return string(buf[:end+2]), false, buf[end+2:], true
		}
	case bytes.HasPrefix(buf, []byte("\x1b[")):
		for i := 2; i < len(buf); i++ {
			if buf[i] >= 0x40 {
				return string(buf[:i+1]), false, buf[i+1:], true
			}
		}
	}
	return "", false, buf, false
}

func (f *fakeTerm) answer(query string, relayed bool) {
	if f.cfg.silent {
		return
	}
	if f.cfg.typeahead != "" && !f.typed {
		f.typed = true
		half := len(f.cfg.typeahead) / 2
		f.reply(f.cfg.typeahead[:half])
		defer f.reply(f.cfg.typeahead[half:])
	}
	switch {
	case query == "\x1b[>0q":
		if f.cfg.xtversion != "" {
			f.reply("\x1bP>|" + f.cfg.xtversion + "\x1b\\")
		}
	case query == "\x1b[?1016$p":
		if f.cfg.mode1016 != "" {
			f.reply("\x1b[?1016;" + f.cfg.mode1016 + "$y")
		}
	case query == "\x1b[?2048$p":
		if f.cfg.mode2048 != "" {
			f.reply("\x1b[?2048;" + f.cfg.mode2048 + "$y")
		}
	case query == "\x1b[c":
		f.reply("\x1b[?62;22c")
	case strings.HasPrefix(query, "\x1b_G"):
		if !f.cfg.graphics || (f.cfg.tmux && !relayed) {
			return
		}
		f.answerGraphics(query)
	default:
		f.t.Errorf("fake terminal got an unexpected query %q", query)
	}
}

func (f *fakeTerm) answerGraphics(query string) {
	control, payload, _ := strings.Cut(strings.TrimSuffix(strings.TrimPrefix(query, "\x1b_G"), "\x1b\\"), ";")
	keys := map[string]string{}
	for _, kv := range strings.Split(control, ",") {
		k, v, _ := strings.Cut(kv, "=")
		keys[k] = v
	}
	if keys["a"] != "q" || keys["f"] != "24" || keys["s"] != "1" || keys["v"] != "1" {
		f.t.Errorf("unexpected graphics query keys %v", keys)
	}
	name, err := base64.StdEncoding.DecodeString(payload)
	if err != nil {
		f.t.Errorf("graphics query payload is not base64: %v", err)
	}
	path, accept := string(name), f.cfg.acceptFile
	switch keys["t"] {
	case "s":
		path, accept = filepath.Join("/dev/shm", string(name)), f.cfg.acceptShm
	case "t":
		if !strings.Contains(filepath.Base(path), "tty-graphics-protocol") {
			f.t.Errorf("temp file %q lacks the tty-graphics-protocol marker", path)
		}
	default:
		f.t.Errorf("unexpected medium %q", keys["t"])
	}
	data, err := os.ReadFile(path)
	message := "EBADF:medium refused"
	switch {
	case err != nil:
		message = "ENOENT:" + err.Error()
		f.t.Errorf("probe payload %s was not readable when the query arrived: %v", path, err)
	case len(data) != 3:
		message = "ENODATA:short read"
		f.t.Errorf("probe payload %s holds %d bytes, want one RGB pixel", path, len(data))
	case accept:
		message = "OK"
		_ = os.Remove(path)
	}
	opening, closing := "\x1b_", "\x1b\\"
	if f.cfg.keyFraming {
		opening, closing = "\x1b[27;3;95~", "\x1b[27;3;92~"
	}
	f.reply(opening + "Gi=" + keys["i"] + ";" + message + closing)
}

func (f *fakeTerm) reply(s string) {
	if _, err := io.WriteString(f.replyW, s); err != nil {
		f.t.Errorf("fake terminal reply: %v", err)
	}
}

func (f *fakeTerm) sawGraphicsQuery() bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	return bytes.Contains(f.raw, []byte("\x1b_G"))
}

func (f *fakeTerm) rawOutput() []byte {
	f.mu.Lock()
	defer f.mu.Unlock()
	return bytes.Clone(f.raw)
}

func (f *fakeTerm) graphicsPayloadPaths() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	var paths []string
	for _, query := range f.queries {
		if !strings.HasPrefix(query, "\x1b_G") {
			continue
		}
		control, payload, _ := strings.Cut(strings.TrimSuffix(query, "\x1b\\"), ";")
		name, _ := base64.StdEncoding.DecodeString(payload)
		if strings.Contains(control, "t=s") {
			paths = append(paths, filepath.Join("/dev/shm", string(name)))
		} else {
			paths = append(paths, string(name))
		}
	}
	return paths
}

// bestLocalTransport is what a terminal accepting every medium yields here.
func bestLocalTransport() FrameTransport {
	if shmPayloadDir() != "" {
		return TransportShm
	}
	return TransportFile
}

func TestProbeTerminalRoundTrip(t *testing.T) {
	term := newFakeTerm(t, fakeTermConfig{
		xtversion: "rex 0.1.0-1793377904-ge6592f",
		mode1016:  "2",
		mode2048:  "2",
		graphics:  true,
		acceptShm: true, acceptFile: true,
	})

	caps, unread := ProbeTerminal(term.in, term.out, envFrom(map[string]string{"TERM": "xterm-256color"}))

	want := Capabilities{
		Identity:     IdentityRex,
		PixelMouse:   true,
		InBandResize: true,
		Transport:    bestLocalTransport(),
	}
	if caps != want {
		t.Fatalf("caps = %+v, want %+v", caps, want)
	}
	if len(unread) != 0 {
		t.Fatalf("probe replies leaked into unread input: %q", unread)
	}
	raw := string(term.rawOutput())
	for _, query := range []string{"\x1b[>0q", "\x1b[?1016$p", "\x1b[?2048$p", "\x1b[c", ",a=q,t=t,f=24,s=1,v=1;"} {
		if !strings.Contains(raw, query) {
			t.Errorf("probe never sent %q", query)
		}
	}
	if strings.Contains(raw, "tmux") {
		t.Errorf("queries were wrapped for tmux outside tmux: %q", raw)
	}
	paths := term.graphicsPayloadPaths()
	if len(paths) == 0 {
		t.Fatal("no medium was probed")
	}
	for _, path := range paths {
		if _, err := os.Stat(path); !os.IsNotExist(err) {
			t.Errorf("probe payload %s still exists (err=%v)", path, err)
		}
	}
}

func TestProbeCapabilitiesMatchesProbeTerminal(t *testing.T) {
	term := newFakeTerm(t, fakeTermConfig{
		xtversion: "kitty(0.48.0)", mode1016: "2", mode2048: "2",
		graphics: true, acceptShm: true, acceptFile: true,
	})
	caps := ProbeCapabilities(term.in, term.out, envFrom(nil))
	want := Capabilities{Identity: IdentityKitty, PixelMouse: true, InBandResize: true, Transport: bestLocalTransport()}
	if caps != want {
		t.Fatalf("caps = %+v, want %+v", caps, want)
	}
}

func TestProbeTerminalMediumSelection(t *testing.T) {
	cases := []struct {
		name                  string
		acceptShm, acceptFile bool
		want                  FrameTransport
	}{
		{"shm preferred", true, true, bestLocalTransport()},
		{"file when shm is refused", false, true, TransportFile},
		{"inline when both are refused", false, false, TransportInline},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			term := newFakeTerm(t, fakeTermConfig{
				xtversion: "ghostty 1.4.0", mode1016: "1", mode2048: "2",
				graphics: true, acceptShm: tc.acceptShm, acceptFile: tc.acceptFile,
			})
			caps, unread := ProbeTerminal(term.in, term.out, envFrom(nil))
			if caps.Transport != tc.want {
				t.Fatalf("Transport = %v, want %v", caps.Transport, tc.want)
			}
			if caps.Identity != IdentityGhostty || !caps.PixelMouse || !caps.InBandResize {
				t.Fatalf("caps = %+v", caps)
			}
			if len(unread) != 0 {
				t.Fatalf("unread = %q", unread)
			}
			for _, path := range term.graphicsPayloadPaths() {
				if _, err := os.Stat(path); !os.IsNotExist(err) {
					t.Errorf("refused probe payload %s was not removed (err=%v)", path, err)
				}
			}
		})
	}
}

func TestProbeTerminalModeRepliesOverrideHeuristics(t *testing.T) {
	term := newFakeTerm(t, fakeTermConfig{xtversion: "kitty(0.30.0)", mode1016: "0", mode2048: "0"})
	caps, _ := ProbeTerminal(term.in, term.out, envFrom(map[string]string{"TERM": "xterm-kitty"}))
	if caps.Identity != IdentityKitty {
		t.Fatalf("Identity = %v", caps.Identity)
	}
	if caps.PixelMouse || caps.InBandResize {
		t.Fatalf("modes the terminal reported as unknown were enabled: %+v", caps)
	}
	if caps.Transport != TransportInline {
		t.Fatalf("Transport = %v, want inline when graphics queries go unanswered", caps.Transport)
	}
}

func TestProbeTerminalUnknownTerminalGetsNoGraphicsQueries(t *testing.T) {
	term := newFakeTerm(t, fakeTermConfig{xtversion: "XTerm(388)", mode1016: "0", graphics: true, acceptFile: true})
	caps, unread := ProbeTerminal(term.in, term.out, envFrom(map[string]string{"TERM": "xterm-256color"}))
	if caps != (Capabilities{}) {
		t.Fatalf("caps = %+v, want the zero value", caps)
	}
	if term.sawGraphicsQuery() {
		t.Fatal("a terminal not known to speak Kitty graphics was sent an APC query")
	}
	if len(unread) != 0 {
		t.Fatalf("unread = %q", unread)
	}
}

func TestProbeTerminalEnvIdentityEnablesMediumProbe(t *testing.T) {
	// XTVERSION goes unanswered; the environment says WezTerm.
	term := newFakeTerm(t, fakeTermConfig{mode1016: "2", graphics: true, acceptFile: true})
	caps, _ := ProbeTerminal(term.in, term.out, envFrom(map[string]string{"TERM_PROGRAM": "WezTerm"}))
	want := Capabilities{Identity: IdentityWezTerm, PixelMouse: true, Transport: TransportFile}
	if caps != want {
		t.Fatalf("caps = %+v, want %+v", caps, want)
	}
}

func TestProbeTerminalSilentTerminalFallsBackToEnv(t *testing.T) {
	term := newFakeTerm(t, fakeTermConfig{silent: true})
	start := time.Now()
	caps, unread := ProbeTerminal(term.in, term.out, envFrom(map[string]string{"TERM_PROGRAM": "ghostty"}))
	elapsed := time.Since(start)

	want := Capabilities{Identity: IdentityGhostty, PixelMouse: true, InBandResize: true, Transport: TransportInline}
	if caps != want {
		t.Fatalf("caps = %+v, want %+v", caps, want)
	}
	if len(unread) != 0 {
		t.Fatalf("unread = %q", unread)
	}
	if elapsed < 2*probeStepTimeout {
		t.Fatalf("gave up after %v, before the %v probe window", elapsed, 2*probeStepTimeout)
	}
	if elapsed > 3*time.Second {
		t.Fatalf("an unresponsive terminal stalled the probe for %v", elapsed)
	}
	if term.sawGraphicsQuery() {
		t.Fatal("graphics queries were sent to a terminal that answers nothing")
	}
}

func TestProbeTerminalEnvHeuristicsWithoutIO(t *testing.T) {
	cases := []struct {
		name string
		env  map[string]string
		want Capabilities
	}{
		{"rex", map[string]string{"REX_BLOCK": "blk_1"},
			Capabilities{Identity: IdentityRex, PixelMouse: true, InBandResize: true}},
		{"wezterm has no in-band resize", map[string]string{"TERM_PROGRAM": "WezTerm"},
			Capabilities{Identity: IdentityWezTerm, PixelMouse: true}},
		{"kitty under tmux", map[string]string{"TMUX": "/tmp/tmux-1/default,1,0", "KITTY_WINDOW_ID": "1"},
			Capabilities{Identity: IdentityKitty, Tmux: true}},
		{"ghostty over ssh", map[string]string{"TERM": "xterm-ghostty", "SSH_CONNECTION": "10.0.0.1 1 10.0.0.2 22"},
			Capabilities{Identity: IdentityGhostty, PixelMouse: true, InBandResize: true}},
		{"plain xterm", map[string]string{"TERM": "xterm-256color"}, Capabilities{}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var out bytes.Buffer
			if caps := ProbeCapabilities(nil, &out, envFrom(tc.env)); caps != tc.want {
				t.Fatalf("nil in: caps = %+v, want %+v", caps, tc.want)
			}
			if out.Len() != 0 {
				t.Fatalf("queries were written with no way to read replies: %q", out.Bytes())
			}
			r, w, err := os.Pipe()
			if err != nil {
				t.Fatal(err)
			}
			defer r.Close()
			defer w.Close()
			if caps := ProbeCapabilities(r, nil, envFrom(tc.env)); caps != tc.want {
				t.Fatalf("nil out: caps = %+v, want %+v", caps, tc.want)
			}
		})
	}
	if caps := ProbeCapabilities(nil, nil, nil); caps != (Capabilities{}) {
		t.Fatalf("nil everything: caps = %+v", caps)
	}
}

func TestProbeTerminalLeavesUninterruptibleReadersAlone(t *testing.T) {
	src := strings.NewReader("\x1bP>|kitty(0.48.0)\x1b\\typed")
	var out bytes.Buffer
	caps, unread := ProbeTerminal(struct{ io.Reader }{src}, &out, envFrom(map[string]string{"TERM_PROGRAM": "ghostty"}))
	if caps.Identity != IdentityGhostty {
		t.Fatalf("Identity = %v, want the environment's ghostty", caps.Identity)
	}
	if src.Len() != len("\x1bP>|kitty(0.48.0)\x1b\\typed") {
		t.Fatal("a reader that cannot be interrupted was read from")
	}
	if out.Len() != 0 || len(unread) != 0 {
		t.Fatalf("out = %q, unread = %q", out.Bytes(), unread)
	}
}

func TestProbeTerminalFramesOverride(t *testing.T) {
	shmOrFile := bestLocalTransport()
	cases := []struct {
		value string
		want  FrameTransport
		probe bool
	}{
		{"shm", shmOrFile, false},
		{"file", TransportFile, false},
		{"inline", TransportInline, false},
		{"bogus", TransportFile, true},
	}
	for _, tc := range cases {
		t.Run(tc.value, func(t *testing.T) {
			term := newFakeTerm(t, fakeTermConfig{
				xtversion: "kitty(0.48.0)", mode1016: "2", mode2048: "2",
				graphics: true, acceptFile: true,
			})
			caps, _ := ProbeTerminal(term.in, term.out, envFrom(map[string]string{"KERNEL_BROWSER_FRAMES": tc.value}))
			if caps.Transport != tc.want {
				t.Fatalf("Transport = %v, want %v", caps.Transport, tc.want)
			}
			if caps.Identity != IdentityKitty || !caps.PixelMouse {
				t.Fatalf("the override must not skip the other probes: %+v", caps)
			}
			if term.sawGraphicsQuery() != tc.probe {
				t.Fatalf("graphics query sent = %v, want %v", term.sawGraphicsQuery(), tc.probe)
			}
		})
	}

	if caps := ProbeCapabilities(nil, nil, envFrom(map[string]string{"KERNEL_BROWSER_FRAMES": "file"})); caps.Transport != TransportFile {
		t.Fatalf("override without a terminal: Transport = %v", caps.Transport)
	}
}

func TestProbeTerminalSkipsMediumProbeOverSSH(t *testing.T) {
	term := newFakeTerm(t, fakeTermConfig{
		xtversion: "ghostty 1.4.0", mode1016: "2", mode2048: "2",
		graphics: true, acceptShm: true, acceptFile: true,
	})
	caps, _ := ProbeTerminal(term.in, term.out, envFrom(map[string]string{"SSH_CONNECTION": "10.0.0.1 50000 10.0.0.2 22"}))
	want := Capabilities{Identity: IdentityGhostty, PixelMouse: true, InBandResize: true, Transport: TransportInline}
	if caps != want {
		t.Fatalf("caps = %+v, want %+v", caps, want)
	}
	if term.sawGraphicsQuery() {
		t.Fatal("a remote terminal was asked to open files on this machine")
	}
}

func TestProbeTerminalThroughTmux(t *testing.T) {
	for _, keyFraming := range []bool{false, true} {
		t.Run(fmt.Sprintf("keyFraming=%v", keyFraming), func(t *testing.T) {
			term := newFakeTerm(t, fakeTermConfig{
				xtversion: "tmux 3.4",
				tmux:      true, keyFraming: keyFraming,
				graphics: true, acceptShm: true, acceptFile: true,
			})
			env := envFrom(map[string]string{
				"TMUX":            "/tmp/tmux-501/default,4242,0",
				"TERM":            "tmux-256color",
				"TERM_PROGRAM":    "tmux",
				"KITTY_WINDOW_ID": "7",
			})
			caps, unread := ProbeTerminal(term.in, term.out, env)
			want := Capabilities{Identity: IdentityKitty, Transport: bestLocalTransport(), Tmux: true}
			if caps != want {
				t.Fatalf("caps = %+v, want %+v", caps, want)
			}
			if len(unread) != 0 {
				t.Fatalf("unread = %q", unread)
			}
			raw := term.rawOutput()
			if !bytes.Contains(raw, []byte("\x1bPtmux;\x1b\x1b_Gi=")) {
				t.Fatalf("graphics queries were not wrapped in tmux passthrough: %q", raw)
			}
			if bytes.Contains(bytes.ReplaceAll(raw, []byte("\x1b\x1b_G"), nil), []byte("\x1b_G")) {
				t.Fatalf("a graphics query bypassed tmux passthrough: %q", raw)
			}
		})
	}
}

func TestProbeTerminalTmuxWithoutPassthroughStaysInline(t *testing.T) {
	// allow-passthrough off: tmux swallows the wrapped queries.
	term := newFakeTerm(t, fakeTermConfig{xtversion: "tmux 3.4", tmux: true})
	env := envFrom(map[string]string{"TMUX": "/tmp/tmux-501/default,4242,0", "GHOSTTY_RESOURCES_DIR": "/usr/share/ghostty"})
	caps, _ := ProbeTerminal(term.in, term.out, env)
	want := Capabilities{Identity: IdentityGhostty, Transport: TransportInline, Tmux: true}
	if caps != want {
		t.Fatalf("caps = %+v, want %+v", caps, want)
	}
	for _, path := range term.graphicsPayloadPaths() {
		if _, err := os.Stat(path); !os.IsNotExist(err) {
			t.Errorf("unanswered probe payload %s was not removed (err=%v)", path, err)
		}
	}
}

func TestProbeTerminalReturnsInterleavedInput(t *testing.T) {
	term := newFakeTerm(t, fakeTermConfig{
		xtversion: "ghostty 1.4.0", mode1016: "2", mode2048: "2",
		graphics: true, acceptFile: true,
		typeahead: "ab\x1b[A",
	})
	caps, unread := ProbeTerminal(term.in, term.out, envFrom(nil))
	if caps.Identity != IdentityGhostty || !caps.PixelMouse {
		t.Fatalf("typed input disturbed the probe: %+v", caps)
	}
	if string(unread) != "ab\x1b[A" {
		t.Fatalf("unread = %q, want the typed input and nothing else", unread)
	}
}

// fdReader exposes a file's descriptor but not its deadline support.
type fdReader struct{ f *os.File }

func (r fdReader) Read(p []byte) (int, error) { return r.f.Read(p) }
func (r fdReader) Fd() uintptr                { return r.f.Fd() }

func TestProbeTerminalSelectsOnPlainDescriptors(t *testing.T) {
	if _, err := waitReadable(0, 0); err != nil {
		t.Skipf("no descriptor polling on %s", runtime.GOOS)
	}
	term := newFakeTerm(t, fakeTermConfig{
		xtversion: "rex 0.1.0", mode1016: "2", mode2048: "2",
		graphics: true, acceptShm: true, acceptFile: true,
	})
	in := fdReader{term.in}
	if _, ok := newProbeSource(in).(selectSource); !ok {
		t.Fatalf("probe source is %T, want selectSource", newProbeSource(in))
	}
	caps, unread := ProbeTerminal(in, term.out, envFrom(nil))
	want := Capabilities{Identity: IdentityRex, PixelMouse: true, InBandResize: true, Transport: bestLocalTransport()}
	if caps != want {
		t.Fatalf("caps = %+v, want %+v", caps, want)
	}
	if len(unread) != 0 {
		t.Fatalf("unread = %q", unread)
	}
}

func TestProbeTerminalSelectTimesOutWithoutConsuming(t *testing.T) {
	if _, err := waitReadable(0, 0); err != nil {
		t.Skipf("no descriptor polling on %s", runtime.GOOS)
	}
	term := newFakeTerm(t, fakeTermConfig{silent: true})
	caps, _ := ProbeTerminal(fdReader{term.in}, term.out, envFrom(map[string]string{"TERM": "xterm-kitty"}))
	if caps.Identity != IdentityKitty || caps.Transport != TransportInline {
		t.Fatalf("caps = %+v", caps)
	}
	term.reply("late")
	got := make([]byte, 16)
	n, err := term.in.Read(got)
	if err != nil || string(got[:n]) != "late" {
		t.Fatalf("input after the probe = %q, %v; want it intact", got[:n], err)
	}
}

// pumpReader implements only Read and TimeoutReader, like a reader fed by an
// existing stdin pump.
type pumpReader struct {
	f     *os.File
	calls int
}

func (r *pumpReader) Read(p []byte) (int, error) { return r.f.Read(p) }

func (r *pumpReader) ReadTimeout(p []byte, timeout time.Duration) (int, error) {
	r.calls++
	if err := r.f.SetReadDeadline(time.Now().Add(timeout)); err != nil {
		return 0, err
	}
	n, err := r.f.Read(p)
	_ = r.f.SetReadDeadline(time.Time{})
	return n, err
}

func TestProbeTerminalUsesTimeoutReader(t *testing.T) {
	term := newFakeTerm(t, fakeTermConfig{
		xtversion: "libghostty", mode1016: "2", mode2048: "4",
		graphics: true, acceptFile: true,
	})
	in := &pumpReader{f: term.in}
	caps, unread := ProbeTerminal(in, term.out, envFrom(nil))
	want := Capabilities{Identity: IdentityLibGhostty, PixelMouse: true, InBandResize: false, Transport: TransportFile}
	if caps != want {
		t.Fatalf("caps = %+v, want %+v", caps, want)
	}
	if in.calls == 0 {
		t.Fatal("ReadTimeout was never called")
	}
	if len(unread) != 0 {
		t.Fatalf("unread = %q", unread)
	}
}

func TestProbeTerminalStartsNoGoroutinesAndStealsNoInput(t *testing.T) {
	in, replyW, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	defer in.Close()
	defer replyW.Close()
	queryR, out, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	defer queryR.Close()
	defer out.Close()

	before := runtime.NumGoroutine()
	caps, unread := ProbeTerminal(in, out, envFrom(map[string]string{"TERM_PROGRAM": "rex"}))
	if after := runtime.NumGoroutine(); after > before {
		t.Fatalf("probe left %d goroutines running", after-before)
	}
	if caps.Identity != IdentityRex || len(unread) != 0 {
		t.Fatalf("caps = %+v, unread = %q", caps, unread)
	}

	// A reply that shows up after the deadline belongs to the caller, and the
	// probe's read deadline must not linger on the file.
	const late = "\x1b[?62;22ckeys"
	if _, err := io.WriteString(replyW, late); err != nil {
		t.Fatal(err)
	}
	got := make([]byte, 64)
	n, err := in.Read(got)
	if err != nil {
		t.Fatalf("read after the probe failed: %v", err)
	}
	if string(got[:n]) != late {
		t.Fatalf("input after the probe = %q, want %q", got[:n], late)
	}
}

func TestProbeTerminalStopsOnInputError(t *testing.T) {
	in, replyW, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	defer in.Close()
	_ = replyW.Close()

	var out bytes.Buffer
	start := time.Now()
	caps, _ := ProbeTerminal(in, &out, envFrom(map[string]string{"TERM_PROGRAM": "kitty"}))
	if elapsed := time.Since(start); elapsed > probeStepTimeout {
		t.Fatalf("a closed input still waited %v", elapsed)
	}
	want := Capabilities{Identity: IdentityKitty, PixelMouse: true, InBandResize: true, Transport: TransportInline}
	if caps != want {
		t.Fatalf("caps = %+v, want %+v", caps, want)
	}
}
