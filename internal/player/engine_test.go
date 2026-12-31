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

func makeTestPayload(n, mul, add int) []byte {
	b := make([]byte, n)
	for i := range b {
		b[i] = byte((i*mul + add) % 251)
	}
	return b
}

func parseRangeHeader(rng string, total int64) (int64, int64, bool) {
	if !strings.HasPrefix(rng, "bytes=") {
		return 0, total - 1, false
	}
	parts := strings.Split(strings.TrimPrefix(rng, "bytes="), "-")
	start, _ := strconv.ParseInt(parts[0], 10, 64)
	end := total - 1
	if len(parts) > 1 && parts[1] != "" {
		if parsed, err := strconv.ParseInt(parts[1], 10, 64); err == nil && parsed < end {
			end = parsed
		}
	}
	return start, end, true
}

func writeRange206(w http.ResponseWriter, payload []byte, start, end int64) {
	w.Header().Set("Content-Type", "audio/mp4")
	w.Header().Set("Content-Range", fmt.Sprintf("bytes %d-%d/%d", start, end, len(payload)))
	w.WriteHeader(http.StatusPartialContent)
	_, _ = w.Write(payload[start : end+1])
}

func newRangeTestServer(t *testing.T, payload []byte, fn func(w http.ResponseWriter, r *http.Request, start, end int64, hasRange bool) bool) *httptest.Server {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		start, end, ok := parseRangeHeader(r.Header.Get("Range"), int64(len(payload)))
		if fn != nil && fn(w, r, start, end, ok) {
			return
		}
		if !ok {
			w.Header().Set("Content-Length", strconv.Itoa(len(payload)))
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write(payload)
			return
		}
		writeRange206(w, payload, start, end)
	}))
	t.Cleanup(srv.Close)
	return srv
}

func waitUntil(t *testing.T, timeout time.Duration, desc string, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		if cond() {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("timed out waiting for %s", desc)
}

func waitQueueLen(t *testing.T, eng *Engine, want int) []domain.Track {
	t.Helper()
	waitUntil(t, 2*time.Second, fmt.Sprintf("queue len=%d loading=false", want), func() bool {
		snap := eng.Snapshot()
		return len(snap.Queue) == want && !snap.QueueLoading
	})
	return eng.Snapshot().Queue
}

func waitForLoadError(t *testing.T, eng *Engine) Snapshot {
	t.Helper()
	waitUntil(t, 2*time.Second, "load error", func() bool {
		snap := eng.Snapshot()
		return !snap.Buffering && snap.Error != ""
	})
	return eng.Snapshot()
}

func trackIDs(tracks []domain.Track) []string {
	out := make([]string, len(tracks))
	for i, tr := range tracks {
		out[i] = tr.ID
	}
	return out
}

func makeSeqTracks(prefix string, n int) []domain.Track {
	out := make([]domain.Track, n)
	for i := range out {
		out[i] = domain.Track{ID: fmt.Sprintf("%s%d", prefix, i+1), Title: fmt.Sprintf("Track %d", i+1)}
	}
	return out
}

func newTestEngine(t *testing.T, snap domain.LibrarySnapshot) *Engine {
	t.Helper()
	if snap.Volume == 0 {
		snap.Volume = 0.7
	}
	eng := NewEngine(nil, nil, snap)
	t.Cleanup(eng.Close)
	return eng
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

func TestRangeReaderChunkedSeekAnd200Fallback(t *testing.T) {
	t.Run("chunked and seek", func(t *testing.T) {
		payload := makeTestPayload(300*1024, 1, 0)
		srv := newRangeTestServer(t, payload, nil)
		cl := int64(len(payload))
		rr, err := newRangeReaderWithPolicy(context.Background(), srv.Client(), &extraction.ExtractedStream{
			AudioURL: srv.URL + "/videoplayback", ContentLengthBytes: &cl, RangeChunkSizeBytes: 128 * 1024,
		}, func(string) bool { return true })
		if err != nil {
			t.Fatalf("newRangeReaderWithPolicy: %v", err)
		}
		defer rr.Close()
		if size, err := rr.Seek(0, io.SeekEnd); err != nil || size != int64(len(payload)) {
			t.Fatalf("SeekEnd = (%d, %v), want %d", size, err, len(payload))
		}
		tail := make([]byte, 1024)
		if n, err := rr.ReadAt(tail, int64(len(payload)-1024)); err != nil || n != 1024 || !bytes.Equal(tail, payload[len(payload)-1024:]) {
			t.Fatalf("ReadAt tail mismatch: n=%d err=%v", n, err)
		}
		head := make([]byte, 512)
		if n, err := rr.ReadAt(head, 0); err != nil || n != 512 || !bytes.Equal(head, payload[:512]) {
			t.Fatalf("ReadAt head mismatch: n=%d err=%v", n, err)
		}
	})

	t.Run("200 fallback", func(t *testing.T) {
		payload := []byte("hello streaming world without range support")
		srv := newRangeTestServer(t, payload, func(w http.ResponseWriter, _ *http.Request, _, _ int64, _ bool) bool {
			w.Header().Set("Content-Length", strconv.Itoa(len(payload)))
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write(payload)
			return true
		})
		rr, err := newRangeReaderWithPolicy(context.Background(), srv.Client(), &extraction.ExtractedStream{AudioURL: srv.URL + "/videoplayback"}, func(string) bool { return true })
		if err != nil {
			t.Fatalf("fallback failed: %v", err)
		}
		defer rr.Close()
		if got, err := io.ReadAll(rr); err != nil || !bytes.Equal(got, payload) {
			t.Fatalf("got=%q err=%v; want %q", got, err, payload)
		}
	})
}

func TestStreamBufferIncrementalCloseAndErrors(t *testing.T) {
	pr, pw := io.Pipe()
	sb := NewStreamBuffer(context.Background(), pr, 0)
	go func() {
		_, _ = pw.Write([]byte("first-"))
		time.Sleep(15 * time.Millisecond)
		_, _ = pw.Write([]byte("second"))
		_ = pw.Close()
	}()
	buf := make([]byte, 12)
	if n, err := sb.ReadAt(buf, 0); err != nil || n != 12 || string(buf) != "first-second" {
		t.Fatalf("ReadAt got n=%d data=%q err=%v", n, buf[:n], err)
	}
	if _, err := sb.ReadAt(make([]byte, 1), 12); err != io.EOF {
		t.Fatalf("expected io.EOF past end, got %v", err)
	}
	if end, _ := sb.Seek(0, io.SeekEnd); end != 12 {
		t.Fatalf("SeekEnd after EOF = %d, want 12", end)
	}
	_ = sb.Close()

	pr2, pw2 := io.Pipe()
	sb2 := NewStreamBuffer(context.Background(), pr2, 0)
	done := make(chan error, 1)
	go func() { _, rErr := sb2.ReadAt(make([]byte, 8), 0); done <- rErr }()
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

	boom := errors.New("upstream attestation failed")
	pr3, pw3 := io.Pipe()
	sb3 := NewStreamBuffer(context.Background(), pr3, 1024)
	defer sb3.Close()
	go func() { _, _ = pw3.Write([]byte("abcd")); _ = pw3.CloseWithError(boom) }()
	b3 := make([]byte, 8)
	if n, err := sb3.ReadAt(b3, 0); n != 4 || string(b3[:n]) != "abcd" || !errors.Is(err, boom) || !errors.Is(sb3.Err(), boom) {
		t.Fatalf("error propagation got n=%d data=%q err=%v sbErr=%v", n, b3[:n], err, sb3.Err())
	}
}

func TestEngineQueueAndRepeat(t *testing.T) {
	eng := newTestEngine(t, domain.LibrarySnapshot{})
	eng.mu.Lock()
	eng.queue = makeSeqTracks("t", 3)
	eng.index = 0
	eng.mu.Unlock()

	eng.EnqueueNext(domain.Track{ID: "t1b", Title: "One-B"})
	if got := eng.Snapshot().Queue; len(got) != 4 || got[1].ID != "t1b" {
		t.Fatalf("after EnqueueNext: %+v", got)
	}
	eng.EnqueueEnd(domain.Track{ID: "t4", Title: "Four"})
	if got := eng.Snapshot().Queue; len(got) != 5 || got[4].ID != "t4" {
		t.Fatalf("after EnqueueEnd: %+v", got)
	}
	eng.RemoveFromQueue(1)
	if got := eng.Snapshot().Queue; len(got) != 4 || got[1].ID != "t2" {
		t.Fatalf("after RemoveFromQueue: %+v", got)
	}
	if eng.Snapshot().Repeat != domain.RepeatOff {
		t.Fatal("expected RepeatOff")
	}
	eng.CycleRepeat()
	if eng.Snapshot().Repeat != domain.RepeatAll {
		t.Fatal("expected RepeatAll")
	}
	eng.CycleRepeat()
	if eng.Snapshot().Repeat != domain.RepeatOne {
		t.Fatal("expected RepeatOne")
	}
	if idx, ok := eng.pickNextIndex(true); !ok || idx != 0 {
		t.Fatalf("RepeatOne pickNextIndex = (%d, %v)", idx, ok)
	}
	eng.CycleRepeat()
	if eng.Snapshot().Repeat != domain.RepeatOff {
		t.Fatal("expected RepeatOff")
	}
	eng.ClearUpcoming()
	if len(eng.Snapshot().Queue) != 1 {
		t.Fatalf("expected 1 track after ClearUpcoming, got %d", len(eng.Snapshot().Queue))
	}
}

func TestEngineRestoresSavedQueueAndPosition(t *testing.T) {
	eng := newTestEngine(t, domain.LibrarySnapshot{
		Shuffle: true, Repeat: domain.RepeatAll, QueueIndex: 1, PlaybackPositionMs: 45000,
		Queue: []domain.Track{{ID: "t1", DurationSec: 180}, {ID: "t2", DurationSec: 200}, {ID: "t3", DurationSec: 220}},
	})
	var changes int
	var started []string
	var lastSnap Snapshot
	eng.SetCallbacks(func(snap Snapshot) { changes++; lastSnap = snap }, func(track domain.Track) { started = append(started, track.ID) }, nil)

	snap := eng.Snapshot()
	if snap.Playing || snap.Buffering || snap.QueueLoading || snap.Current == nil || snap.Current.ID != "t2" || snap.QueueIndex != 1 || len(snap.Queue) != 3 {
		t.Fatalf("unexpected restored snap: %+v", snap)
	}
	if snap.Position != 45*time.Second || snap.Duration != 200*time.Second || lastSnap.Current == nil || lastSnap.Current.ID != "t2" || lastSnap.Position != 45*time.Second {
		t.Fatalf("unexpected restored pos/dur/callback: snap=%+v last=%+v", snap, lastSnap)
	}
	if !eng.restored || eng.upNextEnabled {
		t.Fatalf("expected restored=true upNext=false, got %v/%v", eng.restored, eng.upNextEnabled)
	}

	eng.Seek(90 * time.Second)
	if eng.Snapshot().Position != 90*time.Second || len(started) != 0 || changes < 2 {
		t.Fatalf("seek on restored failed: pos=%v started=%v changes=%d", eng.Snapshot().Position, started, changes)
	}
	eng.TogglePlayPause()
	if eng.restored || eng.Snapshot().Position != 90*time.Second || !slices.Equal(started, []string{"t2"}) {
		t.Fatalf("toggle resume failed: restored=%v pos=%v started=%v", eng.restored, eng.Snapshot().Position, started)
	}
	eng.Next()
	if s := eng.Snapshot(); s.QueueIndex != 2 || s.Current.ID != "t3" || s.Position != 0 {
		t.Fatalf("Next after resume: %+v", s)
	}
}

func TestRangeReaderMultiChunkCDNReset(t *testing.T) {
	const total, chunk = 2600 * 1024, 512 * 1024
	payload := makeTestPayload(total, 31, 7)
	var failedOnce, usedCDN2 atomic.Bool
	srv := newRangeTestServer(t, payload, func(w http.ResponseWriter, r *http.Request, start, end int64, _ bool) bool {
		switch r.URL.Path {
		case "/base/videoplayback":
			target := "/cdn1/videoplayback"
			if failedOnce.Load() {
				target = "/cdn2/videoplayback"
			}
			w.Header().Set("Location", target)
			w.WriteHeader(http.StatusFound)
			return true
		case "/cdn1/videoplayback":
			if start >= 2*chunk {
				failedOnce.Store(true)
				w.WriteHeader(http.StatusForbidden)
				return true
			}
			writeRange206(w, payload, start, end)
			return true
		case "/cdn2/videoplayback":
			usedCDN2.Store(true)
			writeRange206(w, payload, start, end)
			return true
		default:
			w.WriteHeader(http.StatusNotFound)
			return true
		}
	})
	cl := int64(total)
	rr, err := newRangeReaderWithPolicy(context.Background(), srv.Client(), &extraction.ExtractedStream{
		AudioURL: srv.URL + "/base/videoplayback", ContentLengthBytes: &cl, RangeChunkSizeBytes: 2 * 1024 * 1024,
	}, func(string) bool { return true })
	if err != nil {
		t.Fatalf("newRangeReaderWithPolicy: %v", err)
	}
	defer rr.Close()
	if rr.chunkSize != 1024*1024 {
		t.Fatalf("chunkSize = %d, want 1 MiB", rr.chunkSize)
	}
	if got, err := io.ReadAll(rr); err != nil || !bytes.Equal(got, payload) || !failedOnce.Load() || !usedCDN2.Load() || rr.Err() != nil {
		t.Fatalf("CDN reset failed: err=%v len=%d failedOnce=%v usedCDN2=%v rrErr=%v", err, len(got), failedOnce.Load(), usedCDN2.Load(), rr.Err())
	}
}

func TestRangeReaderRejects200OnLaterChunkAndCompletesShort206(t *testing.T) {
	const chunk, total = 128 * 1024, 256 * 1024
	payload := makeTestPayload(total, 1, 0)
	cl := int64(total)

	t.Run("rejects 200 on chunk 1", func(t *testing.T) {
		srv := newRangeTestServer(t, payload, func(w http.ResponseWriter, r *http.Request, start, _ int64, _ bool) bool {
			if start == 0 {
				writeRange206(w, payload, 0, chunk-1)
				return true
			}
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write(payload)
			return true
		})
		rr, err := newRangeReaderWithPolicy(context.Background(), srv.Client(), &extraction.ExtractedStream{
			AudioURL: srv.URL + "/videoplayback", ContentLengthBytes: &cl, RangeChunkSizeBytes: chunk,
		}, func(string) bool { return true })
		if err != nil {
			t.Fatalf("newRangeReaderWithPolicy: %v", err)
		}
		defer rr.Close()
		var se *HTTPStatusError
		if _, err = rr.ReadAt(make([]byte, 64), chunk); !errors.As(err, &se) || se.StatusCode != http.StatusOK || !errors.As(rr.Err(), &se) {
			t.Fatalf("expected HTTP 200 error, got err=%v rrErr=%v", err, rr.Err())
		}
	})

	t.Run("completes short 206 read", func(t *testing.T) {
		srv := newRangeTestServer(t, payload, func(w http.ResponseWriter, _ *http.Request, start, end int64, _ bool) bool {
			if start == chunk {
				end = start + chunk/2 - 1
			}
			writeRange206(w, payload, start, end)
			return true
		})
		rr, err := newRangeReaderWithPolicy(context.Background(), srv.Client(), &extraction.ExtractedStream{
			AudioURL: srv.URL + "/videoplayback", ContentLengthBytes: &cl, RangeChunkSizeBytes: chunk,
		}, func(string) bool { return true })
		if err != nil {
			t.Fatalf("newRangeReaderWithPolicy: %v", err)
		}
		defer rr.Close()
		if got, err := io.ReadAll(rr); err != nil || !bytes.Equal(got, payload) {
			t.Fatalf("short 206 failed: err=%v len=%d", err, len(got))
		}
	})
}

func TestEngineAutoUpNextThresholdPaginationAndReseed(t *testing.T) {
	type fetchCall struct{ seed, playlistID, token string }
	var mu sync.Mutex
	var calls []fetchCall
	cont1 := &pages.PageContinuation{Token: "tok-1", VisitorData: "v1"}
	eng := newTestEngine(t, domain.LibrarySnapshot{})
	eng.mu.Lock()
	eng.upNextCooldown = time.Millisecond
	eng.fetchUpNext = func(_ context.Context, seedVideoID, playlistID string, cont *pages.PageContinuation) (upNextPage, error) {
		tok := ""
		if cont != nil {
			tok = cont.Token
		}
		mu.Lock()
		calls = append(calls, fetchCall{seedVideoID, playlistID, tok})
		n := len(calls)
		mu.Unlock()
		switch n {
		case 1:
			return upNextPage{PlaylistID: "RDAMVMt5", Tracks: []domain.Track{{ID: "t5"}, {ID: "t6"}, {ID: "t7"}, {ID: "t8"}}, Continuation: cont1}, nil
		case 2:
			return upNextPage{PlaylistID: "RDAMVMt5", Tracks: []domain.Track{{ID: "t9"}, {ID: "t10"}, {ID: "t11"}, {ID: "t12"}}}, nil
		case 3:
			return upNextPage{PlaylistID: "RDAMVMt12", Tracks: []domain.Track{{ID: "t13"}, {ID: "t14"}}}, nil
		default:
			return upNextPage{}, nil
		}
	}
	eng.mu.Unlock()

	eng.PlayTracks(makeSeqTracks("t", 5), 0, false)
	time.Sleep(30 * time.Millisecond)
	mu.Lock()
	if len(calls) != 0 {
		t.Fatalf("expected 0 fetches with 4 remaining, got %d", len(calls))
	}
	mu.Unlock()

	eng.JumpToQueueIndex(1)
	if q := waitQueueLen(t, eng, 8); q[5].ID != "t6" || q[7].ID != "t8" {
		t.Fatalf("fetch #1 tracks: %v", trackIDs(q[5:]))
	}
	eng.JumpToQueueIndex(4)
	if q := waitQueueLen(t, eng, 12); q[8].ID != "t9" || q[11].ID != "t12" {
		t.Fatalf("fetch #2 tracks: %v", trackIDs(q[8:]))
	}
	eng.JumpToQueueIndex(8)
	if q := waitQueueLen(t, eng, 14); q[12].ID != "t13" || q[13].ID != "t14" {
		t.Fatalf("fetch #3 tracks: %v", trackIDs(q[12:]))
	}
	mu.Lock()
	if len(calls) != 3 || calls[0].seed != "t5" || calls[0].token != "" || calls[1].token != "tok-1" || calls[1].playlistID != "RDAMVMt5" || calls[2].seed != "t12" || calls[2].token != "" {
		t.Fatalf("unexpected fetch calls: %+v", calls)
	}
	mu.Unlock()

	var removeTriggered atomic.Bool
	eng.mu.Lock()
	eng.fetchUpNext = func(context.Context, string, string, *pages.PageContinuation) (upNextPage, error) {
		removeTriggered.Store(true)
		return upNextPage{Tracks: []domain.Track{{ID: "r1"}}}, nil
	}
	eng.queue = makeSeqTracks("a", 5)
	eng.index, eng.upNextEnabled, eng.upNextCont, eng.upNextLastFail = 0, true, nil, time.Time{}
	eng.mu.Unlock()
	eng.RemoveFromQueue(4)
	waitQueueLen(t, eng, 5)
	if !removeTriggered.Load() {
		t.Fatal("RemoveFromQueue did not trigger Up Next fetch")
	}

	started, release := make(chan struct{}), make(chan struct{})
	eng.mu.Lock()
	eng.fetchUpNext = func(ctx context.Context, _ string, _ string, _ *pages.PageContinuation) (upNextPage, error) {
		close(started)
		select {
		case <-ctx.Done():
			return upNextPage{}, ctx.Err()
		case <-release:
			return upNextPage{Tracks: []domain.Track{{ID: "stale"}}}, nil
		}
	}
	eng.upNextEnabled, eng.upNextCont, eng.upNextLastFail = true, nil, time.Time{}
	eng.mu.Unlock()
	eng.JumpToQueueIndex(1)
	<-started
	eng.ClearUpcoming()
	close(release)
	time.Sleep(25 * time.Millisecond)
	if s := eng.Snapshot(); len(s.Queue) != 2 || s.Queue[1].ID != "a2" || s.QueueLoading {
		t.Fatalf("ClearUpcoming failed to cancel fetch: %+v", s)
	}

	staleStart, staleRel := make(chan struct{}), make(chan struct{})
	var genCall atomic.Int32
	eng.mu.Lock()
	eng.fetchUpNext = func(context.Context, string, string, *pages.PageContinuation) (upNextPage, error) {
		if genCall.Add(1) == 1 {
			close(staleStart)
			<-staleRel
			return upNextPage{Tracks: []domain.Track{{ID: "bad-stale"}}}, nil
		}
		return upNextPage{}, nil
	}
	eng.mu.Unlock()
	eng.PlayTrack(domain.Track{ID: "first"}, true)
	<-staleStart
	eng.PlayTracks(makeSeqTracks("n", 5), 0, false)
	close(staleRel)
	time.Sleep(30 * time.Millisecond)
	if s := eng.Snapshot(); len(s.Queue) != 5 || s.Queue[0].ID != "n1" {
		t.Fatalf("stale fetch leaked after PlayTracks: %v", trackIDs(s.Queue))
	}
}

func TestEngineUpNextSkippedWhenLoopOrShuffleActive(t *testing.T) {
	run := func(t *testing.T, snap domain.LibrarySnapshot, toggleOff, toggleOn func(*Engine), checkOn func(Snapshot) bool) {
		var calls atomic.Int32
		eng := newTestEngine(t, snap)
		eng.mu.Lock()
		eng.upNextCooldown = time.Millisecond
		eng.fetchUpNext = func(context.Context, string, string, *pages.PageContinuation) (upNextPage, error) {
			calls.Add(1)
			return upNextPage{Tracks: []domain.Track{{ID: "u1"}, {ID: "u2"}}}, nil
		}
		eng.mu.Unlock()
		seed := makeSeqTracks("t", 4)
		eng.PlayTrack(seed[0], true)
		eng.PlayTracks(seed, 0, snap.Shuffle)
		eng.JumpToQueueIndex(1)
		eng.RemoveFromQueue(3)
		time.Sleep(30 * time.Millisecond)
		if calls.Load() != 0 {
			t.Fatalf("expected 0 fetches while active, got %d", calls.Load())
		}
		toggleOff(eng)
		waitQueueLen(t, eng, 5)
		if calls.Load() != 1 {
			t.Fatalf("expected 1 fetch after clearing mode, got %d", calls.Load())
		}
		started, release := make(chan struct{}), make(chan struct{})
		eng.mu.Lock()
		eng.fetchUpNext = func(ctx context.Context, _ string, _ string, _ *pages.PageContinuation) (upNextPage, error) {
			close(started)
			select {
			case <-ctx.Done():
				return upNextPage{}, ctx.Err()
			case <-release:
				return upNextPage{Tracks: []domain.Track{{ID: "late"}}}, nil
			}
		}
		eng.upNextEnabled, eng.upNextCont, eng.upNextLastFail = true, nil, time.Time{}
		eng.mu.Unlock()
		eng.PlayTrack(domain.Track{ID: "solo"}, true)
		<-started
		toggleOn(eng)
		close(release)
		time.Sleep(30 * time.Millisecond)
		if s := eng.Snapshot(); !checkOn(s) || s.QueueLoading || len(s.Queue) != 1 {
			t.Fatalf("expected cancelled Up Next when re-enabled: %+v", s)
		}
	}

	t.Run("repeat_all_and_one", func(t *testing.T) {
		run(t, domain.LibrarySnapshot{Repeat: domain.RepeatAll},
			func(e *Engine) {
				e.CycleRepeat() // RepeatOne
				if e.Snapshot().Repeat != domain.RepeatOne {
					t.Fatalf("expected RepeatOne")
				}
				e.CycleRepeat() // RepeatOff
			},
			func(e *Engine) { e.CycleRepeat() },
			func(s Snapshot) bool { return s.Repeat == domain.RepeatAll },
		)
	})
	t.Run("shuffle", func(t *testing.T) {
		run(t, domain.LibrarySnapshot{Shuffle: true},
			func(e *Engine) { e.ToggleShuffle() },
			func(e *Engine) { e.ToggleShuffle() },
			func(s Snapshot) bool { return s.Shuffle },
		)
	})
}

func TestEnginePlayUpNextClearsShuffleAndFillsQueue(t *testing.T) {
	eng := newTestEngine(t, domain.LibrarySnapshot{})
	var lastSeed atomic.Value
	eng.mu.Lock()
	eng.upNextCooldown = time.Millisecond
	eng.fetchUpNext = func(_ context.Context, seedVideoID, _ string, _ *pages.PageContinuation) (upNextPage, error) {
		lastSeed.Store(seedVideoID)
		return upNextPage{
			PlaylistID: "RDAMVM" + seedVideoID,
			Tracks: []domain.Track{
				{ID: seedVideoID, Title: "Seed"},
				{ID: "up1", Title: "Up Next 1"},
				{ID: "up2", Title: "Up Next 2"},
			},
		}, nil
	}
	eng.mu.Unlock()

	eng.PlayTracks(makeSeqTracks("alb", 4), 0, true)
	if !eng.Snapshot().Shuffle {
		t.Fatal("expected shuffle=true after PlayTracks(..., true)")
	}

	eng.PlayUpNext(domain.Track{})
	if s := eng.Snapshot(); len(s.Queue) != 4 || !s.Shuffle {
		t.Fatalf("empty PlayUpNext mutated queue: len=%d shuffle=%v", len(s.Queue), s.Shuffle)
	}

	eng.PlayUpNext(domain.Track{ID: "home1", Title: "Home Song"})
	waitQueueLen(t, eng, 3)

	s := eng.Snapshot()
	if s.Shuffle {
		t.Fatal("expected PlayUpNext to clear shuffle")
	}
	if s.QueueIndex != 0 || s.Queue[0].ID != "home1" || s.Queue[1].ID != "up1" || s.Queue[2].ID != "up2" {
		t.Fatalf("unexpected queue after PlayUpNext: idx=%d ids=%v", s.QueueIndex, trackIDs(s.Queue))
	}
	if got, _ := lastSeed.Load().(string); got != "home1" {
		t.Fatalf("Up Next seed = %q, want %q", got, "home1")
	}
}

func TestEngineMoveUpcomingAndShuffleOrder(t *testing.T) {
	eng := newTestEngine(t, domain.LibrarySnapshot{})
	orig := makeSeqTracks("t", 5)
	eng.PlayTracks(orig, 0, false)
	origSnap := eng.Snapshot()
	if len(origSnap.QueueUIDs) != 5 {
		t.Fatalf("QueueUIDs len = %d", len(origSnap.QueueUIDs))
	}
	var changes int
	eng.SetCallbacks(func(Snapshot) { changes++ }, nil, nil)
	changes = 0
	eng.MoveUpcoming([]int{-1, 99}, 0)
	eng.MoveUpcoming([]int{1}, 1)
	eng.MoveUpcoming([]int{1}, 2)
	if changes != 0 || !slices.Equal(trackIDs(eng.Snapshot().Queue), []string{"t1", "t2", "t3", "t4", "t5"}) {
		t.Fatalf("no-op MoveUpcoming mutated queue: changes=%d", changes)
	}
	uid4 := origSnap.QueueUIDs[3]
	eng.MoveUpcoming([]int{2}, 0)
	wantBase := []string{"t1", "t4", "t2", "t3", "t5"}
	if s := eng.Snapshot(); !slices.Equal(trackIDs(s.Queue), wantBase) || s.QueueUIDs[1] != uid4 {
		t.Fatalf("MoveUpcoming mismatch: %v uid=%d", trackIDs(s.Queue), s.QueueUIDs[1])
	}

	eng.ToggleShuffle()
	shuf := eng.Snapshot()
	if !shuf.Shuffle || slices.Equal(trackIDs(shuf.Queue[1:]), wantBase[1:]) {
		t.Fatalf("expected shuffled upcoming order != %v, got %v", wantBase[1:], trackIDs(shuf.Queue[1:]))
	}
	movedID := shuf.Queue[3].ID
	eng.MoveUpcoming([]int{2}, 0)
	if eng.Snapshot().Queue[1].ID != movedID {
		t.Fatalf("expected moved track %s at index 1", movedID)
	}
	eng.Next()
	playedPrefix := trackIDs(eng.Snapshot().Queue[:2])
	played := map[string]bool{playedPrefix[0]: true, playedPrefix[1]: true}
	eng.ToggleShuffle()
	rest := eng.Snapshot()
	var wantRem []string
	for _, id := range wantBase {
		if !played[id] {
			wantRem = append(wantRem, id)
		}
	}
	if rest.Shuffle || rest.QueueIndex != 1 || !slices.Equal(trackIDs(rest.Queue[:2]), playedPrefix) || !slices.Equal(trackIDs(rest.Queue[2:]), wantRem) {
		t.Fatalf("unshuffle mismatch: %v want %v", trackIDs(rest.Queue), wantRem)
	}
}

func TestEngineShufflePreservesUnplayedTracksAndOrder(t *testing.T) {
	eng := newTestEngine(t, domain.LibrarySnapshot{})
	orig := makeSeqTracks("t", 7)
	eng.PlayTracks(orig, 0, false)
	eng.ToggleShuffle()
	snap := eng.Snapshot()
	shufOrder := trackIDs(snap.Queue)
	origRem, shufRem := trackIDs(orig[1:]), slices.Clone(shufOrder[1:])
	if !snap.Shuffle || snap.QueueIndex != 0 || snap.Queue[0].ID != "t1" || slices.Equal(shufRem, origRem) {
		t.Fatalf("bad shuffle ON state: %v", shufOrder)
	}
	sOrig, sShuf := slices.Clone(origRem), slices.Clone(shufRem)
	slices.Sort(sOrig)
	slices.Sort(sShuf)
	if !slices.Equal(sOrig, sShuf) {
		t.Fatalf("shuffle altered track set: %v vs %v", shufRem, origRem)
	}

	visited := []string{snap.Current.ID}
	for step := 1; step < len(orig); step++ {
		eng.Next()
		cur := eng.Snapshot()
		if cur.QueueIndex != step || cur.Current.ID != shufOrder[step] || !slices.Equal(trackIDs(cur.Queue[step+1:]), shufOrder[step+1:]) {
			t.Fatalf("step %d mismatch: idx=%d cur=%s", step, cur.QueueIndex, cur.Current.ID)
		}
		visited = append(visited, cur.Current.ID)
	}
	if !slices.Equal(visited, shufOrder) {
		t.Fatalf("visited %v != %v", visited, shufOrder)
	}
	for step := len(orig) - 2; step >= 0; step-- {
		eng.Prev()
		if cur := eng.Snapshot(); cur.QueueIndex != step || cur.Current.ID != shufOrder[step] {
			t.Fatalf("Prev to %d mismatch", step)
		}
	}

	eng.PlayTracks(orig, 0, false)
	eng.ToggleShuffle()
	eng.Next()
	eng.Next()
	playedPrefix := trackIDs(eng.Snapshot().Queue[:3])
	played := map[string]bool{}
	for _, id := range playedPrefix {
		played[id] = true
	}
	eng.ToggleShuffle()
	rest := eng.Snapshot()
	var wantRem []string
	for _, tr := range orig {
		if !played[tr.ID] {
			wantRem = append(wantRem, tr.ID)
		}
	}
	if rest.Shuffle || rest.QueueIndex != 2 || !slices.Equal(trackIDs(rest.Queue[:3]), playedPrefix) || !slices.Equal(trackIDs(rest.Queue[3:]), wantRem) {
		t.Fatalf("mid-queue unshuffle mismatch: %v want %v", trackIDs(rest.Queue), wantRem)
	}

	eng.PlayTracks(orig, 0, true)
	psOrder := trackIDs(eng.Snapshot().Queue)
	eng.Next()
	if cur := eng.Snapshot(); cur.QueueIndex != 1 || cur.Current.ID != psOrder[1] {
		t.Fatalf("PlayTracks(shuffle=true) Next mismatch")
	}
	eng.ToggleShuffle()
	var wantPS []string
	for _, tr := range orig {
		if tr.ID != psOrder[0] && tr.ID != psOrder[1] {
			wantPS = append(wantPS, tr.ID)
		}
	}
	if !slices.Equal(trackIDs(eng.Snapshot().Queue[2:]), wantPS) {
		t.Fatalf("PlayTracks unshuffle remaining mismatch")
	}

	eng.PlayTracks(orig, 0, true)
	eng.CycleRepeat()
	eng.JumpToQueueIndex(len(orig) - 1)
	lastID := eng.Snapshot().Current.ID
	eng.Next()
	if w := eng.Snapshot(); w.QueueIndex != 0 || w.Current.ID == lastID {
		t.Fatalf("RepeatAll+Shuffle wrap failed: idx=%d cur=%s last=%s", w.QueueIndex, w.Current.ID, lastID)
	}

	eng.CycleRepeat()
	eng.CycleRepeat()
	eng.PlayTracks(orig[:5], 0, true)
	eng.EnqueueNext(domain.Track{ID: "inserted"})
	removedID := eng.Snapshot().Queue[2].ID
	eng.RemoveFromQueue(2)
	eng.Next()
	if cur := eng.Snapshot(); cur.QueueIndex != 1 || cur.Current.ID != "inserted" {
		t.Fatalf("Next after EnqueueNext failed: %+v", cur)
	}
	eng.ToggleShuffle()
	after := eng.Snapshot()
	var wantAfter []string
	for _, tr := range orig[:5] {
		if tr.ID != after.Queue[0].ID && tr.ID != removedID {
			wantAfter = append(wantAfter, tr.ID)
		}
	}
	if !slices.Equal(trackIDs(after.Queue[2:]), wantAfter) {
		t.Fatalf("after EnqueueNext+RemoveFromQueue unshuffle mismatch")
	}
}

func TestEngineShufflePersistenceAndPlayFromUpcoming(t *testing.T) {
	orig := makeSeqTracks("p", 8)
	eng1 := NewEngine(nil, nil, domain.LibrarySnapshot{Volume: 0.7})
	eng1.PlayTracks(orig, 0, false)
	eng1.ToggleShuffle()
	eng1.Next()
	saved := eng1.Snapshot()
	eng1.Close()
	if !saved.Shuffle || len(saved.UnshuffledOrder) != len(orig) {
		t.Fatalf("expected UnshuffledOrder len=%d, got %v", len(orig), saved.UnshuffledOrder)
	}
	playedPrefix := trackIDs(saved.Queue[:saved.QueueIndex+1])
	played := map[string]bool{}
	for _, id := range playedPrefix {
		played[id] = true
	}

	eng2 := newTestEngine(t, domain.LibrarySnapshot{
		Shuffle: saved.Shuffle, Queue: saved.Queue, QueueIndex: saved.QueueIndex, UnshuffledOrder: saved.UnshuffledOrder,
	})
	eng2.ToggleShuffle()
	rest := eng2.Snapshot()
	var wantRem []string
	for _, tr := range orig {
		if !played[tr.ID] {
			wantRem = append(wantRem, tr.ID)
		}
	}
	if rest.Shuffle || rest.UnshuffledOrder != nil || !slices.Equal(trackIDs(rest.Queue[:rest.QueueIndex+1]), playedPrefix) || !slices.Equal(trackIDs(rest.Queue[rest.QueueIndex+1:]), wantRem) {
		t.Fatalf("restart unshuffle mismatch: %+v", rest)
	}

	for _, bad := range [][]int{nil, {0, 1}, {0, 0, 1, 2, 3, 4, 5, 6}, {-1, 0, 1, 2, 3, 4, 5, 6}} {
		e := NewEngine(nil, nil, domain.LibrarySnapshot{Volume: 0.7, Shuffle: true, Queue: saved.Queue, QueueIndex: saved.QueueIndex, UnshuffledOrder: bad})
		e.ToggleShuffle()
		got := trackIDs(e.Snapshot().Queue)
		e.Close()
		if !slices.Equal(got, trackIDs(saved.Queue)) {
			t.Fatalf("bad UnshuffledOrder %v altered queue: %v", bad, got)
		}
	}

	eng3 := newTestEngine(t, domain.LibrarySnapshot{})
	eng3.PlayTracks(orig, 0, false)
	eng3.ToggleShuffle()
	shuf := eng3.Snapshot()
	clickedID := shuf.Queue[5].ID
	skipped := trackIDs(shuf.Queue[1:5])
	eng3.PlayFromUpcoming(5)
	after := eng3.Snapshot()
	if after.QueueIndex != 1 || after.Current.ID != clickedID {
		t.Fatalf("PlayFromUpcoming mismatch: idx=%d id=%s", after.QueueIndex, after.Current.ID)
	}
	upcoming := map[string]bool{}
	for _, tr := range after.Queue[2:] {
		upcoming[tr.ID] = true
	}
	for _, id := range skipped {
		if !upcoming[id] {
			t.Fatalf("skipped track %s lost from upcoming", id)
		}
	}
	eng3.Prev()
	if got := eng3.Snapshot(); got.QueueIndex != 0 || got.Current.ID != shuf.Queue[0].ID {
		t.Fatalf("Prev after PlayFromUpcoming mismatch")
	}
	eng3.Next()
	eng3.ToggleShuffle()
	var wantAfter []string
	for _, tr := range orig {
		if tr.ID != shuf.Queue[0].ID && tr.ID != clickedID {
			wantAfter = append(wantAfter, tr.ID)
		}
	}
	if !slices.Equal(trackIDs(eng3.Snapshot().Queue[2:]), wantAfter) {
		t.Fatalf("unshuffled remaining after PlayFromUpcoming mismatch")
	}

	eng3.PlayTracks(orig, 0, false)
	eng3.PlayFromUpcoming(4)
	if got := eng3.Snapshot(); got.QueueIndex != 4 || got.Current.ID != orig[4].ID {
		t.Fatalf("PlayFromUpcoming shuffle=false mismatch")
	}
	eng3.PlayTracks(orig[:3], 0, true)
	if slices.Equal(trackIDs(eng3.Snapshot().Queue[1:]), []string{"p2", "p3"}) {
		t.Fatalf("expected 3-track shuffle to visibly reorder upcoming tracks")
	}
}

type fakeHistoryReporter struct {
	mu        sync.Mutex
	authed    bool
	resolved  int
	events    []string
	starts    []float64
	watchtime []struct {
		start, end, cur, rt float64
		final               bool
		state               string
	}
	resolveTracking *extraction.PlaybackTrackingData
}

func (f *fakeHistoryReporter) IsAuthenticated() bool { return f.authed }
func (f *fakeHistoryReporter) ResolvePlaybackTracking(context.Context, string, string, *extraction.ExtractedStream) (*extraction.PlaybackTrackingData, error) {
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
		start, end, cur, rt float64
		final               bool
		state               string
	}{startSec, endSec, currentSec, rtSec, final, state})
	return nil
}

func TestPlaybackSessionHistoryPushLifecycle(t *testing.T) {
	nowTime := time.Unix(1_700_000_000, 0)
	nowFn := func() time.Time { return nowTime }
	syncDispatch := func(fn func()) { fn() }
	tracking := &extraction.PlaybackTrackingData{
		ClientPlaybackNonce: "cpn-test", PlaybackURL: "https://s.youtube.com/api/stats/playback",
		WatchtimeURL: "https://s.youtube.com/api/stats/watchtime", ScheduledFlushWalltimeSeconds: []int{10, 20},
	}

	repOut := &fakeHistoryReporter{authed: false}
	sOut := newPlaybackSession(repOut, "vid1", nil, tracking, "PL1", 140, 0, nowFn, syncDispatch)
	sOut.run(sOut.startTask())
	nowTime = nowTime.Add(15 * time.Second)
	sOut.run(sOut.onTickTask(15))
	sOut.run(sOut.finalizeTask(20))
	if len(repOut.starts) != 0 || len(repOut.watchtime) != 0 {
		t.Fatalf("expected 0 reports when signed out")
	}

	rep := &fakeHistoryReporter{authed: true}
	sess := newPlaybackSession(rep, "vid1", nil, tracking, "PL1", 140, 0, nowFn, syncDispatch)
	sess.run(sess.startTask())
	nowTime = nowTime.Add(11 * time.Second)
	sess.run(sess.onTickTask(11))
	nowTime = nowTime.Add(5 * time.Second)
	sess.run(sess.onPauseTask(16))
	sess.onResume(16)
	nowTime = nowTime.Add(6 * time.Second)
	sess.run(sess.onSeekTask(22, 45))
	nowTime = nowTime.Add(5 * time.Second)
	sess.run(sess.finalizeTask(50))
	sess.run(sess.finalizeTask(55))
	if !slices.Equal(rep.starts, []float64{0}) || len(rep.watchtime) != 4 ||
		rep.watchtime[0].rt != 11 || rep.watchtime[0].state != "playing" ||
		rep.watchtime[1].rt != 16 || rep.watchtime[1].state != "paused" ||
		rep.watchtime[2].rt != 22 ||
		rep.watchtime[3].rt != 27 || !rep.watchtime[3].final || rep.watchtime[3].state != "paused" {
		t.Fatalf("unexpected history watchtime: starts=%v wt=%+v", rep.starts, rep.watchtime)
	}

	repAsync := &fakeHistoryReporter{authed: true, resolveTracking: tracking}
	sAsync := newPlaybackSession(repAsync, "vid1", &extraction.ExtractedStream{VideoID: "vid1", ClientName: "VISIONOS"}, nil, "PL1", 140, 0, nowFn, nil)
	sAsync.run(sAsync.startTask())
	nowTime = nowTime.Add(6 * time.Second)
	sAsync.run(sAsync.onTickTask(6))
	waitUntil(t, 2*time.Second, "async history FIFO", func() bool {
		repAsync.mu.Lock()
		defer repAsync.mu.Unlock()
		return len(repAsync.events) >= 3
	})
	repAsync.mu.Lock()
	defer repAsync.mu.Unlock()
	if repAsync.resolved != 1 || !slices.Equal(repAsync.events, []string{"resolve", "start", "watchtime"}) {
		t.Fatalf("unexpected async events: resolved=%d events=%v", repAsync.resolved, repAsync.events)
	}
}

type retryingHistoryReporter struct {
	mu           sync.Mutex
	authed       atomic.Bool
	resolveFails int
	startFails   int
	atrDelay     float64
	events       []string
	tracking     *extraction.PlaybackTrackingData
}

func (r *retryingHistoryReporter) IsAuthenticated() bool { return r.authed.Load() }
func (r *retryingHistoryReporter) ResolvePlaybackTracking(context.Context, string, string, *extraction.ExtractedStream) (*extraction.PlaybackTrackingData, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.events = append(r.events, "resolve")
	if r.resolveFails > 0 {
		r.resolveFails--
		return nil, errors.New("transient resolve error")
	}
	return r.tracking, nil
}
func (r *retryingHistoryReporter) ReportPlaybackStart(context.Context, *extraction.PlaybackTrackingData, string, int, float64) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.events = append(r.events, "start")
	if r.startFails > 0 {
		r.startFails--
		return errors.New("transient start error")
	}
	return nil
}
func (r *retryingHistoryReporter) ReportWatchtime(context.Context, *extraction.PlaybackTrackingData, float64, float64, float64, float64, int, bool) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.events = append(r.events, "watchtime")
	return nil
}
func (r *retryingHistoryReporter) ReportWatchtimeWithState(context.Context, *extraction.PlaybackTrackingData, float64, float64, float64, float64, int, bool, string) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.events = append(r.events, "watchtime")
	return nil
}
func (r *retryingHistoryReporter) AtrDelaySeconds(*extraction.PlaybackTrackingData) float64 {
	return r.atrDelay
}
func (r *retryingHistoryReporter) ReportPlaybackAtr(context.Context, *extraction.PlaybackTrackingData) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.events = append(r.events, "atr")
	return nil
}

func TestPlaybackSessionRetriesFailedResolveAndStartLateAuthAndAtr(t *testing.T) {
	tracking := &extraction.PlaybackTrackingData{
		ClientPlaybackNonce: "cpn-retry",
		PlaybackURL:         "https://s.youtube.com/api/stats/playback",
		WatchtimeURL:        "https://s.youtube.com/api/stats/watchtime",
	}

	// 1. Transient resolve and start errors retry automatically, and ATR fires before watchtime.
	nowTime := time.Unix(1_700_000_000, 0)
	nowFn := func() time.Time { return nowTime }
	syncDispatch := func(fn func()) { fn() }

	rep := &retryingHistoryReporter{
		resolveFails: 1,
		startFails:   1,
		atrDelay:     5,
		tracking:     tracking,
	}
	rep.authed.Store(true)
	sess := newPlaybackSession(rep, "vid11111111", &extraction.ExtractedStream{VideoID: "vid11111111", ClientName: "WEB_REMIX"}, nil, "PL1", 140, 0, nowFn, syncDispatch)
	sess.run(sess.startTask()) // resolve fails
	nowTime = nowTime.Add(6 * time.Second)
	sess.run(sess.onTickTask(6)) // resolve succeeds, start fails; watchtime aborted until start succeeds
	nowTime = nowTime.Add(31 * time.Second)
	sess.run(sess.onTickTask(37)) // start succeeds, atr succeeds, watchtime succeeds
	if !slices.Equal(rep.events, []string{"resolve", "resolve", "start", "start", "atr", "watchtime"}) {
		t.Fatalf("unexpected retry/atr sequence: %v", rep.events)
	}

	// 2. Late auth recovery: session created while signed out starts reporting once authenticated.
	lateRep := &retryingHistoryReporter{atrDelay: 3, tracking: tracking}
	lateRep.authed.Store(false)
	lateSess := newPlaybackSession(lateRep, "vid22222222", &extraction.ExtractedStream{VideoID: "vid22222222", ClientName: "VISIONOS"}, nil, "", 140, 0, nowFn, syncDispatch)
	lateSess.run(lateSess.startTask())
	if len(lateRep.events) != 0 {
		t.Fatalf("expected 0 events before auth, got %v", lateRep.events)
	}
	lateRep.authed.Store(true)
	nowTime = nowTime.Add(4 * time.Second)
	lateSess.run(lateSess.onTickTask(4))
	if !slices.Equal(lateRep.events, []string{"resolve", "start", "atr"}) {
		t.Fatalf("expected late auth to send resolve/start/atr on early tick, got %v", lateRep.events)
	}
	nowTime = nowTime.Add(5 * time.Second)
	lateSess.run(lateSess.finalizeTask(9))
	if !slices.Equal(lateRep.events, []string{"resolve", "start", "atr", "watchtime"}) {
		t.Fatalf("expected finalize watchtime after late auth, got %v", lateRep.events)
	}

	// 3. drain waits for async finalize task completion.
	var drained atomic.Bool
	asyncSess := newPlaybackSession(lateRep, "vid33333333", nil, tracking, "", 140, 0, nowFn, nil)
	asyncSess.run(func() {
		time.Sleep(40 * time.Millisecond)
		drained.Store(true)
	})
	asyncSess.drain(time.Second)
	if !drained.Load() {
		t.Fatal("expected drain to wait until async task finished")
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
	for _, v := range []float64{0.2, 0.35, 0.6, 0.72} {
		eng.SetVolume(v)
		if eng.Snapshot().Volume != v {
			t.Fatalf("immediate volume = %v, want %v", eng.Snapshot().Volume, v)
		}
	}
	mu.Lock()
	early := len(saved)
	mu.Unlock()
	if early != 0 {
		t.Fatalf("expected debounced save, got %d early calls", early)
	}
	waitUntil(t, time.Second, "debounced save", func() bool {
		mu.Lock()
		defer mu.Unlock()
		return len(saved) >= 1
	})
	mu.Lock()
	if !slices.Equal(saved, []float64{0.72}) {
		t.Fatalf("saved = %v, want [0.72]", saved)
	}
	mu.Unlock()
	eng.SetVolume(0.41)
	eng.Close()
	mu.Lock()
	defer mu.Unlock()
	if !slices.Equal(saved, []float64{0.72, 0.41}) {
		t.Fatalf("after Close saved = %v, want [0.72 0.41]", saved)
	}
}

func TestLoadResolveErrorClassification(t *testing.T) {
	unsupportedErr := &ytmusic.UnsupportedStreamError{ProfileID: "WEB_REMIX_SABR__nopo", ClientName: "Web Remix SABR", Reason: "codec mp4a.40.5"}
	if p, c := unsupportedStreamIdentity(unsupportedErr); p != "WEB_REMIX_SABR__nopo" || c != "Web Remix SABR" {
		t.Fatalf("unsupportedStreamIdentity = (%q, %q)", p, c)
	}
	for _, tc := range []struct {
		name string
		err  error
		want bool
	}{
		{"nil", nil, false},
		{"canceled", context.Canceled, false},
		{"unsupported", unsupportedErr, true},
		{"unsupported_wrapped", fmt.Errorf("wrap: %w", unsupportedErr), true},
		{"network", &extraction.StreamResolveError{Reason: extraction.ReasonNetwork}, true},
		{"no_playable", &extraction.StreamResolveError{Reason: extraction.ReasonNoPlayableStream}, true},
		{"generic", errors.New("boom"), true},
		{"age", &extraction.StreamResolveError{Reason: extraction.ReasonAgeRestricted}, false},
		{"unavail", &extraction.StreamResolveError{Reason: extraction.ReasonUnavailable}, false},
		{"no_mv", &extraction.StreamResolveError{Reason: extraction.ReasonNoMusicVideo}, false},
		{"explicit", &extraction.StreamResolveError{Reason: extraction.ReasonExplicitUnsupported}, false},
	} {
		if got := loadResolveErrorRetryable(tc.err); got != tc.want {
			t.Fatalf("%s: got %v, want %v", tc.name, got, tc.want)
		}
	}
}

func TestEngineLoadResolveRetriesAndExclusions(t *testing.T) {
	t.Run("unsupported_resolve_excludes_profiles", func(t *testing.T) {
		eng := newTestEngine(t, domain.LibrarySnapshot{})
		eng.loadRetryDelay = 0
		var mu sync.Mutex
		var calls []map[string]bool
		eng.resolveStream = func(_ context.Context, _ string, excluded map[string]bool) (*extraction.ExtractedStream, error) {
			mu.Lock()
			calls = append(calls, cloneBoolMap(excluded))
			n := len(calls)
			mu.Unlock()
			return nil, &ytmusic.UnsupportedStreamError{ProfileID: fmt.Sprintf("PROFILE_%d__nopo", n), ClientName: fmt.Sprintf("client-%d", n), Reason: "codec mp4a.40.5"}
		}
		eng.PlayTrack(domain.Track{ID: "vid12345678", Title: "Track"}, false)
		if snap := waitForLoadError(t, eng); !strings.HasPrefix(snap.Error, "Could not resolve audio:") {
			t.Fatalf("unexpected error: %q", snap.Error)
		}
		mu.Lock()
		defer mu.Unlock()
		if len(calls) != 4 || len(calls[0]) != 0 || !calls[1]["PROFILE_1__nopo"] || len(calls[1]) != 1 || !calls[2]["PROFILE_1__nopo"] || !calls[2]["PROFILE_2__nopo"] || !calls[2]["client-2"] {
			t.Fatalf("unexpected exclusions: %+v", calls)
		}
	})

	t.Run("transient_then_terminal", func(t *testing.T) {
		eng := newTestEngine(t, domain.LibrarySnapshot{})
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
		if snap := waitForLoadError(t, eng); !strings.Contains(snap.Error, "age-restricted") {
			t.Fatalf("unexpected error: %q", snap.Error)
		}
		mu.Lock()
		defer mu.Unlock()
		if len(calls) != 2 || len(calls[0]) != 0 || len(calls[1]) != 0 {
			t.Fatalf("unexpected transient calls: %+v", calls)
		}
	})

	t.Run("stream_start_failure_excludes_profile", func(t *testing.T) {
		eng := newTestEngine(t, domain.LibrarySnapshot{})
		eng.loadRetryDelay = 0
		var mu sync.Mutex
		var calls []map[string]bool
		eng.resolveStream = func(_ context.Context, _ string, excluded map[string]bool) (*extraction.ExtractedStream, error) {
			mu.Lock()
			calls = append(calls, cloneBoolMap(excluded))
			mu.Unlock()
			return &extraction.ExtractedStream{AudioURL: "https://example.invalid/videoplayback", MimeType: "audio/mp4", Codecs: "mp4a.40.2", ProfileID: "PROFILE_BAD__nopo", ClientName: "client-bad"}, nil
		}
		eng.PlayTrack(domain.Track{ID: "vid12345678", Title: "Track"}, false)
		if snap := waitForLoadError(t, eng); !strings.HasPrefix(snap.Error, "Could not start stream:") {
			t.Fatalf("unexpected error: %q", snap.Error)
		}
		mu.Lock()
		defer mu.Unlock()
		if len(calls) != 4 || len(calls[0]) != 0 || !calls[1]["PROFILE_BAD__nopo"] || len(calls[1]) != 1 || !calls[2]["PROFILE_BAD__nopo"] || !calls[2]["client-bad"] {
			t.Fatalf("unexpected start failure exclusions: %+v", calls)
		}
	})
}

type fakeLosslessResolver struct {
	available bool
	calls     int
	stream    *extraction.ExtractedStream
	err       error
}

func (f *fakeLosslessResolver) Available() bool { return f.available }
func (f *fakeLosslessResolver) ResolveStream(context.Context, domain.Track) (*extraction.ExtractedStream, error) {
	f.calls++
	return f.stream, f.err
}
func (f *fakeLosslessResolver) InvalidateSession() {}

type fakeLosslessAttemptResolver struct {
	available         bool
	invalidated       bool
	mu                sync.Mutex
	attempts          []int
	status            []string
	markedUnavailable []string
}

func (f *fakeLosslessAttemptResolver) Available() bool { return f.available }
func (f *fakeLosslessAttemptResolver) ResolveStream(ctx context.Context, tr domain.Track) (*extraction.ExtractedStream, error) {
	return f.ResolveStreamAttempt(ctx, tr, 0)
}
func (f *fakeLosslessAttemptResolver) ResolveStreamAttempt(_ context.Context, _ domain.Track, attempt int) (*extraction.ExtractedStream, error) {
	f.mu.Lock()
	f.attempts = append(f.attempts, attempt)
	f.mu.Unlock()
	return &extraction.ExtractedStream{AudioURL: fmt.Sprintf("https://example.invalid/listen/x%%3A1?q=lossless&n=%d", attempt), ProfileID: lossless.ProfileID, ClientName: lossless.ClientName}, nil
}
func (f *fakeLosslessAttemptResolver) InvalidateSession() { f.invalidated = true }
func (f *fakeLosslessAttemptResolver) MarkUnavailable(id string) {
	f.mu.Lock()
	f.markedUnavailable = append(f.markedUnavailable, id)
	f.mu.Unlock()
}
func (f *fakeLosslessAttemptResolver) SetLastStatus(msg string) {
	f.mu.Lock()
	f.status = append(f.status, msg)
	f.mu.Unlock()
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
func (f *fakeLosslessSourceResolver) ResolveStream(ctx context.Context, tr domain.Track) (*extraction.ExtractedStream, error) {
	return f.ResolveStreamWithFailed(ctx, tr, 0, "")
}
func (f *fakeLosslessSourceResolver) ResolveStreamWithFailed(_ context.Context, _ domain.Track, attempt int, failed string) (*extraction.ExtractedStream, error) {
	f.mu.Lock()
	f.calls = append(f.calls, struct {
		attempt int
		failed  string
	}{attempt, failed})
	f.mu.Unlock()
	return &extraction.ExtractedStream{AudioURL: fmt.Sprintf("https://example.invalid/listen/x%%3A1?q=lossless&n=%d&failed=%s", attempt, failed), ProfileID: lossless.ProfileID, ClientName: lossless.ClientName}, nil
}
func (f *fakeLosslessSourceResolver) InvalidateSession() {}
func (f *fakeLosslessSourceResolver) SetLastStatus(msg string) {
	f.mu.Lock()
	f.status = append(f.status, msg)
	f.mu.Unlock()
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

func TestEngineLosslessResolveAndFailover(t *testing.T) {
	t.Run("fallback_and_use", func(t *testing.T) {
		eng := newTestEngine(t, domain.LibrarySnapshot{})
		fake := &fakeLosslessResolver{available: true, err: errors.New("no lossless match")}
		eng.SetLossless(fake)
		var ytCalls int
		var ytExcluded map[string]bool
		eng.resolveStream = func(_ context.Context, _ string, excluded map[string]bool) (*extraction.ExtractedStream, error) {
			ytCalls++
			ytExcluded = cloneBoolMap(excluded)
			return nil, errors.New("youtube failure")
		}
		excluded := map[string]bool{}
		if _, err := eng.resolveAudio(context.Background(), domain.Track{ID: "yt-1", Title: "Song"}, excluded); err == nil || err.Error() != "youtube failure" || fake.calls != 1 || ytCalls != 1 || !excluded[lossless.ProfileID] || !ytExcluded[lossless.ProfileID] {
			t.Fatalf("fallback mismatch: err=%v lossless=%d yt=%d ex=%v", err, fake.calls, ytCalls, excluded)
		}
		_, _ = eng.resolveAudio(context.Background(), domain.Track{ID: "yt-1", Title: "Song"}, excluded)
		if fake.calls != 1 || ytCalls != 2 {
			t.Fatalf("retry calls mismatch: lossless=%d yt=%d", fake.calls, ytCalls)
		}

		want := &extraction.ExtractedStream{AudioURL: "https://apiv2.monochrome.st/default/track/x:1?s=abc", MimeType: "audio/flac", Codecs: "flac", ProfileID: lossless.ProfileID, ClientName: lossless.ClientName}
		eng.SetLossless(&fakeLosslessResolver{available: true, stream: want})
		eng.resolveStream = func(context.Context, string, map[string]bool) (*extraction.ExtractedStream, error) {
			t.Fatal("youtube resolver should not be called when lossless succeeds")
			return nil, nil
		}
		if got, err := eng.resolveAudio(context.Background(), domain.Track{ID: "yt-1", Title: "Song"}, map[string]bool{}); err != nil || got != want {
			t.Fatalf("lossless stream mismatch: %+v %v", got, err)
		}
	})

	t.Run("failover_502_401_404", func(t *testing.T) {
		eng := newTestEngine(t, domain.LibrarySnapshot{})
		eng.loadRetryDelay = 0
		fake := &fakeLosslessAttemptResolver{available: true}
		eng.SetLossless(fake)
		var ytCalls atomic.Int32
		eng.resolveStream = func(_ context.Context, _ string, excluded map[string]bool) (*extraction.ExtractedStream, error) {
			ytCalls.Add(1)
			if !excluded[lossless.ProfileID] {
				t.Errorf("expected lossless excluded on YT fallback")
			}
			return nil, &extraction.StreamResolveError{Reason: extraction.ReasonUnavailable, Message: "yt stop"}
		}
		track := domain.Track{ID: "yt-f1", Title: "Song"}
		eng.mu.Lock()
		gen := eng.nextGenLocked()
		eng.mu.Unlock()
		if !eng.retryOrFallbackLosslessMode(gen, track, 0, map[string]bool{}, 0, "", &HTTPStatusError{StatusCode: http.StatusBadGateway}, false, nil) {
			t.Fatal("expected reload on 502")
		}
		if !strings.Contains(waitForLoadError(t, eng).Error, "yt stop") || ytCalls.Load() != 1 || !slices.Equal(fake.attempts, []int{1}) {
			t.Fatalf("502 failover mismatch: attempts=%v yt=%d", fake.attempts, ytCalls.Load())
		}

		fake401 := &fakeLosslessAttemptResolver{available: true}
		eng.SetLossless(fake401)
		eng.mu.Lock()
		gen = eng.nextGenLocked()
		eng.mu.Unlock()
		eng.retryOrFallbackLosslessMode(gen, track, 0, map[string]bool{}, 0, "", &HTTPStatusError{StatusCode: http.StatusUnauthorized}, false, nil)
		waitForLoadError(t, eng)
		if !fake401.invalidated || len(fake401.attempts) != 0 {
			t.Fatalf("401 mismatch: invalidated=%v attempts=%v", fake401.invalidated, fake401.attempts)
		}

		fake404 := &fakeLosslessAttemptResolver{available: true}
		eng.SetLossless(fake404)
		eng.mu.Lock()
		gen = eng.nextGenLocked()
		eng.mu.Unlock()
		eng.retryOrFallbackLosslessMode(gen, track, 0, map[string]bool{}, 0, "", &HTTPStatusError{StatusCode: http.StatusNotFound}, false, nil)
		waitForLoadError(t, eng)
		if fake404.invalidated || len(fake404.attempts) != 0 || !slices.Equal(fake404.markedUnavailable, []string{"yt-f1"}) {
			t.Fatalf("404 mismatch: inv=%v att=%v marked=%v", fake404.invalidated, fake404.attempts, fake404.markedUnavailable)
		}
	})

	t.Run("mid_stream_recovery", func(t *testing.T) {
		eng := newTestEngine(t, domain.LibrarySnapshot{})
		eng.loadRetryDelay = 0
		fake := &fakeLosslessSourceResolver{available: true}
		eng.SetLossless(fake)
		var ytCalls atomic.Int32
		eng.resolveStream = func(_ context.Context, _ string, _ map[string]bool) (*extraction.ExtractedStream, error) {
			ytCalls.Add(1)
			return nil, &extraction.StreamResolveError{Reason: extraction.ReasonUnavailable, Message: "yt stop"}
		}
		track := domain.Track{ID: "yt-mid", Title: "Mid", DurationSec: 180}
		eng.mu.Lock()
		gen := eng.nextGenLocked()
		eng.activeTrack, eng.activeProfile, eng.activeClient = track, lossless.ProfileID, lossless.ClientName
		eng.activeExcluded = map[string]bool{}
		eng.activeStreamErr = func() error { return ErrStreamStalled }
		eng.activeStreamMeta = func() streamResponseMeta { return streamResponseMeta{Source: "source-a"} }
		eng.losslessAttempt, eng.playbackStartedAt = 0, time.Now()
		eng.mu.Unlock()
		eng.handleTrackEnded(gen)
		waitForLoadError(t, eng)
		fake.mu.Lock()
		got := slices.Clone(fake.calls)
		fake.mu.Unlock()
		if len(got) != 2 || got[0].attempt != 1 || got[0].failed != "source-a" || got[1].attempt != 2 || got[1].failed != "source-a" || ytCalls.Load() != 1 {
			t.Fatalf("unexpected recovery calls: %+v yt=%d", got, ytCalls.Load())
		}
		var seenPos time.Duration
		eng.SetCallbacks(func(s Snapshot) {
			if s.Buffering && s.Position > 0 && seenPos == 0 {
				seenPos = s.Position
			}
		}, nil, nil)
		eng.mu.Lock()
		gen = eng.nextGenLocked()
		eng.mu.Unlock()
		eng.retryOrFallbackLossless(gen, track, 42*time.Second, map[string]bool{}, 0, "source-a", ErrStreamStalled)
		waitForLoadError(t, eng)
		if seenPos != 42*time.Second {
			t.Fatalf("expected resume pos 42s, got %v", seenPos)
		}
	})
}

func TestStreamBufferStallAndStrictTruncation(t *testing.T) {
	t.Run("stall_watchdog", func(t *testing.T) {
		pr, pw := io.Pipe()
		ctx, cancel := context.WithCancel(context.Background())
		sb := newStreamBuffer(ctx, cancel, pr, 1024, true, 60*time.Millisecond)
		defer sb.Close()
		_, _ = pw.Write([]byte("abcd"))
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
			}{n, err}
		}()
		select {
		case res := <-done:
			if res.n != 4 || string(buf[:res.n]) != "abcd" || !errors.Is(res.err, ErrStreamStalled) || !errors.Is(sb.Err(), ErrStreamStalled) {
				t.Fatalf("stall watchdog mismatch: %+v sbErr=%v", res, sb.Err())
			}
		case <-time.After(time.Second):
			t.Fatal("ReadAt hung instead of firing stall watchdog")
		}
		if _, err := pw.Write([]byte("late")); err == nil {
			t.Fatal("expected pipe closed after stall timeout")
		}
	})
	t.Run("strict_truncation", func(t *testing.T) {
		pr, pw := io.Pipe()
		ctx, cancel := context.WithCancel(context.Background())
		sb := newStreamBuffer(ctx, cancel, pr, 100, true, time.Second)
		defer sb.Close()
		go func() { _, _ = pw.Write([]byte("short")); _ = pw.Close() }()
		buf := make([]byte, 16)
		if n, err := sb.ReadAt(buf, 0); n != 5 || string(buf[:n]) != "short" || !errors.Is(err, io.ErrUnexpectedEOF) || !errors.Is(sb.Err(), io.ErrUnexpectedEOF) {
			t.Fatalf("strict truncation mismatch: n=%d err=%v sbErr=%v", n, err, sb.Err())
		}
	})
}

func TestRangeReaderSlowProgressStallAndCDN401Recovery(t *testing.T) {
	t.Run("slow_progressing_chunk", func(t *testing.T) {
		payload := []byte("0123456789abcdefghij")
		srv := newRangeTestServer(t, payload, func(w http.ResponseWriter, _ *http.Request, _, _ int64, _ bool) bool {
			w.Header().Set("Content-Range", fmt.Sprintf("bytes 0-%d/%d", len(payload)-1, len(payload)))
			w.WriteHeader(http.StatusPartialContent)
			fl, _ := w.(http.Flusher)
			for i := 0; i < len(payload); i += 4 {
				_, _ = w.Write(payload[i : i+4])
				if fl != nil {
					fl.Flush()
				}
				time.Sleep(25 * time.Millisecond)
			}
			return true
		})
		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()
		rr := &RangeReader{ctx: ctx, cancel: cancel, noRedirHC: srv.Client(), baseURL: srv.URL + "/slow", chunkSize: int64(len(payload)), totalSize: int64(len(payload)), allowURL: func(string) bool { return true }, allowRedirect: func(string) bool { return true }, headerTimeout: time.Second, readStallTimeout: 60 * time.Millisecond, retryBaseDelay: 5 * time.Millisecond}
		if got, err := rr.fetchRangeRemainder(0, 0, int64(len(payload)-1), nil); err != nil || !bytes.Equal(got, payload) {
			t.Fatalf("slow progressing chunk failed: %q %v", got, err)
		}
	})

	t.Run("stalled_chunk_recovers_via_base", func(t *testing.T) {
		payload := []byte("recovered-after-stall")
		var stallHits, okHits atomic.Int32
		srv := newRangeTestServer(t, payload, func(w http.ResponseWriter, r *http.Request, _, _ int64, _ bool) bool {
			switch r.URL.Path {
			case "/cdn-stall":
				stallHits.Add(1)
				w.Header().Set("Content-Range", fmt.Sprintf("bytes 0-%d/%d", len(payload)-1, len(payload)))
				w.WriteHeader(http.StatusPartialContent)
				if fl, ok := w.(http.Flusher); ok {
					fl.Flush()
				}
				<-r.Context().Done()
			case "/base":
				http.Redirect(w, r, "/cdn-ok", http.StatusFound)
			case "/cdn-ok":
				okHits.Add(1)
				writeRange206(w, payload, 0, int64(len(payload)-1))
			default:
				w.WriteHeader(http.StatusNotFound)
			}
			return true
		})
		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()
		noRedir := *srv.Client()
		noRedir.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
		rr := &RangeReader{ctx: ctx, cancel: cancel, noRedirHC: &noRedir, baseURL: srv.URL + "/base", cdnURL: srv.URL + "/cdn-stall", chunkSize: int64(len(payload)), totalSize: int64(len(payload)), allowURL: func(string) bool { return true }, allowRedirect: func(string) bool { return true }, headerTimeout: time.Second, readStallTimeout: 60 * time.Millisecond, retryBaseDelay: 5 * time.Millisecond}
		if got, err := rr.fetchRangeRemainder(0, 0, int64(len(payload)-1), nil); err != nil || !bytes.Equal(got, payload) || stallHits.Load() != 1 || okHits.Load() != 1 {
			t.Fatalf("stall recovery failed: err=%v stall=%d ok=%d", err, stallHits.Load(), okHits.Load())
		}
	})

	t.Run("cdn_401_reresolves_and_preserves_x_source", func(t *testing.T) {
		const chunk, total = 128 * 1024, 256 * 1024
		payload := makeTestPayload(total, 17, 3)
		var rej, cdn2 atomic.Bool
		srv := newRangeTestServer(t, payload, func(w http.ResponseWriter, r *http.Request, start, end int64, _ bool) bool {
			switch r.URL.Path {
			case "/base":
				w.Header().Set("X-Source", "src-a")
				target := "/cdn1"
				if rej.Load() {
					target = "/cdn2"
				}
				w.Header().Set("Location", target)
				w.WriteHeader(http.StatusFound)
			case "/cdn1":
				if start >= chunk {
					rej.Store(true)
					w.WriteHeader(http.StatusUnauthorized)
					return true
				}
				writeRange206(w, payload, start, end)
			case "/cdn2":
				cdn2.Store(true)
				writeRange206(w, payload, start, end)
			default:
				w.WriteHeader(http.StatusNotFound)
			}
			return true
		})
		cl := int64(total)
		rr, err := newRangeReaderWithPolicy(context.Background(), srv.Client(), &extraction.ExtractedStream{AudioURL: srv.URL + "/base", ContentLengthBytes: &cl, RangeChunkSizeBytes: chunk}, func(string) bool { return true })
		if err != nil {
			t.Fatalf("newRangeReaderWithPolicy: %v", err)
		}
		defer rr.Close()
		if rr.ResponseMeta().Source != "src-a" {
			t.Fatalf("Source = %q, want src-a", rr.ResponseMeta().Source)
		}
		if got, err := io.ReadAll(rr); err != nil || !bytes.Equal(got, payload) || !rej.Load() || !cdn2.Load() || rr.Err() != nil {
			t.Fatalf("CDN 401 recovery failed: err=%v rej=%v cdn2=%v", err, rej.Load(), cdn2.Load())
		}
	})
}

func TestRangeReaderBufferWholeAndSaveOnComplete(t *testing.T) {
	const chunk, total = 128 * 1024, 4 * 128 * 1024
	payload := makeTestPayload(total, 29, 11)
	srv := newRangeTestServer(t, payload, nil)
	cl := int64(total)
	rr, err := newRangeReaderWithOptions(context.Background(), srv.Client(), &extraction.ExtractedStream{
		AudioURL: srv.URL + "/audio", ContentLengthBytes: &cl, RangeChunkSizeBytes: chunk,
	}, rangeReaderOptions{allowURL: func(string) bool { return true }, bufferWhole: true})
	if err != nil {
		t.Fatalf("newRangeReaderWithOptions: %v", err)
	}
	defer rr.Close()
	savedCh := make(chan []byte, 1)
	rr.EnableSaveOnComplete(func(r io.Reader, size int64) {
		data, _ := io.ReadAll(r)
		if size != total {
			t.Errorf("save size = %d, want %d", size, total)
		}
		savedCh <- data
	})
	tail := make([]byte, 32)
	if _, err := rr.ReadAt(tail, 3*chunk); err != nil || !bytes.Equal(tail, payload[3*chunk:3*chunk+32]) {
		t.Fatalf("tail read mismatch: %v", err)
	}
	select {
	case saved := <-savedCh:
		if !bytes.Equal(saved, payload) || !rr.IsFullyBuffered() {
			t.Fatal("saved payload mismatch or not fully buffered")
		}
	case <-time.After(3 * time.Second):
		t.Fatal("timed out waiting for EnableSaveOnComplete")
	}
}

func TestLosslessAudioCacheOpenPutPruneAndEngineReplay(t *testing.T) {
	dir := t.TempDir()
	lc := NewLosslessAudioCache(dir)
	wav := makePCMWAV(48000, 2, 16, 4800)
	if err := lc.PutFromReader("trk-1", bytes.NewReader(wav), int64(len(wav))); err != nil || !lc.Has("trk-1") {
		t.Fatalf("PutFromReader failed: %v", err)
	}
	f, ok := lc.Open("trk-1")
	if !ok {
		t.Fatal("Open failed")
	}
	got, err := io.ReadAll(f)
	_ = f.Close()
	if err != nil || !bytes.Equal(got, wav) {
		t.Fatalf("cached file mismatch")
	}

	eng := newTestEngine(t, domain.LibrarySnapshot{})
	eng.SetLosslessCacheDir(dir)
	fake := &fakeLosslessResolver{available: true, err: errors.New("should not resolve")}
	eng.SetLossless(fake)
	var ytCalls atomic.Int32
	eng.resolveStream = func(context.Context, string, map[string]bool) (*extraction.ExtractedStream, error) {
		ytCalls.Add(1)
		return nil, errors.New("should not call youtube")
	}
	eng.PlayTrack(domain.Track{ID: "trk-1", Title: "Cached Song"}, false)
	waitUntil(t, 2*time.Second, "cached lossless load", func() bool {
		s := eng.Snapshot()
		return !s.Buffering && s.Quality.Valid()
	})
	if fake.calls != 0 || ytCalls.Load() != 0 || eng.Snapshot().Quality.Source != "Monochrome" || !eng.Snapshot().Quality.Lossless {
		t.Fatalf("cache hit mismatch: lossless=%d yt=%d q=%+v", fake.calls, ytCalls.Load(), eng.Snapshot().Quality)
	}

	pruneDir := t.TempDir()
	pc := NewLosslessAudioCache(pruneDir)
	pc.maxBytes = 250
	for i, name := range []string{"old.audio", "mid.audio", "new.audio"} {
		p := filepath.Join(pruneDir, name)
		_ = os.WriteFile(p, make([]byte, 100), 0o644)
		mt := time.Now().Add(time.Duration(i-3) * time.Hour)
		_ = os.Chtimes(p, mt, mt)
	}
	pc.Prune()
	if _, err := os.Stat(filepath.Join(pruneDir, "old.audio")); !os.IsNotExist(err) {
		t.Fatal("old.audio not evicted")
	}
	if _, err := os.Stat(filepath.Join(pruneDir, "new.audio")); err != nil {
		t.Fatal("new.audio missing")
	}
	eng.mu.Lock()
	eng.stopActiveLocked()
	eng.mu.Unlock()
	eng.ClearLosslessCache()
	if lc.Has("trk-1") {
		t.Fatal("trk-1 not cleared")
	}
}

func TestEngineFastLosslessFallbackWithSpeculativeYouTube(t *testing.T) {
	eng := newTestEngine(t, domain.LibrarySnapshot{})
	eng.loadRetryDelay, eng.losslessResolveTO, eng.ytFallbackDelay = 0, 120*time.Millisecond, 20*time.Millisecond
	eng.SetLossless(&slowLosslessResolver{available: true, delay: 2 * time.Second})
	ytStarted := make(chan struct{}, 1)
	eng.resolveStream = func(_ context.Context, _ string, excluded map[string]bool) (*extraction.ExtractedStream, error) {
		select {
		case ytStarted <- struct{}{}:
		default:
		}
		if !excluded[lossless.ProfileID] {
			t.Errorf("expected lossless excluded")
		}
		time.Sleep(60 * time.Millisecond)
		return nil, &extraction.StreamResolveError{Reason: extraction.ReasonUnavailable, Message: "fast-yt-fallback"}
	}
	start := time.Now()
	eng.PlayTrack(domain.Track{ID: "yt-fast", Title: "Slow Monochrome"}, false)
	select {
	case <-ytStarted:
	case <-time.After(100 * time.Millisecond):
		t.Fatal("speculative YouTube resolve did not start early")
	}
	if snap := waitForLoadError(t, eng); !strings.Contains(snap.Error, "fast-yt-fallback") || time.Since(start) >= 500*time.Millisecond {
		t.Fatalf("fallback failed or too slow: err=%q elapsed=%v", snap.Error, time.Since(start))
	}
}

type trackingReadSeekCloser struct {
	*bytes.Reader
	closed atomic.Bool
}

func (t *trackingReadSeekCloser) Close() error { t.closed.Store(true); return nil }

func TestEnginePreloadsNextQueueTrackAndCancelsOnReorder(t *testing.T) {
	dir := t.TempDir()
	eng := newTestEngine(t, domain.LibrarySnapshot{})
	eng.SetLosslessCacheDir(dir)
	eng.SetLossless(&fakeLosslessResolver{available: true, err: lossless.ErrNoMatch})
	eng.preloadDelay = 20 * time.Millisecond
	wav := makePCMWAV(48000, 2, 16, 4800)
	_ = eng.losslessCache.PutFromReader("p1", bytes.NewReader(wav), int64(len(wav)))

	preloaded := make(chan struct{}, 1)
	eng.resolveStream = func(_ context.Context, id string, _ map[string]bool) (*extraction.ExtractedStream, error) {
		if id == "p2" {
			select {
			case preloaded <- struct{}{}:
			default:
			}
		}
		return nil, &extraction.StreamResolveError{Reason: extraction.ReasonUnavailable, Message: "preload-probe"}
	}
	eng.PlayTracks(makeSeqTracks("p", 3), 0, false)
	select {
	case <-preloaded:
	case <-time.After(2 * time.Second):
		t.Fatal("expected preload for p2")
	}

	staleReader := &trackingReadSeekCloser{Reader: bytes.NewReader(wav)}
	_, staleCancel := context.WithCancel(context.Background())
	staleDone := make(chan struct{})
	close(staleDone)
	eng.mu.Lock()
	eng.preload = &preloadedTrack{trackID: "p2", cancel: staleCancel, done: staleDone, reader: staleReader, closer: staleReader, createdAt: time.Now()}
	eng.mu.Unlock()
	eng.MoveUpcoming([]int{1}, 0)
	if !staleReader.closed.Load() {
		t.Fatal("stale preload not closed on MoveUpcoming")
	}

	var resolveCalls atomic.Int32
	eng.resolveStream = func(context.Context, string, map[string]bool) (*extraction.ExtractedStream, error) {
		resolveCalls.Add(1)
		return nil, &extraction.StreamResolveError{Reason: extraction.ReasonUnavailable, Message: "unexpected"}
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
		trackID: "p3", cancel: goodCancel, done: goodDone,
		stream: &extraction.ExtractedStream{VideoID: "p3", MimeType: "audio/wav", ProfileID: "WAV_TEST", ClientName: "test"},
		reader: goodReader, closer: goodReader, createdAt: time.Now(),
	}
	eng.mu.Unlock()
	eng.Next()
	waitUntil(t, 2*time.Second, "preloaded p3", func() bool {
		s := eng.Snapshot()
		return s.Current != nil && s.Current.ID == "p3" && !s.Buffering && s.Quality.Valid()
	})
	if resolveCalls.Load() != 0 {
		t.Fatalf("expected 0 resolves reusing preload, got %d", resolveCalls.Load())
	}
}

func TestEngineLosslessModesAndPerTrackOptIn(t *testing.T) {
	dir := t.TempDir()
	eng := newTestEngine(t, domain.LibrarySnapshot{})
	eng.loadRetryDelay = 0
	fake := &fakeLosslessResolver{available: true, err: errors.New("lossless-attempted")}
	eng.SetLossless(fake)
	var ytCalls int
	eng.resolveStream = func(context.Context, string, map[string]bool) (*extraction.ExtractedStream, error) {
		ytCalls++
		return nil, errors.New("yt-called")
	}
	t1, t2 := domain.Track{ID: "m1", Title: "Song One"}, domain.Track{ID: "m2", Title: "Song Two"}
	eng.SetLosslessMode(domain.LosslessModeDisable)
	_, _ = eng.resolveAudio(context.Background(), t1, map[string]bool{})
	if fake.calls != 0 || ytCalls != 1 {
		t.Fatalf("disable: lossless=%d yt=%d", fake.calls, ytCalls)
	}
	eng.SetLosslessMode(domain.LosslessModeManual)
	eng.SetLosslessTracks([]string{t2.ID})
	_, _ = eng.resolveAudio(context.Background(), t1, map[string]bool{})
	_, _ = eng.resolveAudio(context.Background(), t2, map[string]bool{})
	if fake.calls != 1 || ytCalls != 3 {
		t.Fatalf("manual: lossless=%d yt=%d", fake.calls, ytCalls)
	}
	eng.SetLosslessMode(domain.LosslessModeEnable)
	_, _ = eng.resolveAudio(context.Background(), t1, map[string]bool{})
	if fake.calls != 2 {
		t.Fatalf("enable: lossless=%d", fake.calls)
	}

	eng.SetLosslessCacheDir(dir)
	wav := makePCMWAV(48000, 2, 16, 4800)
	_ = eng.losslessCache.PutFromReader(t1.ID, bytes.NewReader(wav), int64(len(wav)))
	eng.SetLosslessMode(domain.LosslessModeManual)
	eng.SetLosslessTracks(nil)
	eng.PlayTrack(t1, false)
	waitUntil(t, 2*time.Second, "m1 loaded", func() bool {
		s := eng.Snapshot()
		return s.Current != nil && s.Current.ID == t1.ID && !s.Buffering
	})
	eng.SetTrackLossless(t1.ID, true)
	eng.ReloadCurrentTrack()
	waitUntil(t, 2*time.Second, "m1 upgraded lossless", func() bool {
		s := eng.Snapshot()
		return !s.Buffering && s.Quality.Lossless
	})
	if q := eng.Snapshot().Quality; !q.Lossless || q.Source != "Monochrome" {
		t.Fatalf("expected Monochrome lossless upgrade, got %+v", q)
	}
}

type hostRewriteRoundTripper struct {
	targetBase string
	rt         http.RoundTripper
}

func (h hostRewriteRoundTripper) RoundTrip(r *http.Request) (*http.Response, error) {
	clone := r.Clone(r.Context())
	u := *r.URL
	u.Scheme, u.Host = "http", h.targetBase
	clone.URL, clone.Host = &u, h.targetBase
	return h.rt.RoundTrip(clone)
}

func TestEngineDiskCacheTwoTracksWithGraceDelay(t *testing.T) {
	wav := makePCMWAV(48000, 2, 16, 4800)
	waitTrack := func(t *testing.T, eng *Engine, id string, losslessOnly bool) Snapshot {
		t.Helper()
		waitUntil(t, 3*time.Second, id+" loaded", func() bool {
			s := eng.Snapshot()
			return s.Current != nil && s.Current.ID == id && !s.Buffering && s.Quality.Valid() && (!losslessOnly || s.Quality.Lossless)
		})
		return eng.Snapshot()
	}

	t.Run("lossless", func(t *testing.T) {
		dir := t.TempDir()
		eng := newTestEngine(t, domain.LibrarySnapshot{})
		eng.SetLosslessCacheDir(dir)
		eng.cacheRetainDelay = 80 * time.Millisecond
		eng.SetLosslessMode(domain.LosslessModeEnable)
		fake := &fakeLosslessResolver{available: true, err: lossless.ErrNoMatch}
		eng.SetLossless(fake)
		var ytCalls atomic.Int32
		eng.resolveStream = func(context.Context, string, map[string]bool) (*extraction.ExtractedStream, error) {
			ytCalls.Add(1)
			return nil, errors.New("unexpected-yt")
		}
		tA, tB, tC := domain.Track{ID: "ca", Title: "Track A"}, domain.Track{ID: "cb", Title: "Track B"}, domain.Track{ID: "cc", Title: "Track C"}
		for _, id := range []string{"ca", "cb", "cc"} {
			_ = eng.losslessCache.PutFromReader(id, bytes.NewReader(wav), int64(len(wav)))
		}
		eng.PlayTracks([]domain.Track{tA, tB, tC}, 0, false)
		waitTrack(t, eng, "ca", true)
		if !eng.losslessCache.Has("ca") || !eng.losslessCache.Has("cb") || eng.losslessCache.Has("cc") {
			t.Fatal("expected only ca+cb cached")
		}
		_ = eng.losslessCache.PutFromReader("cc", bytes.NewReader(wav), int64(len(wav)))
		eng.Next()
		waitTrack(t, eng, "cb", true)
		time.Sleep(20 * time.Millisecond)
		if !eng.losslessCache.Has("ca") {
			t.Fatal("expected ca retained during grace window")
		}
		eng.Prev()
		waitTrack(t, eng, "ca", true)
		if fake.calls != 0 || ytCalls.Load() != 0 || eng.losslessCache.Has("cc") {
			t.Fatalf("Prev replay or eviction mismatch")
		}
		_ = eng.losslessCache.PutFromReader("cc", bytes.NewReader(wav), int64(len(wav)))
		eng.Next()
		waitTrack(t, eng, "cb", true)
		eng.Next()
		waitTrack(t, eng, "cc", true)
		time.Sleep(180 * time.Millisecond)
		if eng.losslessCache.Has("ca") || !eng.losslessCache.Has("cc") {
			t.Fatal("expected ca evicted and cc kept after grace window")
		}
	})

	t.Run("youtube", func(t *testing.T) {
		srv := newRangeTestServer(t, wav, func(w http.ResponseWriter, r *http.Request, start, end int64, ok bool) bool {
			if r.URL.Query().Get("mode") == "200" || !ok {
				w.Header().Set("Content-Type", "audio/wav")
				w.Header().Set("Content-Length", strconv.Itoa(len(wav)))
				w.WriteHeader(http.StatusOK)
				_, _ = w.Write(wav)
				return true
			}
			w.Header().Set("Content-Type", "audio/wav")
			w.Header().Set("Content-Range", fmt.Sprintf("bytes %d-%d/%d", start, end, len(wav)))
			w.Header().Set("Content-Length", strconv.Itoa(int(end-start+1)))
			w.WriteHeader(http.StatusPartialContent)
			_, _ = w.Write(wav[start : end+1])
			return true
		})
		hc := &http.Client{Transport: hostRewriteRoundTripper{targetBase: strings.TrimPrefix(srv.URL, "http://"), rt: http.DefaultTransport}}
		ytClient := ytmusic.NewClientWithHTTP(hc)
		defer ytClient.Close()
		eng := NewEngine(ytClient, nil, domain.LibrarySnapshot{Volume: 0.7})
		defer eng.Close()
		eng.SetYouTubeCacheDir(t.TempDir())
		eng.SetLosslessCacheDir(t.TempDir())
		eng.cacheRetainDelay, eng.preloadDelay, eng.loadRetryDelay = 80*time.Millisecond, 0, 0

		var mu sync.Mutex
		resolves := map[string]int{}
		br, sr, cl := 128000, 44100, int64(len(wav))
		eng.resolveStream = func(_ context.Context, id string, _ map[string]bool) (*extraction.ExtractedStream, error) {
			mu.Lock()
			resolves[id]++
			mu.Unlock()
			mode := "206"
			if id == "yb" {
				mode = "200"
			}
			return &extraction.ExtractedStream{
				VideoID: id, AudioURL: "https://rr1.googlevideo.com/videoplayback?id=" + id + "&mode=" + mode,
				MimeType: "audio/mp4", Codecs: "mp4a.40.2", Itag: 140, Bitrate: &br, SampleRate: &sr, ContentLengthBytes: &cl,
				ClientName: "VISIONOS", ProfileID: "VISIONOS_0_1__nopo",
			}, nil
		}
		getRes := func(id string) int { mu.Lock(); defer mu.Unlock(); return resolves[id] }
		waitCached := func(id string) {
			waitUntil(t, 3*time.Second, id+" cached", func() bool { return eng.ytCache.Has(id) })
		}

		tA, tB, tC, tD, tE := domain.Track{ID: "ya", Title: "YT Track A"}, domain.Track{ID: "yb", Title: "YT Track B"}, domain.Track{ID: "yc", Title: "YT Track C"}, domain.Track{ID: "yd", Title: "YT Track D"}, domain.Track{ID: "ye", Title: "YT Track E"}
		eng.PlayTracks([]domain.Track{tA, tB, tC}, 0, false)
		if s := waitTrack(t, eng, "ya", false); s.Quality.Source != "YouTube Music" || s.Quality.Itag != 140 || s.Quality.BitrateKbps != 128 {
			t.Fatalf("unexpected ya quality: %+v", s.Quality)
		}
		waitCached("ya")
		waitCached("yb")
		rb := getRes("yb")
		eng.Next()
		waitTrack(t, eng, "yb", false)
		if getRes("yb") != rb {
			t.Fatal("yb re-resolved despite cache")
		}
		time.Sleep(20 * time.Millisecond)
		if !eng.ytCache.Has("ya") {
			t.Fatal("ya missing during grace")
		}
		ra := getRes("ya")
		eng.Prev()
		if s := waitTrack(t, eng, "ya", false); getRes("ya") != ra || s.Quality.Source != "YouTube Music" || s.Quality.Itag != 140 {
			t.Fatalf("Prev ya cache replay mismatch: %+v", s.Quality)
		}
		eng.Next()
		waitTrack(t, eng, "yb", false)
		waitCached("yc")
		eng.Next()
		waitTrack(t, eng, "yc", false)
		time.Sleep(180 * time.Millisecond)
		if eng.ytCache.Has("ya") || !eng.ytCache.Has("yc") {
			t.Fatal("expected ya evicted and yc retained")
		}

		_ = eng.ytCache.PutFromReader("yd", strings.NewReader("not-valid-audio-data"), 20)
		eng.PlayTrack(tD, false)
		waitTrack(t, eng, "yd", false)
		if getRes("yd") != 1 {
			t.Fatal("corrupt yd did not fall back to network")
		}

		_ = eng.ytCache.PutFromReader("ye", bytes.NewReader(wav), int64(len(wav)))
		_ = eng.losslessCache.PutFromReader("ye", bytes.NewReader(wav), int64(len(wav)))
		eng.SetLossless(&fakeLosslessResolver{available: true, err: lossless.ErrNoMatch})
		eng.SetLosslessMode(domain.LosslessModeManual)
		eng.SetLosslessTracks(nil)
		eng.PlayTrack(tE, false)
		if waitTrack(t, eng, "ye", false).Quality.Source != "YouTube Music" {
			t.Fatal("expected un-opted ye from ytCache")
		}
		eng.SetTrackLossless("ye", true)
		eng.ReloadCurrentTrack()
		waitUntil(t, 2*time.Second, "ye monochrome", func() bool { s := eng.Snapshot(); return !s.Buffering && s.Quality.Source == "Monochrome" })
		eng.SetTrackLossless("ye", false)
		eng.ReloadCurrentTrack()
		waitUntil(t, 2*time.Second, "ye back to yt", func() bool { s := eng.Snapshot(); return !s.Buffering && s.Quality.Source == "YouTube Music" })
	})
}

type stallableDecoder struct {
	sampleRate, channels int
	length, stallAfter   int64
	delivered            atomic.Int64
	release              chan struct{}
	once                 sync.Once
}

func newStallableDecoder(sr int, lenFrames, stallAfter int64) *stallableDecoder {
	return &stallableDecoder{sampleRate: sr, channels: 2, length: lenFrames, stallAfter: stallAfter, release: make(chan struct{})}
}
func (d *stallableDecoder) SampleRate() int           { return d.sampleRate }
func (d *stallableDecoder) Channels() int             { return d.channels }
func (d *stallableDecoder) Len() int64                { return d.length }
func (d *stallableDecoder) SetPosition(f int64) error { d.delivered.Store(f); return nil }
func (d *stallableDecoder) Close() error              { d.once.Do(func() { close(d.release) }); return nil }
func (d *stallableDecoder) Read(buf []float32) (int, error) {
	rem := d.stallAfter - d.delivered.Load()
	if rem <= 0 {
		<-d.release
		return 0, io.EOF
	}
	frames := min(int64(len(buf)/d.channels), rem)
	n := int(frames) * d.channels
	clear(buf[:n])
	d.delivered.Add(frames)
	return n, nil
}

func TestEnginePlaybackStallAndExternalStop(t *testing.T) {
	t.Run("recovers_at_stuck_position", func(t *testing.T) {
		eng := newTestEngine(t, domain.LibrarySnapshot{})
		eng.loadRetryDelay, eng.stallBufferAfter, eng.stallRecoverAfter = 0, 80*time.Millisecond, 200*time.Millisecond
		wav := makePCMWAV(48000, 2, 16, 48000*5)
		srv := newRangeTestServer(t, wav, func(w http.ResponseWriter, _ *http.Request, _, _ int64, _ bool) bool {
			w.Header().Set("Content-Type", "audio/wav")
			w.Header().Set("Content-Length", strconv.Itoa(len(wav)))
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write(wav)
			return true
		})
		yt := ytmusic.NewClientWithHTTP(&http.Client{Transport: hostRewriteRoundTripper{targetBase: strings.TrimPrefix(srv.URL, "http://"), rt: http.DefaultTransport}})
		defer yt.Close()
		eng.yt = yt
		var resolved atomic.Int32
		eng.resolveStream = func(_ context.Context, id string, _ map[string]bool) (*extraction.ExtractedStream, error) {
			resolved.Add(1)
			return &extraction.ExtractedStream{VideoID: id, AudioURL: "https://rr1.googlevideo.com/videoplayback", MimeType: "audio/mp4", Codecs: "mp4a.40.2", ProfileID: "RECOVERY_PROFILE", ClientName: "RECOVERY_CLIENT"}, nil
		}
		p := audio.NewPlayer(newStallableDecoder(48000, 48000*60, 0))
		p.Seek(2 * time.Second)
		p.Play()
		tr := domain.Track{ID: "stall-rec", DurationSec: 60}
		eng.mu.Lock()
		eng.queue, eng.index, eng.activeTrack, eng.activePlayer = []domain.Track{tr}, 0, tr, wrapMyGoPlayer(p)
		eng.activeProfile, eng.activeClient = "OLD_PROFILE", "OLD_CLIENT"
		eng.mu.Unlock()
		var st tickState
		base := time.Now()
		eng.tickOnce(base, &st)
		if !eng.Snapshot().Playing || eng.Snapshot().Buffering || st.lastPos != 2*time.Second {
			t.Fatalf("unexpected initial stall state: %+v", eng.Snapshot())
		}
		eng.tickOnce(base.Add(100*time.Millisecond), &st)
		if !eng.Snapshot().Buffering || eng.Snapshot().Playing {
			t.Fatal("expected Buffering after stallBufferAfter")
		}
		eng.tickOnce(base.Add(220*time.Millisecond), &st)
		waitUntil(t, 2*time.Second, "stall recovery", func() bool { return resolved.Load() >= 1 && !eng.Snapshot().Buffering })
		if resolved.Load() != 1 || eng.Snapshot().Position < 2*time.Second {
			t.Fatalf("unexpected stall recovery: resolved=%d pos=%v", resolved.Load(), eng.Snapshot().Position)
		}
	})

	t.Run("stops_when_recovery_unavailable", func(t *testing.T) {
		eng := newTestEngine(t, domain.LibrarySnapshot{})
		eng.stallBufferAfter, eng.stallRecoverAfter = 80*time.Millisecond, 200*time.Millisecond
		p := audio.NewPlayer(newStallableDecoder(48000, 48000*60, 0))
		p.Seek(12 * time.Second)
		p.Play()
		tr := domain.Track{ID: "stall-stop", DurationSec: 60}
		eng.mu.Lock()
		eng.queue, eng.index, eng.activeTrack, eng.activePlayer = []domain.Track{tr}, 0, tr, wrapMyGoPlayer(p)
		eng.mu.Unlock()
		var st tickState
		base := time.Now()
		eng.tickOnce(base, &st)
		stuckPos := st.lastPos
		eng.tickOnce(base.Add(220*time.Millisecond), &st)
		snap := waitForLoadError(t, eng)
		if snap.Playing || snap.Buffering || !strings.Contains(snap.Error, "Playback interrupted:") || snap.Position != stuckPos {
			t.Fatalf("unrecoverable stall mismatch: %+v", snap)
		}
	})

	t.Run("external_pause_emits", func(t *testing.T) {
		eng := newTestEngine(t, domain.LibrarySnapshot{})
		p := audio.NewPlayer(newStallableDecoder(48000, 48000*60, 48000*60))
		p.Play()
		eng.mu.Lock()
		eng.activePlayer = wrapMyGoPlayer(p)
		eng.mu.Unlock()
		var mu sync.Mutex
		var states []bool
		eng.SetCallbacks(func(s Snapshot) { mu.Lock(); states = append(states, s.Playing); mu.Unlock() }, nil, nil)
		var st tickState
		eng.tickOnce(time.Now(), &st)
		p.Pause()
		eng.tickOnce(time.Now().Add(250*time.Millisecond), &st)
		mu.Lock()
		defer mu.Unlock()
		if st.wasPlaying || len(states) == 0 || states[len(states)-1] {
			t.Fatalf("external pause not emitted: was=%v states=%v", st.wasPlaying, states)
		}
	})
}

func TestRangeReaderTricklingStallAndTruncatedErr(t *testing.T) {
	if !errors.Is(ErrStreamTruncated, io.ErrUnexpectedEOF) || ErrStreamTruncated == io.ErrUnexpectedEOF {
		t.Fatal("ErrStreamTruncated must wrap but not equal io.ErrUnexpectedEOF")
	}
	var hits atomic.Int32
	srv := newRangeTestServer(t, make([]byte, 1024), func(w http.ResponseWriter, r *http.Request, start, _ int64, _ bool) bool {
		hits.Add(1)
		w.Header().Set("Content-Range", fmt.Sprintf("bytes %d-1023/1024", start))
		w.WriteHeader(http.StatusPartialContent)
		_, _ = w.Write([]byte{'x'})
		if fl, ok := w.(http.Flusher); ok {
			fl.Flush()
		}
		<-r.Context().Done()
		return true
	})
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	rr := &RangeReader{ctx: ctx, cancel: cancel, noRedirHC: srv.Client(), baseURL: srv.URL + "/trickle", chunkSize: 1024, totalSize: 1024, allowURL: func(string) bool { return true }, allowRedirect: func(string) bool { return true }, headerTimeout: time.Second, readStallTimeout: 40 * time.Millisecond, retryBaseDelay: 5 * time.Millisecond}
	if _, err := rr.fetchRangeRemainder(0, 0, 1023, nil); !errors.Is(err, ErrStreamStalled) || hits.Load() > 3 {
		t.Fatalf("trickle stall mismatch: err=%v hits=%d", err, hits.Load())
	}
}

func TestHandleTrackEndedPrematureEOFNeverSkipsToNextTrack(t *testing.T) {
	for _, pos := range []time.Duration{0, 45 * time.Second} {
		eng := newTestEngine(t, domain.LibrarySnapshot{})
		eng.loadRetryDelay = 0
		first, second := domain.Track{ID: "trk-1", DurationSec: 180}, domain.Track{ID: "trk-2", DurationSec: 180}
		raw := audio.NewPlayer(&fakePCMDecoder{rate: 48000, ch: 2, total: 48000 * 180})
		if pos > 0 {
			raw.Seek(pos)
		}
		p := wrapMyGoPlayer(raw)
		defer p.Close()
		eng.mu.Lock()
		eng.queue, eng.index = []domain.Track{first, second}, 0
		gen := eng.nextGenLocked()
		eng.activeTrack, eng.activeProfile, eng.activeClient, eng.activePlayer, eng.recoveryAttempt = first, "WEB_REMIX", "WEB_REMIX", p, maxLoadRecoveryAttempts
		eng.mu.Unlock()
		eng.handleTrackEnded(gen)
		eng.mu.Lock()
		idx, lastErr, resumePos, restored := eng.index, eng.lastErr, eng.resumePos, eng.restored
		eng.mu.Unlock()
		if idx != 0 || !strings.Contains(lastErr, "Playback interrupted") || !restored || resumePos != pos {
			t.Fatalf("pos=%v: idx=%d err=%q restored=%v resume=%v", pos, idx, lastErr, restored, resumePos)
		}
	}
}

func TestRangeReaderClientChunkCapClenAndHeaders(t *testing.T) {
	payload := makeTestPayload(1500*1024, 1, 0)
	var mu sync.Mutex
	var userAgents []string
	srv := newRangeTestServer(t, payload, func(w http.ResponseWriter, r *http.Request, start, end int64, _ bool) bool {
		mu.Lock()
		userAgents = append(userAgents, r.Header.Get("User-Agent"))
		mu.Unlock()
		writeRange206(w, payload, start, end)
		return true
	})
	hc := &http.Client{Transport: hostRewriteRoundTripper{targetBase: strings.TrimPrefix(srv.URL, "http://"), rt: http.DefaultTransport}}
	rrVR, err := newRangeReaderWithPolicy(context.Background(), hc, &extraction.ExtractedStream{
		AudioURL: fmt.Sprintf("https://rr1.googlevideo.com/videoplayback?c=ANDROID_VR&cver=1.65.10&clen=%d", len(payload)), RangeChunkSizeBytes: 1024 * 1024,
	}, ytmusic.IsAllowedMediaURL)
	if err != nil {
		t.Fatalf("ANDROID_VR: %v", err)
	}
	defer rrVR.Close()
	if rrVR.chunkSize != 512*1024 || rrVR.Size() != int64(len(payload)) {
		t.Fatalf("ANDROID_VR cap/clen mismatch: %d / %d", rrVR.chunkSize, rrVR.Size())
	}
	rrV, err := newRangeReaderWithPolicy(context.Background(), hc, &extraction.ExtractedStream{
		AudioURL: fmt.Sprintf("https://rr1.googlevideo.com/videoplayback?c=VISIONOS&cver=0.1&clen=%d", len(payload)), RangeChunkSizeBytes: 1024 * 1024,
	}, ytmusic.IsAllowedMediaURL)
	if err != nil {
		t.Fatalf("VISIONOS: %v", err)
	}
	defer rrV.Close()
	if rrV.chunkSize != 1024*1024 {
		t.Fatalf("VISIONOS chunkSize = %d", rrV.chunkSize)
	}
	mu.Lock()
	defer mu.Unlock()
	if len(userAgents) == 0 {
		t.Fatal("missing User-Agent headers")
	}
	for _, ua := range userAgents {
		if ua == "" || strings.Contains(ua, "Go-http-client") {
			t.Fatalf("leaked User-Agent %q", ua)
		}
	}
}

func TestRangeReaderAdaptiveParallelPrefetchAndTerminalError(t *testing.T) {
	t.Run("parallel_prefetch", func(t *testing.T) {
		const chunk, total = 128 * 1024, 6 * 128 * 1024
		payload := make([]byte, total)
		var cur, maxCur atomic.Int32
		srv := newRangeTestServer(t, payload, func(w http.ResponseWriter, _ *http.Request, start, end int64, _ bool) bool {
			if start >= chunk {
				n := cur.Add(1)
				for {
					prev := maxCur.Load()
					if n <= prev || maxCur.CompareAndSwap(prev, n) {
						break
					}
				}
				time.Sleep(35 * time.Millisecond)
				defer cur.Add(-1)
			}
			writeRange206(w, payload, start, end)
			return true
		})
		cl := int64(total)
		rr, err := newRangeReaderWithOptions(context.Background(), srv.Client(), &extraction.ExtractedStream{AudioURL: srv.URL + "/videoplayback", ContentLengthBytes: &cl, RangeChunkSizeBytes: chunk}, rangeReaderOptions{allowURL: func(string) bool { return true }, bufferWhole: true})
		if err != nil {
			t.Fatalf("newRangeReaderWithOptions: %v", err)
		}
		defer rr.Close()
		waitUntil(t, 3*time.Second, "parallel buffer", rr.IsFullyBuffered)
		if maxCur.Load() < 2 {
			t.Fatalf("expected maxConcurrent >= 2, got %d", maxCur.Load())
		}
	})

	t.Run("terminal_403_from_prefetch", func(t *testing.T) {
		const chunk, total = 128 * 1024, 3 * 128 * 1024
		srv := newRangeTestServer(t, make([]byte, total), func(w http.ResponseWriter, _ *http.Request, start, _ int64, _ bool) bool {
			if start >= chunk {
				w.WriteHeader(http.StatusForbidden)
				return true
			}
			return false
		})
		termCh := make(chan error, 1)
		cl := int64(total)
		rr, err := newRangeReaderWithOptions(context.Background(), srv.Client(), &extraction.ExtractedStream{AudioURL: srv.URL + "/videoplayback", ContentLengthBytes: &cl, RangeChunkSizeBytes: chunk}, rangeReaderOptions{
			allowURL: func(string) bool { return true }, bufferWhole: true,
			onTerminalErr: func(err error) {
				select {
				case termCh <- err:
				default:
				}
			},
		})
		if err != nil {
			t.Fatalf("newRangeReaderWithOptions: %v", err)
		}
		defer rr.Close()
		var he *HTTPStatusError
		select {
		case got := <-termCh:
			if !errors.As(got, &he) || he.StatusCode != http.StatusForbidden || !errors.As(rr.Err(), &he) {
				t.Fatalf("expected HTTP 403, got %v / %v", got, rr.Err())
			}
		case <-time.After(2 * time.Second):
			t.Fatal("timed out waiting for terminal 403")
		}
	})
}

type blockingClosePlayer struct {
	playbackPlayer
	waitReadDone chan struct{}
}

func (b *blockingClosePlayer) Close() { <-b.waitReadDone }

func TestEngineStopActiveUnblocksStalledStreamImmediately(t *testing.T) {
	const chunk, total = 128 * 1024, 256 * 1024
	chunk1Entered := make(chan struct{}, 1)
	srv := newRangeTestServer(t, make([]byte, total), func(w http.ResponseWriter, r *http.Request, start, _ int64, _ bool) bool {
		if start >= chunk {
			select {
			case chunk1Entered <- struct{}{}:
			default:
			}
			<-r.Context().Done()
			return true
		}
		return false
	})
	ctx, cancel := context.WithCancel(context.Background())
	cl := int64(total)
	rr, err := newRangeReaderWithOptions(ctx, srv.Client(), &extraction.ExtractedStream{AudioURL: srv.URL + "/videoplayback", ContentLengthBytes: &cl, RangeChunkSizeBytes: chunk}, rangeReaderOptions{allowURL: func(string) bool { return true }, bufferWhole: true})
	if err != nil {
		cancel()
		t.Fatalf("newRangeReaderWithOptions: %v", err)
	}
	readDone := make(chan struct{})
	go func() { defer close(readDone); _, _ = rr.ReadAt(make([]byte, 4096), chunk) }()
	select {
	case <-chunk1Entered:
	case <-time.After(2 * time.Second):
		cancel()
		_ = rr.Close()
		t.Fatal("timed out waiting for chunk 1")
	}
	raw := wrapMyGoPlayer(audio.NewPlayer(&fakePCMDecoder{rate: 48000, ch: 2, total: 48000}))
	eng := NewEngine(nil, nil, domain.LibrarySnapshot{Volume: 0.7})
	eng.mu.Lock()
	eng.activePlayer, eng.activeCancel, eng.activeStream = &blockingClosePlayer{playbackPlayer: raw, waitReadDone: readDone}, cancel, rr
	eng.mu.Unlock()
	start := time.Now()
	eng.Close()
	if time.Since(start) >= 500*time.Millisecond {
		t.Fatalf("eng.Close() blocked %v on stalled stream", time.Since(start))
	}
	raw.Close()
}

func TestEngineMidStreamStallDoesNotBanClientName(t *testing.T) {
	eng := newTestEngine(t, domain.LibrarySnapshot{})
	eng.loadRetryDelay = 0
	var mu sync.Mutex
	var seen []map[string]bool
	eng.resolveStream = func(_ context.Context, _ string, excluded map[string]bool) (*extraction.ExtractedStream, error) {
		mu.Lock()
		seen = append(seen, cloneBoolMap(excluded))
		mu.Unlock()
		return nil, &extraction.StreamResolveError{Reason: extraction.ReasonUnavailable, Message: "stop"}
	}
	for attempt := range 2 {
		p := wrapMyGoPlayer(audio.NewPlayer(&fakePCMDecoder{rate: 48000, ch: 2, total: 48000 * 180}))
		defer p.Close()
		p.Play()
		eng.mu.Lock()
		gen := eng.nextGenLocked()
		eng.activePlayer, eng.activeTrack = p, domain.Track{ID: "vid12345678", DurationSec: 180}
		eng.activeProfile, eng.activeClient = "VISIONOS_0_1__nopo", "VISIONOS"
		eng.activeExcluded = map[string]bool{}
		eng.activeStreamErr = func() error { return ErrStreamStalled }
		eng.recoveryAttempt, eng.playbackStartedAt = attempt, time.Now()
		eng.mu.Unlock()
		eng.handlePlaybackStall(gen, p.Position())
		waitForLoadError(t, eng)
	}
	mu.Lock()
	defer mu.Unlock()
	if len(seen) != 2 || len(seen[0]) != 0 || !seen[1]["VISIONOS_0_1__nopo"] || seen[1]["VISIONOS"] {
		t.Fatalf("unexpected stall exclusions: %+v", seen)
	}
}

func TestRangeReaderMidStream403RefreshTrickleAndRedirectCache(t *testing.T) {
	t.Run("403_refreshes_preserving_chunks", func(t *testing.T) {
		const chunk, total = 1024 * 1024, 3*1024*1024 + 256*1024
		payload := makeTestPayload(total, 31, 7)
		var mu sync.Mutex
		old01, new01 := 0, 0
		var newLens []int
		srv := newRangeTestServer(t, payload, func(w http.ResponseWriter, r *http.Request, start, end int64, _ bool) bool {
			isOld := strings.Contains(r.URL.Query().Get("gen"), "old")
			mu.Lock()
			if start < 2*chunk {
				if isOld {
					old01++
				} else {
					new01++
				}
			}
			if !isOld {
				newLens = append(newLens, int(end-start+1))
			}
			mu.Unlock()
			if isOld && start >= 2*chunk {
				w.WriteHeader(http.StatusForbidden)
				return true
			}
			return false
		})
		hc := &http.Client{Transport: hostRewriteRoundTripper{targetBase: strings.TrimPrefix(srv.URL, "http://"), rt: http.DefaultTransport}}
		cl := int64(total)
		var refreshes atomic.Int32
		rr, err := newRangeReaderWithOptions(context.Background(), hc, &extraction.ExtractedStream{
			AudioURL: fmt.Sprintf("https://rr1.googlevideo.com/videoplayback?c=VISIONOS&gen=old&itag=140&clen=%d", total), Itag: 140, ContentLengthBytes: &cl, RangeChunkSizeBytes: chunk,
		}, rangeReaderOptions{
			allowURL: ytmusic.IsAllowedMediaURL, bufferWhole: true, expectedItag: 140,
			refreshStream: func(context.Context, error) (*extraction.ExtractedStream, error) {
				refreshes.Add(1)
				return &extraction.ExtractedStream{
					AudioURL: fmt.Sprintf("https://rr2.googlevideo.com/videoplayback?c=ANDROID_VR&gen=new&itag=140&clen=%d", total), Itag: 140, ContentLengthBytes: &cl, RangeChunkSizeBytes: 512 * 1024,
				}, nil
			},
		})
		if err != nil {
			t.Fatalf("newRangeReaderWithOptions: %v", err)
		}
		defer rr.Close()
		waitUntil(t, 5*time.Second, "refreshed buffer", rr.IsFullyBuffered)
		mu.Lock()
		defer mu.Unlock()
		if refreshes.Load() != 1 || old01 != 2 || new01 != 0 {
			t.Fatalf("refresh/chunk reuse mismatch: ref=%d old01=%d new01=%d", refreshes.Load(), old01, new01)
		}
		for _, n := range newLens {
			if n > 512*1024 {
				t.Fatalf("refreshed sub-range %d > 512 KiB", n)
			}
		}
		got := make([]byte, total)
		if n, err := rr.ReadAt(got, 0); err != nil || n != total || !bytes.Equal(got, payload) {
			t.Fatalf("reconstructed bytes mismatch: %d %v", n, err)
		}
	})

	t.Run("slow_trickle_refreshed", func(t *testing.T) {
		const chunk, total = 128 * 1024, 256 * 1024
		payload := makeTestPayload(total, 1, 0)
		srv := newRangeTestServer(t, payload, func(w http.ResponseWriter, r *http.Request, start, end int64, _ bool) bool {
			if r.URL.Query().Get("slow") != "1" || start < chunk {
				return false
			}
			w.Header().Set("Content-Type", "audio/mp4")
			w.Header().Set("Content-Range", fmt.Sprintf("bytes %d-%d/%d", start, end, total))
			w.WriteHeader(http.StatusPartialContent)
			fl, _ := w.(http.Flusher)
			for pos := start; pos <= end; pos += 512 {
				select {
				case <-r.Context().Done():
					return true
				default:
				}
				_, _ = w.Write(payload[pos:min(pos+512, end+1)])
				if fl != nil {
					fl.Flush()
				}
				time.Sleep(40 * time.Millisecond)
			}
			return true
		})
		cl := int64(total)
		var refreshes atomic.Int32
		start := time.Now()
		rr, err := newRangeReaderWithOptions(context.Background(), srv.Client(), &extraction.ExtractedStream{
			AudioURL: srv.URL + "/videoplayback?slow=1", ContentLengthBytes: &cl, RangeChunkSizeBytes: chunk,
		}, rangeReaderOptions{
			allowURL: func(string) bool { return true }, bufferWhole: true, minChunkBytesPerSec: 128 * 1024, trickleGrace: 120 * time.Millisecond,
			refreshStream: func(context.Context, error) (*extraction.ExtractedStream, error) {
				refreshes.Add(1)
				return &extraction.ExtractedStream{AudioURL: srv.URL + "/videoplayback?slow=0", ContentLengthBytes: &cl, RangeChunkSizeBytes: chunk}, nil
			},
		})
		if err != nil {
			t.Fatalf("newRangeReaderWithOptions: %v", err)
		}
		defer rr.Close()
		rr.retryBaseDelay = 20 * time.Millisecond
		waitUntil(t, 4*time.Second, "trickle recovery", rr.IsFullyBuffered)
		if refreshes.Load() != 1 || time.Since(start) >= 3*time.Second {
			t.Fatalf("trickle refresh mismatch: refreshes=%d elapsed=%v", refreshes.Load(), time.Since(start))
		}
	})

	t.Run("googlevideo_no_redirect_cache", func(t *testing.T) {
		const chunk, total = 128 * 1024, 256 * 1024
		var mu sync.Mutex
		var paths []string
		srv := newRangeTestServer(t, make([]byte, total), func(w http.ResponseWriter, r *http.Request, _, _ int64, _ bool) bool {
			mu.Lock()
			paths = append(paths, r.URL.RequestURI())
			mu.Unlock()
			if r.URL.Path == "/videoplayback" && r.URL.Query().Get("cdn") != "hop" {
				w.Header().Set("Location", "/videoplayback?cdn=hop")
				w.WriteHeader(http.StatusFound)
				return true
			}
			return false
		})
		cl := int64(total)
		hc := &http.Client{Transport: hostRewriteRoundTripper{targetBase: strings.TrimPrefix(srv.URL, "http://"), rt: http.DefaultTransport}}
		check := func(client *http.Client, rawURL string, allow func(string) bool, wantBase int) {
			mu.Lock()
			paths = nil
			mu.Unlock()
			rr, err := newRangeReaderWithOptions(context.Background(), client, &extraction.ExtractedStream{AudioURL: rawURL, ContentLengthBytes: &cl, RangeChunkSizeBytes: chunk}, rangeReaderOptions{allowURL: allow, bufferWhole: true})
			if err != nil {
				t.Fatalf("newRangeReaderWithOptions: %v", err)
			}
			defer rr.Close()
			waitUntil(t, 3*time.Second, "redirect buffer", rr.IsFullyBuffered)
			mu.Lock()
			defer mu.Unlock()
			baseHits := 0
			for _, p := range paths {
				if !strings.Contains(p, "cdn=hop") {
					baseHits++
				}
			}
			if baseHits != wantBase {
				t.Fatalf("%s baseHits=%d, want %d", rawURL, baseHits, wantBase)
			}
		}
		check(hc, fmt.Sprintf("https://rr1.googlevideo.com/videoplayback?c=VISIONOS&clen=%d", total), ytmusic.IsAllowedMediaURL, 2)
		check(srv.Client(), srv.URL+"/videoplayback", func(string) bool { return true }, 1)
	})
}

func TestRangeReaderProgressiveChunk0AndStartupAdoption(t *testing.T) {
	const chunk, total, headBytes = 512 * 1024, 1024 * 1024, 64 * 1024
	payload := makeTestPayload(total, 37, 13)
	cl := int64(total)

	t.Run("starts_before_complete", func(t *testing.T) {
		release := make(chan struct{})
		srv := newRangeTestServer(t, payload, func(w http.ResponseWriter, r *http.Request, start, end int64, _ bool) bool {
			if start == 0 && end >= headBytes {
				w.Header().Set("Content-Type", "audio/mp4")
				w.Header().Set("Content-Range", fmt.Sprintf("bytes %d-%d/%d", start, end, total))
				w.WriteHeader(http.StatusPartialContent)
				_, _ = w.Write(payload[:headBytes])
				if fl, ok := w.(http.Flusher); ok {
					fl.Flush()
				}
				select {
				case <-release:
				case <-r.Context().Done():
					return true
				}
				_, _ = w.Write(payload[headBytes : end+1])
				return true
			}
			return false
		})
		start := time.Now()
		rr, err := newRangeReaderWithOptions(context.Background(), srv.Client(), &extraction.ExtractedStream{AudioURL: srv.URL + "/videoplayback", ContentLengthBytes: &cl, RangeChunkSizeBytes: chunk}, rangeReaderOptions{allowURL: func(string) bool { return true }, bufferWhole: true})
		if err != nil {
			close(release)
			t.Fatalf("newRangeReaderWithOptions: %v", err)
		}
		defer rr.Close()
		if time.Since(start) >= 300*time.Millisecond {
			close(release)
			t.Fatalf("progressive startup too slow: %v", time.Since(start))
		}
		savedCh := make(chan []byte, 1)
		rr.EnableSaveOnComplete(func(r io.Reader, size int64) {
			d, _ := io.ReadAll(r)
			if size == total {
				savedCh <- d
			}
		})
		head := make([]byte, headBytes)
		if n, err := rr.ReadAt(head, 0); err != nil || n != headBytes || !bytes.Equal(head, payload[:headBytes]) {
			close(release)
			t.Fatalf("head read failed: %d %v", n, err)
		}
		restCh := make(chan error, 1)
		go func() {
			buf := make([]byte, chunk-headBytes)
			_, rErr := rr.ReadAt(buf, headBytes)
			if rErr == nil && !bytes.Equal(buf, payload[headBytes:chunk]) {
				rErr = errors.New("remainder mismatch")
			}
			restCh <- rErr
		}()
		time.Sleep(30 * time.Millisecond)
		close(release)
		select {
		case err := <-restCh:
			if err != nil {
				t.Fatalf("remainder: %v", err)
			}
		case <-time.After(3 * time.Second):
			t.Fatal("remainder timeout")
		}
		select {
		case saved := <-savedCh:
			if !bytes.Equal(saved, payload) || !rr.IsFullyBuffered() {
				t.Fatal("saved mismatch")
			}
		case <-time.After(3 * time.Second):
			t.Fatal("save timeout")
		}
	})

	t.Run("cancel_unblocks_reader", func(t *testing.T) {
		srv := newRangeTestServer(t, payload, func(w http.ResponseWriter, r *http.Request, start, end int64, _ bool) bool {
			if start == 0 {
				w.Header().Set("Content-Type", "audio/mp4")
				w.Header().Set("Content-Range", fmt.Sprintf("bytes %d-%d/%d", start, end, total))
				w.WriteHeader(http.StatusPartialContent)
				_, _ = w.Write(payload[:headBytes])
				if fl, ok := w.(http.Flusher); ok {
					fl.Flush()
				}
				<-r.Context().Done()
				return true
			}
			return false
		})
		rr, err := newRangeReaderWithOptions(context.Background(), srv.Client(), &extraction.ExtractedStream{AudioURL: srv.URL + "/videoplayback", ContentLengthBytes: &cl, RangeChunkSizeBytes: chunk}, rangeReaderOptions{allowURL: func(string) bool { return true }, bufferWhole: true})
		if err != nil {
			t.Fatalf("newRangeReaderWithOptions: %v", err)
		}
		errCh := make(chan error, 1)
		go func() { _, rErr := rr.ReadAt(make([]byte, 4096), headBytes); errCh <- rErr }()
		time.Sleep(30 * time.Millisecond)
		start := time.Now()
		rr.Cancel()
		select {
		case got := <-errCh:
			if !errors.Is(got, io.ErrClosedPipe) || time.Since(start) >= 500*time.Millisecond {
				t.Fatalf("Cancel err=%v elapsed=%v", got, time.Since(start))
			}
		case <-time.After(2 * time.Second):
			t.Fatal("Cancel timed out")
		}
		_ = rr.Close()
	})

	t.Run("startup_chunk_206_adoption", func(t *testing.T) {
		var chunk0Hits atomic.Int32
		srv := newRangeTestServer(t, payload, func(_ http.ResponseWriter, _ *http.Request, start, _ int64, _ bool) bool {
			if start == 0 {
				chunk0Hits.Add(1)
			}
			return false
		})
		_, scCancel := context.WithCancel(context.Background())
		pr, pw := io.Pipe()
		go func() { _, _ = pw.Write(payload[headBytes:chunk]); _ = pw.Close() }()
		sc := &ytmusic.StartupChunk{
			AudioURL: srv.URL + "/videoplayback", StatusCode: http.StatusPartialContent,
			Header:    http.Header{"Content-Type": {"audio/mp4"}, "Content-Range": {fmt.Sprintf("bytes 0-%d/%d", chunk-1, total)}},
			ChunkSize: chunk, Head: slices.Clone(payload[:headBytes]), Body: pr, Cancel: scCancel,
		}
		rr, err := newRangeReaderWithOptions(context.Background(), srv.Client(), &extraction.ExtractedStream{AudioURL: sc.AudioURL, ContentLengthBytes: &cl, RangeChunkSizeBytes: chunk}, rangeReaderOptions{allowURL: func(string) bool { return true }, bufferWhole: true, startupChunk: sc})
		if err != nil {
			t.Fatalf("newRangeReaderWithOptions: %v", err)
		}
		defer rr.Close()
		waitUntil(t, 3*time.Second, "adopted 206 buffer", rr.IsFullyBuffered)
		got := make([]byte, total)
		if chunk0Hits.Load() != 0 {
			t.Fatalf("extra chunk 0 GETs: %d", chunk0Hits.Load())
		}
		if n, err := rr.ReadAt(got, 0); err != nil || n != total || !bytes.Equal(got, payload) {
			t.Fatalf("adopted bytes mismatch: %d %v", n, err)
		}
	})

	t.Run("startup_chunk_200_adoption", func(t *testing.T) {
		p := []byte("prefix-bytes-and-streaming-remainder")
		_, scCancel := context.WithCancel(context.Background())
		sc := &ytmusic.StartupChunk{
			AudioURL: "https://rr1.googlevideo.com/videoplayback?c=VISIONOS", StatusCode: http.StatusOK,
			Header:    http.Header{"Content-Type": {"audio/mp4"}, "Content-Length": {strconv.Itoa(len(p))}},
			ChunkSize: chunk, Head: slices.Clone(p[:13]), Body: io.NopCloser(bytes.NewReader(p[13:])), Cancel: scCancel,
		}
		rr, err := newRangeReaderWithOptions(context.Background(), http.DefaultClient, &extraction.ExtractedStream{AudioURL: sc.AudioURL, RangeChunkSizeBytes: chunk}, rangeReaderOptions{allowURL: ytmusic.IsAllowedMediaURL, bufferWhole: true, startupChunk: sc})
		if err != nil {
			t.Fatalf("newRangeReaderWithOptions 200: %v", err)
		}
		defer rr.Close()
		if got, err := io.ReadAll(rr); err != nil || !bytes.Equal(got, p) {
			t.Fatalf("200 adopted body = (%q, %v)", got, err)
		}
	})
}
