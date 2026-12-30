package player

import (
	"errors"
	"io"
	"math"
	"slices"
	"sync"
	"time"

	"github.com/egoist/mygo/audio"
	"github.com/egoist/mygo/native"

	"takt/modules/androidaudio"
)

const (
	androidChunkFrames       = 2048
	androidBufBytes          = 64 * 1024
	androidDecodeQueueChunks = 64
)

type decodedPCMChunk struct {
	samples []float32
	err     error
}

type androidEndListener struct {
	id uint64
	fn func()
}

// androidPlayer decodes audio.Decoder frames on a dedicated pump goroutine and
// streams packed little-endian PCM into an androidaudio.Stream using a reused
// zero-copy *native.Buffer.
type androidPlayer struct {
	engine   androidaudio.Engine
	dec      audio.Decoder
	dsp      *dspController
	cfg      androidaudio.StreamConfig
	srcCh    int
	outCh    int
	decLen   int64
	onStatus func(androidaudio.OutputStatus)

	ctrlMu sync.Mutex

	mu            sync.Mutex
	cond          *sync.Cond
	playing       bool
	closed        bool
	volume        float64
	baseFrame     int64
	decodedFrames int64
	pendingSeek   bool
	seekFrame     int64
	reopenNeeded  bool
	prefPending   bool
	prefDeviceID  int32
	atEOF         bool
	decErr        error
	decQueue      []decodedPCMChunk
	decEOF        bool
	decGen        uint64
	decSeekPending bool
	decSeekFrame   int64
	decSeekDone    chan error
	nextEnd       uint64
	onEnd         []androidEndListener

	streamMu sync.RWMutex
	stream   androidaudio.Stream
	status   androidaudio.OutputStatus

	closeCh chan struct{}
	done    chan struct{}
	decDone chan struct{}
}

func newAndroidPlayer(
	engine androidaudio.Engine,
	dec audio.Decoder,
	probe streamProbe,
	lossless bool,
	dsp *dspController,
	onStatus func(androidaudio.OutputStatus),
) (*androidPlayer, error) {
	sr := dec.SampleRate()
	if sr <= 0 {
		sr = probe.sampleRateHz
	}
	if sr <= 0 {
		return nil, errors.New("androidaudio: invalid sample rate")
	}
	srcCh := dec.Channels()
	if srcCh <= 0 {
		srcCh = probe.channels
	}
	if srcCh <= 0 {
		srcCh = 2
	}
	outCh := min(srcCh, 2)
	srcBits := probe.bitDepth
	if srcBits <= 0 {
		if lossless {
			srcBits = 16
		} else {
			srcBits = 16
		}
	}
	cfg := androidaudio.StreamConfig{
		SampleRate: int32(sr),
		Channels:   int32(outCh),
		SourceBits: int32(srcBits),
		Lossless:   lossless,
	}

	st, err := engine.OpenStream(cfg)
	if err != nil {
		return nil, err
	}
	status := st.Status()
	if dsp != nil {
		dsp.SetBitPerfectBypass(status.DSPBypassed)
	}
	if onStatus != nil {
		onStatus(status)
	}

	p := &androidPlayer{
		engine:   engine,
		dec:      dec,
		dsp:      dsp,
		cfg:      cfg,
		srcCh:    srcCh,
		outCh:    outCh,
		decLen:   dec.Len(),
		onStatus: onStatus,
		volume:   1.0,
		stream:   st,
		status:   status,
		closeCh:  make(chan struct{}),
		done:     make(chan struct{}),
		decDone:  make(chan struct{}),
	}
	p.cond = sync.NewCond(&p.mu)
	go p.decodeLoop()
	go p.runLoop()
	return p, nil
}

func (p *androidPlayer) Play() {
	p.ctrlMu.Lock()
	defer p.ctrlMu.Unlock()

	p.mu.Lock()
	if p.closed || p.playing {
		p.mu.Unlock()
		return
	}
	if p.atEOF {
		p.atEOF = false
		p.decErr = nil
		p.pendingSeek = true
		p.seekFrame = 0
		p.baseFrame = 0
		p.decodedFrames = 0
		p.decGen++
		p.decQueue = p.decQueue[:0]
		p.decEOF = false
	}
	p.mu.Unlock()

	p.streamMu.RLock()
	st := p.stream
	if st != nil {
		_ = st.Play()
	}
	p.streamMu.RUnlock()

	p.mu.Lock()
	if !p.closed {
		p.playing = true
		p.cond.Broadcast()
	}
	p.mu.Unlock()
}

func (p *androidPlayer) Pause() {
	p.ctrlMu.Lock()
	defer p.ctrlMu.Unlock()

	p.mu.Lock()
	if p.closed {
		p.mu.Unlock()
		return
	}
	p.playing = false
	p.cond.Broadcast()
	p.mu.Unlock()

	p.streamMu.RLock()
	st := p.stream
	if st != nil {
		_ = st.Pause()
	}
	p.streamMu.RUnlock()
}

func (p *androidPlayer) Stop() {
	p.ctrlMu.Lock()
	defer p.ctrlMu.Unlock()

	p.mu.Lock()
	if p.closed {
		p.mu.Unlock()
		return
	}
	p.playing = false
	p.atEOF = false
	p.decErr = nil
	p.pendingSeek = true
	p.seekFrame = 0
	p.baseFrame = 0
	p.decodedFrames = 0
	p.decGen++
	p.decQueue = p.decQueue[:0]
	p.decEOF = false
	p.cond.Broadcast()
	p.mu.Unlock()

	p.streamMu.RLock()
	st := p.stream
	if st != nil {
		_ = st.Stop()
	}
	p.streamMu.RUnlock()
}

func (p *androidPlayer) Playing() bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.playing && !p.closed
}

func (p *androidPlayer) Seek(t time.Duration) {
	frame := max(int64(math.Round(t.Seconds()*float64(p.cfg.SampleRate))), 0)
	if p.decLen >= 0 {
		frame = min(frame, p.decLen)
	}
	p.mu.Lock()
	if p.closed {
		p.mu.Unlock()
		return
	}
	p.pendingSeek = true
	p.seekFrame = frame
	p.baseFrame = frame
	p.decodedFrames = 0
	p.atEOF = false
	p.decErr = nil
	p.decGen++
	p.decQueue = p.decQueue[:0]
	p.decEOF = false
	p.cond.Broadcast()
	p.mu.Unlock()

	p.streamMu.RLock()
	st := p.stream
	if st != nil {
		_ = st.Flush()
	}
	p.streamMu.RUnlock()
}

func (p *androidPlayer) Position() time.Duration {
	p.mu.Lock()
	base := p.baseFrame
	decoded := p.decodedFrames
	pending := p.pendingSeek
	p.mu.Unlock()

	var played int64
	if !pending {
		p.streamMu.RLock()
		st := p.stream
		if st != nil {
			played = st.PlayedFrames()
		}
		p.streamMu.RUnlock()
		if played < 0 {
			played = 0
		}
		if played > decoded {
			played = decoded
		}
	}
	return framesToDuration(base+played, int(p.cfg.SampleRate))
}

func (p *androidPlayer) Duration() time.Duration {
	if p.decLen < 0 {
		return 0
	}
	return framesToDuration(p.decLen, int(p.cfg.SampleRate))
}

func (p *androidPlayer) SetVolume(v float64) {
	v = max(v, 0)
	if v > 1 {
		v = 1
	}
	p.mu.Lock()
	p.volume = v
	p.mu.Unlock()

	p.streamMu.RLock()
	st := p.stream
	bypass := p.status.DSPBypassed
	if st != nil && !bypass {
		_ = st.SetVolume(float32(v))
	}
	p.streamMu.RUnlock()
}

func (p *androidPlayer) SetPrimary(bool) {}

func (p *androidPlayer) OnEnd(fn func()) func() {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.nextEnd++
	id := p.nextEnd
	p.onEnd = append(p.onEnd, androidEndListener{id: id, fn: fn})
	return func() {
		p.mu.Lock()
		defer p.mu.Unlock()
		p.onEnd = slices.DeleteFunc(slices.Clone(p.onEnd), func(l androidEndListener) bool { return l.id == id })
	}
}

func (p *androidPlayer) Err() error {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.decErr
}

// SetPreferredDevice requests a live route change on the active stream.
func (p *androidPlayer) SetPreferredDevice(deviceID int32) {
	p.mu.Lock()
	if p.closed {
		p.mu.Unlock()
		return
	}
	p.prefPending = true
	p.prefDeviceID = deviceID
	p.cond.Broadcast()
	p.mu.Unlock()
}

// RequestReopen negotiates a new native stream at the current frame (used when
// bit-perfect or precision preferences change mid-track).
func (p *androidPlayer) RequestReopen() {
	p.mu.Lock()
	if p.closed {
		p.mu.Unlock()
		return
	}
	p.reopenNeeded = true
	p.decGen++
	p.decQueue = p.decQueue[:0]
	p.decEOF = false
	p.cond.Broadcast()
	p.mu.Unlock()

	p.streamMu.RLock()
	st := p.stream
	if st != nil {
		_ = st.Pause()
	}
	p.streamMu.RUnlock()
}

// SyncStatus notifies the player when the engine reports a route or mixer change.
func (p *androidPlayer) SyncStatus(next androidaudio.OutputStatus) {
	p.streamMu.Lock()
	changed := p.status.DSPBypassed != next.DSPBypassed
	if next.Active {
		p.status = next
	}
	p.streamMu.Unlock()
	if changed && p.dsp != nil && next.Active {
		p.dsp.SetBitPerfectBypass(next.DSPBypassed)
	}
}

func (p *androidPlayer) Close() {
	p.mu.Lock()
	if p.closed {
		p.mu.Unlock()
		<-p.done
		<-p.decDone
		return
	}
	p.closed = true
	p.playing = false
	close(p.closeCh)
	p.cond.Broadcast()
	p.mu.Unlock()

	// Unblock any in-flight Write before waiting for runLoop to exit.
	p.streamMu.RLock()
	st := p.stream
	if st != nil {
		_ = st.Stop()
	}
	p.streamMu.RUnlock()

	<-p.done
	<-p.decDone

	p.streamMu.Lock()
	old := p.stream
	p.stream = nil
	p.streamMu.Unlock()
	if old != nil {
		_ = old.Close()
	}
	if p.dsp != nil {
		p.dsp.SetBitPerfectBypass(false)
	}
	if c, ok := p.dec.(io.Closer); ok {
		_ = c.Close()
	}
}

func (p *androidPlayer) fireEnd() {
	p.mu.Lock()
	listeners := slices.Clone(p.onEnd)
	p.mu.Unlock()
	for _, l := range listeners {
		if l.fn != nil {
			go l.fn()
		}
	}
}

func (p *androidPlayer) currentPlayedLocked() int64 {
	p.streamMu.RLock()
	st := p.stream
	p.streamMu.RUnlock()
	var played int64
	if st != nil {
		played = st.PlayedFrames()
	}
	if played < 0 {
		played = 0
	}
	if played > p.decodedFrames {
		played = p.decodedFrames
	}
	return p.baseFrame + played
}

func (p *androidPlayer) seekDecoder(frame int64) (error, bool) {
	doneCh := make(chan error, 1)
	p.mu.Lock()
	if p.closed {
		p.mu.Unlock()
		return nil, false
	}
	p.decGen++
	p.decQueue = p.decQueue[:0]
	p.decEOF = false
	p.decSeekPending = true
	p.decSeekFrame = frame
	p.decSeekDone = doneCh
	p.cond.Broadcast()
	p.mu.Unlock()

	select {
	case err := <-doneCh:
		return err, true
	case <-p.closeCh:
		return nil, false
	}
}

func (p *androidPlayer) decodeLoop() {
	defer close(p.decDone)
	for {
		p.mu.Lock()
		for !p.closed && !p.decSeekPending && (!p.playing || p.decEOF || len(p.decQueue) >= androidDecodeQueueChunks) {
			p.cond.Wait()
		}
		if p.closed {
			p.mu.Unlock()
			return
		}
		if p.decSeekPending {
			frame := p.decSeekFrame
			doneCh := p.decSeekDone
			p.decSeekPending = false
			p.decSeekDone = nil
			p.decQueue = p.decQueue[:0]
			p.decEOF = false
			p.mu.Unlock()
			err := p.dec.SetPosition(frame)
			if doneCh != nil {
				doneCh <- err
				close(doneCh)
			}
			p.mu.Lock()
			p.cond.Broadcast()
			p.mu.Unlock()
			continue
		}
		gen := p.decGen
		p.mu.Unlock()

		buf := make([]float32, androidChunkFrames*p.srcCh)
		n, err := p.dec.Read(buf)
		if n > 0 {
			n -= n % p.srcCh
		}

		p.mu.Lock()
		if p.closed {
			p.mu.Unlock()
			return
		}
		if gen == p.decGen && !p.decSeekPending {
			if n > 0 || err != nil {
				p.decQueue = append(p.decQueue, decodedPCMChunk{samples: buf[:n], err: err})
			}
			if err != nil {
				p.decEOF = true
			}
			p.cond.Broadcast()
		}
		p.mu.Unlock()
	}
}

func (p *androidPlayer) reopenStream(resumeFrame int64, resumePlaying bool) bool {
	p.streamMu.Lock()
	old := p.stream
	p.stream = nil
	p.streamMu.Unlock()
	if old != nil {
		_ = old.Close()
	}
	if p.dsp != nil {
		p.dsp.SetBitPerfectBypass(false)
	}

	st, err := p.engine.OpenStream(p.cfg)
	if err != nil {
		p.mu.Lock()
		p.decErr = err
		p.playing = false
		p.mu.Unlock()
		return false
	}
	status := st.Status()
	if p.dsp != nil {
		p.dsp.SetBitPerfectBypass(status.DSPBypassed)
	}
	p.mu.Lock()
	vol := p.volume
	p.baseFrame = resumeFrame
	p.decodedFrames = 0
	p.atEOF = false
	p.mu.Unlock()

	if !status.DSPBypassed {
		_ = st.SetVolume(float32(vol))
	}
	seekErr, ok := p.seekDecoder(resumeFrame)
	if !ok {
		_ = st.Close()
		return false
	}
	if seekErr != nil && resumeFrame > 0 {
		if _, ok := p.seekDecoder(0); !ok {
			_ = st.Close()
			return false
		}
		p.mu.Lock()
		p.baseFrame = 0
		p.mu.Unlock()
	}
	if resumePlaying {
		_ = st.Play()
	}
	p.streamMu.Lock()
	p.stream = st
	p.status = status
	p.streamMu.Unlock()
	if p.onStatus != nil {
		p.onStatus(status)
	}
	return true
}

func (p *androidPlayer) runLoop() {
	defer close(p.done)
	natBuf := native.NewBuffer(androidBufBytes)
	var (
		disconnectRetries int
		pendingBytes      []byte
		pendingFmt        androidaudio.SampleFormat
		pendingReadErr    error
	)

	for {
		p.mu.Lock()
		for !p.closed && !p.playing && !p.pendingSeek && !p.reopenNeeded && !p.prefPending {
			p.cond.Wait()
		}
		if p.closed {
			p.mu.Unlock()
			return
		}
		doPref := p.prefPending
		prefDev := p.prefDeviceID
		p.prefPending = false

		doReopen := p.reopenNeeded
		p.reopenNeeded = false

		doSeek := p.pendingSeek
		seekFrame := p.seekFrame
		p.pendingSeek = false

		playing := p.playing
		p.mu.Unlock()

		if doPref {
			p.streamMu.RLock()
			st := p.stream
			p.streamMu.RUnlock()
			if st != nil {
				err := st.SetPreferredDevice(prefDev)
				if errors.Is(err, androidaudio.ErrDisconnected) {
					doReopen = true
				} else if err == nil {
					nextStatus := st.Status()
					p.SyncStatus(nextStatus)
					if p.onStatus != nil {
						p.onStatus(nextStatus)
					}
				}
			}
		}

		if doReopen {
			pendingBytes = nil
			pendingReadErr = nil
			p.mu.Lock()
			resumeFrame := p.currentPlayedLocked()
			resumePlay := p.playing
			if p.pendingSeek {
				resumeFrame = p.seekFrame
				p.pendingSeek = false
			}
			p.mu.Unlock()
			if !p.reopenStream(resumeFrame, resumePlay) {
				p.fireEnd()
				continue
			}
			disconnectRetries = 0
			continue
		}

		if doSeek {
			pendingBytes = nil
			pendingReadErr = nil
			seekErr, ok := p.seekDecoder(seekFrame)
			if !ok {
				continue
			}
			if seekErr != nil {
				p.mu.Lock()
				p.decErr = seekErr
				p.playing = false
				p.mu.Unlock()
				p.fireEnd()
				continue
			}
			p.streamMu.RLock()
			st := p.stream
			p.streamMu.RUnlock()
			if st != nil {
				_ = st.Flush()
				if playing {
					_ = st.Play()
				}
			}
			continue
		}

		if !playing {
			continue
		}

		p.streamMu.RLock()
		st := p.stream
		format := p.status.OutputFormat
		p.streamMu.RUnlock()
		if st == nil {
			continue
		}

		var (
			writtenBytes int
			readErr      error
		)
		if len(pendingBytes) > 0 && pendingFmt == format {
			writtenBytes = copy(natBuf.Bytes(), pendingBytes)
			readErr = pendingReadErr
			pendingBytes = nil
			pendingReadErr = nil
		} else {
			pendingBytes = nil
			pendingReadErr = nil
			p.mu.Lock()
			for !p.closed && p.playing && !p.pendingSeek && !p.reopenNeeded && !p.prefPending && len(p.decQueue) == 0 {
				p.cond.Wait()
			}
			if p.closed || !p.playing || p.pendingSeek || p.reopenNeeded || p.prefPending || len(p.decQueue) == 0 {
				p.mu.Unlock()
				continue
			}
			item := p.decQueue[0]
			copy(p.decQueue, p.decQueue[1:])
			p.decQueue[len(p.decQueue)-1] = decodedPCMChunk{}
			p.decQueue = p.decQueue[:len(p.decQueue)-1]
			p.cond.Broadcast()
			p.mu.Unlock()
			readErr = item.err
			if len(item.samples) > 0 {
				writtenBytes = packFloat32ToPCM(natBuf.Bytes(), item.samples, format, p.srcCh, p.outCh)
			}
		}
		if writtenBytes > 0 {
			frameBytes := p.outCh * bytesPerSampleForFormat(format)
			offset := 0
			disconnected := false
			writeFailed := false
			pausedWithPending := false
			zeroWrites := 0
			for offset < writtenBytes {
				p.mu.Lock()
				abort := p.closed || !p.playing || p.pendingSeek || p.reopenNeeded
				keepPending := !p.closed && !p.pendingSeek && !p.reopenNeeded
				p.mu.Unlock()
				if abort {
					if keepPending && offset < writtenBytes {
						pendingBytes = append(pendingBytes[:0], natBuf.Bytes()[offset:writtenBytes]...)
						pendingFmt = format
						pendingReadErr = readErr
						pausedWithPending = true
					}
					break
				}
				var chunkBuf *native.Buffer
				var chunkLen int32
				if offset == 0 {
					chunkBuf = natBuf
					chunkLen = int32(writtenBytes)
				} else {
					// Partial write fallback: copy remainder to start of buffer.
					rem := writtenBytes - offset
					copy(natBuf.Bytes()[:rem], natBuf.Bytes()[offset:writtenBytes])
					chunkBuf = natBuf
					chunkLen = int32(rem)
				}
				w, wErr := st.Write(chunkBuf, chunkLen)
				if w > 0 {
					offset += int(w)
					writtenFrames := int64(w) / int64(frameBytes)
					p.mu.Lock()
					if !p.pendingSeek {
						p.decodedFrames += writtenFrames
					}
					p.mu.Unlock()
					disconnectRetries = 0
					zeroWrites = 0
				}
				if wErr != nil {
					if errors.Is(wErr, androidaudio.ErrDisconnected) {
						disconnected = true
						break
					}
					p.mu.Lock()
					abort := p.closed || !p.playing || p.pendingSeek || p.reopenNeeded
					if !abort {
						p.decErr = wErr
						p.playing = false
					}
					p.mu.Unlock()
					if !abort {
						p.fireEnd()
					}
					writeFailed = true
					break
				}
				if w < 0 {
					disconnected = true
					break
				}
				if w == 0 {
					p.mu.Lock()
					abort := p.closed || !p.playing || p.pendingSeek || p.reopenNeeded
					keepPending := !p.closed && !p.pendingSeek && !p.reopenNeeded
					p.mu.Unlock()
					if abort {
						if keepPending && offset < writtenBytes {
							pendingBytes = append(pendingBytes[:0], natBuf.Bytes()[offset:writtenBytes]...)
							pendingFmt = format
							pendingReadErr = readErr
							pausedWithPending = true
						}
						break
					}
					zeroWrites++
					if zeroWrites == 1 || zeroWrites%20 == 0 {
						_ = st.Play()
					}
					if zeroWrites >= 200 {
						disconnected = true
						break
					}
					time.Sleep(15 * time.Millisecond)
				}
			}
			if pausedWithPending || writeFailed {
				continue
			}
			if disconnected {
				if disconnectRetries < 3 {
					disconnectRetries++
					time.Sleep(150 * time.Millisecond)
					p.mu.Lock()
					resumeFrame := p.currentPlayedLocked()
					resumePlay := p.playing
					p.mu.Unlock()
					if p.reopenStream(resumeFrame, resumePlay) {
						continue
					}
				}
				p.mu.Lock()
				p.decErr = androidaudio.ErrDisconnected
				p.playing = false
				p.mu.Unlock()
				p.fireEnd()
				continue
			}
		}

		if readErr != nil {
			if readErr == io.EOF {
				p.drainUntilDone(st)
				p.mu.Lock()
				stillEnding := !p.closed && p.playing && !p.pendingSeek && !p.reopenNeeded
				if stillEnding {
					p.playing = false
					p.atEOF = true
				}
				p.mu.Unlock()
				if stillEnding {
					p.fireEnd()
				}
			} else {
				p.mu.Lock()
				p.decErr = readErr
				p.playing = false
				p.mu.Unlock()
				p.fireEnd()
			}
		}
	}
}

func (p *androidPlayer) drainUntilDone(st androidaudio.Stream) {
	lastPlayed := int64(-1)
	stalledSince := time.Now()
	for {
		p.mu.Lock()
		stop := p.closed || !p.playing || p.pendingSeek || p.reopenNeeded
		target := p.decodedFrames
		p.mu.Unlock()
		if stop {
			return
		}
		played := st.PlayedFrames()
		if played >= target {
			return
		}
		if played != lastPlayed {
			lastPlayed = played
			stalledSince = time.Now()
		} else if time.Since(stalledSince) >= 1200*time.Millisecond {
			return
		}
		time.Sleep(25 * time.Millisecond)
	}
}

func framesToDuration(n int64, rate int) time.Duration {
	if rate <= 0 || n <= 0 {
		return 0
	}
	return time.Duration(float64(n) * float64(time.Second) / float64(rate))
}
