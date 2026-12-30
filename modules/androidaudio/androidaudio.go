// Package androidaudio is a native Android audio output module providing
// device routing, Direct PCM probing, Android 14+ bit-perfect USB mixer
// negotiation, and NDK AAudio exclusive playback.
package androidaudio

import (
	"io"

	"github.com/egoist/mygo/native"
)

// Errors returned by the Android audio backend.
var (
	ErrNoDevice          = native.NewError("no_device")
	ErrDisconnected      = native.NewError("disconnected")
	ErrUnsupportedFormat = native.NewError("unsupported_format")
)

// DeviceKind classifies an Android audio output sink.
type DeviceKind string

const (
	DeviceSystemDefault DeviceKind = "default"
	DevicePhone         DeviceKind = "phone"
	DeviceWired         DeviceKind = "wired"
	DeviceUSB           DeviceKind = "usb"
	DeviceBluetooth     DeviceKind = "bluetooth"
	DeviceHDMI          DeviceKind = "hdmi"
)

// BitPerfectMode selects how aggressively lossless tracks attempt direct or exclusive output.
type BitPerfectMode string

const (
	BitPerfectOff        BitPerfectMode = "off"
	BitPerfectAuto       BitPerfectMode = "auto"
	BitPerfectUSBAndroid BitPerfectMode = "usb_android"
	BitPerfectExclusive  BitPerfectMode = "exclusive"
)

// PrecisionMode selects the target PCM encoding for standard AudioTrack output on external routes.
type PrecisionMode string

const (
	PrecisionAuto    PrecisionMode = "auto"
	PrecisionPCM16   PrecisionMode = "pcm16"
	PrecisionFloat32 PrecisionMode = "float32"
)

// SampleFormat identifies the interleaved little-endian PCM encoding expected by Stream.Write.
type SampleFormat string

const (
	FormatPCM16   SampleFormat = "pcm16"
	FormatPCM24   SampleFormat = "pcm24"
	FormatPCM32   SampleFormat = "pcm32"
	FormatFloat32 SampleFormat = "float32"
)

// TransportKind identifies the underlying Android audio transport path in use.
type TransportKind string

const (
	TransportAudioTrack      TransportKind = "audiotrack"
	TransportDirectPCM       TransportKind = "direct_pcm"
	TransportBitPerfectUSB   TransportKind = "bit_perfect_usb"
	TransportAAudioExclusive TransportKind = "aaudio_exclusive"
)

// OutputDevice describes a discovered Android audio output sink and its probed capabilities.
type OutputDevice struct {
	ID                 int32
	Name               string
	Kind               DeviceKind
	Active             bool
	SupportedRates     []int32
	MaxBitDepth        int32
	SupportsFloat      bool
	SupportsDirect     bool
	SupportsBitPerfect bool
}

// Preferences configures output routing, bit-perfect mode, and AudioTrack precision.
type Preferences struct {
	PreferredDeviceID int32
	BitPerfectMode    BitPerfectMode
	PrecisionMode     PrecisionMode
}

// StreamConfig describes the decoded audio stream about to be opened.
type StreamConfig struct {
	SampleRate int32
	Channels   int32
	SourceBits int32
	Lossless   bool
}

// OutputStatus reports the factual runtime state of the active Android audio pipeline.
type OutputStatus struct {
	Active           bool
	DeviceID         int32
	DeviceName       string
	DeviceKind       DeviceKind
	Transport        TransportKind
	OutputFormat     SampleFormat
	OutputSampleRate int32
	OutputBitDepth   int32
	SourceSampleRate int32
	SourceBitDepth   int32
	BitPerfect       bool
	DirectPath       bool
	DSPBypassed      bool
	FallbackReason   string
}

// Engine discovers Android audio devices, manages preferences, and opens playback streams.
//
//mygo:native
type Engine interface {
	// ListOutputs returns discovered audio output sinks (excluding telephony SCO and virtual sinks).
	ListOutputs() []OutputDevice
	// WatchDevices calls onChange whenever output sinks are added, removed, or re-routed.
	WatchDevices(onChange func([]OutputDevice)) io.Closer
	// SetPreferences updates routing, bit-perfect, and precision preferences for new streams.
	SetPreferences(prefs Preferences)
	// Status returns the current runtime output pipeline status.
	Status() OutputStatus
	// WatchStatus calls onChange whenever the active output pipeline status changes.
	WatchStatus(onChange func(OutputStatus)) io.Closer
	// WatchTaskRemoved calls onRemoved when the user closes (swipes away) the app task from Recents.
	WatchTaskRemoved(onRemoved func()) io.Closer
	// OpenStream negotiates and opens an output stream for cfg.
	OpenStream(cfg StreamConfig) (Stream, error)
}

// Stream is an open Android audio output stream receiving interleaved little-endian PCM buffers.
type Stream interface {
	io.Closer
	// Write writes byteCount bytes from buf (zero-copy) and returns bytes written.
	Write(buf *native.Buffer, byteCount int32) (int32, error)
	// Play starts or resumes hardware playback.
	Play() error
	// Pause pauses hardware playback while retaining buffered frames.
	Pause() error
	// Flush drops buffered frames and resets the hardware frame counter.
	Flush() error
	// Stop stops playback and wakes any blocked Write.
	Stop() error
	// SetVolume sets linear output gain in [0, 1]; ignored when DSP/bit-perfect bypass is active.
	SetVolume(gain float32) error
	// PlayedFrames returns hardware-presented frames since open or the last Flush.
	PlayedFrames() int64
	// SetPreferredDevice re-routes the open stream live (0 for System Default).
	SetPreferredDevice(deviceID int32) error
	// Status returns this stream's negotiated output status.
	Status() OutputStatus
}
