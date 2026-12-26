package state

import (
	"path/filepath"
	"testing"

	"takt/internal/domain"
	"takt/internal/storage"
)

func TestEqualizerAndLoudnessStatePersistenceAndPerSong(t *testing.T) {
	libPath := filepath.Join(t.TempDir(), "library.json")
	lib := storage.NewStore(libPath)
	defer lib.Close()

	st := NewStore(nil, nil, nil, lib, domain.LibrarySnapshot{Volume: 0.8})
	defer st.CloseIntegrations()

	// Edit global EQ.
	st.EqScope.Set(0)
	st.UpdateEditingEqualizer(func(eq domain.EqualizerSettings) domain.EqualizerSettings {
		eq.Enabled = true
		eq.Mode = domain.EqualizerModeDynamic
		eq.ToneX = 2
		eq.ToneY = -1
		return eq
	})

	// Play track A and save a custom per-song EQ.
	st.CurrentTrack.Set(&domain.Track{ID: "trackA", Title: "Song A"})
	st.refreshActiveEqualizer()
	st.EqScope.Set(1)
	bass, _ := domain.EqualizerPresetBands("Bass Boost")
	st.UpdateEditingEqualizer(func(eq domain.EqualizerSettings) domain.EqualizerSettings {
		eq.Enabled = true
		eq.Mode = domain.EqualizerModeManual
		eq.Bands = bass
		return eq
	})
	if !st.CurrentTrackHasCustomEq.Peek() || !st.TrackHasCustomEqualizer("trackA") {
		t.Fatal("expected trackA to have a custom EQ override")
	}
	if st.ActiveEqualizer.Peek().Mode != domain.EqualizerModeManual || st.ActiveEqualizer.Peek().Bands != bass {
		t.Fatalf("expected active EQ to reflect trackA Bass Boost, got %+v", st.ActiveEqualizer.Peek())
	}

	// Switch to track B (no custom EQ) and verify active EQ reverts to global.
	st.CurrentTrack.Set(&domain.Track{ID: "trackB", Title: "Song B"})
	st.refreshActiveEqualizer()
	if st.CurrentTrackHasCustomEq.Peek() {
		t.Fatal("expected trackB to inherit global EQ")
	}
	if st.ActiveEqualizer.Peek().Mode != domain.EqualizerModeDynamic || st.ActiveEqualizer.Peek().ToneX != 2 {
		t.Fatalf("expected active EQ to fall back to global, got %+v", st.ActiveEqualizer.Peek())
	}

	// Enable loudness normalization and change target LUFS.
	st.SetLoudnessNormalization(true)
	st.SetLoudnessTargetLUFS(-16.0)

	// Wait for async writes by closing store, then reload in a fresh Store.
	lib.Close()
	lib2 := storage.NewStore(libPath)
	defer lib2.Close()
	reloaded := lib2.Load()
	st2 := NewStore(nil, nil, nil, lib2, reloaded)
	defer st2.CloseIntegrations()

	if !st2.GlobalEqualizer.Peek().Enabled || st2.GlobalEqualizer.Peek().ToneX != 2 {
		t.Fatalf("expected persisted global EQ, got %+v", st2.GlobalEqualizer.Peek())
	}
	if !st2.TrackHasCustomEqualizer("trackA") {
		t.Fatal("expected persisted per-song EQ for trackA")
	}
	if !st2.LoudnessNormalization.Peek() || st2.LoudnessTargetLUFS.Peek() != -16.0 {
		t.Fatalf("expected persisted loudness settings, got on=%v target=%v", st2.LoudnessNormalization.Peek(), st2.LoudnessTargetLUFS.Peek())
	}

	// Reset trackA back to global.
	st2.CurrentTrack.Set(&domain.Track{ID: "trackA", Title: "Song A"})
	st2.refreshActiveEqualizer()
	st2.ResetCurrentTrackEqualizer()
	if st2.CurrentTrackHasCustomEq.Peek() || st2.TrackHasCustomEqualizer("trackA") {
		t.Fatal("expected trackA override cleared after ResetCurrentTrackEqualizer")
	}
	if st2.ActiveEqualizer.Peek().Mode != domain.EqualizerModeDynamic {
		t.Fatalf("expected active EQ to revert to global after reset, got %+v", st2.ActiveEqualizer.Peek())
	}
}
