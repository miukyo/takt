package domain

import (
	"fmt"
	"strings"
)

// Android audio output preferences persisted in LibrarySnapshot.
const (
	BitPerfectModeOff       = "off"
	BitPerfectModeAuto      = "auto"
	BitPerfectModeUSB       = "usb_android"
	BitPerfectModeExclusive = "exclusive"

	PrecisionModeAuto    = "auto"
	PrecisionModePCM16   = "pcm16"
	PrecisionModeFloat32 = "float32"

	OutputDeviceKindDefault   = "default"
	OutputDeviceKindPhone     = "phone"
	OutputDeviceKindWired     = "wired"
	OutputDeviceKindUSB       = "usb"
	OutputDeviceKindBluetooth = "bluetooth"
	OutputDeviceKindHDMI      = "hdmi"

	OutputTransportAudioTrack      = "audiotrack"
	OutputTransportDirectPCM       = "direct_pcm"
	OutputTransportBitPerfectUSB   = "bit_perfect_usb"
	OutputTransportAAudioExclusive = "aaudio_exclusive"
)

// AudioOutputPrefs stores user preferences for Android native audio output.
type AudioOutputPrefs struct {
	PreferredDeviceID int32  `json:"preferredDeviceId,omitempty"`
	BitPerfectMode    string `json:"bitPerfectMode,omitempty"`
	PrecisionMode     string `json:"precisionMode,omitempty"`
}

// Normalized returns prefs with canonical valid mode values.
func (p AudioOutputPrefs) Normalized() AudioOutputPrefs {
	if p.PreferredDeviceID < 0 {
		p.PreferredDeviceID = 0
	}
	switch strings.ToLower(strings.TrimSpace(p.BitPerfectMode)) {
	case BitPerfectModeAuto:
		p.BitPerfectMode = BitPerfectModeAuto
	case BitPerfectModeUSB:
		p.BitPerfectMode = BitPerfectModeUSB
	case BitPerfectModeExclusive:
		p.BitPerfectMode = BitPerfectModeExclusive
	default:
		p.BitPerfectMode = BitPerfectModeOff
	}
	switch strings.ToLower(strings.TrimSpace(p.PrecisionMode)) {
	case PrecisionModePCM16:
		p.PrecisionMode = PrecisionModePCM16
	case PrecisionModeFloat32:
		p.PrecisionMode = PrecisionModeFloat32
	default:
		p.PrecisionMode = PrecisionModeAuto
	}
	return p
}

// AudioOutputDevice describes a discovered Android audio output sink.
type AudioOutputDevice struct {
	ID                 int32
	Name               string
	Kind               string
	Active             bool
	SupportedRates     []int
	MaxBitDepth        int
	SupportsFloat      bool
	SupportsDirect     bool
	SupportsBitPerfect bool
}

// CapabilitySummary formats a concise description of a device's audio capabilities.
func (d AudioOutputDevice) CapabilitySummary() string {
	var parts []string
	if d.Kind == OutputDeviceKindPhone {
		parts = append(parts, "Safe 16-bit")
	} else if d.MaxBitDepth > 0 {
		parts = append(parts, fmt.Sprintf("Up to %d-bit", d.MaxBitDepth))
	}
	if len(d.SupportedRates) > 0 {
		maxRate := d.SupportedRates[len(d.SupportedRates)-1]
		if sr := FormatSampleRate(maxRate); sr != "" {
			parts = append(parts, sr)
		}
	}
	if d.SupportsBitPerfect {
		parts = append(parts, "Bit-Perfect")
	} else if d.SupportsDirect {
		parts = append(parts, "Direct PCM")
	} else if d.SupportsFloat {
		parts = append(parts, "Float32")
	}
	return strings.Join(parts, " · ")
}

// AudioOutputStatus reports the live Android output pipeline state.
type AudioOutputStatus struct {
	Active           bool
	DeviceID         int32
	DeviceName       string
	DeviceKind       string
	Transport        string
	OutputFormat     string
	OutputSampleRate int
	OutputBitDepth   int
	SourceSampleRate int
	SourceBitDepth   int
	BitPerfect       bool
	DirectPath       bool
	DSPBypassed      bool
	FallbackReason   string
}

// TransportLabel returns a user-facing label for the active audio transport.
func (s AudioOutputStatus) TransportLabel() string {
	switch s.Transport {
	case OutputTransportBitPerfectUSB:
		return "Bit-Perfect USB"
	case OutputTransportAAudioExclusive:
		return "AAudio Exclusive"
	case OutputTransportDirectPCM:
		return "Direct PCM"
	default:
		return "AudioTrack"
	}
}

// FormatLabel returns a user-facing label for the negotiated PCM format.
func (s AudioOutputStatus) FormatLabel() string {
	switch s.OutputFormat {
	case "float32":
		return "32-bit float"
	case "pcm32":
		return "32-bit"
	case "pcm24":
		return "24-bit"
	case "pcm16":
		return "16-bit"
	default:
		if s.OutputBitDepth > 0 {
			return fmt.Sprintf("%d-bit", s.OutputBitDepth)
		}
		return ""
	}
}

// PipelineSummary formats transport, sample rate, and precision for compact readouts.
func (s AudioOutputStatus) PipelineSummary() string {
	var parts []string
	parts = append(parts, s.TransportLabel())
	if sr := FormatSampleRate(s.OutputSampleRate); sr != "" {
		parts = append(parts, sr)
	}
	if fmtLabel := s.FormatLabel(); fmtLabel != "" {
		parts = append(parts, fmtLabel)
	}
	return strings.Join(parts, " · ")
}
