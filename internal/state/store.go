package state

import (
	"context"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"
	"github.com/miukyo/innertubex/pages"

	"takt/internal/artwork"
	"takt/internal/auth"
	"takt/internal/cache"
	"takt/internal/domain"
	"takt/internal/integrations"
	"takt/internal/integrations/discord"
	"takt/internal/integrations/spotify"
	"takt/internal/lossless"
	"takt/internal/player"
	"takt/internal/storage"
	"takt/internal/updater"
	"takt/internal/ytmusic"
	"takt/plugins/amlyrics"
)

// Store holds all reactive UI signals and coordinates background service calls.
type Store struct {
	YT        *ytmusic.Client
	Player    *player.Engine
	Art       *artwork.Cache
	Storage   *storage.Store
	AuthStore *auth.Store

	postMu       sync.RWMutex
	postFn       func(func())
	pendingPosts []func()

	winMu       sync.RWMutex
	win         *mygo.Window
	winFocusOff func()

	cancelMu            sync.Mutex
	navCancel           context.CancelFunc
	navTimeout          time.Duration
	searchCancel        context.CancelFunc
	suggestCancel       context.CancelFunc
	lyricsCancel        context.CancelFunc
	lyricsTransCancel   context.CancelFunc
	losslessCheckCancel context.CancelFunc
	navGen              atomic.Uint64
	searchGen           atomic.Uint64
	suggestGen          atomic.Uint64
	lyricsGen           atomic.Uint64
	lyricsTransGen      atomic.Uint64
	losslessCheckGen    atomic.Uint64
	browseCont          *pages.PageContinuation
	searchCont          *pages.PageContinuation
	loadedInit          atomic.Bool
	toastFn             func(string)

	pages *pageCache

	authMu                       sync.Mutex
	authPersistMu                sync.Mutex
	ytAuthMu                     sync.Mutex
	authVerifyMu                 sync.Mutex
	authVerifyTimestampsMu       sync.Mutex
	lastVerifiedAt               time.Time
	lastWebViewRefreshAt         time.Time
	lastWebViewSignedOutAt       time.Time
	authRecoverMu                sync.Mutex
	authRecoveryInFlight         bool
	lastAuthRecoveryAt           time.Time
	authCancel                   context.CancelFunc
	authAutoRefreshCancel        context.CancelFunc
	authAutoRefreshRunning       bool
	authResumeTimer              *time.Timer
	authRefreshInterval          time.Duration
	authWebViewKeepAliveInterval time.Duration
	webViewCancel                func()
	authGen                      atomic.Uint64
	webViewLoginFn               func(*mygo.Window, func(string), func(auth.WebViewLoginResult, error)) func()
	webViewRefreshFn             func(context.Context, *mygo.Window) (auth.WebViewLoginResult, error)

	historyMu      sync.Mutex
	historySync    syncRunner
	historyFetchFn func(context.Context) (ytmusic.HistoryPage, error)
	sessionRecent  []domain.Track

	playbackSavedPosMs int64
	playbackSavedAt    time.Time

	playlistMu       sync.Mutex
	playlistSync     syncRunner
	playlistFetchFn  func(context.Context, string) ([]domain.PlaylistSummary, error)
	ownedPlaylistIDs map[string]struct{}

	favoritesMu      sync.Mutex
	favoritesSync    syncRunner
	favoritesFetchFn func(context.Context) ([]domain.Track, error)
	likeVideoFn      func(context.Context, string) error
	unlikeVideoFn    func(context.Context, string) error
	favToggleGen     map[string]uint64

	libraryMu           sync.Mutex
	librarySync         syncRunner
	libAlbumsFetchFn    func(context.Context) ([]domain.LibraryAlbum, error)
	libArtistsFetchFn   func(context.Context) ([]domain.LibraryArtist, error)
	libSongsFetchFn     func(context.Context) ([]domain.Track, error)
	subscribeArtistFn   func(context.Context, string) error
	unsubscribeArtistFn func(context.Context, string) error
	addAlbumLibFn       func(context.Context, string) error
	removeAlbumLibFn    func(context.Context, string) error
	editSongLibFn       func(context.Context, string) error
	resolveSongTokensFn func(context.Context, string) (string, string, error)

	lyricsFetcherMu   sync.RWMutex
	amLyricsFetcher   *amlyrics.Fetcher
	lyricsTranslator  *amlyrics.Translator
	lyricsSources     map[string]string
	lyricsBaseVideoID string
	lyricsBaseSources []*amlyrics.SourceResult
	lyricsVisible     atomic.Bool
	lyricsVisTracked  atomic.Bool

	eqMu            sync.RWMutex
	trackEqualizers map[string]domain.EqualizerSettings

	integMu             sync.Mutex
	integStore          *integrations.Store
	integCfg            integrations.Config
	discordRPC          *discord.Client
	spotifyClient       *spotify.Client
	spotifyMatchCache   *spotify.MatchCache
	spotifyToken        spotify.TokenInfo
	spotifyClientToken  string
	spotifyLoginCancel  func()
	spotifyHarvestFn    func(context.Context, string, string) (spotify.TokenInfo, error)
	spotifyLoginFn      func(*mygo.Window, func(string), func(string, string, bool, error)) func()
	spotifySearchFn     func(context.Context, string) ([]domain.Track, error)
	losslessClient      *lossless.Client
	losslessTracks      map[string]struct{}
	losslessLoginFn     func(*mygo.Window, func(string), func(string, bool, error)) func()
	losslessLoginCancel func()
	losslessAutoLoginFn func(*mygo.Window, func(string), func(string, bool, error)) func()
	losslessAutoCancel  func()
	losslessAutoTried   bool
	openExternalFn      func(string) error

	updaterMu             sync.Mutex
	androidUpdater        *updater.Service
	updateDialogAutoShown bool

	// Authentication / Account
	AuthDialog        *ui.Signal[bool]
	Account           *ui.Signal[*domain.AccountInfo]
	Accounts          *ui.Signal[[]domain.AccountInfo]
	AuthBusy          *ui.Signal[bool]
	AuthStatus        *ui.Signal[string]
	AuthErr           *ui.Signal[string]
	HistorySyncing    *ui.Signal[bool]
	HistorySyncErr    *ui.Signal[string]
	HistorySyncedAt   *ui.Signal[int64]
	FavoritesSyncing  *ui.Signal[bool]
	FavoritesSyncErr  *ui.Signal[string]
	FavoritesSyncedAt *ui.Signal[int64]

	// Navigation
	SidebarID        *ui.Signal[string]
	Route            *ui.Signal[domain.Route]
	History          *ui.Signal[[]domain.Route]
	HistoryIdx       *ui.Signal[int]
	SidebarCollapsed *ui.Signal[bool]
	InspectorOpen    *ui.Signal[bool]
	InspectorTab     *ui.Signal[int] // 0 = Up Next, 1 = Lyrics
	FullViewOpen     *ui.Signal[bool]
	FullViewTab      *ui.Signal[int] // 0 = Lyrics, 1 = Up Next
	OpenURLDialog    *ui.Signal[bool]
	OpenURLInput     *ui.Signal[string]

	// Browse views (Home, Charts, Moods, generic Browse)
	BrowseData        *ui.Signal[domain.BrowseData]
	BrowseLoading     *ui.Signal[bool]
	BrowseLoadingMore *ui.Signal[bool]
	BrowseHasMore     *ui.Signal[bool]
	BrowseErr         *ui.Signal[string]

	// Search
	SearchQuery       *ui.Signal[string]
	SearchScope       *ui.Signal[int]
	SearchResults     *ui.Signal[[]domain.Section]
	SearchLoading     *ui.Signal[bool]
	SearchLoadingMore *ui.Signal[bool]
	SearchErr         *ui.Signal[string]
	SearchHasMore     *ui.Signal[bool]
	SearchSuggestions *ui.Signal[[]string]
	SearchSubmitted   *ui.Signal[string]

	// Detail views
	AlbumData     *ui.Signal[*domain.AlbumDetail]
	ArtistData    *ui.Signal[*domain.ArtistDetail]
	PlaylistData  *ui.Signal[*domain.PlaylistDetail]
	PodcastData   *ui.Signal[*domain.PodcastDetail]
	DetailLoading *ui.Signal[bool]
	DetailErr     *ui.Signal[string]

	// Playback
	CurrentTrack *ui.Signal[*domain.Track]
	Playing      *ui.Signal[bool]
	Buffering    *ui.Signal[bool]
	PlayerErr    *ui.Signal[string]
	PositionSec  *ui.Signal[float64]
	DurationSec  *ui.Signal[float64]
	Progress     *ui.Signal[float64]
	Volume       *ui.Signal[float64]
	Muted        *ui.Signal[bool]
	Shuffle      *ui.Signal[bool]
	Repeat       *ui.Signal[domain.RepeatMode]
	Queue        *ui.Signal[[]domain.Track]
	QueueUIDs    *ui.Signal[[]uint64]
	QueueIndex   *ui.Signal[int]
	QueueLoading *ui.Signal[bool]
	AudioQuality *ui.Signal[domain.AudioQuality]
	Lyrics       *ui.Signal[domain.LyricsData]
	LyricsState  *ui.Signal[amlyrics.State]

	// Local Preferences & Synced Library
	Favorites       *ui.Signal[[]domain.Track]
	Recent          *ui.Signal[[]domain.Track]
	RecentSearches  *ui.Signal[[]string]
	LibraryFilter   *ui.Signal[string]
	LibraryAlbums   *ui.Signal[[]domain.LibraryAlbum]
	LibraryArtists  *ui.Signal[[]domain.LibraryArtist]
	LibrarySongs    *ui.Signal[[]domain.Track]
	LibrarySyncing  *ui.Signal[bool]
	LibrarySyncErr  *ui.Signal[string]
	LibrarySyncedAt *ui.Signal[int64]

	// Synced Playlists & Dialogs
	PlaylistsSectionOpen      *ui.Signal[bool]
	UserPlaylists             *ui.Signal[[]domain.PlaylistSummary]
	PlaylistsSyncing          *ui.Signal[bool]
	PlaylistsSyncErr          *ui.Signal[string]
	PlaylistsSyncedAt         *ui.Signal[int64]
	PlaylistPickerOpen        *ui.Signal[bool]
	PlaylistPickerTrack       *ui.Signal[*domain.Track]
	PlaylistPickerSourceID    *ui.Signal[string]
	PlaylistPickerSourceTitle *ui.Signal[string]
	PlaylistPickerNewName     *ui.Signal[string]
	PlaylistCreateOpen        *ui.Signal[bool]
	PlaylistCreateTitle       *ui.Signal[string]
	PlaylistCreateDesc        *ui.Signal[string]
	PlaylistEditOpen          *ui.Signal[bool]
	PlaylistEditID            *ui.Signal[string]
	PlaylistEditTitle         *ui.Signal[string]
	PlaylistEditDesc          *ui.Signal[string]
	PlaylistEditConfirmDelete *ui.Signal[bool]
	PlaylistManageBusy        *ui.Signal[bool]
	PlaylistManageErr         *ui.Signal[string]

	// App Settings
	SettingsCategory          *ui.Signal[int] // 0=General, 1=Playback & Lyrics, 2=Integrations, 3=Storage & Cache, 4=Equalizer
	Appearance                *ui.Signal[string]
	FullCoverArtwork          *ui.Signal[bool]
	LyricsBlur                *ui.Signal[bool]
	LyricsShowTranslations    *ui.Signal[bool]
	LyricsDisplayMode         *ui.Signal[domain.LyricsDisplayMode]
	LyricsTranslationLanguage *ui.Signal[string]
	LyricsTranslating         *ui.Signal[bool]
	LyricsProviderOrder       *ui.Signal[[]string]
	ArtworkCacheBytes         *ui.Signal[int64]
	LyricsCacheBytes          *ui.Signal[int64]
	PageCacheBytes            *ui.Signal[int64]
	EqualizerDialogOpen       *ui.Signal[bool]
	EqScope                   *ui.Signal[int] // 0=All Songs (Global), 1=This Song
	GlobalEqualizer           *ui.Signal[domain.EqualizerSettings]
	ActiveEqualizer           *ui.Signal[domain.EqualizerSettings]
	CurrentTrackHasCustomEq   *ui.Signal[bool]
	TrackEqualizerCount       *ui.Signal[int]
	LoudnessNormalization     *ui.Signal[bool]
	LoudnessTargetLUFS        *ui.Signal[float64]
	LoudnessStatus            *ui.Signal[player.LoudnessStatus]
	AudioOutputAvailable      *ui.Signal[bool]
	AudioOutputDevices        *ui.Signal[[]domain.AudioOutputDevice]
	AudioOutputStatus         *ui.Signal[domain.AudioOutputStatus]
	AudioOutputPrefs          *ui.Signal[domain.AudioOutputPrefs]
	AudioOutputSheetOpen      *ui.Signal[bool]
	AppUpdate                 *ui.Signal[domain.UpdateState]
	UpdateDialogOpen          *ui.Signal[bool]

	// Integrations & Spotify
	IntegrationsStatus            *ui.Signal[string]
	IntegrationsErr               *ui.Signal[string]
	IntegrationsBusy              *ui.Signal[bool]
	SpotifyConnected              *ui.Signal[bool]
	LosslessConnected             *ui.Signal[bool]
	LosslessMode                  *ui.Signal[string]
	CurrentTrackLosslessAvailable *ui.Signal[bool]
	LosslessStatus                *ui.Signal[string]
	SpotifyDisplayName            *ui.Signal[string]
	SpotifySpDcInput              *ui.Signal[string]
	SpotifyURLInput               *ui.Signal[string]
	SpotifyPlaylists              *ui.Signal[[]spotify.PlaylistSummary]
	SpotifyActivePlaylist         *ui.Signal[*spotify.PlaylistDetail]
	SpotifyLoading                *ui.Signal[bool]
	SpotifyErr                    *ui.Signal[string]
	SpotifyImportBusy             *ui.Signal[bool]
	SpotifyImportProgress         *ui.Signal[string]
	DiscordEnabled                *ui.Signal[bool]
	DiscordAppID                  *ui.Signal[string]
	DiscordActivityType           *ui.Signal[int]
	DiscordStatusDisplayType      *ui.Signal[int]
	DiscordShowWhenPaused         *ui.Signal[bool]
	DiscordShowListenButton       *ui.Signal[bool]
	DiscordConnected              *ui.Signal[bool]
	DiscordLastErr                *ui.Signal[string]
}

// NewStore constructs a reactive Store initialized from saved library preferences.
func NewStore(
	yt *ytmusic.Client,
	eng *player.Engine,
	art *artwork.Cache,
	store *storage.Store,
	initial domain.LibrarySnapshot,
) *Store {
	vol := initial.Volume
	if vol <= 0 && len(initial.Favorites) == 0 && len(initial.Recent) == 0 {
		vol = 0.85
	}
	home := domain.Route{Kind: domain.RouteHome, Title: "Home"}
	defaultInteg := integrations.DefaultConfig()
	queue := slices.Clone(initial.Queue)
	queueUIDs := []uint64{}
	if eng != nil {
		queueUIDs = slices.Clone(eng.Snapshot().QueueUIDs)
	}
	queueIndex := initial.QueueIndex
	var currentTrack *domain.Track
	positionSec := float64(0)
	durationSec := float64(0)
	progress := float64(0)
	if len(queue) == 0 {
		queue = []domain.Track{}
		queueIndex = -1
	} else {
		if queueIndex < 0 {
			queueIndex = 0
		} else if queueIndex >= len(queue) {
			queueIndex = len(queue) - 1
		}
		t := queue[queueIndex]
		currentTrack = currentTrackWithHighResArtwork(&t)
		positionSec = float64(max(initial.PlaybackPositionMs, 0)) / 1000
		durationSec = float64(max(t.DurationSec, 0))
		if durationSec > 0 {
			positionSec = min(positionSec, durationSec)
			progress = positionSec / durationSec
		}
	}
	initialLyricsMode := domain.ResolveInitialLyricsDisplayMode(string(initial.LyricsDisplayMode), initial.HideLyricsTranslations)
	st := &Store{
		YT:      yt,
		Player:  eng,
		Art:     art,
		Storage: store,

		pages:            newPageCache(""),
		ownedPlaylistIDs: make(map[string]struct{}),
		favToggleGen:     make(map[string]uint64),
		amLyricsFetcher:  amlyrics.NewFetcher(amlyrics.FetcherConfig{CacheDir: cache.DefaultDir("lyrics"), ProviderOrder: initial.LyricsProviderOrder}),
		lyricsTranslator: amlyrics.NewTranslator(amlyrics.TranslatorConfig{CacheDir: cache.DefaultDir("lyrics-translations")}),
		lyricsSources:    sanitizeLyricsSources(initial.LyricsSources),
		trackEqualizers:  sanitizeTrackEqualizers(initial.TrackEqualizers),

		integCfg:            defaultInteg,
		spotifyClient:       &spotify.Client{},
		spotifyMatchCache:   spotify.NewMatchCache(cache.DefaultDir("spotify-matches")),
		spotifyHarvestFn:    spotify.HarvestSpotifyToken,
		spotifyLoginFn:      spotify.OpenSpotifyLogin,
		losslessClient:      lossless.NewClient(nil),
		losslessTracks:      makeLosslessTrackSet(initial.LosslessTracks),
		losslessLoginFn:     lossless.OpenChallenge,
		losslessAutoLoginFn: lossless.OpenChallengeHidden,
		openExternalFn:      mygo.Shell.OpenExternal,

		webViewLoginFn:               auth.OpenWebViewLogin,
		webViewRefreshFn:             auth.RefreshWebViewSession,
		authRefreshInterval:          defaultAuthRefreshInterval,
		authWebViewKeepAliveInterval: defaultAuthWebViewKeepAliveInterval,

		AuthDialog:        ui.NewSignal(false),
		Account:           ui.NewSignalFunc[*domain.AccountInfo](nil, nil),
		Accounts:          ui.NewSignalFunc([]domain.AccountInfo{}, nil),
		AuthBusy:          ui.NewSignal(false),
		AuthStatus:        ui.NewSignal(""),
		AuthErr:           ui.NewSignal(""),
		HistorySyncing:    ui.NewSignal(false),
		HistorySyncErr:    ui.NewSignal(""),
		HistorySyncedAt:   ui.NewSignal(int64(0)),
		FavoritesSyncing:  ui.NewSignal(false),
		FavoritesSyncErr:  ui.NewSignal(""),
		FavoritesSyncedAt: ui.NewSignal(int64(0)),

		SidebarID:        ui.NewSignal("home"),
		Route:            ui.NewSignal(home),
		History:          ui.NewSignalFunc([]domain.Route{home}, slices.Equal),
		HistoryIdx:       ui.NewSignal(0),
		SidebarCollapsed: ui.NewSignal(false),
		InspectorOpen:    ui.NewSignal(false),
		InspectorTab:     ui.NewSignal(0),
		FullViewOpen:     ui.NewSignal(false),
		FullViewTab:      ui.NewSignal(0),
		OpenURLDialog:    ui.NewSignal(false),
		OpenURLInput:     ui.NewSignal(""),

		BrowseData:        ui.NewSignalFunc(domain.BrowseData{Title: "Home"}, nil),
		BrowseLoading:     ui.NewSignal(false),
		BrowseLoadingMore: ui.NewSignal(false),
		BrowseHasMore:     ui.NewSignal(false),
		BrowseErr:         ui.NewSignal(""),

		SearchQuery:       ui.NewSignal(""),
		SearchScope:       ui.NewSignal(0),
		SearchResults:     ui.NewSignalFunc([]domain.Section{}, nil),
		SearchLoading:     ui.NewSignal(false),
		SearchLoadingMore: ui.NewSignal(false),
		SearchErr:         ui.NewSignal(""),
		SearchHasMore:     ui.NewSignal(false),
		SearchSuggestions: ui.NewSignalFunc([]string{}, slices.Equal),
		SearchSubmitted:   ui.NewSignal(""),

		AlbumData:     ui.NewSignalFunc[*domain.AlbumDetail](nil, nil),
		ArtistData:    ui.NewSignalFunc[*domain.ArtistDetail](nil, nil),
		PlaylistData:  ui.NewSignalFunc[*domain.PlaylistDetail](nil, nil),
		PodcastData:   ui.NewSignalFunc[*domain.PodcastDetail](nil, nil),
		DetailLoading: ui.NewSignal(false),
		DetailErr:     ui.NewSignal(""),

		CurrentTrack: ui.NewSignalFunc[*domain.Track](currentTrack, nil),
		Playing:      ui.NewSignal(false),
		Buffering:    ui.NewSignal(false),
		PlayerErr:    ui.NewSignal(""),
		PositionSec:  ui.NewSignal(positionSec),
		DurationSec:  ui.NewSignal(durationSec),
		Progress:     ui.NewSignal(progress),
		Volume:       ui.NewSignal(vol),
		Muted:        ui.NewSignal(false),
		Shuffle:      ui.NewSignal(initial.Shuffle),
		Repeat:       ui.NewSignal(initial.Repeat),
		Queue:        ui.NewSignalFunc(queue, sameQueueTracks),
		QueueUIDs:    ui.NewSignalFunc(queueUIDs, slices.Equal),
		QueueIndex:   ui.NewSignal(queueIndex),
		QueueLoading: ui.NewSignal(false),
		AudioQuality: ui.NewSignal(domain.AudioQuality{}),
		Lyrics:       ui.NewSignalFunc(domain.LyricsData{}, nil),
		LyricsState:  ui.NewSignalFunc(amlyrics.State{}, nil),

		Favorites:       ui.NewSignalFunc(slices.Clone(initial.Favorites), nil),
		Recent:          ui.NewSignalFunc(slices.Clone(initial.Recent), nil),
		RecentSearches:  ui.NewSignalFunc(slices.Clone(initial.RecentSearches), slices.Equal),
		LibraryFilter:   ui.NewSignal(""),
		LibraryAlbums:   ui.NewSignalFunc([]domain.LibraryAlbum{}, nil),
		LibraryArtists:  ui.NewSignalFunc([]domain.LibraryArtist{}, nil),
		LibrarySongs:    ui.NewSignalFunc([]domain.Track{}, nil),
		LibrarySyncing:  ui.NewSignal(false),
		LibrarySyncErr:  ui.NewSignal(""),
		LibrarySyncedAt: ui.NewSignal(int64(0)),

		PlaylistsSectionOpen:      ui.NewSignal(true),
		UserPlaylists:             ui.NewSignalFunc([]domain.PlaylistSummary{}, nil),
		PlaylistsSyncing:          ui.NewSignal(false),
		PlaylistsSyncErr:          ui.NewSignal(""),
		PlaylistsSyncedAt:         ui.NewSignal(int64(0)),
		PlaylistPickerOpen:        ui.NewSignal(false),
		PlaylistPickerTrack:       ui.NewSignalFunc[*domain.Track](nil, nil),
		PlaylistPickerSourceID:    ui.NewSignal(""),
		PlaylistPickerSourceTitle: ui.NewSignal(""),
		PlaylistPickerNewName:     ui.NewSignal(""),
		PlaylistCreateOpen:        ui.NewSignal(false),
		PlaylistCreateTitle:       ui.NewSignal(""),
		PlaylistCreateDesc:        ui.NewSignal(""),
		PlaylistEditOpen:          ui.NewSignal(false),
		PlaylistEditID:            ui.NewSignal(""),
		PlaylistEditTitle:         ui.NewSignal(""),
		PlaylistEditDesc:          ui.NewSignal(""),
		PlaylistEditConfirmDelete: ui.NewSignal(false),
		PlaylistManageBusy:        ui.NewSignal(false),
		PlaylistManageErr:         ui.NewSignal(""),

		SettingsCategory:          ui.NewSignal(0),
		Appearance:                ui.NewSignal(normalizeAppearance(initial.Appearance)),
		FullCoverArtwork:          ui.NewSignal(!initial.InsetNowPlayingArtwork),
		LyricsBlur:                ui.NewSignal(!initial.DisableLyricsBlur),
		LyricsShowTranslations:    ui.NewSignal(initialLyricsMode.Enabled()),
		LyricsDisplayMode:         ui.NewSignal(initialLyricsMode),
		LyricsTranslationLanguage: ui.NewSignal(domain.NormalizeLyricsTranslationLanguage(initial.LyricsTranslationLanguage)),
		LyricsTranslating:         ui.NewSignal(false),
		LyricsProviderOrder:       ui.NewSignalFunc(amlyrics.NormalizeProviderOrder(initial.LyricsProviderOrder), slices.Equal),
		ArtworkCacheBytes:         ui.NewSignal(int64(0)),
		LyricsCacheBytes:          ui.NewSignal(int64(0)),
		PageCacheBytes:            ui.NewSignal(int64(0)),
		EqualizerDialogOpen:       ui.NewSignal(false),
		EqScope:                   ui.NewSignal(0),
		GlobalEqualizer:           ui.NewSignal(initial.Equalizer.Normalized()),
		ActiveEqualizer:           ui.NewSignal(initial.Equalizer.Normalized()),
		CurrentTrackHasCustomEq:   ui.NewSignal(false),
		TrackEqualizerCount:       ui.NewSignal(len(sanitizeTrackEqualizers(initial.TrackEqualizers))),
		LoudnessNormalization:     ui.NewSignal(initial.LoudnessNormalization),
		LoudnessTargetLUFS:        ui.NewSignal(domain.NormalizeLoudnessTargetLUFS(initial.LoudnessTargetLUFS)),
		LoudnessStatus:            ui.NewSignal(player.LoudnessStatus{}),
		AudioOutputAvailable:      ui.NewSignal(false),
		AudioOutputDevices:        ui.NewSignalFunc([]domain.AudioOutputDevice(nil), equalAudioOutputDevices),
		AudioOutputStatus:         ui.NewSignal(domain.AudioOutputStatus{}),
		AudioOutputPrefs:          ui.NewSignal(initial.AndroidAudioOutput.Normalized()),
		AudioOutputSheetOpen:      ui.NewSignal(false),
		AppUpdate:                 ui.NewSignalFunc(domain.UpdateState{}, domain.UpdateState.Equal),
		UpdateDialogOpen:          ui.NewSignal(false),

		IntegrationsStatus:            ui.NewSignal(""),
		IntegrationsErr:               ui.NewSignal(""),
		IntegrationsBusy:              ui.NewSignal(false),
		SpotifyConnected:              ui.NewSignal(false),
		LosslessConnected:             ui.NewSignal(false),
		LosslessMode:                  ui.NewSignal(domain.LosslessModeManual),
		CurrentTrackLosslessAvailable: ui.NewSignal(false),
		LosslessStatus:                ui.NewSignal(""),
		SpotifyDisplayName:            ui.NewSignal(""),
		SpotifySpDcInput:              ui.NewSignal(""),
		SpotifyURLInput:               ui.NewSignal(""),
		SpotifyPlaylists:              ui.NewSignalFunc([]spotify.PlaylistSummary{}, nil),
		SpotifyActivePlaylist:         ui.NewSignalFunc[*spotify.PlaylistDetail](nil, nil),
		SpotifyLoading:                ui.NewSignal(false),
		SpotifyErr:                    ui.NewSignal(""),
		SpotifyImportBusy:             ui.NewSignal(false),
		SpotifyImportProgress:         ui.NewSignal(""),
		DiscordEnabled:                ui.NewSignal(defaultInteg.Discord.Enabled),
		DiscordAppID:                  ui.NewSignal(defaultInteg.Discord.AppID),
		DiscordActivityType:           ui.NewSignal(defaultInteg.Discord.ActivityType),
		DiscordStatusDisplayType:      ui.NewSignal(defaultInteg.Discord.StatusDisplayType),
		DiscordShowWhenPaused:         ui.NewSignal(defaultInteg.Discord.ShowWhenPaused),
		DiscordShowListenButton:       ui.NewSignal(defaultInteg.Discord.ShowListenButton),
		DiscordConnected:              ui.NewSignal(false),
		DiscordLastErr:                ui.NewSignal(""),
	}

	if st.losslessClient != nil {
		st.losslessClient.SetOnSessionRejected(st.onLosslessSessionRejected)
		st.losslessClient.SetOnStatus(func(msg string) {
			st.Post(func() { st.LosslessStatus.Set(msg) })
		})
	}
	st.refreshActiveEqualizer()
	if eng != nil {
		eng.SetLossless(st.losslessClient)
		eng.SetLosslessMode(domain.LosslessModeManual)
		eng.SetLosslessTracks(initial.LosslessTracks)
		eng.SetEqualizer(st.GlobalEqualizer.Peek(), st.cloneTrackEqualizers())
		eng.SetLoudnessNormalization(st.LoudnessNormalization.Peek(), st.LoudnessTargetLUFS.Peek())
		eng.SetAudioOutputPrefs(st.AudioOutputPrefs.Peek())
		st.AudioOutputAvailable.Set(eng.AudioOutputAvailable())
		eng.SetCallbacks(
			func(snap player.Snapshot) {
				st.Post(func() { st.applySnapshot(snap) })
			},
			func(track domain.Track) {
				st.Post(func() {
					st.RecordRecent(track)
					st.LoadLyricsForTrack(track)
					st.checkCurrentTrackLosslessAvailability(track)
				})
			},
			func(vol float64, shuffle bool, repeat domain.RepeatMode) {
				st.Post(func() { st.persistCurrent() })
			},
		)
	}
	return st
}

// SetPoster attaches the UI thread dispatcher (c.Post) and toast notifier.
func (s *Store) SetPoster(post func(func()), toast func(string)) {
	s.postMu.Lock()
	s.postFn = post
	s.toastFn = toast
	var queued []func()
	if post != nil && len(s.pendingPosts) > 0 {
		queued = s.pendingPosts
		s.pendingPosts = nil
	}
	s.postMu.Unlock()

	if post != nil {
		for _, fn := range queued {
			post(fn)
		}
		if s.Player != nil {
			snap := s.Player.Snapshot()
			post(func() { s.applySnapshot(snap) })
		}
	}
}

// SetWindow attaches the host application window used to anchor out-of-window flyout popovers
// and triggers stale YouTube Music session refresh when the window regains focus.
func (s *Store) SetWindow(w *mygo.Window) {
	s.winMu.Lock()
	prevOff := s.winFocusOff
	s.win = w
	s.winFocusOff = nil
	s.winMu.Unlock()
	if prevOff != nil {
		prevOff()
	}
	if w != nil {
		off := w.OnFocus(s.RefreshAuthSessionOnResume)
		s.winMu.Lock()
		if s.win == w {
			s.winFocusOff = off
			s.winMu.Unlock()
			return
		}
		s.winMu.Unlock()
		if off != nil {
			off()
		}
	}
}

func (s *Store) detachWindowFocus() {
	s.winMu.Lock()
	off := s.winFocusOff
	s.winFocusOff = nil
	s.winMu.Unlock()
	if off != nil {
		off()
	}
}

// SetAuthRefreshIntervals overrides the periodic HTTP scope refresh interval and
// proactive hidden-WebView keep-alive interval (primarily for tests). A webViewInterval
// of 0 disables proactive hidden-WebView keep-alive.
func (s *Store) SetAuthRefreshIntervals(scopeInterval, webViewInterval time.Duration) {
	s.authMu.Lock()
	if scopeInterval > 0 {
		s.authRefreshInterval = scopeInterval
	}
	if webViewInterval >= 0 {
		s.authWebViewKeepAliveInterval = webViewInterval
	}
	s.authMu.Unlock()
}

// Window returns the attached host application window, if any.
func (s *Store) Window() *mygo.Window {
	s.winMu.RLock()
	w := s.win
	s.winMu.RUnlock()
	return w
}

// HasPoster reports whether a UI thread dispatcher is currently attached.
func (s *Store) HasPoster() bool {
	s.postMu.RLock()
	has := s.postFn != nil
	s.postMu.RUnlock()
	return has
}

// runUI executes fn via Post when a window dispatcher is attached, or inline during headless startup/tests.
func (s *Store) runUI(fn func()) {
	if s.HasPoster() {
		s.Post(fn)
		return
	}
	fn()
}

// Post dispatches fn onto the UI thread when a window is attached, or queues
// it until SetPoster attaches a dispatcher (bounded to 64 startup callbacks).
func (s *Store) Post(fn func()) {
	s.postMu.Lock()
	p := s.postFn
	if p == nil {
		if len(s.pendingPosts) < 64 {
			s.pendingPosts = append(s.pendingPosts, fn)
		}
		s.postMu.Unlock()
		return
	}
	s.postMu.Unlock()
	p(fn)
}

// Toast displays a transient notification message when attached to a window.
func (s *Store) Toast(msg string) {
	s.postMu.RLock()
	fn := s.toastFn
	s.postMu.RUnlock()
	if fn != nil {
		fn(msg)
	}
}

// CanBack reports reactively whether backward history navigation is available.
func (s *Store) CanBack() bool {
	return s.HistoryIdx.Get() > 0
}

// CanForward reports reactively whether forward history navigation is available.
func (s *Store) CanForward() bool {
	return s.HistoryIdx.Get()+1 < len(s.History.Get())
}

// InitPageCache enables persistent disk backing for the SWR page cache.
// Call this from main (or tests with t.TempDir()) so unit tests stay isolated.
func (s *Store) InitPageCache(dir string) {
	old := s.pages
	s.pages = newPageCache(dir)
	if old != nil {
		old.Close()
	}
}

// ClosePageCache stops background page-refresh workers.
func (s *Store) ClosePageCache() {
	if s.pages != nil {
		s.pages.Close()
	}
}

// HasCachedRoute reports quickly (disk os.Stat, no RAM payload cache) whether route has a cached page payload.
func (s *Store) HasCachedRoute(r domain.Route) bool {
	switch r.Kind {
	case domain.RouteHome, domain.RouteCharts, domain.RouteMoods, domain.RouteBrowse:
		return s.pages.HasKey(browseCacheKey(r))
	case domain.RouteAlbum, domain.RouteArtist, domain.RoutePlaylist, domain.RoutePodcast:
		return s.pages.HasKey(detailCacheKey(r))
	case domain.RouteSpotifyPlaylist:
		return r.ID != "" && s.pages.HasKey(spotifyPlaylistCacheKey(r.ID))
	default:
		return false
	}
}

// GetCachedHome returns a previously fetched Home feed for params, if cached.
func (s *Store) GetCachedHome(params string) (domain.BrowseData, bool) {
	var data domain.BrowseData
	_, ok := s.pages.Get(browseCacheKey(domain.Route{Kind: domain.RouteHome, Params: params}), &data)
	return data, ok
}

// SetCachedHome stores a fetched Home feed for params in the page cache.
func (s *Store) SetCachedHome(params string, data domain.BrowseData) {
	s.setCachedHomeEntry(params, data, nil)
}

func (s *Store) setCachedHomeEntry(params string, data domain.BrowseData, cont *pages.PageContinuation) {
	s.pages.Put(browseCacheKey(domain.Route{Kind: domain.RouteHome, Params: params}), data, cont)
}

// ClearHomeCache drops cached pages so the next load fetches fresh content.
func (s *Store) ClearHomeCache() {
	s.pages.Clear()
}

// SetAuthStore attaches the encrypted session persistence store.
func (s *Store) SetAuthStore(store *auth.Store) {
	s.authMu.Lock()
	s.AuthStore = store
	s.authMu.Unlock()
	if s.YT != nil {
		s.YT.SetSessionRefreshedHandler(s.persistRefreshedSession)
	}
}

// SetWebViewLoginFunc overrides the WebView sign-in launcher (primarily for tests).
func (s *Store) SetWebViewLoginFunc(fn func(*mygo.Window, func(string), func(auth.WebViewLoginResult, error)) func()) {
	s.authMu.Lock()
	s.webViewLoginFn = fn
	s.authMu.Unlock()
}

// SetWebViewRefreshFunc overrides the silent hidden-WebView session refresh helper (primarily for tests).
func (s *Store) SetWebViewRefreshFunc(fn func(context.Context, *mygo.Window) (auth.WebViewLoginResult, error)) {
	s.authMu.Lock()
	s.webViewRefreshFn = fn
	s.authMu.Unlock()
}

// SetHistoryFetcher overrides the remote listening history fetcher (primarily for tests).
func (s *Store) SetHistoryFetcher(fn func(context.Context) (ytmusic.HistoryPage, error)) {
	s.historyMu.Lock()
	s.historyFetchFn = fn
	s.historyMu.Unlock()
}

// SetPlaylistsFetcher overrides the remote user playlist fetcher (primarily for tests).
func (s *Store) SetPlaylistsFetcher(fn func(context.Context, string) ([]domain.PlaylistSummary, error)) {
	s.playlistMu.Lock()
	s.playlistFetchFn = fn
	s.playlistMu.Unlock()
}

// SetLyricsFetcher overrides the am-lyrics multi-provider fetcher (primarily for tests).
func (s *Store) SetLyricsFetcher(f *amlyrics.Fetcher) {
	if f != nil {
		f.SetProviderOrder(s.LyricsProviderOrder.Peek())
	}
	s.lyricsFetcherMu.Lock()
	s.amLyricsFetcher = f
	s.lyricsFetcherMu.Unlock()
}

func (s *Store) lyricsFetcher() *amlyrics.Fetcher {
	s.lyricsFetcherMu.RLock()
	f := s.amLyricsFetcher
	s.lyricsFetcherMu.RUnlock()
	return f
}

// SetLyricsTranslator overrides the lyrics romanization/translation client (primarily for tests).
func (s *Store) SetLyricsTranslator(t *amlyrics.Translator) {
	s.lyricsFetcherMu.Lock()
	s.lyricsTranslator = t
	s.lyricsFetcherMu.Unlock()
}

func (s *Store) lyricsTrans() *amlyrics.Translator {
	s.lyricsFetcherMu.RLock()
	t := s.lyricsTranslator
	s.lyricsFetcherMu.RUnlock()
	return t
}

func cloneLyricsSource(src *amlyrics.SourceResult) *amlyrics.SourceResult {
	if src == nil {
		return nil
	}
	cp := *src
	if src.Songwriters != nil {
		cp.Songwriters = slices.Clone(src.Songwriters)
	}
	if src.Lines != nil {
		cp.Lines = make([]amlyrics.Line, len(src.Lines))
		for i, ln := range src.Lines {
			if ln.Syllables != nil {
				ln.Syllables = slices.Clone(ln.Syllables)
			}
			if ln.BackgroundSyllables != nil {
				ln.BackgroundSyllables = slices.Clone(ln.BackgroundSyllables)
			}
			cp.Lines[i] = ln
		}
	}
	return &cp
}

func cloneLyricsSourcesSlice(in []*amlyrics.SourceResult) []*amlyrics.SourceResult {
	if in == nil {
		return nil
	}
	out := make([]*amlyrics.SourceResult, len(in))
	for i, src := range in {
		out[i] = cloneLyricsSource(src)
	}
	return out
}

func (s *Store) setLyricsBaseSources(videoID string, sources []*amlyrics.SourceResult) {
	s.lyricsFetcherMu.Lock()
	s.lyricsBaseVideoID = videoID
	s.lyricsBaseSources = cloneLyricsSourcesSlice(sources)
	s.lyricsFetcherMu.Unlock()
}

func (s *Store) lyricsBaseSourceFor(videoID string, activeIdx int, provider string, fallback *amlyrics.SourceResult) *amlyrics.SourceResult {
	s.lyricsFetcherMu.Lock()
	defer s.lyricsFetcherMu.Unlock()
	if s.lyricsBaseVideoID != videoID || len(s.lyricsBaseSources) == 0 {
		if fallback != nil {
			s.lyricsBaseVideoID = videoID
			s.lyricsBaseSources = []*amlyrics.SourceResult{cloneLyricsSource(fallback)}
			return cloneLyricsSource(fallback)
		}
		return nil
	}
	if activeIdx >= 0 && activeIdx < len(s.lyricsBaseSources) {
		if b := s.lyricsBaseSources[activeIdx]; b != nil && b.Provider == provider {
			return cloneLyricsSource(b)
		}
	}
	for _, b := range s.lyricsBaseSources {
		if b != nil && b.Provider == provider {
			return cloneLyricsSource(b)
		}
	}
	if fallback != nil {
		cp := cloneLyricsSource(fallback)
		s.lyricsBaseSources = append(s.lyricsBaseSources, cloneLyricsSource(fallback))
		return cp
	}
	return nil
}

// SetLyricsVisible reports whether a lyrics UI panel is currently visible to the user,
// deferring lyrics translation/romanization (and missing initial lyrics load) until opened.
func (s *Store) SetLyricsVisible(visible bool) {
	s.lyricsVisTracked.Store(true)
	prev := s.lyricsVisible.Swap(visible)
	if !visible || prev {
		return
	}
	s.runUI(func() {
		if tr := s.CurrentTrack.Peek(); tr != nil && tr.ID != "" {
			ls := s.LyricsState.Peek()
			dom := s.Lyrics.Peek()
			hasDom := dom.VideoID == tr.ID && (dom.Loading || len(dom.Synced) > 0 || dom.Plain != "" || dom.Err != "")
			if ls.VideoID != tr.ID && !ls.Loading && !hasDom {
				s.LoadLyricsForTrack(*tr)
				return
			}
		}
		s.ApplyLyricsTranslations()
	})
}

func (s *Store) shouldAutoTranslateLyrics() bool {
	return !s.lyricsVisTracked.Load() || s.lyricsVisible.Load()
}

// ResolvedLyricsState returns the active am-lyrics State, seamlessly converting domain.LyricsData
// when populated directly (such as in tests or fallback paths).
func (s *Store) ResolvedLyricsState() amlyrics.State {
	am := s.LyricsState.Get()
	dom := s.Lyrics.Get()
	if am.Loading || len(am.Sources) > 0 || am.Err != "" {
		if am.VideoID == dom.VideoID || dom.VideoID == "" || (len(dom.Synced) == 0 && dom.Plain == "" && !dom.Loading) {
			return am
		}
	}
	if dom.Loading || len(dom.Synced) > 0 || dom.Plain != "" || dom.Err != "" {
		return amlyrics.FromDomainLyrics(dom)
	}
	return am
}

func sanitizeLyricsSources(in map[string]string) map[string]string {
	if len(in) == 0 {
		return nil
	}
	out := make(map[string]string, len(in))
	for k, v := range in {
		tk := strings.TrimSpace(k)
		tv := strings.TrimSpace(v)
		if tk == "" || tv == "" {
			continue
		}
		out[tk] = tv
	}
	if len(out) == 0 {
		return nil
	}
	return out
}

func (s *Store) setSongLyricsSource(videoID, provider string) bool {
	videoID = strings.TrimSpace(videoID)
	provider = strings.TrimSpace(provider)
	if videoID == "" {
		return false
	}
	s.lyricsFetcherMu.Lock()
	defer s.lyricsFetcherMu.Unlock()
	if provider == "" {
		if _, exists := s.lyricsSources[videoID]; !exists {
			return false
		}
		delete(s.lyricsSources, videoID)
		if len(s.lyricsSources) == 0 {
			s.lyricsSources = nil
		}
		return true
	}
	if s.lyricsSources[videoID] == provider {
		return false
	}
	if s.lyricsSources == nil {
		s.lyricsSources = make(map[string]string)
	}
	s.lyricsSources[videoID] = provider
	return true
}

func (s *Store) cloneLyricsSources() map[string]string {
	s.lyricsFetcherMu.RLock()
	defer s.lyricsFetcherMu.RUnlock()
	if len(s.lyricsSources) == 0 {
		return nil
	}
	out := make(map[string]string, len(s.lyricsSources))
	for k, v := range s.lyricsSources {
		out[k] = v
	}
	return out
}

func (s *Store) preferredLyricsSourceIndex(videoID string, sources []*amlyrics.SourceResult) int {
	videoID = strings.TrimSpace(videoID)
	if len(sources) <= 1 || videoID == "" {
		return 0
	}
	s.lyricsFetcherMu.RLock()
	want := s.lyricsSources[videoID]
	s.lyricsFetcherMu.RUnlock()
	if want == "" {
		return 0
	}
	for i, src := range sources {
		if src != nil && strings.EqualFold(strings.TrimSpace(src.Provider), want) {
			return i
		}
	}
	if wantCanon := amlyrics.CanonicalProviderID(want); wantCanon != "" {
		for i, src := range sources {
			if src != nil && amlyrics.CanonicalProviderID(src.Provider) == wantCanon {
				return i
			}
		}
	}
	return 0
}

// SwitchLyricsSource cycles to the next available lyrics provider result and saves the per-song choice.
func (s *Store) SwitchLyricsSource() {
	cur := s.LyricsState.Peek()
	if len(cur.Sources) < 2 {
		return
	}
	if cur.ActiveIndex < 0 || cur.ActiveIndex >= len(cur.Sources) {
		cur.ActiveIndex = 0
	}
	cur.ActiveIndex = (cur.ActiveIndex + 1) % len(cur.Sources)
	s.LyricsState.Set(cur)
	src := cur.Active()
	if src != nil {
		s.Lyrics.Set(domainLyricsFromSource(cur.VideoID, src))
	}
	provider := ""
	// Clear override when cycling back to index 0 so the track follows the default provider order.
	if cur.ActiveIndex != 0 && src != nil {
		provider = src.Provider
	}
	if s.setSongLyricsSource(cur.VideoID, provider) {
		s.persistCurrent()
	}
	s.ApplyLyricsTranslations()
}

// OpenFullView opens Full View on the requested tab (0 = Lyrics, 1 = Up Next).
func (s *Store) OpenFullView(tab int) {
	if tab != 0 && tab != 1 {
		tab = 0
	}
	s.FullViewTab.Set(tab)
	s.FullViewOpen.Set(true)
}

// CloseFullView dismisses Full View mode.
func (s *Store) CloseFullView() {
	s.FullViewOpen.Set(false)
}

// ToggleFullView toggles Full View mode open or closed.
func (s *Store) ToggleFullView() {
	s.FullViewOpen.Set(!s.FullViewOpen.Peek())
}

// AnyDialogOpenPeek reports without reactive tracking whether any modal overlay is open.
func (s *Store) AnyDialogOpenPeek() bool {
	return s.OpenURLDialog.Peek() ||
		s.AuthDialog.Peek() ||
		s.PlaylistPickerOpen.Peek() ||
		s.PlaylistCreateOpen.Peek() ||
		s.PlaylistEditOpen.Peek() ||
		s.EqualizerDialogOpen.Peek() ||
		s.AudioOutputSheetOpen.Peek() ||
		s.UpdateDialogOpen.Peek()
}

// IsSignedIn reports reactively whether a YouTube Music account is active.
func (s *Store) IsSignedIn() bool {
	return s.Account.Get() != nil
}

// IsSignedInPeek reports without reactive tracking whether a YouTube Music account is active.
func (s *Store) IsSignedInPeek() bool {
	return s.Account.Peek() != nil
}

func containsTrackID(list []domain.Track, videoID string) bool {
	if videoID == "" {
		return false
	}
	for _, t := range list {
		if t.ID == videoID {
			return true
		}
	}
	return false
}

// IsFavorite reports reactively whether videoID is in the Favorites list.
func (s *Store) IsFavorite(videoID string) bool {
	return containsTrackID(s.Favorites.Get(), videoID)
}

// IsFavoritePeek checks Favorites without subscribing to reactive tracking.
func (s *Store) IsFavoritePeek(videoID string) bool {
	return containsTrackID(s.Favorites.Peek(), videoID)
}

const playbackPositionSaveInterval = 5 * time.Second

func sameQueueIDs(a, b []domain.Track) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i].ID != b[i].ID {
			return false
		}
	}
	return true
}

func sameQueueTracks(a, b []domain.Track) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i].ID != b[i].ID || a[i].Title != b[i].Title || a[i].Thumbnail != b[i].Thumbnail {
			return false
		}
	}
	return true
}

func currentTrackWithHighResArtwork(track *domain.Track) *domain.Track {
	if track == nil || track.Thumbnail == "" {
		return track
	}
	highRes := domain.HighResThumb(track.Thumbnail, 1080)
	if highRes == track.Thumbnail {
		return track
	}
	cloned := *track
	cloned.Thumbnail = highRes
	return &cloned
}

func (s *Store) applySnapshot(snap player.Snapshot) {
	prevTrackID := s.currentTrackIDPeek()
	queueChanged := s.QueueIndex.Peek() != snap.QueueIndex ||
		!sameQueueIDs(s.Queue.Peek(), snap.Queue) ||
		!slices.Equal(s.QueueUIDs.Peek(), snap.QueueUIDs)
	s.CurrentTrack.Set(currentTrackWithHighResArtwork(snap.Current))
	if s.currentTrackIDPeek() != prevTrackID {
		s.refreshActiveEqualizer()
	}
	s.Playing.Set(snap.Playing)
	s.Buffering.Set(snap.Buffering)
	s.PlayerErr.Set(snap.Error)
	pos := snap.Position.Seconds()
	dur := snap.Duration.Seconds()
	s.PositionSec.Set(pos)
	s.DurationSec.Set(dur)
	if dur > 0 {
		p := pos / dur
		if p < 0 {
			p = 0
		} else if p > 1 {
			p = 1
		}
		s.Progress.Set(p)
	} else {
		s.Progress.Set(0)
	}
	s.Volume.Set(snap.Volume)
	s.Muted.Set(snap.Muted)
	s.Shuffle.Set(snap.Shuffle)
	s.Repeat.Set(snap.Repeat)
	s.Queue.Set(slices.Clone(snap.Queue))
	s.QueueUIDs.Set(slices.Clone(snap.QueueUIDs))
	s.QueueIndex.Set(snap.QueueIndex)
	s.QueueLoading.Set(snap.QueueLoading)
	s.AudioQuality.Set(snap.Quality)
	s.LoudnessStatus.Set(snap.Loudness)
	s.AudioOutputAvailable.Set(snap.OutputAvailable)
	s.AudioOutputDevices.Set(slices.Clone(snap.OutputDevices))
	s.AudioOutputStatus.Set(snap.OutputStatus)
	s.forwardPlaybackToIntegrations(snap)
	if queueChanged {
		s.persistCurrent()
		return
	}
	posMs := max(snap.Position.Milliseconds(), 0)
	if posMs == s.playbackSavedPosMs {
		return
	}
	if snap.Playing && !s.playbackSavedAt.IsZero() && time.Since(s.playbackSavedAt) < playbackPositionSaveInterval {
		return
	}
	s.persistCurrent()
}

// FlushPlayback persists the latest queue and playhead position, including on app exit.
func (s *Store) FlushPlayback() {
	s.persistCurrent()
}

func (s *Store) persistCurrent() {
	if s.Storage == nil {
		return
	}
	queue := slices.Clone(s.Queue.Peek())
	queueIndex := s.QueueIndex.Peek()
	pos := s.PositionSec.Peek()
	shuffle := s.Shuffle.Peek()
	var unshuffledOrder []int
	if s.Player != nil {
		ps := s.Player.Snapshot()
		queue = slices.Clone(ps.Queue)
		queueIndex = ps.QueueIndex
		pos = ps.Position.Seconds()
		shuffle = ps.Shuffle
		unshuffledOrder = slices.Clone(ps.UnshuffledOrder)
	}
	posMs := max(int64(pos*1000), 0)
	if len(queue) == 0 {
		queue = []domain.Track{}
		queueIndex = 0
		posMs = 0
		unshuffledOrder = nil
	} else if queueIndex < 0 || queueIndex >= len(queue) {
		queueIndex = 0
	}
	if !shuffle {
		unshuffledOrder = nil
	}
	snap := domain.LibrarySnapshot{
		Favorites:                 slices.Clone(s.Favorites.Peek()),
		Recent:                    slices.Clone(s.Recent.Peek()),
		RecentSearches:            slices.Clone(s.RecentSearches.Peek()),
		Queue:                     queue,
		QueueIndex:                queueIndex,
		UnshuffledOrder:           unshuffledOrder,
		PlaybackPositionMs:        posMs,
		Volume:                    s.Volume.Peek(),
		Shuffle:                   shuffle,
		Repeat:                    s.Repeat.Peek(),
		Appearance:                normalizeAppearance(s.Appearance.Peek()),
		InsetNowPlayingArtwork:    !s.FullCoverArtwork.Peek(),
		DisableLyricsBlur:         !s.LyricsBlur.Peek(),
		HideLyricsTranslations:    !s.LyricsDisplayMode.Peek().Enabled(),
		LyricsDisplayMode:         s.LyricsDisplayMode.Peek(),
		LyricsTranslationLanguage: s.LyricsTranslationLanguage.Peek(),
		LyricsProviderOrder:       slices.Clone(s.LyricsProviderOrder.Peek()),
		LyricsSources:             s.cloneLyricsSources(),
		LosslessTracks:            s.cloneLosslessTracksSlice(),
		Equalizer:                 s.GlobalEqualizer.Peek().Normalized(),
		TrackEqualizers:           s.cloneTrackEqualizers(),
		LoudnessNormalization:     s.LoudnessNormalization.Peek(),
		LoudnessTargetLUFS:        domain.NormalizeLoudnessTargetLUFS(s.LoudnessTargetLUFS.Peek()),
		AndroidAudioOutput:        s.AudioOutputPrefs.Peek().Normalized(),
	}
	s.playbackSavedPosMs = posMs
	s.playbackSavedAt = time.Now()
	s.Storage.SaveAsync(snap)
}
