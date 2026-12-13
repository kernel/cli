package browserview

import (
	"bytes"
	"encoding/base64"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/klauspost/compress/zlib"
)

// FrameTransport is the Kitty graphics transmission medium used for pixel data.
type FrameTransport int

const (
	// TransportInline sends zlib-compressed pixels base64-encoded in the escape stream (t=d).
	TransportInline FrameTransport = iota
	// TransportFile hands pixels over in a temp file the terminal deletes once read (t=t).
	TransportFile
	// TransportShm hands pixels over in a POSIX shared memory object (t=s).
	TransportShm
)

func (t FrameTransport) String() string {
	switch t {
	case TransportFile:
		return "file"
	case TransportShm:
		return "shm"
	default:
		return "inline"
	}
}

// ParseFrameTransport parses a KERNEL_BROWSER_FRAMES value (shm, file, or inline).
func ParseFrameTransport(s string) (FrameTransport, bool) {
	switch strings.ToLower(strings.TrimSpace(s)) {
	case "shm", "shared":
		return TransportShm, true
	case "file":
		return TransportFile, true
	case "inline":
		return TransportInline, true
	}
	return TransportInline, false
}

const (
	payloadTTL        = 3 * time.Second
	payloadMaxPending = 1024
	inlineChunkSize   = 4096

	shmPayloadPrefix = "kernel-bv-"
	// Terminals only accept (and delete) t=t files whose name contains tty-graphics-protocol.
	filePayloadPrefix = "tty-graphics-protocol-kernel-"
)

// payloadSeq is process-wide so several writers never collide on a payload name.
var payloadSeq atomic.Uint64

type pendingPayload struct {
	at   time.Time
	path string
}

// PayloadWriter encodes RGB24 images as Kitty graphics commands. With the file and
// shm transports the pixels go into a handoff file and only its name crosses the
// tty. The terminal normally removes each handoff once it has read it; the writer
// tracks them so anything the terminal never consumed is removed after a short TTL
// and on Close. It is safe for concurrent use.
type PayloadWriter struct {
	mu          sync.Mutex
	transport   FrameTransport
	wrapper     TmuxWrapper
	shmDir      string
	tmpDir      string
	now         func() time.Time
	pending     []pendingPayload
	batchPinned int // >= 0 while a multi-tile frame batch is being assembled; entries >= batchPinned are not evicted

	zbuf bytes.Buffer
	zw   *zlib.Writer
	seq  []byte
}

// NewPayloadWriter returns a writer for transport. TransportShm falls back to
// TransportFile on platforms without a /dev/shm filesystem.
func NewPayloadWriter(transport FrameTransport, wrapper TmuxWrapper) *PayloadWriter {
	p := &PayloadWriter{
		transport:   transport,
		wrapper:     wrapper,
		shmDir:      shmPayloadDir(),
		tmpDir:      os.TempDir(),
		now:         time.Now,
		batchPinned: -1,
	}
	switch {
	case transport == TransportShm && p.shmDir == "":
		p.transport = TransportFile
	case transport != TransportShm && transport != TransportFile:
		p.transport = TransportInline
	}
	return p
}

// Transport reports the medium in effect after platform fallback.
func (p *PayloadWriter) Transport() FrameTransport {
	return p.transport
}

// EncodeKittyImage transmits and displays a w x h RGB24 image. When startCol and
// startRow are positive the cursor is first moved to that 1-indexed cell. Positive
// drawCols/drawRows scale the image into that cell rectangle (c=,r=) and positive
// offsetX/offsetY shift it by that many pixels within the first cell (X=,Y=).
//
// If a handoff file cannot be written the image is sent inline instead.
func (p *PayloadWriter) EncodeKittyImage(imageID, placeID int, rgb []byte, w, h, startCol, startRow, drawCols, drawRows, offsetX, offsetY int) ([]byte, error) {
	if w <= 0 || h <= 0 {
		return nil, fmt.Errorf("empty image dimensions %dx%d", w, h)
	}
	if len(rgb) != w*h*3 {
		return nil, fmt.Errorf("rgb payload is %d bytes, want %d for %dx%d RGB24", len(rgb), w*h*3, w, h)
	}

	var keys strings.Builder
	if imageID > 0 {
		fmt.Fprintf(&keys, ",i=%d", imageID)
	}
	if placeID > 0 {
		fmt.Fprintf(&keys, ",p=%d", placeID)
	}
	if drawCols > 0 {
		fmt.Fprintf(&keys, ",c=%d", drawCols)
	}
	if drawRows > 0 {
		fmt.Fprintf(&keys, ",r=%d", drawRows)
	}
	if offsetX > 0 {
		fmt.Fprintf(&keys, ",X=%d", offsetX)
	}
	if offsetY > 0 {
		fmt.Fprintf(&keys, ",Y=%d", offsetY)
	}
	keys.WriteString(",C=1,q=2")

	var out []byte
	if startCol > 0 && startRow > 0 {
		out = fmt.Appendf(out, "\x1b[%d;%dH", startRow, startCol)
	}

	p.mu.Lock()
	defer p.mu.Unlock()

	if p.transport != TransportInline {
		if name, err := p.handOff(rgb); err == nil {
			medium := 't'
			if p.transport == TransportShm {
				medium = 's'
			}
			apc := fmt.Appendf(p.seq[:0], "\x1b_Ga=T,f=24,s=%d,v=%d,t=%c%s;%s\x1b\\",
				w, h, medium, keys.String(), base64.StdEncoding.EncodeToString([]byte(name)))
			p.seq = apc
			return p.wrapper.appendWrapped(out, apc), nil
		}
	}

	header := fmt.Sprintf("a=T,f=24,s=%d,v=%d,o=z,t=d%s", w, h, keys.String())
	return p.appendInline(out, header, rgb)
}

// DeleteImage returns the command that frees imageID and its placements.
func (p *PayloadWriter) DeleteImage(imageID int) []byte {
	return p.wrapper.Wrap(fmt.Appendf(nil, "\x1b_Ga=d,d=I,i=%d,q=2\x1b\\", imageID))
}

// DeleteAllImages returns the command that frees every image visible on screen.
func (p *PayloadWriter) DeleteAllImages() []byte {
	return p.wrapper.Wrap([]byte("\x1b_Ga=d,d=A,q=2\x1b\\"))
}

// BeginBatch pins handoff files created during the current frame assembly so
// pending-cap eviction never unlinks a tile before stdout.Write emits it.
func (p *PayloadWriter) BeginBatch() {
	p.mu.Lock()
	p.cleanupStaleLocked()
	p.batchPinned = len(p.pending)
	p.mu.Unlock()
}

// EndBatch releases the batch pin. When written is true, timestamps for the batch
// are reset to now so TTL counts from after stdout.Write rather than before it.
// When written is false, unemitted batch files are unlinked immediately.
func (p *PayloadWriter) EndBatch(written bool) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.batchPinned < 0 {
		return
	}
	if p.batchPinned < len(p.pending) {
		if !written {
			for _, entry := range p.pending[p.batchPinned:] {
				_ = os.Remove(entry.path)
			}
			p.pending = p.pending[:p.batchPinned]
		} else {
			now := p.now()
			for i := p.batchPinned; i < len(p.pending); i++ {
				p.pending[i].at = now
			}
		}
	}
	p.batchPinned = -1
	p.cleanupStaleLocked()
}

// CleanupStale removes handoff files older than the TTL or beyond the pending cap.
func (p *PayloadWriter) CleanupStale() {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.cleanupStaleLocked()
}

// Close removes every handoff file the terminal has not consumed. The writer
// stays usable; call Close again after further use.
func (p *PayloadWriter) Close() {
	p.mu.Lock()
	defer p.mu.Unlock()
	for _, entry := range p.pending {
		_ = os.Remove(entry.path)
	}
	p.pending = nil
}

func (p *PayloadWriter) appendInline(out []byte, header string, rgb []byte) ([]byte, error) {
	p.zbuf.Reset()
	if p.zw == nil {
		zw, err := zlib.NewWriterLevel(&p.zbuf, zlib.BestSpeed)
		if err != nil {
			return nil, err
		}
		p.zw = zw
	} else {
		p.zw.Reset(&p.zbuf)
	}
	if _, err := p.zw.Write(rgb); err != nil {
		return nil, err
	}
	if err := p.zw.Close(); err != nil {
		return nil, err
	}
	compressed := p.zbuf.Bytes()

	// Each APC carries at most inlineChunkSize base64 characters.
	const rawChunk = inlineChunkSize / 4 * 3
	out = slices.Grow(out, base64.StdEncoding.EncodedLen(len(compressed))+len(header)+64)
	for off := 0; ; {
		end := min(off+rawChunk, len(compressed))
		more := 0
		if end < len(compressed) {
			more = 1
		}
		seq := append(p.seq[:0], "\x1b_G"...)
		if off == 0 {
			seq = append(seq, header...)
			seq = append(seq, ',')
		}
		seq = append(seq, "m="...)
		seq = strconv.AppendInt(seq, int64(more), 10)
		seq = append(seq, ';')
		seq = base64.StdEncoding.AppendEncode(seq, compressed[off:end])
		seq = append(seq, "\x1b\\"...)
		p.seq = seq
		out = p.wrapper.appendWrapped(out, seq)
		if more == 0 {
			return out, nil
		}
		off = end
	}
}

// handOff writes rgb to a new shm object or temp file and returns the name the
// terminal should open.
func (p *PayloadWriter) handOff(rgb []byte) (string, error) {
	path, name := payloadLocation(p.transport, p.shmDir, p.tmpDir, strconv.FormatUint(payloadSeq.Add(1), 10))
	if err := writePayloadFile(path, rgb); err != nil {
		return "", err
	}
	p.pending = append(p.pending, pendingPayload{at: p.now(), path: path})
	p.cleanupStaleLocked()
	return name, nil
}

func (p *PayloadWriter) cleanupStaleLocked() {
	now := p.now()
	limit := len(p.pending)
	if p.batchPinned >= 0 && p.batchPinned < limit {
		limit = p.batchPinned
	}
	drop := 0
	for drop < limit {
		if len(p.pending)-drop <= payloadMaxPending && now.Sub(p.pending[drop].at) < payloadTTL {
			break
		}
		_ = os.Remove(p.pending[drop].path)
		drop++
	}
	if drop > 0 {
		p.pending = p.pending[:copy(p.pending, p.pending[drop:])]
		if p.batchPinned >= 0 {
			p.batchPinned -= drop
		}
	}
}

// payloadLocation returns where a handoff lives on disk and the name the terminal
// is given: the shm_open name for shared memory, the full path for a temp file.
func payloadLocation(transport FrameTransport, shmDir, tmpDir, suffix string) (path, name string) {
	if transport == TransportShm {
		base := fmt.Sprintf("%s%d-%s", shmPayloadPrefix, os.Getpid(), suffix)
		return filepath.Join(shmDir, base), "/" + base
	}
	path = filepath.Join(tmpDir, fmt.Sprintf("%s%d-%s.rgb", filePayloadPrefix, os.Getpid(), suffix))
	return path, path
}

// writePayloadFile creates path exclusively (never following a planted symlink)
// with owner-only permissions and writes data to it.
func writePayloadFile(path string, data []byte) error {
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if errors.Is(err, fs.ErrExist) {
		_ = os.Remove(path)
		f, err = os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	}
	if err != nil {
		return err
	}
	_, err = f.Write(data)
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		_ = os.Remove(path)
	}
	return err
}
