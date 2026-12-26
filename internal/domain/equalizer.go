package domain

import (
	"fmt"
	"math"
	"strings"
)

// Equalizer mode and parameter bounds matching Takt's Dynamic and Manual EQ layouts.
const (
	EqualizerModeDynamic = "dynamic"
	EqualizerModeManual  = "manual"

	EqualizerBandCount    = 7
	EqualizerMinGainDB    = -12.0
	EqualizerMaxGainDB    = 12.0
	EqualizerStepDB       = 0.5
	EqualizerZeroDetentDB = 0.6

	EqualizerToneMin    = -5
	EqualizerToneMax    = 5
	EqualizerToneStepDB = 1.2

	EqualizerBalanceDetent = 0.04

	DefaultLoudnessTargetLUFS = -14.0
	MinLoudnessTargetLUFS     = -23.0
	MaxLoudnessTargetLUFS     = -9.0

	EqualizerPresetCustom = "Custom"
)

// EqualizerBandFreqs lists the 7 manual graphic EQ center/corner frequencies in Hz.
var EqualizerBandFreqs = [EqualizerBandCount]float64{60, 150, 400, 1000, 2500, 6000, 14000}

// EqualizerBandLabels lists the compact frequency labels displayed under each manual fader.
var EqualizerBandLabels = [EqualizerBandCount]string{"60", "150", "400", "1k", "2.5k", "6k", "14k"}

// EqualizerSettings stores global or per-song equalizer tuning and stereo balance.
type EqualizerSettings struct {
	Enabled bool                        `json:"enabled,omitempty"`
	Mode    string                      `json:"mode,omitempty"`
	ToneX   int                         `json:"toneX,omitempty"`
	ToneY   int                         `json:"toneY,omitempty"`
	Focused bool                        `json:"focused,omitempty"`
	Bands   [EqualizerBandCount]float64 `json:"bands,omitempty"`
	Balance float64                     `json:"balance,omitempty"`
}

// EqualizerPreset defines one named manual 7-band equalizer preset.
type EqualizerPreset struct {
	Name  string
	Bands [EqualizerBandCount]float64
}

// EqualizerPresets lists the built-in manual equalizer presets.
var EqualizerPresets = []EqualizerPreset{
	{Name: "Flat", Bands: [EqualizerBandCount]float64{0, 0, 0, 0, 0, 0, 0}},
	{Name: "Acoustic", Bands: [EqualizerBandCount]float64{3, 1.5, 0, 1.5, 2.5, 2, 1}},
	{Name: "Bass Boost", Bands: [EqualizerBandCount]float64{6, 4, 1.5, 0, 0, 0, 0}},
	{Name: "Bass Cut", Bands: [EqualizerBandCount]float64{-6, -4, -1.5, 0, 0, 0, 0}},
	{Name: "Vocal", Bands: [EqualizerBandCount]float64{-3, -1.5, 1, 3.5, 3, 1, -1}},
	{Name: "Treble Boost", Bands: [EqualizerBandCount]float64{0, 0, 0, 0, 1.5, 3.5, 5}},
	{Name: "Treble Cut", Bands: [EqualizerBandCount]float64{0, 0, 0, 0, -1.5, -3.5, -5}},
	{Name: "Loudness", Bands: [EqualizerBandCount]float64{6, 3.5, 0, -1.5, -1, 2, 5}},
	{Name: "Spoken Word", Bands: [EqualizerBandCount]float64{-5, -2.5, 1.5, 4, 3.5, 1.5, -2}},
	{Name: "Electronic", Bands: [EqualizerBandCount]float64{5, 3, -1, 0, 1, 3, 4}},
	{Name: "Rock", Bands: [EqualizerBandCount]float64{4, 2.5, -1, -1.5, 1, 3, 3.5}},
	{Name: "Hip-Hop", Bands: [EqualizerBandCount]float64{6, 4, 0.5, -1, 0.5, 2, 2.5}},
	{Name: "Jazz", Bands: [EqualizerBandCount]float64{3, 1.5, 0, 1, 1.5, 2, 2.5}},
	{Name: "Classical", Bands: [EqualizerBandCount]float64{3, 2, 0, 0, 1, 2.5, 3}},
	{Name: "Small Speakers", Bands: [EqualizerBandCount]float64{5, 4, 2, 0.5, 0, -1, -2}},
	{Name: "Late Night", Bands: [EqualizerBandCount]float64{3, 1, 0, 1.5, 1, -1, -3}},
}

// DefaultEqualizerSettings returns disabled Dynamic equalizer settings at neutral values.
func DefaultEqualizerSettings() EqualizerSettings {
	return EqualizerSettings{
		Mode: EqualizerModeDynamic,
	}
}

// Normalized returns a sanitized copy with valid mode and clamped/snapped values.
func (e EqualizerSettings) Normalized() EqualizerSettings {
	if strings.EqualFold(strings.TrimSpace(e.Mode), EqualizerModeManual) {
		e.Mode = EqualizerModeManual
	} else {
		e.Mode = EqualizerModeDynamic
	}
	e.ToneX = min(max(e.ToneX, EqualizerToneMin), EqualizerToneMax)
	e.ToneY = min(max(e.ToneY, EqualizerToneMin), EqualizerToneMax)
	for i, g := range e.Bands {
		if math.IsNaN(g) || math.IsInf(g, 0) {
			g = 0
		}
		g = min(max(g, EqualizerMinGainDB), EqualizerMaxGainDB)
		g = math.Round(g/EqualizerStepDB) * EqualizerStepDB
		if g == 0 {
			g = 0 // clear -0.0
		}
		e.Bands[i] = g
	}
	if math.IsNaN(e.Balance) || math.IsInf(e.Balance, 0) {
		e.Balance = 0
	}
	e.Balance = min(max(e.Balance, -1), 1)
	if math.Abs(e.Balance) < 0.005 {
		e.Balance = 0
	}
	return e
}

// HasShaping reports whether EQ filtering alters the frequency response.
func (e EqualizerSettings) HasShaping() bool {
	if !e.Enabled {
		return false
	}
	if e.Mode == EqualizerModeManual {
		for _, g := range e.Bands {
			if math.Abs(g) >= 0.05 {
				return true
			}
		}
		return false
	}
	return e.ToneX != 0 || e.ToneY != 0
}

// HasBalance reports whether stereo balance attenuation is active.
func (e EqualizerSettings) HasBalance() bool {
	return e.Enabled && math.Abs(e.Balance) >= 0.005
}

// Active reports whether either EQ shaping or balance trim is active.
func (e EqualizerSettings) Active() bool {
	return e.HasShaping() || e.HasBalance()
}

// Summary returns a short human-readable status label for the equalizer configuration.
func (e EqualizerSettings) Summary() string {
	n := e.Normalized()
	if !n.Enabled {
		return "Off"
	}
	if n.Mode == EqualizerModeManual {
		return MatchEqualizerPreset(n.Bands)
	}
	if n.Focused {
		return "Dynamic · Focused"
	}
	return "Dynamic"
}

// MatchEqualizerPreset returns the matching preset name within 0.05 dB, or EqualizerPresetCustom.
func MatchEqualizerPreset(bands [EqualizerBandCount]float64) string {
	for _, p := range EqualizerPresets {
		match := true
		for i := range p.Bands {
			if math.Abs(bands[i]-p.Bands[i]) > 0.05 {
				match = false
				break
			}
		}
		if match {
			return p.Name
		}
	}
	return EqualizerPresetCustom
}

// EqualizerPresetBands returns the band gains for a named preset.
func EqualizerPresetBands(name string) ([EqualizerBandCount]float64, bool) {
	for _, p := range EqualizerPresets {
		if strings.EqualFold(p.Name, strings.TrimSpace(name)) {
			return p.Bands, true
		}
	}
	return [EqualizerBandCount]float64{}, false
}

// NormalizeLoudnessTargetLUFS returns a valid loudness target LUFS, defaulting to -14.0.
func NormalizeLoudnessTargetLUFS(v float64) float64 {
	if v == 0 || math.IsNaN(v) || math.IsInf(v, 0) {
		return DefaultLoudnessTargetLUFS
	}
	return min(max(v, MinLoudnessTargetLUFS), MaxLoudnessTargetLUFS)
}

// FormatGainDB formats a signed decibel value cleanly without "-0".
func FormatGainDB(db float64) string {
	db = math.Round(db*2) / 2
	if math.Abs(db) < 0.05 {
		return "0"
	}
	if math.Abs(db-math.Round(db)) < 0.05 {
		return fmt.Sprintf("%+.0f", db)
	}
	return fmt.Sprintf("%+.1f", db)
}

// FormatSignedInt formats a signed integer with an explicit + prefix when positive.
func FormatSignedInt(v int) string {
	if v > 0 {
		return fmt.Sprintf("+%d", v)
	}
	return fmt.Sprintf("%d", v)
}
