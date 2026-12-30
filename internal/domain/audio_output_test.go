package domain

import (
	"encoding/json"
	"testing"
)

func TestAudioOutputPrefsNormalizedAndJSON(t *testing.T) {
	got := (AudioOutputPrefs{
		PreferredDeviceID: -5,
		BitPerfectMode:    "  USB_ANDROID ",
		PrecisionMode:     "Float32",
	}).Normalized()
	if got.PreferredDeviceID != 0 {
		t.Fatalf("PreferredDeviceID = %d, want 0", got.PreferredDeviceID)
	}
	if got.BitPerfectMode != BitPerfectModeUSB {
		t.Fatalf("BitPerfectMode = %q, want %q", got.BitPerfectMode, BitPerfectModeUSB)
	}
	if got.PrecisionMode != PrecisionModeFloat32 {
		t.Fatalf("PrecisionMode = %q, want %q", got.PrecisionMode, PrecisionModeFloat32)
	}

	def := (AudioOutputPrefs{BitPerfectMode: "bogus", PrecisionMode: "bogus"}).Normalized()
	if def.BitPerfectMode != BitPerfectModeOff || def.PrecisionMode != PrecisionModeAuto {
		t.Fatalf("defaults = %+v", def)
	}

	snap := LibrarySnapshot{AndroidAudioOutput: got}
	raw, err := json.Marshal(snap)
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}
	var round LibrarySnapshot
	if err := json.Unmarshal(raw, &round); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	if round.AndroidAudioOutput != got {
		t.Fatalf("round-trip = %+v, want %+v", round.AndroidAudioOutput, got)
	}
}

func TestAudioOutputStatusSummary(t *testing.T) {
	st := AudioOutputStatus{
		Active:           true,
		Transport:        OutputTransportBitPerfectUSB,
		OutputFormat:     "pcm24",
		OutputSampleRate: 96000,
		OutputBitDepth:   24,
	}
	if got := st.PipelineSummary(); got != "Bit-Perfect USB · 96 kHz · 24-bit" {
		t.Fatalf("PipelineSummary() = %q", got)
	}
}
