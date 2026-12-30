package appui

import (
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"takt/internal/domain"
	"takt/internal/state"
)

func TestAppViewAutoSwitchesBetweenDesktopAndMobile(t *testing.T) {
	t.Setenv("TAKT_UI", "")
	st := state.NewStore(nil, nil, nil, nil, domain.LibrarySnapshot{})
	st.BrowseData.Set(domain.BrowseData{Title: "Home"})

	tt := ui.NewTester(AppView(st), 1220, 780)
	tt.Advance(32 * time.Millisecond)
	if _, ok := tt.Find("Toggle Sidebar"); !ok {
		t.Fatalf("expected desktop UI at 1220x780, texts=%q", tt.Texts())
	}

	// Narrow desktop window (>= 600) stays on desktop UI.
	tt.Resize(740, 540)
	tt.Advance(320 * time.Millisecond)
	if _, ok := tt.Find("Main Navigation"); ok {
		t.Fatalf("expected desktop UI at 740x540, but mobile BottomBar appeared")
	}

	// Phone viewport (< 600) switches cleanly to mobile UI.
	tt.Resize(390, 844)
	tt.Advance(320 * time.Millisecond)
	if _, ok := tt.Find("Main Navigation"); !ok {
		t.Fatalf("expected mobile UI at 390x844, texts=%q", tt.Texts())
	}

	// Widening back returns to desktop UI.
	tt.Resize(1220, 780)
	tt.Advance(320 * time.Millisecond)
	if _, ok := tt.Find("Toggle Sidebar"); !ok {
		t.Fatalf("expected desktop UI after resizing back to 1220x780, texts=%q", tt.Texts())
	}

	if u := tt.Untracked(); len(u) > 0 {
		t.Errorf("untracked signal reads: %v", u)
	}
	if se := tt.StaticEffects(); len(se) > 0 {
		t.Errorf("static effects: %v", se)
	}
}

func TestAppViewDialogDesktopCenteredAndMobileSheet(t *testing.T) {
	t.Setenv("TAKT_UI", "")
	st := state.NewStore(nil, nil, nil, nil, domain.LibrarySnapshot{})
	st.BrowseData.Set(domain.BrowseData{Title: "Home"})

	tt := ui.NewTester(AppView(st), 1220, 780)
	tt.Advance(32 * time.Millisecond)

	st.OpenAuthDialog()
	tt.Advance(360 * time.Millisecond)
	titleRect, ok := tt.Find("Sign in to YouTube Music")
	if !ok {
		t.Fatalf("expected desktop AuthDialog heading, texts=%q", tt.Texts())
	}
	if titleRect.Y+titleRect.H >= 740 {
		t.Fatalf("expected centered desktop dialog, got heading rect=%+v", titleRect)
	}
	if _, ok := tt.Find("Account Sheet"); ok {
		t.Fatal("did not expect mobile Account Sheet at 1220x780")
	}

	// Resizing to phone width switches AuthDialog to bottom-docked Account Sheet.
	tt.Resize(390, 844)
	tt.Advance(380 * time.Millisecond)
	sheetRect, ok := tt.Find("Account Sheet")
	if !ok {
		t.Fatalf("expected mobile Account Sheet after resize to 390x844, texts=%q", tt.Texts())
	}
	if sheetRect.W < 389 || sheetRect.W > 391 || sheetRect.Y+sheetRect.H < 843 || sheetRect.Y+sheetRect.H > 845 {
		t.Fatalf("expected bottom-docked sheet after resize, got %+v", sheetRect)
	}

	if u := tt.Untracked(); len(u) > 0 {
		t.Errorf("untracked signal reads: %v", u)
	}
	if se := tt.StaticEffects(); len(se) > 0 {
		t.Errorf("static effects: %v", se)
	}
}

func TestAppViewTabletPreviewUsesMobileShellWithDesktopFullView(t *testing.T) {
	t.Setenv("TAKT_UI", "tablet")
	tr := domain.Track{
		ID:      "tab-t1",
		Title:   "Tablet Groove",
		Artists: []domain.ArtistRef{{ID: "ar1", Name: "Studio Band"}},
	}
	st := state.NewStore(nil, nil, nil, nil, domain.LibrarySnapshot{Volume: 0.7})
	st.BrowseData.Set(domain.BrowseData{Title: "Home"})
	st.CurrentTrack.Set(&tr)
	st.Queue.Set([]domain.Track{tr})

	tt := ui.NewTester(AppView(st), 840, 1080)
	tt.Advance(64 * time.Millisecond)

	if _, ok := tt.Find("Main Navigation"); !ok {
		t.Fatalf("expected mobile Main Navigation at 840x1080 under TAKT_UI=tablet, texts=%q", tt.Texts())
	}
	if _, ok := tt.Find("Open Now Playing"); !ok {
		t.Fatalf("expected mobile MiniPlayer at 840x1080 under TAKT_UI=tablet, texts=%q", tt.Texts())
	}
	if _, ok := tt.Find("Tablet Navigation"); ok {
		t.Fatal("did not expect removed Tablet Navigation rail")
	}
	if _, ok := tt.Find("Library Navigation"); ok {
		t.Fatal("did not expect desktop Library Navigation sidebar")
	}

	// Opening Full View on tablet width shows desktop FullView instead of mobile NowPlaying sheet.
	st.OpenFullView(0)
	tt.Advance(360 * time.Millisecond)
	if _, ok := tt.Find("Close Full View"); !ok {
		t.Fatalf("expected desktop Close Full View at 840x1080, texts=%q", tt.Texts())
	}
	if _, ok := tt.Find("Full View Lyrics"); !ok {
		t.Fatalf("expected Full View Lyrics toggle at 840x1080, texts=%q", tt.Texts())
	}
	if _, ok := tt.Find("Full View Up Next"); !ok {
		t.Fatalf("expected Full View Up Next toggle at 840x1080, texts=%q", tt.Texts())
	}
	if _, ok := tt.Find("Close Now Playing"); ok {
		t.Fatal("did not expect mobile Close Now Playing sheet at 840x1080")
	}
	tt.Key(0, ui.KeyBack)
	tt.Advance(240 * time.Millisecond)
	if st.FullViewOpen.Peek() {
		t.Fatal("expected KeyBack to close desktop FullView")
	}

	// AuthDialog stays bottom-docked mobile sheet in tablet preview.
	st.OpenAuthDialog()
	tt.Advance(360 * time.Millisecond)
	if _, ok := tt.Find("Account Sheet"); !ok {
		t.Fatalf("expected bottom-docked Account Sheet under TAKT_UI=tablet, texts=%q", tt.Texts())
	}
	st.CloseAuthDialog()
	tt.Advance(240 * time.Millisecond)

	// Widening to landscape tablet (1120x780) keeps mobile shell + desktop FullView.
	tt.Resize(1120, 780)
	tt.Advance(340 * time.Millisecond)
	if _, ok := tt.Find("Main Navigation"); !ok {
		t.Fatalf("expected mobile Main Navigation at 1120x780 under TAKT_UI=tablet, texts=%q", tt.Texts())
	}
	st.OpenFullView(0)
	tt.Advance(360 * time.Millisecond)
	if _, ok := tt.Find("Close Full View"); !ok {
		t.Fatalf("expected desktop FullView at 1120x780, texts=%q", tt.Texts())
	}
	if _, ok := tt.Find("Close Now Playing"); ok {
		t.Fatal("did not expect mobile NowPlaying sheet at 1120x780")
	}

	if u := tt.Untracked(); len(u) > 0 {
		t.Errorf("untracked signal reads: %v", u)
	}
	if se := tt.StaticEffects(); len(se) > 0 {
		t.Errorf("static effects: %v", se)
	}
}
