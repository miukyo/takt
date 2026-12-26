package storage

import (
	"path/filepath"
	"slices"
	"testing"
	"time"

	"takt/internal/domain"
)

func TestStoreSaveAndLoad(t *testing.T) {
	path := filepath.Join(t.TempDir(), "nested", "library.json")
	st := NewStore(path)

	// Missing file returns sensible defaults.
	def := st.Load()
	if def.Volume != 0.85 || def.Favorites == nil || def.Recent == nil || def.RecentSearches == nil {
		t.Fatalf("unexpected defaults: %+v", def)
	}

	snap := domain.LibrarySnapshot{
		Volume:  0.42,
		Shuffle: true,
		Repeat:  domain.RepeatAll,
		Favorites: []domain.Track{
			{ID: "vid1", Title: "Song 1", Artists: []domain.ArtistRef{{Name: "Artist 1"}}},
		},
		Recent: []domain.Track{
			{ID: "vid2", Title: "Song 2"},
		},
		RecentSearches:     []string{"ambient", "jazz"},
		Queue:              []domain.Track{{ID: "vid2", Title: "Song 2"}, {ID: "vid3", Title: "Song 3"}},
		QueueIndex:         1,
		PlaybackPositionMs: 45000,
	}
	if err := st.SaveSync(snap); err != nil {
		t.Fatalf("SaveSync failed: %v", err)
	}

	loaded := NewStore(path).Load()
	if loaded.Volume != 0.42 || !loaded.Shuffle || loaded.Repeat != domain.RepeatAll {
		t.Errorf("unexpected prefs: %+v", loaded)
	}
	if len(loaded.Favorites) != 1 || loaded.Favorites[0].ID != "vid1" {
		t.Errorf("unexpected favorites: %+v", loaded.Favorites)
	}
	if len(loaded.Recent) != 1 || loaded.Recent[0].ID != "vid2" {
		t.Errorf("unexpected recent: %+v", loaded.Recent)
	}
	if len(loaded.RecentSearches) != 2 || loaded.RecentSearches[0] != "ambient" {
		t.Errorf("unexpected searches: %+v", loaded.RecentSearches)
	}
	if len(loaded.Queue) != 2 || loaded.Queue[1].ID != "vid3" || loaded.QueueIndex != 1 || loaded.PlaybackPositionMs != 45000 {
		t.Errorf("unexpected saved playback queue: %+v", loaded)
	}
}

func TestStoreNormalizesInvalidPlaybackState(t *testing.T) {
	path := filepath.Join(t.TempDir(), "library.json")
	st := NewStore(path)
	if err := st.SaveSync(domain.LibrarySnapshot{
		Queue:              []domain.Track{{ID: "a"}, {ID: "b"}},
		QueueIndex:         99,
		PlaybackPositionMs: -5,
	}); err != nil {
		t.Fatalf("SaveSync: %v", err)
	}
	loaded := NewStore(path).Load()
	if loaded.QueueIndex != 1 || loaded.PlaybackPositionMs != 0 || len(loaded.Queue) != 2 {
		t.Fatalf("invalid playback state not normalized: %+v", loaded)
	}
	if err := st.SaveSync(domain.LibrarySnapshot{QueueIndex: 3, PlaybackPositionMs: 9000}); err != nil {
		t.Fatalf("SaveSync empty queue: %v", err)
	}
	loaded = NewStore(path).Load()
	if loaded.QueueIndex != 0 || loaded.PlaybackPositionMs != 0 || loaded.Queue == nil || len(loaded.Queue) != 0 {
		t.Fatalf("empty queue playback state not normalized: %+v", loaded)
	}
}

func TestStoreSaveSyncWinsOverPendingAsync(t *testing.T) {
	path := filepath.Join(t.TempDir(), "library.json")
	for i := 0; i < 40; i++ {
		st := NewStore(path)
		st.SaveAsync(domain.LibrarySnapshot{Volume: 0.1, Appearance: "light"})
		want := domain.LibrarySnapshot{
			Volume:                 0.42,
			Appearance:             "dark",
			DisableLyricsBlur:      true,
			HideLyricsTranslations: true,
			LyricsProviderOrder:    []string{"betterlyrics", "lrc.red"},
		}
		err := st.SaveSync(want)
		st.Close()
		if err != nil {
			t.Fatalf("SaveSync: %v", err)
		}
		loaded := NewStore(path).Load()
		if loaded.Volume != want.Volume || loaded.Appearance != want.Appearance ||
			!loaded.DisableLyricsBlur || !loaded.HideLyricsTranslations ||
			len(loaded.LyricsProviderOrder) != 2 || loaded.LyricsProviderOrder[0] != "betterlyrics" {
			t.Fatalf("SaveSync snapshot clobbered by pending async write: %+v", loaded)
		}
	}
}

func TestStoreCloseWaitsForPendingWrite(t *testing.T) {
	path := filepath.Join(t.TempDir(), "library.json")
	st := NewStore(path)
	st.SaveAsync(domain.LibrarySnapshot{Volume: 0.33})
	st.Close()

	if loaded := NewStore(path).Load(); loaded.Volume != 0.33 {
		t.Fatalf("pending write not flushed on Close: %+v", loaded)
	}

	st.SaveAsync(domain.LibrarySnapshot{Volume: 0.99})
	time.Sleep(20 * time.Millisecond)
	if loaded := NewStore(path).Load(); loaded.Volume != 0.33 {
		t.Fatalf("SaveAsync after Close wrote to disk: %+v", loaded)
	}
}

func TestStoreUnshuffledOrderRoundTripAndNormalization(t *testing.T) {
	path := filepath.Join(t.TempDir(), "library.json")
	st := NewStore(path)

	q := []domain.Track{{ID: "a"}, {ID: "b"}, {ID: "c"}, {ID: "d"}}
	order := []int{0, 2, 3, 1}
	if err := st.SaveSync(domain.LibrarySnapshot{
		Queue:           q,
		QueueIndex:      1,
		Shuffle:         true,
		UnshuffledOrder: order,
	}); err != nil {
		t.Fatalf("SaveSync valid shuffled order: %v", err)
	}
	loaded := NewStore(path).Load()
	if !slices.Equal(loaded.UnshuffledOrder, order) {
		t.Fatalf("UnshuffledOrder round-trip = %v, want %v", loaded.UnshuffledOrder, order)
	}
	order[0] = 99
	if loaded.UnshuffledOrder[0] != 0 {
		t.Fatalf("expected cloned UnshuffledOrder, got %v", loaded.UnshuffledOrder)
	}

	// Cleared when Shuffle is false.
	if err := st.SaveSync(domain.LibrarySnapshot{
		Queue:           q,
		Shuffle:         false,
		UnshuffledOrder: []int{0, 1, 2, 3},
	}); err != nil {
		t.Fatalf("SaveSync shuffle=false: %v", err)
	}
	if got := NewStore(path).Load().UnshuffledOrder; got != nil {
		t.Fatalf("expected UnshuffledOrder cleared when Shuffle=false, got %v", got)
	}

	// Cleared when queue is empty.
	if err := st.SaveSync(domain.LibrarySnapshot{
		Queue:           nil,
		Shuffle:         true,
		UnshuffledOrder: []int{0, 1},
	}); err != nil {
		t.Fatalf("SaveSync empty queue: %v", err)
	}
	if got := NewStore(path).Load().UnshuffledOrder; got != nil {
		t.Fatalf("expected UnshuffledOrder cleared for empty queue, got %v", got)
	}

	// Cleared when permutation is wrong length, out of bounds, or has duplicates.
	for _, bad := range [][]int{{0, 1}, {0, 1, 2, 4}, {0, 1, 1, 3}, {-1, 0, 1, 2}} {
		if err := st.SaveSync(domain.LibrarySnapshot{
			Queue:           q,
			Shuffle:         true,
			UnshuffledOrder: bad,
		}); err != nil {
			t.Fatalf("SaveSync bad order %v: %v", bad, err)
		}
		if got := NewStore(path).Load().UnshuffledOrder; got != nil {
			t.Fatalf("expected invalid UnshuffledOrder %v cleared, got %v", bad, got)
		}
	}
}

func TestStoreLyricsSourcesRoundTripAndNormalization(t *testing.T) {
	path := filepath.Join(t.TempDir(), "library.json")
	st := NewStore(path)

	in := map[string]string{
		" VidA ": " LRCLIB ",
		"vidA":   "lrc.red",
		"  ":     "Genius",
		"empty":  "   ",
	}
	if err := st.SaveSync(domain.LibrarySnapshot{LyricsSources: in}); err != nil {
		t.Fatalf("SaveSync valid map: %v", err)
	}
	in["vidA"] = "mutated"

	loaded := NewStore(path).Load()
	if len(loaded.LyricsSources) != 2 {
		t.Fatalf("expected 2 normalized entries, got %+v", loaded.LyricsSources)
	}
	if loaded.LyricsSources["VidA"] != "LRCLIB" || loaded.LyricsSources["vidA"] != "lrc.red" {
		t.Fatalf("expected case-sensitive trimmed entries isolated from caller mutation, got %+v", loaded.LyricsSources)
	}

	if err := st.SaveSync(domain.LibrarySnapshot{LyricsSources: map[string]string{" ": " ", "x": ""}}); err != nil {
		t.Fatalf("SaveSync blank map: %v", err)
	}
	if got := NewStore(path).Load().LyricsSources; got != nil {
		t.Fatalf("expected nil LyricsSources when all entries are blank, got %+v", got)
	}
}

func TestStoreLosslessTracksRoundTripAndNormalization(t *testing.T) {
	path := filepath.Join(t.TempDir(), "library.json")
	st := NewStore(path)

	in := []string{" TrackA ", "trackA", "TrackA", "  ", "", "TrackB"}
	if err := st.SaveSync(domain.LibrarySnapshot{LosslessTracks: in}); err != nil {
		t.Fatalf("SaveSync valid lossless tracks: %v", err)
	}
	in[0] = "mutated"

	loaded := NewStore(path).Load()
	want := []string{"TrackA", "trackA", "TrackB"}
	if !slices.Equal(loaded.LosslessTracks, want) {
		t.Fatalf("LosslessTracks = %v, want %v", loaded.LosslessTracks, want)
	}

	if err := st.SaveSync(domain.LibrarySnapshot{LosslessTracks: []string{" ", ""}}); err != nil {
		t.Fatalf("SaveSync blank lossless tracks: %v", err)
	}
	if got := NewStore(path).Load().LosslessTracks; got != nil {
		t.Fatalf("expected nil LosslessTracks when all entries blank, got %v", got)
	}
}

func TestStoreEqualizerAndLoudnessRoundTripAndNormalization(t *testing.T) {
	path := filepath.Join(t.TempDir(), "library.json")
	st := NewStore(path)

	rawGlobal := domain.EqualizerSettings{
		Enabled: true,
		Mode:    "MANUAL",
		ToneX:   99,
		ToneY:   -10,
		Bands:   [domain.EqualizerBandCount]float64{25, -20, 1.24, -0.1, 3.3, 0, 5.74},
		Balance: 1.8,
	}
	rawPerTrack := map[string]domain.EqualizerSettings{
		" SongA ": {
			Enabled: true,
			Mode:    "bogus",
			ToneX:   -3,
			ToneY:   4,
			Focused: true,
			Balance: -0.001,
		},
		"   ": {Enabled: true, ToneX: 2},
	}
	if err := st.SaveSync(domain.LibrarySnapshot{
		Equalizer:             rawGlobal,
		TrackEqualizers:       rawPerTrack,
		LoudnessNormalization: true,
		LoudnessTargetLUFS:    -40,
	}); err != nil {
		t.Fatalf("SaveSync equalizer snapshot: %v", err)
	}
	rawPerTrack["SongA"] = domain.EqualizerSettings{}

	loaded := NewStore(path).Load()
	if !loaded.Equalizer.Enabled || loaded.Equalizer.Mode != domain.EqualizerModeManual {
		t.Fatalf("unexpected global EQ mode/enabled: %+v", loaded.Equalizer)
	}
	if loaded.Equalizer.ToneX != 5 || loaded.Equalizer.ToneY != -5 || loaded.Equalizer.Balance != 1 {
		t.Fatalf("expected clamped tone/balance, got %+v", loaded.Equalizer)
	}
	wantBands := [domain.EqualizerBandCount]float64{12, -12, 1, 0, 3.5, 0, 5.5}
	if loaded.Equalizer.Bands != wantBands {
		t.Fatalf("Bands = %v, want %v", loaded.Equalizer.Bands, wantBands)
	}
	if len(loaded.TrackEqualizers) != 1 {
		t.Fatalf("expected 1 trimmed track EQ, got %+v", loaded.TrackEqualizers)
	}
	songA, ok := loaded.TrackEqualizers["SongA"]
	if !ok || songA.Mode != domain.EqualizerModeDynamic || !songA.Focused || songA.ToneX != -3 || songA.ToneY != 4 || songA.Balance != 0 {
		t.Fatalf("unexpected SongA EQ: %+v (ok=%v)", songA, ok)
	}
	if !loaded.LoudnessNormalization || loaded.LoudnessTargetLUFS != domain.MinLoudnessTargetLUFS {
		t.Fatalf("unexpected loudness fields: on=%v target=%v", loaded.LoudnessNormalization, loaded.LoudnessTargetLUFS)
	}
}
