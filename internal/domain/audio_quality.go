package domain

import (
	"fmt"
	"strings"
)

// AudioQualityTier classifies the active playback stream's fidelity tier.
type AudioQualityTier uint8

const (
	AudioQualityUnknown AudioQualityTier = iota
	AudioQualityStandard
	AudioQualityHigh
	AudioQualityLossless
	AudioQualityHiRes
)

// AudioQuality holds immutable, comparable metadata describing the active audio stream.
type AudioQuality struct {
	Tier         AudioQualityTier
	Codec        string
	Container    string
	BitrateKbps  int
	SampleRateHz int
	BitDepth     int
	Channels     int
	Lossless     bool
	Source       string
	Transport    string
	Itag         int
}

// Valid reports whether q describes a resolved audio stream.
func (q AudioQuality) Valid() bool {
	return q.Codec != "" || q.Tier != AudioQualityUnknown
}

// TierLabel returns the human-readable fidelity classification label.
func (q AudioQuality) TierLabel() string {
	switch q.Tier {
	case AudioQualityHiRes:
		return "Hi-Res Lossless"
	case AudioQualityLossless:
		return "Lossless"
	case AudioQualityHigh:
		return "High Quality"
	case AudioQualityStandard:
		return "Standard Quality"
	default:
		return ""
	}
}

// ShortCodec returns a compact codec label suitable for tight UI badges.
func (q AudioQuality) ShortCodec() string {
	if q.Codec == "AAC-LC" {
		return "AAC"
	}
	return q.Codec
}

// CompactBadge returns the concise badge text displayed in the bottom PlayerBar.
func (q AudioQuality) CompactBadge() string {
	switch q.Tier {
	case AudioQualityHiRes:
		return "Hi-Res"
	case AudioQualityLossless:
		return "Lossless"
	default:
		codec := q.ShortCodec()
		if q.BitrateKbps > 0 && codec != "" {
			return fmt.Sprintf("%s %d", codec, q.BitrateKbps)
		}
		if q.BitrateKbps > 0 {
			return fmt.Sprintf("%d", q.BitrateKbps)
		}
		return codec
	}
}

// FullBadge returns the expanded badge text displayed in Full View.
func (q AudioQuality) FullBadge() string {
	switch q.Tier {
	case AudioQualityHiRes:
		if spec := formatLosslessSpec(q.BitDepth, q.SampleRateHz); spec != "" {
			return "Hi-Res · " + spec
		}
		return "Hi-Res Lossless"
	case AudioQualityLossless:
		if spec := formatLosslessSpec(q.BitDepth, q.SampleRateHz); spec != "" {
			return "Lossless · " + spec
		}
		return "Lossless"
	default:
		codec := q.ShortCodec()
		if q.BitrateKbps > 0 && codec != "" {
			return codec + " · " + FormatBitrate(q.BitrateKbps)
		}
		if q.BitrateKbps > 0 {
			return FormatBitrate(q.BitrateKbps)
		}
		return codec
	}
}

func formatLosslessSpec(bitDepth, sampleRateHz int) string {
	sr := FormatSampleRate(sampleRateHz)
	switch {
	case bitDepth > 0 && sr != "":
		return fmt.Sprintf("%d-bit/%s", bitDepth, sr)
	case sr != "":
		return sr
	case bitDepth > 0:
		return fmt.Sprintf("%d-bit", bitDepth)
	default:
		return ""
	}
}

// FormatDisplay returns the codec and container name when they differ.
func (q AudioQuality) FormatDisplay() string {
	if q.Container != "" && q.Codec != "" && !strings.EqualFold(q.Container, q.Codec) {
		return q.Codec + " (" + q.Container + ")"
	}
	if q.Codec != "" {
		return q.Codec
	}
	return q.Container
}

// SpecSummary returns a compact single-line technical summary of the stream.
func (q AudioQuality) SpecSummary() string {
	if q.Lossless {
		var parts []string
		if q.BitDepth > 0 {
			parts = append(parts, fmt.Sprintf("%d-bit", q.BitDepth))
		}
		if sr := FormatSampleRate(q.SampleRateHz); sr != "" {
			parts = append(parts, sr)
		}
		base := strings.Join(parts, " / ")
		if base != "" && q.Codec != "" {
			return base + " " + q.Codec
		}
		if base != "" {
			return base
		}
		return q.Codec
	}
	var parts []string
	if br := FormatBitrate(q.BitrateKbps); br != "" {
		parts = append(parts, br)
	}
	if sr := FormatSampleRate(q.SampleRateHz); sr != "" {
		parts = append(parts, sr)
	}
	base := strings.Join(parts, " · ")
	if base != "" && q.Codec != "" {
		return base + " " + q.Codec
	}
	if base != "" {
		return base
	}
	return q.Codec
}

// ChannelsDisplay returns a readable channel layout label.
func (q AudioQuality) ChannelsDisplay() string {
	switch q.Channels {
	case 1:
		return "Mono"
	case 2:
		return "Stereo"
	case 6:
		return "5.1 Surround"
	case 8:
		return "7.1 Surround"
	default:
		if q.Channels > 2 {
			return fmt.Sprintf("%d Channels", q.Channels)
		}
		return ""
	}
}

// SourceDisplay returns the audio source including transport when SABR is used.
func (q AudioQuality) SourceDisplay() string {
	if q.Source == "YouTube Music" && q.Transport == "SABR" {
		return "YouTube Music (SABR)"
	}
	return q.Source
}

// Tooltip returns a concise hover summary of tier, technical spec, and source.
func (q AudioQuality) Tooltip() string {
	var parts []string
	for _, p := range []string{q.TierLabel(), q.SpecSummary(), q.SourceDisplay()} {
		if p != "" {
			parts = append(parts, p)
		}
	}
	return strings.Join(parts, " · ")
}

// FormatSampleRate renders sample rate in Hz as a compact kHz label.
func FormatSampleRate(hz int) string {
	if hz <= 0 {
		return ""
	}
	if hz%1000 == 0 {
		return fmt.Sprintf("%d kHz", hz/1000)
	}
	if hz%100 == 0 {
		return fmt.Sprintf("%.1f kHz", float64(hz)/1000.0)
	}
	s := fmt.Sprintf("%.2f", float64(hz)/1000.0)
	s = strings.TrimRight(s, "0")
	s = strings.TrimRight(s, ".")
	return s + " kHz"
}

// FormatBitrate renders bitrate in kbps with comma thousands grouping.
func FormatBitrate(kbps int) string {
	if kbps <= 0 {
		return ""
	}
	if kbps < 1000 {
		return fmt.Sprintf("%d kbps", kbps)
	}
	digits := fmt.Sprintf("%d", kbps)
	var b strings.Builder
	b.Grow(len(digits) + len(digits)/3 + 5)
	rem := len(digits) % 3
	if rem > 0 {
		b.WriteString(digits[:rem])
		if len(digits) > rem {
			b.WriteByte(',')
		}
	}
	for i := rem; i < len(digits); i += 3 {
		if i > rem {
			b.WriteByte(',')
		}
		b.WriteString(digits[i : i+3])
	}
	b.WriteString(" kbps")
	return b.String()
}
