package components

import (
	"fmt"
	"testing"
	"time"

	"github.com/egoist/mygo"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"takt/internal/domain"
	"takt/internal/player"
	"takt/internal/state"
	"takt/internal/ui/theme"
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

func TestDisableHoverThemeAndComponents(t *testing.T) {
	prev := theme.DisableHover
	theme.DisableHover = true
	defer func() { theme.DisableHover = prev }()

	light := theme.Light()
	if light.SurfaceHover != s.Transparent || light.AccentHover != light.Accent {
		t.Fatalf("Light hover tokens not neutralized: SurfaceHover=%v AccentHover=%v Accent=%v",
			light.SurfaceHover, light.AccentHover, light.Accent)
	}
	dark := theme.Dark()
	if dark.SurfaceHover != s.Transparent || dark.AccentHover != dark.Accent {
		t.Fatalf("Dark hover tokens not neutralized: SurfaceHover=%v AccentHover=%v Accent=%v",
			dark.SurfaceHover, dark.AccentHover, dark.Accent)
	}

	hoverCalls := 0
	var paintedHover bool
	view := func() {
		ui.Box().Style(s.Width(300), s.Height(200), s.Padding(12), s.Gap(8)).Children(func() {
			b := ui.ButtonBase().Style(
				s.Width(160),
				s.Height(36),
				s.Background(s.RGB(30, 30, 36)),
				theme.HoverAttr(s.Background(s.RGB(220, 40, 60))),
			).Label("TestBtn")
			theme.OnHoverIfEnabled(b, func(bool) { hoverCalls++ })
			theme.ApplyTooltip(b, "Hidden tooltip")
			b.Draw(func(p *ui.Painter, _ ui.Rect) {
				if theme.PainterHovered(p) {
					paintedHover = true
				}
			})

			st := state.NewStore(nil, nil, nil, nil, domain.LibrarySnapshot{})
			TrackRow(st, domain.Track{ID: "t1", Title: "Row Track"}, TrackRowOptions{})
		})
	}
	tt := ui.NewTester(view, 300, 200)
	tt.SetDark(true)
	tt.Advance(16 * time.Millisecond)

	before := tt.Image()
	rBtn, ok := tt.Find("TestBtn")
	if !ok {
		t.Fatal("missing TestBtn")
	}
	tt.MoveTo(rBtn.Center())
	tt.Advance(16 * time.Millisecond)
	afterBtn := tt.Image()
	if hoverCalls != 0 || paintedHover {
		t.Fatalf("expected hover disabled on TestBtn: hoverCalls=%d paintedHover=%v", hoverCalls, paintedHover)
	}
	if before.RGBAAt(int(rBtn.Center().X), int(rBtn.Center().Y)) != afterBtn.RGBAAt(int(rBtn.Center().X), int(rBtn.Center().Y)) {
		t.Fatal("expected HoverAttr to apply no background change when DisableHover=true")
	}

	rRow, ok := tt.Find("Row Track")
	if !ok {
		t.Fatal("missing Row Track")
	}
	beforeRow := tt.Image()
	tt.MoveTo(rRow.Center())
	tt.Advance(16 * time.Millisecond)
	afterRow := tt.Image()
	if beforeRow.RGBAAt(int(rRow.X+20), int(rRow.Center().Y)) != afterRow.RGBAAt(int(rRow.X+20), int(rRow.Center().Y)) {
		t.Fatal("expected TrackRow hover fill disabled when DisableHover=true")
	}

	// Verify FlyoutMenuView ignores pointer hover when DisableHover=true.
	menuEntries := []MenuEntry{
		{Label: "Menu Alpha", OnClick: func() {}},
	}
	mtt := ui.NewTester(FlyoutMenuView(nil, menuEntries, func() {}), 220, 120)
	mtt.SetDark(true)
	mtt.Advance(16 * time.Millisecond)
	rItem, ok := mtt.Find("Menu Alpha")
	if !ok {
		t.Fatal("missing Menu Alpha")
	}
	mBefore := mtt.Image()
	mtt.MoveTo(rItem.Center())
	mtt.Advance(16 * time.Millisecond)
	mAfter := mtt.Image()
	if mBefore.RGBAAt(int(rItem.X+12), int(rItem.Center().Y)) != mAfter.RGBAAt(int(rItem.X+12), int(rItem.Center().Y)) {
		t.Fatal("expected FlyoutMenuView hover highlight disabled when DisableHover=true")
	}
}

func TestSheetOpenDismissDragAndKeyboard(t *testing.T) {
	open := ui.NewSignal(true)
	view := func() {
		ui.Box().Style(s.Width(s.Fill), s.Height(s.Fill), s.Background(s.RGB(20, 20, 24))).Children(func() {
			ui.Text("Background Content")
		})
		Sheet(open, SheetOptions{Label: "Test Sheet"}, func() {
			ui.Text("Sheet Header").Style(s.FontSize(18), s.FontWeight(s.Bold))
			ui.ButtonBase().
				Style(s.Width(s.Fill), s.Height(44)).
				Label("Inside Action").
				Children(func() { ui.Text("Inside Action") })
		})
	}
	tt := ui.NewTester(view, 390, 844)
	tt.SetDark(true)
	tt.SetInsets(47, 0, 34, 0)
	tt.Advance(360 * time.Millisecond)

	panel, ok := tt.Find("Test Sheet")
	if !ok {
		t.Fatalf("missing Test Sheet, texts=%q", tt.Texts())
	}
	if panel.W < 389 || panel.W > 391 || panel.Y+panel.H < 843 || panel.Y+panel.H > 845 {
		t.Fatalf("expected bottom-docked full-width sheet, got %+v", panel)
	}
	btn, ok := tt.Find("Inside Action")
	if !ok || btn.Y+btn.H > 844-34+1 {
		t.Fatalf("expected sheet content above 34dp bottom inset, btn=%+v ok=%v", btn, ok)
	}

	// Soft keyboard inset keeps content above keyboard while panel stays docked.
	tt.SetInsets(47, 0, 300, 0)
	tt.Advance(64 * time.Millisecond)
	panelKB, ok := tt.Find("Test Sheet")
	btnKB, okBtn := tt.Find("Inside Action")
	if !ok || !okBtn || panelKB.Y+panelKB.H < 843 || btnKB.Y+btnKB.H > 844-300+1 {
		t.Fatalf("keyboard inset layout wrong: panel=%+v btn=%+v", panelKB, btnKB)
	}

	// Restore normal gesture inset for drag/dismiss checks.
	tt.SetInsets(47, 0, 34, 0)
	tt.Advance(64 * time.Millisecond)
	panel, _ = tt.Find("Test Sheet")
	start := ui.Point{X: panel.Center().X, Y: panel.Y + 24}

	// Slow short drag snaps back without dismissing.
	tt.FingerDown(start)
	tt.Advance(100 * time.Millisecond)
	tt.FingerMove(ui.Point{X: start.X, Y: start.Y + 15})
	tt.Advance(100 * time.Millisecond)
	tt.FingerMove(ui.Point{X: start.X, Y: start.Y + 30})
	tt.Advance(100 * time.Millisecond)
	tt.FingerUp(ui.Point{X: start.X, Y: start.Y + 30})
	tt.Advance(320 * time.Millisecond)
	if !open.Peek() {
		t.Fatal("short drag unexpectedly dismissed Sheet")
	}
	afterSnap, ok := tt.Find("Test Sheet")
	if !ok || afterSnap.Y < panel.Y-2 || afterSnap.Y > panel.Y+2 {
		t.Fatalf("sheet did not snap back after short drag: before=%+v after=%+v", panel, afterSnap)
	}

	// Long swipe-down dismisses Sheet.
	tt.FingerDown(start)
	tt.FingerMove(ui.Point{X: start.X, Y: start.Y + 30})
	tt.Advance(50 * time.Millisecond)
	tt.FingerMove(ui.Point{X: start.X, Y: start.Y + 140})
	tt.Advance(50 * time.Millisecond)
	tt.FingerUp(ui.Point{X: start.X, Y: start.Y + 140})
	tt.Advance(240 * time.Millisecond)
	if open.Peek() {
		t.Fatal("long swipe-down did not dismiss Sheet")
	}

	// Backdrop tap dismisses Sheet.
	open.Set(true)
	tt.Advance(360 * time.Millisecond)
	tt.ClickAt(ui.Point{X: 195, Y: 60})
	tt.Advance(240 * time.Millisecond)
	if open.Peek() {
		t.Fatal("backdrop tap did not dismiss Sheet")
	}

	// Escape dismisses Sheet.
	open.Set(true)
	tt.Advance(360 * time.Millisecond)
	tt.Key(0, ui.KeyEscape)
	tt.Advance(240 * time.Millisecond)
	if open.Peek() {
		t.Fatal("Escape did not dismiss Sheet")
	}

	// Back dismisses Sheet.
	open.Set(true)
	tt.Advance(360 * time.Millisecond)
	tt.Key(0, ui.KeyBack)
	tt.Advance(240 * time.Millisecond)
	if open.Peek() {
		t.Fatal("KeyBack did not dismiss Sheet")
	}

	if u := tt.Untracked(); len(u) > 0 {
		t.Errorf("untracked reads: %v", u)
	}
	if se := tt.StaticEffects(); len(se) > 0 {
		t.Errorf("static effects: %v", se)
	}
}

func TestAttachInfiniteScroll(t *testing.T) {
	hasMore := ui.NewSignal(true)
	loading := ui.NewSignal(false)
	loadingMore := ui.NewSignal(false)
	contentH := ui.NewSignal(float32(1600))
	loads := 0

	scroll := ui.NewScrollState()
	view := func() {
		AttachInfiniteScroll(scroll, hasMore.Get, loading.Get, loadingMore.Get, func() {
			loads++
		})
		ui.ScrollView().
			TrackScroll(scroll).
			Style(s.Width(300), s.Height(400)).
			Children(func() {
				ui.Box().Style(s.Width(300), s.Dynamic(func() s.Attr {
					return s.Height(contentH.Get())
				}))
			})
	}
	tt := ui.NewTester(view, 300, 400)
	tt.Advance(32 * time.Millisecond)
	if loads != 0 {
		t.Fatalf("expected 0 initial loads, got %d", loads)
	}

	// Scroll near the bottom to trigger infinite loading.
	scroll.ScrollTo(0, 1000)
	tt.Advance(64 * time.Millisecond)
	if loads != 1 {
		t.Fatalf("expected 1 load near bottom, got %d (y=%.1f maxY=%.1f)", loads, scroll.Y(), scroll.MaxY())
	}

	// Failed load (contentH unchanged, loadingMore toggled true->false) must NOT spin-loop.
	loadingMore.Set(true)
	tt.Advance(32 * time.Millisecond)
	loadingMore.Set(false)
	tt.Advance(64 * time.Millisecond)
	if loads != 1 {
		t.Fatalf("expected no spin-loop after unchanged maxY, got %d", loads)
	}

	// Content growth re-arms for the next page.
	contentH.Set(2600)
	tt.Advance(64 * time.Millisecond)
	scroll.ScrollTo(0, 2000)
	tt.Advance(64 * time.Millisecond)
	if loads != 2 {
		t.Fatalf("expected 2nd load after content growth, got %d (y=%.1f maxY=%.1f)", loads, scroll.Y(), scroll.MaxY())
	}

	// Scrolling back up past threshold+rearmGap re-arms after a failed load.
	scroll.ScrollTo(0, 0)
	tt.Advance(64 * time.Millisecond)
	scroll.ScrollTo(0, 2000)
	tt.Advance(64 * time.Millisecond)
	if loads != 3 {
		t.Fatalf("expected 3rd load after scrolling back up, got %d (y=%.1f maxY=%.1f)", loads, scroll.Y(), scroll.MaxY())
	}

	if u := tt.Untracked(); len(u) > 0 {
		t.Errorf("untracked reads: %v", u)
	}
	if se := tt.StaticEffects(); len(se) > 0 {
		t.Errorf("static effects: %v", se)
	}
}

func TestShelfQueueBehaviorAndSeeAllPropagation(t *testing.T) {
	eng := player.NewEngine(nil, nil, domain.LibrarySnapshot{Volume: 0.75})
	defer eng.Close()
	st := state.NewStore(nil, eng, nil, nil, domain.LibrarySnapshot{})
	defer st.CloseIntegrations()

	quickItems := []domain.ShelfItem{
		{Kind: domain.KindSong, ID: "q1", Title: "Quick One", Subtitle: "Artist"},
		{Kind: domain.KindSong, ID: "q2", Title: "Quick Two", Subtitle: "Artist"},
		{Kind: domain.KindSong, ID: "q3", Title: "Quick Three", Subtitle: "Artist"},
	}
	artistItems := []domain.ShelfItem{
		{Kind: domain.KindSong, ID: "a1", Title: "Artist One", Subtitle: "Artist"},
		{Kind: domain.KindSong, ID: "a2", Title: "Artist Two", Subtitle: "Artist"},
		{Kind: domain.KindSong, ID: "a3", Title: "Artist Three", Subtitle: "Artist"},
	}
	more := domain.BrowseLink{ID: "VL_MORE", Params: "p1"}

	tt := ui.NewTester(func() {
		ui.Column().Style(s.Width(640), s.Gap(24)).Children(func() {
			HorizontalShelf(st, domain.Section{Title: "Quick Picks", Items: quickItems, More: &more})
			HorizontalShelfWithQueue(st, domain.Section{Title: "Artist Songs", Items: artistItems, More: &more})
		})
	}, 640, 600)
	tt.Advance(32 * time.Millisecond)

	// Default HorizontalShelf clicks play only that track (Up Next) and keep QueueTracks=false on See All.
	eng.PlayTracks([]domain.Track{{ID: "alb1", Title: "Alb 1"}, {ID: "alb2", Title: "Alb 2"}}, 0, true)
	if err := tt.Click("Quick One"); err != nil {
		t.Fatalf("click Quick One in HorizontalShelf: %v", err)
	}
	if snap := eng.Snapshot(); len(snap.Queue) != 1 || snap.Queue[0].ID != "q1" || snap.Shuffle {
		t.Fatalf("HorizontalShelf queue = len=%d idx=%d shuffle=%v, want [q1] shuffle=false", len(snap.Queue), snap.QueueIndex, snap.Shuffle)
	}
	if err := tt.Click("See All Quick Picks"); err != nil {
		t.Fatalf("click See All Quick Picks: %v", err)
	}
	if r := st.Route.Peek(); r.Kind != domain.RouteBrowse || r.QueueTracks {
		t.Fatalf("Quick Picks See All route = %+v, want RouteBrowse with QueueTracks=false", r)
	}

	// HorizontalShelfWithQueue keeps the full shelf list starting at the clicked track and propagates QueueTracks=true.
	if err := tt.Click("Artist Two"); err != nil {
		t.Fatalf("click Artist Two in HorizontalShelfWithQueue: %v", err)
	}
	if snap := eng.Snapshot(); len(snap.Queue) != 3 || snap.QueueIndex != 1 || snap.Queue[1].ID != "a2" {
		t.Fatalf("HorizontalShelfWithQueue queue = len=%d idx=%d cur=%+v, want len=3 idx=1 a2", len(snap.Queue), snap.QueueIndex, snap.Current)
	}
	if err := tt.Click("See All Artist Songs"); err != nil {
		t.Fatalf("click See All Artist Songs: %v", err)
	}
	if r := st.Route.Peek(); r.Kind != domain.RouteBrowse || !r.QueueTracks {
		t.Fatalf("Artist Songs See All route = %+v, want RouteBrowse with QueueTracks=true", r)
	}

	if u := tt.Untracked(); len(u) > 0 {
		t.Errorf("untracked reads: %v", u)
	}
	if se := tt.StaticEffects(); len(se) > 0 {
		t.Errorf("static effects: %v", se)
	}
}
