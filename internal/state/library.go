package state

import (
	"context"
	"errors"
	"slices"
	"strings"
	"sync"
	"time"

	"takt/internal/domain"
	"takt/internal/integrations/spotify"
	"takt/internal/ytmusic"
)

// hydrateCachedLibrary immediately populates empty library/playlist signals from disk cache.
func (s *Store) hydrateCachedLibrary() {
	if len(s.UserPlaylists.Peek()) == 0 {
		var pls []domain.PlaylistSummary
		if _, ok := s.pages.Get(libPlaylistsCacheKey, &pls); ok && len(pls) > 0 {
			s.UserPlaylists.Set(pls)
		}
	}
	if len(s.LibraryAlbums.Peek()) == 0 {
		var albs []domain.LibraryAlbum
		if _, ok := s.pages.Get(libAlbumsCacheKey, &albs); ok && len(albs) > 0 {
			s.LibraryAlbums.Set(albs)
		}
	}
	if len(s.LibraryArtists.Peek()) == 0 {
		var arts []domain.LibraryArtist
		if _, ok := s.pages.Get(libArtistsCacheKey, &arts); ok && len(arts) > 0 {
			s.LibraryArtists.Set(arts)
		}
	}
	if len(s.LibrarySongs.Peek()) == 0 {
		var songs []domain.Track
		if _, ok := s.pages.Get(libSongsCacheKey, &songs); ok && len(songs) > 0 {
			s.LibrarySongs.Set(songs)
		}
	}
	if len(s.SpotifyPlaylists.Peek()) == 0 {
		var sp []spotify.PlaylistSummary
		if _, ok := s.pages.Get(libSpotifyPlaylistsKey, &sp); ok && len(sp) > 0 {
			s.SpotifyPlaylists.Set(sp)
		}
	}
}

// SetLibraryFetchers overrides the YouTube Music library fetchers (primarily for tests).
func (s *Store) SetLibraryFetchers(
	albums func(context.Context) ([]domain.LibraryAlbum, error),
	artists func(context.Context) ([]domain.LibraryArtist, error),
	songs func(context.Context) ([]domain.Track, error),
) {
	s.libraryMu.Lock()
	s.libAlbumsFetchFn = albums
	s.libArtistsFetchFn = artists
	s.libSongsFetchFn = songs
	s.libraryMu.Unlock()
}

// SetLibraryMutators overrides YouTube Music library mutators (primarily for tests).
func (s *Store) SetLibraryMutators(
	subscribe func(context.Context, string) error,
	unsubscribe func(context.Context, string) error,
	addAlbum func(context.Context, string) error,
	removeAlbum func(context.Context, string) error,
	editSong func(context.Context, string) error,
	resolveSongTokens func(context.Context, string) (string, string, error),
) {
	s.libraryMu.Lock()
	s.subscribeArtistFn = subscribe
	s.unsubscribeArtistFn = unsubscribe
	s.addAlbumLibFn = addAlbum
	s.removeAlbumLibFn = removeAlbum
	s.editSongLibFn = editSong
	s.resolveSongTokensFn = resolveSongTokens
	s.libraryMu.Unlock()
}

// MaybeSyncLibrary refreshes YouTube Music library collections when signed in, throttling non-forced calls.
func (s *Store) MaybeSyncLibrary(force bool) {
	s.maybeSync(force, s.LibrarySyncing, s.LibrarySyncedAt, s.SyncLibrary)
}

// SyncLibrary fetches Albums, Artists, and Songs from the signed-in user's YouTube Music library.
func (s *Store) SyncLibrary() {
	if !s.IsSignedInPeek() {
		return
	}

	s.libraryMu.Lock()
	albFn := s.libAlbumsFetchFn
	if albFn == nil && s.YT != nil {
		albFn = s.YT.LibraryAlbums
	}
	artFn := s.libArtistsFetchFn
	if artFn == nil && s.YT != nil {
		artFn = s.YT.LibraryArtists
	}
	songFn := s.libSongsFetchFn
	if songFn == nil && s.YT != nil {
		songFn = s.YT.LibrarySongs
	}
	if albFn == nil && artFn == nil && songFn == nil {
		s.libraryMu.Unlock()
		return
	}
	gen, ctx, cancel := s.librarySync.begin(25 * time.Second)
	s.libraryMu.Unlock()

	s.LibrarySyncing.Set(true)
	s.LibrarySyncErr.Set("")

	epoch := s.pages.Epoch()
	go func() {
		defer cancel()
		var (
			wg      sync.WaitGroup
			albums  []domain.LibraryAlbum
			artists []domain.LibraryArtist
			songs   []domain.Track
			albErr  error
			artErr  error
			songErr error
		)
		if albFn != nil {
			wg.Add(1)
			go func() {
				defer wg.Done()
				albums, albErr = albFn(ctx)
			}()
		}
		if artFn != nil {
			wg.Add(1)
			go func() {
				defer wg.Done()
				artists, artErr = artFn(ctx)
			}()
		}
		if songFn != nil {
			wg.Add(1)
			go func() {
				defer wg.Done()
				songs, songErr = songFn(ctx)
			}()
		}
		wg.Wait()
		if ctx.Err() != nil && albErr != nil && artErr != nil && songErr != nil {
			return
		}
		var deduped []domain.Track
		if songErr == nil && songFn != nil {
			deduped = dedupeTracks(songs)
		}
		if s.librarySync.current(gen) {
			if albErr == nil && albFn != nil {
				s.pages.PutEpoch(epoch, libAlbumsCacheKey, albums, nil)
			}
			if artErr == nil && artFn != nil {
				s.pages.PutEpoch(epoch, libArtistsCacheKey, artists, nil)
			}
			if songErr == nil && songFn != nil {
				s.pages.PutEpoch(epoch, libSongsCacheKey, deduped, nil)
			}
		}
		s.Post(func() {
			if !s.librarySync.current(gen) {
				return
			}
			s.LibrarySyncing.Set(false)
			if albErr == nil && albFn != nil {
				s.LibraryAlbums.Set(albums)
			}
			if artErr == nil && artFn != nil {
				s.LibraryArtists.Set(artists)
			}
			if songErr == nil && songFn != nil {
				s.LibrarySongs.Set(deduped)
			}

			firstErr := albErr
			if firstErr == nil {
				firstErr = artErr
			}
			if firstErr == nil {
				firstErr = songErr
			}
			if firstErr != nil {
				s.handleSyncErr(firstErr, s.LibrarySyncErr,
					"Sign in again to sync your YouTube Music library.",
					"Could not sync some YouTube Music library items.")
			} else {
				s.LibrarySyncErr.Set("")
			}
			if (albFn != nil && albErr == nil) || (artFn != nil && artErr == nil) || (songFn != nil && songErr == nil) {
				s.LibrarySyncedAt.Set(time.Now().Unix())
			}
		})
	}()
}

// ResetLibrarySync cancels active library syncs and clears synced library signals on sign-out.
func (s *Store) ResetLibrarySync() {
	s.librarySync.reset()
	s.LibraryAlbums.Set([]domain.LibraryAlbum{})
	s.LibraryArtists.Set([]domain.LibraryArtist{})
	s.LibrarySongs.Set([]domain.Track{})
	s.LibrarySyncing.Set(false)
	s.LibrarySyncErr.Set("")
	s.LibrarySyncedAt.Set(0)
}

func matchAlbum(a domain.LibraryAlbum, id, playlistID string) bool {
	if id != "" && strings.TrimSpace(a.ID) == id {
		return true
	}
	normPL := domain.NormalizePlaylistID(playlistID)
	return normPL != "" && domain.NormalizePlaylistID(a.PlaylistID) == normPL
}

func containsLibraryAlbum(list []domain.LibraryAlbum, id, playlistID string) bool {
	id = strings.TrimSpace(id)
	if id == "" && domain.NormalizePlaylistID(playlistID) == "" {
		return false
	}
	for _, a := range list {
		if matchAlbum(a, id, playlistID) {
			return true
		}
	}
	return false
}

// IsAlbumInLibrary reports reactively whether an album is in the signed-in user's YouTube Music library.
func (s *Store) IsAlbumInLibrary(id, playlistID string) bool {
	return containsLibraryAlbum(s.LibraryAlbums.Get(), id, playlistID)
}

// IsAlbumInLibraryPeek checks library album membership without reactive tracking.
func (s *Store) IsAlbumInLibraryPeek(id, playlistID string) bool {
	return containsLibraryAlbum(s.LibraryAlbums.Peek(), id, playlistID)
}

func containsSubscribedArtist(list []domain.LibraryArtist, channelID string) bool {
	id := ytmusic.NormalizeArtistID(channelID)
	if id == "" {
		return false
	}
	for _, a := range list {
		if ytmusic.NormalizeArtistID(a.ID) == id && a.Subscribed {
			return true
		}
	}
	return false
}

// IsArtistSubscribed reports reactively whether the user is subscribed to channelID.
func (s *Store) IsArtistSubscribed(channelID string) bool {
	return containsSubscribedArtist(s.LibraryArtists.Get(), channelID)
}

// IsArtistSubscribedPeek checks artist subscription status without reactive tracking.
func (s *Store) IsArtistSubscribedPeek(channelID string) bool {
	return containsSubscribedArtist(s.LibraryArtists.Peek(), channelID)
}

// IsSongInLibrary reports reactively whether videoID is in the signed-in user's library songs.
func (s *Store) IsSongInLibrary(videoID string) bool {
	return containsTrackID(s.LibrarySongs.Get(), strings.TrimSpace(videoID))
}

// IsSongInLibraryPeek checks library song membership without reactive tracking.
func (s *Store) IsSongInLibraryPeek(videoID string) bool {
	return containsTrackID(s.LibrarySongs.Peek(), strings.TrimSpace(videoID))
}

// ToggleAlbumLibrary adds or removes an album in the signed-in user's YouTube Music library.
func (s *Store) ToggleAlbumLibrary(alb domain.LibraryAlbum) {
	alb.ID = strings.TrimSpace(alb.ID)
	alb.PlaylistID = domain.NormalizePlaylistID(alb.PlaylistID)
	if alb.ID == "" && alb.PlaylistID == "" {
		return
	}
	if !s.IsSignedInPeek() {
		s.Toast("Sign in to manage your YouTube Music library")
		s.OpenAuthDialog()
		return
	}

	s.libraryMu.Lock()
	var mutator func(context.Context, string) error
	removing := s.IsAlbumInLibraryPeek(alb.ID, alb.PlaylistID)
	if removing {
		mutator = s.removeAlbumLibFn
		if mutator == nil && s.YT != nil {
			mutator = s.YT.RemoveAlbumFromLibrary
		}
	} else {
		mutator = s.addAlbumLibFn
		if mutator == nil && s.YT != nil {
			mutator = s.YT.AddAlbumToLibrary
		}
	}
	s.libraryMu.Unlock()
	if mutator == nil {
		return
	}

	prev := slices.Clone(s.LibraryAlbums.Peek())
	if removing {
		next := make([]domain.LibraryAlbum, 0, len(prev))
		for _, a := range prev {
			if !matchAlbum(a, alb.ID, alb.PlaylistID) {
				next = append(next, a)
			}
		}
		s.LibraryAlbums.Set(next)
	} else {
		next := make([]domain.LibraryAlbum, 0, len(prev)+1)
		next = append(next, alb)
		for _, a := range prev {
			if !matchAlbum(a, alb.ID, alb.PlaylistID) {
				next = append(next, a)
			}
		}
		s.LibraryAlbums.Set(next)
	}

	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	go func() {
		defer cancel()
		plID := alb.PlaylistID
		if plID == "" && alb.ID != "" && s.YT != nil {
			if detail, err := s.YT.Album(ctx, alb.ID); err == nil && detail != nil {
				plID = domain.NormalizePlaylistID(detail.PlaylistID)
			}
		}
		var err error
		if plID == "" {
			err = errors.New("album playlist ID unavailable")
		} else {
			err = mutator(ctx, plID)
		}
		s.Post(func() {
			if err != nil {
				s.LibraryAlbums.Set(prev)
				s.Toast("Could not update library album.")
				return
			}
			s.pages.Put(libAlbumsCacheKey, s.LibraryAlbums.Peek(), nil)
			if removing {
				s.Toast("Removed album from Library")
			} else {
				s.Toast("Added album to Library")
			}
		})
	}()
}

// ToggleArtistSubscription subscribes or unsubscribes an artist on YouTube Music.
func (s *Store) ToggleArtistSubscription(artist domain.LibraryArtist) {
	artist.ID = ytmusic.NormalizeArtistID(artist.ID)
	if artist.ID == "" {
		return
	}
	if !s.IsSignedInPeek() {
		s.Toast("Sign in to subscribe to artists")
		s.OpenAuthDialog()
		return
	}

	s.libraryMu.Lock()
	removing := s.IsArtistSubscribedPeek(artist.ID)
	var mutator func(context.Context, string) error
	if removing {
		mutator = s.unsubscribeArtistFn
		if mutator == nil && s.YT != nil {
			mutator = s.YT.UnsubscribeArtist
		}
	} else {
		mutator = s.subscribeArtistFn
		if mutator == nil && s.YT != nil {
			mutator = s.YT.SubscribeArtist
		}
	}
	s.libraryMu.Unlock()
	if mutator == nil {
		return
	}

	prev := slices.Clone(s.LibraryArtists.Peek())
	next := slices.Clone(prev)
	found := false
	for i := range next {
		if ytmusic.NormalizeArtistID(next[i].ID) == artist.ID {
			next[i].Subscribed = !removing
			found = true
			break
		}
	}
	if !found && !removing {
		entry := artist
		entry.Subscribed = true
		next = append([]domain.LibraryArtist{entry}, next...)
	}
	s.LibraryArtists.Set(next)

	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	go func() {
		defer cancel()
		err := mutator(ctx, artist.ID)
		s.Post(func() {
			if err != nil {
				s.LibraryArtists.Set(prev)
				s.Toast("Could not update artist subscription.")
				return
			}
			s.pages.Put(libArtistsCacheKey, s.LibraryArtists.Peek(), nil)
			if removing {
				s.Toast("Unsubscribed from " + artist.Name)
			} else {
				s.Toast("Subscribed to " + artist.Name)
			}
		})
	}()
}

// ToggleSongLibrary adds or removes a song in the signed-in user's YouTube Music library.
func (s *Store) ToggleSongLibrary(track domain.Track) {
	if strings.TrimSpace(track.ID) == "" {
		return
	}
	if !s.IsSignedInPeek() {
		s.Toast("Sign in to manage your YouTube Music library")
		s.OpenAuthDialog()
		return
	}

	s.libraryMu.Lock()
	editFn := s.editSongLibFn
	if editFn == nil && s.YT != nil {
		editFn = s.YT.EditSongLibraryStatus
	}
	resolveFn := s.resolveSongTokensFn
	if resolveFn == nil && s.YT != nil {
		resolveFn = s.YT.ResolveSongLibraryTokens
	}
	s.libraryMu.Unlock()
	if editFn == nil {
		return
	}

	removing := s.IsSongInLibraryPeek(track.ID)
	prev := slices.Clone(s.LibrarySongs.Peek())
	if removing {
		next := make([]domain.Track, 0, len(prev))
		for _, t := range prev {
			if t.ID != track.ID {
				next = append(next, t)
			}
		}
		s.LibrarySongs.Set(next)
	} else {
		next := make([]domain.Track, 0, len(prev)+1)
		next = append(next, track)
		for _, t := range prev {
			if t.ID != track.ID {
				next = append(next, t)
			}
		}
		s.LibrarySongs.Set(next)
	}

	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	go func() {
		defer cancel()
		addTok, remTok := strings.TrimSpace(track.LibraryAddToken), strings.TrimSpace(track.LibraryRemoveToken)
		if (removing && remTok == "") || (!removing && addTok == "") {
			if resolveFn != nil {
				if a, r, err := resolveFn(ctx, track.ID); err == nil {
					if addTok == "" {
						addTok = a
					}
					if remTok == "" {
						remTok = r
					}
				}
			}
		}
		tok := addTok
		if removing {
			tok = remTok
		}
		var err error
		if tok == "" {
			err = errors.New("library feedback token unavailable")
		} else {
			err = editFn(ctx, tok)
		}
		s.Post(func() {
			if err != nil {
				s.LibrarySongs.Set(prev)
				s.Toast("Could not update song in Library.")
				return
			}
			s.pages.Put(libSongsCacheKey, s.LibrarySongs.Peek(), nil)
			if removing {
				s.Toast("Removed from Library")
			} else {
				s.Toast("Added to Library")
			}
		})
	}()
}
