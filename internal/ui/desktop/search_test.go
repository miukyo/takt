package desktop

import (
	"fmt"
	"math"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"takt/internal/domain"
	"takt/internal/state"
	"takt/internal/ui/theme"
)

func TestDesktopSearchWrapsAlbumsArtistsAndPlaylists(t *testing.T) {
	st := state.NewStore(nil, nil, nil, nil, domain.LibrarySnapshot{})
	tt := ui.NewTester(func() {
		c := ui.Current()
		c.SetTheme(theme.Dark())
		Search(st)
	}, 1000, 780)
	tt.SetDark(true)
	tt.Advance(32 * time.Millisecond)

	cases := []struct {
		name  string
		scope int
		kind  domain.ItemKind
		title string
	}{
		{"Albums", 2, domain.KindAlbum, "Albums"},
		{"Artists", 3, domain.KindArtist, "Artists"},
		{"Playlists", 4, domain.KindPlaylist, "Playlists"},
		{"All", 0, domain.KindAlbum, "Albums"},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			items := make([]domain.ShelfItem, 8)
			for i := range items {
				items[i] = domain.ShelfItem{
					Kind:     tc.kind,
					ID:       fmt.Sprintf("%s-%d", tc.name, i+1),
					Title:    fmt.Sprintf("Item %d", i+1),
					Subtitle: "Subtitle",
				}
			}
			st.SearchScope.Set(tc.scope)
			st.SearchLoading.Set(false)
			st.SearchResults.Set([]domain.Section{{Title: tc.title, Items: items}})
			tt.Advance(140 * time.Millisecond)

			r1, ok1 := tt.Find("Item 1")
			r2, ok2 := tt.Find("Item 2")
			r8, ok8 := tt.Find("Item 8")
			if !ok1 || !ok2 || !ok8 {
				t.Fatalf("missing search cards: ok1=%v ok2=%v ok8=%v texts=%q", ok1, ok2, ok8, tt.Texts())
			}
			if math.Abs(float64(r2.Y-r1.Y)) > 1 || r2.X <= r1.X {
				t.Fatalf("expected Item 1 and Item 2 on same row: r1=%+v r2=%+v", r1, r2)
			}
			if r8.Y <= r1.Y+100 {
				t.Fatalf("expected Item 8 to wrap onto a subsequent row: r1=%+v r8=%+v", r1, r8)
			}
			if r8.X+r8.W > 1000 {
				t.Fatalf("expected Item 8 to stay within viewport width 1000: r8=%+v", r8)
			}
		})
	}

	if u := tt.Untracked(); len(u) > 0 {
		t.Errorf("untracked signal reads: %v", u)
	}
	if se := tt.StaticEffects(); len(se) > 0 {
		t.Errorf("static effects: %v", se)
	}
}
