package ytmusic

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strings"
	"testing"
)

func TestUserPlaylistsFetchDedupeAndEditable(t *testing.T) {
	calls := 0
	hc := &http.Client{Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
		if !strings.Contains(r.URL.Path, "browse") {
			return &http.Response{StatusCode: http.StatusNotFound, Body: io.NopCloser(strings.NewReader(`{}`))}, nil
		}
		calls++
		var body string
		if calls == 1 {
			body = `{
				"contents": {
					"singleColumnBrowseResultsRenderer": {
						"tabs": [{
							"tabRenderer": {
								"content": {
									"sectionListRenderer": {
										"contents": [{
											"gridRenderer": {
												"items": [
													{
														"musicTwoRowItemRenderer": {
															"title": {"runs": [{"text": "Liked Music"}]},
															"subtitle": {"runs": [{"text": "Auto playlist"}]},
															"navigationEndpoint": {"browseEndpoint": {"browseId": "VLLM"}}
														}
													},
													{
														"musicTwoRowItemRenderer": {
															"title": {"runs": [{"text": "My Mix"}]},
															"subtitle": {"runs": [{"text": "Playlist"}, {"text": " • "}, {"text": "Alice"}]},
															"navigationEndpoint": {"browseEndpoint": {"browseId": "VLPL_OWN"}}
														}
													}
												]
											}
										}],
										"continuations": [{"nextContinuationData": {"continuation": "pl-cont-2"}}]
									}
								}
							}
						}]
					}
				}
			}`
		} else {
			body = `{
				"continuationContents": {
					"sectionListContinuation": {
						"contents": [{
							"gridRenderer": {
								"items": [
									{
										"musicTwoRowItemRenderer": {
											"title": {"runs": [{"text": "My Mix Dup"}]},
											"subtitle": {"runs": [{"text": "Alice"}]},
											"navigationEndpoint": {"browseEndpoint": {"browseId": "VLPL_OWN"}}
										}
									},
									{
										"musicTwoRowItemRenderer": {
											"title": {"runs": [{"text": "Friend Mix"}]},
											"subtitle": {"runs": [{"text": "Playlist"}, {"text": " • "}, {"text": "Bob", "navigationEndpoint": {"browseEndpoint": {"browseId": "UCBOB"}}}]},
											"navigationEndpoint": {"browseEndpoint": {"browseId": "VLPL_OTHER"}}
										}
									}
								]
							}
						}]
					}
				}
			}`
		}
		return &http.Response{
			StatusCode: http.StatusOK,
			Header:     http.Header{"Content-Type": {"application/json"}},
			Body:       io.NopCloser(strings.NewReader(body)),
		}, nil
	})}
	c := newClientWithHTTP(hc)
	defer c.Close()

	if _, err := c.UserPlaylists(context.Background(), "Alice"); !errors.Is(err, ErrNotAuthenticated) {
		t.Fatalf("signed-out UserPlaylists = %v, want ErrNotAuthenticated", err)
	}
	if err := c.SetAuthSession("SAPISID=sap-val; SID=sid-val", "", "", "0"); err != nil {
		t.Fatalf("SetAuthSession: %v", err)
	}
	got, err := c.UserPlaylists(context.Background(), "Alice")
	if err != nil {
		t.Fatalf("UserPlaylists: %v", err)
	}
	if len(got) != 3 {
		t.Fatalf("len(UserPlaylists) = %d, want 3 (%+v)", len(got), got)
	}
	if got[0].PlaylistID != "LM" || !got[0].IsSystem || got[0].Editable {
		t.Fatalf("expected LM system non-editable playlist, got %+v", got[0])
	}
	if got[1].PlaylistID != "PL_OWN" || !got[1].Editable || got[1].IsSystem {
		t.Fatalf("expected PL_OWN editable playlist, got %+v", got[1])
	}
	if got[2].PlaylistID != "PL_OTHER" || got[2].Editable || got[2].Author != "Bob" {
		t.Fatalf("expected PL_OTHER non-editable by Bob, got %+v", got[2])
	}
}

func TestPlaylistPageSetLoginAndSetVideoID(t *testing.T) {
	var authSeen string
	hc := &http.Client{Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
		authSeen = r.Header.Get("Authorization")
		body := `{
			"header": {
				"musicDetailHeaderRenderer": {
					"title": {"runs": [{"text": "Owned List"}]},
					"subtitle": {"runs": [{"text": "Playlist"}]}
				}
			},
			"contents": {
				"singleColumnBrowseResultsRenderer": {
					"tabs": [{
						"tabRenderer": {
							"content": {
								"sectionListRenderer": {
									"contents": [{
										"musicPlaylistShelfRenderer": {
											"contents": [{
												"musicResponsiveListItemRenderer": {
													"playlistItemData": {"videoId": "vid11111111", "playlistSetVideoId": "SET_1"},
													"flexColumns": [
														{"musicResponsiveListItemFlexColumnRenderer": {"text": {"runs": [{"text": "Song One", "navigationEndpoint": {"watchEndpoint": {"videoId": "vid11111111"}}}]}}},
														{"musicResponsiveListItemFlexColumnRenderer": {"text": {"runs": [{"text": "Artist A"}]}}}
													]
												}
											}]
										}
									}]
								}
							}
						}
					}]
				}
			}
		}`
		return &http.Response{
			StatusCode: http.StatusOK,
			Header:     http.Header{"Content-Type": {"application/json"}},
			Body:       io.NopCloser(strings.NewReader(body)),
		}, nil
	})}
	c := newClientWithHTTP(hc)
	defer c.Close()

	// Signed out: no Authorization header, Editable is false.
	plOut, err := c.Playlist(context.Background(), "VLPL_OWN")
	if err != nil {
		t.Fatalf("signed-out Playlist: %v", err)
	}
	if authSeen != "" || plOut.Editable {
		t.Fatalf("signed-out Playlist sent auth=%q editable=%v, want empty/false", authSeen, plOut.Editable)
	}

	// Signed in: Authorization header sent, SetVideoID mapped, Editable true.
	if err := c.SetAuthSession("SAPISID=sap-val; SID=sid-val", "", "", "0"); err != nil {
		t.Fatalf("SetAuthSession: %v", err)
	}
	plIn, err := c.Playlist(context.Background(), "VLPL_OWN")
	if err != nil {
		t.Fatalf("signed-in Playlist: %v", err)
	}
	if !strings.HasPrefix(authSeen, "SAPISIDHASH ") {
		t.Fatalf("expected SAPISIDHASH Authorization header, got %q", authSeen)
	}
	if plIn.PlaylistID != "PL_OWN" || !plIn.Editable {
		t.Fatalf("unexpected PlaylistDetail: id=%q editable=%v", plIn.PlaylistID, plIn.Editable)
	}
	if len(plIn.Tracks) != 1 || plIn.Tracks[0].SetVideoID != "SET_1" {
		t.Fatalf("expected SetVideoID=SET_1, got %+v", plIn.Tracks)
	}
}

func TestPlaylistMutations(t *testing.T) {
	type captured struct {
		path string
		body string
	}
	var calls []captured
	hc := &http.Client{Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
		raw, _ := io.ReadAll(r.Body)
		calls = append(calls, captured{path: r.URL.Path, body: string(raw)})
		respBody := `{}`
		if strings.HasSuffix(r.URL.Path, "/playlist/create") {
			respBody = `{"playlistId":"VLPLnew123"}`
		}
		return &http.Response{
			StatusCode: http.StatusOK,
			Header:     http.Header{"Content-Type": {"application/json"}},
			Body:       io.NopCloser(strings.NewReader(respBody)),
		}, nil
	})}
	c := newClientWithHTTP(hc)
	defer c.Close()

	if _, err := c.CreatePlaylist(context.Background(), "Road Trip"); !errors.Is(err, ErrNotAuthenticated) {
		t.Fatalf("signed-out CreatePlaylist = %v, want ErrNotAuthenticated", err)
	}
	if err := c.SetAuthSession("SAPISID=sap-val; SID=sid-val", "", "", "0"); err != nil {
		t.Fatalf("SetAuthSession: %v", err)
	}
	ctx := context.Background()

	id, err := c.CreatePlaylist(ctx, "Road Trip")
	if err != nil || id != "PLnew123" {
		t.Fatalf("CreatePlaylist = (%q, %v), want (PLnew123, nil)", id, err)
	}
	if err := c.AddSongsToPlaylist(ctx, "VLPLnew123", "vid1", "vid2"); err != nil {
		t.Fatalf("AddSongsToPlaylist: %v", err)
	}
	if err := c.AddPlaylistToPlaylist(ctx, "VLPLnew123", "VLPLsrc456"); err != nil {
		t.Fatalf("AddPlaylistToPlaylist: %v", err)
	}
	if err := c.RenamePlaylist(ctx, "VLPLnew123", "Renamed Trip"); err != nil {
		t.Fatalf("RenamePlaylist: %v", err)
	}
	if err := c.SetPlaylistDescription(ctx, "VLPLnew123", "Highway vibes"); err != nil {
		t.Fatalf("SetPlaylistDescription: %v", err)
	}
	if err := c.RemoveSongFromPlaylist(ctx, "VLPLnew123", "SET1", "vid1"); err != nil {
		t.Fatalf("RemoveSongFromPlaylist: %v", err)
	}
	succ := "SET3"
	if err := c.MovePlaylistSong(ctx, "VLPLnew123", "SET1", &succ); err != nil {
		t.Fatalf("MovePlaylistSong(non-nil): %v", err)
	}
	if err := c.MovePlaylistSong(ctx, "VLPLnew123", "SET1", nil); err != nil {
		t.Fatalf("MovePlaylistSong(nil): %v", err)
	}
	if err := c.LikePlaylist(ctx, "VLPLother"); err != nil {
		t.Fatalf("LikePlaylist: %v", err)
	}
	if err := c.UnlikePlaylist(ctx, "VLPLother"); err != nil {
		t.Fatalf("UnlikePlaylist: %v", err)
	}
	if err := c.DeletePlaylist(ctx, "VLPLnew123"); err != nil {
		t.Fatalf("DeletePlaylist: %v", err)
	}
	if err := c.DeletePlaylist(ctx, "LM"); err == nil {
		t.Fatal("expected error deleting system playlist LM")
	}

	if len(calls) != 11 {
		t.Fatalf("len(calls) = %d, want 11", len(calls))
	}
	if !strings.HasSuffix(calls[0].path, "/playlist/create") || !strings.Contains(calls[0].body, `"Road Trip"`) {
		t.Fatalf("unexpected create call: %+v", calls[0])
	}
	if !strings.Contains(calls[1].body, `"ACTION_ADD_VIDEO"`) || !strings.Contains(calls[1].body, `"vid2"`) {
		t.Fatalf("unexpected add songs call: %+v", calls[1])
	}
	if !strings.Contains(calls[2].body, `"ACTION_ADD_PLAYLIST"`) || !strings.Contains(calls[2].body, `"PLsrc456"`) {
		t.Fatalf("unexpected add playlist call: %+v", calls[2])
	}
	if !strings.Contains(calls[3].body, `"ACTION_SET_PLAYLIST_NAME"`) || !strings.Contains(calls[3].body, `"Renamed Trip"`) {
		t.Fatalf("unexpected rename call: %+v", calls[3])
	}
	if !strings.Contains(calls[4].body, `"ACTION_SET_PLAYLIST_DESCRIPTION"`) || !strings.Contains(calls[4].body, `"Highway vibes"`) {
		t.Fatalf("unexpected description call: %+v", calls[4])
	}
	if !strings.Contains(calls[5].body, `"ACTION_REMOVE_VIDEO"`) || !strings.Contains(calls[5].body, `"SET1"`) {
		t.Fatalf("unexpected remove song call: %+v", calls[5])
	}
	if !strings.Contains(calls[6].body, `"movedSetVideoIdSuccessor":"SET3"`) {
		t.Fatalf("unexpected move non-nil call: %+v", calls[6])
	}
	var moveNil map[string]any
	if err := json.Unmarshal([]byte(calls[7].body), &moveNil); err != nil {
		t.Fatalf("unmarshal move nil body: %v", err)
	}
	acts, _ := moveNil["actions"].([]any)
	if len(acts) != 1 {
		t.Fatalf("expected 1 action in move nil call: %+v", moveNil)
	}
	act, _ := acts[0].(map[string]any)
	if val, ok := act["movedSetVideoIdSuccessor"]; !ok || val != nil {
		t.Fatalf("expected explicit null movedSetVideoIdSuccessor, got ok=%v val=%#v", ok, val)
	}
	if !strings.HasSuffix(calls[8].path, "/like/like") || !strings.Contains(calls[8].body, `"PLother"`) {
		t.Fatalf("unexpected like call: %+v", calls[8])
	}
	if !strings.HasSuffix(calls[9].path, "/like/removelike") || !strings.Contains(calls[9].body, `"PLother"`) {
		t.Fatalf("unexpected unlike call: %+v", calls[9])
	}
	if !strings.HasSuffix(calls[10].path, "/playlist/delete") || !strings.Contains(calls[10].body, `"PLnew123"`) {
		t.Fatalf("unexpected delete call: %+v", calls[10])
	}
}

func TestLikedMusicAndVideoLikeMutations(t *testing.T) {
	var paths []string
	var bodies []string
	hc := &http.Client{Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
		if r.URL.Path != "/youtubei/v1/browse" && !strings.Contains(r.URL.Path, "/like/") {
			return &http.Response{
				StatusCode: http.StatusOK,
				Header:     http.Header{"Content-Type": {"application/json"}},
				Body:       io.NopCloser(strings.NewReader(`{}`)),
			}, nil
		}
		var b []byte
		if r.Body != nil {
			b, _ = io.ReadAll(r.Body)
		}
		paths = append(paths, r.URL.Path)
		bodies = append(bodies, string(b))
		var resp string
		switch {
		case strings.HasSuffix(r.URL.Path, "/browse"):
			resp = `{
				"header": {"musicDetailHeaderRenderer": {"title": {"runs": [{"text": "Liked Music"}]}}},
				"contents": {
					"singleColumnBrowseResultsRenderer": {
						"tabs": [{
							"tabRenderer": {
								"content": {
									"sectionListRenderer": {
										"contents": [{
											"musicShelfRenderer": {
												"contents": [{
													"musicResponsiveListItemRenderer": {
														"playlistItemData": {"videoId": "liked1"},
														"flexColumns": [{
															"musicResponsiveListItemFlexColumnRenderer": {
																"text": {"runs": [{"text": "Fav Song", "navigationEndpoint": {"watchEndpoint": {"videoId": "liked1"}}}]}
															}
														}]
													}
												}]
											}
										}]
									}
								}
							}
						}]
					}
				}
			}`
		default:
			resp = `{}`
		}
		return &http.Response{
			StatusCode: http.StatusOK,
			Header:     http.Header{"Content-Type": {"application/json"}},
			Body:       io.NopCloser(strings.NewReader(resp)),
		}, nil
	})}
	c := newClientWithHTTP(hc)
	defer c.Close()

	ctx := context.Background()
	if _, err := c.LikedMusic(ctx); !errors.Is(err, ErrNotAuthenticated) {
		t.Fatalf("signed-out LikedMusic = %v, want ErrNotAuthenticated", err)
	}
	if err := c.LikeVideo(ctx, "liked1"); !errors.Is(err, ErrNotAuthenticated) {
		t.Fatalf("signed-out LikeVideo = %v, want ErrNotAuthenticated", err)
	}
	if err := c.UnlikeVideo(ctx, "liked1"); !errors.Is(err, ErrNotAuthenticated) {
		t.Fatalf("signed-out UnlikeVideo = %v, want ErrNotAuthenticated", err)
	}

	if err := c.SetAuthSession("SAPISID=sap-val; SID=sid-val", "", "", "0"); err != nil {
		t.Fatalf("SetAuthSession: %v", err)
	}
	tracks, err := c.LikedMusic(ctx)
	if err != nil {
		t.Fatalf("LikedMusic: %v", err)
	}
	if len(tracks) != 1 || tracks[0].ID != "liked1" || tracks[0].Title != "Fav Song" {
		t.Fatalf("unexpected LikedMusic tracks: %+v", tracks)
	}
	if !strings.Contains(bodies[0], `"VLLM"`) {
		t.Fatalf("expected VLLM browseId in request body, got %s", bodies[0])
	}
	if err := c.LikeVideo(ctx, "abc123"); err != nil {
		t.Fatalf("LikeVideo: %v", err)
	}
	if err := c.UnlikeVideo(ctx, "abc123"); err != nil {
		t.Fatalf("UnlikeVideo: %v", err)
	}
	if !strings.HasSuffix(paths[1], "/like/like") || !strings.Contains(bodies[1], `"abc123"`) {
		t.Fatalf("unexpected LikeVideo call: %s %s", paths[1], bodies[1])
	}
	if !strings.HasSuffix(paths[2], "/like/removelike") || !strings.Contains(bodies[2], `"abc123"`) {
		t.Fatalf("unexpected UnlikeVideo call: %s %s", paths[2], bodies[2])
	}
}
