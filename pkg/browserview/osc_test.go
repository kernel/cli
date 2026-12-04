package browserview

import (
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestEncodeOSC7501(t *testing.T) {
	t.Run("working status repeats app and base64-encodes sanitized msg", func(t *testing.T) {
		seq := EncodeOSC7501(StatusReport{
			State:    StateWorking,
			Progress: 42,
			Msg:      "Loading\nhttps://example.com\x07",
		})
		assert.True(t, strings.HasPrefix(seq, "\x1b]7501;"))
		assert.True(t, strings.HasSuffix(seq, "\x1b\\"))
		assert.Contains(t, seq, "state=working")
		assert.Contains(t, seq, "progress=42")
		assert.Contains(t, seq, "app=kernel")

		expectedMsg := base64.StdEncoding.EncodeToString([]byte("Loading https://example.com"))
		assert.Contains(t, seq, "msg="+expectedMsg)
	})

	t.Run("blocked auth carries kind", func(t *testing.T) {
		seq := EncodeOSC7501(StatusReport{
			State:    StateBlocked,
			Kind:     KindAuth,
			Progress: -1,
			Msg:      "CAPTCHA required",
		})
		assert.Contains(t, seq, "state=blocked:kind=auth:app=kernel:msg=")
		assert.NotContains(t, seq, "progress=")
	})

	t.Run("clear omits app and msg", func(t *testing.T) {
		assert.Equal(t, "\x1b]7501;state=clear\x1b\\", EncodeOSC7501(StatusReport{State: StateClear}))
	})

	t.Run("enforces 4096-byte hard limit", func(t *testing.T) {
		huge := strings.Repeat("a", 5000)
		seq := EncodeOSC7501(StatusReport{
			State:    StateWorking,
			Progress: -1,
			Title:    strings.Repeat("t", 400),
			Msg:      huge,
		})
		assert.LessOrEqual(t, len(seq), osc7501MaxSeqBytes)
	})
}

func TestResumeReporterOSC7577(t *testing.T) {
	const token = "secret-test-token-123456"
	t.Setenv("OSC7577_TOKEN", token)

	rep := NewResumeReporterFromEnv()
	require.True(t, rep.Enabled())
	assert.Empty(t, os.Getenv("OSC7577_TOKEN"), "OSC7577_TOKEN must be scrubbed from env")

	now := time.Unix(1795543200, 0)
	argv := []string{"kernel", "browsers", "attach", "ses_abc-123"}
	seq, ok := rep.Report(4242, now, argv, "/tmp")
	require.True(t, ok)

	require.True(t, strings.HasPrefix(seq, "\x1b]7577;"))
	require.True(t, strings.HasSuffix(seq, "\x1b\\"))
	inner := strings.TrimSuffix(strings.TrimPrefix(seq, "\x1b]7577;"), "\x1b\\")

	macIdx := strings.LastIndex(inner, ":mac=")
	require.Greater(t, macIdx, 0)
	body := inner[:macIdx]
	gotMac := inner[macIdx+len(":mac="):]

	wantSum := sha256.Sum256([]byte(body + ":" + token))
	assert.Equal(t, hex.EncodeToString(wantSum[:]), gotMac)

	// Verify argv base64 decoding roundtrip.
	assert.Contains(t, body, "pid=4242:time=1795543200:argv=")
	assert.Contains(t, body, base64.StdEncoding.EncodeToString([]byte("ses_abc-123")))

	// Verify clear=1 signing.
	clearSeq, ok := rep.Clear(4242, now)
	require.True(t, ok)
	assert.Contains(t, clearSeq, "pid=4242:time=1795543200:clear=1:mac=")
}

func TestResumeReporterRejectsUnsafeArgv(t *testing.T) {
	rep := NewResumeReporter("tok")
	_, ok := rep.Report(123, time.Now(), []string{"-flag"}, "")
	assert.False(t, ok)
	_, ok = rep.Report(0, time.Now(), []string{"kernel"}, "")
	assert.False(t, ok)
}

func TestEncodeOSC2Title(t *testing.T) {
	assert.Equal(t, "\x1b]2;Hello World\x1b\\", EncodeOSC2Title("Hello\n\x1bWorld\x07"))
}

func TestEncodeOSC52AndOSC8(t *testing.T) {
	u := "https://live.example.com/view?jwt=abc"
	assert.Equal(t, "\x1b]52;c;"+base64.StdEncoding.EncodeToString([]byte(u))+"\x1b\\", EncodeOSC52Clipboard(u))
	assert.Equal(t, "\x1b]8;;"+u+"\x1b\\[Open Live View]\x1b]8;;\x1b\\", EncodeOSC8Link(u, "[Open Live View]"))
}
