package components

import (
	"math"
	"sync"

	"github.com/egoist/mygo"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"takt/internal/state"
	"takt/internal/ui/fonts"
	"takt/internal/ui/theme"
)

// MenuEntry describes one item or separator inside a Takt menu popover.
type MenuEntry struct {
	Label     string
	Separator bool
	Disabled  bool
	Danger    bool
	OnClick   func()
}

var (
	flyoutMu     sync.Mutex
	activeFlyout *mygo.Window
)

// PopulateMenu fills an in-window ui.Menu with Takt styling (used when no host window is attached).
func PopulateMenu(m *ui.Menu, entries []MenuEntry) {
	if m == nil {
		return
	}
	theme.StyleMenu(m)
	for _, entry := range entries {
		if entry.Separator {
			m.Separator()
			continue
		}
		it := m.Item(entry.Label)
		if entry.Disabled {
			it.Disabled(true)
		}
		if entry.Danger {
			it.Danger()
		}
		if entry.OnClick != nil {
			it.OnClick(entry.OnClick)
		}
	}
}

func toUIPlacement(p mygo.Placement, gap int) ui.Placement {
	out := ui.Placement{Offset: float32(gap)}
	switch p {
	case mygo.PlacementBottomStart:
		out.Side, out.Align = ui.SideBottom, s.Start
	case mygo.PlacementBottom:
		out.Side, out.Align = ui.SideBottom, s.Center
	case mygo.PlacementBottomEnd:
		out.Side, out.Align = ui.SideBottom, s.End
	case mygo.PlacementTopStart:
		out.Side, out.Align = ui.SideTop, s.Start
	case mygo.PlacementTop:
		out.Side, out.Align = ui.SideTop, s.Center
	case mygo.PlacementTopEnd:
		out.Side, out.Align = ui.SideTop, s.End
	case mygo.PlacementRightStart:
		out.Side, out.Align = ui.SideRight, s.Start
	case mygo.PlacementRight:
		out.Side, out.Align = ui.SideRight, s.Center
	case mygo.PlacementRightEnd:
		out.Side, out.Align = ui.SideRight, s.End
	case mygo.PlacementLeftStart:
		out.Side, out.Align = ui.SideLeft, s.Start
	case mygo.PlacementLeft:
		out.Side, out.Align = ui.SideLeft, s.Center
	case mygo.PlacementLeftEnd:
		out.Side, out.Align = ui.SideLeft, s.End
	default:
		out.Side, out.Align = ui.SideBottom, s.Start
	}
	return out
}

func rectToMyGo(r ui.Rect) mygo.Rectangle {
	return mygo.Rectangle{
		X:      int(math.Round(float64(r.X))),
		Y:      int(math.Round(float64(r.Y))),
		Width:  max(int(math.Round(float64(r.W))), 1),
		Height: max(int(math.Round(float64(r.H))), 1),
	}
}

// AttachMenuButton attaches an out-of-window flyout popover menu to btn when a host window is present,
// falling back to a styled in-window ui.PopoverMenuButton during headless testing.
func AttachMenuButton(
	st *state.Store,
	btn ui.Element,
	placement mygo.Placement,
	gap int,
	entriesFn func() []MenuEntry,
) ui.Element {
	return btn.PopoverMenuButton(func(m *ui.Menu) {
		entries := entriesFn()
		if len(entries) == 0 {
			return
		}
		if st != nil && st.Window() != nil {
			anchor := rectToMyGo(btn.Bounds())
			st.Post(func() {
				OpenFlyoutMenu(st, anchor, placement, gap, entries)
			})
			return
		}
		PopulateMenu(m, entries)
	}, ui.PopoverMenuButtonOptions{
		Placement: toUIPlacement(placement, gap),
	})
}

// AttachContextMenu attaches an out-of-window flyout context menu to el when a host window is present,
// falling back to a styled in-window ui.ContextMenu during headless testing.
func AttachContextMenu(st *state.Store, el ui.Element, entriesFn func() []MenuEntry) ui.Element {
	var (
		hasPressPt bool
		pressPt    ui.Point
	)
	el.OnMenuPress(func(at ui.Point) {
		hasPressPt = true
		pressPt = at
	})
	return el.ContextMenu(func(m *ui.Menu) {
		entries := entriesFn()
		pressed := hasPressPt
		pt := pressPt
		hasPressPt = false
		if len(entries) == 0 {
			return
		}
		if st != nil && st.Window() != nil {
			var anchor mygo.Rectangle
			if pressed {
				anchor = mygo.Rectangle{
					X:      int(math.Round(float64(pt.X))),
					Y:      int(math.Round(float64(pt.Y))),
					Width:  1,
					Height: 1,
				}
			} else {
				anchor = rectToMyGo(el.Bounds())
			}
			st.Post(func() {
				OpenFlyoutMenu(st, anchor, mygo.PlacementBottomStart, 2, entries)
			})
			return
		}
		PopulateMenu(m, entries)
	})
}

// OpenFlyoutMenu displays an out-of-window styled flyout menu anchored to the given parent rectangle.
func OpenFlyoutMenu(st *state.Store, anchor mygo.Rectangle, placement mygo.Placement, gap int, entries []MenuEntry) {
	if st == nil || len(entries) == 0 {
		return
	}
	parent := st.Window()
	if parent == nil {
		return
	}

	flyoutMu.Lock()
	prev := activeFlyout
	activeFlyout = nil
	flyoutMu.Unlock()
	if prev != nil {
		prev.Close()
	}

	var fl *mygo.Window
	var closeOnce sync.Once
	closeFn := func() {
		closeOnce.Do(func() {
			if fl != nil {
				fl.Close()
			}
		})
	}

	fl = mygo.NewFlyout(mygo.FlyoutOptions{
		Parent:       parent,
		Anchor:       anchor,
		Placement:    placement,
		Gap:          gap,
		Width:        216,
		Height:       120,
		FitContent:   true,
		MinWidth:     196,
		MaxWidth:     280,
		MaxHeight:    420,
		Focusable:    true,
		Hidden:       true,
		Shadow:       true,
		Vibrancy:     mygo.VibrancyGlass,
		CornerRadius: theme.RadiusControl,
		Content:      ui.View(FlyoutMenuView(st, entries, closeFn)),
	})
	fl.OnClose(func(*mygo.CloseEvent) {
		flyoutMu.Lock()
		if activeFlyout == fl {
			activeFlyout = nil
		}
		flyoutMu.Unlock()
	})

	flyoutMu.Lock()
	activeFlyout = fl
	flyoutMu.Unlock()

	fl.Show()
}

// FlyoutMenuView renders the Takt-styled menu content inside a flyout window.
func FlyoutMenuView(st *state.Store, entries []MenuEntry, onClose func()) func() {
	return func() {
		_ = fonts.Register()
		c := ui.Current()
		ui.Effect(func() {
			prefs := c.Preferences()
			prefs.Accent = s.Color{}
			c.SetThemes(theme.Light().WithPreferences(prefs), theme.Dark().WithPreferences(prefs))
		})

		vibrant := c.Vibrancy()
		c.Root().Style(s.Dynamic(func() s.Attr {
			if vibrant.Get() {
				return s.Background(s.Transparent)
			}
			return s.Background(theme.MenuBg)
		}))

		hi := ui.NewSignal(-1)
		sel := ui.NewSelector[int](hi)

		isChoosable := func(idx int) bool {
			return idx >= 0 && idx < len(entries) && !entries[idx].Separator && !entries[idx].Disabled
		}
		step := func(from, dir int) int {
			n := len(entries)
			if n == 0 {
				return -1
			}
			i := from
			for range n {
				switch {
				case i < 0 && dir > 0:
					i = 0
				case i < 0 || i >= n:
					i = n - 1
				default:
					i = (i + dir + n) % n
				}
				if isChoosable(i) {
					return i
				}
			}
			return -1
		}
		dismiss := func() {
			if onClose != nil {
				onClose()
			}
		}
		activate := func(idx int) {
			if !isChoosable(idx) {
				return
			}
			entry := entries[idx]
			dismiss()
			if entry.OnClick != nil {
				if st != nil && st.Window() != nil {
					st.Post(entry.OnClick)
				} else {
					entry.OnClick()
				}
			}
		}

		glassTint := s.LightDark(s.RGBA(252, 252, 254, 0.35), s.RGBA(28, 28, 34, 0.42))
		panel := ui.Column().
			Style(
				s.Width(s.Fill),
				s.Height(s.Fill),
				s.Padding(6),
				s.Gap(2),
				s.Overflow(s.Scroll),
				s.Dynamic(func() s.Attr {
					if vibrant.Get() {
						return s.Background(glassTint)
					}
					return s.Background(theme.MenuBg)
				}),
			).
			Role(ui.RoleMenu).
			Focusable().
			FocusRing(false).
			AutoFocus().
			OnKey(func(k ui.KeyEvent) bool {
				if k.Mods&^ui.Shift != 0 {
					return false
				}
				switch k.Key {
				case ui.KeyDown:
					hi.Set(step(hi.Peek(), 1))
					return true
				case ui.KeyUp:
					hi.Set(step(hi.Peek(), -1))
					return true
				case ui.KeyHome, ui.KeyPageUp:
					hi.Set(step(-1, 1))
					return true
				case ui.KeyEnd, ui.KeyPageDown:
					hi.Set(step(len(entries), -1))
					return true
				case ui.KeyEnter, ui.KeySpace:
					if cur := hi.Peek(); cur >= 0 {
						activate(cur)
						return true
					}
					return false
				case ui.KeyEscape, ui.KeyTab:
					dismiss()
					return true
				}
				return false
			})

		panel.Children(func() {
			for i, entry := range entries {
				idx := i
				it := entry
				if it.Separator {
					ui.Box().Style(theme.MenuSeparatorStyle, s.NoShrink(true)).Role(ui.RoleSeparator)
					continue
				}
				row := ui.Row().
					Style(
						s.Width(s.Fill),
						s.MinHeight(30),
						s.Padding(6, 10),
						s.Radius(10),
						s.Align(s.Center),
						s.NoShrink(true),
						s.Dynamic(func() s.Attr {
							if it.Disabled {
								return s.Of(s.Cursor(s.CursorDefault), s.TextColor(s.Palette.TextMuted))
							}
							if sel.Is(idx) {
								return s.Of(
									s.Cursor(s.CursorPointer),
									s.Background(s.Palette.Accent),
									s.TextColor(s.Palette.AccentText),
								)
							}
							if it.Danger {
								return s.Of(s.Cursor(s.CursorPointer), s.TextColor(s.Palette.Danger))
							}
							return s.Of(s.Cursor(s.CursorPointer), s.TextColor(s.Palette.Text))
						}),
					).
					Role(ui.RoleMenuItem).
					Label(it.Label)
				if it.Disabled {
					row.AccessDisabled(true)
				} else {
					row.OnHover(func(in bool) {
						if in {
							hi.Set(idx)
						} else if hi.Peek() == idx {
							hi.Set(-1)
						}
					})
					row.OnClick(func() { activate(idx) })
				}
				row.Children(func() {
					ui.Text(it.Label).Style(
						s.FontSize(13),
						s.FontWeight(s.Medium),
						s.NoWrap(true),
						s.SingleLine(true),
					)
				})
			}
		})
	}
}
