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
