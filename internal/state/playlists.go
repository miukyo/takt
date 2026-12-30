package state

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"takt/internal/domain"
)

// SidebarPlaylistPrefix namespaces synced/saved playlist items inside ui.Sidebar.
const SidebarPlaylistPrefix = "pl:"

// SidebarPlaylists returns synced YouTube Music playlists to render in the sidebar reactively
// (excluding LM, since Favorites IS Liked Music).
func (s *Store) SidebarPlaylists() []domain.PlaylistSummary {
	if !s.IsSignedIn() {
		return nil
	}
	return excludeLikedMusic(s.UserPlaylists.Get())
}

// SidebarPlaylistsPeek returns sidebar playlists without reactive tracking.
func (s *Store) SidebarPlaylistsPeek() []domain.PlaylistSummary {
	if !s.IsSignedInPeek() {
		return nil
	}
	return excludeLikedMusic(s.UserPlaylists.Peek())
}

func excludeLikedMusic(list []domain.PlaylistSummary) []domain.PlaylistSummary {
	out := make([]domain.PlaylistSummary, 0, len(list))
	for _, pl := range list {
		norm := domain.NormalizePlaylistID(pl.PlaylistID)
		if norm == "" {
			norm = domain.NormalizePlaylistID(pl.ID)
		}
		if strings.EqualFold(norm, "LM") {
			continue
		}
		out = append(out, pl)
	}
	return out
}

// EditablePlaylists returns signed-in user playlists that can be edited (tracks added/removed/renamed).
func (s *Store) EditablePlaylists() []domain.PlaylistSummary {
	list := s.UserPlaylists.Get()
	var out []domain.PlaylistSummary
	for _, pl := range list {
		if pl.Editable && !pl.IsSystem {
			out = append(out, pl)
		}
	}
	return out
}

func containsPlaylistSummary(list []domain.PlaylistSummary, playlistID string) bool {
	norm := domain.NormalizePlaylistID(playlistID)
	if norm == "" {
		return false
	}
	for _, pl := range list {
		if domain.NormalizePlaylistID(pl.PlaylistID) == norm || domain.NormalizePlaylistID(pl.ID) == norm {
			return true
		}
	}
	return false
}

// IsPlaylistInLibrary reports reactively whether playlistID is in the synced YouTube Music library.
func (s *Store) IsPlaylistInLibrary(playlistID string) bool {
	return s.IsSignedIn() && containsPlaylistSummary(s.UserPlaylists.Get(), playlistID)
}

// IsPlaylistInLibraryPeek checks library membership without reactive tracking.
func (s *Store) IsPlaylistInLibraryPeek(playlistID string) bool {
	return s.IsSignedInPeek() && containsPlaylistSummary(s.UserPlaylists.Peek(), playlistID)
}

// ResolvePlaylistEditable determines whether pl can be edited/deleted by the signed-in user.
func (s *Store) ResolvePlaylistEditable(pl *domain.PlaylistDetail) bool {
	if pl == nil || !s.IsSignedInPeek() {
		return false
	}
	plID := domain.NormalizePlaylistID(pl.PlaylistID)
	if plID == "" {
		plID = domain.NormalizePlaylistID(pl.ID)
	}
	if domain.IsSystemPlaylistID(plID) {
		return false
	}
	if pl.Editable {
		return true
	}
	s.playlistMu.Lock()
	_, ownedLocal := s.ownedPlaylistIDs[plID]
	s.playlistMu.Unlock()
	if ownedLocal {
		return true
	}
	acctName := ""
	if acct := s.Account.Peek(); acct != nil {
		acctName = strings.TrimSpace(acct.Name)
	}
	for _, item := range s.UserPlaylists.Peek() {
		if domain.NormalizePlaylistID(item.PlaylistID) == plID && item.Editable {
			if len(pl.Tracks) == 0 {
				return true
			}
			if acctName != "" && pl.Author != "" && strings.EqualFold(strings.TrimSpace(pl.Author), acctName) {
				return true
			}
		}
	}
	if len(pl.Tracks) == 0 && acctName != "" && strings.EqualFold(strings.TrimSpace(pl.Author), acctName) {
		return true
	}
	return false
}

// MaybeSyncPlaylists refreshes synced user playlists when signed in, throttling non-forced calls.
func (s *Store) MaybeSyncPlaylists(force bool) {
	s.maybeSync(force, s.PlaylistsSyncing, s.PlaylistsSyncedAt, s.SyncPlaylists)
}

// SyncPlaylists fetches the signed-in user's YouTube Music playlists (FEmusic_liked_playlists).
func (s *Store) SyncPlaylists() {
	if !s.IsSignedInPeek() {
		return
	}
	acctName := ""
	if acct := s.Account.Peek(); acct != nil {
		acctName = acct.Name
	}

	s.playlistMu.Lock()
	fetcher := s.playlistFetchFn
	if fetcher == nil && s.YT != nil {
		fetcher = s.YT.UserPlaylists
	}
	if fetcher == nil {
		s.playlistMu.Unlock()
		return
	}
	gen, ctx, cancel := s.playlistSync.begin(20 * time.Second)
	s.playlistMu.Unlock()

	s.PlaylistsSyncing.Set(true)
	s.PlaylistsSyncErr.Set("")

	epoch := s.pages.Epoch()
	go func() {
		defer cancel()
		items, err := fetcher(ctx, acctName)
		if ctx.Err() != nil && err != nil {
			return
		}
		var next []domain.PlaylistSummary
		if err == nil && s.playlistSync.current(gen) {
			s.playlistMu.Lock()
			owned := make(map[string]struct{}, len(s.ownedPlaylistIDs))
			for k := range s.ownedPlaylistIDs {
				owned[k] = struct{}{}
			}
			s.playlistMu.Unlock()

			next = make([]domain.PlaylistSummary, 0, len(items))
			for _, pl := range items {
				norm := domain.NormalizePlaylistID(pl.PlaylistID)
				if norm == "" {
					norm = domain.NormalizePlaylistID(pl.ID)
				}
				pl.PlaylistID = norm
				if _, ok := owned[norm]; ok && !pl.IsSystem {
					pl.Editable = true
				}
				next = append(next, pl)
			}
			s.pages.PutEpoch(epoch, libPlaylistsCacheKey, next, nil)
		}
		s.Post(func() {
			if !s.playlistSync.current(gen) {
				return
			}
			s.PlaylistsSyncing.Set(false)
			if err != nil {
				s.handleSyncErr(err, s.PlaylistsSyncErr,
					"Sign in again to sync YouTube Music playlists.",
					"Could not sync YouTube Music playlists.")
				return
			}
			s.UserPlaylists.Set(next)
			s.PlaylistsSyncErr.Set("")
			s.PlaylistsSyncedAt.Set(time.Now().Unix())
			if cur := s.Route.Peek(); cur.Kind == domain.RoutePlaylist {
				s.SidebarID.Set(s.sidebarIDForRoute(cur))
			}
			if pl := s.PlaylistData.Peek(); pl != nil {
				editable := s.ResolvePlaylistEditable(pl)
				if editable != pl.Editable {
					cp := *pl
					cp.Editable = editable
					s.PlaylistData.Set(&cp)
				}
			}
		})
	}()
}

// ResetPlaylistSync cancels pending playlist syncs and clears synced playlist state on sign-out.
func (s *Store) ResetPlaylistSync() {
	s.playlistMu.Lock()
	clear(s.ownedPlaylistIDs)
	s.playlistMu.Unlock()
	s.playlistSync.reset()
	s.UserPlaylists.Set([]domain.PlaylistSummary{})
	s.PlaylistsSyncing.Set(false)
	s.PlaylistsSyncErr.Set("")
	s.PlaylistsSyncedAt.Set(0)
	s.PlaylistPickerOpen.Set(false)
	s.PlaylistCreateOpen.Set(false)
	s.PlaylistEditOpen.Set(false)
}

// OpenCreatePlaylistDialog opens the New Playlist dialog (or prompts sign-in if signed out).
func (s *Store) OpenCreatePlaylistDialog() {
	if !s.IsSignedInPeek() {
		s.Toast("Sign in to create YouTube Music playlists")
		s.OpenAuthDialog()
		return
	}
	s.PlaylistCreateTitle.Set("")
	s.PlaylistCreateDesc.Set("")
	s.PlaylistManageErr.Set("")
	s.PlaylistManageBusy.Set(false)
	s.PlaylistCreateOpen.Set(true)
}

// OpenAddTrackToPlaylistPicker opens the Add to Playlist dialog for a single track.
func (s *Store) OpenAddTrackToPlaylistPicker(track domain.Track) {
	if track.ID == "" {
		return
	}
	tr := track
	s.PlaylistPickerTrack.Set(&tr)
	s.PlaylistPickerSourceID.Set("")
	s.PlaylistPickerSourceTitle.Set("")
	s.PlaylistPickerNewName.Set("")
	s.PlaylistManageErr.Set("")
	s.PlaylistManageBusy.Set(false)
	s.PlaylistPickerOpen.Set(true)
	if s.IsSignedInPeek() {
		s.MaybeSyncPlaylists(false)
	}
}

// OpenAddPlaylistToPlaylistPicker opens the Add to Playlist dialog to copy all songs from sourcePlaylistID.
func (s *Store) OpenAddPlaylistToPlaylistPicker(sourcePlaylistID, sourceTitle string) {
	srcID := domain.NormalizePlaylistID(sourcePlaylistID)
	if srcID == "" {
		return
	}
	s.PlaylistPickerTrack.Set(nil)
	s.PlaylistPickerSourceID.Set(srcID)
	s.PlaylistPickerSourceTitle.Set(sourceTitle)
	s.PlaylistPickerNewName.Set("")
	s.PlaylistManageErr.Set("")
	s.PlaylistManageBusy.Set(false)
	s.PlaylistPickerOpen.Set(true)
	if s.IsSignedInPeek() {
		s.MaybeSyncPlaylists(false)
	}
}

// OpenEditPlaylistDialog opens the Edit/Delete Playlist dialog for the active PlaylistDetail.
func (s *Store) OpenEditPlaylistDialog(pl *domain.PlaylistDetail, confirmDelete bool) {
	if pl == nil {
		return
	}
	plID := domain.NormalizePlaylistID(pl.PlaylistID)
	if plID == "" {
		plID = domain.NormalizePlaylistID(pl.ID)
	}
	if plID == "" || domain.IsSystemPlaylistID(plID) {
		return
	}
	s.PlaylistEditID.Set(plID)
	s.PlaylistEditTitle.Set(pl.Title)
	s.PlaylistEditDesc.Set(pl.Description)
	s.PlaylistEditConfirmDelete.Set(confirmDelete)
	s.PlaylistManageErr.Set("")
	s.PlaylistManageBusy.Set(false)
	s.PlaylistEditOpen.Set(true)
}

// OpenEditPlaylistDialogBySummary opens the Edit/Delete Playlist dialog from a sidebar playlist summary.
func (s *Store) OpenEditPlaylistDialogBySummary(pl domain.PlaylistSummary, confirmDelete bool) {
	plID := domain.NormalizePlaylistID(pl.PlaylistID)
	if plID == "" {
		plID = domain.NormalizePlaylistID(pl.ID)
	}
	if plID == "" || domain.IsSystemPlaylistID(plID) {
		return
	}
	desc := ""
	if cur := s.PlaylistData.Peek(); cur != nil && domain.NormalizePlaylistID(cur.PlaylistID) == plID {
		desc = cur.Description
	}
	s.PlaylistEditID.Set(plID)
	s.PlaylistEditTitle.Set(pl.Title)
	s.PlaylistEditDesc.Set(desc)
	s.PlaylistEditConfirmDelete.Set(confirmDelete)
	s.PlaylistManageErr.Set("")
	s.PlaylistManageBusy.Set(false)
	s.PlaylistEditOpen.Set(true)
}

// CreatePlaylist creates a new YouTube Music playlist, optionally sets its description, and opens it.
func (s *Store) CreatePlaylist(title, desc string) {
	trimmed := strings.TrimSpace(title)
	if trimmed == "" {
		s.PlaylistManageErr.Set("Enter a playlist name.")
		return
	}
	if !s.IsSignedInPeek() {
		s.PlaylistManageErr.Set("Sign in to create playlists.")
		return
	}
	if s.YT == nil {
		s.PlaylistManageErr.Set("YouTube Music client is unavailable.")
		return
	}
	if s.PlaylistManageBusy.Peek() {
		return
	}
	desc = strings.TrimSpace(desc)
	acctName := ""
	if acct := s.Account.Peek(); acct != nil {
		acctName = acct.Name
	}

	s.PlaylistManageBusy.Set(true)
	s.PlaylistManageErr.Set("")
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)

	go func() {
		defer cancel()
		plID, err := s.YT.CreatePlaylist(ctx, trimmed)
		if err == nil && desc != "" {
			_ = s.YT.SetPlaylistDescription(ctx, plID, desc)
		}
		s.Post(func() {
			s.PlaylistManageBusy.Set(false)
			if err != nil {
				s.PlaylistManageErr.Set("Could not create playlist: " + err.Error())
				return
			}
			s.recordOwnedPlaylist(plID)
			s.prependUserPlaylist(domain.PlaylistSummary{
				ID:         "VL" + plID,
				PlaylistID: plID,
				Title:      trimmed,
				Subtitle:   acctName,
				Author:     acctName,
				Editable:   true,
			})
			s.PlaylistCreateOpen.Set(false)
			s.PlaylistCreateTitle.Set("")
			s.PlaylistCreateDesc.Set("")
			s.Toast("Created playlist " + trimmed)
			s.Navigate(domain.Route{Kind: domain.RoutePlaylist, ID: plID, Title: trimmed})
			s.SyncPlaylists()
		})
	}()
}

// CreateAndAddFromPicker creates a new playlist and immediately adds the picker's track or source playlist.
func (s *Store) CreateAndAddFromPicker(title string) {
	trimmed := strings.TrimSpace(title)
	if trimmed == "" {
		s.PlaylistManageErr.Set("Enter a playlist name.")
		return
	}
	if !s.IsSignedInPeek() {
		s.PlaylistManageErr.Set("Sign in to create playlists.")
		return
	}
	if s.YT == nil {
		s.PlaylistManageErr.Set("YouTube Music client is unavailable.")
		return
	}
	if s.PlaylistManageBusy.Peek() {
		return
	}
	track := s.PlaylistPickerTrack.Peek()
	srcPlaylistID := domain.NormalizePlaylistID(s.PlaylistPickerSourceID.Peek())
	if track == nil && srcPlaylistID == "" {
		return
	}
	acctName := ""
	if acct := s.Account.Peek(); acct != nil {
		acctName = acct.Name
	}

	s.PlaylistManageBusy.Set(true)
	s.PlaylistManageErr.Set("")
	ctx, cancel := context.WithTimeout(context.Background(), 25*time.Second)

	go func() {
		defer cancel()
		plID, err := s.YT.CreatePlaylist(ctx, trimmed)
		if err == nil {
			if track != nil {
				err = s.YT.AddSongsToPlaylist(ctx, plID, track.ID)
			} else {
				err = s.YT.AddPlaylistToPlaylist(ctx, plID, srcPlaylistID)
			}
		}
		s.Post(func() {
			s.PlaylistManageBusy.Set(false)
			if err != nil {
				s.PlaylistManageErr.Set("Could not add to new playlist: " + err.Error())
				return
			}
			s.recordOwnedPlaylist(plID)
			s.prependUserPlaylist(domain.PlaylistSummary{
				ID:         "VL" + plID,
				PlaylistID: plID,
				Title:      trimmed,
				Subtitle:   acctName,
				Author:     acctName,
				Editable:   true,
			})
			s.PlaylistPickerNewName.Set("")
			s.PlaylistPickerOpen.Set(false)
			s.Toast("Added to " + trimmed)
			s.SyncPlaylists()
		})
	}()
}

// AddPickerTargetToPlaylist adds the pending track or source playlist into dest.
func (s *Store) AddPickerTargetToPlaylist(dest domain.PlaylistSummary) {
	destID := domain.NormalizePlaylistID(dest.PlaylistID)
	if destID == "" {
		destID = domain.NormalizePlaylistID(dest.ID)
	}
	if destID == "" {
		return
	}
	if !s.IsSignedInPeek() {
		s.PlaylistManageErr.Set("Sign in to edit playlists.")
		return
	}
	if s.YT == nil {
		s.PlaylistManageErr.Set("YouTube Music client is unavailable.")
		return
	}
	if s.PlaylistManageBusy.Peek() {
		return
	}
	track := s.PlaylistPickerTrack.Peek()
	srcPlaylistID := domain.NormalizePlaylistID(s.PlaylistPickerSourceID.Peek())
	if track == nil && srcPlaylistID == "" {
		return
	}

	s.PlaylistManageBusy.Set(true)
	s.PlaylistManageErr.Set("")
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)

	go func() {
		defer cancel()
		var err error
		if track != nil {
			err = s.YT.AddSongsToPlaylist(ctx, destID, track.ID)
		} else {
			err = s.YT.AddPlaylistToPlaylist(ctx, destID, srcPlaylistID)
		}
		s.Post(func() {
			s.PlaylistManageBusy.Set(false)
			if err != nil {
				s.PlaylistManageErr.Set("Could not add to playlist: " + err.Error())
				return
			}
			s.PlaylistPickerOpen.Set(false)
			s.Toast("Added to " + dest.Title)
			s.pages.Delete(detailCacheKey(domain.Route{Kind: domain.RoutePlaylist, ID: destID}))
			if cur := s.Route.Peek(); cur.Kind == domain.RoutePlaylist && domain.NormalizePlaylistID(cur.ID) == destID {
				s.loadDetail(cur, true)
			}
		})
	}()
}

// TogglePlaylistLibrary adds or removes another user's playlist in YouTube Music.
func (s *Store) TogglePlaylistLibrary(pl domain.PlaylistSummary) {
	plID := domain.NormalizePlaylistID(pl.PlaylistID)
	if plID == "" {
		plID = domain.NormalizePlaylistID(pl.ID)
	}
	if plID == "" || domain.IsSystemPlaylistID(plID) {
		return
	}
	if !s.IsSignedInPeek() || s.YT == nil {
		s.Toast("Sign in to manage your YouTube Music library")
		s.OpenAuthDialog()
		return
	}

	inLib := s.IsPlaylistInLibraryPeek(plID)
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	go func() {
		defer cancel()
		var err error
		if inLib {
			err = s.YT.UnlikePlaylist(ctx, plID)
		} else {
			err = s.YT.LikePlaylist(ctx, plID)
		}
		s.Post(func() {
			if err != nil {
				s.Toast("Could not update library: " + err.Error())
				return
			}
			if inLib {
				s.removeUserPlaylist(plID)
				s.pages.Delete(detailCacheKey(domain.Route{Kind: domain.RoutePlaylist, ID: plID}))
				s.Toast("Removed from Library")
			} else {
				entry := pl
				entry.PlaylistID = plID
				if entry.ID == "" {
					entry.ID = "VL" + plID
				}
				entry.Editable = false
				s.prependUserPlaylist(entry)
				s.Toast("Added to Library")
			}
			if cur := s.Route.Peek(); cur.Kind == domain.RoutePlaylist {
				s.SidebarID.Set(s.sidebarIDForRoute(cur))
			}
		})
	}()
}

// SavePlaylistEdit renames and/or updates the description of a user-owned playlist.
func (s *Store) SavePlaylistEdit(playlistID, title, desc string) {
	plID := domain.NormalizePlaylistID(playlistID)
	trimmedTitle := strings.TrimSpace(title)
	trimmedDesc := strings.TrimSpace(desc)
	if plID == "" || trimmedTitle == "" {
		s.PlaylistManageErr.Set("Enter a playlist name.")
		return
	}
	if !s.IsSignedInPeek() {
		s.PlaylistManageErr.Set("Sign in to edit playlists.")
		return
	}
	if s.YT == nil {
		s.PlaylistManageErr.Set("YouTube Music client is unavailable.")
		return
	}
	if s.PlaylistManageBusy.Peek() {
		return
	}

	oldTitle := ""
	oldDesc := ""
	for _, item := range s.UserPlaylists.Peek() {
		if domain.NormalizePlaylistID(item.PlaylistID) == plID {
			oldTitle = item.Title
			break
		}
	}
	if cur := s.PlaylistData.Peek(); cur != nil && domain.NormalizePlaylistID(cur.PlaylistID) == plID {
		if oldTitle == "" {
			oldTitle = cur.Title
		}
		oldDesc = cur.Description
	}

	rename := trimmedTitle != strings.TrimSpace(oldTitle)
	updateDesc := trimmedDesc != strings.TrimSpace(oldDesc)
	if !rename && !updateDesc {
		s.PlaylistEditOpen.Set(false)
		return
	}

	s.PlaylistManageBusy.Set(true)
	s.PlaylistManageErr.Set("")
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)

	go func() {
		defer cancel()
		var err error
		if rename {
			err = s.YT.RenamePlaylist(ctx, plID, trimmedTitle)
		}
		if err == nil && updateDesc {
			err = s.YT.SetPlaylistDescription(ctx, plID, trimmedDesc)
		}
		s.Post(func() {
			s.PlaylistManageBusy.Set(false)
			if err != nil {
				s.PlaylistManageErr.Set("Could not update playlist: " + err.Error())
				return
			}
			list := slices.Clone(s.UserPlaylists.Peek())
			for i := range list {
				if domain.NormalizePlaylistID(list[i].PlaylistID) == plID {
					list[i].Title = trimmedTitle
					break
				}
			}
			s.UserPlaylists.Set(list)
			s.pages.Put(libPlaylistsCacheKey, list, nil)
			if cur := s.PlaylistData.Peek(); cur != nil && domain.NormalizePlaylistID(cur.PlaylistID) == plID {
				cp := *cur
				cp.Title = trimmedTitle
				cp.Description = trimmedDesc
				s.PlaylistData.Set(&cp)
				s.pages.Put(detailCacheKey(domain.Route{Kind: domain.RoutePlaylist, ID: plID}), &cp, nil)
			} else {
				s.pages.Delete(detailCacheKey(domain.Route{Kind: domain.RoutePlaylist, ID: plID}))
			}
			s.PlaylistEditOpen.Set(false)
			s.Toast("Playlist updated")
		})
	}()
}

// DeletePlaylistByID permanently deletes a user-owned playlist.
func (s *Store) DeletePlaylistByID(playlistID string) {
	plID := domain.NormalizePlaylistID(playlistID)
	if plID == "" || domain.IsSystemPlaylistID(plID) {
		return
	}
	if !s.IsSignedInPeek() {
		s.PlaylistManageErr.Set("Sign in to delete playlists.")
		return
	}
	if s.YT == nil {
		s.PlaylistManageErr.Set("YouTube Music client is unavailable.")
		return
	}
	if s.PlaylistManageBusy.Peek() {
		return
	}

	s.PlaylistManageBusy.Set(true)
	s.PlaylistManageErr.Set("")
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)

	go func() {
		defer cancel()
		err := s.YT.DeletePlaylist(ctx, plID)
		s.Post(func() {
			s.PlaylistManageBusy.Set(false)
			if err != nil {
				s.PlaylistManageErr.Set("Could not delete playlist: " + err.Error())
				return
			}
			s.playlistMu.Lock()
			delete(s.ownedPlaylistIDs, plID)
			s.playlistMu.Unlock()
			s.removeUserPlaylist(plID)
			s.pages.Delete(detailCacheKey(domain.Route{Kind: domain.RoutePlaylist, ID: plID}))
			s.PlaylistEditOpen.Set(false)
			s.PlaylistEditConfirmDelete.Set(false)
			if cur := s.Route.Peek(); cur.Kind == domain.RoutePlaylist && domain.NormalizePlaylistID(cur.ID) == plID {
				s.PlaylistData.Set(nil)
				s.Navigate(domain.Route{Kind: domain.RouteHome, Title: "Home"})
			}
			s.Toast("Playlist deleted")
		})
	}()
}

// RemoveTrackFromActivePlaylist removes the track at index from the currently open editable playlist.
func (s *Store) RemoveTrackFromActivePlaylist(index int) {
	pl := s.PlaylistData.Peek()
	if pl == nil || !pl.Editable || s.YT == nil {
		return
	}
	if index < 0 || index >= len(pl.Tracks) {
		return
	}
	tr := pl.Tracks[index]
	if strings.TrimSpace(tr.SetVideoID) == "" || strings.TrimSpace(tr.ID) == "" {
		s.Toast("This track cannot be removed from the playlist.")
		return
	}
	plID := domain.NormalizePlaylistID(pl.PlaylistID)
	if plID == "" {
		plID = domain.NormalizePlaylistID(pl.ID)
	}

	prev := slices.Clone(pl.Tracks)
	nextTracks := slices.Delete(slices.Clone(pl.Tracks), index, index+1)
	cp := *pl
	cp.Tracks = nextTracks
	cp.CountText = fmt.Sprintf("%d songs", len(nextTracks))
	s.PlaylistData.Set(&cp)

	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	go func() {
		defer cancel()
		err := s.YT.RemoveSongFromPlaylist(ctx, plID, tr.SetVideoID, tr.ID)
		s.Post(func() {
			if err != nil {
				if cur := s.PlaylistData.Peek(); cur != nil && domain.NormalizePlaylistID(cur.PlaylistID) == plID {
					rb := *cur
					rb.Tracks = prev
					rb.CountText = fmt.Sprintf("%d songs", len(prev))
					s.PlaylistData.Set(&rb)
				}
				s.Toast("Could not remove track: " + err.Error())
				return
			}
			s.pages.Put(detailCacheKey(domain.Route{Kind: domain.RoutePlaylist, ID: plID}), &cp, nil)
			s.Toast("Removed from playlist")
		})
	}()
}

// MoveTrackInActivePlaylist swaps the track at index up (-1) or down (+1) in the active editable playlist.
func (s *Store) MoveTrackInActivePlaylist(index, delta int) {
	pl := s.PlaylistData.Peek()
	if pl == nil || !pl.Editable || s.YT == nil {
		return
	}
	target, successor, err := computeMoveSuccessor(pl.Tracks, index, delta)
	if err != nil {
		return
	}
	tr := pl.Tracks[index]
	plID := domain.NormalizePlaylistID(pl.PlaylistID)
	if plID == "" {
		plID = domain.NormalizePlaylistID(pl.ID)
	}

	prev := slices.Clone(pl.Tracks)
	nextTracks := slices.Clone(pl.Tracks)
	nextTracks[index], nextTracks[target] = nextTracks[target], nextTracks[index]
	cp := *pl
	cp.Tracks = nextTracks
	s.PlaylistData.Set(&cp)

	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	go func() {
		defer cancel()
		err := s.YT.MovePlaylistSong(ctx, plID, tr.SetVideoID, successor)
		s.Post(func() {
			if err != nil {
				if cur := s.PlaylistData.Peek(); cur != nil && domain.NormalizePlaylistID(cur.PlaylistID) == plID {
					rb := *cur
					rb.Tracks = prev
					s.PlaylistData.Set(&rb)
				}
				s.Toast("Could not reorder track: " + err.Error())
				return
			}
			s.pages.Put(detailCacheKey(domain.Route{Kind: domain.RoutePlaylist, ID: plID}), &cp, nil)
		})
	}()
}

// computeMoveSuccessor computes the swap target index and ACTION_MOVE_VIDEO_BEFORE successor ID.
// A nil successor moves the track to the end of the playlist.
func computeMoveSuccessor(tracks []domain.Track, index, delta int) (int, *string, error) {
	if delta != -1 && delta != 1 {
		return 0, nil, errors.New("delta must be -1 or +1")
	}
	target := index + delta
	if index < 0 || index >= len(tracks) || target < 0 || target >= len(tracks) {
		return 0, nil, errors.New("track index out of range")
	}
	if strings.TrimSpace(tracks[index].SetVideoID) == "" || strings.TrimSpace(tracks[target].SetVideoID) == "" {
		return 0, nil, errors.New("missing setVideoId")
	}
	if delta == -1 {
		succ := tracks[index-1].SetVideoID
		return target, &succ, nil
	}
	if index+2 < len(tracks) {
		succ := strings.TrimSpace(tracks[index+2].SetVideoID)
		if succ == "" {
			return 0, nil, errors.New("missing successor setVideoId")
		}
		return target, &succ, nil
	}
	return target, nil, nil
}

func (s *Store) recordOwnedPlaylist(plID string) {
	norm := domain.NormalizePlaylistID(plID)
	if norm == "" {
		return
	}
	s.playlistMu.Lock()
	if s.ownedPlaylistIDs == nil {
		s.ownedPlaylistIDs = make(map[string]struct{})
	}
	s.ownedPlaylistIDs[norm] = struct{}{}
	s.playlistMu.Unlock()
}

func (s *Store) prependUserPlaylist(pl domain.PlaylistSummary) {
	norm := domain.NormalizePlaylistID(pl.PlaylistID)
	if norm == "" {
		return
	}
	pl.PlaylistID = norm
	cur := s.UserPlaylists.Peek()
	next := make([]domain.PlaylistSummary, 0, len(cur)+1)
	next = append(next, pl)
	for _, item := range cur {
		if domain.NormalizePlaylistID(item.PlaylistID) != norm {
			next = append(next, item)
		}
	}
	s.UserPlaylists.Set(next)
	s.pages.Put(libPlaylistsCacheKey, next, nil)
}

func (s *Store) removeUserPlaylist(plID string) {
	norm := domain.NormalizePlaylistID(plID)
	cur := s.UserPlaylists.Peek()
	next := make([]domain.PlaylistSummary, 0, len(cur))
	changed := false
	for _, item := range cur {
		if domain.NormalizePlaylistID(item.PlaylistID) == norm {
			changed = true
			continue
		}
		next = append(next, item)
	}
	if changed {
		s.UserPlaylists.Set(next)
		s.pages.Put(libPlaylistsCacheKey, next, nil)
	}
}
