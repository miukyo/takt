package player

import (
	"bytes"
	"container/list"
	"context"
	"errors"
	"fmt"
	"io"
	"maps"
	"net/http"
	"net/url"
	"os"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/miukyo/innertubex/extraction"

	"takt/internal/cache"
	"takt/internal/lossless"
	"takt/internal/ytmusic"
)

const (
	defaultRangeChunkSize    = int64(512 * 1024)
	minRangeChunkSize        = int64(128 * 1024)
	maxRangeChunkSize        = int64(1024 * 1024)
	startupChunk0Target      = int64(64 * 1024)
	maxHotRangeChunks        = 4
	maxPrefetchAhead         = 4
	maxParallelPrefetch      = 2
	maxParallelPrefetchHiRes = 3
	maxWholeBufferBytes      = int64(128 << 20)
	maxMediaRedirects        = 6
	chunkHeaderTimeout       = 5 * time.Second
	chunkReadStallTimeout    = 5 * time.Second
	defaultMinChunkBps       = float64(24 * 1024)
	defaultTrickleGrace      = 2500 * time.Millisecond
	minSubFetchDeadline      = 15 * time.Second
	maxStreamRefreshes       = 3
	maxChunkAttempts         = 4
	maxChunkSubFetches       = 32
	defaultChunkRetryBase    = 200 * time.Millisecond
	maxChunkRetryDelay       = 1200 * time.Millisecond
	maxRetryAfterDelay       = 10 * time.Second
	prefetchErrorBackoff     = 500 * time.Millisecond
)

type prefixReadCloser struct {
	r io.Reader
	c io.Closer
}

func (p *prefixReadCloser) Read(dst []byte) (int, error) { return p.r.Read(dst) }
func (p *prefixReadCloser) Close() error                 { return p.c.Close() }

type hotChunkEntry struct {
	idx  int64
	data []byte
}

type chunkFlight struct {
	done      chan struct{}
	wakeRetry chan struct{}
	err       error
}

type mediaSourceError struct {
	source string
	err    error
}

func (e *mediaSourceError) Error() string { return e.err.Error() }
func (e *mediaSourceError) Unwrap() error { return e.err }

func wrapMediaSourceError(source string, err error) error {
	if source == "" || err == nil {
		return err
	}
	return &mediaSourceError{source: source, err: err}
}

func mediaErrorSource(err error) string {
	var mse *mediaSourceError
	if errors.As(err, &mse) {
		return mse.source
	}
	return ""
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
	return se.StatusCode == http.StatusOK ||
		se.StatusCode == http.StatusUnauthorized ||
		se.StatusCode == http.StatusForbidden ||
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
	ctx               context.Context
	cancel            context.CancelFunc
	noRedirHC         *http.Client
	baseURL           string
	headers           map[string]string
	chunkSize         int64
	rangeRequestCap   int64
	totalSize         int64
	expectedItag      int
	allowURL          func(string) bool
	allowRedirect     func(string) bool
	bufferWhole       bool
	wakePrefetch      chan struct{}
	headerTimeout     time.Duration
	readStallTimeout  time.Duration
	minChunkBytesPerS float64
	trickleGrace      time.Duration
	retryBaseDelay    time.Duration
	refreshStream     func(context.Context, error) (*extraction.ExtractedStream, error)
	onTerminalErr     func(error)
	onTransportStall  func()

	fallback *StreamBuffer

	refreshMu    sync.Mutex
	refreshGen   uint64
	refreshCount int

	mu                sync.Mutex
	cond              *sync.Cond
	respMeta          streamResponseMeta
	cdnURL            string
	file              *os.File
	filePath          string
	activeIO          int
	haveChunk         map[int64]int
	hotChunks         map[int64]*list.Element
	hotOrder          *list.List
	inFlight          map[int64]*chunkFlight
	prefetchClaimed   map[int64]bool
	demandWaiters     int
	activePrefetch    int
	prefetchWindow    int
	maxPrefetchWindow int
	bestBytesPerSec   float64
	prefetchStopped   bool
	prefetch          int64
	curChunk          int64
	pos               int64
	lastErr           error
	lastErrChunk      int64
	closed            bool
	saveFn            func(io.Reader, int64)
	saved             bool
	chunk0Active      bool
	chunk0Buf         []byte
	chunk0Written     int64
	chunk0Err         error
	chunk0Cancel      context.CancelFunc
	chunk0Done        chan struct{}
}

type rangeReaderOptions struct {
	allowURL            func(string) bool
	allowRedirect       func(string) bool
	bufferWhole         bool
	startupHeaderTO     time.Duration
	startupStallTO      time.Duration
	minChunkBytesPerSec float64
	trickleGrace        time.Duration
	expectedItag        int
	startupChunk        *ytmusic.StartupChunk
	refreshStream       func(context.Context, error) (*extraction.ExtractedStream, error)
	onTerminalErr       func(error)
	onTransportStall    func()
}

func shouldCacheRedirectURL(rawURL string) bool {
	u, err := url.Parse(strings.TrimSpace(rawURL))
	if err != nil {
		return false
	}
	host := strings.ToLower(u.Hostname())
	if host == "googlevideo.com" || strings.HasSuffix(host, ".googlevideo.com") {
		return false
	}
	return true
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
	return newRangeReaderWithOptions(parentCtx, hc, stream, rangeReaderOptions{
		allowURL:      allowURL,
		allowRedirect: allowRedirect,
	})
}

func newRangeReaderWithOptions(
	parentCtx context.Context,
	hc *http.Client,
	stream *extraction.ExtractedStream,
	opts rangeReaderOptions,
) (*RangeReader, error) {
	sc := opts.startupChunk
	allowURL := opts.allowURL
	allowRedirect := opts.allowRedirect
	if allowRedirect == nil {
		allowRedirect = allowURL
	}
	startupHeaderTO := opts.startupHeaderTO
	if startupHeaderTO <= 0 {
		startupHeaderTO = chunkHeaderTimeout
	}
	startupStallTO := opts.startupStallTO
	if startupStallTO <= 0 {
		startupStallTO = chunkReadStallTimeout
	}
	if stream == nil || strings.TrimSpace(stream.AudioURL) == "" {
		sc.Close()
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
	hostCap := ytmusic.RangeChunkBytesFor(stream.AudioURL)
	if hostCap > 0 && chunkSize > hostCap {
		chunkSize = hostCap
	}
	if sc != nil && (sc.AudioURL != stream.AudioURL || sc.ChunkSize != chunkSize || sc.Body == nil) {
		sc.Close()
		sc = nil
	}

	minBps := opts.minChunkBytesPerSec
	if minBps <= 0 {
		minBps = defaultMinChunkBps
	}
	trickleGrace := opts.trickleGrace
	if trickleGrace <= 0 {
		trickleGrace = defaultTrickleGrace
	}
	expectedItag := opts.expectedItag
	if expectedItag <= 0 {
		expectedItag = stream.Itag
	}

	var expected int64
	if stream.ContentLengthBytes != nil && *stream.ContentLengthBytes > 0 {
		expected = *stream.ContentLengthBytes
	} else {
		expected = ytmusic.ContentLengthFromURL(stream.AudioURL)
	}

	maxWin := maxParallelPrefetch
	if stream.ProfileID == lossless.ProfileID ||
		(stream.Bitrate != nil && *stream.Bitrate > 512000) ||
		expected > 12<<20 {
		maxWin = maxParallelPrefetchHiRes
	}

	ctx, cancel := context.WithCancel(parentCtx)
	rr := &RangeReader{
		ctx:               ctx,
		cancel:            cancel,
		noRedirHC:         noRedir,
		baseURL:           stream.AudioURL,
		headers:           ytmusic.MediaHeadersFor(stream),
		chunkSize:         chunkSize,
		rangeRequestCap:   hostCap,
		totalSize:         expected,
		expectedItag:      expectedItag,
		allowURL:          allowURL,
		allowRedirect:     allowRedirect,
		bufferWhole:       opts.bufferWhole,
		wakePrefetch:      make(chan struct{}, 1),
		headerTimeout:     chunkHeaderTimeout,
		readStallTimeout:  chunkReadStallTimeout,
		minChunkBytesPerS: minBps,
		trickleGrace:      trickleGrace,
		retryBaseDelay:    defaultChunkRetryBase,
		refreshStream:     opts.refreshStream,
		onTerminalErr:     opts.onTerminalErr,
		onTransportStall:  opts.onTransportStall,
		haveChunk:         make(map[int64]int),
		hotChunks:         make(map[int64]*list.Element),
		hotOrder:          list.New(),
		inFlight:          make(map[int64]*chunkFlight),
		prefetchClaimed:   make(map[int64]bool),
		prefetchWindow:    1,
		maxPrefetchWindow: maxWin,
		prefetch:          1,
		lastErrChunk:      -1,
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

	if sc != nil {
		if ctx.Err() != nil {
			sc.Close()
			rr.cleanupTempFile()
			cancel()
			return nil, io.ErrClosedPipe
		}
		redirectMeta := streamResponseMeta{
			ContentType: sc.RedirectCT,
			Source:      sc.RedirectSrc,
			BitrateKbps: sc.RedirectBR,
		}
		mergedMeta := mergeResponseMeta(redirectMeta, sc.Header)
		if sc.StatusCode == http.StatusOK {
			rr.setResponseMetaFrom(mergedMeta)
			rr.cleanupTempFile()
			var parsedCL int64
			if raw := strings.TrimSpace(sc.Header.Get("Content-Length")); raw != "" {
				if v, pErr := strconv.ParseInt(raw, 10, 64); pErr == nil && v > 0 {
					parsedCL = v
				}
			}
			size := parsedCL
			if size <= 0 {
				size = expected
			}
			body := sc.Body
			if len(sc.Head) > 0 {
				body = &prefixReadCloser{
					r: io.MultiReader(bytes.NewReader(sc.Head), sc.Body),
					c: sc.Body,
				}
			}
			sbCtx, sbCancel := context.WithCancel(ctx)
			var stopWatch func() bool
			if sc.Cancel != nil {
				stopWatch = context.AfterFunc(sbCtx, sc.Cancel)
			}
			combinedCancel := func() {
				sbCancel()
				if stopWatch != nil {
					stopWatch()
				}
				if sc.Cancel != nil {
					sc.Cancel()
				}
			}
			rr.fallback = newStreamBuffer(sbCtx, combinedCancel, body, size, parsedCL > 0, defaultStreamStallTimeout)
			return rr, nil
		}
		if sc.StatusCode != http.StatusPartialContent {
			sc.Close()
			err := wrapMediaSourceError(mergedMeta.Source, &HTTPStatusError{StatusCode: sc.StatusCode})
			rr.cleanupTempFile()
			cancel()
			return nil, err
		}
		rr.setResponseMetaFrom(mergedMeta)
		if sc.ResolvedURL != "" && sc.ResolvedURL != rr.baseURL && shouldCacheRedirectURL(rr.baseURL) {
			rr.cdnURL = sc.ResolvedURL
		}
		if total, ok := parseContentRangeTotal(sc.Header.Get("Content-Range")); ok && total > 0 {
			rr.totalSize = total
		}
		want := chunkSize
		if rr.totalSize > 0 && rr.totalSize < want {
			want = rr.totalSize
		}
		head := sc.Head
		if int64(len(head)) > want {
			head = head[:want]
		}
		if rr.totalSize > 0 && want > startupChunk0Target && int64(len(head)) >= startupChunk0Target {
			if int64(len(head)) == want {
				sc.Close()
				if err := rr.storeChunk(0, head); err != nil {
					rr.cleanupTempFile()
					cancel()
					return nil, err
				}
				if int64(len(head)) < rr.totalSize {
					go rr.prefetchLoop()
				}
				return rr, nil
			}
			buf := make([]byte, want)
			copy(buf, head)
			stopWatch := func() bool { return true }
			if sc.Cancel != nil {
				stopWatch = context.AfterFunc(ctx, sc.Cancel)
			}
			c0Cancel := func() {
				stopWatch()
				if sc.Cancel != nil {
					sc.Cancel()
				}
			}
			rr.chunk0Active = true
			rr.chunk0Buf = buf
			rr.chunk0Written = int64(len(head))
			rr.chunk0Cancel = c0Cancel
			rr.chunk0Done = make(chan struct{})
			go rr.finishChunk0(sc.Body, c0Cancel, want, buf, int64(len(head)))
			return rr, nil
		}
		rem := want - int64(len(head))
		var rest []byte
		var rErr error
		if rem > 0 {
			stopWatch := func() bool { return true }
			if sc.Cancel != nil {
				stopWatch = context.AfterFunc(ctx, sc.Cancel)
			}
			cancelReq := func() {
				if sc.Cancel != nil {
					sc.Cancel()
				}
			}
			rest, _, rErr = readAllWithStallTimeout(sc.Body, rem, startupStallTO, cancelReq)
			stopWatch()
		}
		sc.Close()
		data := make([]byte, 0, len(head)+len(rest))
		data = append(data, head...)
		data = append(data, rest...)
		if rErr != nil {
			if ctx.Err() != nil {
				rr.cleanupTempFile()
				cancel()
				return nil, io.ErrClosedPipe
			}
			if len(data) == 0 || rr.totalSize <= 0 {
				rr.cleanupTempFile()
				cancel()
				return nil, wrapMediaSourceError(mergedMeta.Source, rErr)
			}
		}
		if rr.totalSize <= 0 {
			rr.totalSize = int64(len(data))
			want = rr.totalSize
		}
		if int64(len(data)) < want {
			restData, remErr := rr.fetchRangeRemainder(0, int64(len(data)), want-1, data)
			if remErr != nil {
				rr.cleanupTempFile()
				cancel()
				return nil, wrapMediaSourceError(rr.ResponseMeta().Source, remErr)
			}
			data = restData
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

	reqCtx, reqCancel := context.WithCancel(ctx)
	var headerStalled atomic.Bool
	headerTimer := time.AfterFunc(startupHeaderTO, func() {
		headerStalled.Store(true)
		reqCancel()
	})
	resp, resolvedURL, redirectMeta, _, err := rr.doGet(reqCtx, 0, end, false)
	headerTimer.Stop()
	if err != nil {
		reqCancel()
		if headerStalled.Load() && ctx.Err() == nil {
			err = ErrStreamStalled
		}
		rr.cleanupTempFile()
		cancel()
		return nil, wrapMediaSourceError(redirectMeta.Source, err)
	}
	mergedMeta := mergeResponseMeta(redirectMeta, resp.Header)

	if resp.StatusCode == http.StatusOK {
		// Server ignored Range header; transfer request lifetime into StreamBuffer with stall watchdog.
		rr.setResponseMetaFrom(mergedMeta)
		rr.cleanupTempFile()
		size := resp.ContentLength
		if size <= 0 {
			size = expected
		}
		rr.fallback = newStreamBuffer(reqCtx, reqCancel, resp.Body, size, resp.ContentLength > 0, defaultStreamStallTimeout)
		return rr, nil
	}

	if resp.StatusCode != http.StatusPartialContent {
		_ = resp.Body.Close()
		reqCancel()
		err := wrapMediaSourceError(mergedMeta.Source, &HTTPStatusError{StatusCode: resp.StatusCode})
		rr.cleanupTempFile()
		cancel()
		return nil, err
	}
	rr.setResponseMetaFrom(mergedMeta)
	if resolvedURL != "" && resolvedURL != rr.baseURL && shouldCacheRedirectURL(rr.baseURL) {
		rr.cdnURL = resolvedURL
	}

	if total, ok := parseContentRangeTotal(resp.Header.Get("Content-Range")); ok && total > 0 {
		rr.totalSize = total
	}
	want := chunkSize
	if rr.totalSize > 0 && rr.totalSize < want {
		want = rr.totalSize
	}
	if rr.totalSize > 0 && want > startupChunk0Target {
		head, _, rErr := readAllWithStallTimeout(resp.Body, startupChunk0Target, startupStallTO, reqCancel)
		if rErr != nil {
			_ = resp.Body.Close()
			reqCancel()
			if ctx.Err() != nil {
				rr.cleanupTempFile()
				cancel()
				return nil, io.ErrClosedPipe
			}
			if len(head) == 0 {
				rr.cleanupTempFile()
				cancel()
				return nil, wrapMediaSourceError(mergedMeta.Source, rErr)
			}
			data, remErr := rr.fetchRangeRemainder(0, int64(len(head)), want-1, head)
			if remErr != nil {
				rr.cleanupTempFile()
				cancel()
				return nil, wrapMediaSourceError(rr.ResponseMeta().Source, remErr)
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
		if int64(len(head)) < startupChunk0Target {
			_ = resp.Body.Close()
			reqCancel()
			data, remErr := rr.fetchRangeRemainder(0, int64(len(head)), want-1, head)
			if remErr != nil {
				rr.cleanupTempFile()
				cancel()
				return nil, wrapMediaSourceError(rr.ResponseMeta().Source, remErr)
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
		buf := make([]byte, want)
		copy(buf, head)
		rr.chunk0Active = true
		rr.chunk0Buf = buf
		rr.chunk0Written = int64(len(head))
		rr.chunk0Cancel = reqCancel
		rr.chunk0Done = make(chan struct{})
		go rr.finishChunk0(resp.Body, reqCancel, want, buf, int64(len(head)))
		return rr, nil
	}
	data, _, rErr := readAllWithStallTimeout(resp.Body, want, startupStallTO, reqCancel)
	_ = resp.Body.Close()
	reqCancel()
	if rErr != nil {
		if ctx.Err() != nil {
			rr.cleanupTempFile()
			cancel()
			return nil, io.ErrClosedPipe
		}
		if len(data) == 0 || rr.totalSize <= 0 {
			rr.cleanupTempFile()
			cancel()
			return nil, wrapMediaSourceError(mergedMeta.Source, rErr)
		}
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
			return nil, wrapMediaSourceError(rr.ResponseMeta().Source, rErr)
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

func mergeResponseMeta(prev streamResponseMeta, h http.Header) streamResponseMeta {
	meta := prev
	if ct := strings.TrimSpace(h.Get("Content-Type")); ct != "" {
		meta.ContentType = ct
	}
	if src := strings.TrimSpace(h.Get("X-Source")); src != "" {
		meta.Source = src
	}
	if raw := strings.TrimSpace(h.Get("X-Bitrate")); raw != "" {
		if v, err := strconv.Atoi(raw); err == nil && v > 0 {
			meta.BitrateKbps = v
		}
	}
	return meta
}

func (rr *RangeReader) setResponseMetaFrom(meta streamResponseMeta) {
	rr.mu.Lock()
	rr.respMeta = meta
	rr.mu.Unlock()
}

func (rr *RangeReader) updateResponseMeta(redirectMeta streamResponseMeta, h http.Header) {
	rr.mu.Lock()
	meta := mergeResponseMeta(rr.respMeta, h)
	if redirectMeta.Source != "" {
		meta.Source = redirectMeta.Source
	}
	if src := strings.TrimSpace(h.Get("X-Source")); src != "" {
		meta.Source = src
	}
	if redirectMeta.ContentType != "" && meta.ContentType == "" {
		meta.ContentType = redirectMeta.ContentType
	}
	if redirectMeta.BitrateKbps > 0 && meta.BitrateKbps == 0 {
		meta.BitrateKbps = redirectMeta.BitrateKbps
	}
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
	if !rr.prefetchStopped && rr.lastErr != nil && rr.lastErrChunk == idx {
		rr.lastErr = nil
		rr.lastErrChunk = -1
	}
	saveFn, saveSize := rr.prepareSaveLocked()
	rr.mu.Unlock()
	if saveFn != nil {
		go rr.runSave(saveFn, saveSize)
	}
	return nil
}

// IsFullyBuffered reports whether every chunk of the stream is stored cleanly without error.
func (rr *RangeReader) IsFullyBuffered() bool {
	if rr.fallback != nil {
		return rr.fallback.IsFullyBuffered()
	}
	rr.mu.Lock()
	defer rr.mu.Unlock()
	return rr.totalSize > 0 && rr.lastErr == nil && rr.allChunksCachedLocked()
}

// EnableSaveOnComplete invokes fn once with a safe snapshot reader after all chunks are cached to disk.
func (rr *RangeReader) EnableSaveOnComplete(fn func(r io.Reader, size int64)) {
	if fn == nil {
		return
	}
	if rr.fallback != nil {
		rr.fallback.EnableSaveOnComplete(fn)
		return
	}
	rr.mu.Lock()
	rr.saveFn = fn
	saveFn, saveSize := rr.prepareSaveLocked()
	rr.mu.Unlock()
	if saveFn != nil {
		go rr.runSave(saveFn, saveSize)
	}
}

func (rr *RangeReader) prepareSaveLocked() (func(io.Reader, int64), int64) {
	if rr.saveFn == nil || rr.saved || rr.closed || rr.file == nil || rr.lastErr != nil || rr.totalSize <= 0 || !rr.allChunksCachedLocked() {
		return nil, 0
	}
	rr.saved = true
	return rr.saveFn, rr.totalSize
}

func (rr *RangeReader) runSave(fn func(io.Reader, int64), size int64) {
	fn(&rangeReaderSnapshotReader{rr: rr, size: size}, size)
}

type rangeReaderSnapshotReader struct {
	rr   *RangeReader
	off  int64
	size int64
}

func (r *rangeReaderSnapshotReader) Read(p []byte) (int, error) {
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
	rr := r.rr
	rr.mu.Lock()
	if rr.closed || rr.file == nil {
		rr.mu.Unlock()
		return 0, io.ErrClosedPipe
	}
	f := rr.file
	rr.activeIO++
	rr.mu.Unlock()

	n, err := f.ReadAt(p[:want], r.off)

	rr.mu.Lock()
	rr.activeIO--
	closed := rr.closed
	rr.cond.Broadcast()
	rr.mu.Unlock()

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
		if rr.closed || rr.ctx.Err() != nil {
			rr.mu.Unlock()
			return
		}
		if rr.allChunksCachedLocked() {
			saveFn, saveSize := rr.prepareSaveLocked()
			rr.mu.Unlock()
			if saveFn != nil {
				go rr.runSave(saveFn, saveSize)
			}
			return
		}
		if rr.prefetchStopped {
			active := rr.activePrefetch
			rr.mu.Unlock()
			if active == 0 {
				return
			}
			select {
			case <-rr.wakePrefetch:
				continue
			case <-rr.ctx.Done():
				return
			}
		}
		if rr.demandWaiters > 0 || rr.activePrefetch >= rr.prefetchWindow {
			rr.mu.Unlock()
			select {
			case <-rr.wakePrefetch:
				continue
			case <-rr.ctx.Done():
				return
			}
		}
		totalChunks := (rr.totalSize + rr.chunkSize - 1) / rr.chunkSize
		cur := rr.curChunk
		whole := rr.bufferWhole && rr.totalSize > 0 && rr.totalSize <= maxWholeBufferBytes
		var limit int64
		if whole {
			limit = totalChunks - 1
		} else {
			limit = cur + maxPrefetchAhead
			if limit >= totalChunks {
				limit = totalChunks - 1
			}
		}
		idx := rr.prefetch
		found := false
		for idx <= limit {
			_, have := rr.haveChunk[idx]
			_, busy := rr.inFlight[idx]
			claimed := rr.prefetchClaimed[idx]
			if !have && !busy && !claimed {
				found = true
				break
			}
			idx++
		}
		if !found && whole {
			backLimit := rr.prefetch - 1
			if backLimit > limit {
				backLimit = limit
			}
			for b := int64(0); b <= backLimit; b++ {
				_, have := rr.haveChunk[b]
				_, busy := rr.inFlight[b]
				claimed := rr.prefetchClaimed[b]
				if !have && !busy && !claimed {
					idx = b
					found = true
					break
				}
			}
		}
		if !found {
			if idx > limit && rr.activePrefetch == 0 {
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
		rr.prefetchClaimed[idx] = true
		rr.activePrefetch++
		rr.mu.Unlock()

		go rr.runPrefetchWorker(idx)
	}
}

func (rr *RangeReader) runPrefetchWorker(idx int64) {
	t0 := time.Now()
	data, err := rr.fetchChunk(idx, true)
	elapsed := time.Since(t0)

	if err == nil {
		secs := elapsed.Seconds()
		if secs < 0.001 {
			secs = 0.001
		}
		rate := float64(len(data)) / secs
		rr.mu.Lock()
		delete(rr.prefetchClaimed, idx)
		rr.activePrefetch--
		if rate > rr.bestBytesPerSec {
			rr.bestBytesPerSec = rate
		}
		if rr.bestBytesPerSec > 0 && rate >= 0.75*rr.bestBytesPerSec {
			if rr.prefetchWindow < rr.maxPrefetchWindow {
				rr.prefetchWindow++
			}
		} else if rr.bestBytesPerSec > 0 && rate < 0.40*rr.bestBytesPerSec {
			rr.prefetchWindow = 1
		}
		rr.mu.Unlock()
		rr.wake()
		return
	}

	terminal := isTerminalHTTPStatus(err)
	var onTerm func(error)
	rr.mu.Lock()
	rr.prefetchWindow = 1
	closed := rr.closed
	if terminal && !closed {
		rr.lastErr = err
		rr.lastErrChunk = idx
		rr.prefetchStopped = true
		onTerm = rr.onTerminalErr
	} else if !closed && idx < rr.prefetch {
		rr.prefetch = idx
	}
	if terminal || closed {
		delete(rr.prefetchClaimed, idx)
		rr.activePrefetch--
		rr.mu.Unlock()
		if onTerm != nil {
			onTerm(err)
		}
		rr.wake()
		return
	}
	rr.mu.Unlock()

	t := time.NewTimer(prefetchErrorBackoff)
	select {
	case <-t.C:
	case <-rr.ctx.Done():
		t.Stop()
	}
	rr.mu.Lock()
	delete(rr.prefetchClaimed, idx)
	rr.activePrefetch--
	rr.mu.Unlock()
	rr.wake()
}

func (rr *RangeReader) fetchChunk(idx int64, isPrefetch bool) ([]byte, error) {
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
	if fl, busy := rr.inFlight[idx]; busy {
		if !isPrefetch && fl.wakeRetry != nil {
			select {
			case fl.wakeRetry <- struct{}{}:
			default:
			}
		}
		rr.mu.Unlock()
		select {
		case <-fl.done:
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
		if fl.err != nil {
			if !isPrefetch {
				rr.lastErr = fl.err
				rr.lastErrChunk = idx
				if isTerminalHTTPStatus(fl.err) {
					rr.prefetchStopped = true
				}
			}
			return nil, fl.err
		}
		if rr.lastErr != nil {
			return nil, rr.lastErr
		}
		return nil, ErrStreamTruncated
	}
	fl := &chunkFlight{
		done:      make(chan struct{}),
		wakeRetry: make(chan struct{}, 1),
	}
	rr.inFlight[idx] = fl
	start := idx * rr.chunkSize
	if start >= rr.totalSize {
		delete(rr.inFlight, idx)
		close(fl.done)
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
		fl.err = err
		if err != nil && !rr.closed && !isPrefetch {
			rr.lastErr = err
			rr.lastErrChunk = idx
			if isTerminalHTTPStatus(err) {
				rr.prefetchStopped = true
			}
		}
		delete(rr.inFlight, idx)
		close(fl.done)
		rr.mu.Unlock()
	}

	data, err := rr.fetchRangeRemainderWithWake(idx, start, end, nil, fl.wakeRetry)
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

func readAllWithStallTimeout(r io.Reader, limit int64, stallTimeout time.Duration, cancelReq func()) ([]byte, bool, error) {
	return readAllWithWatchdog(r, limit, stallTimeout, 0, 0, 0, cancelReq)
}

func readAllWithWatchdog(
	r io.Reader,
	limit int64,
	stallTimeout, trickleGrace time.Duration,
	minBytesPerSec float64,
	maxDuration time.Duration,
	cancelReq func(),
) ([]byte, bool, error) {
	var stalled atomic.Bool
	var timer *time.Timer
	var maxTimer *time.Timer
	if stallTimeout > 0 && cancelReq != nil {
		timer = time.AfterFunc(stallTimeout, func() {
			stalled.Store(true)
			cancelReq()
		})
		defer timer.Stop()
	}
	if maxDuration > 0 && cancelReq != nil {
		maxTimer = time.AfterFunc(maxDuration, func() {
			stalled.Store(true)
			cancelReq()
		})
		defer maxTimer.Stop()
	}
	var out []byte
	var buf [32 * 1024]byte
	startTime := time.Now()
	var trickleMu sync.Mutex
	var trickleDone bool
	var trickleTimer *time.Timer
	var readBytes atomic.Int64
	if minBytesPerSec > 0 && trickleGrace > 0 && cancelReq != nil {
		var check func()
		check = func() {
			trickleMu.Lock()
			if trickleDone || stalled.Load() {
				trickleMu.Unlock()
				return
			}
			elapsed := time.Since(startTime).Seconds()
			got := readBytes.Load()
			if elapsed > 0 && got < limit && float64(got)/elapsed < minBytesPerSec {
				stalled.Store(true)
				trickleDone = true
				trickleMu.Unlock()
				cancelReq()
				return
			}
			if got >= limit {
				trickleDone = true
				trickleMu.Unlock()
				return
			}
			trickleTimer = time.AfterFunc(min(trickleGrace, 500*time.Millisecond), check)
			trickleMu.Unlock()
		}
		trickleMu.Lock()
		trickleTimer = time.AfterFunc(trickleGrace, check)
		trickleMu.Unlock()
		defer func() {
			trickleMu.Lock()
			trickleDone = true
			if trickleTimer != nil {
				trickleTimer.Stop()
			}
			trickleMu.Unlock()
		}()
	}
	for int64(len(out)) < limit {
		rem := limit - int64(len(out))
		chunk := buf[:]
		if rem < int64(len(chunk)) {
			chunk = buf[:rem]
		}
		n, err := r.Read(chunk)
		if n > 0 {
			out = append(out, chunk[:n]...)
			readBytes.Store(int64(len(out)))
			if timer != nil && !stalled.Load() {
				timer.Reset(stallTimeout)
			}
			if minBytesPerSec > 0 && trickleGrace > 0 && int64(len(out)) < limit {
				if elapsed := time.Since(startTime); elapsed >= trickleGrace && float64(len(out))/elapsed.Seconds() < minBytesPerSec {
					stalled.Store(true)
					if cancelReq != nil {
						cancelReq()
					}
					return out, true, ErrStreamStalled
				}
			}
		}
		if err != nil {
			if stalled.Load() {
				return out, true, ErrStreamStalled
			}
			if err == io.EOF {
				return out, false, nil
			}
			return out, false, err
		}
	}
	return out, false, nil
}

func readIntoWithWatchdog(
	r io.Reader,
	dst []byte,
	onProgress func(int),
	stallTimeout, trickleGrace time.Duration,
	minBytesPerSec float64,
	maxDuration time.Duration,
	cancelReq func(),
) (int, bool, error) {
	limit := len(dst)
	var stalled atomic.Bool
	var timer *time.Timer
	var maxTimer *time.Timer
	if stallTimeout > 0 && cancelReq != nil {
		timer = time.AfterFunc(stallTimeout, func() {
			stalled.Store(true)
			cancelReq()
		})
		defer timer.Stop()
	}
	if maxDuration > 0 && cancelReq != nil {
		maxTimer = time.AfterFunc(maxDuration, func() {
			stalled.Store(true)
			cancelReq()
		})
		defer maxTimer.Stop()
	}
	startTime := time.Now()
	var trickleMu sync.Mutex
	var trickleDone bool
	var trickleTimer *time.Timer
	var readBytes atomic.Int64
	if minBytesPerSec > 0 && trickleGrace > 0 && cancelReq != nil {
		var check func()
		check = func() {
			trickleMu.Lock()
			if trickleDone || stalled.Load() {
				trickleMu.Unlock()
				return
			}
			elapsed := time.Since(startTime).Seconds()
			got := readBytes.Load()
			if elapsed > 0 && got < int64(limit) && float64(got)/elapsed < minBytesPerSec {
				stalled.Store(true)
				trickleDone = true
				trickleMu.Unlock()
				cancelReq()
				return
			}
			if got >= int64(limit) {
				trickleDone = true
				trickleMu.Unlock()
				return
			}
			trickleTimer = time.AfterFunc(min(trickleGrace, 500*time.Millisecond), check)
			trickleMu.Unlock()
		}
		trickleMu.Lock()
		trickleTimer = time.AfterFunc(trickleGrace, check)
		trickleMu.Unlock()
		defer func() {
			trickleMu.Lock()
			trickleDone = true
			if trickleTimer != nil {
				trickleTimer.Stop()
			}
			trickleMu.Unlock()
		}()
	}
	pos := 0
	for pos < limit {
		hi := min(pos+32*1024, limit)
		n, err := r.Read(dst[pos:hi])
		if n > 0 {
			pos += n
			readBytes.Store(int64(pos))
			if onProgress != nil {
				onProgress(n)
			}
			if timer != nil && !stalled.Load() {
				timer.Reset(stallTimeout)
			}
			if minBytesPerSec > 0 && trickleGrace > 0 && pos < limit {
				if elapsed := time.Since(startTime); elapsed >= trickleGrace && float64(pos)/elapsed.Seconds() < minBytesPerSec {
					stalled.Store(true)
					if cancelReq != nil {
						cancelReq()
					}
					return pos, true, ErrStreamStalled
				}
			}
		}
		if err != nil {
			if stalled.Load() {
				return pos, true, ErrStreamStalled
			}
			if err == io.EOF {
				return pos, false, nil
			}
			return pos, false, err
		}
	}
	return pos, false, nil
}

func (rr *RangeReader) finishChunk0(body io.ReadCloser, reqCancel context.CancelFunc, want int64, buf []byte, written int64) {
	defer close(rr.chunk0Done)
	rem := want - written
	maxSubDur := minSubFetchDeadline
	if rr.minChunkBytesPerS > 0 && rem > 0 {
		if est := time.Duration(float64(rem)/rr.minChunkBytesPerS*float64(time.Second)) + rr.trickleGrace; est > maxSubDur {
			maxSubDur = est
		}
	}
	nRead, _, rErr := readIntoWithWatchdog(
		body,
		buf[written:want],
		func(n int) {
			rr.mu.Lock()
			rr.chunk0Written += int64(n)
			rr.cond.Broadcast()
			rr.mu.Unlock()
		},
		rr.readStallTimeout,
		rr.trickleGrace,
		rr.minChunkBytesPerS,
		maxSubDur,
		reqCancel,
	)
	_ = body.Close()
	if reqCancel != nil {
		reqCancel()
	}
	rr.mu.Lock()
	rr.chunk0Cancel = nil
	rr.mu.Unlock()

	if rr.ctx.Err() != nil {
		rr.mu.Lock()
		rr.chunk0Active = false
		rr.chunk0Buf = nil
		rr.cond.Broadcast()
		rr.mu.Unlock()
		return
	}

	totalRead := written + int64(nRead)
	data := buf[:totalRead]
	if rErr != nil || totalRead < want {
		if rErr != nil {
			rr.clearCDN()
			rr.closeIdleConns()
		}
		fullData, remErr := rr.fetchRangeRemainder(0, totalRead, want-1, data)
		if remErr != nil {
			var onTerm func(error)
			rr.mu.Lock()
			if !rr.closed {
				rr.chunk0Err = remErr
				rr.lastErr = remErr
				rr.lastErrChunk = 0
				if isTerminalHTTPStatus(remErr) {
					rr.prefetchStopped = true
					onTerm = rr.onTerminalErr
				}
			}
			rr.chunk0Active = false
			rr.chunk0Buf = nil
			rr.cond.Broadcast()
			rr.mu.Unlock()
			if onTerm != nil {
				onTerm(remErr)
			}
			return
		}
		data = fullData
	}

	if err := rr.storeChunk(0, data); err != nil {
		rr.mu.Lock()
		if !rr.closed {
			rr.chunk0Err = err
			rr.lastErr = err
			rr.lastErrChunk = 0
		}
		rr.chunk0Active = false
		rr.chunk0Buf = nil
		rr.cond.Broadcast()
		rr.mu.Unlock()
		return
	}

	rr.mu.Lock()
	rr.chunk0Active = false
	rr.chunk0Buf = nil
	rr.cond.Broadcast()
	closed := rr.closed
	totalSize := rr.totalSize
	rr.mu.Unlock()
	if !closed && rr.ctx.Err() == nil && int64(len(data)) < totalSize {
		go rr.prefetchLoop()
	}
}

func (rr *RangeReader) readProgressiveChunk0(curOff int64, dst []byte) (int, bool, error) {
	rr.mu.Lock()
	for !rr.closed && rr.ctx.Err() == nil && rr.chunk0Active && curOff >= rr.chunk0Written {
		rr.cond.Wait()
	}
	if rr.closed || rr.ctx.Err() != nil {
		rr.mu.Unlock()
		return 0, true, io.ErrClosedPipe
	}
	if rr.chunk0Active && curOff < rr.chunk0Written {
		slice := rr.chunk0Buf[curOff:rr.chunk0Written]
		rr.mu.Unlock()
		return copy(dst, slice), true, nil
	}
	err := rr.chunk0Err
	rr.mu.Unlock()
	if err != nil {
		return 0, true, err
	}
	return 0, false, nil
}

func (rr *RangeReader) tryRefreshStream(observedGen uint64, cause error) bool {
	if rr.refreshStream == nil {
		return false
	}
	rr.refreshMu.Lock()
	defer rr.refreshMu.Unlock()
	if rr.ctx.Err() != nil {
		return false
	}
	if rr.refreshGen != observedGen {
		// Another worker already refreshed the stream URL while we waited.
		return true
	}
	if rr.refreshCount >= maxStreamRefreshes {
		return false
	}
	rr.refreshCount++
	next, err := rr.refreshStream(rr.ctx, cause)
	if err != nil || next == nil || strings.TrimSpace(next.AudioURL) == "" || next.SabrBootstrap != nil {
		return false
	}
	if rr.allowURL != nil && !rr.allowURL(next.AudioURL) {
		return false
	}
	if rr.expectedItag > 0 && next.Itag > 0 && next.Itag != rr.expectedItag {
		return false
	}
	newTotal := int64(0)
	if next.ContentLengthBytes != nil && *next.ContentLengthBytes > 0 {
		newTotal = *next.ContentLengthBytes
	} else {
		newTotal = ytmusic.ContentLengthFromURL(next.AudioURL)
	}
	rr.mu.Lock()
	if rr.closed || (newTotal > 0 && rr.totalSize > 0 && newTotal != rr.totalSize) {
		rr.mu.Unlock()
		return false
	}
	rr.baseURL = next.AudioURL
	rr.headers = ytmusic.MediaHeadersFor(next)
	rr.cdnURL = ""
	rr.rangeRequestCap = ytmusic.RangeChunkBytesFor(next.AudioURL)
	rr.prefetchStopped = false
	rr.refreshGen++
	rr.mu.Unlock()
	rr.wake()
	return true
}

func (rr *RangeReader) currentRefreshGen() uint64 {
	rr.refreshMu.Lock()
	gen := rr.refreshGen
	rr.refreshMu.Unlock()
	return gen
}

func (rr *RangeReader) fetchRangeRemainder(idx, start, end int64, prefix []byte) ([]byte, error) {
	return rr.fetchRangeRemainderWithWake(idx, start, end, prefix, nil)
}

func (rr *RangeReader) fetchRangeRemainderWithWake(idx, start, end int64, prefix []byte, wakeRetry <-chan struct{}) ([]byte, error) {
	chunkStart := idx * rr.chunkSize
	want := end - chunkStart + 1
	buf := make([]byte, len(prefix), want)
	copy(buf, prefix)

	attempts := 0
	subFetches := 0
	forceBase := false
	refreshesTried := 0
	var lastErr error

	for int64(len(buf)) < want && subFetches < maxChunkSubFetches {
		if rr.ctx.Err() != nil {
			return nil, io.ErrClosedPipe
		}
		if attempts >= maxChunkAttempts {
			if lastErr != nil && refreshesTried < maxStreamRefreshes && rr.tryRefreshStream(rr.currentRefreshGen(), lastErr) {
				refreshesTried++
				attempts = 0
				forceBase = true
				continue
			}
			break
		}
		subFetches++
		curStart := chunkStart + int64(len(buf))
		useCachedCDN := attempts == 0 && !forceBase

		reqCtx, reqCancel := context.WithCancel(rr.ctx)
		var headerStalled atomic.Bool
		headerTimer := time.AfterFunc(rr.headerTimeout, func() {
			headerStalled.Store(true)
			reqCancel()
		})
		resp, resolvedURL, redirectMeta, usedCDN, reqEnd, obsGen, err := rr.doGetCapped(reqCtx, curStart, end, useCachedCDN)
		headerTimer.Stop()
		if err != nil {
			reqCancel()
			if rr.ctx.Err() != nil {
				return nil, io.ErrClosedPipe
			}
			if headerStalled.Load() {
				err = ErrStreamStalled
				attempts += 2
			} else {
				attempts++
			}
			rr.clearCDN()
			rr.closeIdleConns()
			forceBase = true
			lastErr = err
			if !rr.retrySleepWake(attempts, 0, wakeRetry) {
				return nil, io.ErrClosedPipe
			}
			continue
		}

		status := resp.StatusCode
		if status != http.StatusPartialContent {
			retryAfter := parseRetryAfter(resp.Header.Get("Retry-After"))
			_ = resp.Body.Close()
			reqCancel()
			if status == http.StatusUnauthorized ||
				status == http.StatusForbidden ||
				status == http.StatusGone ||
				status == http.StatusOK {
				httpErr := &HTTPStatusError{StatusCode: status}
				if usedCDN {
					rr.clearCDN()
					forceBase = true
					lastErr = httpErr
					attempts++
					continue
				}
				if status != http.StatusOK && refreshesTried < maxStreamRefreshes && rr.tryRefreshStream(obsGen, httpErr) {
					refreshesTried++
					attempts = 0
					forceBase = true
					continue
				}
				return nil, httpErr
			}
			if status == http.StatusNotFound {
				httpErr := &HTTPStatusError{StatusCode: status}
				if refreshesTried < maxStreamRefreshes && rr.tryRefreshStream(obsGen, httpErr) {
					refreshesTried++
					attempts = 0
					forceBase = true
					continue
				}
				return nil, httpErr
			}
			if status == http.StatusTooManyRequests || status >= 500 {
				rr.clearCDN()
				forceBase = true
				lastErr = &HTTPStatusError{StatusCode: status}
				attempts++
				if !rr.retrySleepWake(attempts, retryAfter, wakeRetry) {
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
			reqCancel()
			rr.clearCDN()
			forceBase = true
			lastErr = fmt.Errorf("player: unexpected Content-Range start %d (want %d)", crStart, curStart)
			attempts++
			continue
		}

		if redirectMeta.Source != "" || strings.TrimSpace(resp.Header.Get("X-Source")) != "" {
			rr.updateResponseMeta(redirectMeta, resp.Header)
		}

		rem := reqEnd - curStart + 1
		if wantRem := want - int64(len(buf)); wantRem < rem {
			rem = wantRem
		}
		maxSubDur := minSubFetchDeadline
		if rr.minChunkBytesPerS > 0 {
			if est := time.Duration(float64(rem)/rr.minChunkBytesPerS*float64(time.Second)) + rr.trickleGrace; est > maxSubDur {
				maxSubDur = est
			}
		}
		part, bodyStalled, rErr := readAllWithWatchdog(resp.Body, rem, rr.readStallTimeout, rr.trickleGrace, rr.minChunkBytesPerS, maxSubDur, reqCancel)
		_ = resp.Body.Close()
		reqCancel()

		if rErr != nil {
			if rr.ctx.Err() != nil {
				return nil, io.ErrClosedPipe
			}
			if len(part) > 0 && int64(len(buf)+len(part)) <= want {
				buf = append(buf, part...)
			}
			rr.clearCDN()
			rr.closeIdleConns()
			forceBase = true
			lastErr = rErr
			if len(part) > 0 && !bodyStalled {
				attempts = 0
				if !rr.sleepWithCtxWake(rr.retryBaseDelay, wakeRetry) {
					return nil, io.ErrClosedPipe
				}
				continue
			}
			if bodyStalled {
				attempts += 2
			} else {
				attempts++
			}
			if !rr.retrySleepWake(attempts, 0, wakeRetry) {
				return nil, io.ErrClosedPipe
			}
			continue
		}

		if resolvedURL != "" {
			rr.mu.Lock()
			if resolvedURL != rr.baseURL && shouldCacheRedirectURL(rr.baseURL) {
				rr.cdnURL = resolvedURL
			}
			rr.mu.Unlock()
		}
		if len(part) == 0 {
			rr.clearCDN()
			forceBase = true
			lastErr = ErrStreamTruncated
			attempts++
			if !rr.retrySleepWake(attempts, 0, wakeRetry) {
				return nil, io.ErrClosedPipe
			}
			continue
		}
		buf = append(buf, part...)
		attempts = 0
	}

	if int64(len(buf)) < want {
		if lastErr == nil {
			lastErr = ErrStreamTruncated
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

func (rr *RangeReader) closeIdleConns() {
	if rr.noRedirHC != nil {
		if tr, ok := rr.noRedirHC.Transport.(*http.Transport); ok {
			tr.CloseIdleConnections()
		}
	}
	if rr.onTransportStall != nil {
		rr.onTransportStall()
	}
}

// Cancel aborts in-flight HTTP requests immediately without removing the backing
// temp file (Close removes the file once readers finish).
func (rr *RangeReader) Cancel() {
	rr.cancel()
	rr.mu.Lock()
	c0 := rr.chunk0Cancel
	rr.cond.Broadcast()
	rr.mu.Unlock()
	if c0 != nil {
		c0()
	}
	if rr.fallback != nil {
		rr.fallback.Cancel()
	}
}

func parseRetryAfter(raw string) time.Duration {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return 0
	}
	secs, err := strconv.Atoi(raw)
	if err != nil || secs <= 0 {
		return 0
	}
	d := time.Duration(secs) * time.Second
	if d > maxRetryAfterDelay {
		return maxRetryAfterDelay
	}
	return d
}

func (rr *RangeReader) sleepWithCtx(delay time.Duration) bool {
	return rr.sleepWithCtxWake(delay, nil)
}

func (rr *RangeReader) sleepWithCtxWake(delay time.Duration, wake <-chan struct{}) bool {
	if delay <= 0 {
		return rr.ctx.Err() == nil
	}
	t := time.NewTimer(delay)
	defer t.Stop()
	select {
	case <-t.C:
		return true
	case <-wake:
		return rr.ctx.Err() == nil
	case <-rr.ctx.Done():
		return false
	}
}

func (rr *RangeReader) retrySleep(attempt int, retryAfter time.Duration) bool {
	return rr.retrySleepWake(attempt, retryAfter, nil)
}

func (rr *RangeReader) retrySleepWake(attempt int, retryAfter time.Duration, wake <-chan struct{}) bool {
	if attempt <= 0 || attempt >= maxChunkAttempts {
		return rr.ctx.Err() == nil
	}
	delay := rr.retryBaseDelay << min(attempt-1, 3)
	if delay > maxChunkRetryDelay {
		delay = maxChunkRetryDelay
	}
	if retryAfter > delay {
		delay = min(retryAfter, maxRetryAfterDelay)
	}
	return rr.sleepWithCtxWake(delay, wake)
}

func (rr *RangeReader) doGet(ctx context.Context, start, end int64, useCachedCDN bool) (*http.Response, string, streamResponseMeta, bool, error) {
	resp, resolvedURL, meta, usedCDN, _, _, err := rr.doGetCapped(ctx, start, end, useCachedCDN)
	return resp, resolvedURL, meta, usedCDN, err
}

func (rr *RangeReader) doGetCapped(ctx context.Context, start, end int64, useCachedCDN bool) (*http.Response, string, streamResponseMeta, bool, int64, uint64, error) {
	rr.mu.Lock()
	cur := rr.baseURL
	usedCDN := false
	if useCachedCDN && rr.cdnURL != "" {
		cur = rr.cdnURL
		usedCDN = true
	}
	headers := maps.Clone(rr.headers)
	if rr.rangeRequestCap > 0 && end-start+1 > rr.rangeRequestCap {
		end = start + rr.rangeRequestCap - 1
	}
	obsGen := rr.refreshGen
	rr.mu.Unlock()

	var redirectMeta streamResponseMeta
	for hop := range maxMediaRedirects {
		check := rr.allowURL
		if (hop > 0 || usedCDN) && rr.allowRedirect != nil {
			check = rr.allowRedirect
		}
		if check != nil && !check(cur) {
			return nil, "", redirectMeta, usedCDN, end, obsGen, errors.New("player: disallowed media URL")
		}
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, cur, nil)
		if err != nil {
			return nil, "", redirectMeta, usedCDN, end, obsGen, err
		}
		for k, v := range headers {
			req.Header.Set(k, v)
		}
		req.Header.Set("Range", fmt.Sprintf("bytes=%d-%d", start, end))
		resp, err := rr.noRedirHC.Do(req)
		if err != nil {
			return nil, "", redirectMeta, usedCDN, end, obsGen, err
		}
		if resp.StatusCode < 300 || resp.StatusCode >= 400 {
			return resp, cur, redirectMeta, usedCDN, end, obsGen, nil
		}
		redirectMeta = mergeResponseMeta(redirectMeta, resp.Header)
		loc := resp.Header.Get("Location")
		_ = resp.Body.Close()
		if loc == "" {
			return nil, "", redirectMeta, usedCDN, end, obsGen, errors.New("player: redirect missing Location")
		}
		base, err := url.Parse(cur)
		if err != nil {
			return nil, "", redirectMeta, usedCDN, end, obsGen, err
		}
		rel, err := url.Parse(loc)
		if err != nil {
			return nil, "", redirectMeta, usedCDN, end, obsGen, err
		}
		cur = base.ResolveReference(rel).String()
	}
	return nil, "", redirectMeta, usedCDN, end, obsGen, errors.New("player: too many media redirects")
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

		if data, ok, err := rr.readCachedChunk(idx); err != nil {
			return written, err
		} else if ok {
			inChunk := curOff - idx*rr.chunkSize
			if inChunk >= int64(len(data)) {
				return written, io.EOF
			}
			n := copy(p[written:], data[inChunk:])
			written += n
			continue
		}

		if idx == 0 {
			n, handled, err := rr.readProgressiveChunk0(curOff, p[written:])
			if handled {
				written += n
				if err != nil {
					return written, err
				}
				continue
			}
			if data, ok, err := rr.readCachedChunk(0); err != nil {
				return written, err
			} else if ok {
				if curOff >= int64(len(data)) {
					return written, io.EOF
				}
				n := copy(p[written:], data[curOff:])
				written += n
				continue
			}
		}

		rr.mu.Lock()
		rr.demandWaiters++
		rr.mu.Unlock()
		data, err := rr.fetchChunk(idx, false)
		rr.mu.Lock()
		rr.demandWaiters--
		rr.mu.Unlock()
		rr.wake()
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
	c0 := rr.chunk0Cancel
	rr.chunk0Cancel = nil
	rr.cond.Broadcast()
	rr.mu.Unlock()

	rr.cancel()
	if c0 != nil {
		c0()
	}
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
