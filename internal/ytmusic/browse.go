package ytmusic

import (
	"context"
	"regexp"
	"slices"
	"strings"

	"github.com/miukyo/innertubex/pages"

	"takt/internal/domain"
)

const homeExtraPages = 2

// Home fetches the YouTube Music Home feed, following up to two continuation pages for richer content.
func (c *Client) Home(ctx context.Context, params string) (domain.BrowseData, *pages.PageContinuation, error) {
	page, err := doWithSessionRetry(ctx, c, func() (pages.BrowsePage, error) {
		return pages.Home(ctx, c.it, params)
	})
	if err != nil {
		return domain.BrowseData{}, nil, err
	}
	d := mapBrowsePage(page, "Home")
	d.ActiveChip = params
	cont := page.Continuation
	for range homeExtraPages {
		if cont == nil || ctx.Err() != nil {
			break
		}
		next, nextErr := pages.MoreSections(ctx, c.it, *cont, false)
		if nextErr != nil {
			break
		}
		incoming := mapSections(next.Sections)
		if len(incoming) == 0 {
			break
		}
		d.Sections = MergeUniqueSections(d.Sections, incoming)
		cont = next.Continuation
	}
	d.HasMore = cont != nil
	return d, cont, nil
}

// Charts fetches YouTube Music Charts.
func (c *Client) Charts(ctx context.Context, params string) (domain.BrowseData, *pages.PageContinuation, error) {
	page, err := doWithSessionRetry(ctx, c, func() (pages.BrowsePage, error) {
		return pages.Charts(ctx, c.it, params)
	})
	if err != nil {
		return domain.BrowseData{}, nil, err
	}
	d := mapBrowsePage(page, "Charts")
	d.ActiveChip = params
	d.HasMore = page.Continuation != nil
	return d, page.Continuation, nil
}

// MoodsAndGenres fetches the Moods & Genres browse page.
func (c *Client) MoodsAndGenres(ctx context.Context) (domain.BrowseData, *pages.PageContinuation, error) {
	page, err := doWithSessionRetry(ctx, c, func() (pages.BrowsePage, error) {
		return pages.MoodsAndGenres(ctx, c.it)
	})
	if err != nil {
		return domain.BrowseData{}, nil, err
	}
	d := mapBrowsePage(page, "Moods & Genres")
	d.HasMore = page.Continuation != nil
	return d, page.Continuation, nil
}

// Browse fetches any generic YouTube Music browse page (mood detail, section "See All", etc.).
func (c *Client) Browse(ctx context.Context, browseID, params, fallbackTitle string) (domain.BrowseData, *pages.PageContinuation, error) {
	page, err := doWithSessionRetry(ctx, c, func() (pages.BrowsePage, error) {
		return pages.GetBrowsePage(ctx, c.it, browseID, params, false)
	})
	if err != nil {
		return domain.BrowseData{}, nil, err
	}
	if fallbackTitle == "" {
		fallbackTitle = "Browse"
	}
	d := mapBrowsePage(page, fallbackTitle)
	d.ActiveChip = params
	d.HasMore = page.Continuation != nil
	return d, page.Continuation, nil
}

// MoreBrowseSections fetches the next page of sections for a browse or Home continuation token.
func (c *Client) MoreBrowseSections(ctx context.Context, cont pages.PageContinuation) ([]domain.Section, *pages.PageContinuation, error) {
	page, err := doWithSessionRetry(ctx, c, func() (pages.BrowsePage, error) {
		return pages.MoreSections(ctx, c.it, cont, false)
	})
	if err != nil {
		return nil, nil, err
	}
	return mapSections(page.Sections), page.Continuation, nil
}

// MergeUniqueSections appends sections from incoming that are not already present in existing.
func MergeUniqueSections(existing, incoming []domain.Section) []domain.Section {
	out := make([]domain.Section, 0, len(existing)+len(incoming))
	seen := make(map[string]struct{}, len(existing)+len(incoming))
	keyOf := func(sec domain.Section) string {
		first := ""
		if len(sec.Items) > 0 {
			first = sec.Items[0].ID
		}
		return strings.TrimSpace(sec.Title) + "|" + first
	}
	for _, sec := range existing {
		seen[keyOf(sec)] = struct{}{}
		out = append(out, sec)
	}
	for _, sec := range incoming {
		k := keyOf(sec)
		if _, dup := seen[k]; dup {
			continue
		}
		seen[k] = struct{}{}
		out = append(out, sec)
	}
	return out
}

// Album fetches full album metadata and tracklist.
func (c *Client) Album(ctx context.Context, browseID string) (*domain.AlbumDetail, error) {
	page, err := doWithSessionRetry(ctx, c, func() (*pages.AlbumPage, error) {
		return pages.GetAlbumPage(ctx, c.it, browseID)
	})
	if err != nil || page == nil {
		return nil, err
	}
	return mapAlbumPage(page), nil
}

func mapAlbumPage(page *pages.AlbumPage) *domain.AlbumDetail {
	year := 0
	if page.Album.Year != nil {
		year = *page.Album.Year
	}
	thumb := domain.HighResThumb(page.Album.Thumbnail, 544)
	albumArtists := mapArtistRefs(page.Album.Artists)
	tracks := make([]domain.Track, 0, len(page.Songs))
	for _, s := range page.Songs {
		t := mapSong(s)
		if len(t.Artists) == 0 && len(albumArtists) > 0 {
			t.Artists = slices.Clone(albumArtists)
		}
		if t.Thumbnail == "" {
			t.Thumbnail = thumb
		}
		if t.Album == nil {
			t.Album = &domain.AlbumRef{ID: page.Album.ID, Name: page.Album.Title}
		}
		tracks = append(tracks, t)
	}
	return &domain.AlbumDetail{
		ID:          page.Album.ID,
		Title:       page.Album.Title,
		Type:        page.Type,
		Description: page.Description,
		Thumbnail:   thumb,
		PlaylistID:  page.Album.PlaylistID,
		Year:        year,
		Artists:     albumArtists,
		Explicit:    page.Album.Explicit,
		Tracks:      tracks,
		Related:     mapSections(page.Sections),
	}
}

// Artist fetches an artist profile page with top songs, albums, and related sections.
func (c *Client) Artist(ctx context.Context, browseID string) (*domain.ArtistDetail, error) {
	page, err := doWithSessionRetry(ctx, c, func() (*pages.ArtistPage, error) {
		return pages.GetArtistPage(ctx, c.it, browseID)
	})
	if err != nil || page == nil {
		return nil, err
	}
	return &domain.ArtistDetail{
		ID:          NormalizeArtistID(page.Artist.ID),
		Name:        page.Artist.Title,
		Description: page.Description,
		Subscribers: page.SubscriberCountText,
		Thumbnail:   domain.HighResThumb(page.Artist.Thumbnail, 544),
		Sections:    mapSections(page.Sections),
	}, nil
}

// Playlist fetches a playlist page and its tracks (authenticated when signed in).
func (c *Client) Playlist(ctx context.Context, playlistID string) (*domain.PlaylistDetail, error) {
	setLogin := c.IsAuthenticated()
	page, err := doWithSessionRetry(ctx, c, func() (*pages.PlaylistPage, error) {
		return pages.GetPlaylistPage(ctx, c.it, playlistID, setLogin)
	})
	if err != nil || page == nil {
		return nil, err
	}
	author := ""
	if page.Playlist.Author != nil {
		author = page.Playlist.Author.Name
	}
	allItems := make([]pages.YTItem, 0, len(page.Items.Items))
	allItems = append(allItems, page.Items.Items...)
	cont := page.Items.Continuation
	for range playlistListExtraPages {
		if cont == nil || ctx.Err() != nil {
			break
		}
		next, nextErr := pages.MoreItems(ctx, c.it, *cont, setLogin)
		if nextErr != nil || len(next.Items) == 0 {
			break
		}
		allItems = append(allItems, next.Items...)
		cont = next.Continuation
	}
	tracks := make([]domain.Track, 0, len(allItems))
	hasSetVideoID := false
	for _, it := range allItems {
		switch x := it.(type) {
		case pages.SongItem:
			tr := mapSong(x)
			if tr.SetVideoID != "" {
				hasSetVideoID = true
			}
			tracks = append(tracks, tr)
		case pages.EpisodeItem:
			tr := mapEpisode(x)
			if tr.SetVideoID != "" {
				hasSetVideoID = true
			}
			tracks = append(tracks, tr)
		}
	}
	plID := domain.NormalizePlaylistID(page.Playlist.PlaylistID())
	if plID == "" {
		plID = domain.NormalizePlaylistID(playlistID)
	}
	return &domain.PlaylistDetail{
		ID:          page.Playlist.ID,
		PlaylistID:  plID,
		Title:       page.Playlist.Title,
		Author:      author,
		CountText:   page.CountText,
		Description: page.Description,
		Thumbnail:   domain.HighResThumb(page.Playlist.Thumbnail, 544),
		Tracks:      tracks,
		Related:     mapSections(page.Sections),
		Editable:    setLogin && !domain.IsSystemPlaylistID(plID) && hasSetVideoID,
	}, nil
}

// Podcast fetches a podcast show page and its episodes.
func (c *Client) Podcast(ctx context.Context, browseID string) (*domain.PodcastDetail, error) {
	page, err := doWithSessionRetry(ctx, c, func() (*pages.PodcastPage, error) {
		return pages.GetPodcastPage(ctx, c.it, browseID, false)
	})
	if err != nil || page == nil {
		return nil, err
	}
	author := ""
	if page.Podcast.Author != nil {
		author = page.Podcast.Author.Name
	}
	eps := make([]domain.Track, 0, len(page.Episodes.Items))
	for _, ep := range page.Episodes.Items {
		eps = append(eps, mapEpisode(ep))
	}
	return &domain.PodcastDetail{
		ID:          page.Podcast.ID,
		Title:       page.Podcast.Title,
		Author:      author,
		Description: page.Description,
		Thumbnail:   domain.HighResThumb(page.Podcast.Thumbnail, 544),
		Episodes:    eps,
	}, nil
}

// WatchQueuePage holds tracks returned by YouTube Music's Up Next queue and its continuation cursor.
type WatchQueuePage struct {
	Tracks         []domain.Track
	PlaylistID     string
	Continuation   *pages.PageContinuation
	LyricsBrowseID string
}

func mapWatchQueuePage(q pages.WatchQueue, playlistID string) WatchQueuePage {
	tracks := make([]domain.Track, 0, len(q.Items.Items))
	for _, s := range q.Items.Items {
		tracks = append(tracks, mapSong(s))
	}
	return WatchQueuePage{
		Tracks:         tracks,
		PlaylistID:     playlistID,
		Continuation:   q.Items.Continuation,
		LyricsBrowseID: q.LyricsBrowseID,
	}
}

// UpNextQueue fetches a radio/Up Next watch queue seeded from videoID, preferring RDAMVM<videoID>.
func (c *Client) UpNextQueue(ctx context.Context, videoID string) (WatchQueuePage, error) {
	id := strings.TrimSpace(videoID)
	if id == "" {
		return WatchQueuePage{}, nil
	}
	radioID := "RDAMVM" + id
	q, err := pages.GetWatchQueue(ctx, c.it, id, radioID, "")
	if err == nil && len(q.Items.Items) > 1 {
		return mapWatchQueuePage(q, radioID), nil
	}
	fallback, fbErr := pages.GetWatchQueue(ctx, c.it, id, "", "")
	if fbErr == nil {
		return mapWatchQueuePage(fallback, ""), nil
	}
	if err == nil {
		return mapWatchQueuePage(q, radioID), nil
	}
	return WatchQueuePage{}, fbErr
}

// MoreWatchQueue fetches the next page of Up Next tracks for a continuation cursor.
func (c *Client) MoreWatchQueue(ctx context.Context, cont pages.PageContinuation, playlistID string) (WatchQueuePage, error) {
	items, err := pages.MoreQueue(ctx, c.it, cont, playlistID)
	if err != nil {
		return WatchQueuePage{}, err
	}
	tracks := make([]domain.Track, 0, len(items.Items))
	for _, s := range items.Items {
		tracks = append(tracks, mapSong(s))
	}
	return WatchQueuePage{
		Tracks:       tracks,
		PlaylistID:   playlistID,
		Continuation: items.Continuation,
	}, nil
}

// WatchQueue fetches radio/next tracks and optional lyrics browse ID for a video/playlist.
func (c *Client) WatchQueue(ctx context.Context, videoID, playlistID string) ([]domain.Track, string, error) {
	q, err := pages.GetWatchQueue(ctx, c.it, videoID, playlistID, "")
	if err != nil {
		return nil, "", err
	}
	page := mapWatchQueuePage(q, playlistID)
	return page.Tracks, page.LyricsBrowseID, nil
}

// Lyrics fetches synced lyrics when available, falling back to plain lyrics.
func (c *Client) Lyrics(ctx context.Context, videoID, lyricsBrowseID string) (domain.LyricsData, error) {
	out := domain.LyricsData{VideoID: videoID}
	browseID := strings.TrimSpace(lyricsBrowseID)
	if browseID == "" {
		q, err := pages.GetWatchQueue(ctx, c.it, videoID, "", "")
		if err != nil {
			out.Err = err.Error()
			return out, err
		}
		browseID = strings.TrimSpace(q.LyricsBrowseID)
	}
	if browseID == "" {
		return out, nil
	}

	synced, err := pages.GetSyncedLyrics(ctx, c.it, browseID)
	if err == nil && synced != nil && len(synced.Lines) > 0 {
		out.Synced = make([]domain.LyricLine, 0, len(synced.Lines))
		for _, ln := range synced.Lines {
			out.Synced = append(out.Synced, domain.LyricLine{
				Text:    ln.Text,
				StartMs: ln.StartMillis,
				EndMs:   ln.EndMillis,
			})
		}
		return out, nil
	}

	plain, pErr := pages.GetLyrics(ctx, c.it, browseID)
	if pErr != nil {
		if err != nil {
			out.Err = err.Error()
			return out, err
		}
		out.Err = pErr.Error()
		return out, pErr
	}
	if plain != nil {
		out.Plain = strings.TrimSpace(plain.Text)
	}
	return out, nil
}

func mapBrowsePage(page pages.BrowsePage, fallbackTitle string) domain.BrowseData {
	title := strings.TrimSpace(page.Title)
	if title == "" {
		title = fallbackTitle
	}
	chips := make([]domain.BrowseLink, 0, len(page.Chips))
	for _, ch := range page.Chips {
		link := domain.BrowseLink{
			ID:     ch.ID,
			Title:  ch.Title,
			Params: ch.Params,
		}
		if ch.Color != nil {
			link.Color = *ch.Color
			link.HasColor = true
		}
		chips = append(chips, link)
	}
	return domain.BrowseData{
		Title:    title,
		Chips:    chips,
		Sections: mapSections(page.Sections),
		HasMore:  page.Continuation != nil,
	}
}

func mapSections(sections []pages.Section) []domain.Section {
	out := make([]domain.Section, 0, len(sections))
	for _, sec := range sections {
		items := make([]domain.ShelfItem, 0, len(sec.Items))
		for _, raw := range sec.Items {
			if mapped, ok := mapYTItem(raw); ok {
				items = append(items, mapped)
			}
		}
		if len(items) == 0 {
			continue
		}
		items = inheritLeadingArtist(items)
		ds := domain.Section{
			Title: sec.Title,
			Items: items,
		}
		if sec.More != nil {
			more := domain.BrowseLink{
				ID:     sec.More.ID,
				Title:  sec.More.Title,
				Params: sec.More.Params,
			}
			if sec.More.Color != nil {
				more.Color = *sec.More.Color
				more.HasColor = true
			}
			ds.More = &more
		}
		out = append(out, ds)
	}
	return out
}

func inheritLeadingArtist(items []domain.ShelfItem) []domain.ShelfItem {
	if len(items) < 2 || items[0].Kind != domain.KindArtist {
		return items
	}
	name := strings.TrimSpace(items[0].Title)
	if name == "" {
		return items
	}
	for i := 1; i < len(items); i++ {
		item := &items[i]
		if item.Kind != domain.KindSong || len(item.Artists) > 0 {
			continue
		}
		if item.Track != nil && len(item.Track.Artists) > 0 {
			continue
		}
		artist := domain.ArtistRef{ID: items[0].ID, Name: name}
		item.Artists = []domain.ArtistRef{artist}
		if item.Track != nil {
			item.Track.Artists = []domain.ArtistRef{artist}
		}
		item.Subtitle = songSubtitle(item.Artists, item.Album)
	}
	return items
}

func songSubtitle(artists []domain.ArtistRef, album *domain.AlbumRef) string {
	sub := domain.JoinArtists(artists)
	if album != nil && album.Name != "" {
		if sub != "" {
			sub += " · " + album.Name
		} else {
			sub = album.Name
		}
	}
	return sub
}

func mapYTItem(raw pages.YTItem) (domain.ShelfItem, bool) {
	switch x := raw.(type) {
	case pages.SongItem:
		tr := mapSong(x)
		sub := songSubtitle(tr.Artists, tr.Album)
		return domain.ShelfItem{
			Kind:        domain.KindSong,
			ID:          x.ID,
			Title:       x.Title,
			Subtitle:    sub,
			Thumbnail:   tr.Thumbnail,
			Explicit:    x.Explicit,
			DurationSec: tr.DurationSec,
			Artists:     tr.Artists,
			Album:       tr.Album,
			Track:       &tr,
		}, x.ID != ""
	case pages.EpisodeItem:
		tr := mapEpisode(x)
		sub := x.Subtitle
		if sub == "" && x.Author != nil {
			sub = x.Author.Name
		}
		return domain.ShelfItem{
			Kind:        domain.KindEpisode,
			ID:          x.ID,
			Title:       x.Title,
			Subtitle:    sub,
			Thumbnail:   tr.Thumbnail,
			DurationSec: tr.DurationSec,
			Artists:     tr.Artists,
			Track:       &tr,
		}, x.ID != ""
	case pages.AlbumItem:
		artists := mapArtistRefs(x.Artists)
		sub := domain.JoinArtists(artists)
		if x.Year != nil && *x.Year > 0 {
			yr := formatInt(*x.Year)
			if sub != "" {
				sub += " · " + yr
			} else {
				sub = yr
			}
		}
		return domain.ShelfItem{
			Kind:       domain.KindAlbum,
			ID:         x.ID,
			Title:      x.Title,
			Subtitle:   sub,
			Thumbnail:  domain.HighResThumb(x.Thumbnail, 400),
			PlaylistID: x.PlaylistID,
			Explicit:   x.Explicit,
			Artists:    artists,
		}, x.ID != ""
	case pages.ArtistItem:
		return domain.ShelfItem{
			Kind:      domain.KindArtist,
			ID:        NormalizeArtistID(x.ID),
			Title:     x.Title,
			Subtitle:  x.Subtitle,
			Thumbnail: domain.HighResThumb(x.Thumbnail, 400),
		}, x.ID != ""
	case pages.PlaylistItem:
		sub := x.Subtitle
		if sub == "" && x.Author != nil {
			sub = x.Author.Name
		}
		return domain.ShelfItem{
			Kind:       domain.KindPlaylist,
			ID:         x.ID,
			PlaylistID: x.PlaylistID(),
			Title:      x.Title,
			Subtitle:   sub,
			Thumbnail:  domain.HighResThumb(x.Thumbnail, 400),
		}, x.ID != ""
	case pages.PodcastItem:
		sub := ""
		if x.Author != nil {
			sub = x.Author.Name
		}
		return domain.ShelfItem{
			Kind:      domain.KindPodcast,
			ID:        x.ID,
			Title:     x.Title,
			Subtitle:  sub,
			Thumbnail: domain.HighResThumb(x.Thumbnail, 400),
		}, x.ID != ""
	case pages.BrowseLink:
		it := domain.ShelfItem{
			Kind:         domain.KindBrowseLink,
			ID:           x.ID,
			Title:        x.Title,
			Thumbnail:    domain.HighResThumb(x.Thumbnail, 400),
			BrowseParams: x.Params,
		}
		if x.Color != nil {
			it.Color = *x.Color
			it.HasColor = true
		}
		return it, x.ID != ""
	default:
		return domain.ShelfItem{}, false
	}
}

func mapSong(s pages.SongItem) domain.Track {
	dur := 0
	if s.DurationSeconds != nil {
		dur = *s.DurationSeconds
	}
	var alb *domain.AlbumRef
	if s.Album != nil && (s.Album.Name != "" || s.Album.ID != "") {
		alb = &domain.AlbumRef{ID: s.Album.ID, Name: s.Album.Name}
	}
	return domain.Track{
		ID:          s.ID,
		Title:       s.Title,
		Artists:     mapArtistRefs(s.Artists),
		Album:       alb,
		Thumbnail:   domain.HighResThumb(s.Thumbnail, 240),
		DurationSec: dur,
		Explicit:    s.Explicit,
		SetVideoID:  s.PlaylistSetVideoID,
	}
}

var playCountRe = regexp.MustCompile(`(?i)^(?:no|[<≤]?[\s\x{00a0}\x{202f}]*\d+(?:[.,\s\x{00a0}\x{202f}]\d+)*[\s\x{00a0}\x{202f}]*[kmbt]?\+?)[\s\x{00a0}\x{202f}]+(?:plays?|views?|listens?)$`)

func isPlayCountText(s string) bool {
	return playCountRe.MatchString(strings.TrimSpace(s))
}

func mapEpisode(e pages.EpisodeItem) domain.Track {
	dur := 0
	if e.DurationSeconds != nil {
		dur = *e.DurationSeconds
	}
	var artists []domain.ArtistRef
	if e.Author != nil {
		id := NormalizeArtistID(e.Author.ID)
		name := strings.TrimSpace(e.Author.Name)
		if name != "" && (id != "" || !isPlayCountText(name)) {
			artists = []domain.ArtistRef{{ID: id, Name: name}}
		}
	}
	return domain.Track{
		ID:          e.ID,
		Title:       e.Title,
		Artists:     artists,
		Thumbnail:   domain.HighResThumb(e.Thumbnail, 240),
		DurationSec: dur,
		IsEpisode:   true,
		SetVideoID:  e.PlaylistSetVideoID,
	}
}

func mapArtistRefs(refs []pages.ArtistRef) []domain.ArtistRef {
	if len(refs) == 0 {
		return nil
	}
	out := make([]domain.ArtistRef, 0, len(refs))
	for _, r := range refs {
		id := NormalizeArtistID(r.ID)
		name := strings.TrimSpace(r.Name)
		if name == "" && id == "" {
			continue
		}
		if id == "" && isPlayCountText(name) {
			continue
		}
		out = append(out, domain.ArtistRef{ID: id, Name: name})
	}
	if len(out) == 0 {
		return nil
	}
	return out
}

func formatInt(v int) string {
	if v == 0 {
		return "0"
	}
	neg := v < 0
	if neg {
		v = -v
	}
	var buf [20]byte
	i := len(buf)
	for v > 0 {
		i--
		buf[i] = byte('0' + v%10)
		v /= 10
	}
	if neg {
		i--
		buf[i] = '-'
	}
	return string(buf[i:])
}
