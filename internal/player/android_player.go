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
	androidChunkFrames = 2048
	androidBufBytes    = 64 * 1024
)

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
	nextEnd       uint64
	onEnd         []androidEndListener

	streamMu sync.RWMutex
	stream   androidaudio.Stream
	status   androidaudio.OutputStatus

	done chan struct{}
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
		done:     make(chan struct{}),
	}
	p.cond = sync.NewCond(&p.mu)
	go p.runLoop()
	return p, nil
}

func (p *androidPlayer) Play() {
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
	}
	p.playing = true
	p.cond.Broadcast()
	p.mu.Unlock()

	p.streamMu.RLock()
	st := p.stream
	if st != nil {
		_ = st.Play()
	}
	p.streamMu.RUnlock()
}

func (p *androidPlayer) Pause() {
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
		return
	}
	p.closed = true
	p.playing = false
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
	if err := p.dec.SetPosition(resumeFrame); err != nil && resumeFrame > 0 {
		_ = p.dec.SetPosition(0)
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
	pcmFloat := make([]float32, androidChunkFrames*p.srcCh)
	var disconnectRetries int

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
			if err := p.dec.SetPosition(seekFrame); err != nil {
				p.mu.Lock()
				p.decErr = err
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

		n, readErr := p.dec.Read(pcmFloat)
		if n > 0 {
			n -= n % p.srcCh
		}
		if n > 0 {
			writtenBytes := packFloat32ToPCM(natBuf.Bytes(), pcmFloat[:n], format, p.srcCh, p.outCh)
			if writtenBytes > 0 {
				frameBytes := p.outCh * bytesPerSampleForFormat(format)
				offset := 0
				disconnected := false
				for offset < writtenBytes {
					p.mu.Lock()
					abort := p.closed || !p.playing || p.pendingSeek || p.reopenNeeded
					p.mu.Unlock()
					if abort {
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
						break
					}
					if w <= 0 {
						break
					}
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
