package storage

import (
	"path/filepath"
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
