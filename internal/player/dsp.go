package player

import (
	"io"
	"math"
	"sync/atomic"

	"github.com/egoist/mygo/audio"
	"github.com/tphakala/go-audio-dsp/equalizer"
	"github.com/tphakala/go-audio-dsp/loudnorm"

	"takt/internal/domain"
)

const (
	minLoudnessGainDB           = -15.0
	maxLoudnessBoostDB          = 6.0
	loudnessTruePeakCeilingDBTP = -1.0
	peakLimiterCeiling          = float32(0.985)
	dspMaxTrackLoudnessCache    = 512
	dspMaxMeterSeconds          = 45
	dspMeterCheckIntervalSec    = 0.5
)

// LoudnessStatus reports the active loudness normalization state for UI display.
type LoudnessStatus struct {
	Enabled        bool
	HasMeasurement bool
	MeasuredLUFS   float64
	AppliedGainDB  float64
}

type trackLoudness struct {
	measuredLUFS float64
	truePeakDBTP float64
	hasTruePeak  bool
}

type dspConfig struct {
	version            uint64
	eq                 domain.EqualizerSettings
	loudnessEnabled    bool
	loudnessTargetLUFS float64
	trackID            string
	known              *trackLoudness
}

// dspController bridges Engine settings/metadata to the audio-thread decoder without locks.
type dspController struct {
	version          atomic.Uint64
	config           atomic.Pointer[dspConfig]
	status           atomic.Pointer[LoudnessStatus]
	bitPerfectBypass atomic.Bool
	onMeasured       func(trackID string, m trackLoudness)
}

func (c *dspController) SetBitPerfectBypass(on bool) {
	if c == nil {
		return
	}
	c.bitPerfectBypass.Store(on)
	if on {
		c.publishStatus(LoudnessStatus{Enabled: false})
	}
}

func (c *dspController) BitPerfectBypass() bool {
	if c == nil {
		return false
	}
	return c.bitPerfectBypass.Load()
}

func newDSPController(onMeasured func(trackID string, m trackLoudness)) *dspController {
	c := &dspController{onMeasured: onMeasured}
	zero := LoudnessStatus{}
	c.status.Store(&zero)
	return c
}

func (c *dspController) Update(
	eq domain.EqualizerSettings,
	loudnessEnabled bool,
	loudnessTargetLUFS float64,
	trackID string,
	known *trackLoudness,
) {
	if c == nil {
		return
	}
	var knownCopy *trackLoudness
	if known != nil {
		cp := *known
		knownCopy = &cp
	}
	cfg := &dspConfig{
		version:            c.version.Add(1),
		eq:                 eq.Normalized(),
		loudnessEnabled:    loudnessEnabled,
		loudnessTargetLUFS: domain.NormalizeLoudnessTargetLUFS(loudnessTargetLUFS),
		trackID:            trackID,
		known:              knownCopy,
	}
	c.config.Store(cfg)
}

func (c *dspController) Status() LoudnessStatus {
	if c == nil {
		return LoudnessStatus{}
	}
	if s := c.status.Load(); s != nil {
		return *s
	}
	return LoudnessStatus{}
}

func (c *dspController) publishStatus(next LoudnessStatus) {
	if c == nil {
		return
	}
	if prev := c.status.Load(); prev != nil &&
		prev.Enabled == next.Enabled &&
		prev.HasMeasurement == next.HasMeasurement &&
		math.Abs(prev.MeasuredLUFS-next.MeasuredLUFS) < 0.1 &&
		math.Abs(prev.AppliedGainDB-next.AppliedGainDB) < 0.1 {
		return
	}
	cp := next
	c.status.Store(&cp)
}

// peakingWidthHz converts RBJ quality factor Q into the equivalent WidthHz expected by
// github.com/tphakala/go-audio-dsp/equalizer so its internal alpha equals sin(w0)/(2*Q).
func peakingWidthHz(freq, q float64, sampleRate int) float64 {
	if sampleRate <= 0 || freq <= 0 || q <= 0 {
		return freq
	}
	w0 := 2 * math.Pi * freq / float64(sampleRate)
	sw := math.Sin(w0)
	if w0 <= 0 || sw <= 0 {
		return freq
	}
	u := math.Asinh(1.0/(2.0*q)) * (sw / w0)
	return 2.0 * freq * math.Tanh(u)
}

func buildEqualizerBands(eq domain.EqualizerSettings, sampleRate int) []equalizer.Band {
	eq = eq.Normalized()
	if !eq.HasShaping() || sampleRate <= 0 {
		return nil
	}
	maxFreq := float64(sampleRate) * 0.475
	add := func(bands []equalizer.Band, b equalizer.Band) []equalizer.Band {
		if math.Abs(b.GainDB) < 0.01 || b.Frequency <= 0 || b.Frequency >= maxFreq {
			return bands
		}
		return append(bands, b)
	}
	if eq.Mode == domain.EqualizerModeManual {
		bands := make([]equalizer.Band, 0, domain.EqualizerBandCount)
		for i, freq := range domain.EqualizerBandFreqs {
			gain := eq.Bands[i]
			switch i {
			case 0:
				bands = add(bands, equalizer.Band{
					Type:      equalizer.LowShelf,
					Frequency: freq,
					Q:         1.0,
					GainDB:    gain,
				})
			case domain.EqualizerBandCount - 1:
				bands = add(bands, equalizer.Band{
					Type:      equalizer.HighShelf,
					Frequency: freq,
					Q:         1.0,
					GainDB:    gain,
				})
			default:
				bands = add(bands, equalizer.Band{
					Type:      equalizer.Peaking,
					Frequency: freq,
					WidthHz:   peakingWidthHz(freq, 1.0, sampleRate),
					GainDB:    gain,
				})
			}
		}
		return bands
	}

	// Dynamic tone-pad mode matching BitChord's Tilt (250 Hz / 4 kHz shelves) + Contour (1 kHz bell).
	tilt := float64(eq.ToneX) * domain.EqualizerToneStepDB
	contour := float64(eq.ToneY) * domain.EqualizerToneStepDB
	shelfQ, bellQ := 0.5, 0.7
	if eq.Focused {
		shelfQ, bellQ = 0.9, 2.2
	}
	bands := make([]equalizer.Band, 0, 3)
	bands = add(bands, equalizer.Band{
		Type:      equalizer.LowShelf,
		Frequency: 250,
		Q:         shelfQ,
		GainDB:    -tilt,
	})
	bands = add(bands, equalizer.Band{
		Type:      equalizer.Peaking,
		Frequency: 1000,
		WidthHz:   peakingWidthHz(1000, bellQ, sampleRate),
		GainDB:    contour,
	})
	bands = add(bands, equalizer.Band{
		Type:      equalizer.HighShelf,
		Frequency: 4000,
		Q:         shelfQ,
		GainDB:    tilt,
	})
	return bands
}

func buildChannelEqualizers(eq domain.EqualizerSettings, sampleRate, channels int) ([]*equalizer.Equalizer, float32) {
	if sampleRate <= 0 || channels <= 0 {
		return nil, 1
	}
	bands := buildEqualizerBands(eq, sampleRate)
	if len(bands) == 0 {
		return nil, 1
	}
	cfg := equalizer.Config{SampleRate: sampleRate, Bands: bands}
	eqs := make([]*equalizer.Equalizer, channels)
	for c := range channels {
		inst, err := equalizer.New(cfg)
		if err != nil {
			return nil, 1
		}
		eqs[c] = inst
	}
	// Take back half of the peak boost as preamp headroom; peak limiter catches the remainder.
	preamp := float32(1)
	maxFreq := min(20000.0, float64(sampleRate)*0.475)
	if freqs, err := equalizer.LogSweepWithMarks(20, maxFreq, 96, eqs[0].Marks()); err == nil && len(freqs) > 0 {
		peakBoost := 0.0
		for _, pt := range eqs[0].Response(freqs) {
			if !math.IsNaN(pt.GainDB) && !math.IsInf(pt.GainDB, 0) && pt.GainDB > peakBoost {
				peakBoost = pt.GainDB
			}
		}
		if peakBoost > 0 {
			preamp = float32(math.Pow(10, -0.5*peakBoost/20.0))
		}
	}
	return eqs, preamp
}

func planLoudnessGainDB(m trackLoudness, targetLUFS float64, sampleRate, channels int) float64 {
	targetLUFS = domain.NormalizeLoudnessTargetLUFS(targetLUFS)
	if math.IsNaN(m.measuredLUFS) || math.IsInf(m.measuredLUFS, 0) {
		return 0
	}
	var raw float64
	if m.hasTruePeak && !math.IsNaN(m.truePeakDBTP) && !math.IsInf(m.truePeakDBTP, 0) {
		res := loudnorm.PlanGain(
			loudnorm.Measurement{
				IntegratedLUFS: m.measuredLUFS,
				TruePeakDBTP:   m.truePeakDBTP,
			},
			loudnorm.Options{
				SampleRate:   max(sampleRate, 8000),
				Channels:     max(channels, 1),
				TargetLUFS:   targetLUFS,
				TruePeakDBTP: loudnessTruePeakCeilingDBTP,
			},
		)
		raw = res.GainDB
	} else {
		raw = targetLUFS - m.measuredLUFS
	}
	clamped, _ := loudnorm.ClampGainDB(raw, -minLoudnessGainDB)
	if clamped > maxLoudnessBoostDB {
		clamped = maxLoudnessBoostDB
	}
	if clamped < minLoudnessGainDB {
		clamped = minLoudnessGainDB
	}
	return clamped
}

func balanceTrims(eq domain.EqualizerSettings, channels int) (left, right float32) {
	if !eq.HasBalance() || channels < 2 {
		return 1, 1
	}
	b := float32(eq.Balance)
	left = min(float32(1), 1-b)
	right = min(float32(1), 1+b)
	return left, right
}

type dspAudioDecoder struct {
	inner audio.Decoder
	ctrl  *dspController

	appliedVersion uint64
	appliedEQ      domain.EqualizerSettings
	appliedTrackID string
	haveApplied    bool

	curEQ      []*equalizer.Equalizer
	curPreamp  float32
	prevEQ     []*equalizer.Equalizer
	prevPreamp float32
	xfadeTotal int
	xfadeLeft  int

	curLoudGain  float32
	curLeftTrim  float32
	curRightTrim float32
	limiterGain  float32

	meter          *loudnorm.Meter
	meterFrames    int64
	meterNextCheck int64
	meterDone      bool
	measured       *trackLoudness

	chanBuf     [][]float32
	prevChanBuf [][]float32

	histRing       []float32
	histCapFrames  int
	histStartFrame int64
	histEndFrame   int64
	readFrame      int64
	innerEOF       bool
	ramRewind      bool
	warmBuf        []float32
}

func newDSPAudioDecoder(inner audio.Decoder, ctrl *dspController) *dspAudioDecoder {
	return &dspAudioDecoder{
		inner:        inner,
		ctrl:         ctrl,
		curPreamp:    1,
		prevPreamp:   1,
		curLoudGain:  1,
		curLeftTrim:  1,
		curRightTrim: 1,
		limiterGain:  1,
	}
}

func (d *dspAudioDecoder) SampleRate() int { return d.inner.SampleRate() }
func (d *dspAudioDecoder) Channels() int   { return d.inner.Channels() }
func (d *dspAudioDecoder) Len() int64      { return d.inner.Len() }

func (d *dspAudioDecoder) Close() error {
	if c, ok := d.inner.(io.Closer); ok {
		return c.Close()
	}
	return nil
}

func (d *dspAudioDecoder) ensureHistory(sr, ch int) {
	if d.histCapFrames > 0 || sr <= 0 || ch <= 0 {
		return
	}
	d.histCapFrames = max(sr*3, 16384)
	d.histRing = make([]float32, d.histCapFrames*ch)
}

func (d *dspAudioDecoder) appendHistory(raw []float32, frames, ch int) {
	if d.histCapFrames <= 0 || frames <= 0 {
		return
	}
	capF := d.histCapFrames
	if frames >= capF {
		skip := frames - capF
		copy(d.histRing, raw[skip*ch:frames*ch])
		d.histEndFrame += int64(frames)
		d.histStartFrame = d.histEndFrame - int64(capF)
		return
	}
	pos := int(d.histEndFrame % int64(capF))
	first := min(frames, capF-pos)
	copy(d.histRing[pos*ch:(pos+first)*ch], raw[:first*ch])
	if first < frames {
		rem := frames - first
		copy(d.histRing[:rem*ch], raw[first*ch:frames*ch])
	}
	d.histEndFrame += int64(frames)
	if minStart := d.histEndFrame - int64(capF); d.histStartFrame < minStart {
		d.histStartFrame = minStart
	}
}

func (d *dspAudioDecoder) copyHistory(dst []float32, startFrame int64, frames, ch int) {
	if d.histCapFrames <= 0 || frames <= 0 {
		return
	}
	capF := d.histCapFrames
	pos := int(startFrame % int64(capF))
	if pos < 0 {
		pos += capF
	}
	first := min(frames, capF-pos)
	copy(dst[:first*ch], d.histRing[pos*ch:(pos+first)*ch])
	if first < frames {
		rem := frames - first
		copy(dst[first*ch:frames*ch], d.histRing[:rem*ch])
	}
}

func (d *dspAudioDecoder) SetPosition(frame int64) error {
	if frame < 0 {
		frame = 0
	}
	// RAM fast-path: flush mygo/audio's 1s decode-ahead ring without seeking the container.
	if d.histCapFrames > 0 && frame >= d.histStartFrame && frame <= d.histEndFrame {
		d.readFrame = frame
		d.ramRewind = true
		d.prevEQ = nil
		d.prevPreamp = 1
		d.xfadeLeft = 0
		return nil
	}
	err := d.inner.SetPosition(frame)
	d.histStartFrame = frame
	d.histEndFrame = frame
	d.readFrame = frame
	d.innerEOF = false
	d.ramRewind = false
	for _, eq := range d.curEQ {
		eq.Reset()
	}
	d.prevEQ = nil
	d.prevPreamp = 1
	d.xfadeLeft = 0
	d.limiterGain = 1
	if cfg := d.ctrl.config.Load(); cfg != nil {
		tgtL, tgtR := balanceTrims(cfg.eq, d.Channels())
		d.curLeftTrim = tgtL
		d.curRightTrim = tgtR
		d.curLoudGain = d.targetLoudGain(cfg)
	}
	return err
}

func (d *dspAudioDecoder) activeMeasurement(cfg *dspConfig) *trackLoudness {
	if cfg != nil && cfg.known != nil {
		return cfg.known
	}
	return d.measured
}

func (d *dspAudioDecoder) targetLoudGain(cfg *dspConfig) float32 {
	if cfg == nil || !cfg.loudnessEnabled {
		return 1
	}
	m := d.activeMeasurement(cfg)
	if m == nil {
		return 1
	}
	gainDB := planLoudnessGainDB(*m, cfg.loudnessTargetLUFS, d.SampleRate(), d.Channels())
	return float32(math.Pow(10, gainDB/20.0))
}

func (d *dspAudioDecoder) ensureScratch(channels, frames int) {
	if len(d.chanBuf) < channels {
		d.chanBuf = make([][]float32, channels)
		d.prevChanBuf = make([][]float32, channels)
	}
	for c := range channels {
		if cap(d.chanBuf[c]) < frames {
			d.chanBuf[c] = make([]float32, frames)
		} else {
			d.chanBuf[c] = d.chanBuf[c][:frames]
		}
		if d.xfadeLeft > 0 {
			if cap(d.prevChanBuf[c]) < frames {
				d.prevChanBuf[c] = make([]float32, frames)
			} else {
				d.prevChanBuf[c] = d.prevChanBuf[c][:frames]
			}
		}
	}
}

func (d *dspAudioDecoder) applyConfig(cfg *dspConfig, sr, ch int, snap bool) {
	firstApply := !d.haveApplied
	if firstApply || cfg.eq != d.appliedEQ {
		nextEQ, nextPreamp := buildChannelEqualizers(cfg.eq, sr, ch)
		if !firstApply && !snap && (len(d.curEQ) > 0 || len(nextEQ) > 0) {
			d.prevEQ = d.curEQ
			d.prevPreamp = d.curPreamp
			d.xfadeTotal = max(sr/50, 64)
			d.xfadeLeft = d.xfadeTotal
		} else {
			d.prevEQ = nil
			d.prevPreamp = 1
			d.xfadeLeft = 0
		}
		d.curEQ = nextEQ
		d.curPreamp = nextPreamp
		d.appliedEQ = cfg.eq
	} else if snap {
		d.prevEQ = nil
		d.prevPreamp = 1
		d.xfadeLeft = 0
	}
	if firstApply || cfg.trackID != d.appliedTrackID {
		d.meter = nil
		d.meterFrames = 0
		d.meterNextCheck = int64(float64(max(sr, 1)) * dspMeterCheckIntervalSec)
		d.meterDone = false
		d.measured = nil
		d.appliedTrackID = cfg.trackID
	}
	if firstApply || snap {
		d.curLeftTrim, d.curRightTrim = balanceTrims(cfg.eq, ch)
		d.curLoudGain = d.targetLoudGain(cfg)
		d.limiterGain = 1
	}
	d.appliedVersion = cfg.version
	d.haveApplied = true
}

func (d *dspAudioDecoder) warmEqualizers(blockStart int64, ch int) {
	if len(d.curEQ) != ch {
		return
	}
	for _, eq := range d.curEQ {
		eq.Reset()
	}
	warmFrames := min(int64(512), blockStart-d.histStartFrame)
	if warmFrames <= 0 {
		return
	}
	wf := int(warmFrames)
	need := wf * ch
	if cap(d.warmBuf) < need {
		d.warmBuf = make([]float32, need)
	}
	d.warmBuf = d.warmBuf[:need]
	d.copyHistory(d.warmBuf, blockStart-warmFrames, wf, ch)
	d.ensureScratch(ch, wf)
	for f := range wf {
		base := f * ch
		for c := range ch {
			d.chanBuf[c][f] = d.warmBuf[base+c]
		}
	}
	for c := range ch {
		_, _ = d.curEQ[c].ProcessInto(d.chanBuf[c][:wf], d.chanBuf[c][:wf])
	}
}

func (d *dspAudioDecoder) feedLoudnessMeter(cfg *dspConfig, interleaved []float32, sr, ch, frames int) {
	if !cfg.loudnessEnabled || cfg.known != nil || d.meterDone || sr < 8000 || ch <= 0 || frames <= 0 {
		return
	}
	if d.meter == nil {
		d.meter = loudnorm.NewMeter(sr, ch)
		d.meterNextCheck = int64(float64(sr) * dspMeterCheckIntervalSec)
	}
	d.meter.AddFloat32(interleaved)
	d.meterFrames += int64(frames)
	if d.meterFrames >= d.meterNextCheck {
		d.meterNextCheck = d.meterFrames + int64(float64(sr)*dspMeterCheckIntervalSec)
		if lufs := d.meter.IntegratedLoudness(); !math.IsNaN(lufs) && !math.IsInf(lufs, 0) {
			m := trackLoudness{
				measuredLUFS: lufs,
				truePeakDBTP: d.meter.TruePeakDBTP(),
				hasTruePeak:  true,
			}
			d.measured = &m
			if d.ctrl.onMeasured != nil && cfg.trackID != "" {
				d.ctrl.onMeasured(cfg.trackID, m)
			}
		}
	}
	if d.meterFrames >= int64(dspMaxMeterSeconds)*int64(sr) {
		d.meterDone = true
		d.meter = nil
	}
}

func (d *dspAudioDecoder) Read(buf []float32) (int, error) {
	sr := d.SampleRate()
	ch := d.Channels()
	if sr <= 0 || ch <= 0 {
		return d.inner.Read(buf)
	}
	d.ensureHistory(sr, ch)
	maxFrames := len(buf) / ch
	if maxFrames <= 0 {
		return 0, nil
	}

	var (
		n           int
		err         error
		fromHistory bool
		blockStart  = d.readFrame
	)
	if d.readFrame < d.histEndFrame {
		avail := min(maxFrames, int(d.histEndFrame-d.readFrame))
		d.copyHistory(buf[:avail*ch], d.readFrame, avail, ch)
		d.readFrame += int64(avail)
		n = avail * ch
		fromHistory = true
		if d.readFrame == d.histEndFrame && d.innerEOF {
			err = io.EOF
		}
	} else if d.innerEOF {
		return 0, io.EOF
	} else {
		n, err = d.inner.Read(buf)
		if err == io.EOF {
			d.innerEOF = true
		}
		if n > 0 {
			readFrames := n / ch
			d.appendHistory(buf[:readFrames*ch], readFrames, ch)
			d.readFrame += int64(readFrames)
		}
	}
	if n <= 0 || d.ctrl == nil {
		return n, err
	}
	if d.ctrl.BitPerfectBypass() {
		d.ctrl.publishStatus(LoudnessStatus{Enabled: false})
		return n, err
	}
	cfg := d.ctrl.config.Load()
	if cfg == nil {
		return n, err
	}
	frames := n / ch
	if frames <= 0 {
		return n, err
	}
	validSamples := frames * ch

	rewound := d.ramRewind
	if rewound {
		d.ramRewind = false
	}
	if !d.haveApplied || cfg.version != d.appliedVersion || rewound {
		d.applyConfig(cfg, sr, ch, rewound)
	}
	if rewound && len(d.curEQ) == ch {
		d.warmEqualizers(blockStart, ch)
	}

	// Measure pre-DSP audio only on freshly decoded frames so RAM rewinds never double-count.
	if !fromHistory {
		d.feedLoudnessMeter(cfg, buf[:validSamples], sr, ch, frames)
	}

	tgtLoudGain := d.targetLoudGain(cfg)
	tgtL, tgtR := balanceTrims(cfg.eq, ch)
	activeMeas := d.activeMeasurement(cfg)
	if cfg.loudnessEnabled && activeMeas != nil {
		d.ctrl.publishStatus(LoudnessStatus{
			Enabled:        true,
			HasMeasurement: true,
			MeasuredLUFS:   activeMeas.measuredLUFS,
			AppliedGainDB:  planLoudnessGainDB(*activeMeas, cfg.loudnessTargetLUFS, sr, ch),
		})
	} else {
		d.ctrl.publishStatus(LoudnessStatus{Enabled: cfg.loudnessEnabled})
	}

	// Bit-exact bypass when EQ, crossfade, balance, loudness gain, and limiter are all idle.
	eqActive := len(d.curEQ) == ch
	if !eqActive &&
		d.xfadeLeft == 0 &&
		math.Abs(float64(tgtL-1)) < 1e-4 &&
		math.Abs(float64(tgtR-1)) < 1e-4 &&
		math.Abs(float64(d.curLeftTrim-1)) < 1e-4 &&
		math.Abs(float64(d.curRightTrim-1)) < 1e-4 &&
		math.Abs(float64(tgtLoudGain-1)) < 1e-4 &&
		math.Abs(float64(d.curLoudGain-1)) < 1e-4 &&
		d.limiterGain >= 0.9999 {
		return n, err
	}

	// Stage 1: Equalizer with click-free linear crossfade on live updates.
	if eqActive || d.xfadeLeft > 0 {
		d.ensureScratch(ch, frames)
		for f := range frames {
			base := f * ch
			for c := range ch {
				v := buf[base+c]
				d.chanBuf[c][f] = v
				if d.xfadeLeft > 0 {
					d.prevChanBuf[c][f] = v
				}
			}
		}
		if eqActive {
			for c := range ch {
				_, _ = d.curEQ[c].ProcessInto(d.chanBuf[c], d.chanBuf[c])
			}
		}
		if d.xfadeLeft > 0 {
			if len(d.prevEQ) == ch {
				for c := range ch {
					_, _ = d.prevEQ[c].ProcessInto(d.prevChanBuf[c], d.prevChanBuf[c])
				}
			}
			curGain := d.curPreamp
			if !eqActive {
				curGain = 1
			}
			prevGain := d.prevPreamp
			if len(d.prevEQ) != ch {
				prevGain = 1
			}
			total := float32(max(d.xfadeTotal, 1))
			for f := range frames {
				base := f * ch
				var wet float32 = 1
				if d.xfadeLeft > 0 {
					wet = float32(d.xfadeTotal-d.xfadeLeft+1) / total
					d.xfadeLeft--
				}
				dry := 1 - wet
				for c := range ch {
					buf[base+c] = d.prevChanBuf[c][f]*prevGain*dry + d.chanBuf[c][f]*curGain*wet
				}
			}
			if d.xfadeLeft == 0 {
				d.prevEQ = nil
				d.prevPreamp = 1
			}
		} else {
			curGain := d.curPreamp
			for f := range frames {
				base := f * ch
				for c := range ch {
					buf[base+c] = d.chanBuf[c][f] * curGain
				}
			}
		}
	}

	// Stage 2: Smoothed stereo balance, loudness gain, and stereo-linked peak limiter.
	glideAlpha := float32(1 - math.Exp(-1.0/(0.040*float64(sr))))
	limRelease := float32(math.Exp(-1.0 / (0.080 * float64(sr))))
	limActiveBase := eqActive || d.xfadeLeft > 0

	for f := range frames {
		d.curLoudGain += (tgtLoudGain - d.curLoudGain) * glideAlpha
		d.curLeftTrim += (tgtL - d.curLeftTrim) * glideAlpha
		d.curRightTrim += (tgtR - d.curRightTrim) * glideAlpha

		base := f * ch
		var peak float32
		for c := range ch {
			gain := d.curLoudGain
			if ch >= 2 {
				if c == 0 {
					gain *= d.curLeftTrim
				} else if c == 1 {
					gain *= d.curRightTrim
				}
			}
			s := buf[base+c] * gain
			if math.IsNaN(float64(s)) || math.IsInf(float64(s), 0) {
				s = 0
			}
			buf[base+c] = s
			if a := float32(math.Abs(float64(s))); a > peak {
				peak = a
			}
		}

		needLim := limActiveBase || d.curLoudGain > 1.0001 || d.limiterGain < 0.9999
		if needLim {
			if peak*d.limiterGain > peakLimiterCeiling && peak > 0 {
				d.limiterGain = peakLimiterCeiling / peak
			} else if d.limiterGain < 1 {
				d.limiterGain = 1 - (1-d.limiterGain)*limRelease
				if d.limiterGain > 0.9999 {
					d.limiterGain = 1
				}
			}
			if d.limiterGain < 1 {
				for c := range ch {
					buf[base+c] *= d.limiterGain
				}
			}
		}

		for c := range ch {
			s := buf[base+c]
			if s > 1 {
				buf[base+c] = 1
			} else if s < -1 {
				buf[base+c] = -1
			}
		}
	}

	if math.Abs(float64(d.curLoudGain-tgtLoudGain)) < 1e-4 {
		d.curLoudGain = tgtLoudGain
	}
	if math.Abs(float64(d.curLeftTrim-tgtL)) < 1e-4 {
		d.curLeftTrim = tgtL
	}
	if math.Abs(float64(d.curRightTrim-tgtR)) < 1e-4 {
		d.curRightTrim = tgtR
	}
	return n, err
}
