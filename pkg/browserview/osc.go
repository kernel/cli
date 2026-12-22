package browserview

import (
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"
)

const (
	OSC7501AppName        = "kernel"
	osc7501MaxSeqBytes    = 4096
	osc7501MaxMsgDecoded  = 2048
	osc7501MaxTitleDecode = 192
)

type ProgramState string

const (
	StateIdle    ProgramState = "idle"
	StateWorking ProgramState = "working"
	StateDone    ProgramState = "done"
	StateBlocked ProgramState = "blocked"
	StateError   ProgramState = "error"
	StateClear   ProgramState = "clear"
)

type BlockedKind string

const (
	KindNone       BlockedKind = ""
	KindPermission BlockedKind = "permission"
	KindQuestion   BlockedKind = "question"
	KindAuth       BlockedKind = "auth"
)

type StatusReport struct {
	State    ProgramState
	ID       string
	Kind     BlockedKind
	Progress int // -1 means omit
	App      string
	Title    string
	Msg      string
}

// SanitizeSingleLine removes ASCII and C1 control characters per OSC 7501/7577/2 rules.
func SanitizeSingleLine(s string) string {
	var b strings.Builder
	b.Grow(len(s))
	for _, r := range s {
		if r <= 0x1f || r == 0x7f || (r >= 0x80 && r <= 0x9f) {
			if r == '\n' || r == '\r' || r == '\t' {
				b.WriteByte(' ')
			}
			continue
		}
		b.WriteRune(r)
	}
	return strings.TrimSpace(b.String())
}

func truncateUTF8(s string, maxBytes int) string {
	if len(s) <= maxBytes {
		return s
	}
	// Trim cleanly on rune boundary.
	n := 0
	for i := range s {
		if i > maxBytes {
			break
		}
		n = i
	}
	return s[:n]
}

// EncodeOSC7501 builds a Rex Program Status Protocol (OSC 7501) escape sequence.
// Every report replaces the terminal's stored record for that id, so app is repeated.
func EncodeOSC7501(r StatusReport) string {
	if r.State == "" {
		return ""
	}
	parts := make([]string, 0, 7)
	parts = append(parts, "state="+string(r.State))
	if r.ID != "" {
		parts = append(parts, "id="+r.ID)
	}
	if r.State == StateClear {
		return "\x1b]7501;" + strings.Join(parts, ":") + "\x1b\\"
	}
	if r.State == StateBlocked && r.Kind != KindNone {
		parts = append(parts, "kind="+string(r.Kind))
	}
	if (r.State == StateWorking || r.State == StateBlocked) && r.Progress >= 0 && r.Progress <= 100 {
		parts = append(parts, fmt.Sprintf("progress=%d", r.Progress))
	}
	app := r.App
	if app == "" {
		app = OSC7501AppName
	}
	parts = append(parts, "app="+app)

	if cleanTitle := truncateUTF8(SanitizeSingleLine(r.Title), osc7501MaxTitleDecode); cleanTitle != "" {
		parts = append(parts, "title="+base64.StdEncoding.EncodeToString([]byte(cleanTitle)))
	}
	if cleanMsg := truncateUTF8(SanitizeSingleLine(r.Msg), osc7501MaxMsgDecoded); cleanMsg != "" {
		encoded := base64.StdEncoding.EncodeToString([]byte(cleanMsg))
		seq := "\x1b]7501;" + strings.Join(append(parts, "msg="+encoded), ":") + "\x1b\\"
		if len(seq) <= osc7501MaxSeqBytes {
			return seq
		}
		// Shrink message to guarantee total sequence stays under the 4096-byte hard cap.
		baseLen := len("\x1b]7501;" + strings.Join(parts, ":") + ":msg=\x1b\\")
		availEncoded := osc7501MaxSeqBytes - baseLen
		availDecoded := (availEncoded / 4) * 3
		if availDecoded > 0 {
			shortMsg := truncateUTF8(cleanMsg, availDecoded)
			parts = append(parts, "msg="+base64.StdEncoding.EncodeToString([]byte(shortMsg)))
		}
	}
	return "\x1b]7501;" + strings.Join(parts, ":") + "\x1b\\"
}

// EncodeOSC2Title returns an OSC 2 terminal/tab title sequence.
func EncodeOSC2Title(title string) string {
	clean := truncateUTF8(SanitizeSingleLine(title), 120)
	if clean == "" {
		return ""
	}
	return "\x1b]2;" + clean + "\x1b\\"
}

// EncodeOSC52Clipboard copies text to the connected terminal client's clipboard via OSC 52.
func EncodeOSC52Clipboard(text string) string {
	if text == "" {
		return ""
	}
	return "\x1b]52;c;" + base64.StdEncoding.EncodeToString([]byte(text)) + "\x1b\\"
}

// EncodeOSC8Link formats a clickable terminal hyperlink via OSC 8.
func EncodeOSC8Link(url, label string) string {
	cleanURL := SanitizeSingleLine(url)
	cleanLabel := SanitizeSingleLine(label)
	if cleanURL == "" || cleanLabel == "" {
		return cleanLabel
	}
	return "\x1b]8;;" + cleanURL + "\x1b\\" + cleanLabel + "\x1b]8;;\x1b\\"
}

// ResumeReporter manages OSC 7577 Program Resume Protocol reporting.
// The token is captured once and scrubbed from the process environment.
type ResumeReporter struct {
	token string
}

// NewResumeReporterFromEnv reads OSC7577_TOKEN and unsets it from the environment.
func NewResumeReporterFromEnv() *ResumeReporter {
	tok := os.Getenv("OSC7577_TOKEN")
	if tok != "" {
		_ = os.Unsetenv("OSC7577_TOKEN")
	}
	return &ResumeReporter{token: tok}
}

// NewResumeReporter creates a reporter with an explicit token (useful for testing).
func NewResumeReporter(token string) *ResumeReporter {
	return &ResumeReporter{token: token}
}

// Enabled reports whether the terminal supplied an OSC7577_TOKEN.
func (r *ResumeReporter) Enabled() bool {
	return r != nil && r.token != ""
}

// Report constructs a signed OSC 7577 resume sequence for argv (and optional absolute cwd).
func (r *ResumeReporter) Report(pid int, now time.Time, argv []string, cwd string) (string, bool) {
	if !r.Enabled() || pid <= 0 || len(argv) == 0 {
		return "", false
	}
	first := SanitizeSingleLine(argv[0])
	if first == "" || strings.HasPrefix(first, "-") {
		return "", false
	}
	encodedArgs := make([]string, 0, len(argv))
	for _, arg := range argv {
		clean := SanitizeSingleLine(arg)
		encodedArgs = append(encodedArgs, base64.StdEncoding.EncodeToString([]byte(clean)))
	}
	body := fmt.Sprintf("pid=%d:time=%d:argv=%s", pid, now.Unix(), strings.Join(encodedArgs, ","))
	if cwd != "" && filepath.IsAbs(cwd) {
		cleanCwd := SanitizeSingleLine(cwd)
		if cleanCwd != "" {
			body += ":cwd=" + base64.StdEncoding.EncodeToString([]byte(cleanCwd))
		}
	}
	return r.sign(body), true
}

// Clear constructs a signed OSC 7577 clear=1 sequence so the terminal stops resuming.
func (r *ResumeReporter) Clear(pid int, now time.Time) (string, bool) {
	if !r.Enabled() || pid <= 0 {
		return "", false
	}
	body := fmt.Sprintf("pid=%d:time=%d:clear=1", pid, now.Unix())
	return r.sign(body), true
}

func (r *ResumeReporter) sign(body string) string {
	sum := sha256.Sum256([]byte(body + ":" + r.token))
	return "\x1b]7577;" + body + ":mac=" + hex.EncodeToString(sum[:]) + "\x1b\\"
}
