package browserview

import (
	"bytes"
	"encoding/base64"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/klauspost/compress/zlib"
)

type testAPC struct {
	keys    map[string]string
	payload string
}

// unwrapTmux reverses TmuxWrapper.Wrap for a stream of wrapped sequences and
// fails the test if anything sits outside a passthrough envelope.
func unwrapTmux(t *testing.T, data []byte) []byte {
	t.Helper()
	var out []byte
	for len(data) > 0 {
		if !bytes.HasPrefix(data, []byte("\x1bPtmux;")) {
			t.Fatalf("bytes outside tmux passthrough: %q", truncateForLog(data))
		}
		data = data[len("\x1bPtmux;"):]
		closed := false
		for len(data) > 0 && !closed {
			switch {
			case bytes.HasPrefix(data, []byte("\x1b\x1b")):
				out = append(out, 0x1b)
				data = data[2:]
			case bytes.HasPrefix(data, []byte("\x1b\\")):
				data = data[2:]
				closed = true
			case data[0] == 0x1b:
				t.Fatalf("undoubled ESC inside tmux passthrough: %q", truncateForLog(data))
			default:
				out = append(out, data[0])
				data = data[1:]
			}
		}
		if !closed {
			t.Fatal("unterminated tmux passthrough")
		}
	}
	return out
}

func truncateForLog(b []byte) []byte {
	if len(b) > 64 {
		return b[:64]
	}
	return b
}

// splitAPCs parses a run of Kitty graphics APC sequences.
func splitAPCs(t *testing.T, data []byte) []testAPC {
	t.Helper()
	var apcs []testAPC
	for len(data) > 0 {
		if !bytes.HasPrefix(data, []byte("\x1b_G")) {
			t.Fatalf("expected APC, got %q", truncateForLog(data))
		}
		end := bytes.Index(data, []byte("\x1b\\"))
		if end < 0 {
			t.Fatal("unterminated APC")
		}
		control, payload, _ := strings.Cut(string(data[3:end]), ";")
		apc := testAPC{keys: map[string]string{}, payload: payload}
		for _, kv := range strings.Split(control, ",") {
			k, v, ok := strings.Cut(kv, "=")
			if !ok {
				t.Fatalf("malformed control key %q in %q", kv, control)
			}
			apc.keys[k] = v
		}
		apcs = append(apcs, apc)
		data = data[end+2:]
	}
	return apcs
}

func wantKeys(t *testing.T, got map[string]string, want map[string]string) {
	t.Helper()
	if len(got) != len(want) {
		t.Fatalf("control keys = %v, want %v", got, want)
	}
	for k, v := range want {
		if got[k] != v {
			t.Fatalf("control key %s = %q, want %q (all keys %v)", k, got[k], v, got)
		}
	}
}

func inflateInline(t *testing.T, apcs []testAPC) []byte {
	t.Helper()
	var encoded strings.Builder
	for i, apc := range apcs {
		if len(apc.payload) > inlineChunkSize {
			t.Fatalf("chunk %d carries %d base64 bytes, max %d", i, len(apc.payload), inlineChunkSize)
		}
		wantMore := "1"
		if i == len(apcs)-1 {
			wantMore = "0"
		}
		if apc.keys["m"] != wantMore {
			t.Fatalf("chunk %d of %d has m=%q", i, len(apcs), apc.keys["m"])
		}
		if i > 0 && len(apc.keys) != 1 {
			t.Fatalf("continuation chunk %d repeats control keys: %v", i, apc.keys)
		}
		if i < len(apcs)-1 && len(apc.payload)%4 != 0 {
			t.Fatalf("chunk %d length %d is not a multiple of 4", i, len(apc.payload))
		}
		encoded.WriteString(apc.payload)
	}
	compressed, err := base64.StdEncoding.DecodeString(encoded.String())
	if err != nil {
		t.Fatalf("payload is not valid base64: %v", err)
	}
	zr, err := zlib.NewReader(bytes.NewReader(compressed))
	if err != nil {
		t.Fatalf("payload is not zlib: %v", err)
	}
	raw, err := io.ReadAll(zr)
	if err != nil {
		t.Fatalf("inflate: %v", err)
	}
	return raw
}

// noiseRGB is incompressible enough to force multi-chunk inline payloads.
func noiseRGB(w, h int) []byte {
	rgb := make([]byte, w*h*3)
	state := uint32(0x9e3779b9)
	for i := range rgb {
		state ^= state << 13
		state ^= state >> 17
		state ^= state << 5
		rgb[i] = byte(state)
	}
	return rgb
}

func handoffFiles(t *testing.T, dir string) []string {
	t.Helper()
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatalf("read %s: %v", dir, err)
	}
	var names []string
	for _, entry := range entries {
		names = append(names, entry.Name())
	}
	return names
}

func newTestWriter(t *testing.T, transport FrameTransport, wrapper TmuxWrapper) (*PayloadWriter, string) {
	t.Helper()
	dir := t.TempDir()
	p := NewPayloadWriter(transport, wrapper)
	p.transport = transport
	p.shmDir = dir
	p.tmpDir = dir
	t.Cleanup(p.Close)
	return p, dir
}

func TestFrameTransportString(t *testing.T) {
	for transport, want := range map[FrameTransport]string{
		TransportInline:    "inline",
		TransportFile:      "file",
		TransportShm:       "shm",
		FrameTransport(42): "inline",
	} {
		if got := transport.String(); got != want {
			t.Errorf("FrameTransport(%d).String() = %q, want %q", int(transport), got, want)
		}
	}
	var zero FrameTransport
	if zero != TransportInline {
		t.Fatal("the zero FrameTransport must be inline")
	}
}

func TestParseFrameTransport(t *testing.T) {
	cases := []struct {
		in   string
		want FrameTransport
		ok   bool
	}{
		{"shm", TransportShm, true},
		{"shared", TransportShm, true},
		{" FILE ", TransportFile, true},
		{"inline", TransportInline, true},
		{"", TransportInline, false},
		{"auto", TransportInline, false},
	}
	for _, tc := range cases {
		got, ok := ParseFrameTransport(tc.in)
		if got != tc.want || ok != tc.ok {
			t.Errorf("ParseFrameTransport(%q) = %v, %v; want %v, %v", tc.in, got, ok, tc.want, tc.ok)
		}
	}
}

func TestNewPayloadWriterFallsBackWithoutShm(t *testing.T) {
	p := NewPayloadWriter(TransportShm, TmuxWrapper{})
	want := TransportShm
	if shmPayloadDir() == "" {
		want = TransportFile
	}
	if p.Transport() != want {
		t.Fatalf("Transport() = %v, want %v", p.Transport(), want)
	}
	if got := NewPayloadWriter(FrameTransport(42), TmuxWrapper{}).Transport(); got != TransportInline {
		t.Fatalf("unknown transport resolved to %v, want inline", got)
	}
}

func TestEncodeKittyImageInlineSingleChunk(t *testing.T) {
	p, dir := newTestWriter(t, TransportInline, TmuxWrapper{})
	rgb := bytes.Repeat([]byte{10, 20, 30}, 4*2)

	out, err := p.EncodeKittyImage(7, 3, rgb, 4, 2, 5, 9, 12, 6, 0, 0)
	if err != nil {
		t.Fatal(err)
	}
	const cursor = "\x1b[9;5H"
	if !bytes.HasPrefix(out, []byte(cursor)) {
		t.Fatalf("output does not start by moving to row 9 col 5: %q", truncateForLog(out))
	}
	apcs := splitAPCs(t, out[len(cursor):])
	if len(apcs) != 1 {
		t.Fatalf("got %d APCs, want 1", len(apcs))
	}
	wantKeys(t, apcs[0].keys, map[string]string{
		"a": "T", "f": "24", "s": "4", "v": "2", "o": "z", "t": "d",
		"i": "7", "p": "3", "c": "12", "r": "6", "C": "1", "q": "2", "m": "0",
	})
	if got := inflateInline(t, apcs); !bytes.Equal(got, rgb) {
		t.Fatal("inline payload does not round-trip to the source pixels")
	}
	if files := handoffFiles(t, dir); len(files) != 0 {
		t.Fatalf("inline transport created files: %v", files)
	}
}

func TestEncodeKittyImageInlineChunksLargePayloads(t *testing.T) {
	p, _ := newTestWriter(t, TransportInline, TmuxWrapper{})
	rgb := noiseRGB(96, 64)

	out, err := p.EncodeKittyImage(1, 1, rgb, 96, 64, 0, 0, 0, 0, 0, 0)
	if err != nil {
		t.Fatal(err)
	}
	apcs := splitAPCs(t, out)
	if len(apcs) < 3 {
		t.Fatalf("got %d chunks for %d noisy bytes, want several", len(apcs), len(rgb))
	}
	for i, apc := range apcs[:len(apcs)-1] {
		if len(apc.payload) != inlineChunkSize {
			t.Fatalf("chunk %d is %d bytes, want full %d", i, len(apc.payload), inlineChunkSize)
		}
	}
	wantKeys(t, apcs[0].keys, map[string]string{
		"a": "T", "f": "24", "s": "96", "v": "64", "o": "z", "t": "d",
		"i": "1", "p": "1", "C": "1", "q": "2", "m": "1",
	})
	if got := inflateInline(t, apcs); !bytes.Equal(got, rgb) {
		t.Fatal("chunked payload does not round-trip to the source pixels")
	}

	// The compressor is reused between frames; a second frame must stand alone.
	second := bytes.Repeat([]byte{1, 2, 3}, 96*64)
	out, err = p.EncodeKittyImage(1, 1, second, 96, 64, 0, 0, 0, 0, 0, 0)
	if err != nil {
		t.Fatal(err)
	}
	if got := inflateInline(t, splitAPCs(t, out)); !bytes.Equal(got, second) {
		t.Fatal("second frame does not round-trip after compressor reuse")
	}
}

func TestEncodeKittyImagePlacementKeys(t *testing.T) {
	p, _ := newTestWriter(t, TransportInline, TmuxWrapper{})
	rgb := []byte{1, 2, 3}

	out, err := p.EncodeKittyImage(9, 0, rgb, 1, 1, 0, 4, 0, 0, 3, 11)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.HasPrefix(out, []byte("\x1b_G")) {
		t.Fatalf("cursor moved although startCol is 0: %q", truncateForLog(out))
	}
	wantKeys(t, splitAPCs(t, out)[0].keys, map[string]string{
		"a": "T", "f": "24", "s": "1", "v": "1", "o": "z", "t": "d",
		"i": "9", "X": "3", "Y": "11", "C": "1", "q": "2", "m": "0",
	})

	out, err = p.EncodeKittyImage(9, 2, rgb, 1, 1, 1, 1, 0, 5, 0, 7)
	if err != nil {
		t.Fatal(err)
	}
	const cursor = "\x1b[1;1H"
	if !bytes.HasPrefix(out, []byte(cursor)) {
		t.Fatalf("missing cursor move: %q", truncateForLog(out))
	}
	wantKeys(t, splitAPCs(t, out[len(cursor):])[0].keys, map[string]string{
		"a": "T", "f": "24", "s": "1", "v": "1", "o": "z", "t": "d",
		"i": "9", "p": "2", "r": "5", "Y": "7", "C": "1", "q": "2", "m": "0",
	})
}

func TestEncodeKittyImageRejectsBadInput(t *testing.T) {
	p, dir := newTestWriter(t, TransportFile, TmuxWrapper{})
	cases := []struct {
		name string
		rgb  []byte
		w, h int
	}{
		{"zero width", nil, 0, 4},
		{"negative height", nil, 4, -1},
		{"short buffer", make([]byte, 11), 2, 2},
		{"rgba buffer", make([]byte, 16), 2, 2},
	}
	for _, tc := range cases {
		if _, err := p.EncodeKittyImage(1, 1, tc.rgb, tc.w, tc.h, 1, 1, 0, 0, 0, 0); err == nil {
			t.Errorf("%s: expected an error", tc.name)
		}
	}
	if files := handoffFiles(t, dir); len(files) != 0 {
		t.Fatalf("rejected input left files behind: %v", files)
	}
}

func TestEncodeKittyImageFileTransport(t *testing.T) {
	p, dir := newTestWriter(t, TransportFile, TmuxWrapper{})
	rgb := noiseRGB(32, 16)

	out, err := p.EncodeKittyImage(4, 1, rgb, 32, 16, 2, 3, 8, 4, 5, 6)
	if err != nil {
		t.Fatal(err)
	}
	const cursor = "\x1b[3;2H"
	if !bytes.HasPrefix(out, []byte(cursor)) {
		t.Fatalf("missing cursor move: %q", truncateForLog(out))
	}
	apcs := splitAPCs(t, out[len(cursor):])
	if len(apcs) != 1 {
		t.Fatalf("file transport emitted %d APCs, want exactly 1", len(apcs))
	}
	wantKeys(t, apcs[0].keys, map[string]string{
		"a": "T", "f": "24", "s": "32", "v": "16", "t": "t",
		"i": "4", "p": "1", "c": "8", "r": "4", "X": "5", "Y": "6", "C": "1", "q": "2",
	})
	name, err := base64.StdEncoding.DecodeString(apcs[0].payload)
	if err != nil {
		t.Fatalf("payload is not base64: %v", err)
	}
	path := string(name)
	if filepath.Dir(path) != dir {
		t.Fatalf("handoff %q is not in the temp dir %q", path, dir)
	}
	base := filepath.Base(path)
	wantPrefix := fmt.Sprintf("tty-graphics-protocol-kernel-%d-", os.Getpid())
	if !strings.HasPrefix(base, wantPrefix) || !strings.HasSuffix(base, ".rgb") {
		t.Fatalf("handoff name %q, want %s<seq>.rgb", base, wantPrefix)
	}
	got, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("handoff file unreadable: %v", err)
	}
	if !bytes.Equal(got, rgb) {
		t.Fatal("handoff file does not hold the raw RGB24 pixels")
	}
	if info, err := os.Stat(path); err != nil {
		t.Fatal(err)
	} else if perm := info.Mode().Perm(); perm&0o077 != 0 && os.PathSeparator == '/' {
		t.Fatalf("handoff file mode %v is readable by others", perm)
	}
}

func TestEncodeKittyImageShmTransport(t *testing.T) {
	p, dir := newTestWriter(t, TransportShm, TmuxWrapper{})
	rgb := noiseRGB(8, 8)

	out, err := p.EncodeKittyImage(1002, 1, rgb, 8, 8, 0, 0, 0, 0, 0, 0)
	if err != nil {
		t.Fatal(err)
	}
	apcs := splitAPCs(t, out)
	if len(apcs) != 1 {
		t.Fatalf("shm transport emitted %d APCs, want exactly 1", len(apcs))
	}
	wantKeys(t, apcs[0].keys, map[string]string{
		"a": "T", "f": "24", "s": "8", "v": "8", "t": "s", "i": "1002", "p": "1", "C": "1", "q": "2",
	})
	name, err := base64.StdEncoding.DecodeString(apcs[0].payload)
	if err != nil {
		t.Fatalf("payload is not base64: %v", err)
	}
	wantPrefix := fmt.Sprintf("/kernel-bv-%d-", os.Getpid())
	if !strings.HasPrefix(string(name), wantPrefix) || strings.Count(string(name), "/") != 1 {
		t.Fatalf("shm name %q, want %s<seq>", name, wantPrefix)
	}
	got, err := os.ReadFile(filepath.Join(dir, string(name)))
	if err != nil {
		t.Fatalf("shm object unreadable: %v", err)
	}
	if !bytes.Equal(got, rgb) {
		t.Fatal("shm object does not hold the raw RGB24 pixels")
	}
}

func TestEncodeKittyImageRealShm(t *testing.T) {
	if shmPayloadDir() == "" {
		t.Skip("no /dev/shm on this platform")
	}
	p := NewPayloadWriter(TransportShm, TmuxWrapper{})
	defer p.Close()
	if p.Transport() != TransportShm {
		t.Fatalf("Transport() = %v, want shm", p.Transport())
	}
	rgb := noiseRGB(16, 4)
	out, err := p.EncodeKittyImage(1, 1, rgb, 16, 4, 1, 1, 0, 0, 0, 0)
	if err != nil {
		t.Fatal(err)
	}
	apcs := splitAPCs(t, out[len("\x1b[1;1H"):])
	name, _ := base64.StdEncoding.DecodeString(apcs[0].payload)
	path := "/dev/shm" + string(name)
	got, err := os.ReadFile(path)
	if err != nil || !bytes.Equal(got, rgb) {
		t.Fatalf("shm object %s: err=%v, matches=%v", path, err, bytes.Equal(got, rgb))
	}
	p.Close()
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Fatalf("Close left %s behind (err=%v)", path, err)
	}
}

func TestEncodeKittyImageDistinctHandoffPerCall(t *testing.T) {
	a, dir := newTestWriter(t, TransportFile, TmuxWrapper{})
	b := NewPayloadWriter(TransportFile, TmuxWrapper{})
	b.tmpDir = dir
	t.Cleanup(b.Close)

	rgb := []byte{1, 2, 3}
	for i := 0; i < 5; i++ {
		for _, p := range []*PayloadWriter{a, b} {
			if _, err := p.EncodeKittyImage(1, 1, rgb, 1, 1, 0, 0, 0, 0, 0, 0); err != nil {
				t.Fatal(err)
			}
		}
	}
	if files := handoffFiles(t, dir); len(files) != 10 {
		t.Fatalf("two writers sharing a directory produced %d files, want 10", len(files))
	}
}

func TestEncodeKittyImageFallsBackToInlineWhenHandoffFails(t *testing.T) {
	p, dir := newTestWriter(t, TransportShm, TmuxWrapper{})
	p.shmDir = filepath.Join(dir, "missing")
	rgb := noiseRGB(4, 4)

	out, err := p.EncodeKittyImage(1, 1, rgb, 4, 4, 0, 0, 0, 0, 0, 0)
	if err != nil {
		t.Fatalf("an unwritable handoff directory must not fail the frame: %v", err)
	}
	apcs := splitAPCs(t, out)
	if apcs[0].keys["t"] != "d" || apcs[0].keys["o"] != "z" {
		t.Fatalf("fallback is not inline: %v", apcs[0].keys)
	}
	if got := inflateInline(t, apcs); !bytes.Equal(got, rgb) {
		t.Fatal("fallback payload does not round-trip")
	}
	if len(p.pending) != 0 {
		t.Fatalf("failed handoff left %d pending entries", len(p.pending))
	}
}

func TestEncodeKittyImageTmuxWrapping(t *testing.T) {
	for _, transport := range []FrameTransport{TransportInline, TransportFile, TransportShm} {
		t.Run(transport.String(), func(t *testing.T) {
			wrapped, _ := newTestWriter(t, transport, TmuxWrapper{Enabled: true})
			rgb := noiseRGB(64, 48)

			out, err := wrapped.EncodeKittyImage(5, 1, rgb, 64, 48, 3, 2, 10, 5, 0, 0)
			if err != nil {
				t.Fatal(err)
			}
			const cursor = "\x1b[2;3H"
			if !bytes.HasPrefix(out, []byte(cursor)) {
				t.Fatalf("cursor move must stay outside passthrough: %q", truncateForLog(out))
			}
			body := out[len(cursor):]
			envelopes := bytes.Count(body, []byte("\x1bPtmux;"))
			apcs := splitAPCs(t, unwrapTmux(t, body))
			if envelopes != len(apcs) {
				t.Fatalf("%d passthrough envelopes for %d APCs; each APC needs its own", envelopes, len(apcs))
			}
			if transport == TransportInline {
				if len(apcs) < 2 {
					t.Fatalf("expected a chunked inline payload, got %d APCs", len(apcs))
				}
				if got := inflateInline(t, apcs); !bytes.Equal(got, rgb) {
					t.Fatal("wrapped inline payload does not round-trip")
				}
			} else if len(apcs) != 1 {
				t.Fatalf("got %d APCs, want 1", len(apcs))
			}
		})
	}
}

func TestDeleteCommands(t *testing.T) {
	plain := NewPayloadWriter(TransportInline, TmuxWrapper{})
	if got := string(plain.DeleteImage(12)); got != "\x1b_Ga=d,d=I,i=12,q=2\x1b\\" {
		t.Fatalf("DeleteImage = %q", got)
	}
	if got := string(plain.DeleteAllImages()); got != "\x1b_Ga=d,d=A,q=2\x1b\\" {
		t.Fatalf("DeleteAllImages = %q", got)
	}

	tmux := NewPayloadWriter(TransportInline, TmuxWrapper{Enabled: true})
	if got := string(tmux.DeleteImage(12)); got != "\x1bPtmux;\x1b\x1b_Ga=d,d=I,i=12,q=2\x1b\x1b\\\x1b\\" {
		t.Fatalf("wrapped DeleteImage = %q", got)
	}
	if got := string(tmux.DeleteAllImages()); got != "\x1bPtmux;\x1b\x1b_Ga=d,d=A,q=2\x1b\x1b\\\x1b\\" {
		t.Fatalf("wrapped DeleteAllImages = %q", got)
	}
}

func TestCleanupStaleRemovesExpiredPayloads(t *testing.T) {
	p, dir := newTestWriter(t, TransportFile, TmuxWrapper{})
	now := time.Unix(1_700_000_000, 0)
	p.now = func() time.Time { return now }
	rgb := []byte{1, 2, 3}
	encode := func() {
		t.Helper()
		if _, err := p.EncodeKittyImage(1, 1, rgb, 1, 1, 0, 0, 0, 0, 0, 0); err != nil {
			t.Fatal(err)
		}
	}

	encode()
	encode()
	now = now.Add(2 * time.Second)
	encode()
	p.CleanupStale()
	if n := len(handoffFiles(t, dir)); n != 3 {
		t.Fatalf("%d files before the TTL, want 3", n)
	}

	now = now.Add(payloadTTL - 2*time.Second)
	p.CleanupStale()
	if n := len(handoffFiles(t, dir)); n != 1 {
		t.Fatalf("%d files after the first two expired, want 1", n)
	}

	// Writing a new payload also sweeps expired ones.
	now = now.Add(payloadTTL)
	encode()
	if n := len(handoffFiles(t, dir)); n != 1 {
		t.Fatalf("%d files after a write swept the expired payload, want 1", n)
	}
	if len(p.pending) != 1 {
		t.Fatalf("%d pending entries, want 1", len(p.pending))
	}
}

func TestCleanupStaleToleratesFilesTheTerminalDeleted(t *testing.T) {
	p, dir := newTestWriter(t, TransportFile, TmuxWrapper{})
	now := time.Unix(1_700_000_000, 0)
	p.now = func() time.Time { return now }
	if _, err := p.EncodeKittyImage(1, 1, []byte{1, 2, 3}, 1, 1, 0, 0, 0, 0, 0, 0); err != nil {
		t.Fatal(err)
	}
	for _, name := range handoffFiles(t, dir) {
		if err := os.Remove(filepath.Join(dir, name)); err != nil {
			t.Fatal(err)
		}
	}
	now = now.Add(payloadTTL)
	p.CleanupStale()
	if len(p.pending) != 0 {
		t.Fatalf("%d pending entries after cleanup, want 0", len(p.pending))
	}
}

func TestPendingPayloadsAreBounded(t *testing.T) {
	p, dir := newTestWriter(t, TransportFile, TmuxWrapper{})
	rgb := []byte{1, 2, 3}
	const extra = 40
	var first string
	for i := 0; i < payloadMaxPending+extra; i++ {
		out, err := p.EncodeKittyImage(1, 1, rgb, 1, 1, 0, 0, 0, 0, 0, 0)
		if err != nil {
			t.Fatal(err)
		}
		if i == 0 {
			name, _ := base64.StdEncoding.DecodeString(splitAPCs(t, out)[0].payload)
			first = string(name)
		}
		if len(p.pending) > payloadMaxPending {
			t.Fatalf("pending queue grew to %d, cap is %d", len(p.pending), payloadMaxPending)
		}
	}
	if n := len(handoffFiles(t, dir)); n != payloadMaxPending {
		t.Fatalf("%d files on disk, want the cap of %d", n, payloadMaxPending)
	}
	if _, err := os.Stat(first); !os.IsNotExist(err) {
		t.Fatalf("the oldest payload should have been evicted first (err=%v)", err)
	}
}

func TestCloseRemovesAllPayloads(t *testing.T) {
	for _, transport := range []FrameTransport{TransportFile, TransportShm} {
		t.Run(transport.String(), func(t *testing.T) {
			p, dir := newTestWriter(t, transport, TmuxWrapper{})
			for i := 0; i < 6; i++ {
				if _, err := p.EncodeKittyImage(1, 1, []byte{1, 2, 3}, 1, 1, 0, 0, 0, 0, 0, 0); err != nil {
					t.Fatal(err)
				}
			}
			if n := len(handoffFiles(t, dir)); n != 6 {
				t.Fatalf("%d files before Close, want 6", n)
			}
			p.Close()
			if files := handoffFiles(t, dir); len(files) != 0 {
				t.Fatalf("Close left files behind: %v", files)
			}
			p.Close()

			if _, err := p.EncodeKittyImage(1, 1, []byte{1, 2, 3}, 1, 1, 0, 0, 0, 0, 0, 0); err != nil {
				t.Fatal(err)
			}
			p.Close()
			if files := handoffFiles(t, dir); len(files) != 0 {
				t.Fatalf("second Close left files behind: %v", files)
			}
		})
	}
}

func TestWritePayloadFileReplacesStaleFilesWithoutFollowingSymlinks(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "payload")
	if err := os.WriteFile(path, []byte("stale contents that are longer"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := writePayloadFile(path, []byte("new")); err != nil {
		t.Fatal(err)
	}
	if got, _ := os.ReadFile(path); string(got) != "new" {
		t.Fatalf("stale file not replaced: %q", got)
	}

	victim := filepath.Join(dir, "victim")
	if err := os.WriteFile(victim, []byte("untouched"), 0o644); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(dir, "link")
	if err := os.Symlink(victim, link); err != nil {
		t.Skipf("symlinks unavailable: %v", err)
	}
	if err := writePayloadFile(link, []byte("pixels")); err != nil {
		t.Fatal(err)
	}
	if got, _ := os.ReadFile(victim); string(got) != "untouched" {
		t.Fatalf("write followed a planted symlink and clobbered its target: %q", got)
	}
	if info, err := os.Lstat(link); err != nil || info.Mode()&os.ModeSymlink != 0 {
		t.Fatalf("symlink was not replaced by a regular file (err=%v)", err)
	}
}

func TestPayloadWriterConcurrentUse(t *testing.T) {
	for _, transport := range []FrameTransport{TransportInline, TransportFile} {
		t.Run(transport.String(), func(t *testing.T) {
			p, dir := newTestWriter(t, transport, TmuxWrapper{Enabled: true})
			var wg sync.WaitGroup
			for g := 0; g < 8; g++ {
				wg.Add(1)
				go func(g int) {
					defer wg.Done()
					rgb := bytes.Repeat([]byte{byte(g), byte(g + 1), byte(g + 2)}, 16*16)
					for i := 0; i < 25; i++ {
						out, err := p.EncodeKittyImage(g+1, 1, rgb, 16, 16, 0, 0, 0, 0, 0, 0)
						if err != nil {
							t.Error(err)
							return
						}
						apcs := splitAPCs(t, unwrapTmux(t, out))
						if transport == TransportInline && !bytes.Equal(inflateInline(t, apcs), rgb) {
							t.Error("concurrent inline frame was corrupted")
							return
						}
						p.CleanupStale()
						_ = p.DeleteImage(g + 1)
					}
				}(g)
			}
			wg.Wait()
			p.Close()
			if files := handoffFiles(t, dir); len(files) != 0 {
				t.Fatalf("Close left files behind: %v", files)
			}
		})
	}
}
