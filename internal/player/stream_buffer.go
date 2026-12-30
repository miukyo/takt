package player

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"sync"
	"sync/atomic"
	"time"

	"takt/internal/cache"
)

const (
	unknownStreamSize         = int64(1) << 34
	defaultStreamStallTimeout = 20 * time.Second
)

// ErrStreamStalled reports that a stream stopped delivering bytes past its inactivity timeout.
var ErrStreamStalled = errors.New("player: stream stalled")

// ErrStreamTruncated wraps io.ErrUnexpectedEOF so decoders that compare err == io.ErrUnexpectedEOF
// propagate the truncation instead of converting it into a clean io.EOF.
var ErrStreamTruncated = fmt.Errorf("player: stream truncated: %w", io.ErrUnexpectedEOF)

// StreamBuffer adapts a sequential io.ReadCloser into a seekable io.ReaderAt
// backed by a temporary disk file (falling back to RAM if temp creation fails)
// so mygo/audio/mp4 can decode fragmented streams (such as SABR) without holding
// the entire track in memory.
type StreamBuffer struct {
	ctx          context.Context
	cancel       context.CancelFunc
	src          io.ReadCloser
	strictSize   bool
	stallTimeout time.Duration

	mu           sync.Mutex
	cond         *sync.Cond
	file         *os.File
	filePath     string
	buf          []byte // fallback only when file == nil
	written      int64
	activeIO     int
	expectedSize int64
	done         bool
	closed       bool
	err          error
	pos          int64
	saveFn       func(io.Reader, int64)
	saved        bool
}

// NewStreamBuffer starts reading src in the background into a temp file (or RAM fallback).
// expectedSize may be <= 0 when the total byte length is not known ahead of time.
func NewStreamBuffer(parentCtx context.Context, src io.ReadCloser, expectedSize int64) *StreamBuffer {
	ctx, cancel := context.WithCancel(parentCtx)
	return newStreamBuffer(ctx, cancel, src, expectedSize, false, defaultStreamStallTimeout)
}

func newStreamBuffer(
	ctx context.Context,
	cancel context.CancelFunc,
	src io.ReadCloser,
	expectedSize int64,
	strictSize bool,
	stallTimeout time.Duration,
) *StreamBuffer {
	sb := &StreamBuffer{
		ctx:          ctx,
		cancel:       cancel,
		src:          src,
		strictSize:   strictSize,
		stallTimeout: stallTimeout,
		expectedSize: expectedSize,
	}
	sb.cond = sync.NewCond(&sb.mu)
	if dir := cache.DefaultDir("streams"); dir != "" {
		if err := os.MkdirAll(dir, 0o755); err == nil {
			if f, err := os.CreateTemp(dir, "sabr-*.tmp"); err == nil {
				sb.file = f
				sb.filePath = f.Name()
			}
		}
	}
	go sb.pump()
	return sb
}

func (sb *StreamBuffer) pump() {
	var stalled atomic.Bool
	var stallTimer *time.Timer
	if sb.stallTimeout > 0 {
		stallTimer = time.AfterFunc(sb.stallTimeout, func() {
			sb.mu.Lock()
			if sb.done || sb.closed {
				sb.mu.Unlock()
				return
			}
			stalled.Store(true)
			sb.done = true
			sb.err = ErrStreamStalled
			sb.cond.Broadcast()
			sb.mu.Unlock()
			sb.cancel()
			_ = sb.src.Close()
		})
		defer stallTimer.Stop()
	}

	tmp := make([]byte, 64*1024)
	for {
		n, err := sb.src.Read(tmp)
		if n > 0 {
			if stallTimer != nil && !stalled.Load() {
				stallTimer.Reset(sb.stallTimeout)
			}
			sb.mu.Lock()
			if sb.closed || sb.done {
				sb.mu.Unlock()
				return
			}
			f := sb.file
			if f != nil {
				sb.activeIO++
				sb.mu.Unlock()
				wn, werr := f.Write(tmp[:n])
				sb.mu.Lock()
				sb.activeIO--
				if werr != nil {
					sb.done = true
					sb.err = werr
					sb.cond.Broadcast()
					sb.mu.Unlock()
					return
				}
				sb.written += int64(wn)
				sb.cond.Broadcast()
				sb.mu.Unlock()
			} else {
				sb.buf = append(sb.buf, tmp[:n]...)
				sb.written = int64(len(sb.buf))
				sb.cond.Broadcast()
				sb.mu.Unlock()
			}
		}
		if err != nil {
			if stallTimer != nil {
				stallTimer.Stop()
			}
			sb.mu.Lock()
			sb.done = true
			if stalled.Load() && sb.err == nil && !sb.closed {
				sb.err = ErrStreamStalled
			} else if err == io.EOF {
				if sb.strictSize && sb.expectedSize > 0 && sb.written < sb.expectedSize && sb.err == nil {
					sb.err = ErrStreamTruncated
				}
			} else if sb.err == nil {
				sb.err = err
			}
			var saveFn func(io.Reader, int64)
			var saveSize int64
			if sb.isCompleteLocked() && !sb.saved && !sb.closed && sb.saveFn != nil {
				sb.saved = true
				saveFn = sb.saveFn
				saveSize = sb.written
			}
			sb.cond.Broadcast()
			sb.mu.Unlock()
			if saveFn != nil {
				go sb.runSave(saveFn, saveSize)
			}
			return
		}
		if sb.ctx.Err() != nil {
			sb.mu.Lock()
			sb.done = true
			if sb.err == nil {
				sb.err = sb.ctx.Err()
			}
			sb.cond.Broadcast()
			sb.mu.Unlock()
			return
		}
	}
}

func (sb *StreamBuffer) sizeLocked() int64 {
	have := sb.written
	if sb.done {
		return have
	}
	if sb.expectedSize > 0 {
		if have > sb.expectedSize {
			return have
		}
		return sb.expectedSize
	}
	return unknownStreamSize
}

// Read implements io.Reader from the current seek offset.
func (sb *StreamBuffer) Read(p []byte) (int, error) {
	sb.mu.Lock()
	off := sb.pos
	sb.mu.Unlock()

	n, err := sb.ReadAt(p, off)
	sb.mu.Lock()
	sb.pos += int64(n)
	sb.mu.Unlock()
	return n, err
}

// ReadAt implements io.ReaderAt, waiting for bytes to arrive until offset+len(p)
// is buffered, EOF is reached, or Close is called.
func (sb *StreamBuffer) ReadAt(p []byte, off int64) (int, error) {
	if off < 0 {
		return 0, io.EOF
	}
	if len(p) == 0 {
		return 0, nil
	}
	sb.mu.Lock()
	for !sb.closed && !sb.done && sb.written < off+int64(len(p)) {
		sb.cond.Wait()
	}
	if sb.closed {
		sb.mu.Unlock()
		return 0, io.ErrClosedPipe
	}
	have := sb.written
	if off >= have {
		err := sb.err
		sb.mu.Unlock()
		if err != nil {
			return 0, err
		}
		return 0, io.EOF
	}
	f := sb.file
	if f == nil {
		n := copy(p, sb.buf[off:])
		err := sb.err
		sb.mu.Unlock()
		if n < len(p) {
			if err != nil {
				return n, err
			}
			return n, io.EOF
		}
		return n, nil
	}
	want := len(p)
	if remain := have - off; remain < int64(want) {
		want = int(remain)
	}
	sb.activeIO++
	sb.mu.Unlock()

	n, rerr := f.ReadAt(p[:want], off)

	sb.mu.Lock()
	sb.activeIO--
	closed := sb.closed
	streamErr := sb.err
	sb.cond.Broadcast()
	sb.mu.Unlock()

	if closed {
		return 0, io.ErrClosedPipe
	}
	if rerr != nil && rerr != io.EOF {
		return n, rerr
	}
	if n < len(p) {
		if streamErr != nil {
			return n, streamErr
		}
		return n, io.EOF
	}
	return n, nil
}

// Seek implements io.Seeker. SeekEnd reports the known content length or final size.
func (sb *StreamBuffer) Seek(offset int64, whence int) (int64, error) {
	sb.mu.Lock()
	defer sb.mu.Unlock()

	var base int64
	switch whence {
	case io.SeekStart:
		base = 0
	case io.SeekCurrent:
		base = sb.pos
	case io.SeekEnd:
		base = sb.sizeLocked()
	default:
		return sb.pos, io.ErrUnexpectedEOF
	}
	next := base + offset
	if next < 0 {
		next = 0
	}
	sb.pos = next
	return next, nil
}

// Err returns any non-EOF error encountered while pumping the underlying stream.
func (sb *StreamBuffer) Err() error {
	sb.mu.Lock()
	defer sb.mu.Unlock()
	return sb.err
}

// Size returns the known total byte length of the stream without seeking, or 0 if unknown.
func (sb *StreamBuffer) Size() int64 {
	sb.mu.Lock()
	defer sb.mu.Unlock()
	if sb.done {
		return sb.written
	}
	if sb.expectedSize > 0 {
		if sb.written > sb.expectedSize {
			return sb.written
		}
		return sb.expectedSize
	}
	return 0
}

// IsFullyBuffered reports whether the entire stream completed cleanly without error.
func (sb *StreamBuffer) IsFullyBuffered() bool {
	sb.mu.Lock()
	defer sb.mu.Unlock()
	return sb.isCompleteLocked()
}

func (sb *StreamBuffer) isCompleteLocked() bool {
	return sb.done && sb.err == nil && sb.written > 0 &&
		(!sb.strictSize || sb.expectedSize <= 0 || sb.written >= sb.expectedSize)
}

// EnableSaveOnComplete invokes fn once with a safe snapshot reader after the stream completes cleanly.
func (sb *StreamBuffer) EnableSaveOnComplete(fn func(r io.Reader, size int64)) {
	if fn == nil {
		return
	}
	sb.mu.Lock()
	sb.saveFn = fn
	var run bool
	var size int64
	if sb.isCompleteLocked() && !sb.saved && !sb.closed {
		sb.saved = true
		run = true
		size = sb.written
	}
	sb.mu.Unlock()
	if run {
		go sb.runSave(fn, size)
	}
}

func (sb *StreamBuffer) runSave(fn func(io.Reader, int64), size int64) {
	fn(&streamBufferSnapshotReader{sb: sb, size: size}, size)
}

type streamBufferSnapshotReader struct {
	sb   *StreamBuffer
	off  int64
	size int64
}

func (r *streamBufferSnapshotReader) Read(p []byte) (int, error) {
	if len(p) == 0 {
		return 0, nil
	}
	if r.off >= r.size {
		return 0, io.EOF
	}
	want := len(p)
	if rem := r.size - r.off; rem < int64(want) {
		want = int(rem)
	}
	sb := r.sb
	sb.mu.Lock()
	if sb.closed {
		sb.mu.Unlock()
		return 0, io.ErrClosedPipe
	}
	f := sb.file
	if f == nil {
		n := copy(p[:want], sb.buf[r.off:])
		sb.mu.Unlock()
		r.off += int64(n)
		if n == 0 {
			return 0, io.EOF
		}
		return n, nil
	}
	sb.activeIO++
	sb.mu.Unlock()

	n, err := f.ReadAt(p[:want], r.off)

	sb.mu.Lock()
	sb.activeIO--
	closed := sb.closed
	sb.cond.Broadcast()
	sb.mu.Unlock()

	if closed {
		return 0, io.ErrClosedPipe
	}
	r.off += int64(n)
	if err != nil && err != io.EOF {
		return n, err
	}
	if n == 0 {
		return 0, io.EOF
	}
	return n, nil
}

// Cancel aborts in-flight stream reading and unblocks waiting readers immediately
// without removing the backing temp file (Close performs file cleanup once readers stop).
func (sb *StreamBuffer) Cancel() {
	sb.mu.Lock()
	if !sb.done {
		sb.done = true
		if sb.err == nil {
			sb.err = io.ErrClosedPipe
		}
		sb.cond.Broadcast()
	}
	sb.mu.Unlock()
	sb.cancel()
}

// Close cancels reading, unblocks waiters, closes and removes the backing temp file.
func (sb *StreamBuffer) Close() error {
	sb.mu.Lock()
	if sb.closed {
		sb.mu.Unlock()
		return nil
	}
	sb.closed = true
	sb.done = true
	sb.buf = nil
	sb.cond.Broadcast()
	for sb.activeIO > 0 {
		sb.cond.Wait()
	}
	f := sb.file
	fp := sb.filePath
	sb.file = nil
	sb.filePath = ""
	sb.mu.Unlock()

	sb.cancel()
	err := sb.src.Close()
	if f != nil {
		_ = f.Close()
	}
	if fp != "" {
		_ = os.Remove(fp)
	}
	return err
}
