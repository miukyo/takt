package domain

import "testing"

func TestFormatSampleRate(t *testing.T) {
	tests := []struct {
		hz   int
		want string
	}{
		{0, ""},
		{-44100, ""},
		{48000, "48 kHz"},
		{44100, "44.1 kHz"},
		{96000, "96 kHz"},
		{88200, "88.2 kHz"},
		{22050, "22.05 kHz"},
		{192000, "192 kHz"},
	}
	for _, tc := range tests {
		if got := FormatSampleRate(tc.hz); got != tc.want {
			t.Errorf("FormatSampleRate(%d) = %q, want %q", tc.hz, got, tc.want)
		}
	}
}

func TestFormatBitrate(t *testing.T) {
	tests := []struct {
		kbps int
		want string
	}{
		{0, ""},
		{-128, ""},
		{128, "128 kbps"},
		{256, "256 kbps"},
		{999, "999 kbps"},
		{1000, "1,000 kbps"},
		{1411, "1,411 kbps"},
		{2840, "2,840 kbps"},
		{10000, "10,000 kbps"},
	}
	for _, tc := range tests {
		if got := FormatBitrate(tc.kbps); got != tc.want {
			t.Errorf("FormatBitrate(%d) = %q, want %q", tc.kbps, got, tc.want)
		}
	}
}

func TestAudioQualityFormatting(t *testing.T) {
	var empty AudioQuality
	if empty.Valid() {
		t.Fatal("zero AudioQuality must not be valid")
	}
	if got := empty.Tooltip(); got != "" {
		t.Fatalf("empty.Tooltip() = %q, want empty", got)
	}
	if got := empty.CompactBadge(); got != "" {
		t.Fatalf("empty.CompactBadge() = %q, want empty", got)
	}
	if got := empty.FullBadge(); got != "" {
		t.Fatalf("empty.FullBadge() = %q, want empty", got)
	}
	if got := empty.ChannelsDisplay(); got != "" {
		t.Fatalf("empty.ChannelsDisplay() = %q, want empty", got)
	}

	hires := AudioQuality{
		Tier:         AudioQualityHiRes,
		Codec:        "FLAC",
		Container:    "FLAC",
		BitrateKbps:  2840,
		SampleRateHz: 96000,
		BitDepth:     24,
		Channels:     2,
		Lossless:     true,
		Source:       "Monochrome",
		Transport:    "Direct",
	}
	if !hires.Valid() {
		t.Fatal("hires must be valid")
	}
	if hires.TierLabel() != "Hi-Res Lossless" {
		t.Errorf("hires.TierLabel() = %q", hires.TierLabel())
	}
	if hires.CompactBadge() != "Hi-Res" {
		t.Errorf("hires.CompactBadge() = %q", hires.CompactBadge())
	}
	if hires.FullBadge() != "Hi-Res · 24-bit/96 kHz" {
		t.Errorf("hires.FullBadge() = %q", hires.FullBadge())
	}
	if hires.FormatDisplay() != "FLAC" {
		t.Errorf("hires.FormatDisplay() = %q", hires.FormatDisplay())
	}
	if hires.SpecSummary() != "24-bit / 96 kHz FLAC" {
		t.Errorf("hires.SpecSummary() = %q", hires.SpecSummary())
	}
	if hires.ChannelsDisplay() != "Stereo" {
		t.Errorf("hires.ChannelsDisplay() = %q", hires.ChannelsDisplay())
	}
	if hires.SourceDisplay() != "Monochrome" {
		t.Errorf("hires.SourceDisplay() = %q", hires.SourceDisplay())
	}
	if want := "Hi-Res Lossless · 24-bit / 96 kHz FLAC · Monochrome"; hires.Tooltip() != want {
		t.Errorf("hires.Tooltip() = %q, want %q", hires.Tooltip(), want)
	}

	hiresRateOnly := AudioQuality{
		Tier:         AudioQualityHiRes,
		Codec:        "FLAC",
		SampleRateHz: 96000,
		Lossless:     true,
	}
	if got := hiresRateOnly.FullBadge(); got != "Hi-Res · 96 kHz" {
		t.Errorf("hiresRateOnly.FullBadge() = %q", got)
	}
	hiresMinimal := AudioQuality{Tier: AudioQualityHiRes, Codec: "FLAC", Lossless: true}
	if got := hiresMinimal.FullBadge(); got != "Hi-Res Lossless" {
		t.Errorf("hiresMinimal.FullBadge() = %q", got)
	}

	cdLossless := AudioQuality{
		Tier:         AudioQualityLossless,
		Codec:        "FLAC",
		Container:    "FLAC",
		BitrateKbps:  912,
		SampleRateHz: 44100,
		BitDepth:     16,
		Channels:     2,
		Lossless:     true,
		Source:       "Monochrome",
	}
	if cdLossless.CompactBadge() != "Lossless" {
		t.Errorf("cdLossless.CompactBadge() = %q", cdLossless.CompactBadge())
	}
	if cdLossless.FullBadge() != "Lossless · 16-bit/44.1 kHz" {
		t.Errorf("cdLossless.FullBadge() = %q", cdLossless.FullBadge())
	}
	cdMinimal := AudioQuality{Tier: AudioQualityLossless, Codec: "FLAC", Lossless: true}
	if cdMinimal.FullBadge() != "Lossless" {
		t.Errorf("cdMinimal.FullBadge() = %q", cdMinimal.FullBadge())
	}

	aacHigh := AudioQuality{
		Tier:         AudioQualityHigh,
		Codec:        "AAC-LC",
		Container:    "MP4",
		BitrateKbps:  256,
		SampleRateHz: 44100,
		Channels:     2,
		Lossless:     false,
		Source:       "YouTube Music",
		Transport:    "Direct",
		Itag:         141,
	}
	if aacHigh.ShortCodec() != "AAC" {
		t.Errorf("aacHigh.ShortCodec() = %q", aacHigh.ShortCodec())
	}
	if aacHigh.CompactBadge() != "AAC 256" {
		t.Errorf("aacHigh.CompactBadge() = %q", aacHigh.CompactBadge())
	}
	if aacHigh.FullBadge() != "AAC · 256 kbps" {
		t.Errorf("aacHigh.FullBadge() = %q", aacHigh.FullBadge())
	}
	if aacHigh.FormatDisplay() != "AAC-LC (MP4)" {
		t.Errorf("aacHigh.FormatDisplay() = %q", aacHigh.FormatDisplay())
	}
	if aacHigh.SpecSummary() != "256 kbps · 44.1 kHz AAC-LC" {
		t.Errorf("aacHigh.SpecSummary() = %q", aacHigh.SpecSummary())
	}

	aacSabr := AudioQuality{
		Tier:         AudioQualityStandard,
		Codec:        "AAC-LC",
		Container:    "MP4",
		BitrateKbps:  128,
		SampleRateHz: 44100,
		Channels:     6,
		Source:       "YouTube Music",
		Transport:    "SABR",
		Itag:         140,
	}
	if aacSabr.TierLabel() != "Standard Quality" {
		t.Errorf("aacSabr.TierLabel() = %q", aacSabr.TierLabel())
	}
	if aacSabr.SourceDisplay() != "YouTube Music (SABR)" {
		t.Errorf("aacSabr.SourceDisplay() = %q", aacSabr.SourceDisplay())
	}
	if aacSabr.ChannelsDisplay() != "5.1 Surround" {
		t.Errorf("aacSabr.ChannelsDisplay() = %q", aacSabr.ChannelsDisplay())
	}
	if got := (AudioQuality{Channels: 1}).ChannelsDisplay(); got != "Mono" {
		t.Errorf("Mono ChannelsDisplay = %q", got)
	}
	if got := (AudioQuality{Channels: 8}).ChannelsDisplay(); got != "7.1 Surround" {
		t.Errorf("7.1 ChannelsDisplay = %q", got)
	}
	if got := (AudioQuality{Channels: 4}).ChannelsDisplay(); got != "4 Channels" {
		t.Errorf("4ch ChannelsDisplay = %q", got)
	}
	if got := (AudioQuality{Tier: AudioQualityStandard, Codec: "Opus"}).CompactBadge(); got != "Opus" {
		t.Errorf("Opus no-bitrate CompactBadge = %q", got)
	}
	if got := (AudioQuality{Tier: AudioQualityStandard, Codec: "Opus"}).FullBadge(); got != "Opus" {
		t.Errorf("Opus no-bitrate FullBadge = %q", got)
	}
}
