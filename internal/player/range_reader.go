package player

import (
	"container/list"
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/miukyo/innertubex/extraction"

	"takt/internal/cache"
	"takt/internal/ytmusic"
)

const (
	defaultRangeChunkSize = int64(512 * 1024)
	minRangeChunkSize     = int64(128 * 1024)
	maxRangeChunkSize     = int64(512 * 1024)
	maxHotRangeChunks     = 4
	maxPrefetchAhead      = 2
	maxMediaRedirects     = 6
	chunkAttemptTimeout   = 15 * time.Second
	maxChunkAttempts      = 3
	maxChunkSubFetches    = 16
)

type hotChunkEntry struct {
	idx  int64
	data []byte
}

// HTTPStatusError reports a non-success HTTP status returned while fetching media ranges.
type HTTPStatusError struct {
	StatusCode int
}

func (e *HTTPStatusError) Error() string {
	return fmt.Sprintf("player: media HTTP %d", e.StatusCode)
}

func isTerminalHTTPStatus(err error) bool {
	var se *HTTPStatusError
	if !errors.As(err, &se) {
		return false
	}
	return se.StatusCode == http.StatusForbidden ||
		se.StatusCode == http.StatusNotFound ||
		se.StatusCode == http.StatusGone
}

// streamResponseMeta captures format and routing headers from the initial media response.
type streamResponseMeta struct {
	ContentType string
	Source      string
	BitrateKbps int
}

// RangeReader provides random-access chunked HTTP reading over a YouTube direct stream URL.
// If the server ignores Range on chunk 0 and replies 200 OK, it falls back seamlessly to StreamBuffer.
type RangeReader struct {
	ctx           context.Context
	cancel        context.CancelFunc
	noRedirHC     *http.Client
	baseURL       string
	headers       map[string]string
	chunkSize     int64
	totalSize     int64
	allowURL      func(string) bool
	allowRedirect func(string) bool
	wakePrefetch  chan struct{}

	fallback *StreamBuffer

	mu        sync.Mutex
	cond      *sync.Cond
	respMeta  streamResponseMeta
	cdnURL    string
	file      *os.File
	filePath  string
	activeIO  int
	haveChunk map[int64]int
	hotChunks map[int64]*list.Element
	hotOrder  *list.List
	inFlight  map[int64]chan struct{}
	prefetch  int64
	curChunk  int64
	pos       int64
	lastErr   error
	closed    bool
}

// NewRangeReader creates a chunked range reader for stream, fetching chunk 0 upfront.
func NewRangeReader(parentCtx context.Context, hc *http.Client, stream *extraction.ExtractedStream) (*RangeReader, error) {
	return newRangeReaderWithPolicy(parentCtx, hc, stream, ytmusic.IsAllowedMediaURL)
}

func newRangeReaderWithPolicy(
	parentCtx context.Context,
	hc *http.Client,
	stream *extraction.ExtractedStream,
	allowURL func(string) bool,
) (*RangeReader, error) {
	return newRangeReaderWithPolicies(parentCtx, hc, stream, allowURL, allowURL)
}

func newRangeReaderWithPolicies(
	parentCtx context.Context,
	hc *http.Client,
	stream *extraction.ExtractedStream,
	allowURL func(string) bool,
	allowRedirect func(string) bool,
) (*RangeReader, error) {
	if allowRedirect == nil {
		allowRedirect = allowURL
	}
	if stream == nil || strings.TrimSpace(stream.AudioURL) == "" {
		return nil, errors.New("player: empty stream URL")
	}
	noRedir := &http.Client{}
	if hc != nil {
		cp := *hc
		noRedir = &cp
	}
	noRedir.CheckRedirect = func(*http.Request, []*http.Request) error {
		return http.ErrUseLastResponse
	}

	chunkSize := defaultRangeChunkSize
	if stream.RangeChunkSizeBytes > 0 {
		chunkSize = stream.RangeChunkSizeBytes
		if chunkSize < minRangeChunkSize {
			chunkSize = minRangeChunkSize
		}
		if chunkSize > maxRangeChunkSize {
			chunkSize = maxRangeChunkSize
		}
	}

	var expected int64
	if stream.ContentLengthBytes != nil && *stream.ContentLengthBytes > 0 {
		expected = *stream.ContentLengthBytes
	}

	ctx, cancel := context.WithCancel(parentCtx)
	rr := &RangeReader{
		ctx:           ctx,
		cancel:        cancel,
		noRedirHC:     noRedir,
		baseURL:       stream.AudioURL,
		headers:       cloneHeaders(stream.Headers),
		chunkSize:     chunkSize,
		totalSize:     expected,
		allowURL:      allowURL,
		allowRedirect: allowRedirect,
		wakePrefetch:  make(chan struct{}, 1),
		haveChunk:     make(map[int64]int),
		hotChunks:     make(map[int64]*list.Element),
		hotOrder:      list.New(),
		inFlight:      make(map[int64]chan struct{}),
		prefetch:      1,
	}
	rr.cond = sync.NewCond(&rr.mu)
	if dir := cache.DefaultDir("streams"); dir != "" {
		if err := os.MkdirAll(dir, 0o755); err == nil {
			if f, err := os.CreateTemp(dir, "range-*.tmp"); err == nil {
				rr.file = f
				rr.filePath = f.Name()
			}
		}
	}

	end := chunkSize - 1
	if expected > 0 && expected-1 < end {
		end = expected - 1
	}

	reqCtx, reqCancel := context.WithCancel(ctx)
	timer := time.AfterFunc(chunkAttemptTimeout, reqCancel)
	resp, resolvedURL, _, err := rr.doGet(reqCtx, 0, end, false)
	if err != nil {
		timer.Stop()
		reqCancel()
		rr.cleanupTempFile()
		cancel()
		return nil, err
	}

	if resp.StatusCode == http.StatusOK {
		// Server ignored Range header; stream sequentially through StreamBuffer without the chunk timeout.
		timer.Stop()
		rr.setResponseMeta(resp.Header)
		rr.cleanupTempFile()
		size := resp.ContentLength
		if size <= 0 {
			size = expected
		}
		rr.fallback = NewStreamBuffer(ctx, resp.Body, size)
		return rr, nil
	}
	defer func() {
		timer.Stop()
		reqCancel()
	}()
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusPartialContent {
		err := &HTTPStatusError{StatusCode: resp.StatusCode}
		rr.cleanupTempFile()
		cancel()
		return nil, err
	}
	rr.setResponseMeta(resp.Header)
	if resolvedURL != "" && resolvedURL != rr.baseURL {
		rr.cdnURL = resolvedURL
	}

	if total, ok := parseContentRangeTotal(resp.Header.Get("Content-Range")); ok && total > 0 {
		rr.totalSize = total
	}
	want := chunkSize
	if rr.totalSize > 0 && rr.totalSize < want {
		want = rr.totalSize
	}
	data, err := io.ReadAll(io.LimitReader(resp.Body, want))
	if err != nil {
		rr.cleanupTempFile()
		cancel()
		return nil, err
	}
	if rr.totalSize <= 0 {
		rr.totalSize = int64(len(data))
		want = rr.totalSize
	}
	if int64(len(data)) < want {
		// Complete the remainder of chunk 0 via retryable sub-range fetches if chunk 0 came back short.
		rest, rErr := rr.fetchRangeRemainder(0, int64(len(data)), want-1, data)
		if rErr != nil {
			rr.cleanupTempFile()
			cancel()
			return nil, rErr
		}
		data = rest
	}
	if err := rr.storeChunk(0, data); err != nil {
		rr.cleanupTempFile()
		cancel()
		return nil, err
	}

	if int64(len(data)) < rr.totalSize {
		go rr.prefetchLoop()
	}
	return rr, nil
}

// Err returns the last error encountered while fetching chunks or reading the fallback stream.
func (rr *RangeReader) Err() error {
	if rr.fallback != nil {
		return rr.fallback.Err()
	}
	rr.mu.Lock()
	defer rr.mu.Unlock()
	return rr.lastErr
}

// Size returns the known total byte length of the stream without seeking, or 0 if unknown.
func (rr *RangeReader) Size() int64 {
	if rr.fallback != nil {
		return rr.fallback.Size()
	}
	rr.mu.Lock()
	defer rr.mu.Unlock()
	return rr.totalSize
}

// ResponseMeta returns captured response headers from the initial media fetch.
func (rr *RangeReader) ResponseMeta() streamResponseMeta {
	rr.mu.Lock()
	defer rr.mu.Unlock()
	return rr.respMeta
}

func (rr *RangeReader) setResponseMeta(h http.Header) {
	meta := streamResponseMeta{
		ContentType: strings.TrimSpace(h.Get("Content-Type")),
		Source:      strings.TrimSpace(h.Get("X-Source")),
	}
	if raw := strings.TrimSpace(h.Get("X-Bitrate")); raw != "" {
		if v, err := strconv.Atoi(raw); err == nil && v > 0 {
			meta.BitrateKbps = v
		}
	}
	rr.mu.Lock()
	rr.respMeta = meta
	rr.mu.Unlock()
}

func (rr *RangeReader) wake() {
	select {
	case rr.wakePrefetch <- struct{}{}:
	default:
	}
}

func (rr *RangeReader) cleanupTempFile() {
	rr.mu.Lock()
	for rr.activeIO > 0 {
		rr.cond.Wait()
	}
	f := rr.file
	fp := rr.filePath
	rr.file = nil
	rr.filePath = ""
	rr.mu.Unlock()
	if f != nil {
		_ = f.Close()
	}
	if fp != "" {
		_ = os.Remove(fp)
	}
}

func (rr *RangeReader) putHotLocked(idx int64, data []byte) {
	if rr.hotChunks == nil || rr.hotOrder == nil {
		return
	}
	if el, ok := rr.hotChunks[idx]; ok {
		el.Value.(*hotChunkEntry).data = data
		rr.hotOrder.MoveToFront(el)
		return
	}
	el := rr.hotOrder.PushFront(&hotChunkEntry{idx: idx, data: data})
	rr.hotChunks[idx] = el
	if rr.file != nil {
		for rr.hotOrder.Len() > maxHotRangeChunks {
			back := rr.hotOrder.Back()
			if back == nil {
				break
			}
			rr.hotOrder.Remove(back)
			delete(rr.hotChunks, back.Value.(*hotChunkEntry).idx)
		}
	}
}

func (rr *RangeReader) storeChunk(idx int64, data []byte) error {
	rr.mu.Lock()
	if rr.closed {
		rr.mu.Unlock()
		return io.ErrClosedPipe
	}
	f := rr.file
	if f != nil {
		rr.activeIO++
		rr.mu.Unlock()
		_, err := f.WriteAt(data, idx*rr.chunkSize)
		rr.mu.Lock()
		rr.activeIO--
		rr.cond.Broadcast()
		if err != nil {
			rr.mu.Unlock()
			return err
		}
		if rr.closed {
			rr.mu.Unlock()
			return io.ErrClosedPipe
		}
	}
	rr.haveChunk[idx] = len(data)
	rr.putHotLocked(idx, data)
	rr.lastErr = nil
	rr.mu.Unlock()
	return nil
}

func (rr *RangeReader) readCachedChunk(idx int64) ([]byte, bool, error) {
	rr.mu.Lock()
	if rr.closed {
		rr.mu.Unlock()
		return nil, false, io.ErrClosedPipe
	}
	if el, ok := rr.hotChunks[idx]; ok {
		rr.hotOrder.MoveToFront(el)
		data := el.Value.(*hotChunkEntry).data
		rr.mu.Unlock()
		return data, true, nil
	}
	sz, have := rr.haveChunk[idx]
	f := rr.file
	if !have || f == nil {
		rr.mu.Unlock()
		return nil, false, nil
	}
	rr.activeIO++
	rr.mu.Unlock()

	buf := make([]byte, sz)
	n, err := f.ReadAt(buf, idx*rr.chunkSize)

	rr.mu.Lock()
	rr.activeIO--
	rr.cond.Broadcast()
	closed := rr.closed
	if !closed && err == nil && n == sz {
		rr.putHotLocked(idx, buf)
	}
	rr.mu.Unlock()

	if closed {
		return nil, false, io.ErrClosedPipe
	}
	if err != nil && err != io.EOF {
		return nil, false, err
	}
	if n < sz {
		buf = buf[:n]
	}
	return buf, true, nil
}

func (rr *RangeReader) allChunksCachedLocked() bool {
	if rr.totalSize <= 0 {
		return true
	}
	totalChunks := (rr.totalSize + rr.chunkSize - 1) / rr.chunkSize
	return int64(len(rr.haveChunk)) >= totalChunks
}

func (rr *RangeReader) prefetchLoop() {
	for {
		rr.mu.Lock()
		if rr.closed || rr.ctx.Err() != nil || rr.allChunksCachedLocked() {
			rr.mu.Unlock()
			return
		}
		totalChunks := (rr.totalSize + rr.chunkSize - 1) / rr.chunkSize
		cur := rr.curChunk
		limit := cur + maxPrefetchAhead
		if limit >= totalChunks {
			limit = totalChunks - 1
		}
		idx := rr.prefetch
		found := false
		for idx <= limit {
			_, have := rr.haveChunk[idx]
			_, busy := rr.inFlight[idx]
			if !have && !busy {
				found = true
				break
			}
			idx++
		}
		if !found {
			if idx > limit {
				rr.prefetch = limit + 1
			}
			rr.mu.Unlock()
			select {
			case <-rr.wakePrefetch:
				continue
			case <-rr.ctx.Done():
				return
			}
		}
		rr.prefetch = idx + 1
		rr.mu.Unlock()

		if _, err := rr.fetchChunk(idx); err != nil {
			if isTerminalHTTPStatus(err) {
				return
			}
			rr.mu.Lock()
			closed := rr.closed
			if !closed && idx < rr.prefetch {
				rr.prefetch = idx
			}
			rr.mu.Unlock()
			if closed {
				return
			}
			t := time.NewTimer(time.Second)
			select {
			case <-rr.wakePrefetch:
				t.Stop()
			case <-t.C:
			case <-rr.ctx.Done():
				t.Stop()
				return
			}
		}
	}
}

func (rr *RangeReader) fetchChunk(idx int64) ([]byte, error) {
	if data, ok, err := rr.readCachedChunk(idx); err != nil {
		return nil, err
	} else if ok {
		return data, nil
	}
	rr.mu.Lock()
	if rr.closed {
		rr.mu.Unlock()
		return nil, io.ErrClosedPipe
	}
	if ch, busy := rr.inFlight[idx]; busy {
		rr.mu.Unlock()
		select {
		case <-ch:
		case <-rr.ctx.Done():
			return nil, io.ErrClosedPipe
		}
		if data, ok, err := rr.readCachedChunk(idx); err != nil {
			return nil, err
		} else if ok {
			return data, nil
		}
		rr.mu.Lock()
		defer rr.mu.Unlock()
		if rr.closed {
			return nil, io.ErrClosedPipe
		}
		if rr.lastErr != nil {
			return nil, rr.lastErr
		}
		return nil, io.ErrUnexpectedEOF
	}
	ch := make(chan struct{})
	rr.inFlight[idx] = ch
	start := idx * rr.chunkSize
	if start >= rr.totalSize {
		delete(rr.inFlight, idx)
		close(ch)
		rr.mu.Unlock()
		return nil, io.EOF
	}
	end := start + rr.chunkSize - 1
	if end >= rr.totalSize {
		end = rr.totalSize - 1
	}
	rr.mu.Unlock()

	finish := func(err error) {
		rr.mu.Lock()
		if err != nil && !rr.closed {
			rr.lastErr = err
		}
		delete(rr.inFlight, idx)
		close(ch)
		rr.mu.Unlock()
	}

	data, err := rr.fetchRangeRemainder(idx, start, end, nil)
	if err != nil {
		finish(err)
		return nil, err
	}
	if err := rr.storeChunk(idx, data); err != nil {
		finish(err)
		return nil, err
	}
	finish(nil)
	return data, nil
}

func (rr *RangeReader) fetchRangeRemainder(idx, start, end int64, prefix []byte) ([]byte, error) {
	chunkStart := idx * rr.chunkSize
	want := end - chunkStart + 1
	buf := make([]byte, len(prefix), want)
	copy(buf, prefix)

	attempts := 0
	subFetches := 0
	var lastErr error

	for int64(len(buf)) < want && attempts < maxChunkAttempts && subFetches < maxChunkSubFetches {
		if rr.ctx.Err() != nil {
			return nil, io.ErrClosedPipe
		}
		subFetches++
		curStart := chunkStart + int64(len(buf))
		useCachedCDN := attempts == 0

		reqCtx, reqCancel := context.WithCancel(rr.ctx)
		timer := time.AfterFunc(chunkAttemptTimeout, reqCancel)
		resp, resolvedURL, usedCDN, err := rr.doGet(reqCtx, curStart, end, useCachedCDN)
		if err != nil {
			timer.Stop()
			reqCancel()
			if rr.ctx.Err() != nil {
				return nil, io.ErrClosedPipe
			}
			rr.clearCDN()
			lastErr = err
			attempts++
			if !rr.retrySleep(attempts) {
				return nil, io.ErrClosedPipe
			}
			continue
		}

		status := resp.StatusCode
		if status != http.StatusPartialContent {
			_ = resp.Body.Close()
			timer.Stop()
			reqCancel()
			if status == http.StatusForbidden || status == http.StatusGone {
				if usedCDN {
					rr.clearCDN()
					lastErr = &HTTPStatusError{StatusCode: status}
					attempts++
					continue
				}
				return nil, &HTTPStatusError{StatusCode: status}
			}
			if status == http.StatusNotFound {
				return nil, &HTTPStatusError{StatusCode: status}
			}
			if status == http.StatusTooManyRequests || status >= 500 {
				rr.clearCDN()
				lastErr = &HTTPStatusError{StatusCode: status}
				attempts++
				if !rr.retrySleep(attempts) {
					return nil, io.ErrClosedPipe
				}
				continue
			}
			rr.clearCDN()
			return nil, &HTTPStatusError{StatusCode: status}
		}

		cr := resp.Header.Get("Content-Range")
		if crStart, ok := parseContentRangeStart(cr); ok && crStart != curStart {
			_ = resp.Body.Close()
			timer.Stop()
			reqCancel()
			rr.clearCDN()
			lastErr = fmt.Errorf("player: unexpected Content-Range start %d (want %d)", crStart, curStart)
			attempts++
			continue
		}

		rem := want - int64(len(buf))
		part, rErr := io.ReadAll(io.LimitReader(resp.Body, rem))
		_ = resp.Body.Close()
		timer.Stop()
		reqCancel()

		if rErr != nil {
			if rr.ctx.Err() != nil {
				return nil, io.ErrClosedPipe
			}
			if len(part) > 0 && int64(len(buf)+len(part)) <= want {
				buf = append(buf, part...)
			}
			rr.clearCDN()
			lastErr = rErr
			attempts++
			if !rr.retrySleep(attempts) {
				return nil, io.ErrClosedPipe
			}
			continue
		}

		if resolvedURL != "" && resolvedURL != rr.baseURL {
			rr.mu.Lock()
			rr.cdnURL = resolvedURL
			rr.mu.Unlock()
		}
		if len(part) == 0 {
			rr.clearCDN()
			lastErr = io.ErrUnexpectedEOF
			attempts++
			continue
		}
		buf = append(buf, part...)
	}

	if int64(len(buf)) < want {
		if lastErr == nil {
			lastErr = io.ErrUnexpectedEOF
		}
		return nil, lastErr
	}
	return buf, nil
}

func (rr *RangeReader) clearCDN() {
	rr.mu.Lock()
	rr.cdnURL = ""
	rr.mu.Unlock()
}

func (rr *RangeReader) retrySleep(attempt int) bool {
	if attempt <= 0 || attempt >= maxChunkAttempts {
		return rr.ctx.Err() == nil
	}
	t := time.NewTimer(time.Duration(attempt) * 150 * time.Millisecond)
	defer t.Stop()
	select {
	case <-t.C:
		return true
	case <-rr.ctx.Done():
		return false
	}
}

func (rr *RangeReader) doGet(ctx context.Context, start, end int64, useCachedCDN bool) (*http.Response, string, bool, error) {
	rr.mu.Lock()
	cur := rr.baseURL
	usedCDN := false
	if useCachedCDN && rr.cdnURL != "" {
		cur = rr.cdnURL
		usedCDN = true
	}
	rr.mu.Unlock()

	for hop := range maxMediaRedirects {
		check := rr.allowURL
		if (hop > 0 || usedCDN) && rr.allowRedirect != nil {
			check = rr.allowRedirect
		}
		if check != nil && !check(cur) {
			return nil, "", usedCDN, errors.New("player: disallowed media URL")
		}
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, cur, nil)
		if err != nil {
			return nil, "", usedCDN, err
		}
		for k, v := range rr.headers {
			req.Header.Set(k, v)
		}
		req.Header.Set("Range", fmt.Sprintf("bytes=%d-%d", start, end))
		resp, err := rr.noRedirHC.Do(req)
		if err != nil {
			return nil, "", usedCDN, err
		}
		if resp.StatusCode < 300 || resp.StatusCode >= 400 {
			return resp, cur, usedCDN, nil
		}
		loc := resp.Header.Get("Location")
		_ = resp.Body.Close()
		if loc == "" {
			return nil, "", usedCDN, errors.New("player: redirect missing Location")
		}
		base, err := url.Parse(cur)
		if err != nil {
			return nil, "", usedCDN, err
		}
		rel, err := url.Parse(loc)
		if err != nil {
			return nil, "", usedCDN, err
		}
		cur = base.ResolveReference(rel).String()
	}
	return nil, "", usedCDN, errors.New("player: too many media redirects")
}

// Read implements io.Reader from the current seek position.
func (rr *RangeReader) Read(p []byte) (int, error) {
	if rr.fallback != nil {
		return rr.fallback.Read(p)
	}
	rr.mu.Lock()
	off := rr.pos
	rr.mu.Unlock()
	n, err := rr.ReadAt(p, off)
	rr.mu.Lock()
	rr.pos += int64(n)
	rr.mu.Unlock()
	return n, err
}

// ReadAt implements io.ReaderAt across cached or on-demand fetched chunks.
func (rr *RangeReader) ReadAt(p []byte, off int64) (int, error) {
	if rr.fallback != nil {
		return rr.fallback.ReadAt(p, off)
	}
	if off < 0 {
		return 0, io.EOF
	}
	if len(p) == 0 {
		return 0, nil
	}
	written := 0
	for written < len(p) {
		curOff := off + int64(written)
		rr.mu.Lock()
		if rr.closed {
			rr.mu.Unlock()
			return written, io.ErrClosedPipe
		}
		total := rr.totalSize
		if curOff >= total {
			rr.mu.Unlock()
			return written, io.EOF
		}
		idx := curOff / rr.chunkSize
		wake := false
		if idx != rr.curChunk {
			rr.curChunk = idx
			wake = true
		}
		if idx+1 > rr.prefetch {
			rr.prefetch = idx + 1
			wake = true
		}
		rr.mu.Unlock()
		if wake {
			rr.wake()
		}

		data, err := rr.fetchChunk(idx)
		if err != nil {
			if written > 0 && errors.Is(err, io.EOF) {
				return written, nil
			}
			return written, err
		}
		inChunk := curOff - idx*rr.chunkSize
		if inChunk >= int64(len(data)) {
			return written, io.EOF
		}
		n := copy(p[written:], data[inChunk:])
		written += n
	}
	return written, nil
}

// Seek implements io.Seeker. SeekEnd returns the exact stream total length.
func (rr *RangeReader) Seek(offset int64, whence int) (int64, error) {
	if rr.fallback != nil {
		return rr.fallback.Seek(offset, whence)
	}
	rr.mu.Lock()
	defer rr.mu.Unlock()

	var base int64
	switch whence {
	case io.SeekStart:
		base = 0
	case io.SeekCurrent:
		base = rr.pos
	case io.SeekEnd:
		base = rr.totalSize
	default:
		return rr.pos, io.ErrUnexpectedEOF
	}
	next := base + offset
	if next < 0 {
		next = 0
	}
	rr.pos = next
	if rr.totalSize <= 0 || next < rr.totalSize {
		rr.curChunk = next / rr.chunkSize
		rr.wake()
	}
	return next, nil
}

// Close cancels active downloads, releases buffers, and removes the backing temp file.
func (rr *RangeReader) Close() error {
	rr.mu.Lock()
	if rr.closed {
		rr.mu.Unlock()
		return nil
	}
	rr.closed = true
	rr.haveChunk = nil
	rr.hotChunks = nil
	rr.hotOrder = nil
	rr.cond.Broadcast()
	rr.mu.Unlock()

	rr.cancel()
	rr.cleanupTempFile()
	if rr.fallback != nil {
		return rr.fallback.Close()
	}
	return nil
}

func parseContentRangeStart(hdr string) (int64, bool) {
	hdr = strings.TrimSpace(hdr)
	if !strings.HasPrefix(strings.ToLower(hdr), "bytes ") {
		return 0, false
	}
	rangePart, _, _ := strings.Cut(hdr[6:], "/")
	startStr, _, ok := strings.Cut(strings.TrimSpace(rangePart), "-")
	if !ok || startStr == "" || startStr == "*" {
		return 0, false
	}
	n, err := strconv.ParseInt(strings.TrimSpace(startStr), 10, 64)
	if err != nil || n < 0 {
		return 0, false
	}
	return n, true
}

func parseContentRangeTotal(hdr string) (int64, bool) {
	hdr = strings.TrimSpace(hdr)
	if !strings.HasPrefix(strings.ToLower(hdr), "bytes ") {
		return 0, false
	}
	_, totalStr, ok := strings.Cut(hdr, "/")
	if !ok || totalStr == "*" || totalStr == "" {
		return 0, false
	}
	n, err := strconv.ParseInt(strings.TrimSpace(totalStr), 10, 64)
	if err != nil || n <= 0 {
		return 0, false
	}
	return n, true
}

func cloneHeaders(in map[string]string) map[string]string {
	if len(in) == 0 {
		return nil
	}
	out := make(map[string]string, len(in))
	for k, v := range in {
		out[k] = v
	}
	return out
}
