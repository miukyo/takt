package storage

import (
	"path/filepath"
	"testing"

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
		RecentSearches: []string{"ambient", "jazz"},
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
}
