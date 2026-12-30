package player

import (
	"encoding/binary"
	"io"
	"math"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/egoist/mygo/native"

	"takt/internal/domain"
	"takt/modules/androidaudio"
)

func TestPackFloat32ToPCM(t *testing.T) {
	t.Run("pcm16 bit-exact round trip", func(t *testing.T) {
		want := []int16{-32768, -12345, -1, 0, 1, 12345, 32767, -20000}
		src := make([]float32, len(want))
		for i, v := range want {
			src[i] = float32(v) / 32768.0
		}
		dst := make([]byte, len(want)*2)
		n := packFloat32ToPCM(dst, src, androidaudio.FormatPCM16, 2, 2)
		if n != len(dst) {
			t.Fatalf("wrote %d bytes, want %d", n, len(dst))
		}
		for i, w := range want {
			got := int16(binary.LittleEndian.Uint16(dst[i*2:]))
			if got != w {
				t.Fatalf("sample %d: got %d, want %d", i, got, w)
			}
		}
	})

	t.Run("pcm24 bit-exact round trip", func(t *testing.T) {
		want := []int32{-8388608, -1234567, -1, 0, 1, 1234567, 8388607, -4000000}
		src := make([]float32, len(want))
		for i, v := range want {
			src[i] = float32(float64(v) / 8388608.0)
		}
		dst := make([]byte, len(want)*3)
		n := packFloat32ToPCM(dst, src, androidaudio.FormatPCM24, 2, 2)
		if n != len(dst) {
			t.Fatalf("wrote %d bytes, want %d", n, len(dst))
		}
		for i, w := range want {
			b0 := int32(dst[i*3])
			b1 := int32(dst[i*3+1])
			b2 := int32(int8(dst[i*3+2]))
			got := b0 | (b1 << 8) | (b2 << 16)
			if got != w {
				t.Fatalf("sample %d: got %d, want %d", i, got, w)
			}
		}
	})

	t.Run("pcm32 and float32 with nan/clipping", func(t *testing.T) {
		src := []float32{float32(math.NaN()), float32(math.Inf(1)), -2.0, 2.0}
		dst32 := make([]byte, len(src)*4)
		packFloat32ToPCM(dst32, src, androidaudio.FormatPCM32, 2, 2)
		if got := int32(binary.LittleEndian.Uint32(dst32[0:])); got != 0 {
			t.Fatalf("NaN pcm32 = %d, want 0", got)
		}
		if got := int32(binary.LittleEndian.Uint32(dst32[4:])); got != 0 {
			t.Fatalf("Inf pcm32 = %d, want 0", got)
		}
		if got := int32(binary.LittleEndian.Uint32(dst32[8:])); got != -2147483648 {
			t.Fatalf("-2.0 pcm32 = %d, want min int32", got)
		}
		if got := int32(binary.LittleEndian.Uint32(dst32[12:])); got != 2147483647 {
			t.Fatalf("+2.0 pcm32 = %d, want max int32", got)
		}

		dstF := make([]byte, len(src)*4)
		packFloat32ToPCM(dstF, src, androidaudio.FormatFloat32, 2, 2)
		if got := math.Float32frombits(binary.LittleEndian.Uint32(dstF[0:])); got != 0 {
			t.Fatalf("NaN float32 = %v, want 0", got)
		}
		if got := math.Float32frombits(binary.LittleEndian.Uint32(dstF[8:])); got != -1 {
			t.Fatalf("-2.0 float32 = %v, want -1", got)
		}
		if got := math.Float32frombits(binary.LittleEndian.Uint32(dstF[12:])); got != 1 {
			t.Fatalf("+2.0 float32 = %v, want 1", got)
		}
	})

	t.Run("mono duplicated to stereo", func(t *testing.T) {
		src := []float32{0.5, -0.5}
		dst := make([]byte, 8)
		n := packFloat32ToPCM(dst, src, androidaudio.FormatPCM16, 1, 2)
		if n != 8 {
			t.Fatalf("wrote %d bytes, want 8", n)
		}
		if binary.LittleEndian.Uint16(dst[0:]) != binary.LittleEndian.Uint16(dst[2:]) {
			t.Fatal("left and right should match for mono->stereo")
		}
	})
}

type fakeAndroidEngine struct {
	mu          sync.Mutex
	prefs       androidaudio.Preferences
	devices     []androidaudio.OutputDevice
	status      androidaudio.OutputStatus
	openCount   int
	streams     []*fakeAndroidStream
	onOpen      func(cfg androidaudio.StreamConfig, idx int) *fakeAndroidStream
	devWatchers    []func([]androidaudio.OutputDevice)
	stWatchers     []func(androidaudio.OutputStatus)
	taskRmWatchers []func()
}

func (f *fakeAndroidEngine) ListOutputs() []androidaudio.OutputDevice {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]androidaudio.OutputDevice(nil), f.devices...)
}

func (f *fakeAndroidEngine) WatchDevices(cb func([]androidaudio.OutputDevice)) io.Closer {
	f.mu.Lock()
	f.devWatchers = append(f.devWatchers, cb)
	devs := append([]androidaudio.OutputDevice(nil), f.devices...)
	f.mu.Unlock()
	cb(devs)
	return noopCloser{}
}

func (f *fakeAndroidEngine) SetPreferences(prefs androidaudio.Preferences) {
	f.mu.Lock()
	f.prefs = prefs
	f.mu.Unlock()
}

func (f *fakeAndroidEngine) Status() androidaudio.OutputStatus {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.status
}

func (f *fakeAndroidEngine) WatchStatus(cb func(androidaudio.OutputStatus)) io.Closer {
	f.mu.Lock()
	f.stWatchers = append(f.stWatchers, cb)
	st := f.status
	f.mu.Unlock()
	cb(st)
	return noopCloser{}
}

func (f *fakeAndroidEngine) WatchTaskRemoved(cb func()) io.Closer {
	f.mu.Lock()
	f.taskRmWatchers = append(f.taskRmWatchers, cb)
	f.mu.Unlock()
	return noopCloser{}
}

func (f *fakeAndroidEngine) triggerTaskRemoved() {
	f.mu.Lock()
	ws := append([]func(){}, f.taskRmWatchers...)
	f.mu.Unlock()
	for _, w := range ws {
		w()
	}
}

func (f *fakeAndroidEngine) OpenStream(cfg androidaudio.StreamConfig) (androidaudio.Stream, error) {
	f.mu.Lock()
	idx := f.openCount
	f.openCount++
	onOpen := f.onOpen
	f.mu.Unlock()
	var s *fakeAndroidStream
	if onOpen != nil {
		s = onOpen(cfg, idx)
	} else {
		s = newFakeAndroidStream(cfg, false, androidaudio.FormatPCM16)
	}
	f.mu.Lock()
	f.streams = append(f.streams, s)
	f.status = s.Status()
	f.mu.Unlock()
	return s, nil
}

type noopCloser struct{}

func (noopCloser) Close() error { return nil }

type fakeAndroidStream struct {
	mu           sync.Mutex
	status       androidaudio.OutputStatus
	playedFrames atomic.Int64
	writtenBytes []byte
	flushes      int
	closes       int
	volume       float32
	volCalls     int
	prefDevCalls []int32
	blockWrite   chan struct{}
	disconnectAt int
	writes       int
	zeroWrites   int
	playCalls    atomic.Int32
	playedBefore atomic.Bool
	stopped      atomic.Bool
	paused       atomic.Bool
}

func newFakeAndroidStream(cfg androidaudio.StreamConfig, bitPerfect bool, fmt androidaudio.SampleFormat) *fakeAndroidStream {
	transport := androidaudio.TransportAudioTrack
	depth := int32(16)
	if fmt == androidaudio.FormatPCM24 {
		depth = 24
	} else if fmt == androidaudio.FormatPCM32 || fmt == androidaudio.FormatFloat32 {
		depth = 32
	}
	if bitPerfect {
		transport = androidaudio.TransportBitPerfectUSB
	}
	return &fakeAndroidStream{
		volume: 1.0,
		status: androidaudio.OutputStatus{
			Active:           true,
			DeviceID:         1,
			DeviceName:       "Phone Speaker",
			DeviceKind:       androidaudio.DevicePhone,
			Transport:        transport,
			OutputFormat:     fmt,
			OutputSampleRate: cfg.SampleRate,
			OutputBitDepth:   depth,
			SourceSampleRate: cfg.SampleRate,
			SourceBitDepth:   cfg.SourceBits,
			BitPerfect:       bitPerfect,
			DirectPath:       bitPerfect,
			DSPBypassed:      bitPerfect,
		},
		disconnectAt: -1,
	}
}

func (s *fakeAndroidStream) Write(buf *native.Buffer, byteCount int32) (int32, error) {
	if s.blockWrite != nil {
		<-s.blockWrite
		return 0, nil
	}
	s.mu.Lock()
	if s.writes == 0 && s.playCalls.Load() > 0 {
		s.playedBefore.Store(true)
	}
	s.writes++
	if s.disconnectAt >= 0 && s.writes == s.disconnectAt {
		s.mu.Unlock()
		return 0, androidaudio.ErrDisconnected
	}
	if s.zeroWrites > 0 {
		s.zeroWrites--
		s.mu.Unlock()
		return 0, nil
	}
	data := make([]byte, byteCount)
	copy(data, buf.Bytes()[:byteCount])
	s.writtenBytes = append(s.writtenBytes, data...)
	frameBytes := int64(2 * bytesPerSampleForFormat(s.status.OutputFormat))
	s.mu.Unlock()
	s.playedFrames.Add(int64(byteCount) / frameBytes)
	return byteCount, nil
}

func (s *fakeAndroidStream) Play() error {
	s.playCalls.Add(1)
	s.stopped.Store(false)
	s.paused.Store(false)
	return nil
}

func (s *fakeAndroidStream) Pause() error {
	s.paused.Store(true)
	return nil
}

func (s *fakeAndroidStream) Flush() error {
	s.mu.Lock()
	s.flushes++
	s.mu.Unlock()
	s.playedFrames.Store(0)
	return nil
}

func (s *fakeAndroidStream) Stop() error {
	s.stopped.Store(true)
	if s.blockWrite != nil {
		select {
		case <-s.blockWrite:
		default:
			close(s.blockWrite)
		}
	}
	return nil
}

func (s *fakeAndroidStream) SetVolume(gain float32) error {
	s.mu.Lock()
	s.volCalls++
	s.volume = gain
	s.mu.Unlock()
	return nil
}

func (s *fakeAndroidStream) PlayedFrames() int64 { return s.playedFrames.Load() }

func (s *fakeAndroidStream) SetPreferredDevice(deviceID int32) error {
	s.mu.Lock()
	s.prefDevCalls = append(s.prefDevCalls, deviceID)
	s.mu.Unlock()
	return nil
}

func (s *fakeAndroidStream) Status() androidaudio.OutputStatus {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.status
}

func (s *fakeAndroidStream) Close() error {
	s.mu.Lock()
	s.closes++
	s.status.Active = false
	s.mu.Unlock()
	return nil
}

type fakePCMDecoder struct {
	mu     sync.Mutex
	rate   int
	ch     int
	total  int64
	pos    int64
	sample float32
	seeks  []int64
	closed bool
}

func (d *fakePCMDecoder) SampleRate() int { return d.rate }
func (d *fakePCMDecoder) Channels() int   { return d.ch }
func (d *fakePCMDecoder) Len() int64      { return d.total }
func (d *fakePCMDecoder) Read(buf []float32) (int, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.pos >= d.total {
		return 0, io.EOF
	}
	frames := min(len(buf)/d.ch, int(d.total-d.pos))
	for i := range frames * d.ch {
		buf[i] = d.sample
	}
	d.pos += int64(frames)
	if d.pos >= d.total {
		return frames * d.ch, io.EOF
	}
	return frames * d.ch, nil
}
func (d *fakePCMDecoder) SetPosition(frame int64) error {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.seeks = append(d.seeks, frame)
	d.pos = max(0, min(frame, d.total))
	return nil
}
func (d *fakePCMDecoder) Close() error {
	d.mu.Lock()
	d.closed = true
	d.mu.Unlock()
	return nil
}

func TestAndroidPlayerLifecycleAndEnd(t *testing.T) {
	eng := &fakeAndroidEngine{}
	dec := &fakePCMDecoder{rate: 48000, ch: 2, total: 4800, sample: 0.25}
	dsp := newDSPController(nil)

	p, err := newAndroidPlayer(eng, dec, streamProbe{sampleRateHz: 48000, bitDepth: 16, channels: 2}, true, dsp, nil)
	if err != nil {
		t.Fatalf("newAndroidPlayer: %v", err)
	}
	ended := make(chan struct{}, 1)
	p.OnEnd(func() { ended <- struct{}{} })

	p.Play()
	select {
	case <-ended:
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for OnEnd")
	}

	if p.Playing() {
		t.Fatal("expected Playing=false after EOF")
	}
	if got := p.Position(); got != 100*time.Millisecond {
		t.Fatalf("Position() = %v, want 100ms", got)
	}

	p.Seek(50 * time.Millisecond)
	p.Close()
	if !dec.closed {
		t.Fatal("expected decoder to be closed")
	}
}

func TestAndroidPlayerBitPerfectBypassesDSPAndVolume(t *testing.T) {
	eng := &fakeAndroidEngine{
		onOpen: func(cfg androidaudio.StreamConfig, _ int) *fakeAndroidStream {
			return newFakeAndroidStream(cfg, true, androidaudio.FormatPCM24)
		},
	}
	dsp := newDSPController(nil)
	eq := domain.EqualizerSettings{Mode: domain.EqualizerModeManual}
	eq.Bands[0] = 9.0
	dsp.Update(eq, true, -14, "track-1", &trackLoudness{measuredLUFS: -8})

	raw := &fakePCMDecoder{rate: 48000, ch: 2, total: 2048, sample: 0.5}
	dec := newDSPAudioDecoder(raw, dsp)

	p, err := newAndroidPlayer(eng, dec, streamProbe{sampleRateHz: 48000, bitDepth: 24, channels: 2}, true, dsp, nil)
	if err != nil {
		t.Fatalf("newAndroidPlayer: %v", err)
	}
	if !dsp.BitPerfectBypass() {
		t.Fatal("expected DSP bit-perfect bypass to be enabled")
	}
	p.SetVolume(0.2)
	eng.mu.Lock()
	st := eng.streams[0]
	eng.mu.Unlock()
	if st.volCalls != 0 {
		t.Fatalf("expected volume to be bypassed in bit-perfect mode, got %d calls", st.volCalls)
	}

	ended := make(chan struct{}, 1)
	p.OnEnd(func() { ended <- struct{}{} })
	p.Play()
	select {
	case <-ended:
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for bit-perfect track end")
	}

	st.mu.Lock()
	b := append([]byte(nil), st.writtenBytes...)
	st.mu.Unlock()
	if len(b) < 3 {
		t.Fatalf("expected PCM24 output bytes, got %d", len(b))
	}
	got := int32(b[0]) | (int32(b[1]) << 8) | (int32(int8(b[2])) << 16)
	want := int32(0.5 * 8388608.0)
	if got != want {
		t.Fatalf("bit-perfect sample was modified by DSP: got %d, want %d", got, want)
	}

	p.Close()
	if dsp.BitPerfectBypass() {
		t.Fatal("expected DSP bypass cleared on Close")
	}
}

func TestAndroidPlayerCloseUnblocksWrite(t *testing.T) {
	blk := make(chan struct{})
	eng := &fakeAndroidEngine{
		onOpen: func(cfg androidaudio.StreamConfig, _ int) *fakeAndroidStream {
			s := newFakeAndroidStream(cfg, false, androidaudio.FormatPCM16)
			s.blockWrite = blk
			return s
		},
	}
	dec := &fakePCMDecoder{rate: 48000, ch: 2, total: 48000, sample: 0.1}
	p, err := newAndroidPlayer(eng, dec, streamProbe{sampleRateHz: 48000, bitDepth: 16, channels: 2}, false, nil, nil)
	if err != nil {
		t.Fatalf("newAndroidPlayer: %v", err)
	}
	p.Play()
	time.Sleep(30 * time.Millisecond)

	done := make(chan struct{})
	go func() {
		p.Close()
		close(done)
	}()
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("Close deadlocked on blocked Write")
	}
}

func TestAndroidPlayerDisconnectReopensAndPrefs(t *testing.T) {
	eng := &fakeAndroidEngine{
		devices: []androidaudio.OutputDevice{{ID: 7, Name: "USB DAC", Kind: androidaudio.DeviceUSB}},
		onOpen: func(cfg androidaudio.StreamConfig, idx int) *fakeAndroidStream {
			s := newFakeAndroidStream(cfg, false, androidaudio.FormatPCM16)
			if idx == 0 {
				s.disconnectAt = 1
			}
			return s
		},
	}
	mgr := newAndroidOutputManagerWithEngine(eng, nil, nil)
	defer mgr.Close()

	dec := &fakePCMDecoder{rate: 48000, ch: 2, total: 4096, sample: 0.2}
	p, err := mgr.OpenPlayer(dec, streamProbe{sampleRateHz: 48000, bitDepth: 16, channels: 2}, true, nil)
	if err != nil {
		t.Fatalf("OpenPlayer: %v", err)
	}
	defer func() {
		mgr.ClearActive(p)
		p.Close()
	}()

	ended := make(chan struct{}, 1)
	p.OnEnd(func() { ended <- struct{}{} })
	p.Play()
	select {
	case <-ended:
	case <-time.After(3 * time.Second):
		t.Fatal("timed out waiting for reopen + EOF")
	}
	eng.mu.Lock()
	opens := eng.openCount
	eng.mu.Unlock()
	if opens < 2 {
		t.Fatalf("expected stream reopen after disconnect, got %d opens", opens)
	}

	mgr.SetPreferences(domain.AudioOutputPrefs{
		PreferredDeviceID: 7,
		BitPerfectMode:    domain.BitPerfectModeOff,
		PrecisionMode:     domain.PrecisionModeAuto,
	})
	deadline := time.Now().Add(time.Second)
	for time.Now().Before(deadline) {
		eng.mu.Lock()
		last := eng.streams[len(eng.streams)-1]
		last.mu.Lock()
		calls := append([]int32(nil), last.prefDevCalls...)
		last.mu.Unlock()
		eng.mu.Unlock()
		if len(calls) > 0 && calls[0] == 7 {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatal("expected live SetPreferredDevice(7) call")
}

func TestAndroidTaskRemovedStopsPlayback(t *testing.T) {
	eng := &fakeAndroidEngine{
		status: androidaudio.OutputStatus{
			Active:           true,
			OutputFormat:     androidaudio.FormatPCM16,
			OutputSampleRate: 48000,
			OutputBitDepth:   16,
		},
	}
	e := NewEngine(nil, nil, domain.LibrarySnapshot{})
	defer e.Close()
	mgr := newAndroidOutputManagerWithEngine(eng, e.emit, e.StopForAppClose)
	defer mgr.Close()

	dec := &fakePCMDecoder{rate: 48000, ch: 2, total: 48000 * 10, sample: 0.1}
	p, err := mgr.OpenPlayer(dec, streamProbe{sampleRateHz: 48000, channels: 2, bitDepth: 16}, false, e.dsp)
	if err != nil {
		t.Fatalf("OpenPlayer failed: %v", err)
	}
	e.mu.Lock()
	e.activePlayer = p
	e.activeTrack = domain.Track{ID: "vid1", Title: "Song"}
	e.buffering = true
	e.mu.Unlock()

	p.Play()
	if !p.Playing() {
		t.Fatal("expected player to be playing")
	}

	eng.triggerTaskRemoved()

	if p.Playing() {
		t.Fatal("expected player to pause on task removal")
	}
	e.mu.Lock()
	buffering := e.buffering
	npClear := e.npClear
	e.mu.Unlock()
	if buffering {
		t.Fatal("expected buffering to be cancelled on task removal")
	}
	if !npClear {
		t.Fatal("expected npClear to be set on task removal")
	}

	e.Play()
	if !p.Playing() {
		t.Fatal("expected player to resume on Play after reopen")
	}
	e.mu.Lock()
	npClear = e.npClear
	e.mu.Unlock()
	if npClear {
		t.Fatal("expected npClear to reset after Play")
	}
}

func TestAndroidPlayerWriteZeroDoesNotDropFramesOrSkipToEOF(t *testing.T) {
	const totalFrames = 4096
	const frameBytes = 2 * 2 // stereo PCM16
	eng := &fakeAndroidEngine{
		onOpen: func(cfg androidaudio.StreamConfig, _ int) *fakeAndroidStream {
			s := newFakeAndroidStream(cfg, false, androidaudio.FormatPCM16)
			s.zeroWrites = 4
			return s
		},
	}
	dec := &fakePCMDecoder{rate: 48000, ch: 2, total: totalFrames, sample: 0.25}
	p, err := newAndroidPlayer(eng, dec, streamProbe{sampleRateHz: 48000, bitDepth: 16, channels: 2}, false, nil, nil)
	if err != nil {
		t.Fatalf("newAndroidPlayer: %v", err)
	}
	defer p.Close()

	ended := make(chan struct{}, 1)
	p.OnEnd(func() { ended <- struct{}{} })
	p.Play()

	select {
	case <-ended:
	case <-time.After(3 * time.Second):
		t.Fatal("timed out waiting for track end after transient zero writes")
	}
	if p.Err() != nil {
		t.Fatalf("unexpected player error: %v", p.Err())
	}
	eng.mu.Lock()
	st := eng.streams[0]
	eng.mu.Unlock()
	st.mu.Lock()
	gotBytes := len(st.writtenBytes)
	st.mu.Unlock()
	if !st.playedBefore.Load() {
		t.Fatal("expected st.Play() to complete before the first st.Write()")
	}
	if wantBytes := totalFrames * frameBytes; gotBytes != wantBytes {
		t.Fatalf("writtenBytes = %d, want %d (frames were dropped on zero write)", gotBytes, wantBytes)
	}
}

type stallingPCMDecoder struct {
	mu          sync.Mutex
	rate        int
	ch          int
	total       int64
	pos         int64
	stallAtCall int
	calls       int
	stallDelay  time.Duration
}

func (d *stallingPCMDecoder) SampleRate() int { return d.rate }
func (d *stallingPCMDecoder) Channels() int   { return d.ch }
func (d *stallingPCMDecoder) Len() int64      { return d.total }
func (d *stallingPCMDecoder) Read(buf []float32) (int, error) {
	d.mu.Lock()
	d.calls++
	shouldStall := d.calls == d.stallAtCall
	delay := d.stallDelay
	d.mu.Unlock()
	if shouldStall {
		time.Sleep(delay)
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.pos >= d.total {
		return 0, io.EOF
	}
	frames := min(len(buf)/d.ch, int(d.total-d.pos))
	for i := range frames * d.ch {
		buf[i] = 0.25
	}
	d.pos += int64(frames)
	if d.pos >= d.total {
		return frames * d.ch, io.EOF
	}
	return frames * d.ch, nil
}
func (d *stallingPCMDecoder) SetPosition(frame int64) error {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.pos = max(0, min(frame, d.total))
	return nil
}
func (d *stallingPCMDecoder) Close() error { return nil }

type pacedAndroidStream struct {
	*fakeAndroidStream
	writeDelay time.Duration
	lastWrite  time.Time
	maxGap     time.Duration
}

func (s *pacedAndroidStream) Write(buf *native.Buffer, byteCount int32) (int32, error) {
	now := time.Now()
	s.mu.Lock()
	if !s.lastWrite.IsZero() {
		if gap := now.Sub(s.lastWrite); gap > s.maxGap {
			s.maxGap = gap
		}
	}
	s.lastWrite = now
	s.mu.Unlock()
	time.Sleep(s.writeDelay)
	return s.fakeAndroidStream.Write(buf, byteCount)
}

func TestAndroidPlayerDecodeAheadSurvivesBriefDecoderStall(t *testing.T) {
	const totalChunks = 10
	const totalFrames = totalChunks * androidChunkFrames
	var paced *pacedAndroidStream
	eng := &fakeAndroidEngine{
		onOpen: func(cfg androidaudio.StreamConfig, _ int) *fakeAndroidStream {
			base := newFakeAndroidStream(cfg, false, androidaudio.FormatPCM16)
			paced = &pacedAndroidStream{fakeAndroidStream: base, writeDelay: 25 * time.Millisecond}
			return base
		},
	}
	// Replace OpenStream via a wrapper so pacedAndroidStream intercepts Write.
	wrapped := &pacedAndroidEngine{fakeAndroidEngine: eng, writeDelay: 25 * time.Millisecond}
	dec := &stallingPCMDecoder{
		rate:        48000,
		ch:          2,
		total:       totalFrames,
		stallAtCall: 9,
		stallDelay:  120 * time.Millisecond,
	}
	p, err := newAndroidPlayer(wrapped, dec, streamProbe{sampleRateHz: 48000, bitDepth: 16, channels: 2}, false, nil, nil)
	if err != nil {
		t.Fatalf("newAndroidPlayer: %v", err)
	}
	defer p.Close()

	ended := make(chan struct{}, 1)
	p.OnEnd(func() { ended <- struct{}{} })
	p.Play()
	select {
	case <-ended:
	case <-time.After(3 * time.Second):
		t.Fatal("timed out waiting for track end")
	}
	if p.Err() != nil {
		t.Fatalf("unexpected error: %v", p.Err())
	}
	if got, want := p.Position(), framesToDuration(totalFrames, 48000); got != want {
		t.Fatalf("Position() = %v, want %v", got, want)
	}
	_ = paced
	wrapped.mu.Lock()
	gap := wrapped.stream.maxGap
	wrapped.mu.Unlock()
	if gap >= 100*time.Millisecond {
		t.Fatalf("expected decode-ahead queue to absorb 120ms stall, max write gap was %v", gap)
	}
}

type pacedAndroidEngine struct {
	*fakeAndroidEngine
	writeDelay time.Duration
	stream     *pacedAndroidStream
}

func (e *pacedAndroidEngine) OpenStream(cfg androidaudio.StreamConfig) (androidaudio.Stream, error) {
	base := newFakeAndroidStream(cfg, false, androidaudio.FormatPCM16)
	ps := &pacedAndroidStream{fakeAndroidStream: base, writeDelay: e.writeDelay}
	e.mu.Lock()
	e.stream = ps
	e.streams = append(e.streams, base)
	e.status = base.Status()
	e.mu.Unlock()
	return ps, nil
}
