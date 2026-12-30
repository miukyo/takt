package components

import (
	"time"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"takt/internal/domain"
	"takt/internal/state"
	"takt/internal/ui/icons"
	"takt/internal/ui/theme"
	"takt/plugins/squircleglass"
)

// QueueListOptions configures the shared reorderable Playing Next queue list.
type QueueListOptions struct {
	OnDarkBackdrop bool
	TopPadding     float32
	BottomPadding  float32
	HideScrollbars bool
}

type queueEntry struct {
	uid       uint64
	id        string
	title     string
	artists   string
	thumbnail string
}

var (
	queueMoveAnim = ui.Animation{
		Spring: ui.SpringOptions{
			Duration: 260 * time.Millisecond,
			Bounce:   0.0,
		},
	}
	queueRowSurface = squircleglass.Surface{
		CornerRadius: 14,
		Fill:         s.Transparent,
		HoverFill:    theme.RowHover,
		PressedFill:  s.Palette.SurfacePressed.Alpha(0.7),
		Border:       s.Transparent,
		BottomGlow:   0,
	}
	queueRowDarkSurface = squircleglass.Surface{
		CornerRadius: 14,
		Fill:         s.Transparent,
		HoverFill:    s.RGBA(255, 255, 255, 0.10),
		PressedFill:  s.RGBA(255, 255, 255, 0.16),
		Border:       s.Transparent,
		BottomGlow:   0,
	}
	queueRemoveDarkSurface = squircleglass.Surface{
		CornerRadius: 14,
		Fill:         s.Transparent,
		HoverFill:    s.RGBA(255, 255, 255, 0.14),
		PressedFill:  s.RGBA(255, 255, 255, 0.22),
		Border:       s.Transparent,
		BottomGlow:   0,
	}
)

// QueueList renders a virtualized, animated, drag-reorderable Playing Next queue list.
func QueueList(st *state.Store, opts QueueListOptions) ui.Element {
	upcoming := func() []queueEntry {
		q := st.Queue.Get()
		uids := st.QueueUIDs.Get()
		cur := st.QueueIndex.Get()
		if cur < 0 || cur+1 >= len(q) {
			return nil
		}
		out := make([]queueEntry, 0, len(q)-cur-1)
		for i := cur + 1; i < len(q); i++ {
			var uid uint64
			if i < len(uids) && uids[i] != 0 {
				uid = uids[i]
			} else {
				uid = uint64(1)<<63 | uint64(i)
			}
			out = append(out, queueEntry{
				uid:       uid,
				id:        q[i].ID,
				title:     q[i].Title,
				artists:   domain.JoinArtists(q[i].Artists),
				thumbnail: q[i].Thumbnail,
			})
		}
		return out
	}

	findQueueIndex := func(uid uint64, id string) int {
		cur := st.QueueIndex.Peek()
		q := st.Queue.Peek()
		uids := st.QueueUIDs.Peek()
		start := cur + 1
		if start < 0 {
			start = 0
		}
		for i := start; i < len(q); i++ {
			if i < len(uids) && uids[i] != 0 && uids[i] == uid {
				return i
			}
		}
		for i := start; i < len(q); i++ {
			if q[i].ID == id {
				return i
			}
		}
		return -1
	}

	list := ui.List(upcoming, func(it queueEntry) uint64 { return it.uid }, func(it queueEntry, r ui.ListRow) {
		dragging := ui.NewSignal(false)
		rowEl := r.Element().
			Style(s.When(dragging.Get, s.Opacity(0.35))).
			DragStartDistance(6).
			OnDragging(func(on bool) { dragging.Set(on) })

		if opts.OnDarkBackdrop {
			rowEl.DragLook(
				s.Opacity(0.96),
				s.Background(s.RGBA(14, 14, 16, 0.94)),
				s.Radius(14),
				s.BorderWidth(1),
				s.BorderColor(s.RGBA(255, 255, 255, 0.16)),
				s.Shadow(s.BoxShadow{Y: 8, Blur: 24, Color: s.RGBA(0, 0, 0, 0.45)}),
			)
		} else {
			rowEl.DragLook(
				s.Opacity(0.96),
				s.Background(theme.ElevatedSurface),
				s.Radius(14),
				s.BorderWidth(1),
				s.BorderColor(s.Palette.BorderStrong),
				s.Shadow(s.BoxShadow{Y: 8, Blur: 22, Color: s.RGBA(0, 0, 0, 0.24)}),
			)
		}

		var row ui.Element
		if opts.OnDarkBackdrop {
			row = ui.Row().Style(
				s.Width(s.Fill),
				s.Padding(8),
				s.Gap(10),
				s.Align(s.Center),
				s.Cursor(s.CursorPointer),
				theme.RowMotion,
			).Material(queueRowDarkSurface)
		} else {
			row = ui.Row().Style(
				s.Width(s.Fill),
				s.Padding(6),
				s.Gap(8),
				s.Align(s.Center),
				s.Cursor(s.CursorPointer),
				theme.RowMotion,
			).Material(queueRowSurface)
		}

		row.Focusable().
			Role(ui.RoleButton).
			Label(it.title).
			OnClick(func() {
				if st.Player != nil {
					if idx := findQueueIndex(it.uid, it.id); idx >= 0 {
						st.Player.PlayFromUpcoming(idx)
					}
				}
			}).
			Children(func() {
				artSize := float32(36)
				if opts.OnDarkBackdrop {
					artSize = 40
				}

				Artwork(st.Art, it.thumbnail, artSize, 10, false)

				ui.Column().Style(s.Grow(1), s.MinWidth(0), s.Gap(2)).Children(func() {
					if opts.OnDarkBackdrop {
						ui.Text(it.title).Style(s.FontSize(13.5), s.FontWeight(s.Semibold), s.TextColor(s.RGBA(255, 255, 255, 0.94)), s.SingleLine(true))
						if it.artists != "" {
							ui.Text(it.artists).Style(s.FontSize(12), s.TextColor(s.RGBA(255, 255, 255, 0.62)), s.SingleLine(true))
						}
					} else {
						ui.Text(it.title).Style(s.FontSize(12.5), s.FontWeight(s.Semibold), s.SingleLine(true))
						if it.artists != "" {
							ui.Text(it.artists).Style(s.FontSize(11), s.TextColor(s.Palette.TextMuted), s.SingleLine(true))
						}
					}
				})

				if opts.OnDarkBackdrop {
					ui.ButtonBase().
						Style(
							s.Width(28),
							s.Height(28),
							s.Align(s.Center),
							s.Justify(s.Center),
							s.Cursor(s.CursorPointer),
						).
						Material(queueRemoveDarkSurface).
						Label("Full View Remove " + it.title).
						OnClick(func() {
							if st.Player != nil {
								if idx := findQueueIndex(it.uid, it.id); idx >= 0 {
									st.Player.RemoveFromQueue(idx)
								}
							}
						}).
						Children(func() {
							ui.Icon(icons.Close).Style(s.Width(13), s.Height(13), s.TextColor(s.RGBA(255, 255, 255, 0.72)))
						})
				} else {
					IconButton(icons.Close, "Remove "+it.title, IconButtonOptions{
						Size:     26,
						IconSize: 12,
						Radius:   10,
						Tooltip:  "Remove",
						OnClick: func() {
							if st.Player != nil {
								if idx := findQueueIndex(it.uid, it.id); idx >= 0 {
									st.Player.RemoveFromQueue(idx)
								}
							}
						},
					})
				}
			})
	})

	list.Style(
		s.Grow(1),
		s.MinHeight(0),
		s.Width(s.Fill),
		s.Gap(4),
		s.Padding(opts.TopPadding, 0, opts.BottomPadding, 0),
	).
		RowStyle(s.Padding(0)).
		EstimatedRowHeight(52).
		KeepOffset(true).
		MoveAnimation(queueMoveAnim).
		Reorder(func(rows []int, to int) {
			if st.Player != nil {
				st.Player.MoveUpcoming(rows, to)
			}
		})

	var hasPrevShuffle bool
	var prevShuffle bool
	ui.Effect(func() {
		shuf := st.Shuffle.Get()
		if !hasPrevShuffle {
			hasPrevShuffle = true
			prevShuffle = shuf
			return
		}
		if shuf != prevShuffle {
			prevShuffle = shuf
			list.ScrollTo(0, s.Start)
		}
	})

	if opts.HideScrollbars || theme.HideScrollbars {
		list.Scrollbars(false)
	} else if opts.TopPadding > 0 || opts.BottomPadding > 0 {
		list.ScrollbarInsets(s.Pad(opts.TopPadding, 0, opts.BottomPadding, 0))
	}
	return list.Element
}
