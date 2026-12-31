package domain

import "strings"

// Lossless playback mode options persisted in integrations config.
const (
	LosslessModeDisable = "disable"
	LosslessModeManual  = "manual"
	LosslessModeEnable  = "enable"
)

// NormalizeLosslessMode returns a valid lossless mode, defaulting to LosslessModeManual.
func NormalizeLosslessMode(mode string) string {
	switch strings.ToLower(strings.TrimSpace(mode)) {
	case LosslessModeDisable:
		return LosslessModeDisable
	case LosslessModeEnable:
		return LosslessModeEnable
	default:
		return LosslessModeManual
	}
}

// ArtistRef links an artist name to its YouTube Music browse ID when present.
type ArtistRef struct {
	ID   string `json:"id,omitempty"`
	Name string `json:"name"`
}

// AlbumRef links an album name to its YouTube Music browse ID when present.
type AlbumRef struct {
	ID   string `json:"id,omitempty"`
	Name string `json:"name"`
}

// Track represents a playable song or podcast episode.
type Track struct {
	ID                 string      `json:"id"`
	Title              string      `json:"title"`
	Artists            []ArtistRef `json:"artists,omitempty"`
	Album              *AlbumRef   `json:"album,omitempty"`
	Thumbnail          string      `json:"thumbnail,omitempty"`
	DurationSec        int         `json:"durationSec,omitempty"`
	Explicit           bool        `json:"explicit,omitempty"`
	IsEpisode          bool        `json:"isEpisode,omitempty"`
	SetVideoID         string      `json:"setVideoId,omitempty"`
	LibraryAddToken    string      `json:"-"`
	LibraryRemoveToken string      `json:"-"`
}

// ItemKind identifies the type of a browsable or playable shelf item.
type ItemKind string

const (
	KindSong       ItemKind = "song"
	KindEpisode    ItemKind = "episode"
	KindAlbum      ItemKind = "album"
	KindArtist     ItemKind = "artist"
	KindPlaylist   ItemKind = "playlist"
	KindPodcast    ItemKind = "podcast"
	KindBrowseLink ItemKind = "link"
)

// ShelfItem is a unified card or list entry shown in shelves, grids, and search results.
type ShelfItem struct {
	Kind         ItemKind    `json:"kind,omitempty"`
	ID           string      `json:"id,omitempty"`
	Title        string      `json:"title,omitempty"`
	Subtitle     string      `json:"subtitle,omitempty"`
	Thumbnail    string      `json:"thumbnail,omitempty"`
	PlaylistID   string      `json:"playlistId,omitempty"`
	BrowseParams string      `json:"browseParams,omitempty"`
	Color        int64       `json:"color,omitempty"`
	HasColor     bool        `json:"hasColor,omitempty"`
	Explicit     bool        `json:"explicit,omitempty"`
	DurationSec  int         `json:"durationSec,omitempty"`
	Artists      []ArtistRef `json:"artists,omitempty"`
	Album        *AlbumRef   `json:"album,omitempty"`
	Track        *Track      `json:"track,omitempty"`
}

// ToTrack converts a song or episode ShelfItem into a playable Track.
func (it ShelfItem) ToTrack() Track {
	if it.Track != nil {
		return *it.Track
	}
	return Track{
		ID:          it.ID,
		Title:       it.Title,
		Artists:     it.Artists,
		Album:       it.Album,
		Thumbnail:   it.Thumbnail,
		DurationSec: it.DurationSec,
		Explicit:    it.Explicit,
		IsEpisode:   it.Kind == KindEpisode,
	}
}

// BrowseLink points to a mood/genre page, home filter chip, or section "See All" target.
type BrowseLink struct {
	ID       string `json:"id,omitempty"`
	Title    string `json:"title,omitempty"`
	Params   string `json:"params,omitempty"`
	Color    int64  `json:"color,omitempty"`
	HasColor bool   `json:"hasColor,omitempty"`
}

// Section groups related shelf items under a heading.
type Section struct {
	Title string      `json:"title,omitempty"`
	Items []ShelfItem `json:"items,omitempty"`
	More  *BrowseLink `json:"more,omitempty"`
}

// BrowseData represents a home, charts, moods/genres, or generic browse page.
type BrowseData struct {
	Title      string       `json:"title,omitempty"`
	Chips      []BrowseLink `json:"chips,omitempty"`
	ActiveChip string       `json:"activeChip,omitempty"`
	Sections   []Section    `json:"sections,omitempty"`
	HasMore    bool         `json:"hasMore,omitempty"`
}

// AlbumDetail holds full metadata and tracks for an album page.
type AlbumDetail struct {
	ID          string      `json:"id,omitempty"`
	Title       string      `json:"title,omitempty"`
	Type        string      `json:"type,omitempty"`
	Description string      `json:"description,omitempty"`
	Thumbnail   string      `json:"thumbnail,omitempty"`
	PlaylistID  string      `json:"playlistId,omitempty"`
	Year        int         `json:"year,omitempty"`
	Artists     []ArtistRef `json:"artists,omitempty"`
	Explicit    bool        `json:"explicit,omitempty"`
	Tracks      []Track     `json:"tracks,omitempty"`
	Related     []Section   `json:"related,omitempty"`
}

// ArtistDetail holds full metadata and sections for an artist page.
type ArtistDetail struct {
	ID          string    `json:"id,omitempty"`
	Name        string    `json:"name,omitempty"`
	Description string    `json:"description,omitempty"`
	Subscribers string    `json:"subscribers,omitempty"`
	Thumbnail   string    `json:"thumbnail,omitempty"`
	Sections    []Section `json:"sections,omitempty"`
}

// PlaylistSummary represents a playlist in the user's synced library or sidebar.
type PlaylistSummary struct {
	ID         string `json:"id"`
	PlaylistID string `json:"playlistId"`
	Title      string `json:"title"`
	Subtitle   string `json:"subtitle,omitempty"`
	Author     string `json:"author,omitempty"`
	Thumbnail  string `json:"thumbnail,omitempty"`
	Editable   bool   `json:"editable,omitempty"`
	IsSystem   bool   `json:"isSystem,omitempty"`
}

// PlaylistDetail holds full metadata and items for a playlist page.
type PlaylistDetail struct {
	ID          string    `json:"id,omitempty"`
	PlaylistID  string    `json:"playlistId,omitempty"`
	Title       string    `json:"title,omitempty"`
	Author      string    `json:"author,omitempty"`
	CountText   string    `json:"countText,omitempty"`
	Description string    `json:"description,omitempty"`
	Thumbnail   string    `json:"thumbnail,omitempty"`
	Tracks      []Track   `json:"tracks,omitempty"`
	Related     []Section `json:"related,omitempty"`
	Editable    bool      `json:"editable,omitempty"`
}

// PodcastDetail holds full metadata and episodes for a podcast page.
type PodcastDetail struct {
	ID          string  `json:"id,omitempty"`
	Title       string  `json:"title,omitempty"`
	Author      string  `json:"author,omitempty"`
	Description string  `json:"description,omitempty"`
	Thumbnail   string  `json:"thumbnail,omitempty"`
	Episodes    []Track `json:"episodes,omitempty"`
}

// LyricLine is a single time-synced lyric entry.
type LyricLine struct {
	Text    string
	StartMs int64
	EndMs   int64
}

// LyricsData holds synced or plain lyrics for a video ID.
type LyricsData struct {
	VideoID string
	Source  string
	Synced  []LyricLine
	Plain   string
	Loading bool
	Err     string
}

// RepeatMode specifies queue looping behavior.
type RepeatMode int

const (
	RepeatOff RepeatMode = iota
	RepeatAll
	RepeatOne
)

// RouteKind identifies the active top-level view in the content stage.
type RouteKind int

const (
	RouteHome RouteKind = iota
	RouteCharts
	RouteMoods
	RouteSearch
	RouteFavorites
	RouteRecent
	RouteLibraryAlbums
	RouteLibraryArtists
	RouteLibrarySongs
	RouteLibraryPlaylists
	RouteAlbum
	RouteArtist
	RoutePlaylist
	RoutePodcast
	RouteBrowse
	RouteSpotify
	RouteSpotifyPlaylist
	RouteSettings
	RouteLibrary
)

// Route uniquely identifies a navigable screen and is comparable for signals/history.
type Route struct {
	Kind        RouteKind
	ID          string
	Params      string
	Title       string
	QueueTracks bool
}

// LibraryAlbum represents an album saved in the signed-in user's YouTube Music library.
type LibraryAlbum struct {
	ID         string      `json:"id,omitempty"`
	PlaylistID string      `json:"playlistId,omitempty"`
	Title      string      `json:"title,omitempty"`
	Subtitle   string      `json:"subtitle,omitempty"`
	Thumbnail  string      `json:"thumbnail,omitempty"`
	Artists    []ArtistRef `json:"artists,omitempty"`
	Explicit   bool        `json:"explicit,omitempty"`
}

// ShelfItem converts a LibraryAlbum into a ShelfItem for card grids and menus.
func (a LibraryAlbum) ShelfItem() ShelfItem {
	return ShelfItem{
		Kind:       KindAlbum,
		ID:         a.ID,
		PlaylistID: a.PlaylistID,
		Title:      a.Title,
		Subtitle:   a.Subtitle,
		Thumbnail:  a.Thumbnail,
		Artists:    a.Artists,
		Explicit:   a.Explicit,
	}
}

// LibraryArtist represents an artist saved or subscribed in the signed-in user's YouTube Music library.
type LibraryArtist struct {
	ID         string `json:"id,omitempty"`
	Name       string `json:"name,omitempty"`
	Subtitle   string `json:"subtitle,omitempty"`
	Thumbnail  string `json:"thumbnail,omitempty"`
	Subscribed bool   `json:"subscribed,omitempty"`
}

// ShelfItem converts a LibraryArtist into a ShelfItem for card grids and menus.
func (a LibraryArtist) ShelfItem() ShelfItem {
	return ShelfItem{
		Kind:      KindArtist,
		ID:        a.ID,
		Title:     a.Name,
		Subtitle:  a.Subtitle,
		Thumbnail: a.Thumbnail,
	}
}

// LibrarySnapshot is the JSON-persisted local user library and player preferences.
type LibrarySnapshot struct {
	Favorites                 []Track                      `json:"favorites"`
	Recent                    []Track                      `json:"recent"`
	RecentSearches            []string                     `json:"recentSearches"`
	Queue                     []Track                      `json:"queue,omitempty"`
	QueueIndex                int                          `json:"queueIndex,omitempty"`
	UnshuffledOrder           []int                        `json:"unshuffledOrder,omitempty"`
	PlaybackPositionMs        int64                        `json:"playbackPositionMs,omitempty"`
	Volume                    float64                      `json:"volume"`
	Shuffle                   bool                         `json:"shuffle"`
	Repeat                    RepeatMode                   `json:"repeat"`
	Appearance                string                       `json:"appearance,omitempty"` // "", "system", "light", "dark"
	InsetNowPlayingArtwork    bool                         `json:"insetNowPlayingArtwork,omitempty"`
	DisableLyricsBlur         bool                         `json:"disableLyricsBlur,omitempty"`
	HideLyricsTranslations    bool                         `json:"hideLyricsTranslations,omitempty"`
	LyricsDisplayMode         LyricsDisplayMode            `json:"lyricsDisplayMode,omitempty"`
	LyricsTranslationLanguage string                       `json:"lyricsTranslationLanguage,omitempty"`
	LyricsProviderOrder       []string                     `json:"lyricsProviderOrder,omitempty"`
	LyricsSources             map[string]string            `json:"lyricsSources,omitempty"`
	LosslessTracks            []string                     `json:"losslessTracks,omitempty"`
	Equalizer                 EqualizerSettings            `json:"equalizer,omitempty"`
	TrackEqualizers           map[string]EqualizerSettings `json:"trackEqualizers,omitempty"`
	LoudnessNormalization     bool                         `json:"loudnessNormalization,omitempty"`
	LoudnessTargetLUFS        float64                      `json:"loudnessTargetLufs,omitempty"`
	AndroidAudioOutput        AudioOutputPrefs             `json:"androidAudioOutput,omitempty"`
}

// AccountInfo holds non-sensitive profile metadata for a signed-in YouTube Music account.
type AccountInfo struct {
	ID            string `json:"id,omitempty"`
	Name          string `json:"name"`
	Email         string `json:"email,omitempty"`
	ChannelHandle string `json:"channelHandle,omitempty"`
	AvatarURL     string `json:"avatarURL,omitempty"`
	Source        string `json:"source,omitempty"`
}
