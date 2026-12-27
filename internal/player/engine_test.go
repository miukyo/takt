package player

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/egoist/mygo/audio"
	"github.com/miukyo/innertubex/extraction"
	"github.com/miukyo/innertubex/pages"

	"takt/internal/domain"
	"takt/internal/lossless"
	"takt/internal/ytmusic"
)

func TestRangeReaderChunkedAndSeek(t *testing.T) {
	payload := make([]byte, 300*1024)
	for i := range payload {
		payload[i] = byte(i % 251)
	}
	var hits atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		rng := r.Header.Get("Range")
		if !strings.HasPrefix(rng, "bytes=") {
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write(payload)
			return
		}
		parts := strings.Split(strings.TrimPrefix(rng, "bytes="), "-")
		start, _ := strconv.ParseInt(parts[0], 10, 64)
		end, _ := strconv.ParseInt(parts[1], 10, 64)
		if end >= int64(len(payload)) {
			end = int64(len(payload)) - 1
		}
		w.Header().Set("Content-Range", fmt.Sprintf("bytes %d-%d/%d", start, end, len(payload)))
		w.WriteHeader(http.StatusPartialContent)
		_, _ = w.Write(payload[start : end+1])
	}))
	defer srv.Close()

	cl := int64(len(payload))
	stream := &extraction.ExtractedStream{
		AudioURL:            srv.URL + "/videoplayback",
		ContentLengthBytes:  &cl,
		RangeChunkSizeBytes: 128 * 1024,
	}
	rr, err := newRangeReaderWithPolicy(context.Background(), srv.Client(), stream, func(string) bool { return true })
	if err != nil {
		t.Fatalf("newRangeReaderWithPolicy: %v", err)
	}
	defer rr.Close()

	size, err := rr.Seek(0, io.SeekEnd)
	if err != nil || size != int64(len(payload)) {
		t.Fatalf("SeekEnd = %d, %v; want %d", size, err, len(payload))
	}

	// Out-of-order read near end.
	tail := make([]byte, 1024)
	n, err := rr.ReadAt(tail, int64(len(payload)-1024))
	if err != nil || n != 1024 || !bytes.Equal(tail, payload[len(payload)-1024:]) {
		t.Fatalf("ReadAt tail mismatch: n=%d err=%v", n, err)
	}

	// Cached read from chunk 0 should succeed accurately.
	head := make([]byte, 512)
	n, err = rr.ReadAt(head, 0)
	if err != nil || n != 512 || !bytes.Equal(head, payload[:512]) {
		t.Fatalf("ReadAt head mismatch: n=%d err=%v", n, err)
	}
}

func TestRangeReader200Fallback(t *testing.T) {
	payload := []byte("hello streaming world without range support")
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Length", strconv.Itoa(len(payload)))
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write(payload)
	}))
	defer srv.Close()

	stream := &extraction.ExtractedStream{AudioURL: srv.URL + "/videoplayback"}
	rr, err := newRangeReaderWithPolicy(context.Background(), srv.Client(), stream, func(string) bool { return true })
	if err != nil {
		t.Fatalf("fallback failed: %v", err)
	}
	defer rr.Close()

	got, err := io.ReadAll(rr)
	if err != nil || !bytes.Equal(got, payload) {
		t.Fatalf("got=%q err=%v; want %q", got, err, payload)
	}
}

func TestStreamBufferIncrementalAndClose(t *testing.T) {
	pr, pw := io.Pipe()
	sb := NewStreamBuffer(context.Background(), pr, 0)

	go func() {
		_, _ = pw.Write([]byte("first-"))
		time.Sleep(15 * time.Millisecond)
		_, _ = pw.Write([]byte("second"))
		_ = pw.Close()
	}()

	buf := make([]byte, 12)
	n, err := sb.ReadAt(buf, 0)
	if err != nil || n != 12 || string(buf) != "first-second" {
		t.Fatalf("ReadAt got n=%d data=%q err=%v", n, buf[:n], err)
	}
	// Wait for pump to observe io.EOF before checking SeekEnd.
	if _, eofErr := sb.ReadAt(make([]byte, 1), 12); eofErr != io.EOF {
		t.Fatalf("expected io.EOF past end, got %v", eofErr)
	}
	end, _ := sb.Seek(0, io.SeekEnd)
	if end != 12 {
		t.Fatalf("SeekEnd after EOF = %d, want 12", end)
	}
	_ = sb.Close()

	// Closing must unblock waiting ReadAt callers.
	pr2, pw2 := io.Pipe()
	sb2 := NewStreamBuffer(context.Background(), pr2, 0)
	done := make(chan error, 1)
	go func() {
		_, rErr := sb2.ReadAt(make([]byte, 8), 0)
		done <- rErr
	}()
	time.Sleep(15 * time.Millisecond)
	_ = sb2.Close()
	_ = pw2.Close()
	select {
	case err := <-done:
		if err == nil {
			t.Fatal("expected error after Close")
		}
	case <-time.After(time.Second):
		t.Fatal("ReadAt hung after Close")
	}
}

func TestEngineQueueAndRepeat(t *testing.T) {
	eng := NewEngine(nil, nil, domain.LibrarySnapshot{Volume: 0.7})
	defer eng.Close()

	tracks := []domain.Track{
		{ID: "t1", Title: "One"},
		{ID: "t2", Title: "Two"},
		{ID: "t3", Title: "Three"},
	}
	eng.mu.Lock()
	eng.queue = tracks
	eng.index = 0
	eng.mu.Unlock()

	eng.EnqueueNext(domain.Track{ID: "t1b", Title: "One-B"})
	snap := eng.Snapshot()
	if len(snap.Queue) != 4 || snap.Queue[1].ID != "t1b" {
		t.Fatalf("unexpected queue after EnqueueNext: %+v", snap.Queue)
	}

	eng.EnqueueEnd(domain.Track{ID: "t4", Title: "Four"})
	if got := eng.Snapshot().Queue; len(got) != 5 || got[4].ID != "t4" {
		t.Fatalf("unexpected queue after EnqueueEnd: %+v", got)
	}

	eng.RemoveFromQueue(1)
	if got := eng.Snapshot().Queue; len(got) != 4 || got[1].ID != "t2" {
		t.Fatalf("unexpected queue after RemoveFromQueue: %+v", got)
	}

	// Repeat cycling: Off -> All -> One -> Off.
	if eng.Snapshot().Repeat != domain.RepeatOff {
		t.Fatalf("expected RepeatOff")
	}
	eng.CycleRepeat()
	if eng.Snapshot().Repeat != domain.RepeatAll {
		t.Fatalf("expected RepeatAll")
	}
	eng.CycleRepeat()
	if eng.Snapshot().Repeat != domain.RepeatOne {
		t.Fatalf("expected RepeatOne")
	}
	if idx, ok := eng.pickNextIndex(true); !ok || idx != 0 {
		t.Fatalf("RepeatOne should stay on index 0, got %d %v", idx, ok)
	}
	eng.CycleRepeat()
	if eng.Snapshot().Repeat != domain.RepeatOff {
		t.Fatalf("expected RepeatOff")
	}

	eng.ClearUpcoming()
	if len(eng.Snapshot().Queue) != 1 {
		t.Fatalf("expected 1 track after ClearUpcoming, got %d", len(eng.Snapshot().Queue))
	}
}

func TestEngineRestoresSavedQueueAndPosition(t *testing.T) {
	prefs := domain.LibrarySnapshot{
		Volume:             0.7,
		Shuffle:            true,
		Repeat:             domain.RepeatAll,
		QueueIndex:         1,
		PlaybackPositionMs: 45000,
		Queue: []domain.Track{
			{ID: "t1", Title: "One", DurationSec: 180},
			{ID: "t2", Title: "Two", DurationSec: 200},
			{ID: "t3", Title: "Three", DurationSec: 220},
		},
	}
	eng := NewEngine(nil, nil, prefs)
	defer eng.Close()

	var changes int
	var started []string
	var lastSnap Snapshot
	eng.SetCallbacks(func(snap Snapshot) {
		changes++
		lastSnap = snap
	}, func(track domain.Track) {
		started = append(started, track.ID)
	}, nil)

	snap := eng.Snapshot()
	if snap.Playing || snap.Buffering || snap.QueueLoading {
		t.Fatalf("restored queue should start paused and idle: %+v", snap)
	}
	if snap.Current == nil || snap.Current.ID != "t2" || snap.QueueIndex != 1 || len(snap.Queue) != 3 {
		t.Fatalf("unexpected restored queue: %+v", snap)
	}
	if snap.Position != 45*time.Second || snap.Duration != 200*time.Second {
		t.Fatalf("unexpected restored position/duration: pos=%v dur=%v", snap.Position, snap.Duration)
	}
	if lastSnap.Current == nil || lastSnap.Current.ID != "t2" || lastSnap.Position != 45*time.Second {
		t.Fatalf("initial callback snapshot lost restored state: %+v", lastSnap)
	}
	if !eng.restored || eng.upNextEnabled {
		t.Fatalf("expected restored pending state without network up-next fetch: restored=%v upNext=%v", eng.restored, eng.upNextEnabled)
	}

	eng.Seek(90 * time.Second)
	if snap := eng.Snapshot(); snap.Position != 90*time.Second {
		t.Fatalf("seek on restored queue did not update position: %v", snap.Position)
	}
	if len(started) != 0 || changes < 2 {
		t.Fatalf("seek should emit state without starting playback: started=%v changes=%d", started, changes)
	}

	eng.TogglePlayPause()
	snap = eng.Snapshot()
	if eng.restored {
		t.Fatal("toggle should consume restored paused state")
	}
	if snap.Position != 90*time.Second {
		t.Fatalf("playback did not retain resumed position: %v", snap.Position)
	}
	if len(started) != 1 || started[0] != "t2" {
		t.Fatalf("expected current track start event, got %v", started)
	}

	eng.Next()
	snap = eng.Snapshot()
	if snap.QueueIndex != 2 || snap.Current == nil || snap.Current.ID != "t3" {
		t.Fatalf("unexpected track after Next: %+v", snap)
	}
	if snap.Position != 0 {
		t.Fatalf("newly selected track should start at 0, got %v", snap.Position)
	}
}

func TestRangeReaderMultiChunkCDNReset(t *testing.T) {
	const total = 2600 * 1024 // >2.5 MB (~2.7 min at 128 kbps)
	const chunk = 512 * 1024
	payload := make([]byte, total)
	for i := range payload {
		payload[i] = byte((i*31 + 7) % 251)
	}

	var failedOnce atomic.Bool
	var usedCDN2 atomic.Bool
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		rng := r.Header.Get("Range")
		parts := strings.Split(strings.TrimPrefix(rng, "bytes="), "-")
		start, _ := strconv.ParseInt(parts[0], 10, 64)
		end, _ := strconv.ParseInt(parts[1], 10, 64)
		if end >= int64(len(payload)) {
			end = int64(len(payload)) - 1
		}
		switch r.URL.Path {
		case "/base/videoplayback":
			target := "/cdn1/videoplayback"
			if failedOnce.Load() {
				target = "/cdn2/videoplayback"
			}
			w.Header().Set("Location", target)
			w.WriteHeader(http.StatusFound)
		case "/cdn1/videoplayback":
			if start >= 2*chunk {
				failedOnce.Store(true)
				w.WriteHeader(http.StatusForbidden)
				return
			}
			w.Header().Set("Content-Range", fmt.Sprintf("bytes %d-%d/%d", start, end, len(payload)))
			w.WriteHeader(http.StatusPartialContent)
			_, _ = w.Write(payload[start : end+1])
		case "/cdn2/videoplayback":
			usedCDN2.Store(true)
			w.Header().Set("Content-Range", fmt.Sprintf("bytes %d-%d/%d", start, end, len(payload)))
			w.WriteHeader(http.StatusPartialContent)
			_, _ = w.Write(payload[start : end+1])
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer srv.Close()

	cl := int64(len(payload))
	stream := &extraction.ExtractedStream{
		AudioURL:            srv.URL + "/base/videoplayback",
		ContentLengthBytes:  &cl,
		RangeChunkSizeBytes: 1024 * 1024, // must be clamped to 512 KB
	}
	rr, err := newRangeReaderWithPolicy(context.Background(), srv.Client(), stream, func(string) bool { return true })
	if err != nil {
		t.Fatalf("newRangeReaderWithPolicy: %v", err)
	}
	defer rr.Close()

	if rr.chunkSize != 512*1024 {
		t.Fatalf("chunkSize = %d, want %d", rr.chunkSize, 512*1024)
	}

	got, err := io.ReadAll(rr)
	if err != nil {
		t.Fatalf("ReadAll failed: %v", err)
	}
	if !bytes.Equal(got, payload) {
		t.Fatalf("stream bytes mismatch: got %d bytes, want %d", len(got), len(payload))
	}
	if !failedOnce.Load() || !usedCDN2.Load() {
		t.Fatalf("expected CDN1 403 -> baseURL -> CDN2 reset (failedOnce=%v usedCDN2=%v)", failedOnce.Load(), usedCDN2.Load())
	}
	if rr.Err() != nil {
		t.Fatalf("expected nil Err after recovery, got %v", rr.Err())
	}
}

func TestRangeReaderRejects200OnLaterChunkAndCompletesShort206(t *testing.T) {
	const chunk = 128 * 1024
	const total = 2 * chunk
	payload := make([]byte, total)
	for i := range payload {
		payload[i] = byte(i % 253)
	}

	t.Run("rejects 200 on chunk 1", func(t *testing.T) {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			rng := r.Header.Get("Range")
			if strings.HasPrefix(rng, "bytes=0-") {
				w.Header().Set("Content-Range", fmt.Sprintf("bytes 0-%d/%d", chunk-1, total))
				w.WriteHeader(http.StatusPartialContent)
				_, _ = w.Write(payload[:chunk])
				return
			}
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write(payload)
		}))
		defer srv.Close()

		cl := int64(total)
		stream := &extraction.ExtractedStream{
			AudioURL:            srv.URL + "/videoplayback",
			ContentLengthBytes:  &cl,
			RangeChunkSizeBytes: chunk,
		}
		rr, err := newRangeReaderWithPolicy(context.Background(), srv.Client(), stream, func(string) bool { return true })
		if err != nil {
			t.Fatalf("newRangeReaderWithPolicy: %v", err)
		}
		defer rr.Close()

		buf := make([]byte, 64)
		_, err = rr.ReadAt(buf, chunk)
		var se *HTTPStatusError
		if !errors.As(err, &se) || se.StatusCode != http.StatusOK {
			t.Fatalf("ReadAt chunk 1 err = %v, want *HTTPStatusError{200}", err)
		}
		if !errors.As(rr.Err(), &se) || se.StatusCode != http.StatusOK {
			t.Fatalf("rr.Err() = %v, want *HTTPStatusError{200}", rr.Err())
		}
	})

	t.Run("completes short 206 read", func(t *testing.T) {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			rng := r.Header.Get("Range")
			parts := strings.Split(strings.TrimPrefix(rng, "bytes="), "-")
			start, _ := strconv.ParseInt(parts[0], 10, 64)
			end, _ := strconv.ParseInt(parts[1], 10, 64)
			if end >= total {
				end = total - 1
			}
			// Return only the first half when chunk 1 starts at its boundary.
			if start == chunk {
				half := start + chunk/2 - 1
				w.Header().Set("Content-Range", fmt.Sprintf("bytes %d-%d/%d", start, half, total))
				w.WriteHeader(http.StatusPartialContent)
				_, _ = w.Write(payload[start : half+1])
				return
			}
			w.Header().Set("Content-Range", fmt.Sprintf("bytes %d-%d/%d", start, end, total))
			w.WriteHeader(http.StatusPartialContent)
			_, _ = w.Write(payload[start : end+1])
		}))
		defer srv.Close()

		cl := int64(total)
		stream := &extraction.ExtractedStream{
			AudioURL:            srv.URL + "/videoplayback",
			ContentLengthBytes:  &cl,
			RangeChunkSizeBytes: chunk,
		}
		rr, err := newRangeReaderWithPolicy(context.Background(), srv.Client(), stream, func(string) bool { return true })
		if err != nil {
			t.Fatalf("newRangeReaderWithPolicy: %v", err)
		}
		defer rr.Close()

		got, err := io.ReadAll(rr)
		if err != nil {
			t.Fatalf("ReadAll failed on short 206: %v", err)
		}
		if !bytes.Equal(got, payload) {
			t.Fatalf("short 206 bytes mismatch: got %d, want %d", len(got), len(payload))
		}
	})
}

func TestStreamBufferSurfacesError(t *testing.T) {
	boom := errors.New("upstream attestation failed")
	pr, pw := io.Pipe()
	sb := NewStreamBuffer(context.Background(), pr, 1024)
	defer sb.Close()

	go func() {
		_, _ = pw.Write([]byte("abcd"))
		_ = pw.CloseWithError(boom)
	}()

	buf := make([]byte, 8)
	n, err := sb.ReadAt(buf, 0)
	if n != 4 || string(buf[:n]) != "abcd" || !errors.Is(err, boom) {
		t.Fatalf("ReadAt got n=%d data=%q err=%v; want n=4 abcd boom", n, buf[:n], err)
	}
	if !errors.Is(sb.Err(), boom) {
		t.Fatalf("sb.Err() = %v, want %v", sb.Err(), boom)
	}
}

func TestEngineAutoUpNextThresholdPaginationAndReseed(t *testing.T) {
	type fetchCall struct {
		seed       string
		playlistID string
		token      string
	}
	waitLen := func(eng *Engine, want int) []domain.Track {
		t.Helper()
		deadline := time.Now().Add(2 * time.Second)
		for time.Now().Before(deadline) {
			snap := eng.Snapshot()
			if len(snap.Queue) == want && !snap.QueueLoading {
				return snap.Queue
			}
			time.Sleep(5 * time.Millisecond)
		}
		snap := eng.Snapshot()
		t.Fatalf("timed out waiting for queue len=%d loading=false; got len=%d loading=%v", want, len(snap.Queue), snap.QueueLoading)
		return nil
	}

	var mu sync.Mutex
	var calls []fetchCall
	cont1 := &pages.PageContinuation{Token: "tok-1", VisitorData: "v1"}
	eng := NewEngine(nil, nil, domain.LibrarySnapshot{Volume: 0.7})
	defer eng.Close()

	eng.mu.Lock()
	eng.upNextCooldown = time.Millisecond
	eng.fetchUpNext = func(ctx context.Context, seedVideoID, playlistID string, cont *pages.PageContinuation) (upNextPage, error) {
		tok := ""
		if cont != nil {
			tok = cont.Token
		}
		mu.Lock()
		calls = append(calls, fetchCall{seed: seedVideoID, playlistID: playlistID, token: tok})
		callNum := len(calls)
		mu.Unlock()

		switch callNum {
		case 1:
			// Initial fetch from tail t5 returns duplicate t5 plus t6, t7, t8 and continuation tok-1.
			return upNextPage{
				PlaylistID: "RDAMVMt5",
				Tracks: []domain.Track{
					{ID: "t5", Title: "Dup 5"},
					{ID: "t6", Title: "Six"},
					{ID: "t7", Title: "Seven"},
					{ID: "t8", Title: "Eight"},
				},
				Continuation: cont1,
			}, nil
		case 2:
			// Paginated continuation returns t9, t10, t11, t12 and nil continuation (exhausted).
			return upNextPage{
				PlaylistID: "RDAMVMt5",
				Tracks: []domain.Track{
					{ID: "t9", Title: "Nine"},
					{ID: "t10", Title: "Ten"},
					{ID: "t11", Title: "Eleven"},
					{ID: "t12", Title: "Twelve"},
				},
				Continuation: nil,
			}, nil
		case 3:
			// Re-seed from t12 when continuation is exhausted.
			return upNextPage{
				PlaylistID: "RDAMVMt12",
				Tracks: []domain.Track{
					{ID: "t13", Title: "Thirteen"},
					{ID: "t14", Title: "Fourteen"},
				},
			}, nil
		default:
			return upNextPage{}, nil
		}
	}
	eng.mu.Unlock()

	// 5 tracks at index 0 -> remaining = 4 -> must NOT fetch yet.
	seed := []domain.Track{
		{ID: "t1", Title: "One"},
		{ID: "t2", Title: "Two"},
		{ID: "t3", Title: "Three"},
		{ID: "t4", Title: "Four"},
		{ID: "t5", Title: "Five"},
	}
	eng.PlayTracks(seed, 0, false)
	time.Sleep(30 * time.Millisecond)
	mu.Lock()
	gotCalls := len(calls)
	mu.Unlock()
	if gotCalls != 0 {
		t.Fatalf("expected 0 fetches with 4 remaining, got %d", gotCalls)
	}

	// Jump to index 1 -> remaining = 3 -> triggers fetch #1 (seed t5, no token).
	eng.JumpToQueueIndex(1)
	q := waitLen(eng, 8)
	if q[5].ID != "t6" || q[7].ID != "t8" {
		t.Fatalf("unexpected tracks after fetch #1: %+v", q[5:])
	}
	mu.Lock()
	if len(calls) != 1 || calls[0].seed != "t5" || calls[0].token != "" {
		t.Fatalf("unexpected fetch #1 call: %+v", calls)
	}
	mu.Unlock()

	// Jump to len-4 = index 4 -> remaining = 3 -> triggers fetch #2 using tok-1 & RDAMVMt5.
	eng.JumpToQueueIndex(4)
	q = waitLen(eng, 12)
	if q[8].ID != "t9" || q[11].ID != "t12" {
		t.Fatalf("unexpected tracks after fetch #2: %+v", q[8:])
	}
	mu.Lock()
	if len(calls) != 2 || calls[1].token != "tok-1" || calls[1].playlistID != "RDAMVMt5" {
		t.Fatalf("unexpected fetch #2 call: %+v", calls)
	}
	mu.Unlock()

	// Jump to len-4 = index 8 -> remaining = 3 -> continuation is nil, re-seeds from tail t12.
	eng.JumpToQueueIndex(8)
	q = waitLen(eng, 14)
	if q[12].ID != "t13" || q[13].ID != "t14" {
		t.Fatalf("unexpected tracks after fetch #3: %+v", q[12:])
	}
	mu.Lock()
	if len(calls) != 3 || calls[2].seed != "t12" || calls[2].token != "" {
		t.Fatalf("unexpected fetch #3 call: %+v", calls)
	}
	mu.Unlock()

	// RemoveFromQueue dropping remaining from 4 -> 3 triggers fetch.
	var removeTriggered atomic.Bool
	eng.mu.Lock()
	eng.fetchUpNext = func(ctx context.Context, seedVideoID, playlistID string, cont *pages.PageContinuation) (upNextPage, error) {
		removeTriggered.Store(true)
		return upNextPage{Tracks: []domain.Track{{ID: "r1", Title: "Removed Fill"}}}, nil
	}
	eng.queue = []domain.Track{
		{ID: "a1", Title: "A1"},
		{ID: "a2", Title: "A2"},
		{ID: "a3", Title: "A3"},
		{ID: "a4", Title: "A4"},
		{ID: "a5", Title: "A5"},
	}
	eng.index = 0
	eng.upNextEnabled = true
	eng.upNextCont = nil
	eng.upNextLastFail = time.Time{}
	eng.mu.Unlock()

	eng.RemoveFromQueue(4)
	_ = waitLen(eng, 5)
	if !removeTriggered.Load() {
		t.Fatal("expected RemoveFromQueue dropping remaining to 3 to trigger Up Next fetch")
	}

	// ClearUpcoming cancels in-flight fetch and disables auto-fill.
	started := make(chan struct{})
	release := make(chan struct{})
	eng.mu.Lock()
	eng.fetchUpNext = func(ctx context.Context, seedVideoID, playlistID string, cont *pages.PageContinuation) (upNextPage, error) {
		close(started)
		select {
		case <-ctx.Done():
			return upNextPage{}, ctx.Err()
		case <-release:
			return upNextPage{Tracks: []domain.Track{{ID: "stale", Title: "Stale"}}}, nil
		}
	}
	eng.upNextEnabled = true
	eng.upNextCont = nil
	eng.upNextLastFail = time.Time{}
	eng.mu.Unlock()

	eng.JumpToQueueIndex(1)
	<-started
	eng.ClearUpcoming()
	close(release)
	time.Sleep(25 * time.Millisecond)
	snap := eng.Snapshot()
	if len(snap.Queue) != 2 || snap.Queue[1].ID != "a2" || snap.QueueLoading {
		t.Fatalf("expected ClearUpcoming at index 1 to keep 2 tracks (a1, a2) and cancel fetch, got len=%d loading=%v queue=%+v", len(snap.Queue), snap.QueueLoading, snap.Queue)
	}

	// Replacing queue via PlayTracks while a fetch is in flight discards the stale result.
	staleStarted := make(chan struct{})
	staleRelease := make(chan struct{})
	var genCall atomic.Int32
	eng.mu.Lock()
	eng.fetchUpNext = func(ctx context.Context, seedVideoID, playlistID string, cont *pages.PageContinuation) (upNextPage, error) {
		if genCall.Add(1) == 1 {
			close(staleStarted)
			<-staleRelease
			return upNextPage{Tracks: []domain.Track{{ID: "bad-stale", Title: "Bad Stale"}}}, nil
		}
		return upNextPage{}, nil
	}
	eng.mu.Unlock()

	eng.PlayTrack(domain.Track{ID: "first", Title: "First"}, true)
	<-staleStarted
	eng.PlayTracks([]domain.Track{
		{ID: "n1", Title: "N1"},
		{ID: "n2", Title: "N2"},
		{ID: "n3", Title: "N3"},
		{ID: "n4", Title: "N4"},
		{ID: "n5", Title: "N5"},
	}, 0, false)
	close(staleRelease)
	time.Sleep(30 * time.Millisecond)
	snap = eng.Snapshot()
	if len(snap.Queue) != 5 || snap.Queue[0].ID != "n1" {
		t.Fatalf("expected stale fetch discarded after PlayTracks, got %+v", snap.Queue)
	}
}

func TestEngineUpNextSkippedWhenLoopActive(t *testing.T) {
	waitQueue := func(eng *Engine, want int) []domain.Track {
		t.Helper()
		deadline := time.Now().Add(2 * time.Second)
		for time.Now().Before(deadline) {
			snap := eng.Snapshot()
			if len(snap.Queue) == want && !snap.QueueLoading {
				return snap.Queue
			}
			time.Sleep(5 * time.Millisecond)
		}
		snap := eng.Snapshot()
		t.Fatalf("timed out waiting for queue len=%d loading=false; got len=%d loading=%v", want, len(snap.Queue), snap.QueueLoading)
		return nil
	}

	var calls atomic.Int32
	eng := NewEngine(nil, nil, domain.LibrarySnapshot{Volume: 0.7, Repeat: domain.RepeatAll})
	defer eng.Close()

	eng.mu.Lock()
	eng.upNextCooldown = time.Millisecond
	eng.fetchUpNext = func(ctx context.Context, seedVideoID, playlistID string, cont *pages.PageContinuation) (upNextPage, error) {
		calls.Add(1)
		return upNextPage{Tracks: []domain.Track{{ID: "u1", Title: "Up 1"}, {ID: "u2", Title: "Up 2"}}}, nil
	}
	eng.mu.Unlock()

	seed := []domain.Track{
		{ID: "t1", Title: "One"},
		{ID: "t2", Title: "Two"},
		{ID: "t3", Title: "Three"},
		{ID: "t4", Title: "Four"},
	}

	// RepeatAll skips Up Next across all triggers.
	eng.PlayTrack(seed[0], true)
	eng.PlayTracks(seed, 0, false)
	eng.JumpToQueueIndex(1)
	eng.RemoveFromQueue(3)
	time.Sleep(30 * time.Millisecond)
	if got := calls.Load(); got != 0 {
		t.Fatalf("expected 0 Up Next fetches under RepeatAll, got %d", got)
	}

	// RepeatOne skips Up Next across all triggers.
	eng.CycleRepeat()
	if eng.Snapshot().Repeat != domain.RepeatOne {
		t.Fatalf("expected RepeatOne, got %v", eng.Snapshot().Repeat)
	}
	eng.PlayTrack(seed[0], true)
	eng.PlayTracks(seed, 0, false)
	eng.JumpToQueueIndex(1)
	eng.RemoveFromQueue(3)
	time.Sleep(30 * time.Millisecond)
	if got := calls.Load(); got != 0 {
		t.Fatalf("expected 0 Up Next fetches under RepeatOne, got %d", got)
	}

	// Cycling from RepeatOne -> RepeatOff when remaining <= 3 resumes Up Next immediately.
	eng.CycleRepeat()
	if eng.Snapshot().Repeat != domain.RepeatOff {
		t.Fatalf("expected RepeatOff, got %v", eng.Snapshot().Repeat)
	}
	_ = waitQueue(eng, 5)
	if calls.Load() != 1 {
		t.Fatalf("expected 1 fetch after cycling back to RepeatOff, got %d", calls.Load())
	}

	// Cycling RepeatOff -> RepeatAll cancels an in-flight Up Next fetch cleanly.
	started := make(chan struct{})
	release := make(chan struct{})
	eng.mu.Lock()
	eng.fetchUpNext = func(ctx context.Context, seedVideoID, playlistID string, cont *pages.PageContinuation) (upNextPage, error) {
		close(started)
		select {
		case <-ctx.Done():
			return upNextPage{}, ctx.Err()
		case <-release:
			return upNextPage{Tracks: []domain.Track{{ID: "late", Title: "Late"}}}, nil
		}
	}
	eng.upNextEnabled = true
	eng.upNextCont = nil
	eng.upNextLastFail = time.Time{}
	eng.mu.Unlock()

	eng.PlayTrack(domain.Track{ID: "solo", Title: "Solo"}, true)
	<-started
	eng.CycleRepeat() // RepeatOff -> RepeatAll
	close(release)
	time.Sleep(30 * time.Millisecond)
	snap := eng.Snapshot()
	if snap.Repeat != domain.RepeatAll || snap.QueueLoading || len(snap.Queue) != 1 {
		t.Fatalf("expected cancelled Up Next on RepeatAll; repeat=%v loading=%v queue=%+v", snap.Repeat, snap.QueueLoading, snap.Queue)
	}
}

func TestEngineUpNextSkippedWhenShuffleActive(t *testing.T) {
	waitQueue := func(eng *Engine, want int) {
		t.Helper()
		deadline := time.Now().Add(2 * time.Second)
		for time.Now().Before(deadline) {
			snap := eng.Snapshot()
			if len(snap.Queue) == want && !snap.QueueLoading {
				return
			}
			time.Sleep(5 * time.Millisecond)
		}
		snap := eng.Snapshot()
		t.Fatalf("timed out waiting for queue len=%d loading=false; got len=%d loading=%v", want, len(snap.Queue), snap.QueueLoading)
	}

	var calls atomic.Int32
	eng := NewEngine(nil, nil, domain.LibrarySnapshot{Volume: 0.7, Shuffle: true})
	defer eng.Close()

	eng.mu.Lock()
	eng.upNextCooldown = time.Millisecond
	eng.fetchUpNext = func(ctx context.Context, seedVideoID, playlistID string, cont *pages.PageContinuation) (upNextPage, error) {
		calls.Add(1)
		return upNextPage{Tracks: []domain.Track{{ID: "u1", Title: "Up 1"}, {ID: "u2", Title: "Up 2"}}}, nil
	}
	eng.mu.Unlock()

	seed := []domain.Track{
		{ID: "t1", Title: "One"},
		{ID: "t2", Title: "Two"},
		{ID: "t3", Title: "Three"},
		{ID: "t4", Title: "Four"},
	}

	// Shuffle ON skips Up Next across all queue triggers.
	eng.PlayTrack(seed[0], true)
	eng.PlayTracks(seed, 0, true)
	eng.JumpToQueueIndex(1)
	eng.RemoveFromQueue(3)
	time.Sleep(30 * time.Millisecond)
	if got := calls.Load(); got != 0 {
		t.Fatalf("expected 0 Up Next fetches under Shuffle, got %d", got)
	}

	// Toggling Shuffle OFF when remaining <= threshold resumes Up Next immediately.
	eng.ToggleShuffle()
	if eng.Snapshot().Shuffle {
		t.Fatal("expected Shuffle OFF after toggle")
	}
	waitQueue(eng, 5)
	if calls.Load() != 1 {
		t.Fatalf("expected 1 fetch after toggling Shuffle OFF, got %d", calls.Load())
	}

	// Toggling Shuffle ON while an Up Next fetch is in flight cancels and discards it cleanly.
	started := make(chan struct{})
	release := make(chan struct{})
	eng.mu.Lock()
	eng.fetchUpNext = func(ctx context.Context, seedVideoID, playlistID string, cont *pages.PageContinuation) (upNextPage, error) {
		close(started)
		select {
		case <-ctx.Done():
			return upNextPage{}, ctx.Err()
		case <-release:
			return upNextPage{Tracks: []domain.Track{{ID: "late", Title: "Late"}}}, nil
		}
	}
	eng.upNextEnabled = true
	eng.upNextCont = nil
	eng.upNextLastFail = time.Time{}
	eng.mu.Unlock()

	eng.PlayTrack(domain.Track{ID: "solo", Title: "Solo"}, true)
	<-started
	eng.ToggleShuffle()
	close(release)
	time.Sleep(30 * time.Millisecond)
	snap := eng.Snapshot()
	if !snap.Shuffle || snap.QueueLoading || len(snap.Queue) != 1 {
		t.Fatalf("expected cancelled Up Next on Shuffle ON; shuffle=%v loading=%v queue=%+v", snap.Shuffle, snap.QueueLoading, snap.Queue)
	}
}

func TestEngineMoveUpcomingAndShuffleOrder(t *testing.T) {
	trackIDs := func(tracks []domain.Track) []string {
		out := make([]string, len(tracks))
		for i, tr := range tracks {
			out[i] = tr.ID
		}
		return out
	}

	eng := NewEngine(nil, nil, domain.LibrarySnapshot{Volume: 0.7})
	defer eng.Close()

	orig := []domain.Track{
		{ID: "t1", Title: "One"},
		{ID: "t2", Title: "Two"},
		{ID: "t3", Title: "Three"},
		{ID: "t4", Title: "Four"},
		{ID: "t5", Title: "Five"},
	}
	eng.PlayTracks(orig, 0, false)
	origSnap := eng.Snapshot()
	if len(origSnap.QueueUIDs) != 5 {
		t.Fatalf("QueueUIDs len = %d, want 5", len(origSnap.QueueUIDs))
	}

	// Out-of-bounds and no-op moves must leave queue and UIDs unchanged.
	var changes int
	eng.SetCallbacks(func(Snapshot) { changes++ }, nil, nil)
	changes = 0
	eng.MoveUpcoming([]int{-1, 99}, 0)
	eng.MoveUpcoming([]int{1}, 1)
	eng.MoveUpcoming([]int{1}, 2)
	if changes != 0 || !slices.Equal(trackIDs(eng.Snapshot().Queue), []string{"t1", "t2", "t3", "t4", "t5"}) {
		t.Fatalf("no-op MoveUpcoming mutated queue: changes=%d queue=%v", changes, trackIDs(eng.Snapshot().Queue))
	}

	// Reordering while Shuffle OFF updates unshuffled baseline: move t4 (upcoming idx 2) before t2 (idx 0).
	uid4 := origSnap.QueueUIDs[3]
	eng.MoveUpcoming([]int{2}, 0)
	afterMove := eng.Snapshot()
	wantBase := []string{"t1", "t4", "t2", "t3", "t5"}
	if !slices.Equal(trackIDs(afterMove.Queue), wantBase) {
		t.Fatalf("queue after MoveUpcoming = %v, want %v", trackIDs(afterMove.Queue), wantBase)
	}
	if afterMove.QueueUIDs[1] != uid4 {
		t.Fatalf("QueueUIDs did not follow moved track: got %d want %d", afterMove.QueueUIDs[1], uid4)
	}

	// Toggle Shuffle ON, reorder upcoming while shuffled, advance once, then Toggle Shuffle OFF.
	// Already-played prefix must stay intact while remaining unplayed tracks restore to wantBase order.
	eng.ToggleShuffle()
	shufSnap := eng.Snapshot()
	if !shufSnap.Shuffle || slices.Equal(trackIDs(shufSnap.Queue[1:]), wantBase[1:]) {
		t.Fatalf("expected shuffled upcoming order different from %v, got %v", wantBase[1:], trackIDs(shufSnap.Queue[1:]))
	}
	movedInShufID := shufSnap.Queue[3].ID
	eng.MoveUpcoming([]int{2}, 0)
	if got := eng.Snapshot().Queue[1].ID; got != movedInShufID {
		t.Fatalf("expected moved track %s at upcoming index 0 while shuffled, got %s", movedInShufID, got)
	}
	eng.Next()
	playedPrefix := trackIDs(eng.Snapshot().Queue[:2])
	playedSet := map[string]bool{playedPrefix[0]: true, playedPrefix[1]: true}

	eng.ToggleShuffle()
	restored := eng.Snapshot()
	if restored.Shuffle || restored.QueueIndex != 1 {
		t.Fatalf("expected Shuffle OFF at index 1, got shuffle=%v idx=%d", restored.Shuffle, restored.QueueIndex)
	}
	if !slices.Equal(trackIDs(restored.Queue[:2]), playedPrefix) {
		t.Fatalf("played prefix changed after unshuffle: got %v want %v", trackIDs(restored.Queue[:2]), playedPrefix)
	}
	var wantRem []string
	for _, id := range wantBase {
		if !playedSet[id] {
			wantRem = append(wantRem, id)
		}
	}
	if !slices.Equal(trackIDs(restored.Queue[2:]), wantRem) {
		t.Fatalf("unshuffled remaining = %v, want %v (baseline %v)", trackIDs(restored.Queue[2:]), wantRem, wantBase)
	}
}

func TestEngineShufflePreservesUnplayedTracksAndOrder(t *testing.T) {
	trackIDs := func(tracks []domain.Track) []string {
		out := make([]string, len(tracks))
		for i, tr := range tracks {
			out[i] = tr.ID
		}
		return out
	}

	makeTracks := func(n int) []domain.Track {
		out := make([]domain.Track, n)
		for i := range out {
			out[i] = domain.Track{
				ID:    fmt.Sprintf("t%d", i+1),
				Title: fmt.Sprintf("Track %d", i+1),
			}
		}
		return out
	}

	eng := NewEngine(nil, nil, domain.LibrarySnapshot{Volume: 0.7})
	defer eng.Close()

	// 1. ToggleShuffle ON keeps index 0, visibly reorders Queue[1:], Next() steps sequentially visiting every track once, Prev() walks history.
	orig := makeTracks(7)
	eng.PlayTracks(orig, 0, false)
	eng.ToggleShuffle()
	snap := eng.Snapshot()
	if !snap.Shuffle || snap.QueueIndex != 0 || snap.Queue[0].ID != "t1" {
		t.Fatalf("unexpected state after ToggleShuffle ON: shuffle=%v idx=%d cur=%s", snap.Shuffle, snap.QueueIndex, snap.Queue[0].ID)
	}
	origRem := trackIDs(orig[1:])
	shufOrder := trackIDs(snap.Queue)
	shufRem := slices.Clone(shufOrder[1:])
	if slices.Equal(shufRem, origRem) {
		t.Fatalf("expected Queue[1:] visibly reordered when shuffling ON, got %v", shufRem)
	}
	sortedOrigRem := slices.Clone(origRem)
	sortedShufRem := slices.Clone(shufRem)
	slices.Sort(sortedOrigRem)
	slices.Sort(sortedShufRem)
	if !slices.Equal(sortedOrigRem, sortedShufRem) {
		t.Fatalf("shuffled Queue[1:] lost/altered tracks: got %v want set %v", shufRem, origRem)
	}

	visited := []string{snap.Current.ID}
	for step := 1; step < len(orig); step++ {
		eng.Next()
		cur := eng.Snapshot()
		if cur.QueueIndex != step {
			t.Fatalf("step %d: QueueIndex = %d, want %d", step, cur.QueueIndex, step)
		}
		if cur.Current.ID != shufOrder[step] {
			t.Fatalf("step %d: current = %s, want %s", step, cur.Current.ID, shufOrder[step])
		}
		// Remaining tracks must match the exact remaining slice in displayed order.
		if !slices.Equal(trackIDs(cur.Queue[step+1:]), shufOrder[step+1:]) {
			t.Fatalf("step %d: remaining queue altered: got %v want %v", step, trackIDs(cur.Queue[step+1:]), shufOrder[step+1:])
		}
		visited = append(visited, cur.Current.ID)
	}
	if !slices.Equal(visited, shufOrder) {
		t.Fatalf("visited order %v != displayed shuffle order %v", visited, shufOrder)
	}
	// Prev walks back through exact shuffled history.
	for step := len(orig) - 2; step >= 0; step-- {
		eng.Prev()
		cur := eng.Snapshot()
		if cur.QueueIndex != step || cur.Current.ID != shufOrder[step] {
			t.Fatalf("Prev to %d: got idx=%d id=%s, want %s", step, cur.QueueIndex, cur.Current.ID, shufOrder[step])
		}
	}

	// 2. ToggleShuffle OFF mid-queue preserves Queue[:index+1] and restores Queue[index+1:] to original relative order.
	eng.PlayTracks(orig, 0, false)
	eng.ToggleShuffle()
	shufSnap := eng.Snapshot()
	eng.Next()
	eng.Next()
	mid := eng.Snapshot() // index 2
	playedPrefix := trackIDs(mid.Queue[:3])
	eng.ToggleShuffle()
	restored := eng.Snapshot()
	if restored.Shuffle || restored.QueueIndex != 2 {
		t.Fatalf("expected Shuffle=false idx=2, got shuffle=%v idx=%d", restored.Shuffle, restored.QueueIndex)
	}
	if !slices.Equal(trackIDs(restored.Queue[:3]), playedPrefix) {
		t.Fatalf("expected played prefix %v preserved, got %v", playedPrefix, trackIDs(restored.Queue[:3]))
	}
	var wantRem []string
	playedSet := map[string]bool{}
	for _, id := range playedPrefix {
		playedSet[id] = true
	}
	for _, tr := range orig {
		if !playedSet[tr.ID] {
			wantRem = append(wantRem, tr.ID)
		}
	}
	if !slices.Equal(trackIDs(restored.Queue[3:]), wantRem) {
		t.Fatalf("unshuffle remaining = %v, want %v (from shuffled %v)", trackIDs(restored.Queue[3:]), wantRem, trackIDs(shufSnap.Queue))
	}

	// 3. PlayTracks(..., shuffle=true) follows displayed Queue[1:] and unshuffles cleanly.
	eng.PlayTracks(orig, 0, true)
	ps := eng.Snapshot()
	psOrder := trackIDs(ps.Queue)
	eng.Next()
	if got := eng.Snapshot(); got.QueueIndex != 1 || got.Current.ID != psOrder[1] {
		t.Fatalf("PlayTracks(shuffle=true) Next got idx=%d id=%s, want 1 %s", got.QueueIndex, got.Current.ID, psOrder[1])
	}
	eng.ToggleShuffle()
	psRestored := eng.Snapshot()
	wantPSRem := make([]string, 0, len(orig)-2)
	for _, tr := range orig {
		if tr.ID != psOrder[0] && tr.ID != psOrder[1] {
			wantPSRem = append(wantPSRem, tr.ID)
		}
	}
	if !slices.Equal(trackIDs(psRestored.Queue[2:]), wantPSRem) {
		t.Fatalf("PlayTracks unshuffle remaining = %v, want %v", trackIDs(psRestored.Queue[2:]), wantPSRem)
	}

	// 4. RepeatAll + Shuffle wraps to index 0 with reshuffled queue avoiding immediate repeat of last song.
	eng.PlayTracks(orig, 0, true)
	eng.CycleRepeat() // RepeatAll
	eng.JumpToQueueIndex(len(orig) - 1)
	lastID := eng.Snapshot().Current.ID
	eng.Next()
	wrapped := eng.Snapshot()
	if wrapped.QueueIndex != 0 {
		t.Fatalf("RepeatAll wrap QueueIndex = %d, want 0", wrapped.QueueIndex)
	}
	if wrapped.Current.ID == lastID {
		t.Fatalf("RepeatAll + Shuffle repeated last track %s immediately on wrap", lastID)
	}

	// 5. EnqueueNext while shuffled plays immediately on Next(), and RemoveFromQueue keeps unshuffle intact.
	eng.CycleRepeat() // RepeatOne
	eng.CycleRepeat() // RepeatOff
	eng.PlayTracks(orig[:5], 0, true)
	enq := domain.Track{ID: "inserted", Title: "Inserted"}
	eng.EnqueueNext(enq)
	if got := eng.Snapshot().Queue[1].ID; got != "inserted" {
		t.Fatalf("expected EnqueueNext at index 1, got %s", got)
	}
	removedID := eng.Snapshot().Queue[2].ID
	eng.RemoveFromQueue(2)
	eng.Next()
	if got := eng.Snapshot(); got.QueueIndex != 1 || got.Current.ID != "inserted" {
		t.Fatalf("expected Next() to play EnqueueNext track, got idx=%d id=%s", got.QueueIndex, got.Current.ID)
	}
	eng.ToggleShuffle()
	afterUnshuf := eng.Snapshot()
	firstID := afterUnshuf.Queue[0].ID
	var wantAfter []string
	for _, tr := range orig[:5] {
		if tr.ID != firstID && tr.ID != removedID {
			wantAfter = append(wantAfter, tr.ID)
		}
	}
	if !slices.Equal(trackIDs(afterUnshuf.Queue[2:]), wantAfter) {
		t.Fatalf("after EnqueueNext+RemoveFromQueue unshuffle remaining = %v, want %v", trackIDs(afterUnshuf.Queue[2:]), wantAfter)
	}
}

func TestEngineShufflePersistenceAndPlayFromUpcoming(t *testing.T) {
	trackIDs := func(tracks []domain.Track) []string {
		out := make([]string, len(tracks))
		for i, tr := range tracks {
			out[i] = tr.ID
		}
		return out
	}

	orig := make([]domain.Track, 8)
	for i := range orig {
		orig[i] = domain.Track{
			ID:    fmt.Sprintf("p%d", i+1),
			Title: fmt.Sprintf("Persist Track %d", i+1),
		}
	}

	// 1. Restarting NewEngine from a saved shuffled LibrarySnapshot + UnshuffledOrder
	// restores the exact initial queue order when Shuffle is toggled OFF (preserving Queue[:index+1]).
	eng1 := NewEngine(nil, nil, domain.LibrarySnapshot{Volume: 0.7})
	eng1.PlayTracks(orig, 0, false)
	eng1.ToggleShuffle()
	eng1.Next()
	savedSnap := eng1.Snapshot()
	eng1.Close()

	if !savedSnap.Shuffle || len(savedSnap.UnshuffledOrder) != len(orig) {
		t.Fatalf("expected saved shuffled UnshuffledOrder len=%d, got shuffle=%v order=%v", len(orig), savedSnap.Shuffle, savedSnap.UnshuffledOrder)
	}
	playedPrefix := trackIDs(savedSnap.Queue[:savedSnap.QueueIndex+1])
	playedSet := map[string]bool{}
	for _, id := range playedPrefix {
		playedSet[id] = true
	}

	eng2 := NewEngine(nil, nil, domain.LibrarySnapshot{
		Volume:          0.7,
		Shuffle:         savedSnap.Shuffle,
		Queue:           savedSnap.Queue,
		QueueIndex:      savedSnap.QueueIndex,
		UnshuffledOrder: savedSnap.UnshuffledOrder,
	})
	defer eng2.Close()

	eng2.ToggleShuffle()
	restored := eng2.Snapshot()
	if restored.Shuffle {
		t.Fatal("expected Shuffle OFF after toggle on restored engine")
	}
	if restored.UnshuffledOrder != nil {
		t.Fatalf("expected nil UnshuffledOrder when Shuffle OFF, got %v", restored.UnshuffledOrder)
	}
	if !slices.Equal(trackIDs(restored.Queue[:restored.QueueIndex+1]), playedPrefix) {
		t.Fatalf("played prefix changed after restart unshuffle: got %v want %v", trackIDs(restored.Queue[:restored.QueueIndex+1]), playedPrefix)
	}
	var wantRem []string
	for _, tr := range orig {
		if !playedSet[tr.ID] {
			wantRem = append(wantRem, tr.ID)
		}
	}
	if !slices.Equal(trackIDs(restored.Queue[restored.QueueIndex+1:]), wantRem) {
		t.Fatalf("restored unshuffled remaining = %v, want %v", trackIDs(restored.Queue[restored.QueueIndex+1:]), wantRem)
	}

	// 2. Invalid/missing UnshuffledOrder falls back safely without dropping tracks.
	for _, badOrder := range [][]int{nil, {0, 1}, {0, 0, 1, 2, 3, 4, 5, 6}, {-1, 0, 1, 2, 3, 4, 5, 6}} {
		engBad := NewEngine(nil, nil, domain.LibrarySnapshot{
			Volume:          0.7,
			Shuffle:         true,
			Queue:           savedSnap.Queue,
			QueueIndex:      savedSnap.QueueIndex,
			UnshuffledOrder: badOrder,
		})
		engBad.ToggleShuffle()
		got := trackIDs(engBad.Snapshot().Queue)
		engBad.Close()
		if !slices.Equal(got, trackIDs(savedSnap.Queue)) {
			t.Fatalf("bad UnshuffledOrder %v altered queue: got %v want %v", badOrder, got, trackIDs(savedSnap.Queue))
		}
	}

	// 3. PlayFromUpcoming while Shuffle ON moves the clicked song to index+1 so skipped songs remain unplayed.
	eng3 := NewEngine(nil, nil, domain.LibrarySnapshot{Volume: 0.7})
	defer eng3.Close()
	eng3.PlayTracks(orig, 0, false)
	eng3.ToggleShuffle()
	shuf := eng3.Snapshot()
	clickedIdx := 5
	clickedID := shuf.Queue[clickedIdx].ID
	skippedIDs := trackIDs(shuf.Queue[1:clickedIdx])
	eng3.PlayFromUpcoming(clickedIdx)

	afterClick := eng3.Snapshot()
	if afterClick.QueueIndex != 1 || afterClick.Current.ID != clickedID {
		t.Fatalf("PlayFromUpcoming(%d) under Shuffle got idx=%d id=%s, want idx=1 id=%s", clickedIdx, afterClick.QueueIndex, afterClick.Current.ID, clickedID)
	}
	upcomingSet := map[string]bool{}
	for _, tr := range afterClick.Queue[2:] {
		upcomingSet[tr.ID] = true
	}
	for _, id := range skippedIDs {
		if !upcomingSet[id] {
			t.Fatalf("skipped unplayed track %s missing from upcoming queue %v", id, trackIDs(afterClick.Queue[2:]))
		}
	}
	// Prev() returns to the actual previously played song (index 0).
	eng3.Prev()
	if got := eng3.Snapshot(); got.QueueIndex != 0 || got.Current.ID != shuf.Queue[0].ID {
		t.Fatalf("Prev after PlayFromUpcoming got idx=%d id=%s, want 0 %s", got.QueueIndex, got.Current.ID, shuf.Queue[0].ID)
	}
	// Advance to clicked track again, then disable Shuffle: all remaining unplayed songs restore in initial order.
	eng3.Next()
	eng3.ToggleShuffle()
	afterUnshuf := eng3.Snapshot()
	var wantAfter []string
	for _, tr := range orig {
		if tr.ID != shuf.Queue[0].ID && tr.ID != clickedID {
			wantAfter = append(wantAfter, tr.ID)
		}
	}
	if !slices.Equal(trackIDs(afterUnshuf.Queue[2:]), wantAfter) {
		t.Fatalf("unshuffled remaining after PlayFromUpcoming = %v, want %v", trackIDs(afterUnshuf.Queue[2:]), wantAfter)
	}

	// 4. PlayFromUpcoming while Shuffle OFF jumps directly to idx like JumpToQueueIndex.
	eng3.PlayTracks(orig, 0, false)
	eng3.PlayFromUpcoming(4)
	if got := eng3.Snapshot(); got.QueueIndex != 4 || got.Current.ID != orig[4].ID {
		t.Fatalf("PlayFromUpcoming(4) with Shuffle OFF got idx=%d id=%s, want 4 %s", got.QueueIndex, got.Current.ID, orig[4].ID)
	}

	// 5. PlayTracks with 3 tracks and shuffle=true visibly reorders upcoming tracks.
	eng3.PlayTracks(orig[:3], 0, true)
	three := trackIDs(eng3.Snapshot().Queue[1:])
	if slices.Equal(three, []string{"p2", "p3"}) {
		t.Fatalf("expected PlayTracks(3, shuffle=true) to visibly reorder upcoming tracks, got %v", three)
	}
}

type fakeHistoryReporter struct {
	mu        sync.Mutex
	authed    bool
	resolved  int
	events    []string
	starts    []float64
	watchtime []struct {
		start float64
		end   float64
		cur   float64
		rt    float64
		final bool
		state string
	}
	resolveTracking *extraction.PlaybackTrackingData
}

func (f *fakeHistoryReporter) IsAuthenticated() bool { return f.authed }

func (f *fakeHistoryReporter) ResolvePlaybackTracking(_ context.Context, _ string, _ string, _ *extraction.ExtractedStream) (*extraction.PlaybackTrackingData, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.resolved++
	f.events = append(f.events, "resolve")
	return f.resolveTracking, nil
}

func (f *fakeHistoryReporter) ReportPlaybackStart(_ context.Context, _ *extraction.PlaybackTrackingData, _ string, _ int, posSec float64) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.events = append(f.events, "start")
	f.starts = append(f.starts, posSec)
	return nil
}

func (f *fakeHistoryReporter) ReportWatchtime(_ context.Context, _ *extraction.PlaybackTrackingData, startSec, endSec, currentSec, rtSec float64, _ int, final bool) error {
	return f.ReportWatchtimeWithState(context.Background(), nil, startSec, endSec, currentSec, rtSec, 0, final, "")
}

func (f *fakeHistoryReporter) ReportWatchtimeWithState(_ context.Context, _ *extraction.PlaybackTrackingData, startSec, endSec, currentSec, rtSec float64, _ int, final bool, state string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.events = append(f.events, "watchtime")
	f.watchtime = append(f.watchtime, struct {
		start float64
		end   float64
		cur   float64
		rt    float64
		final bool
		state string
	}{startSec, endSec, currentSec, rtSec, final, state})
	return nil
}

func TestPlaybackSessionHistoryPushLifecycle(t *testing.T) {
	nowTime := time.Unix(1_700_000_000, 0)
	nowFn := func() time.Time { return nowTime }
	syncDispatch := func(fn func()) { fn() }
	tracking := &extraction.PlaybackTrackingData{
		ClientPlaybackNonce:           "cpn-test",
		PlaybackURL:                   "https://s.youtube.com/api/stats/playback",
		WatchtimeURL:                  "https://s.youtube.com/api/stats/watchtime",
		ScheduledFlushWalltimeSeconds: []int{10, 20},
	}

	// Signed out: zero pings sent.
	repOut := &fakeHistoryReporter{authed: false}
	sOut := newPlaybackSession(repOut, "vid1", nil, tracking, "PL1", 140, 0, nowFn, syncDispatch)
	sOut.run(sOut.startTask())
	nowTime = nowTime.Add(15 * time.Second)
	sOut.run(sOut.onTickTask(15))
	sOut.run(sOut.finalizeTask(20))
	if len(repOut.starts) != 0 || len(repOut.watchtime) != 0 {
		t.Fatalf("expected 0 reports when signed out, got starts=%d watchtime=%d", len(repOut.starts), len(repOut.watchtime))
	}

	// Signed in: start, periodic tick, pause/resume, seek, finalize with cumulative rt.
	rep := &fakeHistoryReporter{authed: true}
	sess := newPlaybackSession(rep, "vid1", nil, tracking, "PL1", 140, 0, nowFn, syncDispatch)
	sess.run(sess.startTask())
	if len(rep.starts) != 1 || rep.starts[0] != 0 {
		t.Fatalf("expected 1 start at 0, got %v", rep.starts)
	}

	// Periodic tick after 11s flushes [0, 11], cumulative rt=11.
	nowTime = nowTime.Add(11 * time.Second)
	sess.run(sess.onTickTask(11))
	if len(rep.watchtime) != 1 || rep.watchtime[0].start != 0 || rep.watchtime[0].end != 11 || rep.watchtime[0].rt != 11 || rep.watchtime[0].state != "playing" || rep.watchtime[0].final {
		t.Fatalf("unexpected periodic watchtime: %+v", rep.watchtime)
	}

	// Pause at 16s flushes [11, 16], cumulative rt=16, state=paused; resume at 16s.
	nowTime = nowTime.Add(5 * time.Second)
	sess.run(sess.onPauseTask(16))
	if len(rep.watchtime) != 2 || rep.watchtime[1].start != 11 || rep.watchtime[1].end != 16 || rep.watchtime[1].rt != 16 || rep.watchtime[1].state != "paused" {
		t.Fatalf("unexpected pause watchtime: %+v", rep.watchtime)
	}
	sess.onResume(16)

	// Seek from 22s to 45s flushes [16, 22], cumulative rt=22.
	nowTime = nowTime.Add(6 * time.Second)
	sess.run(sess.onSeekTask(22, 45))
	if len(rep.watchtime) != 3 || rep.watchtime[2].start != 16 || rep.watchtime[2].end != 22 || rep.watchtime[2].rt != 22 {
		t.Fatalf("unexpected seek watchtime: %+v", rep.watchtime)
	}

	// Finalize at 50s sends final=true for [45, 50], cumulative rt=27; second finalize is a no-op.
	nowTime = nowTime.Add(5 * time.Second)
	sess.run(sess.finalizeTask(50))
	sess.run(sess.finalizeTask(55))
	if len(rep.watchtime) != 4 || rep.watchtime[3].start != 45 || rep.watchtime[3].end != 50 || rep.watchtime[3].rt != 27 || !rep.watchtime[3].final || rep.watchtime[3].state != "paused" {
		t.Fatalf("unexpected final watchtime: %+v", rep.watchtime)
	}

	// Non-WEB_REMIX stream resolves tracking once and drains async tasks FIFO (resolve -> start -> watchtime).
	repAsync := &fakeHistoryReporter{authed: true, resolveTracking: tracking}
	visionStream := &extraction.ExtractedStream{VideoID: "vid1", ClientName: "VISIONOS"}
	sAsync := newPlaybackSession(repAsync, "vid1", visionStream, nil, "PL1", 140, 0, nowFn, nil)
	sAsync.run(sAsync.startTask())
	nowTime = nowTime.Add(6 * time.Second)
	sAsync.run(sAsync.onTickTask(6))
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		repAsync.mu.Lock()
		n := len(repAsync.events)
		repAsync.mu.Unlock()
		if n >= 3 {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	repAsync.mu.Lock()
	gotEvents := slices.Clone(repAsync.events)
	gotResolved := repAsync.resolved
	repAsync.mu.Unlock()
	if gotResolved != 1 || len(gotEvents) != 3 || gotEvents[0] != "resolve" || gotEvents[1] != "start" || gotEvents[2] != "watchtime" {
		t.Fatalf("expected FIFO [resolve start watchtime] with resolved=1, got resolved=%d events=%v", gotResolved, gotEvents)
	}
}

func TestEngineVolumeDebouncesPrefsAndFlushesOnClose(t *testing.T) {
	eng := NewEngine(nil, nil, domain.LibrarySnapshot{Volume: 0.5})
	var mu sync.Mutex
	var saved []float64
	eng.SetCallbacks(nil, nil, func(vol float64, _ bool, _ domain.RepeatMode) {
		mu.Lock()
		saved = append(saved, vol)
		mu.Unlock()
	})

	// Rapid drag updates apply immediately to Snapshot while coalescing persistence.
	for _, v := range []float64{0.2, 0.35, 0.6, 0.72} {
		eng.SetVolume(v)
		if got := eng.Snapshot().Volume; got != v {
			t.Fatalf("immediate Snapshot().Volume = %v, want %v", got, v)
		}
	}
	mu.Lock()
	earlyCalls := len(saved)
	mu.Unlock()
	if earlyCalls != 0 {
		t.Fatalf("expected debounced onPrefs before timer elapses, got %d calls", earlyCalls)
	}

	// Wait for debounce timer to fire once with final value 0.72.
	deadline := time.Now().Add(time.Second)
	for time.Now().Before(deadline) {
		mu.Lock()
		n := len(saved)
		mu.Unlock()
		if n >= 1 {
			break
		}
		time.Sleep(15 * time.Millisecond)
	}
	mu.Lock()
	if len(saved) != 1 || saved[0] != 0.72 {
		t.Fatalf("expected single coalesced save [0.72], got %v", saved)
	}
	mu.Unlock()

	// Closing immediately after a change must flush the final value synchronously.
	eng.SetVolume(0.41)
	eng.Close()
	mu.Lock()
	defer mu.Unlock()
	if len(saved) != 2 || saved[1] != 0.41 {
		t.Fatalf("expected flush on Close [0.72 0.41], got %v", saved)
	}
}

func cloneBoolMap(in map[string]bool) map[string]bool {
	out := make(map[string]bool, len(in))
	for k, v := range in {
		if v {
			out[k] = true
		}
	}
	return out
}

func waitForLoadError(t *testing.T, eng *Engine) Snapshot {
	t.Helper()
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		snap := eng.Snapshot()
		if !snap.Buffering && snap.Error != "" {
			return snap
		}
		time.Sleep(5 * time.Millisecond)
	}
	snap := eng.Snapshot()
	t.Fatalf("timed out waiting for load error; snapshot=%+v", snap)
	return Snapshot{}
}

func TestLoadResolveErrorClassification(t *testing.T) {
	unsupportedErr := &ytmusic.UnsupportedStreamError{
		ProfileID:  "WEB_REMIX_SABR__nopo",
		ClientName: "Web Remix SABR",
		Reason:     "codec mp4a.40.5",
	}
	profile, client := unsupportedStreamIdentity(unsupportedErr)
	if profile != "WEB_REMIX_SABR__nopo" || client != "Web Remix SABR" {
		t.Fatalf("unsupportedStreamIdentity = %q, %q", profile, client)
	}

	tests := []struct {
		name string
		err  error
		want bool
	}{
		{name: "nil", err: nil, want: false},
		{name: "canceled", err: context.Canceled, want: false},
		{name: "unsupported codec", err: unsupportedErr, want: true},
		{name: "unsupported wrapped", err: fmt.Errorf("wrap: %w", unsupportedErr), want: true},
		{name: "network", err: &extraction.StreamResolveError{Reason: extraction.ReasonNetwork, Message: "network"}, want: true},
		{name: "no playable stream", err: &extraction.StreamResolveError{Reason: extraction.ReasonNoPlayableStream}, want: true},
		{name: "generic", err: errors.New("boom"), want: true},
		{name: "age restricted", err: &extraction.StreamResolveError{Reason: extraction.ReasonAgeRestricted}, want: false},
		{name: "unavailable", err: &extraction.StreamResolveError{Reason: extraction.ReasonUnavailable}, want: false},
		{name: "no music video", err: &extraction.StreamResolveError{Reason: extraction.ReasonNoMusicVideo}, want: false},
		{name: "explicit unsupported", err: &extraction.StreamResolveError{Reason: extraction.ReasonExplicitUnsupported}, want: false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := loadResolveErrorRetryable(tt.err); got != tt.want {
				t.Fatalf("loadResolveErrorRetryable(%v) = %v, want %v", tt.err, got, tt.want)
			}
		})
	}
}

func TestEngineRetriesUnsupportedResolveAndExcludesProfiles(t *testing.T) {
	eng := NewEngine(nil, nil, domain.LibrarySnapshot{Volume: 0.7})
	defer eng.Close()
	eng.loadRetryDelay = 0

	var mu sync.Mutex
	var calls []map[string]bool
	eng.resolveStream = func(_ context.Context, videoID string, excluded map[string]bool) (*extraction.ExtractedStream, error) {
		if videoID != "vid12345678" {
			t.Errorf("unexpected video ID %q", videoID)
		}
		mu.Lock()
		calls = append(calls, cloneBoolMap(excluded))
		n := len(calls)
		mu.Unlock()
		return nil, &ytmusic.UnsupportedStreamError{
			ProfileID:  fmt.Sprintf("PROFILE_%d__nopo", n),
			ClientName: fmt.Sprintf("client-%d", n),
			Reason:     "codec mp4a.40.5",
		}
	}

	eng.PlayTrack(domain.Track{ID: "vid12345678", Title: "Track"}, false)
	snap := waitForLoadError(t, eng)
	if !strings.HasPrefix(snap.Error, "Could not resolve audio:") {
		t.Fatalf("unexpected error: %q", snap.Error)
	}

	mu.Lock()
	defer mu.Unlock()
	if len(calls) != 3 {
		t.Fatalf("resolve calls = %d, want 3 (initial + 2 retries)", len(calls))
	}
	if len(calls[0]) != 0 {
		t.Fatalf("initial exclusions = %v, want empty", calls[0])
	}
	if !calls[1]["PROFILE_1__nopo"] || len(calls[1]) != 1 {
		t.Fatalf("first retry exclusions = %v, want PROFILE_1__nopo", calls[1])
	}
	if !calls[2]["PROFILE_1__nopo"] || !calls[2]["PROFILE_2__nopo"] || !calls[2]["client-2"] {
		t.Fatalf("second retry exclusions = %v, want prior profile plus profile/client of failed attempt", calls[2])
	}
}

func TestEngineRetriesTransientResolveErrorAndStopsOnTerminal(t *testing.T) {
	eng := NewEngine(nil, nil, domain.LibrarySnapshot{Volume: 0.7})
	defer eng.Close()
	eng.loadRetryDelay = 0

	var mu sync.Mutex
	var calls []map[string]bool
	eng.resolveStream = func(_ context.Context, _ string, excluded map[string]bool) (*extraction.ExtractedStream, error) {
		mu.Lock()
		calls = append(calls, cloneBoolMap(excluded))
		n := len(calls)
		mu.Unlock()
		if n == 1 {
			return nil, errors.New("temporary network glitch")
		}
		return nil, &extraction.StreamResolveError{Reason: extraction.ReasonAgeRestricted, Message: "This track is age-restricted."}
	}

	eng.PlayTrack(domain.Track{ID: "vid12345678", Title: "Track"}, false)
	snap := waitForLoadError(t, eng)
	if !strings.Contains(snap.Error, "This track is age-restricted.") {
		t.Fatalf("unexpected error: %q", snap.Error)
	}
	mu.Lock()
	defer mu.Unlock()
	if len(calls) != 2 {
		t.Fatalf("resolve calls = %d, want 2 (initial + one transient retry)", len(calls))
	}
	if len(calls[0]) != 0 || len(calls[1]) != 0 {
		t.Fatalf("transient resolve retry should not add exclusions, got %v and %v", calls[0], calls[1])
	}
}

func TestEngineRetriesStreamStartFailureWithProfileExclusions(t *testing.T) {
	eng := NewEngine(nil, nil, domain.LibrarySnapshot{Volume: 0.7})
	defer eng.Close()
	eng.loadRetryDelay = 0

	var mu sync.Mutex
	var calls []map[string]bool
	eng.resolveStream = func(_ context.Context, _ string, excluded map[string]bool) (*extraction.ExtractedStream, error) {
		mu.Lock()
		calls = append(calls, cloneBoolMap(excluded))
		mu.Unlock()
		return &extraction.ExtractedStream{
			AudioURL:   "https://example.invalid/videoplayback",
			MimeType:   "audio/mp4",
			Codecs:     "mp4a.40.2",
			ProfileID:  "PROFILE_BAD__nopo",
			ClientName: "client-bad",
		}, nil
	}

	eng.PlayTrack(domain.Track{ID: "vid12345678", Title: "Track"}, false)
	snap := waitForLoadError(t, eng)
	if !strings.HasPrefix(snap.Error, "Could not start stream:") {
		t.Fatalf("unexpected error: %q", snap.Error)
	}
	mu.Lock()
	defer mu.Unlock()
	if len(calls) != 3 {
		t.Fatalf("resolve calls = %d, want 3 (initial + 2 retries)", len(calls))
	}
	if len(calls[0]) != 0 {
		t.Fatalf("initial exclusions = %v, want empty", calls[0])
	}
	if !calls[1]["PROFILE_BAD__nopo"] || len(calls[1]) != 1 {
		t.Fatalf("first retry exclusions = %v, want PROFILE_BAD__nopo", calls[1])
	}
	if !calls[2]["PROFILE_BAD__nopo"] || !calls[2]["client-bad"] {
		t.Fatalf("second retry exclusions = %v, want profile and client", calls[2])
	}
}

type fakeLosslessResolver struct {
	available bool
	calls     int
	stream    *extraction.ExtractedStream
	err       error
}

func (f *fakeLosslessResolver) Available() bool { return f.available }

func (f *fakeLosslessResolver) ResolveStream(_ context.Context, _ domain.Track) (*extraction.ExtractedStream, error) {
	f.calls++
	return f.stream, f.err
}

func (f *fakeLosslessResolver) InvalidateSession() {}

func TestEngineFallsBackFromLosslessToYouTube(t *testing.T) {
	eng := NewEngine(nil, nil, domain.LibrarySnapshot{Volume: 0.7})
	defer eng.Close()

	fake := &fakeLosslessResolver{available: true, err: errors.New("no lossless match")}
	eng.SetLossless(fake)

	var ytCalls int
	var ytExcluded map[string]bool
	eng.resolveStream = func(_ context.Context, videoID string, excluded map[string]bool) (*extraction.ExtractedStream, error) {
		ytCalls++
		ytExcluded = cloneBoolMap(excluded)
		return nil, errors.New("youtube failure")
	}

	excluded := map[string]bool{}
	_, err := eng.resolveAudio(context.Background(), domain.Track{ID: "yt-1", Title: "Song"}, excluded)
	if err == nil || err.Error() != "youtube failure" {
		t.Fatalf("resolveAudio error = %v, want youtube failure", err)
	}
	if fake.calls != 1 || ytCalls != 1 {
		t.Fatalf("calls lossless=%d youtube=%d, want 1 each", fake.calls, ytCalls)
	}
	if !excluded[lossless.ProfileID] || !ytExcluded[lossless.ProfileID] {
		t.Fatalf("lossless exclusion not retained: caller=%v youtube=%v", excluded, ytExcluded)
	}

	if _, err := eng.resolveAudio(context.Background(), domain.Track{ID: "yt-1", Title: "Song"}, excluded); err == nil {
		t.Fatal("expected youtube failure on retry")
	}
	if fake.calls != 1 {
		t.Fatalf("lossless calls after exclusion = %d, want 1", fake.calls)
	}
	if ytCalls != 2 {
		t.Fatalf("youtube calls = %d, want 2", ytCalls)
	}
}

func TestEngineUsesLosslessStreamWhenAvailable(t *testing.T) {
	eng := NewEngine(nil, nil, domain.LibrarySnapshot{Volume: 0.7})
	defer eng.Close()

	want := &extraction.ExtractedStream{
		AudioURL:   "https://apiv2.monochrome.st/default/track/x:1?s=abc",
		MimeType:   "audio/flac",
		Codecs:     "flac",
		ProfileID:  lossless.ProfileID,
		ClientName: lossless.ClientName,
	}
	fake := &fakeLosslessResolver{available: true, stream: want}
	eng.SetLossless(fake)
	eng.resolveStream = func(context.Context, string, map[string]bool) (*extraction.ExtractedStream, error) {
		t.Fatal("youtube resolver should not be called when lossless succeeds")
		return nil, nil
	}

	got, err := eng.resolveAudio(context.Background(), domain.Track{ID: "yt-1", Title: "Song"}, map[string]bool{})
	if err != nil {
		t.Fatalf("resolveAudio: %v", err)
	}
	if got != want || fake.calls != 1 {
		t.Fatalf("stream = %+v, calls = %d", got, fake.calls)
	}
}

type fakeLosslessAttemptResolver struct {
	available         bool
	invalidated       bool
	mu                sync.Mutex
	attempts          []int
	status            []string
	markedUnavailable []string
}

func (f *fakeLosslessAttemptResolver) Available() bool { return f.available }

func (f *fakeLosslessAttemptResolver) ResolveStream(ctx context.Context, track domain.Track) (*extraction.ExtractedStream, error) {
	return f.ResolveStreamAttempt(ctx, track, 0)
}

func (f *fakeLosslessAttemptResolver) ResolveStreamAttempt(_ context.Context, _ domain.Track, attempt int) (*extraction.ExtractedStream, error) {
	f.mu.Lock()
	f.attempts = append(f.attempts, attempt)
	f.mu.Unlock()
	return &extraction.ExtractedStream{
		AudioURL:   fmt.Sprintf("https://example.invalid/listen/x%%3A1?q=lossless&n=%d", attempt),
		ProfileID:  lossless.ProfileID,
		ClientName: lossless.ClientName,
	}, nil
}

func (f *fakeLosslessAttemptResolver) InvalidateSession() { f.invalidated = true }

func (f *fakeLosslessAttemptResolver) MarkUnavailable(trackID string) {
	f.mu.Lock()
	f.markedUnavailable = append(f.markedUnavailable, trackID)
	f.mu.Unlock()
}

func (f *fakeLosslessAttemptResolver) SetLastStatus(msg string) {
	f.mu.Lock()
	f.status = append(f.status, msg)
	f.mu.Unlock()
}

func TestEngineLosslessFailoverAndFallbackToYouTube(t *testing.T) {
	// Initial startup: 502 on attempt 0 -> retry Monochrome once with n=1 -> fallback to YouTube Music.
	eng := NewEngine(nil, nil, domain.LibrarySnapshot{Volume: 0.7})
	defer eng.Close()
	eng.loadRetryDelay = 0

	fake := &fakeLosslessAttemptResolver{available: true}
	eng.SetLossless(fake)

	var ytCalls atomic.Int32
	eng.resolveStream = func(_ context.Context, _ string, excluded map[string]bool) (*extraction.ExtractedStream, error) {
		ytCalls.Add(1)
		if !excluded[lossless.ProfileID] {
			t.Errorf("expected lossless excluded on YouTube fallback, got %v", excluded)
		}
		return nil, &extraction.StreamResolveError{Reason: extraction.ReasonUnavailable, Message: "yt stop"}
	}

	track := domain.Track{ID: "yt-f1", Title: "Song"}
	excluded := map[string]bool{}
	eng.mu.Lock()
	gen := eng.nextGenLocked()
	eng.mu.Unlock()

	if !eng.retryOrFallbackLosslessMode(gen, track, 0, excluded, 0, "", &HTTPStatusError{StatusCode: http.StatusBadGateway}, false, nil) {
		t.Fatal("expected failover reload scheduled on 502")
	}
	snap := waitForLoadError(t, eng)
	if !strings.Contains(snap.Error, "yt stop") {
		t.Fatalf("unexpected final error: %q", snap.Error)
	}
	fake.mu.Lock()
	gotAttempts := slices.Clone(fake.attempts)
	fake.mu.Unlock()
	if !slices.Equal(gotAttempts, []int{1}) {
		t.Fatalf("observed follow-up attempts = %v, want [1]", gotAttempts)
	}
	if ytCalls.Load() != 1 {
		t.Fatalf("ytCalls = %d, want 1", ytCalls.Load())
	}

	// Verify 401 invalidates session and skips Monochrome retries, falling straight to YouTube.
	fake401 := &fakeLosslessAttemptResolver{available: true}
	eng.SetLossless(fake401)
	eng.mu.Lock()
	gen = eng.nextGenLocked()
	eng.mu.Unlock()
	if !eng.retryOrFallbackLosslessMode(gen, track, 0, map[string]bool{}, 0, "", &HTTPStatusError{StatusCode: http.StatusUnauthorized}, false, nil) {
		t.Fatal("expected reload scheduled on 401")
	}
	waitForLoadError(t, eng)
	if !fake401.invalidated {
		t.Fatal("expected 401 to invalidate Monochrome session")
	}
	fake401.mu.Lock()
	n401 := len(fake401.attempts)
	fake401.mu.Unlock()
	if n401 != 0 {
		t.Fatalf("expected no Monochrome retry after 401, got attempts=%v", fake401.attempts)
	}

	// Verify 404 skips Monochrome retries, marks track unavailable, and does not invalidate session.
	fake404 := &fakeLosslessAttemptResolver{available: true}
	eng.SetLossless(fake404)
	eng.mu.Lock()
	gen = eng.nextGenLocked()
	eng.mu.Unlock()
	if !eng.retryOrFallbackLosslessMode(gen, track, 0, map[string]bool{}, 0, "", &HTTPStatusError{StatusCode: http.StatusNotFound}, false, nil) {
		t.Fatal("expected reload scheduled on 404")
	}
	waitForLoadError(t, eng)
	if fake404.invalidated {
		t.Fatal("404 must not invalidate Monochrome session")
	}
	fake404.mu.Lock()
	n404 := len(fake404.attempts)
	marked := slices.Clone(fake404.markedUnavailable)
	fake404.mu.Unlock()
	if n404 != 0 {
		t.Fatalf("expected no Monochrome retry after 404, got attempts=%v", fake404.attempts)
	}
	if !slices.Equal(marked, []string{"yt-f1"}) {
		t.Fatalf("markedUnavailable = %v, want [yt-f1]", marked)
	}
}

type fakeLosslessSourceResolver struct {
	available bool
	mu        sync.Mutex
	calls     []struct {
		attempt int
		failed  string
	}
	status []string
}

func (f *fakeLosslessSourceResolver) Available() bool { return f.available }

func (f *fakeLosslessSourceResolver) ResolveStream(ctx context.Context, track domain.Track) (*extraction.ExtractedStream, error) {
	return f.ResolveStreamWithFailed(ctx, track, 0, "")
}

func (f *fakeLosslessSourceResolver) ResolveStreamWithFailed(_ context.Context, _ domain.Track, attempt int, failed string) (*extraction.ExtractedStream, error) {
	f.mu.Lock()
	f.calls = append(f.calls, struct {
		attempt int
		failed  string
	}{attempt: attempt, failed: failed})
	f.mu.Unlock()
	return &extraction.ExtractedStream{
		AudioURL:   fmt.Sprintf("https://example.invalid/listen/x%%3A1?q=lossless&n=%d&failed=%s", attempt, failed),
		ProfileID:  lossless.ProfileID,
		ClientName: lossless.ClientName,
	}, nil
}

func (f *fakeLosslessSourceResolver) InvalidateSession() {}

func (f *fakeLosslessSourceResolver) SetLastStatus(msg string) {
	f.mu.Lock()
	f.status = append(f.status, msg)
	f.mu.Unlock()
}

func TestStreamBufferStallAndStrictTruncation(t *testing.T) {
	t.Run("stall watchdog unblocks ReadAt and closes source", func(t *testing.T) {
		pr, pw := io.Pipe()
		ctx, cancel := context.WithCancel(context.Background())
		sb := newStreamBuffer(ctx, cancel, pr, 1024, true, 60*time.Millisecond)
		defer sb.Close()

		if _, err := pw.Write([]byte("abcd")); err != nil {
			t.Fatalf("write prefix: %v", err)
		}
		buf := make([]byte, 16)
		done := make(chan struct {
			n   int
			err error
		}, 1)
		go func() {
			n, err := sb.ReadAt(buf, 0)
			done <- struct {
				n   int
				err error
			}{n: n, err: err}
		}()

		select {
		case res := <-done:
			if res.n != 4 || string(buf[:res.n]) != "abcd" || !errors.Is(res.err, ErrStreamStalled) {
				t.Fatalf("ReadAt got n=%d data=%q err=%v; want n=4 abcd ErrStreamStalled", res.n, buf[:res.n], res.err)
			}
		case <-time.After(time.Second):
			t.Fatal("ReadAt hung instead of firing stall watchdog")
		}
		if !errors.Is(sb.Err(), ErrStreamStalled) {
			t.Fatalf("sb.Err() = %v, want ErrStreamStalled", sb.Err())
		}
		// Writing after stall should fail because StreamBuffer closed src.
		if _, err := pw.Write([]byte("late")); err == nil {
			t.Fatal("expected pipe closed after stall timeout")
		}
	})

	t.Run("strict size reports unexpected EOF on premature close", func(t *testing.T) {
		pr, pw := io.Pipe()
		ctx, cancel := context.WithCancel(context.Background())
		sb := newStreamBuffer(ctx, cancel, pr, 100, true, time.Second)
		defer sb.Close()

		go func() {
			_, _ = pw.Write([]byte("short"))
			_ = pw.Close()
		}()

		buf := make([]byte, 16)
		n, err := sb.ReadAt(buf, 0)
		if n != 5 || string(buf[:n]) != "short" || !errors.Is(err, io.ErrUnexpectedEOF) {
			t.Fatalf("ReadAt got n=%d data=%q err=%v; want n=5 short ErrUnexpectedEOF", n, buf[:n], err)
		}
		if !errors.Is(sb.Err(), io.ErrUnexpectedEOF) {
			t.Fatalf("sb.Err() = %v, want ErrUnexpectedEOF", sb.Err())
		}
	})
}

func TestRangeReaderSlowProgressStallAndCDN401Recovery(t *testing.T) {
	t.Run("slow progressing chunk succeeds past readStallTimeout", func(t *testing.T) {
		payload := []byte("0123456789abcdefghij")
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Range", fmt.Sprintf("bytes 0-%d/%d", len(payload)-1, len(payload)))
			w.WriteHeader(http.StatusPartialContent)
			flusher, _ := w.(http.Flusher)
			for i := 0; i < len(payload); i += 4 {
				_, _ = w.Write(payload[i : i+4])
				if flusher != nil {
					flusher.Flush()
				}
				time.Sleep(25 * time.Millisecond)
			}
		}))
		defer srv.Close()

		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()
		rr := &RangeReader{
			ctx:              ctx,
			cancel:           cancel,
			noRedirHC:        srv.Client(),
			baseURL:          srv.URL + "/slow",
			chunkSize:        int64(len(payload)),
			totalSize:        int64(len(payload)),
			allowURL:         func(string) bool { return true },
			allowRedirect:    func(string) bool { return true },
			headerTimeout:    time.Second,
			readStallTimeout: 60 * time.Millisecond,
			retryBaseDelay:   5 * time.Millisecond,
		}
		got, err := rr.fetchRangeRemainder(0, 0, int64(len(payload)-1), nil)
		if err != nil {
			t.Fatalf("expected slow progressing chunk to succeed, got %v", err)
		}
		if !bytes.Equal(got, payload) {
			t.Fatalf("got %q, want %q", got, payload)
		}
	})

	t.Run("stalled chunk clears CDN and recovers via baseURL", func(t *testing.T) {
		payload := []byte("recovered-after-stall")
		var stallHits, okHits atomic.Int32
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			switch r.URL.Path {
			case "/cdn-stall":
				stallHits.Add(1)
				w.Header().Set("Content-Range", fmt.Sprintf("bytes 0-%d/%d", len(payload)-1, len(payload)))
				w.WriteHeader(http.StatusPartialContent)
				if flusher, ok := w.(http.Flusher); ok {
					flusher.Flush()
				}
				<-r.Context().Done()
			case "/base":
				http.Redirect(w, r, "/cdn-ok", http.StatusFound)
			case "/cdn-ok":
				okHits.Add(1)
				w.Header().Set("Content-Range", fmt.Sprintf("bytes 0-%d/%d", len(payload)-1, len(payload)))
				w.WriteHeader(http.StatusPartialContent)
				_, _ = w.Write(payload)
			default:
				w.WriteHeader(http.StatusNotFound)
			}
		}))
		defer srv.Close()

		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()
		rr := &RangeReader{
			ctx:              ctx,
			cancel:           cancel,
			noRedirHC:        srv.Client(),
			baseURL:          srv.URL + "/base",
			cdnURL:           srv.URL + "/cdn-stall",
			chunkSize:        int64(len(payload)),
			totalSize:        int64(len(payload)),
			allowURL:         func(string) bool { return true },
			allowRedirect:    func(string) bool { return true },
			headerTimeout:    time.Second,
			readStallTimeout: 60 * time.Millisecond,
			retryBaseDelay:   5 * time.Millisecond,
		}
		noRedir := *srv.Client()
		noRedir.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
		rr.noRedirHC = &noRedir

		got, err := rr.fetchRangeRemainder(0, 0, int64(len(payload)-1), nil)
		if err != nil {
			t.Fatalf("expected stall recovery to succeed, got %v", err)
		}
		if !bytes.Equal(got, payload) {
			t.Fatalf("got %q, want %q", got, payload)
		}
		if stallHits.Load() != 1 || okHits.Load() != 1 {
			t.Fatalf("stallHits=%d okHits=%d, want 1 each", stallHits.Load(), okHits.Load())
		}
	})

	t.Run("CDN 401 re-resolves via baseURL and preserves redirect X-Source", func(t *testing.T) {
		const chunk = 128 * 1024
		const total = 2 * chunk
		payload := make([]byte, total)
		for i := range payload {
			payload[i] = byte((i*17 + 3) % 251)
		}
		var cdn1Rejected atomic.Bool
		var cdn2Served atomic.Bool
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			rng := r.Header.Get("Range")
			parts := strings.Split(strings.TrimPrefix(rng, "bytes="), "-")
			start, _ := strconv.ParseInt(parts[0], 10, 64)
			end, _ := strconv.ParseInt(parts[1], 10, 64)
			if end >= total {
				end = total - 1
			}
			switch r.URL.Path {
			case "/base":
				w.Header().Set("X-Source", "src-a")
				target := "/cdn1"
				if cdn1Rejected.Load() {
					target = "/cdn2"
				}
				w.Header().Set("Location", target)
				w.WriteHeader(http.StatusFound)
			case "/cdn1":
				if start >= chunk {
					cdn1Rejected.Store(true)
					w.WriteHeader(http.StatusUnauthorized)
					return
				}
				w.Header().Set("Content-Range", fmt.Sprintf("bytes %d-%d/%d", start, end, total))
				w.WriteHeader(http.StatusPartialContent)
				_, _ = w.Write(payload[start : end+1])
			case "/cdn2":
				cdn2Served.Store(true)
				w.Header().Set("Content-Range", fmt.Sprintf("bytes %d-%d/%d", start, end, total))
				w.WriteHeader(http.StatusPartialContent)
				_, _ = w.Write(payload[start : end+1])
			default:
				w.WriteHeader(http.StatusNotFound)
			}
		}))
		defer srv.Close()

		cl := int64(total)
		stream := &extraction.ExtractedStream{
			AudioURL:            srv.URL + "/base",
			ContentLengthBytes:  &cl,
			RangeChunkSizeBytes: chunk,
		}
		rr, err := newRangeReaderWithPolicy(context.Background(), srv.Client(), stream, func(string) bool { return true })
		if err != nil {
			t.Fatalf("newRangeReaderWithPolicy: %v", err)
		}
		defer rr.Close()

		if got := rr.ResponseMeta().Source; got != "src-a" {
			t.Fatalf("ResponseMeta().Source = %q, want src-a (from 302 redirect)", got)
		}
		got, err := io.ReadAll(rr)
		if err != nil {
			t.Fatalf("ReadAll failed after CDN 401 recovery: %v", err)
		}
		if !bytes.Equal(got, payload) {
			t.Fatalf("stream bytes mismatch: got %d, want %d", len(got), len(payload))
		}
		if !cdn1Rejected.Load() || !cdn2Served.Load() {
			t.Fatalf("expected CDN1 401 -> base -> CDN2 (rejected=%v served=%v)", cdn1Rejected.Load(), cdn2Served.Load())
		}
		if rr.Err() != nil {
			t.Fatalf("expected nil Err after recovery, got %v", rr.Err())
		}
	})
}

func TestEngineLosslessMidStreamRecoveryPreservesPositionAndFailedSource(t *testing.T) {
	eng := NewEngine(nil, nil, domain.LibrarySnapshot{Volume: 0.7})
	defer eng.Close()
	eng.loadRetryDelay = 0

	fake := &fakeLosslessSourceResolver{available: true}
	eng.SetLossless(fake)

	var ytCalls atomic.Int32
	eng.resolveStream = func(_ context.Context, _ string, excluded map[string]bool) (*extraction.ExtractedStream, error) {
		ytCalls.Add(1)
		if !excluded[lossless.ProfileID] {
			t.Errorf("expected lossless excluded on YouTube fallback, got %v", excluded)
		}
		return nil, &extraction.StreamResolveError{Reason: extraction.ReasonUnavailable, Message: "yt stop"}
	}

	track := domain.Track{ID: "yt-mid", Title: "Mid Track", DurationSec: 180}
	eng.mu.Lock()
	gen := eng.nextGenLocked()
	eng.activeTrack = track
	eng.activeProfile = lossless.ProfileID
	eng.activeClient = lossless.ClientName
	eng.activeExcluded = map[string]bool{}
	eng.activeStreamErr = func() error { return ErrStreamStalled }
	eng.activeStreamMeta = func() streamResponseMeta { return streamResponseMeta{Source: "source-a"} }
	eng.losslessAttempt = 0
	eng.playbackStartedAt = time.Now()
	eng.mu.Unlock()

	eng.handleTrackEnded(gen)
	snap := waitForLoadError(t, eng)
	if !strings.Contains(snap.Error, "yt stop") {
		t.Fatalf("unexpected final error: %q", snap.Error)
	}

	fake.mu.Lock()
	got := slices.Clone(fake.calls)
	fake.mu.Unlock()
	if len(got) != 2 || got[0].attempt != 1 || got[0].failed != "source-a" || got[1].attempt != 2 || got[1].failed != "source-a" {
		t.Fatalf("ResolveStreamWithFailed calls = %+v, want [{1 source-a} {2 source-a}]", got)
	}
	if ytCalls.Load() != 1 {
		t.Fatalf("ytCalls = %d, want 1", ytCalls.Load())
	}

	// Verify reload preserves requested resume position in Snapshot while buffering.
	var seenPos time.Duration
	eng.SetCallbacks(func(s Snapshot) {
		if s.Buffering && s.Position > 0 && seenPos == 0 {
			seenPos = s.Position
		}
	}, nil, nil)
	eng.mu.Lock()
	gen = eng.nextGenLocked()
	eng.mu.Unlock()
	if !eng.retryOrFallbackLossless(gen, track, 42*time.Second, map[string]bool{}, 0, "source-a", ErrStreamStalled) {
		t.Fatal("expected mid-stream reload scheduled")
	}
	waitForLoadError(t, eng)
	if seenPos != 42*time.Second {
		t.Fatalf("expected resume position 42s preserved during buffering, got %v", seenPos)
	}
}

func TestRangeReaderBufferWholeAndSaveOnComplete(t *testing.T) {
	const chunk = 128 * 1024
	const total = 4 * chunk
	payload := make([]byte, total)
	for i := range payload {
		payload[i] = byte((i*29 + 11) % 251)
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		rng := r.Header.Get("Range")
		parts := strings.Split(strings.TrimPrefix(rng, "bytes="), "-")
		start, _ := strconv.ParseInt(parts[0], 10, 64)
		end, _ := strconv.ParseInt(parts[1], 10, 64)
		if end >= total {
			end = total - 1
		}
		w.Header().Set("Content-Range", fmt.Sprintf("bytes %d-%d/%d", start, end, total))
		w.WriteHeader(http.StatusPartialContent)
		_, _ = w.Write(payload[start : end+1])
	}))
	defer srv.Close()

	cl := int64(total)
	stream := &extraction.ExtractedStream{
		AudioURL:            srv.URL + "/audio",
		ContentLengthBytes:  &cl,
		RangeChunkSizeBytes: chunk,
	}
	rr, err := newRangeReaderWithOptions(context.Background(), srv.Client(), stream, rangeReaderOptions{
		allowURL:    func(string) bool { return true },
		bufferWhole: true,
	})
	if err != nil {
		t.Fatalf("newRangeReaderWithOptions: %v", err)
	}
	defer rr.Close()

	savedCh := make(chan []byte, 1)
	rr.EnableSaveOnComplete(func(r io.Reader, size int64) {
		data, rErr := io.ReadAll(r)
		if rErr != nil {
			t.Errorf("save reader error: %v", rErr)
			return
		}
		if size != total {
			t.Errorf("save size = %d, want %d", size, total)
		}
		savedCh <- data
	})

	// Jump to chunk 3 so chunks 1 and 2 must be backfilled by bufferWhole prefetchLoop.
	tail := make([]byte, 32)
	if _, err := rr.ReadAt(tail, 3*chunk); err != nil {
		t.Fatalf("ReadAt tail chunk: %v", err)
	}
	if !bytes.Equal(tail, payload[3*chunk:3*chunk+32]) {
		t.Fatal("tail chunk mismatch")
	}

	select {
	case saved := <-savedCh:
		if !bytes.Equal(saved, payload) {
			t.Fatalf("saved bytes mismatch: got %d, want %d", len(saved), len(payload))
		}
	case <-time.After(3 * time.Second):
		t.Fatal("timed out waiting for bufferWhole EnableSaveOnComplete callback")
	}
	if !rr.IsFullyBuffered() {
		t.Fatal("expected IsFullyBuffered() = true")
	}
}

func TestLosslessAudioCacheOpenPutPruneAndEngineReplay(t *testing.T) {
	dir := t.TempDir()
	lc := NewLosslessAudioCache(dir)
	if lc == nil {
		t.Fatal("NewLosslessAudioCache returned nil")
	}

	wav := makePCMWAV(48000, 2, 16, 4800) // 0.1s valid WAV
	if err := lc.PutFromReader("trk-1", bytes.NewReader(wav), int64(len(wav))); err != nil {
		t.Fatalf("PutFromReader: %v", err)
	}
	if !lc.Has("trk-1") {
		t.Fatal("expected Has(trk-1) = true")
	}
	f, ok := lc.Open("trk-1")
	if !ok {
		t.Fatal("expected Open(trk-1) = true")
	}
	got, err := io.ReadAll(f)
	_ = f.Close()
	if err != nil || !bytes.Equal(got, wav) {
		t.Fatalf("cached file mismatch: err=%v len=%d want=%d", err, len(got), len(wav))
	}

	// Verify Engine plays cached lossless track directly from disk with 0 network calls.
	eng := NewEngine(nil, nil, domain.LibrarySnapshot{Volume: 0.7})
	defer eng.Close()
	eng.SetLosslessCacheDir(dir)

	fake := &fakeLosslessResolver{available: true, err: errors.New("should not resolve")}
	eng.SetLossless(fake)
	var ytCalls atomic.Int32
	eng.resolveStream = func(context.Context, string, map[string]bool) (*extraction.ExtractedStream, error) {
		ytCalls.Add(1)
		return nil, errors.New("should not call youtube")
	}

	eng.PlayTrack(domain.Track{ID: "trk-1", Title: "Cached Song"}, false)
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		snap := eng.Snapshot()
		if !snap.Buffering && snap.Quality.Valid() {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	if fake.calls != 0 || ytCalls.Load() != 0 {
		t.Fatalf("expected 0 network resolves on cache hit, got lossless=%d yt=%d", fake.calls, ytCalls.Load())
	}
	if q := eng.Snapshot().Quality; q.Source != "Monochrome" || !q.Lossless {
		t.Fatalf("expected cached lossless quality, got %+v", q)
	}

	// Verify LRU pruning removes oldest files when total exceeds maxBytes.
	pruneDir := t.TempDir()
	pc := NewLosslessAudioCache(pruneDir)
	pc.maxBytes = 250
	for i, name := range []string{"old.audio", "mid.audio", "new.audio"} {
		p := filepath.Join(pruneDir, name)
		if err := os.WriteFile(p, make([]byte, 100), 0o644); err != nil {
			t.Fatalf("write %s: %v", name, err)
		}
		mt := time.Now().Add(time.Duration(i-3) * time.Hour)
		_ = os.Chtimes(p, mt, mt)
	}
	pc.Prune()
	if _, err := os.Stat(filepath.Join(pruneDir, "old.audio")); !os.IsNotExist(err) {
		t.Fatal("expected old.audio evicted by Prune")
	}
	if _, err := os.Stat(filepath.Join(pruneDir, "new.audio")); err != nil {
		t.Fatal("expected new.audio retained by Prune")
	}

	// ClearLosslessCache deletes stored files once the active player releases its Windows file handle.
	eng.mu.Lock()
	eng.stopActiveLocked()
	eng.mu.Unlock()
	eng.ClearLosslessCache()
	if lc.Has("trk-1") {
		t.Fatal("expected trk-1 removed after ClearLosslessCache")
	}
}

type slowLosslessResolver struct {
	available bool
	delay     time.Duration
	calls     atomic.Int32
}

func (s *slowLosslessResolver) Available() bool { return s.available }

func (s *slowLosslessResolver) ResolveStream(ctx context.Context, _ domain.Track) (*extraction.ExtractedStream, error) {
	s.calls.Add(1)
	select {
	case <-time.After(s.delay):
		return nil, lossless.ErrNoMatch
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}

func (s *slowLosslessResolver) InvalidateSession() {}

func TestEngineFastLosslessFallbackWithSpeculativeYouTube(t *testing.T) {
	eng := NewEngine(nil, nil, domain.LibrarySnapshot{Volume: 0.7})
	defer eng.Close()
	eng.loadRetryDelay = 0
	eng.losslessResolveTO = 120 * time.Millisecond
	eng.ytFallbackDelay = 20 * time.Millisecond

	slow := &slowLosslessResolver{available: true, delay: 2 * time.Second}
	eng.SetLossless(slow)

	ytStarted := make(chan struct{}, 1)
	eng.resolveStream = func(_ context.Context, _ string, excluded map[string]bool) (*extraction.ExtractedStream, error) {
		select {
		case ytStarted <- struct{}{}:
		default:
		}
		if !excluded[lossless.ProfileID] {
			t.Errorf("expected lossless excluded on speculative YouTube resolve")
		}
		time.Sleep(60 * time.Millisecond)
		return nil, &extraction.StreamResolveError{Reason: extraction.ReasonUnavailable, Message: "fast-yt-fallback"}
	}

	start := time.Now()
	eng.PlayTrack(domain.Track{ID: "yt-fast", Title: "Slow Monochrome"}, false)
	select {
	case <-ytStarted:
	case <-time.After(100 * time.Millisecond):
		t.Fatal("expected speculative YouTube resolve to start before Monochrome timeout")
	}
	snap := waitForLoadError(t, eng)
	elapsed := time.Since(start)
	if !strings.Contains(snap.Error, "fast-yt-fallback") {
		t.Fatalf("unexpected error: %q", snap.Error)
	}
	if elapsed >= 500*time.Millisecond {
		t.Fatalf("fallback took too long: %v (expected < 500ms with 120ms Monochrome timeout and parallel YT)", elapsed)
	}
}

type trackingReadSeekCloser struct {
	*bytes.Reader
	closed atomic.Bool
}

func (t *trackingReadSeekCloser) Close() error {
	t.closed.Store(true)
	return nil
}

func TestEnginePreloadsNextQueueTrackAndCancelsOnReorder(t *testing.T) {
	dir := t.TempDir()
	eng := NewEngine(nil, nil, domain.LibrarySnapshot{Volume: 0.7})
	defer eng.Close()
	eng.SetLosslessCacheDir(dir)
	eng.SetLossless(&fakeLosslessResolver{available: true, err: lossless.ErrNoMatch})
	eng.preloadDelay = 20 * time.Millisecond

	// Seed track 1 in lossless cache so PlayTracks starts playback cleanly and schedules preload for t2.
	wav := makePCMWAV(48000, 2, 16, 4800)
	if err := eng.losslessCache.PutFromReader("p1", bytes.NewReader(wav), int64(len(wav))); err != nil {
		t.Fatalf("PutFromReader p1: %v", err)
	}

	preloadedTrack2 := make(chan struct{}, 1)
	eng.resolveStream = func(_ context.Context, videoID string, _ map[string]bool) (*extraction.ExtractedStream, error) {
		if videoID == "p2" {
			select {
			case preloadedTrack2 <- struct{}{}:
			default:
			}
		}
		return nil, &extraction.StreamResolveError{Reason: extraction.ReasonUnavailable, Message: "preload-probe"}
	}

	t1 := domain.Track{ID: "p1", Title: "First"}
	t2 := domain.Track{ID: "p2", Title: "Second"}
	t3 := domain.Track{ID: "p3", Title: "Third"}
	eng.PlayTracks([]domain.Track{t1, t2, t3}, 0, false)

	select {
	case <-preloadedTrack2:
	case <-time.After(2 * time.Second):
		t.Fatal("expected Engine to start preloading next track p2 after p1 started")
	}

	// Reordering upcoming tracks discards stale preload for p2 and closes its reader.
	staleReader := &trackingReadSeekCloser{Reader: bytes.NewReader(wav)}
	staleCtx, staleCancel := context.WithCancel(context.Background())
	staleDone := make(chan struct{})
	close(staleDone)
	eng.mu.Lock()
	eng.preload = &preloadedTrack{
		trackID:   "p2",
		cancel:    staleCancel,
		done:      staleDone,
		reader:    staleReader,
		closer:    staleReader,
		createdAt: time.Now(),
	}
	eng.mu.Unlock()
	_ = staleCtx

	eng.MoveUpcoming([]int{1}, 0) // moves p3 before p2
	if !staleReader.closed.Load() {
		t.Fatal("expected MoveUpcoming to discard and close stale preload for p2")
	}

	// Seed a ready preload for p3 and verify Next() reuses it with 0 extra resolve calls.
	var resolveCalls atomic.Int32
	eng.resolveStream = func(_ context.Context, _ string, _ map[string]bool) (*extraction.ExtractedStream, error) {
		resolveCalls.Add(1)
		return nil, &extraction.StreamResolveError{Reason: extraction.ReasonUnavailable, Message: "unexpected-resolve"}
	}
	goodReader := &trackingReadSeekCloser{Reader: bytes.NewReader(wav)}
	goodDone := make(chan struct{})
	close(goodDone)
	_, goodCancel := context.WithCancel(context.Background())
	eng.mu.Lock()
	if eng.preloadTimer != nil {
		eng.preloadTimer.Stop()
		eng.preloadTimer = nil
	}
	eng.preload = &preloadedTrack{
		trackID: "p3",
		cancel:  goodCancel,
		done:    goodDone,
		stream: &extraction.ExtractedStream{
			VideoID:    "p3",
			MimeType:   "audio/wav",
			ProfileID:  "WAV_TEST",
			ClientName: "test",
		},
		reader:    goodReader,
		closer:    goodReader,
		createdAt: time.Now(),
	}
	eng.mu.Unlock()

	eng.Next()
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		snap := eng.Snapshot()
		if snap.Current != nil && snap.Current.ID == "p3" && !snap.Buffering && snap.Quality.Valid() {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	if got := eng.Snapshot(); got.Current == nil || got.Current.ID != "p3" || !got.Quality.Valid() {
		t.Fatalf("expected Next() to play preloaded p3, got current=%+v quality=%+v err=%q", got.Current, got.Quality, got.Error)
	}
	if resolveCalls.Load() != 0 {
		t.Fatalf("expected 0 resolve calls when reusing preloaded p3, got %d", resolveCalls.Load())
	}
}

func TestEngineLosslessModesAndPerTrackOptIn(t *testing.T) {
	eng := NewEngine(nil, nil, domain.LibrarySnapshot{Volume: 0.7})
	defer eng.Close()

	fake := &fakeLosslessResolver{available: true, err: errors.New("lossless-attempted")}
	eng.SetLossless(fake)

	var ytCalls int
	eng.resolveStream = func(_ context.Context, _ string, _ map[string]bool) (*extraction.ExtractedStream, error) {
		ytCalls++
		return nil, errors.New("yt-called")
	}

	t1 := domain.Track{ID: "m1", Title: "Song One"}
	t2 := domain.Track{ID: "m2", Title: "Song Two"}

	// Disable skips lossless completely.
	eng.SetLosslessMode(domain.LosslessModeDisable)
	_, _ = eng.resolveAudio(context.Background(), t1, map[string]bool{})
	if fake.calls != 0 || ytCalls != 1 {
		t.Fatalf("disable mode: lossless=%d yt=%d, want 0, 1", fake.calls, ytCalls)
	}

	// Manual skips unsaved tracks, tries saved tracks.
	eng.SetLosslessMode(domain.LosslessModeManual)
	eng.SetLosslessTracks([]string{t2.ID})
	_, _ = eng.resolveAudio(context.Background(), t1, map[string]bool{})
	if fake.calls != 0 || ytCalls != 2 {
		t.Fatalf("manual unsaved: lossless=%d yt=%d, want 0, 2", fake.calls, ytCalls)
	}
	_, _ = eng.resolveAudio(context.Background(), t2, map[string]bool{})
	if fake.calls != 1 || ytCalls != 3 {
		t.Fatalf("manual saved: lossless=%d yt=%d, want 1, 3", fake.calls, ytCalls)
	}

	// Enable tries lossless for all tracks.
	eng.SetLosslessMode(domain.LosslessModeEnable)
	_, _ = eng.resolveAudio(context.Background(), t1, map[string]bool{})
	if fake.calls != 2 {
		t.Fatalf("enable mode: lossless=%d, want 2", fake.calls)
	}

	// Upgrading mid-track in Manual mode reloads from cached lossless at preserved position.
	dir := t.TempDir()
	eng.SetLosslessCacheDir(dir)
	wav := makePCMWAV(48000, 2, 16, 4800)
	if err := eng.losslessCache.PutFromReader(t1.ID, bytes.NewReader(wav), int64(len(wav))); err != nil {
		t.Fatalf("PutFromReader t1: %v", err)
	}
	eng.SetLosslessMode(domain.LosslessModeManual)
	eng.SetLosslessTracks(nil)
	eng.PlayTrack(t1, false)
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		if snap := eng.Snapshot(); snap.Current != nil && snap.Current.ID == t1.ID && !snap.Buffering {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	eng.SetTrackLossless(t1.ID, true)
	eng.ReloadCurrentTrack()
	deadline = time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		if snap := eng.Snapshot(); !snap.Buffering && snap.Quality.Lossless {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	if q := eng.Snapshot().Quality; !q.Lossless || q.Source != "Monochrome" {
		t.Fatalf("expected ReloadCurrentTrack to upgrade t1 to lossless cache, got %+v", q)
	}
}

func TestEngineLosslessDiskCacheTwoTracksWithGraceDelay(t *testing.T) {
	dir := t.TempDir()
	eng := NewEngine(nil, nil, domain.LibrarySnapshot{Volume: 0.7})
	defer eng.Close()
	eng.SetLosslessCacheDir(dir)
	eng.cacheRetainDelay = 80 * time.Millisecond
	eng.SetLosslessMode(domain.LosslessModeEnable)

	fake := &fakeLosslessResolver{available: true, err: lossless.ErrNoMatch}
	eng.SetLossless(fake)
	var ytCalls atomic.Int32
	eng.resolveStream = func(_ context.Context, _ string, _ map[string]bool) (*extraction.ExtractedStream, error) {
		ytCalls.Add(1)
		return nil, errors.New("unexpected-yt")
	}

	wav := makePCMWAV(48000, 2, 16, 4800)
	tA := domain.Track{ID: "ca", Title: "Track A"}
	tB := domain.Track{ID: "cb", Title: "Track B"}
	tC := domain.Track{ID: "cc", Title: "Track C"}
	for _, id := range []string{tA.ID, tB.ID, tC.ID} {
		if err := eng.losslessCache.PutFromReader(id, bytes.NewReader(wav), int64(len(wav))); err != nil {
			t.Fatalf("PutFromReader %s: %v", id, err)
		}
	}

	waitLoaded := func(id string) {
		t.Helper()
		deadline := time.Now().Add(2 * time.Second)
		for time.Now().Before(deadline) {
			snap := eng.Snapshot()
			if snap.Current != nil && snap.Current.ID == id && !snap.Buffering && snap.Quality.Lossless {
				return
			}
			time.Sleep(10 * time.Millisecond)
		}
		t.Fatalf("timed out waiting for %s to load from cache", id)
	}

	eng.PlayTracks([]domain.Track{tA, tB, tC}, 0, false)
	waitLoaded(tA.ID)
	// On track A: current (A) + next (B) kept; C removed immediately.
	if !eng.losslessCache.Has(tA.ID) || !eng.losslessCache.Has(tB.ID) || eng.losslessCache.Has(tC.ID) {
		t.Fatalf("expected only current+next (A,B) cached, got A=%v B=%v C=%v",
			eng.losslessCache.Has(tA.ID), eng.losslessCache.Has(tB.ID), eng.losslessCache.Has(tC.ID))
	}

	// Re-seed C, advance A -> B, verify A stays cached during grace window and Prev() replays A from disk.
	if err := eng.losslessCache.PutFromReader(tC.ID, bytes.NewReader(wav), int64(len(wav))); err != nil {
		t.Fatalf("re-seed C: %v", err)
	}
	eng.Next()
	waitLoaded(tB.ID)
	time.Sleep(20 * time.Millisecond)
	if !eng.losslessCache.Has(tA.ID) {
		t.Fatal("expected previous track A retained during grace window")
	}
	eng.Prev()
	waitLoaded(tA.ID)
	if fake.calls != 0 || ytCalls.Load() != 0 {
		t.Fatalf("expected Prev() replay from cache with 0 network calls, got lossless=%d yt=%d", fake.calls, ytCalls.Load())
	}

	// Stepping back to A evicted C (only current+next+prev-grace are kept); re-seed C, advance A -> B -> C, and wait past grace delay.
	if eng.losslessCache.Has(tC.ID) {
		t.Fatal("expected C evicted once current=A and next=B")
	}
	if err := eng.losslessCache.PutFromReader(tC.ID, bytes.NewReader(wav), int64(len(wav))); err != nil {
		t.Fatalf("re-seed C before advancing to C: %v", err)
	}
	eng.Next()
	waitLoaded(tB.ID)
	eng.Next()
	waitLoaded(tC.ID)
	time.Sleep(180 * time.Millisecond)
	if eng.losslessCache.Has(tA.ID) {
		t.Fatal("expected previous track A deleted after grace window elapsed")
	}
	if !eng.losslessCache.Has(tC.ID) {
		t.Fatal("expected current track C kept in cache")
	}
}

type hostRewriteRoundTripper struct {
	targetBase string
	rt         http.RoundTripper
}

func (h hostRewriteRoundTripper) RoundTrip(r *http.Request) (*http.Response, error) {
	clone := r.Clone(r.Context())
	u := *r.URL
	u.Scheme = "http"
	u.Host = h.targetBase
	clone.URL = &u
	clone.Host = h.targetBase
	return h.rt.RoundTrip(clone)
}

func TestEngineYouTubeDiskCacheTwoTracksWithGraceDelay(t *testing.T) {
	wav := makePCMWAV(48000, 2, 16, 4800)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mode := r.URL.Query().Get("mode")
		if mode == "200" {
			w.Header().Set("Content-Type", "audio/wav")
			w.Header().Set("Content-Length", strconv.Itoa(len(wav)))
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write(wav)
			return
		}
		rng := r.Header.Get("Range")
		if !strings.HasPrefix(rng, "bytes=") {
			w.Header().Set("Content-Type", "audio/wav")
			w.Header().Set("Content-Length", strconv.Itoa(len(wav)))
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write(wav)
			return
		}
		parts := strings.Split(strings.TrimPrefix(rng, "bytes="), "-")
		start, _ := strconv.Atoi(parts[0])
		end := len(wav) - 1
		if parts[1] != "" {
			if parsed, err := strconv.Atoi(parts[1]); err == nil && parsed < end {
				end = parsed
			}
		}
		if start < 0 || start >= len(wav) || end < start {
			w.WriteHeader(http.StatusRequestedRangeNotSatisfiable)
			return
		}
		w.Header().Set("Content-Type", "audio/wav")
		w.Header().Set("Content-Range", fmt.Sprintf("bytes %d-%d/%d", start, end, len(wav)))
		w.Header().Set("Content-Length", strconv.Itoa(end-start+1))
		w.WriteHeader(http.StatusPartialContent)
		_, _ = w.Write(wav[start : end+1])
	}))
	defer srv.Close()

	srvHost := strings.TrimPrefix(srv.URL, "http://")
	hc := &http.Client{Transport: hostRewriteRoundTripper{targetBase: srvHost, rt: http.DefaultTransport}}
	ytClient := ytmusic.NewClientWithHTTP(hc)
	defer ytClient.Close()

	ytDir := t.TempDir()
	losslessDir := t.TempDir()
	eng := NewEngine(ytClient, nil, domain.LibrarySnapshot{Volume: 0.7})
	defer eng.Close()
	eng.SetYouTubeCacheDir(ytDir)
	eng.SetLosslessCacheDir(losslessDir)
	eng.cacheRetainDelay = 80 * time.Millisecond
	eng.preloadDelay = 0
	eng.loadRetryDelay = 0

	var mu sync.Mutex
	resolveCounts := make(map[string]int)
	br := 128000
	sr := 44100
	cl := int64(len(wav))
	eng.resolveStream = func(_ context.Context, videoID string, _ map[string]bool) (*extraction.ExtractedStream, error) {
		mu.Lock()
		resolveCounts[videoID]++
		mu.Unlock()
		mode := "206"
		if videoID == "yb" {
			mode = "200"
		}
		return &extraction.ExtractedStream{
			VideoID:            videoID,
			AudioURL:           "https://rr1.googlevideo.com/videoplayback?id=" + videoID + "&mode=" + mode,
			MimeType:           "audio/mp4",
			Codecs:             "mp4a.40.2",
			Itag:               140,
			Bitrate:            &br,
			SampleRate:         &sr,
			ContentLengthBytes: &cl,
			ClientName:         "VISIONOS",
			ProfileID:          "VISIONOS_0_1__nopo",
		}, nil
	}
	getResolves := func(id string) int {
		mu.Lock()
		defer mu.Unlock()
		return resolveCounts[id]
	}

	waitLoaded := func(id string) Snapshot {
		t.Helper()
		deadline := time.Now().Add(3 * time.Second)
		for time.Now().Before(deadline) {
			snap := eng.Snapshot()
			if snap.Current != nil && snap.Current.ID == id && !snap.Buffering && snap.Quality.Valid() {
				return snap
			}
			time.Sleep(10 * time.Millisecond)
		}
		t.Fatalf("timed out waiting for %s to load (snap=%+v)", id, eng.Snapshot())
		return Snapshot{}
	}
	waitCached := func(id string) {
		t.Helper()
		deadline := time.Now().Add(3 * time.Second)
		for time.Now().Before(deadline) {
			if eng.ytCache.Has(id) {
				return
			}
			time.Sleep(10 * time.Millisecond)
		}
		t.Fatalf("timed out waiting for %s to be saved in ytCache", id)
	}

	tA := domain.Track{ID: "ya", Title: "YT Track A"}
	tB := domain.Track{ID: "yb", Title: "YT Track B"}
	tC := domain.Track{ID: "yc", Title: "YT Track C"}
	tD := domain.Track{ID: "yd", Title: "YT Track D"}
	tE := domain.Track{ID: "ye", Title: "YT Track E"}

	// Play A (206 RangeReader) and verify both A and preloaded B (200 StreamBuffer) cache to disk.
	eng.PlayTracks([]domain.Track{tA, tB, tC}, 0, false)
	snapA := waitLoaded(tA.ID)
	if snapA.Quality.Source != "YouTube Music" || snapA.Quality.Itag != 140 || snapA.Quality.BitrateKbps != 128 {
		t.Fatalf("unexpected initial quality for ya: %+v", snapA.Quality)
	}
	waitCached(tA.ID)
	waitCached(tB.ID)

	// Next() plays preloaded/cached B without an extra resolve call.
	resolvesB := getResolves(tB.ID)
	eng.Next()
	waitLoaded(tB.ID)
	if got := getResolves(tB.ID); got != resolvesB {
		t.Fatalf("expected Next() to play cached yb without re-resolving, before=%d after=%d", resolvesB, got)
	}

	// Prev() within grace window replays A from ytCache with preserved quality metadata and 0 extra resolves.
	time.Sleep(20 * time.Millisecond)
	if !eng.ytCache.Has(tA.ID) {
		t.Fatal("expected previous YouTube track ya retained during grace window")
	}
	resolvesA := getResolves(tA.ID)
	eng.Prev()
	snapAReplay := waitLoaded(tA.ID)
	if got := getResolves(tA.ID); got != resolvesA {
		t.Fatalf("expected Prev() to replay ya from ytCache, before=%d after=%d", resolvesA, got)
	}
	if snapAReplay.Quality.Source != "YouTube Music" || snapAReplay.Quality.Itag != 140 || snapAReplay.Quality.BitrateKbps != 128 {
		t.Fatalf("expected preserved quality metadata on cached ya replay, got %+v", snapAReplay.Quality)
	}

	// Advance A -> B -> C and wait past grace window: A must be evicted while C remains.
	eng.Next()
	waitLoaded(tB.ID)
	waitCached(tC.ID)
	eng.Next()
	waitLoaded(tC.ID)
	time.Sleep(180 * time.Millisecond)
	if eng.ytCache.Has(tA.ID) {
		t.Fatal("expected previous YouTube track ya deleted after grace window elapsed")
	}
	if !eng.ytCache.Has(tC.ID) {
		t.Fatal("expected current YouTube track yc kept in ytCache")
	}

	// Corrupt cached file for yd must be deleted and transparently recovered via network resolve.
	if err := eng.ytCache.PutFromReader(tD.ID, strings.NewReader("not-valid-audio-data"), int64(len("not-valid-audio-data"))); err != nil {
		t.Fatalf("seed corrupt yd: %v", err)
	}
	eng.PlayTrack(tD, false)
	waitLoaded(tD.ID)
	if getResolves(tD.ID) != 1 {
		t.Fatalf("expected corrupt yd cache to fall back to network resolve, got %d", getResolves(tD.ID))
	}

	// YouTube cache must not interfere with Lossless manual upgrade and downgrade.
	if err := eng.ytCache.PutFromReader(tE.ID, bytes.NewReader(wav), int64(len(wav))); err != nil {
		t.Fatalf("seed ytCache ye: %v", err)
	}
	if err := eng.losslessCache.PutFromReader(tE.ID, bytes.NewReader(wav), int64(len(wav))); err != nil {
		t.Fatalf("seed losslessCache ye: %v", err)
	}
	eng.SetLossless(&fakeLosslessResolver{available: true, err: lossless.ErrNoMatch})
	eng.SetLosslessMode(domain.LosslessModeManual)
	eng.SetLosslessTracks(nil)

	eng.PlayTrack(tE, false)
	snapEYT := waitLoaded(tE.ID)
	if snapEYT.Quality.Source != "YouTube Music" {
		t.Fatalf("expected manual un-opted ye to play from ytCache (YouTube Music), got %+v", snapEYT.Quality)
	}
	eng.SetTrackLossless(tE.ID, true)
	eng.ReloadCurrentTrack()
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		if snap := eng.Snapshot(); !snap.Buffering && snap.Quality.Source == "Monochrome" {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	if got := eng.Snapshot().Quality; got.Source != "Monochrome" {
		t.Fatalf("expected upgraded ye to play from losslessCache (Monochrome), got %+v", got)
	}
	eng.SetTrackLossless(tE.ID, false)
	eng.ReloadCurrentTrack()
	deadline = time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		if snap := eng.Snapshot(); !snap.Buffering && snap.Quality.Source == "YouTube Music" {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	if got := eng.Snapshot().Quality; got.Source != "YouTube Music" {
		t.Fatalf("expected downgraded ye to replay from ytCache (YouTube Music), got %+v", got)
	}
}

type stallableDecoder struct {
	sampleRate int
	channels   int
	length     int64
	delivered  atomic.Int64
	stallAfter int64
	release    chan struct{}
	once       sync.Once
}

func newStallableDecoder(sr int, lengthFrames, stallAfterFrames int64) *stallableDecoder {
	return &stallableDecoder{
		sampleRate: sr,
		channels:   2,
		length:     lengthFrames,
		stallAfter: stallAfterFrames,
		release:    make(chan struct{}),
	}
}

func (d *stallableDecoder) SampleRate() int { return d.sampleRate }
func (d *stallableDecoder) Channels() int   { return d.channels }
func (d *stallableDecoder) Len() int64      { return d.length }

func (d *stallableDecoder) SetPosition(frame int64) error {
	d.delivered.Store(frame)
	return nil
}

func (d *stallableDecoder) Read(buf []float32) (int, error) {
	rem := d.stallAfter - d.delivered.Load()
	if rem <= 0 {
		<-d.release
		return 0, io.EOF
	}
	frames := int64(len(buf) / d.channels)
	if frames > rem {
		frames = rem
	}
	n := int(frames) * d.channels
	clear(buf[:n])
	d.delivered.Add(frames)
	return n, nil
}

func (d *stallableDecoder) Close() error {
	d.once.Do(func() { close(d.release) })
	return nil
}

func TestEnginePlaybackStallShowsBufferingAndRecoversAtPosition(t *testing.T) {
	t.Run("recovers at stuck position", func(t *testing.T) {
		eng := NewEngine(nil, nil, domain.LibrarySnapshot{Volume: 0.7})
		defer eng.Close()
		eng.loadRetryDelay = 0
		eng.stallBufferAfter = 80 * time.Millisecond
		eng.stallRecoverAfter = 200 * time.Millisecond

		wav := makePCMWAV(48000, 2, 16, 48000*5)
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "audio/wav")
			w.Header().Set("Content-Length", strconv.Itoa(len(wav)))
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write(wav)
		}))
		defer srv.Close()

		srvHost := strings.TrimPrefix(srv.URL, "http://")
		hc := &http.Client{Transport: hostRewriteRoundTripper{targetBase: srvHost, rt: http.DefaultTransport}}
		ytClient := ytmusic.NewClientWithHTTP(hc)
		defer ytClient.Close()
		eng.yt = ytClient

		var mu sync.Mutex
		var resolved int
		eng.resolveStream = func(_ context.Context, videoID string, _ map[string]bool) (*extraction.ExtractedStream, error) {
			mu.Lock()
			resolved++
			mu.Unlock()
			return &extraction.ExtractedStream{
				VideoID:    videoID,
				AudioURL:   "https://rr1.googlevideo.com/videoplayback",
				MimeType:   "audio/mp4",
				Codecs:     "mp4a.40.2",
				ProfileID:  "RECOVERY_PROFILE",
				ClientName: "RECOVERY_CLIENT",
			}, nil
		}

		dec := newStallableDecoder(48000, 48000*60, 0)
		p := audio.NewPlayer(dec)
		p.Seek(2 * time.Second)
		p.Play()
		track := domain.Track{ID: "stall-rec", Title: "Stall Recover", DurationSec: 60}
		eng.mu.Lock()
		eng.queue = []domain.Track{track}
		eng.index = 0
		eng.activeTrack = track
		eng.activePlayer = wrapMyGoPlayer(p)
		eng.activeProfile = "OLD_PROFILE"
		eng.activeClient = "OLD_CLIENT"
		eng.mu.Unlock()

		var st tickState
		base := time.Now()
		eng.tickOnce(base, &st)
		if snap := eng.Snapshot(); !snap.Playing || snap.Buffering {
			t.Fatalf("expected initial Playing=true Buffering=false, got %+v", snap)
		}
		stuckPos := st.lastPos
		if stuckPos != 2*time.Second {
			t.Fatalf("expected stuckPos=2s, got %v", stuckPos)
		}

		eng.tickOnce(base.Add(100*time.Millisecond), &st)
		if snap := eng.Snapshot(); !snap.Buffering || snap.Playing {
			t.Fatalf("expected Buffering=true Playing=false after stallBufferAfter, got %+v", snap)
		}

		eng.tickOnce(base.Add(220*time.Millisecond), &st)
		deadline := time.Now().Add(2 * time.Second)
		for time.Now().Before(deadline) {
			mu.Lock()
			n := resolved
			mu.Unlock()
			if n >= 1 && !eng.Snapshot().Buffering {
				break
			}
			time.Sleep(10 * time.Millisecond)
		}
		mu.Lock()
		gotResolved := resolved
		mu.Unlock()
		if gotResolved != 1 {
			t.Fatalf("expected 1 recovery resolve, got %d (snap=%+v)", gotResolved, eng.Snapshot())
		}
		if snap := eng.Snapshot(); snap.Position < stuckPos {
			t.Fatalf("expected recovery position >= %v, got %v", stuckPos, snap.Position)
		}
	})

	t.Run("stops cleanly and preserves position when recovery is unavailable", func(t *testing.T) {
		eng := NewEngine(nil, nil, domain.LibrarySnapshot{Volume: 0.7})
		defer eng.Close()
		eng.stallBufferAfter = 80 * time.Millisecond
		eng.stallRecoverAfter = 200 * time.Millisecond

		dec := newStallableDecoder(48000, 48000*60, 0)
		p := audio.NewPlayer(dec)
		p.Seek(12 * time.Second)
		p.Play()
		track := domain.Track{ID: "stall-stop", Title: "Stall Stop", DurationSec: 60}
		eng.mu.Lock()
		eng.queue = []domain.Track{track}
		eng.index = 0
		eng.activeTrack = track
		eng.activePlayer = wrapMyGoPlayer(p)
		eng.mu.Unlock()

		var st tickState
		base := time.Now()
		eng.tickOnce(base, &st)
		stuckPos := st.lastPos
		eng.tickOnce(base.Add(220*time.Millisecond), &st)

		snap := waitForLoadError(t, eng)
		if snap.Playing || snap.Buffering {
			t.Fatalf("expected Playing=false Buffering=false after unrecoverable stall, got %+v", snap)
		}
		if !strings.Contains(snap.Error, "Playback interrupted:") {
			t.Fatalf("unexpected stall error: %q", snap.Error)
		}
		if snap.Position != stuckPos {
			t.Fatalf("expected preserved resume position %v, got %v", stuckPos, snap.Position)
		}
	})
}

func TestEngineTickLoopEmitsWhenPlayerStopsExternally(t *testing.T) {
	eng := NewEngine(nil, nil, domain.LibrarySnapshot{Volume: 0.7})
	defer eng.Close()

	dec := newStallableDecoder(48000, 48000*60, 48000*60)
	p := audio.NewPlayer(dec)
	p.Play()
	eng.mu.Lock()
	eng.activePlayer = wrapMyGoPlayer(p)
	eng.mu.Unlock()

	var mu sync.Mutex
	var playingStates []bool
	eng.SetCallbacks(func(s Snapshot) {
		mu.Lock()
		playingStates = append(playingStates, s.Playing)
		mu.Unlock()
	}, nil, nil)

	var st tickState
	eng.tickOnce(time.Now(), &st)
	if !st.wasPlaying {
		t.Fatal("expected tickOnce to record wasPlaying=true")
	}

	// Pause directly on the underlying player, mimicking external NowPlaying.Control.
	p.Pause()
	eng.tickOnce(time.Now().Add(250*time.Millisecond), &st)
	if st.wasPlaying {
		t.Fatal("expected tickOnce to clear wasPlaying after external pause")
	}

	mu.Lock()
	defer mu.Unlock()
	if len(playingStates) == 0 || playingStates[len(playingStates)-1] {
		t.Fatalf("expected final emitted snapshot Playing=false after external pause, got %v", playingStates)
	}
}

func TestRangeReaderTricklingStallDoesNotResetAttemptsForever(t *testing.T) {
	var hits atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		rng := r.Header.Get("Range")
		parts := strings.Split(strings.TrimPrefix(rng, "bytes="), "-")
		start, _ := strconv.ParseInt(parts[0], 10, 64)
		w.Header().Set("Content-Range", fmt.Sprintf("bytes %d-1023/1024", start))
		w.WriteHeader(http.StatusPartialContent)
		_, _ = w.Write([]byte{'x'})
		if flusher, ok := w.(http.Flusher); ok {
			flusher.Flush()
		}
		<-r.Context().Done()
	}))
	defer srv.Close()

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	rr := &RangeReader{
		ctx:              ctx,
		cancel:           cancel,
		noRedirHC:        srv.Client(),
		baseURL:          srv.URL + "/trickle",
		chunkSize:        1024,
		totalSize:        1024,
		allowURL:         func(string) bool { return true },
		allowRedirect:    func(string) bool { return true },
		headerTimeout:    time.Second,
		readStallTimeout: 40 * time.Millisecond,
		retryBaseDelay:   5 * time.Millisecond,
	}
	_, err := rr.fetchRangeRemainder(0, 0, 1023, nil)
	if !errors.Is(err, ErrStreamStalled) {
		t.Fatalf("expected ErrStreamStalled, got %v", err)
	}
	if got := hits.Load(); got > 3 {
		t.Fatalf("expected trickling stall to fail within 3 attempts, got %d requests", got)
	}
}
