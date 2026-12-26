package ytmusic

import (
	"context"
	"io"
	"net/http"
	"slices"
	"strings"
	"testing"

	"github.com/miukyo/innertubex/pages"

	"takt/internal/domain"
)

func TestParseInputURL(t *testing.T) {
	cases := []struct {
		raw       string
		wantOK    bool
		wantVideo string
		wantKind  domain.RouteKind
		wantID    string
	}{
		{"https://music.youtube.com/watch?v=dQw4w9WgXcQ", true, "dQw4w9WgXcQ", 0, ""},
		{"https://youtu.be/dQw4w9WgXcQ", true, "dQw4w9WgXcQ", 0, ""},
		{"dQw4w9WgXcQ", true, "dQw4w9WgXcQ", 0, ""},
		{"https://music.youtube.com/browse/MPREb_12345abc", true, "", domain.RouteAlbum, "MPREb_12345abc"},
		{"MPREb_12345abc", true, "", domain.RouteAlbum, "MPREb_12345abc"},
		{"https://music.youtube.com/playlist?list=PL12345", true, "", domain.RoutePlaylist, "PL12345"},
		{"VLPL12345", true, "", domain.RoutePlaylist, "PL12345"},
		{"https://music.youtube.com/playlist?list=OLAK5uy_abc", true, "", domain.RoutePlaylist, "OLAK5uy_abc"},
		{"https://music.youtube.com/channel/UC1234567890abcdef", true, "", domain.RouteArtist, "UC1234567890abcdef"},
		{"UC1234567890abcdef", true, "", domain.RouteArtist, "UC1234567890abcdef"},
		{"MPSPabc123", true, "", domain.RoutePodcast, "MPSPabc123"},
		{"not a valid url", false, "", 0, ""},
		{"", false, "", 0, ""},
	}
	for _, tc := range cases {
		got, ok := ParseInputURL(tc.raw)
		if ok != tc.wantOK {
			t.Errorf("ParseInputURL(%q) ok=%v, want %v", tc.raw, ok, tc.wantOK)
			continue
		}
		if !ok {
			continue
		}
		if tc.wantVideo != "" {
			if !got.IsVideo || got.VideoID != tc.wantVideo {
				t.Errorf("ParseInputURL(%q) = %+v, want video %q", tc.raw, got, tc.wantVideo)
			}
		} else if got.IsVideo || got.Route.Kind != tc.wantKind || got.Route.ID != tc.wantID {
			t.Errorf("ParseInputURL(%q) = %+v, want route (%v, %q)", tc.raw, got, tc.wantKind, tc.wantID)
		}
	}
}

func TestIsAllowedMediaURL(t *testing.T) {
	allowed := []string{
		"https://rr1---sn-abc.googlevideo.com/videoplayback?itag=140",
		"https://googlevideo.com/videoplayback?id=1",
		"https://www.youtube.com/videoplayback?id=1",
		"https://music.youtube.com:443/videoplayback?id=1",
	}
	for _, u := range allowed {
		if !IsAllowedMediaURL(u) {
			t.Errorf("expected allowed: %s", u)
		}
	}
	denied := []string{
		"http://rr1.googlevideo.com/videoplayback?itag=140",
		"https://user:pass@rr1.googlevideo.com/videoplayback",
		"https://evil.com/videoplayback",
		"https://rr1.googlevideo.com:8443/videoplayback",
		"https://rr1.googlevideo.com/otherpath",
	}
	for _, u := range denied {
		if IsAllowedMediaURL(u) {
			t.Errorf("expected denied: %s", u)
		}
	}
}

func TestMapYTItem(t *testing.T) {
	dur := 213
	year := 1987
	song, ok := mapYTItem(pages.SongItem{
		ID:              "dQw4w9WgXcQ",
		Title:           "Never Gonna Give You Up",
		Artists:         []pages.ArtistRef{{ID: "UC1", Name: "Rick Astley"}},
		Album:           &pages.AlbumRef{ID: "MPRE1", Name: "Whenever You Need Somebody"},
		DurationSeconds: &dur,
		Explicit:        true,
		Thumbnail:       "https://lh3.googleusercontent.com/abc=w60-h60-l90-rj",
	})
	if !ok || song.Kind != domain.KindSong || song.Track == nil {
		t.Fatalf("expected mapped song, got %+v ok=%v", song, ok)
	}
	if song.DurationSec != 213 || !song.Explicit || song.Subtitle != "Rick Astley · Whenever You Need Somebody" {
		t.Errorf("unexpected song mapping: %+v", song)
	}

	alb, ok := mapYTItem(pages.AlbumItem{
		ID:      "MPRE1",
		Title:   "Whenever You Need Somebody",
		Artists: []pages.ArtistRef{{ID: "UC1", Name: "Rick Astley"}},
		Year:    &year,
	})
	if !ok || alb.Kind != domain.KindAlbum || alb.Subtitle != "Rick Astley · 1987" {
		t.Errorf("unexpected album mapping: %+v ok=%v", alb, ok)
	}

	pl, ok := mapYTItem(pages.PlaylistItem{
		ID:       "VLPL123",
		Title:    "Classics",
		Subtitle: "Curated",
	})
	if !ok || pl.Kind != domain.KindPlaylist || pl.PlaylistID != "PL123" {
		t.Errorf("unexpected playlist mapping: %+v ok=%v", pl, ok)
	}
}

func TestMapSectionsInheritsLeadingArtist(t *testing.T) {
	dur := 215
	sections := mapSections([]pages.Section{
		{
			Title: "The Weeknd",
			Items: []pages.YTItem{
				pages.ArtistItem{ID: "UClYV6hHlupm_S_ObS1W-DYw", Title: "The Weeknd"},
				pages.SongItem{ID: "song1", Title: "Die For You", DurationSeconds: &dur},
				pages.SongItem{
					ID:    "song2",
					Title: "Starboy",
					Album: &pages.AlbumRef{ID: "MPRE1", Name: "Starboy"},
				},
				pages.SongItem{
					ID:      "song3",
					Title:   "Never Gonna Give You Up",
					Artists: []pages.ArtistRef{{ID: "UC1", Name: "Rick Astley"}},
				},
				pages.SongItem{
					ID:      "songPlayCount",
					Title:   "Blinding Lights",
					Artists: []pages.ArtistRef{{Name: "123M plays"}},
				},
			},
		},
		{
			Title: "Songs",
			Items: []pages.YTItem{
				pages.SongItem{ID: "song4", Title: "No Leading Artist"},
			},
		},
	})
	if len(sections) != 2 || len(sections[0].Items) != 5 {
		t.Fatalf("unexpected mapped sections: %+v", sections)
	}
	first := sections[0].Items[1]
	if len(first.Artists) != 1 || first.Artists[0].Name != "The Weeknd" || first.Artists[0].ID != "UClYV6hHlupm_S_ObS1W-DYw" {
		t.Errorf("expected inherited artist, got %+v", first.Artists)
	}
	if first.Subtitle != "The Weeknd" {
		t.Errorf("subtitle = %q, want artist name", first.Subtitle)
	}
	if first.Track == nil || len(first.Track.Artists) != 1 || first.Track.Artists[0].Name != "The Weeknd" {
		t.Errorf("expected track artist inheritance, got %+v", first.Track)
	}

	second := sections[0].Items[2]
	if len(second.Artists) != 1 || second.Artists[0].Name != "The Weeknd" || second.Subtitle != "The Weeknd · Starboy" {
		t.Errorf("unexpected album song mapping: %+v", second)
	}
	if second.Track == nil || len(second.Track.Artists) != 1 || second.Track.Artists[0].Name != "The Weeknd" {
		t.Errorf("expected track artist inheritance for album song, got %+v", second.Track)
	}

	third := sections[0].Items[3]
	if len(third.Artists) != 1 || third.Artists[0].Name != "Rick Astley" {
		t.Errorf("existing artist was overwritten: %+v", third.Artists)
	}
	if third.Track == nil || len(third.Track.Artists) != 1 || third.Track.Artists[0].Name != "Rick Astley" {
		t.Errorf("existing track artist was overwritten: %+v", third.Track)
	}

	fourth := sections[0].Items[4]
	if len(fourth.Artists) != 1 || fourth.Artists[0].Name != "The Weeknd" || fourth.Subtitle != "The Weeknd" {
		t.Errorf("expected play-count pseudo-artist to inherit leading artist, got %+v", fourth)
	}
	if fourth.Track == nil || len(fourth.Track.Artists) != 1 || fourth.Track.Artists[0].Name != "The Weeknd" {
		t.Errorf("expected play-count track to inherit leading artist, got %+v", fourth.Track)
	}

	noLeading := sections[1].Items[0]
	if len(noLeading.Artists) != 0 || noLeading.Subtitle != "" {
		t.Errorf("unexpected inference without leading artist: %+v", noLeading)
	}
}

func TestExtractSuggestions(t *testing.T) {
	raw := map[string]any{
		"contents": []any{
			map[string]any{
				"searchSuggestionsSectionRenderer": map[string]any{
					"contents": []any{
						map[string]any{
							"searchSuggestionRenderer": map[string]any{
								"suggestion": map[string]any{
									"runs": []any{
										map[string]any{"text": "never "},
										map[string]any{"text": "gonna give you up"},
									},
								},
							},
						},
						map[string]any{
							"searchSuggestionRenderer": map[string]any{
								"suggestion": map[string]any{
									"simpleText": "Never Gonna Give You Up",
								},
							},
						},
						map[string]any{
							"searchSuggestionRenderer": map[string]any{
								"navigationEndpoint": map[string]any{
									"searchEndpoint": map[string]any{
										"query": "rick astley",
									},
								},
							},
						},
						map[string]any{
							"historySuggestionRenderer": map[string]any{
								"suggestion": map[string]any{
									"simpleText": "synthwave mix",
								},
							},
						},
					},
				},
			},
		},
	}
	got := extractSuggestions(raw)
	if len(got) != 3 || got[0] != "never gonna give you up" || got[1] != "rick astley" || got[2] != "synthwave mix" {
		t.Fatalf("unexpected suggestions: %q", got)
	}
}

func TestMergeUniqueSections(t *testing.T) {
	existing := []domain.Section{
		{Title: "Quick Picks", Items: []domain.ShelfItem{{Kind: domain.KindSong, ID: "v1", Title: "One"}}},
		{Title: "Albums", Items: []domain.ShelfItem{{Kind: domain.KindAlbum, ID: "a1", Title: "Alb"}}},
	}
	incoming := []domain.Section{
		{Title: " Quick Picks ", Items: []domain.ShelfItem{{Kind: domain.KindSong, ID: "v1", Title: "One"}}},
		{Title: "Quick Picks", Items: []domain.ShelfItem{{Kind: domain.KindSong, ID: "v2", Title: "Two"}}},
		{Title: "Mood Playlists", Items: []domain.ShelfItem{{Kind: domain.KindPlaylist, ID: "p1", Title: "Chill"}}},
		{Title: "Mood Playlists", Items: []domain.ShelfItem{{Kind: domain.KindPlaylist, ID: "p1", Title: "Chill"}}},
	}
	got := MergeUniqueSections(existing, incoming)
	if len(got) != 4 {
		t.Fatalf("len(MergeUniqueSections) = %d, want 4 (%+v)", len(got), got)
	}
	wantFirst := []string{"v1", "a1", "v2", "p1"}
	for i, w := range wantFirst {
		if got[i].Items[0].ID != w {
			t.Errorf("got[%d].Items[0].ID = %q, want %q", i, got[i].Items[0].ID, w)
		}
	}
}

func TestIsPlayCountText(t *testing.T) {
	positives := []string{
		"452M plays",
		"4B plays",
		"2.8B plays",
		"8.5M plays",
		"349K plays",
		"4.2K plays",
		"1,234 plays",
		"980 plays",
		"1 play",
		"0 plays",
		"<1K plays",
		"< 1K plays",
		"No plays",
		"1.2M views",
		"1 view",
		"10K+ plays",
		"1.2M listens",
		"1\u00a0234 plays",
		"1.2\u202fM plays",
	}
	for _, s := range positives {
		if !isPlayCountText(s) {
			t.Errorf("isPlayCountText(%q) = false, want true", s)
		}
	}

	negatives := []string{
		"",
		"Daft Punk",
		"Coldplay",
		"Playboi Carti",
		"21 Savage",
		"50 Cent",
		"100 gecs",
		"3 Doors Down",
		"No Doubt",
		"Various Artists",
		"10,000 Maniacs",
		"1975",
		"Plays",
	}
	for _, s := range negatives {
		if isPlayCountText(s) {
			t.Errorf("isPlayCountText(%q) = true, want false", s)
		}
	}
}

func TestMapAlbumPageReplacesPlayCountWithAlbumArtists(t *testing.T) {
	page := &pages.AlbumPage{
		Album: pages.AlbumItem{
			ID:      "MPREb_test",
			Title:   "Nightcall",
			Artists: []pages.ArtistRef{{ID: "UC3V5kzHK2r4rbbXlf4OpFmw", Name: "Kavinsky"}},
		},
		Songs: []pages.SongItem{
			{
				ID:      "t1",
				Title:   "Track 1",
				Artists: []pages.ArtistRef{{Name: "452M plays"}},
			},
			{
				ID:    "t2",
				Title: "Track 2",
				Artists: []pages.ArtistRef{
					{ID: "UC3V5kzHK2r4rbbXlf4OpFmw", Name: "Kavinsky"},
					{ID: "UCfeat", Name: "The Weeknd"},
					{Name: "17M plays"},
				},
			},
			{
				ID:      "t3",
				Title:   "Track 3",
				Artists: []pages.ArtistRef{{Name: "Guest Artist"}},
			},
			{
				ID:      "t4",
				Title:   "Track 4",
				Artists: []pages.ArtistRef{{ID: "UCband", Name: "100 Plays"}},
			},
		},
	}

	alb := mapAlbumPage(page)
	if len(alb.Tracks) != 4 {
		t.Fatalf("len(alb.Tracks) = %d, want 4", len(alb.Tracks))
	}

	wantT1 := []domain.ArtistRef{{ID: "UC3V5kzHK2r4rbbXlf4OpFmw", Name: "Kavinsky"}}
	if !slices.Equal(alb.Tracks[0].Artists, wantT1) {
		t.Errorf("track 1 artists = %+v, want %+v", alb.Tracks[0].Artists, wantT1)
	}
	alb.Tracks[0].Artists[0].Name = "Mutated"
	if alb.Artists[0].Name != "Kavinsky" {
		t.Errorf("mutating track 1 artists mutated album artists: %+v", alb.Artists)
	}

	wantT2 := []domain.ArtistRef{
		{ID: "UC3V5kzHK2r4rbbXlf4OpFmw", Name: "Kavinsky"},
		{ID: "UCfeat", Name: "The Weeknd"},
	}
	if !slices.Equal(alb.Tracks[1].Artists, wantT2) {
		t.Errorf("track 2 artists = %+v, want %+v", alb.Tracks[1].Artists, wantT2)
	}

	wantT3 := []domain.ArtistRef{{Name: "Guest Artist"}}
	if !slices.Equal(alb.Tracks[2].Artists, wantT3) {
		t.Errorf("track 3 artists = %+v, want %+v", alb.Tracks[2].Artists, wantT3)
	}

	wantT4 := []domain.ArtistRef{{ID: "UCband", Name: "100 Plays"}}
	if !slices.Equal(alb.Tracks[3].Artists, wantT4) {
		t.Errorf("track 4 artists = %+v, want %+v", alb.Tracks[3].Artists, wantT4)
	}
}

func TestClientAlbumParsesSingleArtistAlbumWithoutPlayCountArtist(t *testing.T) {
	const albumJSON = `{
		"contents": {
			"twoColumnBrowseResultsRenderer": {
				"tabs": [{
					"tabRenderer": {
						"content": {
							"sectionListRenderer": {
								"contents": [{
									"musicResponsiveHeaderRenderer": {
										"title": {"runs": [{"text": "Nightcall"}]},
										"straplineTextOne": {
											"runs": [{
												"text": "Kavinsky",
												"navigationEndpoint": {
													"browseEndpoint": {
														"browseId": "UC3V5kzHK2r4rbbXlf4OpFmw",
														"browseEndpointContextSupportedConfigs": {
															"browseEndpointContextMusicConfig": {"pageType": "MUSIC_PAGE_TYPE_ARTIST"}
														}
													}
												}
											}]
										},
										"subtitle": {"runs": [{"text": "Album"}, {"text": " • "}, {"text": "2010"}]}
									}
								}]
							}
						}
					}
				}],
				"secondaryContents": {
					"sectionListRenderer": {
						"contents": [{
							"musicShelfRenderer": {
								"contents": [
									{
										"musicResponsiveListItemRenderer": {
											"flexColumns": [
												{
													"musicResponsiveListItemFlexColumnRenderer": {
														"text": {
															"runs": [{
																"text": "Nightcall",
																"navigationEndpoint": {"watchEndpoint": {"videoId": "MV_3Dpw-BRY"}}
															}]
														}
													}
												},
												{"musicResponsiveListItemFlexColumnRenderer": {}},
												{
													"musicResponsiveListItemFlexColumnRenderer": {
														"text": {"runs": [{"text": "452M plays"}]}
													}
												}
											]
										}
									},
									{
										"musicResponsiveListItemRenderer": {
											"flexColumns": [
												{
													"musicResponsiveListItemFlexColumnRenderer": {
														"text": {
															"runs": [{
																"text": "Nightcall (Remix)",
																"navigationEndpoint": {"watchEndpoint": {"videoId": "PwHslqdUopk"}}
															}]
														}
													}
												},
												{
													"musicResponsiveListItemFlexColumnRenderer": {
														"text": {
															"runs": [
																{
																	"text": "Kavinsky",
																	"navigationEndpoint": {
																		"browseEndpoint": {
																			"browseId": "UC3V5kzHK2r4rbbXlf4OpFmw",
																			"browseEndpointContextSupportedConfigs": {
																				"browseEndpointContextMusicConfig": {"pageType": "MUSIC_PAGE_TYPE_ARTIST"}
																			}
																		}
																	}
																},
																{"text": " & "},
																{
																	"text": "Angèle",
																	"navigationEndpoint": {
																		"browseEndpoint": {
																			"browseId": "UCHI8NNGr19cVtjYmmSk3atA",
																			"browseEndpointContextSupportedConfigs": {
																				"browseEndpointContextMusicConfig": {"pageType": "MUSIC_PAGE_TYPE_ARTIST"}
																			}
																		}
																	}
																}
															]
														}
													}
												},
												{
													"musicResponsiveListItemFlexColumnRenderer": {
														"text": {"runs": [{"text": "28M plays"}]}
													}
												}
											]
										}
									}
								]
							}
						}]
					}
				}
			}
		}
	}`

	c := newClientWithHTTP(&http.Client{Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
		return &http.Response{
			StatusCode: http.StatusOK,
			Header:     http.Header{"Content-Type": {"application/json"}},
			Body:       io.NopCloser(strings.NewReader(albumJSON)),
		}, nil
	})})
	defer c.Close()
	c.it.SetVisitorData("test-visitor")

	alb, err := c.Album(context.Background(), "MPREb_test")
	if err != nil {
		t.Fatalf("Album returned error: %v", err)
	}
	if alb == nil || len(alb.Tracks) != 2 {
		t.Fatalf("unexpected album response: %+v", alb)
	}

	wantT1 := []domain.ArtistRef{{ID: "UC3V5kzHK2r4rbbXlf4OpFmw", Name: "Kavinsky"}}
	if !slices.Equal(alb.Tracks[0].Artists, wantT1) {
		t.Errorf("track 1 artists = %+v, want %+v", alb.Tracks[0].Artists, wantT1)
	}

	wantT2 := []domain.ArtistRef{
		{ID: "UC3V5kzHK2r4rbbXlf4OpFmw", Name: "Kavinsky"},
		{ID: "UCHI8NNGr19cVtjYmmSk3atA", Name: "Angèle"},
	}
	if !slices.Equal(alb.Tracks[1].Artists, wantT2) {
		t.Errorf("track 2 artists = %+v, want %+v", alb.Tracks[1].Artists, wantT2)
	}
}
