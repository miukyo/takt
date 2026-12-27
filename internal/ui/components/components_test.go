package components

import (
	"fmt"
	"testing"
	"time"

	"github.com/egoist/mygo"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"takt/internal/domain"
	"takt/internal/state"
)

func TestSearchBoxTypingSpaceClearAndSubmit(t *testing.T) {
	query := ui.NewSignal("")
	submitted := ""
	changes := 0
	clears := 0
	focusEvents := 0
	lastFocus := false
	keysSeen := 0
	view := func() {
		ui.Box().Style(s.Width(400), s.Height(120), s.Padding(16)).Children(func() {
			SearchBox(query, InputOptions{
				Placeholder: "Find music…",
				Label:       "Find Music",
				OnSubmit:    func() { submitted = query.Peek() },
				OnChange:    func() { changes++ },
				OnClear:     func() { clears++ },
				OnFocus: func(f bool) {
					focusEvents++
					lastFocus = f
				},
				OnKey: func(k ui.TextKey) bool {
					if k.Key == ui.KeyDown {
						keysSeen++
						return true
					}
					return false
				},
			})
		})
	}
	tt := ui.NewTester(view, 400, 120)
	tt.Advance(16 * time.Millisecond)

	if err := tt.Click("Find Music"); err != nil {
		t.Fatalf("click Find Music: %v", err)
	}
	if focusEvents == 0 || !lastFocus {
		t.Fatalf("expected OnFocus(true), events=%d last=%v", focusEvents, lastFocus)
	}
	tt.Type("night drive")
	if got := query.Peek(); got != "night drive" {
		t.Fatalf("query = %q, want %q", got, "night drive")
	}
	if changes == 0 {
		t.Fatal("expected OnChange to fire when typing")
	}

	tt.Key(0, ui.KeyDown)
	if keysSeen != 1 {
		t.Fatalf("keysSeen = %d, want 1", keysSeen)
	}

	tt.Key(0, ui.KeyEnter)
	if submitted != "night drive" {
		t.Fatalf("submitted = %q, want %q", submitted, "night drive")
	}

	// Escape clears non-empty SearchBox and invokes OnClear.
	tt.Key(0, ui.KeyEscape)
	tt.Advance(16 * time.Millisecond)
	if got := query.Peek(); got != "" {
		t.Fatalf("query after Escape = %q, want empty", got)
	}
	if clears != 1 {
		t.Fatalf("clears after Escape = %d, want 1", clears)
	}

	// Clear button clears non-empty SearchBox and invokes OnClear.
	tt.Type("ambient")
	tt.Advance(16 * time.Millisecond)
	if err := tt.Click("Clear"); err != nil {
		t.Fatalf("click Clear: %v", err)
	}
	tt.Advance(16 * time.Millisecond)
	if got := query.Peek(); got != "" {
		t.Fatalf("query after Clear = %q, want empty", got)
	}
	if clears != 2 {
		t.Fatalf("clears after Clear button = %d, want 2", clears)
	}

	if u := tt.Untracked(); len(u) > 0 {
		t.Errorf("untracked reads: %v", u)
	}
	if se := tt.StaticEffects(); len(se) > 0 {
		t.Errorf("static effects: %v", se)
	}
}

func TestTabsClickAndKeyboardNavigation(t *testing.T) {
	selected := ui.NewSignal(0)
	view := func() {
		ui.Box().Style(s.Width(400), s.Height(120), s.Padding(16)).Children(func() {
			Tabs(selected, TabsOptions{Label: "Scope"}, "All", "Songs", "Albums")
		})
	}
	tt := ui.NewTester(view, 400, 120)
	tt.Advance(16 * time.Millisecond)

	if err := tt.Click("Songs"); err != nil {
		t.Fatalf("click Songs: %v", err)
	}
	tt.Advance(16 * time.Millisecond)
	if got := selected.Peek(); got != 1 {
		t.Fatalf("selected after click = %d, want 1", got)
	}

	tt.Key(0, ui.KeyRight)
	tt.Advance(16 * time.Millisecond)
	if got := selected.Peek(); got != 2 {
		t.Fatalf("selected after Right = %d, want 2", got)
	}

	tt.Key(0, ui.KeyLeft)
	tt.Advance(320 * time.Millisecond)
	if got := selected.Peek(); got != 1 {
		t.Fatalf("selected after Left = %d, want 1", got)
	}

	if u := tt.Untracked(); len(u) > 0 {
		t.Errorf("untracked reads: %v", u)
	}
	if se := tt.StaticEffects(); len(se) > 0 {
		t.Errorf("static effects: %v", se)
	}
}

func TestMeterInteraction(t *testing.T) {
	val := ui.NewSignal(0.25)
	changes := 0
	view := func() {
		ui.Box().Style(s.Width(300), s.Height(80), s.Padding(16)).Children(func() {
			Meter(val, MeterOptions{
				Label:    "Level",
				Accent:   true,
				OnChange: func() { changes++ },
			}).Style(s.Width(200))
		})
	}
	tt := ui.NewTester(view, 300, 80)
	tt.Advance(16 * time.Millisecond)

	if err := tt.Click("Level"); err != nil {
		t.Fatalf("click Level meter: %v", err)
	}
	tt.Advance(16 * time.Millisecond)
	if got := val.Peek(); got < 0.45 || got > 0.55 {
		t.Fatalf("meter value after center click = %.3f, want ~0.5", got)
	}
	if changes == 0 {
		t.Fatalf("expected OnChange callback to fire")
	}

	tt.Key(0, ui.KeyEnd)
	tt.Advance(150 * time.Millisecond)
	if got := val.Peek(); got != 1 {
		t.Fatalf("meter value after End = %.3f, want 1", got)
	}

	// Verify ReduceMotion snaps cleanly without untracked reads.
	tt.SetPreferences(ui.Preferences{ReduceMotion: true})
	tt.Key(0, ui.KeyHome)
	tt.Advance(16 * time.Millisecond)
	if got := val.Peek(); got != 0 {
		t.Fatalf("meter value after Home = %.3f, want 0", got)
	}

	if u := tt.Untracked(); len(u) > 0 {
		t.Errorf("untracked reads: %v", u)
	}
	if se := tt.StaticEffects(); len(se) > 0 {
		t.Errorf("static effects: %v", se)
	}
}

func TestAudioQualityPopoverStaysDarkOnDarkBackdrop(t *testing.T) {
	st := state.NewStore(nil, nil, nil, nil, domain.LibrarySnapshot{})
	defer st.CloseIntegrations()
	st.AudioQuality.Set(domain.AudioQuality{
		Tier:     domain.AudioQualityLossless,
		Codec:    "FLAC",
		Lossless: true,
	})

	view := func() {
		ui.Box().Style(s.Width(360), s.Height(240), s.Background(s.RGB(18, 18, 20))).Children(func() {
			AudioQualityBadge(st, AudioQualityBadgeOptions{
				OnDark: true,
				Label:  "Test Audio Quality",
			})
		})
	}
	tt := ui.NewTester(view, 360, 240)
	tt.SetDark(false)
	tt.Advance(16 * time.Millisecond)
	if err := tt.Click("Test Audio Quality"); err != nil {
		t.Fatalf("open audio quality popover: %v", err)
	}
	tt.Advance(200 * time.Millisecond)

	panel, ok := tt.Find("Audio Quality Details")
	if !ok {
		t.Fatal("audio quality popover did not open")
	}
	img := tt.Image()
	pixel := img.RGBAAt(int(panel.X+panel.W/2), int(panel.Y+8))
	if pixel.R > 100 || pixel.G > 100 || pixel.B > 110 {
		t.Fatalf("dark popover background pixel = %v, want dark surface under light app theme", pixel)
	}
}

func TestFlyoutMenuViewKeyboardAndClick(t *testing.T) {
	for _, tc := range []struct {
		name    string
		dark    bool
		vibrant bool
	}{
		{"light_opaque", false, false},
		{"dark_vibrant", true, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var chosen []string
			closed := 0
			entries := []MenuEntry{
				{Label: "Disabled Item", Disabled: true, OnClick: func() { chosen = append(chosen, "disabled") }},
				{Separator: true},
				{Label: "First Active", OnClick: func() { chosen = append(chosen, "first") }},
				{Label: "Second Active", Danger: true, OnClick: func() { chosen = append(chosen, "second") }},
			}
			tt := ui.NewTester(FlyoutMenuView(nil, entries, func() { closed++ }), 240, 200)
			tt.SetDark(tc.dark)
			tt.SetVibrancy(tc.vibrant)
			tt.Advance(16 * time.Millisecond)

			// Down skips disabled entry and separator, selecting "First Active".
			tt.Key(0, ui.KeyDown)
			tt.Advance(16 * time.Millisecond)
			tt.Key(0, ui.KeyEnter)
			tt.Advance(16 * time.Millisecond)
			if closed != 1 || len(chosen) != 1 || chosen[0] != "first" {
				t.Fatalf("after Down+Enter: closed=%d chosen=%v, want closed=1 [first]", closed, chosen)
			}

			// Clicking "Second Active" closes and invokes callback.
			if err := tt.Click("Second Active"); err != nil {
				t.Fatalf("click Second Active: %v", err)
			}
			tt.Advance(16 * time.Millisecond)
			if closed != 2 || len(chosen) != 2 || chosen[1] != "second" {
				t.Fatalf("after Click: closed=%d chosen=%v, want closed=2 [first second]", closed, chosen)
			}

			// Escape closes menu.
			tt.Key(0, ui.KeyEscape)
			tt.Advance(16 * time.Millisecond)
			if closed != 3 {
				t.Fatalf("after Escape: closed=%d, want 3", closed)
			}

			if u := tt.Untracked(); len(u) > 0 {
				t.Errorf("untracked reads: %v", u)
			}
			if se := tt.StaticEffects(); len(se) > 0 {
				t.Errorf("static effects: %v", se)
			}
		})
	}
}

func TestHorizontalShelfSongsAlwaysListAndMixed(t *testing.T) {
	st := state.NewStore(nil, nil, nil, nil, domain.LibrarySnapshot{})
	manySongs := make([]domain.ShelfItem, 20)
	for i := range manySongs {
		manySongs[i] = domain.ShelfItem{
			Kind:  domain.KindSong,
			ID:    fmt.Sprintf("v%d", i),
			Title: fmt.Sprintf("Song %d", i),
		}
	}
	mixed := domain.Section{
		Title: "Top Result",
		Items: []domain.ShelfItem{
			{Kind: domain.KindArtist, ID: "UC1", Title: "Artist Card"},
			{Kind: domain.KindSong, ID: "m1", Title: "Mixed Track 1"},
			{Kind: domain.KindSong, ID: "m2", Title: "Mixed Track 2"},
		},
	}

	view := func() {
		ui.ScrollView().Style(s.Width(900), s.Height(2000), s.Padding(16), s.Gap(24)).Children(func() {
			HorizontalShelf(st, domain.Section{Title: "All Songs", Items: manySongs})
			HorizontalShelf(st, mixed)
		})
	}
	tt := ui.NewTester(view, 900, 2000)
	tt.Advance(16 * time.Millisecond)

	// Songs > 12 must still render as TrackRow list items (only TrackRow exposes "Favorite <title>").
	if err := tt.Click("Favorite Song 19"); err != nil {
		t.Fatalf("expected 20th song rendered as TrackRow: %v", err)
	}
	tt.Advance(16 * time.Millisecond)
	if !st.IsFavoritePeek("v19") {
		t.Fatalf("expected clicking Favorite Song 19 to favorite track v19")
	}

	// Mixed section must render artist card AND songs as TrackRow items.
	if !tt.HasText("Artist Card") {
		t.Fatalf("expected mixed section artist card text, got: %q", tt.Texts())
	}
	if err := tt.Click("Favorite Mixed Track 2"); err != nil {
		t.Fatalf("expected mixed section song rendered as TrackRow: %v", err)
	}
	tt.Advance(16 * time.Millisecond)
	if !st.IsFavoritePeek("m2") {
		t.Fatalf("expected clicking Favorite Mixed Track 2 to favorite track m2")
	}

	if u := tt.Untracked(); len(u) > 0 {
		t.Errorf("untracked reads: %v", u)
	}
	if se := tt.StaticEffects(); len(se) > 0 {
		t.Errorf("static effects: %v", se)
	}
}

func TestPopoverMenuButtonSquircleGlassKeyboardAndDismiss(t *testing.T) {
	chosen := ""
	view := func() {
		ui.Box().Style(s.Width(360), s.Height(300), s.Padding(20)).Children(func() {
			btn := ui.ButtonBase().
				Style(s.Width(120), s.Height(36)).
				Label("Open Menu").
				Children(func() {
					ui.Text("Open Menu")
				})
			AttachMenuButton(nil, btn, mygo.PlacementBottomStart, 6, func() []MenuEntry {
				return []MenuEntry{
					{Label: "Disabled", Disabled: true},
					{Separator: true},
					{Label: "First Option", OnClick: func() { chosen = "first" }},
					{Label: "Second Option", OnClick: func() { chosen = "second" }},
				}
			})
		})
	}
	tt := ui.NewTester(view, 360, 300)
	tt.SetDark(true)
	tt.Advance(16 * time.Millisecond)

	if err := tt.Click("Open Menu"); err != nil {
		t.Fatalf("click Open Menu: %v", err)
	}
	tt.Advance(32 * time.Millisecond)
	if !tt.HasText("First Option") || !tt.HasText("Second Option") {
		t.Fatalf("expected popover menu items, texts=%q", tt.Texts())
	}

	// Escape dismisses the popover cleanly.
	tt.Key(0, ui.KeyEscape)
	tt.Advance(32 * time.Millisecond)
	if tt.HasText("First Option") {
		t.Fatalf("expected popover dismissed on Escape, texts=%q", tt.Texts())
	}

	// Re-open and navigate with Down + Enter.
	if err := tt.Click("Open Menu"); err != nil {
		t.Fatalf("re-click Open Menu: %v", err)
	}
	tt.Advance(32 * time.Millisecond)
	tt.Key(0, ui.KeyDown)
	tt.Advance(16 * time.Millisecond)
	tt.Key(0, ui.KeyEnter)
	tt.Advance(32 * time.Millisecond)
	if chosen != "first" {
		t.Fatalf("chosen = %q, want %q", chosen, "first")
	}
	if tt.HasText("First Option") {
		t.Fatalf("expected popover dismissed after Enter, texts=%q", tt.Texts())
	}

	if u := tt.Untracked(); len(u) > 0 {
		t.Errorf("untracked reads: %v", u)
	}
	if se := tt.StaticEffects(); len(se) > 0 {
		t.Errorf("static effects: %v", se)
	}
}
