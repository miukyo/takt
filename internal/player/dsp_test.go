package player

import (
	"io"
	"math"
	"testing"
	"time"

	"github.com/miukyo/innertubex/extraction"

	"takt/internal/domain"
)

type synthDecoder struct {
	sampleRate int
	channels   int
	samples    []float32
	pos        int
	seekCalls  int
	closed     bool
}

func newStereoSineDecoder(sampleRate int, frames int, freqHz float64, amp float64) *synthDecoder {
	s := make([]float32, frames*2)
	for i := range frames {
		v := float32(amp * math.Sin(2*math.Pi*freqHz*float64(i)/float64(sampleRate)))
		s[i*2] = v
		s[i*2+1] = v
	}
	return &synthDecoder{sampleRate: sampleRate, channels: 2, samples: s}
}

func (d *synthDecoder) SampleRate() int { return d.sampleRate }
func (d *synthDecoder) Channels() int   { return d.channels }
func (d *synthDecoder) Len() int64      { return int64(len(d.samples) / d.channels) }
func (d *synthDecoder) Close() error {
	d.closed = true
	return nil
}

func (d *synthDecoder) SetPosition(frame int64) error {
	d.seekCalls++
	idx := int(frame) * d.channels
	if idx < 0 {
		idx = 0
	} else if idx > len(d.samples) {
		idx = len(d.samples)
	}
	d.pos = idx
	return nil
}

func (d *synthDecoder) Read(buf []float32) (int, error) {
	if d.pos >= len(d.samples) {
		return 0, io.EOF
	}
	n := copy(buf, d.samples[d.pos:])
	d.pos += n
	if d.pos >= len(d.samples) {
		return n, io.EOF
	}
	return n, nil
}

func readAllDecoded(t *testing.T, d *dspAudioDecoder) []float32 {
	t.Helper()
	var out []float32
	buf := make([]float32, 1024)
	for {
		n, err := d.Read(buf)
		if n > 0 {
			out = append(out, buf[:n]...)
		}
		if err == io.EOF {
			return out
		}
		if err != nil {
			t.Fatalf("dspAudioDecoder.Read: %v", err)
		}
	}
}

func channelRMS(samples []float32, ch, startFrame int) float64 {
	var sum float64
	count := 0
	for i := startFrame*2 + ch; i < len(samples); i += 2 {
		v := float64(samples[i])
		sum += v * v
		count++
	}
	if count == 0 {
		return 0
	}
	return math.Sqrt(sum / float64(count))
}

func TestDSPFlatBypassAndClose(t *testing.T) {
	const sr = 48000
	inner := newStereoSineDecoder(sr, 2048, 1000, 0.4)
	orig := append([]float32(nil), inner.samples...)
	ctrl := newDSPController(nil)
	ctrl.Update(domain.DefaultEqualizerSettings(), false, domain.DefaultLoudnessTargetLUFS, "t1", nil)

	dec := newDSPAudioDecoder(inner, ctrl)
	got := readAllDecoded(t, dec)
	if len(got) != len(orig) {
		t.Fatalf("len = %d, want %d", len(got), len(orig))
	}
	for i := range got {
		if got[i] != orig[i] {
			t.Fatalf("expected bit-exact bypass at sample %d: got %g want %g", i, got[i], orig[i])
		}
	}
	if err := dec.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}
	if !inner.closed {
		t.Fatal("expected inner decoder Close to be called")
	}
}

func TestDSPManualBassBoostAndLimiterCeiling(t *testing.T) {
	const sr = 48000
	const frames = 9600
	ctrl := newDSPController(nil)
	eq := domain.EqualizerSettings{
		Enabled: true,
		Mode:    domain.EqualizerModeManual,
		Bands:   [domain.EqualizerBandCount]float64{12, 0, 0, 0, 0, 0, 0},
	}
	ctrl.Update(eq, false, domain.DefaultLoudnessTargetLUFS, "bass", nil)

	low := readAllDecoded(t, newDSPAudioDecoder(newStereoSineDecoder(sr, frames, 60, 0.35), ctrl))
	high := readAllDecoded(t, newDSPAudioDecoder(newStereoSineDecoder(sr, frames, 6000, 0.35), ctrl))
	lowRMS := channelRMS(low, 0, 2400)
	highRMS := channelRMS(high, 0, 2400)
	if lowRMS <= highRMS*1.5 {
		t.Fatalf("expected 60 Hz RMS (%f) strongly boosted over 6 kHz RMS (%f)", lowRMS, highRMS)
	}

	// Drive near full-scale so preamp + limiter keep output safe without NaNs.
	hot := readAllDecoded(t, newDSPAudioDecoder(newStereoSineDecoder(sr, frames, 60, 0.95), ctrl))
	var maxPeak float32
	for i, v := range hot {
		if math.IsNaN(float64(v)) || math.IsInf(float64(v), 0) {
			t.Fatalf("non-finite sample at %d", i)
		}
		if a := float32(math.Abs(float64(v))); a > maxPeak {
			maxPeak = a
		}
	}
	if maxPeak > peakLimiterCeiling+0.002 {
		t.Fatalf("peak %f exceeded limiter ceiling %f", maxPeak, peakLimiterCeiling)
	}
}

func TestDSPDynamicTiltAndFocus(t *testing.T) {
	const sr = 48000
	const frames = 9600

	warmCtrl := newDSPController(nil)
	warmCtrl.Update(domain.EqualizerSettings{Enabled: true, Mode: domain.EqualizerModeDynamic, ToneX: -5}, false, -14, "w", nil)
	brightCtrl := newDSPController(nil)
	brightCtrl.Update(domain.EqualizerSettings{Enabled: true, Mode: domain.EqualizerModeDynamic, ToneX: 5}, false, -14, "b", nil)

	warmLow := channelRMS(readAllDecoded(t, newDSPAudioDecoder(newStereoSineDecoder(sr, frames, 120, 0.3), warmCtrl)), 0, 2400)
	warmHigh := channelRMS(readAllDecoded(t, newDSPAudioDecoder(newStereoSineDecoder(sr, frames, 8000, 0.3), warmCtrl)), 0, 2400)
	brightLow := channelRMS(readAllDecoded(t, newDSPAudioDecoder(newStereoSineDecoder(sr, frames, 120, 0.3), brightCtrl)), 0, 2400)
	brightHigh := channelRMS(readAllDecoded(t, newDSPAudioDecoder(newStereoSineDecoder(sr, frames, 8000, 0.3), brightCtrl)), 0, 2400)
	if warmLow <= warmHigh {
		t.Fatalf("expected warm tilt low (%f) > high (%f)", warmLow, warmHigh)
	}
	if brightHigh <= brightLow {
		t.Fatalf("expected bright tilt high (%f) > low (%f)", brightHigh, brightLow)
	}

	// Verify Focused vs Broad produce distinct 1 kHz contour shapes (via Response at 1.4 kHz off-center).
	broadEQ, _ := buildChannelEqualizers(domain.EqualizerSettings{Enabled: true, Mode: domain.EqualizerModeDynamic, ToneY: 5, Focused: false}, sr, 1)
	focusedEQ, _ := buildChannelEqualizers(domain.EqualizerSettings{Enabled: true, Mode: domain.EqualizerModeDynamic, ToneY: 5, Focused: true}, sr, 1)
	if len(broadEQ) != 1 || len(focusedEQ) != 1 {
		t.Fatalf("expected 1 channel equalizer each, got %d and %d", len(broadEQ), len(focusedEQ))
	}
	bResp := broadEQ[0].Response([]float64{1600})[0].GainDB
	fResp := focusedEQ[0].Response([]float64{1600})[0].GainDB
	if math.Abs(bResp-fResp) < 0.5 {
		t.Fatalf("expected Broad (%f dB) and Focused (%f dB) to differ clearly at 1.6 kHz", bResp, fResp)
	}
}

func TestDSPBalanceCrossfadeAndSeekReset(t *testing.T) {
	const sr = 48000
	const frames = 9600
	ctrl := newDSPController(nil)
	ctrl.Update(domain.EqualizerSettings{Enabled: true, Mode: domain.EqualizerModeDynamic, Balance: -1.0}, false, -14, "bal", nil)

	leftOnly := readAllDecoded(t, newDSPAudioDecoder(newStereoSineDecoder(sr, frames, 440, 0.3), ctrl))
	if rRMS := channelRMS(leftOnly, 1, 2400); rRMS > 1e-4 {
		t.Fatalf("expected right channel muted at balance=-1, got RMS %f", rRMS)
	}
	if lRMS := channelRMS(leftOnly, 0, 2400); lRMS < 0.15 {
		t.Fatalf("expected left channel audible at balance=-1, got RMS %f", lRMS)
	}

	// Swap EQ mid-stream and ensure crossfade completes cleanly without NaNs or Inf.
	inner := newStereoSineDecoder(sr, sr/2, 440, 0.3)
	dec := newDSPAudioDecoder(inner, ctrl)
	buf := make([]float32, 1024)
	if _, err := dec.Read(buf); err != nil {
		t.Fatalf("first read: %v", err)
	}
	ctrl.Update(domain.EqualizerSettings{Enabled: true, Mode: domain.EqualizerModeManual, Bands: [7]float64{6, 3, 0, -2, 0, 3, 5}}, false, -14, "bal", nil)
	if _, err := dec.Read(buf); err != nil {
		t.Fatalf("crossfade read: %v", err)
	}
	for i, v := range buf {
		if math.IsNaN(float64(v)) || math.IsInf(float64(v), 0) {
			t.Fatalf("non-finite sample %d after live EQ swap", i)
		}
	}
	if err := dec.SetPosition(128); err != nil {
		t.Fatalf("SetPosition: %v", err)
	}
	if dec.xfadeLeft != 0 || dec.prevEQ != nil {
		t.Fatalf("expected seek to clear crossfade state, got left=%d prev=%v", dec.xfadeLeft, dec.prevEQ)
	}
}

func TestDSPLoudnessYouTubeMetadataAndLiveMeter(t *testing.T) {
	const sr = 48000
	// YouTube loudnessDb = +6.0 means track is -8 LUFS -> at -14 LUFS target, gain should be -6 dB (~0.501x).
	gainDB := planLoudnessGainDB(trackLoudness{measuredLUFS: -14.0 + 6.0}, -14.0, sr, 2)
	if math.Abs(gainDB-(-6.0)) > 0.01 {
		t.Fatalf("gainDB = %f, want -6.0", gainDB)
	}
	// Very quiet metadata should clamp to maxLoudnessBoostDB (+6 dB).
	boostDB := planLoudnessGainDB(trackLoudness{measuredLUFS: -34.0}, -14.0, sr, 2)
	if math.Abs(boostDB-maxLoudnessBoostDB) > 0.01 {
		t.Fatalf("boostDB = %f, want %f", boostDB, maxLoudnessBoostDB)
	}
	// Very loud metadata should clamp to minLoudnessGainDB (-15 dB).
	cutDB := planLoudnessGainDB(trackLoudness{measuredLUFS: 10.0}, -14.0, sr, 2)
	if math.Abs(cutDB-minLoudnessGainDB) > 0.01 {
		t.Fatalf("cutDB = %f, want %f", cutDB, minLoudnessGainDB)
	}

	// Live BS.1770-4 measurement without metadata.
	var measuredID string
	var measuredVal trackLoudness
	ctrl := newDSPController(func(trackID string, m trackLoudness) {
		measuredID = trackID
		measuredVal = m
	})
	ctrl.Update(domain.DefaultEqualizerSettings(), true, -14.0, "flac-track", nil)
	dec := newDSPAudioDecoder(newStereoSineDecoder(sr, sr*2, 1000, 0.5), ctrl)
	_ = readAllDecoded(t, dec)

	if measuredID != "flac-track" || !measuredVal.hasTruePeak {
		t.Fatalf("expected live BS.1770-4 measurement for flac-track, got id=%q val=%+v", measuredID, measuredVal)
	}
	if measuredVal.measuredLUFS > 0 || measuredVal.measuredLUFS < -30 {
		t.Fatalf("unexpected measuredLUFS: %f", measuredVal.measuredLUFS)
	}
	if st := ctrl.Status(); !st.Enabled || !st.HasMeasurement {
		t.Fatalf("expected active loudness status with measurement, got %+v", st)
	}
}

func TestEnginePerSongEqualizerAndStreamLoudness(t *testing.T) {
	globalEQ := domain.EqualizerSettings{Enabled: true, Mode: domain.EqualizerModeDynamic, ToneX: 2}
	customEQ := domain.EqualizerSettings{Enabled: true, Mode: domain.EqualizerModeManual, Bands: [7]float64{6, 4, 1.5, 0, 0, 0, 0}}

	eng := NewEngine(nil, nil, domain.LibrarySnapshot{
		Queue:                 []domain.Track{{ID: "songA", Title: "A"}, {ID: "songB", Title: "B"}},
		QueueIndex:            0,
		Equalizer:             globalEQ,
		TrackEqualizers:       map[string]domain.EqualizerSettings{"songA": customEQ},
		LoudnessNormalization: true,
		LoudnessTargetLUFS:    -16.0,
	})
	defer eng.Close()

	cfg := eng.dsp.config.Load()
	if cfg == nil || cfg.eq != customEQ {
		t.Fatalf("expected songA custom EQ %+v, got %+v", customEQ, cfg)
	}
	if !cfg.loudnessEnabled || cfg.loudnessTargetLUFS != -16.0 {
		t.Fatalf("expected loudness enabled at -16 LUFS, got %+v", cfg)
	}

	// Switch active track to songB (no custom EQ) and verify fallback to globalEQ.
	eng.mu.Lock()
	eng.index = 1
	eng.activeTrack = domain.Track{ID: "songB", Title: "B"}
	eng.syncDSPLocked()
	eng.mu.Unlock()

	cfg = eng.dsp.config.Load()
	if cfg == nil || cfg.eq != globalEQ {
		t.Fatalf("expected songB to fall back to global EQ %+v, got %+v", globalEQ, cfg)
	}

	// Recording YT LoudnessDB updates active DSP config immediately.
	ldb := 4.5
	eng.recordStreamLoudness("songB", &extraction.ExtractedStream{LoudnessDB: &ldb})
	cfg = eng.dsp.config.Load()
	if cfg == nil || cfg.known == nil || math.Abs(cfg.known.measuredLUFS-(-9.5)) > 0.01 {
		t.Fatalf("expected recorded measuredLUFS=-9.5 for songB, got %+v", cfg)
	}
}

func TestDSPRamHistoryRewindAndImmediateEQUpdate(t *testing.T) {
	const sr = 48000
	inner := newStereoSineDecoder(sr, sr*5, 1000, 0.35)
	var measureCalls int
	ctrl := newDSPController(func(trackID string, m trackLoudness) {
		measureCalls++
	})
	ctrl.Update(domain.DefaultEqualizerSettings(), true, -14.0, "ram1", nil)
	dec := newDSPAudioDecoder(inner, ctrl)

	// Decode 2 seconds into history (flat bypass).
	buf := make([]float32, 2048)
	var decoded int
	for decoded < sr*2 {
		n, err := dec.Read(buf)
		if err != nil {
			t.Fatalf("initial read: %v", err)
		}
		decoded += n / 2
	}
	if dec.histEndFrame != int64(decoded) {
		t.Fatalf("histEndFrame = %d, want %d", dec.histEndFrame, decoded)
	}
	callsBeforeRewind := measureCalls

	// Rewind inside the 3-second RAM window while still flat to measure loudness-normalized baseline
	// and confirm RAM rewind does not double-feed the loudness meter.
	rewindFrame := int64(sr)
	if err := dec.SetPosition(rewindFrame); err != nil {
		t.Fatalf("SetPosition baseline RAM rewind: %v", err)
	}
	if inner.seekCalls != 0 {
		t.Fatalf("expected baseline RAM rewind to skip inner.SetPosition, got %d calls", inner.seekCalls)
	}
	baseline := make([]float32, 4096)
	if n, err := dec.Read(baseline); err != nil || n != len(baseline) {
		t.Fatalf("baseline read: n=%d err=%v", n, err)
	}
	if measureCalls != callsBeforeRewind {
		t.Fatalf("expected RAM rewind not to feed loudness meter (before=%d after=%d)", callsBeforeRewind, measureCalls)
	}
	baselineRMS := channelRMS(baseline, 0, 0)

	// Rewind again inside the 3-second RAM window with a newly enabled +12 dB 1 kHz peaking boost
	// (net +6 dB after -6 dB half-peak preamp, ~2.0x baseline RMS).
	ctrl.Update(domain.EqualizerSettings{
		Enabled: true,
		Mode:    domain.EqualizerModeManual,
		Bands:   [domain.EqualizerBandCount]float64{0, 0, 0, 12, 0, 0, 0},
	}, true, -14.0, "ram1", nil)
	if err := dec.SetPosition(rewindFrame); err != nil {
		t.Fatalf("SetPosition EQ RAM rewind: %v", err)
	}
	if inner.seekCalls != 0 {
		t.Fatalf("expected EQ RAM rewind to skip inner.SetPosition, got %d calls", inner.seekCalls)
	}

	// Next read must serve from history with new EQ immediately active and no meter double-feed.
	replayed := make([]float32, 4096)
	n, err := dec.Read(replayed)
	if err != nil || n != len(replayed) {
		t.Fatalf("replayed read: n=%d err=%v", n, err)
	}
	if measureCalls != callsBeforeRewind {
		t.Fatalf("expected EQ RAM rewind not to feed loudness meter (before=%d after=%d)", callsBeforeRewind, measureCalls)
	}
	if dec.xfadeLeft != 0 || dec.prevEQ != nil {
		t.Fatalf("expected RAM rewind to snap EQ with no crossfade, got xfadeLeft=%d prevEQ=%v", dec.xfadeLeft, dec.prevEQ)
	}
	for i, v := range replayed {
		if math.IsNaN(float64(v)) || math.IsInf(float64(v), 0) {
			t.Fatalf("non-finite sample %d after RAM rewind", i)
		}
	}
	eqRMS := channelRMS(replayed, 0, 0)
	if eqRMS <= baselineRMS*1.5 {
		t.Fatalf("expected immediate 1 kHz boost after RAM rewind (eqRMS=%f baselineRMS=%f)", eqRMS, baselineRMS)
	}

	// Drain back past histEndFrame and verify seamless continuation from inner.
	for dec.readFrame < int64(decoded)+4096 {
		if _, err := dec.Read(buf); err != nil {
			t.Fatalf("resume read: %v", err)
		}
	}
	if inner.seekCalls != 0 {
		t.Fatalf("expected inner.SetPosition still uncalled after resuming, got %d", inner.seekCalls)
	}

	// Seek outside the 3-second RAM window must delegate to inner.SetPosition.
	if err := dec.SetPosition(sr * 4); err != nil {
		t.Fatalf("SetPosition outside RAM window: %v", err)
	}
	if inner.seekCalls != 1 {
		t.Fatalf("expected outer seek to call inner.SetPosition once, got %d", inner.seekCalls)
	}
}

func TestEngineDSPFlushThrottleAndClose(t *testing.T) {
	eng := NewEngine(nil, nil, domain.LibrarySnapshot{
		Queue:      []domain.Track{{ID: "t1", Title: "One"}},
		QueueIndex: 0,
	})
	// Simulate an armed flush timer and verify Close cancels it cleanly.
	eng.mu.Lock()
	eng.lastDSPFlushAt = time.Now()
	eng.dspFlushTimer = time.AfterFunc(10*time.Second, func() {})
	eng.mu.Unlock()

	eng.SetEqualizer(domain.EqualizerSettings{Enabled: true, Mode: domain.EqualizerModeDynamic, ToneX: 3}, nil)
	eng.SetLoudnessNormalization(true, -16.0)
	eng.Close()

	eng.mu.Lock()
	timerLeft := eng.dspFlushTimer
	eng.mu.Unlock()
	if timerLeft != nil {
		t.Fatal("expected Close to cancel and clear dspFlushTimer")
	}
}
