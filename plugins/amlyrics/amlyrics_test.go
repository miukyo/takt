package amlyrics

import (
	"context"
	"encoding/base64"
	"fmt"
	"image"
	"math"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"time"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"takt/internal/domain"
	"takt/internal/ui/fonts"
)

func checkHygiene(t *testing.T, tt *ui.Tester) {
	t.Helper()
	if u := tt.Untracked(); len(u) > 0 {
		t.Errorf("untracked reads: %v", u)
	}
	if se := tt.StaticEffects(); len(se) > 0 {
		t.Errorf("static effects: %v", se)
	}
}

func makeSyncLines(n int, prefix string, startMs, stepMs, durMs int64) []Line {
	lines := make([]Line, n)
	for i := range lines {
		st := startMs + int64(i)*stepMs
		lines[i] = Line{Text: fmt.Sprintf("%s %d", prefix, i), StartMs: st, EndMs: st + durMs}
	}
	return lines
}

func makeState(videoID string, src *SourceResult, activeIdx int) *ui.Signal[State] {
	return ui.NewSignalFunc(State{VideoID: videoID, Sources: []*SourceResult{src}, ActiveIndex: activeIdx}, nil)
}

func newTestFetcher(srv *httptest.Server, ttl time.Duration) *Fetcher {
	return NewFetcher(FetcherConfig{
		HTTPClient: srv.Client(), LRCRedBase: srv.URL, BetterLyricsBase: srv.URL,
		BiniLyricsBase: srv.URL, UnisonBase: srv.URL, SimpMusicBase: srv.URL,
		KPoeBases: []string{srv.URL}, LRCLIBBase: srv.URL, KuGouSearchBase: srv.URL,
		KuGouLyricsBase: srv.URL, MegalobizBase: srv.URL, GeniusBase: srv.URL, CacheTTL: ttl,
	})
}

func mountLyrics(w, h float32, bg s.Color, hasBG bool, testerOpts *ui.TesterOptions, opts ViewOptions) *ui.Tester {
	view := func() {
		st := []s.Attr{s.Width(w), s.Height(h)}
		if hasBG {
			st = append(st, s.Background(bg))
		}
		ui.Box().Style(st...).Children(func() { View(opts) })
	}
	var tt *ui.Tester
	if testerOpts != nil {
		tt = ui.NewTesterWith(view, w, h, *testerOpts)
	} else {
		tt = ui.NewTester(view, w, h)
	}
	return tt
}

func sumRect(im *image.RGBA, r ui.Rect, maxW, maxH int) int {
	x0, y0 := max(int(r.X), 0), max(int(r.Y), 0)
	x1, y1 := min(int(r.X+r.W), maxW), min(int(r.Y+r.H), maxH)
	total := 0
	for y := y0; y < y1; y++ {
		for x := x0; x < x1; x++ {
			px := im.RGBAAt(x, y)
			total += int(px.R) + int(px.G) + int(px.B)
		}
	}
	return total
}

func diffRect(a, b *image.RGBA, r ui.Rect, maxW, maxH, step int) int {
	x0, y0 := max(int(r.X), 0), max(int(r.Y), 0)
	x1, y1 := min(int(r.X+r.W), maxW), min(int(r.Y+r.H), maxH)
	diff := 0
	for y := y0; y < y1; y += step {
		for x := x0; x < x1; x += step {
			if a.RGBAAt(x, y) != b.RGBAAt(x, y) {
				diff++
			}
		}
	}
	return diff
}

func advanceFrames(tt *ui.Tester, n int, dt time.Duration) {
	for range n {
		tt.Advance(dt)
	}
}

func renderShineSprite(pad float32, x, y, scale, glow float32) (*image.RGBA, float32) {
	var wordW float32
	tt := ui.NewTester(func() {
		ui.Box().Style(s.Width(240), s.Height(100), s.Background(s.RGB(0, 0, 0))).Draw(func(p *ui.Painter, r ui.Rect) {
			l := p.ShapeText("Shine", s.Of(s.FontSize(28), s.FontWeight(s.Bold)), 0)
			wordW = l.Width
			cw, ch := int(math.Ceil(float64(l.Width+pad*2))), int(math.Ceil(float64(l.Height+pad*2)))
			cv := ui.NewCanvas(cw, ch)
			cv.Draw(p, func(cp *ui.Painter) { cp.Text(l, pad, pad, s.RGBA(255, 255, 255, 255)) })
			cell := glyphSpriteCell{sw: float32(cw), sh: float32(ch), padPx: pad, contentW: l.Width, contentH: l.Height, texScale: 1}
			PaintGlyphSprite(p, cv.Bitmap(), r, cell, x, y, scale, l.Width*0.55, 12, false, s.RGBA(255, 255, 255, 1), s.RGBA(255, 255, 255, 0.35), glow)
		})
	}, 240, 100)
	tt.Advance(16 * time.Millisecond)
	return tt.Image(), wordW
}

func TestParseTTMLSyllablesBGAndDuet(t *testing.T) {
	raw := `<?xml version="1.0" encoding="UTF-8"?>
<tt xmlns="http://www.w3.org/ns/ttml" xmlns:ttm="http://www.w3.org/ns/ttml#metadata" xmlns:itunes="http://music.apple.com/lyric-ttml-internal" xml:lang="en">
  <head><metadata>
    <ttm:agent xml:id="v1" type="person"/><ttm:agent xml:id="v2" type="person"/>
    <iTunesMetadata xmlns="http://music.apple.com/lyric-ttml-internal">
      <songwriters><songwriter>Ada Writer</songwriter></songwriters>
      <translations><translation><text for="L1">Bonjour monde</text></translation></translations>
    </iTunesMetadata>
  </metadata></head>
  <body>
    <div><p begin="00:01.000" end="00:04.000" ttm:agent="v1" itunes:key="L1"><span begin="00:01.000" end="00:01.500">Hel</span><span begin="00:01.500" end="00:02.000">lo</span> <span begin="00:02.100" end="00:03.000">world</span><span ttm:role="x-bg">(<span begin="00:02.500" end="00:03.800">oh yeah</span>)</span></p></div>
    <div><p begin="00:12.000" end="00:15.000" ttm:agent="v2" itunes:key="L2"><span begin="00:12.000" end="00:14.000">Answer</span></p></div>
  </body>
</tt>`
	res, err := ParseTTML(raw)
	if err != nil || !res.IsWordSynced || len(res.Lines) != 2 {
		t.Fatalf("ParseTTML = (%+v, %v)", res, err)
	}
	if len(res.Songwriters) != 1 || res.Songwriters[0] != "Ada Writer" {
		t.Fatalf("Songwriters = %v", res.Songwriters)
	}
	l0, l1 := res.Lines[0], res.Lines[1]
	if l0.Text != "Hello world" || len(l0.Syllables) != 3 || !l0.Syllables[0].Part || l0.BackgroundText != "oh yeah" || l0.Translation != "Bonjour monde" {
		t.Fatalf("unexpected l0: %+v", l0)
	}
	if !l1.ParagraphBreak || !l1.OppositeTurn {
		t.Fatalf("unexpected l1 flags: %+v", l1)
	}
}

func TestParseLrcRedKPoeAndLRC(t *testing.T) {
	lrcRed := []byte(`{"songwriters":["Writer A"],"lyrics":{"sync":"word","lines":[{"text":"Shine bright","begin":1.0,"end":3.0,"voice":"a","words":[[{"text":"Shine","begin":1.0,"end":1.8}],[{"text":"bright","begin":1.9,"end":3.0}]]}]}}`)
	if r1, err := ParseLrcRedJSON(lrcRed); err != nil || !r1.IsWordSynced || len(r1.Lines) != 1 || len(r1.Lines[0].Syllables) != 2 {
		t.Fatalf("ParseLrcRedJSON = (%+v, %v)", r1, err)
	}
	kpoe := []byte(`{"type":"Word","metadata":{"source":"LyricsPlus","songWriters":["K Author"]},"lyrics":[{"time":1000,"duration":2000,"text":"Stay here","syllabus":[{"time":1000,"duration":900,"text":"Stay ","isPartOfWord":false},{"time":1900,"duration":1100,"text":"here","isPartOfWord":false}]}]}`)
	if r2, err := ParseKPoeJSON(kpoe); err != nil || !r2.IsWordSynced || len(r2.Lines) != 1 || r2.Lines[0].Text != "Stay here" {
		t.Fatalf("ParseKPoeJSON = (%+v, %v)", r2, err)
	}
	if lrc := ParseLRC("[00:02.50]Line A\n[00:06.00][00:10.00]Line B"); len(lrc) != 3 || lrc[0].StartMs != 2500 || lrc[1].StartMs != 6000 || lrc[2].StartMs != 10000 {
		t.Fatalf("ParseLRC = %+v", lrc)
	}
	kpoePart := []byte(`{"type":"Word","metadata":{"source":"LyricsPlus"},"lyrics":[{"time":1000,"duration":2000,"text":"","syllabus":[{"time":1000,"duration":400,"text":"Hel","part":true},{"time":1400,"duration":400,"text":"lo","part":false},{"time":1800,"duration":1200,"text":"world","part":false}]}]}`)
	if r3, err := ParseKPoeJSON(kpoePart); err != nil || len(r3.Lines) != 1 || r3.Lines[0].Text != "Hello world" {
		t.Fatalf("ParseKPoeJSON part spacing = (%+v, %v)", r3, err)
	}
	ttmlSpace := `<?xml version="1.0" encoding="UTF-8"?><tt xmlns="http://www.w3.org/ns/ttml"><body><div><p begin="00:01.000" end="00:03.000"><span begin="00:01.000" end="00:01.500">One</span>, <span begin="00:01.600" end="00:02.000">two</span><span begin="00:02.100" end="00:02.800"> three</span></p></div></body></tt>`
	if r4, err := ParseTTML(ttmlSpace); err != nil || len(r4.Lines) != 1 || r4.Lines[0].Text != "One two three" {
		t.Fatalf("ParseTTML spacing = (%+v, %v)", r4, err)
	}
}

func TestMotionAndInstrumentalGaps(t *testing.T) {
	if SampleSpring(1, 0, 0, 5, 4) != 1 {
		t.Fatal("SampleSpring(t=0) != 1")
	}
	if !IsEmphasisEligible("Shine", 1800) || IsEmphasisEligible("LongerWord", 1800) || IsEmphasisEligible("漢字", 1800) {
		t.Fatal("IsEmphasisEligible mismatch")
	}
	if sc, glow := EmphasisEnvelope(0.8, 1.8); sc <= 1.0 || glow <= 0 {
		t.Fatalf("EmphasisEnvelope = (%v, %v)", sc, glow)
	}
	gaps := FindInstrumentalGaps([]Line{{Text: "Intro later", StartMs: 9000, EndMs: 12000}, {Text: "After break", StartMs: 21000, EndMs: 24000}})
	if len(gaps) != 2 || gaps[0].InsertBeforeIndex != 0 || gaps[1].InsertBeforeIndex != 1 {
		t.Fatalf("FindInstrumentalGaps = %+v", gaps)
	}
	if vis, layerA, scales, alphas := InstrumentalDotState(2500, 9000, false); !vis || layerA <= 0 || scales[0] <= 0 || alphas[0] <= 0 {
		t.Fatalf("InstrumentalDotState unexpected: vis=%v layerA=%v scales=%v alphas=%v", vis, layerA, scales, alphas)
	}
}

func TestFetcherPriorityOrderAndProviders(t *testing.T) {
	t.Run("priority_and_cache", func(t *testing.T) {
		lrcRedHits := 0
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			switch {
			case strings.HasPrefix(r.URL.Path, "/match.json"):
				lrcRedHits++
				_, _ = w.Write([]byte(`{"hits":[{"isrc":"US1234567890"}]}`))
			case strings.HasPrefix(r.URL.Path, "/s/US1234567890.song.json"):
				_, _ = w.Write([]byte(`{"lyrics":{"sync":"word","lines":[{"text":"Word line","begin":1,"end":3,"words":[[{"text":"Word","begin":1,"end":2}],[{"text":"line","begin":2,"end":3}]]}]}}`))
			case strings.HasPrefix(r.URL.Path, "/api/search"):
				_, _ = w.Write([]byte(`[{"syncedLyrics":"[00:01.00]LRCLIB line"}]`))
			default:
				http.NotFound(w, r)
			}
		}))
		defer srv.Close()

		f := newTestFetcher(srv, time.Minute)
		q := TrackQuery{VideoID: "vid1", Title: "Song (Official Video)", Artist: "Artist - Topic", DurationMs: 180000}
		st := f.Fetch(context.Background(), q, func(context.Context) (domain.LyricsData, error) {
			return domain.LyricsData{VideoID: "vid1", Source: "YouTube Music", Plain: "Plain fallback"}, nil
		})
		if len(st.Sources) < 3 || st.Active().Provider != "lrc.red" || !st.Active().IsWordSynced {
			t.Fatalf("unexpected sources/active: %+v / %+v", st.Sources, st.Active())
		}
		_ = f.Fetch(context.Background(), q, nil)
		if lrcRedHits != 1 {
			t.Fatalf("expected cache hit lrcRedHits=1, got %d", lrcRedHits)
		}
	})

	t.Run("provider_order_rerank", func(t *testing.T) {
		def := DefaultProviderOrder()
		for _, id := range def {
			if strings.Contains(strings.ToLower(id), "qq") {
				t.Fatalf("DefaultProviderOrder must not contain BetterLyrics QQ, got %v", def)
			}
		}
		if norm := NormalizeProviderOrder([]string{"lrclib", "betterlyrics qq", "unknown", "lrclib"}); norm[0] != "lrclib" || len(norm) != len(def) {
			t.Fatalf("NormalizeProviderOrder unexpected: %v", norm)
		}
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			switch r.URL.Path {
			case "/getLyrics":
				_, _ = w.Write([]byte(`{"ttml":"<tt xmlns=\"http://www.w3.org/ns/ttml\"><body><div><p begin=\"00:01.000\" end=\"00:03.000\"><span begin=\"00:01.000\" end=\"00:03.000\">Better</span></p></div></body></tt>"}`))
			case "/api/get":
				_, _ = w.Write([]byte(`{"syncedLyrics":"[00:01.00]LRCLIB line"}`))
			default:
				http.NotFound(w, r)
			}
		}))
		defer srv.Close()

		f := newTestFetcher(srv, time.Minute)
		q := TrackQuery{VideoID: "ord1", Title: "Song", Artist: "Artist", DurationMs: 180000}
		if st1 := f.Fetch(context.Background(), q, nil); st1.Active() == nil || st1.Active().Provider != "BetterLyrics" {
			t.Fatalf("default order expected BetterLyrics, got %+v", st1.Active())
		}
		f.SetProviderOrder(append([]string{"lrclib"}, slices.Clone(def)...))
		if st2 := f.Fetch(context.Background(), q, nil); st2.Active() == nil || st2.Active().Provider != "LRCLIB" {
			t.Fatalf("custom cached order expected LRCLIB, got %+v", st2.Active())
		}
	})

	t.Run("bitchord_providers_fetch_and_rank", func(t *testing.T) {
		qqRequested := false
		kugouB64 := base64.StdEncoding.EncodeToString([]byte("[00:00.00]Song\n[00:00.20]Lyrics by: X\n[00:00.40]Produced by: Y\n[00:02.00]KuGou sung"))
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			switch r.URL.Path {
			case "/getLyrics":
				w.Header().Set("Content-Type", "application/json")
				_, _ = w.Write([]byte(`{"ttml":"<tt xmlns=\"http://www.w3.org/ns/ttml\"><body><div><p begin=\"00:01.000\" end=\"00:03.000\"><span begin=\"00:01.000\" end=\"00:02.000\">Better</span> <span begin=\"00:02.000\" end=\"00:03.000\">word</span></p></div></body></tt>"}`))
			case "/qq/getLyrics":
				qqRequested = true
				w.WriteHeader(http.StatusNotFound)
			case "/v1/vidBC":
				w.Header().Set("Content-Type", "application/json")
				_, _ = w.Write([]byte(`[{"duration":181,"richSyncLyrics":"[00:01.00]<00:01.00>Simp <00:02.00>sync"}]`))
			case "/api/get":
				w.Header().Set("Content-Type", "application/json")
				_, _ = w.Write([]byte(`{"syncedLyrics":"[00:01.00]LRCLIB exact"}`))
			case "/api/v3/search/song":
				w.Header().Set("Content-Type", "application/json")
				_, _ = w.Write([]byte(`{"data":{"info":[{"hash":"abc123","duration":180}]}}`))
			case "/search":
				w.Header().Set("Content-Type", "application/json")
				_, _ = w.Write([]byte(`{"candidates":[{"id":"1","accesskey":"k"}]}`))
			case "/download":
				w.Header().Set("Content-Type", "application/json")
				_, _ = w.Write([]byte(`{"content":"` + kugouB64 + `"}`))
			case "/searchall":
				w.Header().Set("Content-Type", "text/html")
				_, _ = w.Write([]byte(`<html><body><a class="entity_name" href="/lrc/song1">Artist - Song LRC</a></body></html>`))
			case "/lrc/song1":
				w.Header().Set("Content-Type", "text/html")
				_, _ = w.Write([]byte(`<html><body><span id="lrc_1">[00:01.00]Megalobiz line</span></body></html>`))
			case "/api/search/multi", "/genius-song":
				if strings.Contains(r.Header.Get("User-Agent"), "Mozilla") {
					w.WriteHeader(http.StatusForbidden)
					return
				}
				if r.URL.Path == "/api/search/multi" {
					w.Header().Set("Content-Type", "application/json")
					_, _ = w.Write([]byte(`{"response":{"sections":[{"type":"song","hits":[{"type":"song","result":{"title":"Song","url":"http://` + r.Host + `/genius-song"}}]}]}}`))
				} else {
					w.Header().Set("Content-Type", "text/html")
					_, _ = w.Write([]byte(`<html><body><div data-lyrics-container="true">Genius line one<br/>Genius line two</div></body></html>`))
				}
			default:
				http.NotFound(w, r)
			}
		}))
		defer srv.Close()

		st := newTestFetcher(srv, 0).Fetch(context.Background(), TrackQuery{VideoID: "vidBC", Title: "Song", Artist: "Artist", DurationMs: 180000}, nil)
		if qqRequested {
			t.Fatal("BetterLyrics QQ endpoint /qq/getLyrics must not be requested")
		}
		got := make(map[string]bool)
		var kugouLines []Line
		for _, src := range st.Sources {
			got[src.Provider] = true
			if src.Provider == "KuGou" {
				kugouLines = src.Lines
			}
		}
		if got["BetterLyrics QQ"] {
			t.Fatalf("BetterLyrics QQ must not be returned: %+v", got)
		}
		for _, want := range []string{"BetterLyrics", "SimpMusic", "LRCLIB", "KuGou", "Megalobiz", "Genius"} {
			if !got[want] {
				t.Errorf("missing provider %q in %+v", want, got)
			}
		}
		if len(kugouLines) != 1 || kugouLines[0].Text != "KuGou sung" {
			t.Fatalf("expected KuGou header & credits stripped, got %+v", kugouLines)
		}
		if st.Active().Provider != "BetterLyrics" {
			t.Fatalf("expected BetterLyrics ranked first, got %q", st.Active().Provider)
		}
	})
}

func TestAmLyricsViewRenderingAndInteraction(t *testing.T) {
	stSig := ui.NewSignalFunc(State{
		VideoID: "v1",
		Sources: []*SourceResult{
			{
				Provider: "lrc.red", IsWordSynced: true, IsLineSynced: true, Songwriters: []string{"Ada Writer"},
				Lines: []Line{
					{Text: "Hello world", StartMs: 8000, EndMs: 12000, IsWordSynced: true, Translation: "Bonjour monde",
						Syllables: []Syllable{{Text: "Hello ", StartMs: 8000, EndMs: 10000}, {Text: "world", StartMs: 10000, EndMs: 12000}}},
					{Text: "Second line", StartMs: 13000, EndMs: 16000},
				},
			},
			{Provider: "LRCLIB", IsLineSynced: true, Lines: []Line{{Text: "Alt line", StartMs: 1000, EndMs: 4000}}},
		},
	}, nil)
	pos, playing := ui.NewSignal(9.0), ui.NewSignal(false)
	var seeked time.Duration
	switched := false
	tt := mountLyrics(400, 500, s.Color{}, false, nil, ViewOptions{
		State: stSig.Get, PositionSec: pos.Get, Playing: playing.Get, OnDarkBackdrop: true,
		OnSeek: func(d time.Duration) { seeked = d },
		OnSwitchSource: func() {
			switched = true
			cur := stSig.Peek()
			cur.ActiveIndex = (cur.ActiveIndex + 1) % len(cur.Sources)
			stSig.Set(cur)
		},
	})
	tt.SetDark(true)
	tt.Advance(32 * time.Millisecond)

	if !tt.HasText("Hello world") || !tt.HasText("Ada Writer") {
		t.Fatalf("expected lyrics line and songwriter, texts=%q", tt.Texts())
	}
	if err := tt.Click("Second line"); err != nil || seeked != 13*time.Second {
		t.Fatalf("click Second line: err=%v seeked=%v", err, seeked)
	}
	if err := tt.Click("Switch Lyrics Source"); err != nil {
		t.Fatalf("click Switch Lyrics Source: %v", err)
	}
	tt.Advance(32 * time.Millisecond)
	if !switched || !tt.HasText("Alt line") {
		t.Fatalf("expected switched lyrics source Alt line, texts=%q", tt.Texts())
	}
	checkHygiene(t, tt)
}

func TestBuildWordRowsSpacesAndWipeAdvances(t *testing.T) {
	var wordGap float32
	st := ui.NewTester(func() {
		ui.Box().Style(s.Width(400), s.Height(100)).Draw(func(p *ui.Painter, _ ui.Rect) {
			rows, _ := buildWordRows(p, []Syllable{
				{Text: "Hello", StartMs: 0, EndMs: 1000},
				{Text: "world", StartMs: 1000, EndMs: 2000},
			}, s.Of(s.FontSize(30), s.FontWeight(s.Bold), s.LineHeight(1.22)), 30, 360)
			if len(rows) == 1 && len(rows[0].items) == 2 {
				wordGap = rows[0].items[1].x - (rows[0].items[0].x + rows[0].items[0].w)
			}
		})
	}, 400, 100)
	_ = st.Image()
	if wordGap < 3 {
		t.Fatalf("expected visible space gap >= 3 DIP, got %v", wordGap)
	}

	stSig := makeState("wipe1", &SourceResult{
		Provider: "lrc.red", IsWordSynced: true, IsLineSynced: true,
		Lines: []Line{{Text: "IIIIIIIIII", StartMs: 0, EndMs: 1000, IsWordSynced: true, Syllables: []Syllable{{Text: "IIIIIIIIII", StartMs: 0, EndMs: 1000}}}},
	}, 0)
	pos, playing := ui.NewSignal(0.0), ui.NewSignal(true)
	tt := mountLyrics(360, 160, s.RGB(10, 10, 14), true, nil, ViewOptions{
		State: stSig.Get, PositionSec: pos.Get, Playing: playing.Get, OnDarkBackdrop: true, NoBlur: true,
	})
	tt.SetDark(true)
	b0 := sumRect(tt.Image(), ui.Rect{W: 300, H: 120}, 360, 160)
	advanceFrames(tt, 12, 50*time.Millisecond)
	if b1 := sumRect(tt.Image(), ui.Rect{W: 300, H: 120}, 360, 160); b1 <= b0 {
		t.Fatalf("expected wipe brightness to increase (b0=%d b1=%d)", b0, b1)
	}
	checkHygiene(t, tt)
}

func TestLyricClockSmoothingAndSteering(t *testing.T) {
	t0 := time.Unix(0, 0)
	var ck lyricClock
	ck.sync("smooth", 0, true)
	if ck.nowMs(t0, false) != 0 {
		t.Fatal("initial clock != 0")
	}
	ck.sync("smooth", 120, true)
	got := ck.nowMs(t0.Add(100*time.Millisecond), false)
	if got <= 100 || got >= 120 {
		t.Fatalf("small forward correction = %v, want (100,120)", got)
	}
	if next := ck.nowMs(t0.Add(116*time.Millisecond), false); next <= got || next-got > 17 {
		t.Fatalf("clock step = %v -> %v", got, next)
	}

	t100 := time.Unix(100, 0)
	var ckOut lyricClock
	ckOut.sync("track", 1000, true)
	_ = ckOut.nowMs(t100, false)
	ckOut.sync("track", 1700, true)
	if out := ckOut.nowMs(t100.Add(100*time.Millisecond), false); out > 1130 {
		t.Fatalf("single outlier jumped clock to %v", out)
	}

	var ckDrift lyricClock
	ckDrift.sync("track2", 1000, true)
	_ = ckDrift.nowMs(t100, false)
	ckDrift.sync("track2", 1250, true)
	if drift := ckDrift.nowMs(t100.Add(100*time.Millisecond), false); drift <= 1100 || drift >= 1200 {
		t.Fatalf("drift steering = %v, want (1100,1200)", drift)
	}

	var ckLag lyricClock
	ckLag.sync("track3", 1000, true)
	_ = ckLag.nowMs(t100, false)
	ckLag.sync("track3", 1550, true)
	_ = ckLag.nowMs(t100.Add(100*time.Millisecond), false)
	ckLag.sync("track3", 1600, true)
	p1, p2 := ckLag.nowMs(t100.Add(150*time.Millisecond), false), ckLag.nowMs(t100.Add(166*time.Millisecond), false)
	if p2-p1 >= 400 {
		t.Fatalf("clock teleported across confirmed forward lag: p1=%v p2=%v", p1, p2)
	}
	if pSettled := ckLag.nowMs(t100.Add(450*time.Millisecond), false); pSettled < 1850 || pSettled > 1950 {
		t.Fatalf("glide convergence = %v, want [1850,1950]", pSettled)
	}
}

func TestWordRowsWrapAndThemeFont(t *testing.T) {
	text := strings.Repeat("这是一段很长的歌词没有空格需要自动换行显示", 3)
	var syls []Syllable
	for _, r := range text {
		syls = append(syls, Syllable{Text: string(r), StartMs: 0, EndMs: 1000, Part: true})
	}
	ln := Line{Text: text, IsWordSynced: true, Syllables: syls}
	st := s.Of(s.FontSize(30), s.FontWeight(s.Bold), s.LineHeight(1.22))
	rows, leadH := layoutWordRows(syls, st, 30, 176)
	if len(rows) < 3 {
		t.Fatalf("expected >= 3 CJK wrapped rows, got %d", len(rows))
	}
	for i, row := range rows {
		if row.width > 176.5 {
			t.Fatalf("row %d overflows: %v", i, row.width)
		}
	}
	var cache lineLayoutCache
	cache.ensure(nil, ln, 200, 30, 12, 7, 0, "")
	if math.Abs(float64(cache.totalH-measureLineStatic(ln, 200, 30, 12, 7, false, ""))) > 0.01 || math.Abs(float64(cache.leadH-leadH)) > 0.01 {
		t.Fatalf("layout cache mismatch: totalH=%v leadH=%v", cache.totalH, cache.leadH)
	}
	if tokenRows, _ := layoutWordRows([]Syllable{{Text: "Supercalifragilisticexpialidocious", EndMs: 1000}}, st, 30, 176); len(tokenRows) < 2 {
		t.Fatalf("expected long token to wrap, got %d", len(tokenRows))
	}

	if err := fonts.Register(); err != nil {
		t.Fatal(err)
	}
	themeStyle := lyricTextStyle(fonts.Family, s.FontSize(30), s.FontWeight(s.Bold), s.LineHeight(1.22))
	if ui.ShapeText("Hello world", st, 0).Width == ui.ShapeText("Hello world", themeStyle, 0).Width {
		t.Fatal("expected theme font to change lyric width")
	}
	hs := []Syllable{{Text: "Hello ", EndMs: 500}, {Text: "world", StartMs: 500, EndMs: 1000}}
	hln := Line{Text: "Hello world", IsWordSynced: true, Syllables: hs}
	tRows, tLeadH := layoutWordRows(hs, themeStyle, 30, 176)
	var tc lineLayoutCache
	tc.ensure(nil, hln, 200, 30, 12, 7, 0, fonts.Family)
	if tc.font != fonts.Family || tc.leadH != tLeadH || len(tc.leadRows) != len(tRows) {
		t.Fatalf("theme cache mismatch: %+v", tc)
	}
	if math.Abs(float64(tc.totalH-measureLineStatic(hln, 200, 30, 12, 7, false, fonts.Family))) > 0.01 {
		t.Fatalf("theme cache height mismatch")
	}
	tc.ensure(nil, hln, 200, 30, 12, 7, 0, "")
	if tc.font != "" {
		t.Fatalf("cache did not invalidate on font change: %q", tc.font)
	}
}

func TestParagraphBreaksMultiFocusDotsAndSignals(t *testing.T) {
	wantBreaks := []bool{false, false, true, true, true}
	if lines := ParseLRC("[00:01.00]first\n[00:02.00]second\n\n[00:04.00]third\n[00:05.00]\n[00:06.00]fourth\n\n\n[00:08.00]fifth\n"); len(lines) != 5 {
		t.Fatalf("ParseLRC len = %d", len(lines))
	} else {
		for i, want := range wantBreaks {
			if lines[i].ParagraphBreak != want {
				t.Fatalf("LRC line %d ParagraphBreak=%v want %v", i, lines[i].ParagraphBreak, want)
			}
		}
	}
	src := FromPlainText("test", "\n\nfirst\nsecond\n\nthird\n\n\nfourth\n\n")
	if src == nil || len(src.Lines) != 4 || src.PlainText != "first\nsecond\n\nthird\n\n\nfourth" {
		t.Fatalf("FromPlainText = %+v", src)
	}
	for i, want := range []bool{false, false, true, true} {
		if src.Lines[i].ParagraphBreak != want {
			t.Fatalf("plain line %d ParagraphBreak=%v", i, src.Lines[i].ParagraphBreak)
		}
	}

	mLines := []Line{
		{Text: "Main sustained", StartMs: 10000, EndMs: 18000},
		{Text: "Sub overlapping", StartMs: 12000, EndMs: 15000},
		{Text: "Echo lead", StartMs: 20000, EndMs: 22000, BackgroundStartMs: 21500, BackgroundEndMs: 25000},
		{Text: "Next verse", StartMs: 23000, EndMs: 27000},
	}
	if a := findActiveLines(mLines, 13000, true); a.primary != 1 || !a.isActive(0) || !a.isActive(1) {
		t.Fatalf("at 13s: %+v", a)
	}
	if a := findActiveLines(mLines, 16000, true); !a.isActive(0) || !a.isActive(1) {
		t.Fatalf("at 16s: %+v", a)
	}
	if a := findActiveLines(mLines, 18500, true); a.isActive(0) || !a.isActive(1) {
		t.Fatalf("at 18.5s: %+v", a)
	}
	if a := findActiveLines(mLines, 24000, true); a.primary != 3 || !a.isActive(2) || !a.isActive(3) {
		t.Fatalf("at 24s: %+v", a)
	}

	_, _, prevSc, _ := InstrumentalDotState(1200, 10000, false)
	for ms := 1250.0; ms <= 7000.0; ms += 50.0 {
		vis, _, sc, _ := InstrumentalDotState(ms, 10000, false)
		if !vis || math.Abs(float64(sc[0]-prevSc[0])) > 0.03 {
			t.Fatalf("dot scale issue at %.0fms: vis=%v prev=%.4f cur=%.4f", ms, vis, prevSc[0], sc[0])
		}
		prevSc = sc
	}
	dotTT := ui.NewTester(func() {
		ui.Box().Style(s.Width(100), s.Height(40), s.Background(s.RGB(10, 10, 14))).Draw(func(p *ui.Painter, _ ui.Rect) {
			PaintInstrumentalDots(p, ui.Rect{W: 80, H: 40}, 18, 20, 18, [3]float32{5.2, 5.2, 5.2}, [3]float32{1, 0.5, 0.25}, s.RGB(255, 255, 255))
		})
	}, 100, 40)
	im := dotTT.Image()
	if d0, d2, gap := im.RGBAAt(18, 20), im.RGBAAt(54, 20), im.RGBAAt(27, 20); d0.R < 220 || d2.R >= d0.R || d2.R < 40 || gap.R > 30 {
		t.Fatalf("unexpected SDF dots: d0=%v d2=%v gap=%v", d0, d2, gap)
	}

	bLines := []Line{{StartMs: 1000, EndMs: 4000}, {StartMs: 4080, EndMs: 8000}, {StartMs: 12000, EndMs: 15000}}
	if nextBoundaryDelay(bLines, 10000, false) != 250*time.Millisecond || nextBoundaryDelay(bLines, 16000, false) != 250*time.Millisecond {
		t.Fatal("far/past boundary delay != 250ms")
	}
	if d := nextBoundaryDelay(bLines, 11900, false); d < 16*time.Millisecond || d > 120*time.Millisecond {
		t.Fatalf("near boundary delay = %v", d)
	}
	sigs := []*ui.Signal[uint8]{ui.NewSignal(uint8(0)), ui.NewSignal(uint8(1)), ui.NewSignal(uint8(2)), ui.NewSignal(uint8(2)), ui.NewSignal(uint8(2))}
	if ch := syncLineTiersSlice(sigs, true, activeState{primary: 0, indices: []int{0}}, activeState{primary: 1, indices: []int{1}}); ch != 3 ||
		sigs[0].Peek() != 1 || sigs[1].Peek() != 0 || sigs[2].Peek() != 1 || sigs[3].Peek() != 2 || sigs[4].Peek() != 2 {
		t.Fatalf("syncLineTiersSlice changed=%d tiers=%d,%d,%d,%d,%d", ch, sigs[0].Peek(), sigs[1].Peek(), sigs[2].Peek(), sigs[3].Peek(), sigs[4].Peek())
	}
}

func TestSyllableGluingBitChordAndKuGouParsers(t *testing.T) {
	kpoeWS := []byte(`{"type":"Word","metadata":{"source":"LyricsPlus"},"lyrics":[{"time":1000,"duration":2000,"element":["opposite"],"syllabus":[{"time":1000,"duration":200,"text":"eve"},{"time":1200,"duration":200,"text":"ry"},{"time":1400,"duration":200,"text":"thi"},{"time":1600,"duration":200,"text":"ng "},{"time":1800,"duration":400,"text":"now"}]}]}`)
	rWS, err := ParseKPoeJSON(kpoeWS)
	if err != nil || len(rWS.Lines) != 1 || rWS.Lines[0].Text != "everything now" || !rWS.Lines[0].OppositeTurn || !rWS.Lines[0].Syllables[0].Part || rWS.Lines[0].Syllables[3].Part {
		t.Fatalf("ParseKPoeJSON whitespace = (%+v, %v)", rWS, err)
	}
	kpoeRef := []byte(`{"type":"Word","lyrics":[{"time":1000,"duration":2000,"text":"everything shines","syllabus":[{"time":1000,"duration":200,"text":"eve"},{"time":1200,"duration":200,"text":"ry"},{"time":1400,"duration":200,"text":"thi"},{"time":1600,"duration":200,"text":"ng"},{"time":1800,"duration":400,"text":"shines"}]}]}`)
	if rRef, err := ParseKPoeJSON(kpoeRef); err != nil || len(rRef.Lines) != 1 || rRef.Lines[0].Text != "everything shines" {
		t.Fatalf("ParseKPoeJSON ref = (%+v, %v)", rRef, err)
	}
	ttmlSkip := `<?xml version="1.0" encoding="UTF-8"?><tt xmlns="http://www.w3.org/ns/ttml" xmlns:ttm="http://www.w3.org/ns/ttml#metadata"><body><div><p begin="00:01.000" end="00:04.000"><span begin="00:01.000" end="00:04.000"><span begin="00:01.000" end="00:01.500">Hel</span><span begin="00:01.500" end="00:02.000">lo</span></span><span ttm:role="x-translation">Hola</span><span ttm:role="x-roman">He-lo</span></p></div></body></tt>`
	if rTTML, err := ParseTTML(ttmlSkip); err != nil || len(rTTML.Lines) != 1 || rTTML.Lines[0].Text != "Hello" {
		t.Fatalf("ParseTTML skip roles = (%+v, %v)", rTTML, err)
	}
	if elrc := ParseEnhancedLRC("SimpMusic", "[00:19.58]<00:19.584><00:19.584>eve<00:19.822><00:19.822>ry<00:20.000>thi<00:20.200>ng <00:20.400>fi<00:20.600>ne &amp; good"); elrc == nil || !elrc.IsWordSynced || len(elrc.Lines) != 1 || elrc.Lines[0].Text != "everything fine & good" {
		t.Fatalf("ParseEnhancedLRC = %+v", elrc)
	}
	if !IsInstrumentalNotice("纯音乐，请欣赏") || IsInstrumentalNotice("Real lyric 1\nReal lyric 2\nReal lyric 3\nReal lyric 4") {
		t.Fatal("IsInstrumentalNotice mismatch")
	}
	if stripped := StripKuGouCredits([]Line{{Text: "作词 : Test"}, {Text: "Composed by: Ada"}, {Text: "First sung line"}}); len(stripped) != 1 || stripped[0].Text != "First sung line" {
		t.Fatalf("StripKuGouCredits = %+v", stripped)
	}

	cases := []struct {
		name string
		in   []Line
		want int
		head string
	}{
		{"en_credits", []Line{{Text: "Midnight Echoes"}, {Text: "Lyrics by: Ada Writer", StartMs: 200}, {Text: "Produced by: Ben", StartMs: 400}, {Text: "Mixed by: Carl", StartMs: 600}, {Text: "First sung line", StartMs: 3000}}, 1, "First sung line"},
		{"zh_credits", []Line{{Text: "Sky Band - Midnight Echoes"}, {Text: "作词：张三", StartMs: 200}, {Text: "作曲：李四", StartMs: 400}, {Text: "编曲：王五", StartMs: 600}, {Text: "Real line", StartMs: 4000}}, 1, "Real line"},
		{"title_0ms", []Line{{Text: "Midnight Echoes"}, {Text: "Walking through the neon rain", StartMs: 2500}}, 1, "Walking through the neon rain"},
		{"title_8s_keep", []Line{{Text: "Midnight Echoes", StartMs: 8000}, {Text: "Second sung line", StartMs: 12000}}, 2, "Midnight Echoes"},
	}
	for _, tc := range cases {
		got := StripKuGouMetadata(tc.in, "Midnight Echoes", "Sky Band")
		if len(got) != tc.want || got[0].Text != tc.head {
			t.Fatalf("%s: got %+v", tc.name, got)
		}
	}
}

func TestMountedLyricsScrollPaddingBlurAndResize(t *testing.T) {
	t.Run("active_line_position", func(t *testing.T) {
		lines := makeSyncLines(10, "Mounted line", 0, 1000, 1000)
		for _, tc := range []struct {
			name string
			idx  int
			pos  float64
		}{{"first", 0, 0.5}, {"last", 9, 9.5}} {
			st := makeState("mounted-scroll", &SourceResult{Provider: "test", IsLineSynced: true, Lines: lines}, tc.idx)
			tt := mountLyrics(360, 600, s.Color{}, false, &ui.TesterOptions{ReduceMotion: true}, ViewOptions{
				State: st.Get, PositionSec: func() float64 { return tc.pos }, Playing: func() bool { return false }, NoBlur: true,
			})
			advanceFrames(tt, 4, time.Millisecond)
			active, ok := tt.Find(fmt.Sprintf("Mounted line %d", tc.idx))
			if !ok {
				t.Fatalf("active line %d missing", tc.idx)
			}
			if cy := active.Center().Y; (tc.idx == 0 && cy > 150) || (tc.idx == 9 && cy < 450) {
				t.Fatalf("%s active center Y=%.1f out of bounds", tc.name, cy)
			}
		}
	})

	t.Run("manual_touch_scroll_pauses_autoscroll", func(t *testing.T) {
		st := makeState("touch-scroll", &SourceResult{Provider: "test", IsLineSynced: true, Lines: makeSyncLines(30, "Touch scroll line", 0, 1000, 1000)}, 15)
		pos := ui.NewSignal(15.5)
		tt := mountLyrics(390, 400, s.Color{}, false, nil, ViewOptions{
			State: st.Get, PositionSec: pos.Get, Playing: func() bool { return false }, Compact: true, NoBlur: true,
		})
		advanceFrames(tt, 4, 16*time.Millisecond)
		active, ok := tt.Find("Touch scroll line 15")
		if !ok {
			t.Fatal("active lyric line missing")
		}
		startY := active.Center().Y
		tt.FingerDown(ui.Point{X: active.Center().X, Y: startY})
		tt.FingerMove(ui.Point{X: active.Center().X, Y: startY - 100})
		tt.FingerUp(ui.Point{X: active.Center().X, Y: startY - 100})
		tt.Advance(1200 * time.Millisecond)

		next, ok := tt.Find("Touch scroll line 16")
		if !ok || next.Center().Y >= startY {
			t.Fatalf("touch did not scroll upward: startY=%.1f next=%+v", startY, next)
		}
		manualY := next.Center().Y
		pos.Set(16.5)
		tt.Advance(16 * time.Millisecond)
		if next2, ok := tt.Find("Touch scroll line 16"); !ok || math.Abs(float64(next2.Center().Y-manualY)) > 1 {
			t.Fatalf("auto-scroll moved during manual pause: manualY=%.1f next=%+v", manualY, next2)
		}
	})

	t.Run("side_padding", func(t *testing.T) {
		rectFor := func(pad float32) ui.Rect {
			st := makeState("side-padding", &SourceResult{Provider: "test", IsLineSynced: true, Lines: []Line{{Text: "Side padded lyric", EndMs: 1000}}}, 0)
			tt := mountLyrics(360, 500, s.Color{}, false, &ui.TesterOptions{ReduceMotion: true}, ViewOptions{
				State: st.Get, PositionSec: func() float64 { return 0.5 }, Playing: func() bool { return false }, SidePadding: pad, NoBlur: true,
			})
			advanceFrames(tt, 3, time.Millisecond)
			r, ok := tt.Find("Side padded lyric")
			if !ok {
				t.Fatal("lyric line not rendered")
			}
			return r
		}
		if d := rectFor(40).X - rectFor(0).X; d < 25 {
			t.Fatalf("side padding delta = %.1f, want >= 25", d)
		}
	})

	t.Run("blurred_mask_and_crisp_toggle", func(t *testing.T) {
		st := makeState("blur1", &SourceResult{Provider: "LRCLIB", IsLineSynced: true, Lines: makeSyncLines(28, "Lyric line number", 3000, 3000, 3000)}, 0)
		pos, playing, blurOn := ui.NewSignal(15.5), ui.NewSignal(true), ui.NewSignal(true)
		tt := mountLyrics(420, 520, s.RGB(0, 0, 0), true, nil, ViewOptions{
			State: st.Get, PositionSec: pos.Get, Playing: playing.Get, BlurEnabled: blurOn.Get, OnDarkBackdrop: true,
		})
		tt.SetDark(true)
		for range 8 {
			pos.Set(pos.Peek() + 0.1)
			tt.Advance(60 * time.Millisecond)
		}
		imgBlur := tt.Image()
		blurOn.Set(false)
		tt.Advance(400 * time.Millisecond)
		imgCrisp := tt.Image()
		diff, lit := 0, 0
		for y := 0; y < 520; y += 2 {
			for x := 0; x < 420; x += 2 {
				pb, pc := imgBlur.RGBAAt(x, y), imgCrisp.RGBAAt(x, y)
				if pb.R > 10 || pb.G > 10 || pb.B > 10 {
					lit++
				}
				if pb != pc {
					diff++
				}
			}
		}
		if lit < 100 || diff < 50 {
			t.Fatalf("expected blurred vs crisp diff (lit=%d diff=%d)", lit, diff)
		}
		checkHygiene(t, tt)
	})

	t.Run("responsive_font_size", func(t *testing.T) {
		st := makeState("resp1", &SourceResult{Provider: "test", IsLineSynced: true, Lines: []Line{
			{Text: "Hello responsive lyrics", StartMs: 1000, EndMs: 5000},
			{Text: "Second line", StartMs: 6000, EndMs: 10000},
		}}, 0)
		pos, playing := ui.NewSignal(2.0), ui.NewSignal(false)
		tt := ui.NewTester(func() {
			c := ui.Current()
			ui.Box().Style(s.Width(s.Fill), s.Height(s.Fill)).Children(func() {
				View(ViewOptions{
					State: st.Get, PositionSec: pos.Get, Playing: playing.Get, OnDarkBackdrop: true, NoBlur: true,
					FontSize: func() float32 {
						if c.Size().Get().Width >= 800 {
							return 44
						}
						return 20
					},
				})
			})
		}, 400, 400)
		tt.SetDark(true)
		tt.Advance(64 * time.Millisecond)
		small, ok := tt.Find("Hello responsive lyrics")
		if !ok {
			t.Fatal("missing small lyric")
		}
		tt.Resize(900, 700)
		tt.Advance(64 * time.Millisecond)
		large, ok := tt.Find("Hello responsive lyrics")
		if !ok || large.H <= small.H*1.35 {
			t.Fatalf("expected growth on resize: small=%.1f large=%.1f", small.H, large.H)
		}
		tt.Resize(400, 400)
		tt.Advance(64 * time.Millisecond)
		if back, ok := tt.Find("Hello responsive lyrics"); !ok || back.H >= large.H*0.75 {
			t.Fatalf("expected shrink on resize: large=%.1f back=%.1f", large.H, back.H)
		}
		checkHygiene(t, tt)
	})
}

func TestBlurredLyricsViewportCullingAndLowRestyleCost(t *testing.T) {
	for _, n := range []int{60, 20} {
		t.Run(fmt.Sprintf("%d_lines", n), func(t *testing.T) {
			st := makeState(fmt.Sprintf("cull-%d", n), &SourceResult{Provider: "test", IsLineSynced: true, Lines: makeSyncLines(n, "Lyric line", 3000, 3000, 3000)}, 0)
			pos, playing, blurOn := ui.NewSignal(6.5), ui.NewSignal(false), ui.NewSignal(true)
			tt := mountLyrics(420, 400, s.RGB(0, 0, 0), true, nil, ViewOptions{
				State: st.Get, PositionSec: pos.Get, Playing: playing.Get, BlurEnabled: blurOn.Get, OnDarkBackdrop: true,
			})
			tt.SetDark(true)
			_ = tt.Image()
			if layers := tt.Stats().Layers; layers > 14 {
				t.Fatalf("initial layers = %d > 14", layers)
			}
			beforeR, beforeL := tt.Stats().Restyled, tt.Stats().Layers
			pos.Set(9.5)
			tt.Advance(16 * time.Millisecond)
			_ = tt.Image()
			rDelta, lDelta := tt.Stats().Restyled-beforeR, tt.Stats().Layers-beforeL
			if lDelta > 14 || rDelta > 20 {
				t.Fatalf("%d lines: lDelta=%d rDelta=%d", n, lDelta, rDelta)
			}
			tt.Advance(64 * time.Millisecond)
			rect, ok := tt.Find("Lyric line 4")
			if !ok {
				t.Fatalf("missing blurred 'Lyric line 4', texts=%q", tt.Texts())
			}
			before := tt.Image()
			tt.MoveTo(rect.Center())
			tt.Advance(64 * time.Millisecond)
			if diff := diffRect(before, tt.Image(), rect, 420, 400, 2); diff < 20 {
				t.Fatalf("expected hover pixel diff >= 20, got %d", diff)
			}
			checkHygiene(t, tt)
		})
	}

	t.Run("disable_hover_no_diff", func(t *testing.T) {
		prev := DisableHover
		DisableHover = true
		defer func() { DisableHover = prev }()
		st := makeState("disable-hover", &SourceResult{Provider: "test", IsLineSynced: true, Lines: makeSyncLines(12, "Lyric line", 0, 4000, 3500)}, 0)
		pos, playing := ui.NewSignal(0.5), ui.NewSignal(false)
		tt := mountLyrics(420, 400, s.RGB(0, 0, 0), true, nil, ViewOptions{
			State: st.Get, PositionSec: pos.Get, Playing: playing.Get, OnDarkBackdrop: true,
		})
		tt.SetDark(true)
		advanceFrames(tt, 6, 16*time.Millisecond)
		rect, ok := tt.Find("Lyric line 4")
		if !ok {
			t.Fatal("missing 'Lyric line 4'")
		}
		before := tt.Image()
		tt.MoveTo(rect.Center())
		tt.Advance(64 * time.Millisecond)
		if diff := diffRect(before, tt.Image(), rect, 420, 400, 2); diff != 0 {
			t.Fatalf("expected zero hover diff when DisableHover=true, got %d", diff)
		}
	})
}

func TestBlurredLyricFadesOutWhenLeavingActiveWithoutScrollOrHover(t *testing.T) {
	st := makeState("fade-blur", &SourceResult{Provider: "test", IsLineSynced: true, Lines: makeSyncLines(12, "Lyric line", 0, 3000, 3000)}, 0)
	pos, playing := ui.NewSignal(1.5), ui.NewSignal(false)
	tt := mountLyrics(420, 600, s.RGB(0, 0, 0), true, nil, ViewOptions{
		State: st.Get, PositionSec: pos.Get, Playing: playing.Get, BlurEnabled: func() bool { return true }, OnDarkBackdrop: true,
	})
	tt.SetDark(true)
	advanceFrames(tt, 4, 16*time.Millisecond)
	line0, ok := tt.Find("Lyric line 0")
	if !ok {
		t.Fatal("missing 'Lyric line 0'")
	}
	bActive := sumRect(tt.Image(), line0, 420, 600)
	pos.Set(4.5)
	advanceFrames(tt, 28, 16*time.Millisecond)
	line0After, ok := tt.Find("Lyric line 0")
	if !ok || line0After != line0 {
		t.Fatalf("expected clamped line 0 unchanged: before=%+v after=%+v", line0, line0After)
	}
	if bInactive := sumRect(tt.Image(), line0After, 420, 600); bActive == 0 || float64(bInactive) >= float64(bActive)*0.65 {
		t.Fatalf("expected blurred line 0 fade-out: active=%d inactive=%d", bActive, bInactive)
	}
	checkHygiene(t, tt)
}

func TestStaggeredScrollMotionCurveAndMountedView(t *testing.T) {
	gapLines := []Line{
		{StartMs: 0, EndMs: 1000}, {StartMs: 1100, EndMs: 2000},
		{StartMs: 2450, EndMs: 3500}, {StartMs: 5000, EndMs: 6000},
	}
	if ScrollLeadMs(gapLines, 500) != ScrollLeadMinMs || ScrollLeadMs(gapLines, 1500) != 450 || ScrollLeadMs(gapLines, 3000) != ScrollLeadMaxMs {
		t.Fatal("unexpected ScrollLeadMs clamping")
	}
	const delta = float32(60)
	dur := float32(LyricSettleMs)
	if StaggerOffsetY(delta, dur, 0, 80) != 0 || StaggerOffsetY(delta, dur, -1, 80) != 0 {
		t.Fatal("non-positive behind offset != 0")
	}
	sample := dur * 0.30
	o := make([]float32, 8)
	for i := range o {
		o[i] = StaggerOffsetY(delta, dur, i+1, sample)
	}
	if !(o[0] > 0 && o[1] > o[0] && o[2] > o[1] && o[3] > o[2] && o[4] > o[3] && o[5] > o[4] && o[6] > o[5] && o[7] == o[6]) {
		t.Fatalf("expected monotonic stagger capped at StaggerSteps=%d: %v", StaggerSteps, o)
	}
	if StaggerOffsetY(delta, dur, StaggerSteps, StaggerSpanMs(dur)) != 0 {
		t.Fatal("settled stagger != 0")
	}

	st := makeState("stagger-view", &SourceResult{Provider: "test", IsLineSynced: true, Lines: makeSyncLines(16, "Stagger line", 0, 3000, 2500)}, 0)
	pos, playing := ui.NewSignal(15.5), ui.NewSignal(false)
	tt := mountLyrics(420, 400, s.RGB(0, 0, 0), true, nil, ViewOptions{
		State: st.Get, PositionSec: pos.Get, Playing: playing.Get, OnDarkBackdrop: true, NoBlur: true,
	})
	tt.SetDark(true)
	advanceFrames(tt, 4, 16*time.Millisecond)
	r5Rest, ok5 := tt.Find("Stagger line 5")
	r6Rest, ok6 := tt.Find("Stagger line 6")
	if !ok5 || !ok6 {
		t.Fatal("missing resting lines")
	}
	restGap := r6Rest.Y - r5Rest.Y

	pos.Set(18.5)
	tt.Advance(240 * time.Millisecond)
	r5Mid, ok5 := tt.Find("Stagger line 5")
	r6Mid, ok6 := tt.Find("Stagger line 6")
	r7Mid, ok7 := tt.Find("Stagger line 7")
	if !ok5 || !ok6 || !ok7 || r6Mid.Y-r5Mid.Y <= restGap+1.5 || r7Mid.Y-r6Mid.Y <= restGap+1.5 {
		t.Fatalf("expected staggered gaps > restGap=%.2f: prev=%.2f next=%.2f", restGap, r6Mid.Y-r5Mid.Y, r7Mid.Y-r6Mid.Y)
	}
	tt.Advance(2200 * time.Millisecond)
	r5End, _ := tt.Find("Stagger line 5")
	r6End, _ := tt.Find("Stagger line 6")
	r7End, _ := tt.Find("Stagger line 7")
	if math.Abs(float64((r6End.Y-r5End.Y)-restGap)) > 1.5 || math.Abs(float64((r7End.Y-r6End.Y)-restGap)) > 1.5 {
		t.Fatalf("expected settled gaps near %.2f: prev=%.2f next=%.2f", restGap, r6End.Y-r5End.Y, r7End.Y-r6End.Y)
	}
}

func TestLyricScrollAnimationPacingAndContinuousRetarget(t *testing.T) {
	if LyricEase(0) != 0 || LyricEase(1) != 1 {
		t.Fatal("LyricEase endpoints != 0,1")
	}
	if p25 := LyricEase(0.25); p25 <= 0 || p25 >= 0.96 {
		t.Fatalf("LyricEase(0.25) = %.4f", p25)
	}
	peak, peakIdx, trough := 0.0, 0, 2.0
	for i := 1; i < 100; i++ {
		x := float64(i) / 100.0
		v := LyricEase(x)
		if v < 0 || math.Abs(v-float64(LyricEasing(float32(x)))) > 1e-6 {
			t.Fatalf("LyricEase(%.2f) = %.6f mismatch", x, v)
		}
		if v > peak {
			peak, peakIdx = v, i
		}
	}
	for i := peakIdx + 1; i < 100; i++ {
		trough = min(trough, LyricEase(float64(i)/100.0))
	}
	if !(peak > 1.04 && peak < 1.11) || trough >= 1.0 || math.Abs(LyricEase(0.95)-1.0) >= 0.005 {
		t.Fatalf("damped spring curve unexpected: peak=%.4f trough=%.4f end=%.6f", peak, trough, LyricEase(0.95))
	}

	if ScrollDurationMs(380, 60) != float32(LyricSettleMs) || ScrollDurationMs(380, 2000) != float32(LyricScrollMaxMs) {
		t.Fatal("ScrollDurationMs clamp mismatch")
	}
	if med := ScrollDurationMs(380, 280); !(med > float32(LyricSettleMs) && med < float32(LyricScrollMaxMs)) {
		t.Fatalf("medium ScrollDurationMs = %.1f", med)
	}

	prevLayer := staggerLayer{anchorIdx: 3, delta: 60, durationMs: float32(LyricSettleMs), spanMs: StaggerSpanMs(float32(LyricSettleMs))}
	const cutMs = float32(300)
	beforeCut := rowStaggerLayerOffset(prevLayer, 6, cutMs)
	curSpan := StaggerSpanMs(float32(LyricSettleMs))
	retargeted := staggerRunInfo{
		id: 2, cur: staggerLayer{anchorIdx: 4, delta: 60, durationMs: float32(LyricSettleMs), spanMs: curSpan},
		hasPrev: true, prev: prevLayer, prevElapsed: cutMs, totalSpanMs: max(curSpan, prevLayer.spanMs-cutMs),
	}
	if beforeCut <= 0 || math.Abs(float64(rowStaggerOffset(retargeted, 6, 0)-beforeCut)) > 1e-4 || rowStaggerOffset(retargeted, 6, retargeted.totalSpanMs) != 0 {
		t.Fatalf("retarget continuity failed: beforeCut=%.4f at0=%.4f", beforeCut, rowStaggerOffset(retargeted, 6, 0))
	}

	st := makeState("pace-view", &SourceResult{Provider: "test", IsLineSynced: true, Lines: makeSyncLines(16, "Pace line", 0, 3000, 2500)}, 0)
	pos, playing := ui.NewSignal(15.5), ui.NewSignal(false)
	tt := mountLyrics(420, 400, s.RGB(0, 0, 0), true, nil, ViewOptions{
		State: st.Get, PositionSec: pos.Get, Playing: playing.Get, OnDarkBackdrop: true, NoBlur: true,
	})
	tt.SetDark(true)
	advanceFrames(tt, 4, 16*time.Millisecond)
	r6Start, _ := tt.Find("Pace line 6")
	pos.Set(18.5)
	tt.Advance(304 * time.Millisecond)
	r6Early, _ := tt.Find("Pace line 6")
	tt.Advance(2200 * time.Millisecond)
	r6End, _ := tt.Find("Pace line 6")
	totalTravel, movedEarly := r6Start.Y-r6End.Y, r6Start.Y-r6Early.Y
	if frac := movedEarly / totalTravel; totalTravel <= 10 || !(frac > 0.15 && frac < 0.75) {
		t.Fatalf("scroll pacing frac=%.3f (moved=%.2f total=%.2f)", frac, movedEarly, totalTravel)
	}
}

func TestSanitizeSyllablesAndContinuousRowWavefront(t *testing.T) {
	kpoe := []byte(`{"type":"Word","metadata":{"source":"LyricsPlus"},"lyrics":[{"time":1000,"duration":2000,"syllabus":[{"time":1000,"duration":0,"text":"Hel","part":true},{"time":1200,"duration":0,"text":"lo ","part":false},{"time":1500,"duration":0,"text":"world","part":false}]}]}`)
	res, err := ParseKPoeJSON(kpoe)
	if err != nil {
		t.Fatalf("ParseKPoeJSON: %v", err)
	}
	for i, sy := range res.Lines[0].Syllables {
		if sy.EndMs <= sy.StartMs {
			t.Fatalf("syllable %d zero duration: %+v", i, sy)
		}
	}
	elrc := ParseEnhancedLRC("SimpMusic", "[00:01.00]<00:01.00>Stay <00:01.50>here\n[00:04.00]<00:04.00>Next")
	if elrc == nil || len(elrc.Lines) != 2 || elrc.Lines[0].Syllables[len(elrc.Lines[0].Syllables)-1].EndMs != 4000 {
		t.Fatalf("unexpected Enhanced LRC: %+v", elrc)
	}
	rows, _ := layoutWordRows([]Syllable{
		{Text: "Hel", StartMs: 1000, EndMs: 1020, Part: true},
		{Text: "lo ", StartMs: 1020, EndMs: 1400},
		{Text: "world", StartMs: 1600, EndMs: 2000},
	}, s.Of(s.FontSize(30), s.FontWeight(s.Bold), s.LineHeight(1.22)), 30, 400)
	if len(rows) != 1 || len(rows[0].items) != 2 || rows[0].items[0].syl.Text != "Hello" || len(rows[0].items[0].subSyls) != 2 {
		t.Fatalf("unexpected glued rows: %+v", rows)
	}
	w0, wMid, wEnd, wGap, wAfter := rowWavefrontX(rows[0], 1000), rowWavefrontX(rows[0], 1080), rowWavefrontX(rows[0], 1400), rowWavefrontX(rows[0], 1500), rowWavefrontX(rows[0], 2100)
	if !(w0 == 0 && wMid > w0 && wMid < rows[0].items[0].subSyls[0].x1) || !(wGap > wEnd && wGap < rows[0].items[1].x) || wAfter != rows[0].width {
		t.Fatalf("wavefront points invalid: w0=%.2f wMid=%.2f wEnd=%.2f wGap=%.2f wAfter=%.2f", w0, wMid, wEnd, wGap, wAfter)
	}
	prevW, maxJump := w0, rows[0].width*0.15
	for ms := 1010.0; ms <= 2050.0; ms += 10.0 {
		curW := rowWavefrontX(rows[0], ms)
		if curW < prevW || curW-prevW > maxJump {
			t.Fatalf("wavefront discontinuity at %.0fms: %.2f -> %.2f", ms, prevW, curW)
		}
		prevW = curW
	}
}

func TestSimultaneousSameTimestampParsers(t *testing.T) {
	if l := ParseLRC("[00:05.00]Singer A\n[00:05.00]Singer B\n[00:08.00]Together"); len(l) != 3 || l[0].EndMs != 8000 || l[1].EndMs != 8000 {
		t.Fatalf("ParseLRC simultaneous = %+v", l)
	}
	if sr := FromSyncedLines("test", []domain.LyricLine{{Text: "Lead", StartMs: 2000}, {Text: "Harmony", StartMs: 2000}, {Text: "Next", StartMs: 4500}}); sr == nil || len(sr.Lines) != 3 || sr.Lines[0].EndMs != 4500 || sr.Lines[1].EndMs != 4500 {
		t.Fatalf("FromSyncedLines simultaneous = %+v", sr)
	}
	if elrc := ParseEnhancedLRC("test", "[00:01.00]<00:01.00>One\n[00:01.00]<00:01.00>Two\n[00:03.50]<00:03.50>Three"); elrc == nil || len(elrc.Lines) != 3 || elrc.Lines[0].StartMs != elrc.Lines[1].StartMs || elrc.Lines[0].EndMs != elrc.Lines[1].EndMs {
		t.Fatalf("ParseEnhancedLRC simultaneous = %+v", elrc)
	}
	kpoe := []byte(`{"type":"Word","metadata":{"source":"LyricsPlus"},"lyrics":[{"time":1000,"duration":0,"syllabus":[{"time":1000,"duration":1800,"text":"Hold"}]},{"time":1000,"duration":0,"text":"Harmony"},{"time":3200,"duration":1000,"text":"After"}]}`)
	if k, err := ParseKPoeJSON(kpoe); err != nil || k.Lines[0].EndMs != 2800 || k.Lines[1].EndMs != 3200 {
		t.Fatalf("ParseKPoeJSON simultaneous = (%+v, %v)", k, err)
	}
}

func TestMultipleActiveLinesFocusBlurAndMountedGPUView(t *testing.T) {
	lines := []Line{
		{Text: "Intro", StartMs: 0, EndMs: 1500},
		{Text: "Duet top vocal", StartMs: 2000, EndMs: 7000, IsWordSynced: true, Syllables: []Syllable{{Text: "Duet ", StartMs: 2000, EndMs: 3200}, {Text: "top ", StartMs: 3200, EndMs: 4800}, {Text: "vocal", StartMs: 4800, EndMs: 7000}}},
		{Text: "Duet harmony", StartMs: 2800, EndMs: 6500, OppositeTurn: true, IsWordSynced: true, Syllables: []Syllable{{Text: "Duet ", StartMs: 2800, EndMs: 4000}, {Text: "harmony", StartMs: 4000, EndMs: 6500}}},
		{Text: "After duet", StartMs: 7500, EndMs: 9500},
	}
	act := findActiveLines(lines, 3500, true)
	if !act.isActive(1) || !act.isActive(2) || act.isActive(0) || act.isActive(3) || act.first() != 1 || FindScrollFocusIndex(lines, 3500) != 2 {
		t.Fatalf("unexpected active/focus: %+v focus=%d", act, FindScrollFocusIndex(lines, 3500))
	}
	if lineBlurTier(true, act, 1) != 0 || lineBlurTier(true, act, 2) != 0 || lineBlurTier(true, act, 0) != 1 || lineBlurTier(true, act, 3) != 1 {
		t.Fatal("unexpected blur tiers for duet")
	}
	st := makeState("multi-active-gpu", &SourceResult{Provider: "test", IsWordSynced: true, IsLineSynced: true, Lines: lines}, 0)
	pos, playing := ui.NewSignal(3.5), ui.NewSignal(true)
	tt := mountLyrics(420, 500, s.RGB(0, 0, 0), true, nil, ViewOptions{
		State: st.Get, PositionSec: pos.Get, Playing: playing.Get, OnDarkBackdrop: true,
	})
	tt.SetDark(true)
	advanceFrames(tt, 8, 16*time.Millisecond)
	rTop, okTop := tt.Find("Duet top vocal")
	rBot, okBot := tt.Find("Duet harmony")
	if !okTop || !okBot {
		t.Fatalf("missing duet lines, texts=%q", tt.Texts())
	}
	im := tt.Image()
	if sumRect(im, rTop, 420, 500) == 0 || sumRect(im, rBot, 420, 500) == 0 {
		t.Fatal("expected visible pixels for both active duet lines")
	}
	checkHygiene(t, tt)
}

func TestPaintGlyphSpriteAndWipeHalo(t *testing.T) {
	imSub, _ := renderShineSprite(4, 20.37, 24.65-1.35, 1.073, 0.7)
	lit := 0
	for y := range 100 {
		for x := range 240 {
			if px := imSub.RGBAAt(x, y); px.R > 20 || px.G > 20 || px.B > 20 {
				lit++
			}
		}
	}
	if lit < 100 {
		t.Fatalf("expected PaintGlyphSprite visible pixels, got %d", lit)
	}

	sample := func(glow float32) (sung, halo, unsung int) {
		im, wordW := renderShineSprite(spritePadDIP, 24, 30, 1.0, glow)
		midX, rightX := int(math.Floor(24+float64(wordW)*0.55)), int(math.Ceil(24+float64(wordW)+2))
		sung = sumRect(im, ui.Rect{X: 16, Y: 20, W: float32(midX - 16), H: 60}, 240, 100)
		halo = sumRect(im, ui.Rect{X: 16, Y: 20, W: 7, H: 60}, 240, 100)
		unsung = sumRect(im, ui.Rect{X: float32(rightX), Y: 20, W: 6, H: 60}, 240, 100)
		return
	}
	sung0, halo0, _ := sample(0)
	sung1, halo1, unsung1 := sample(0.68)
	if sung0 == 0 || sung1 <= sung0 || halo0 != 0 || halo1 == 0 || unsung1 != 0 {
		t.Fatalf("unexpected halo/glow sums: noGlow=(%d,%d) glow=(%d,%d,%d)", sung0, halo0, sung1, halo1, unsung1)
	}

	fallback := func(glow float32) int {
		tt := ui.NewTester(func() {
			ui.Box().Style(s.Width(240), s.Height(100), s.Background(s.RGB(0, 0, 0))).Draw(func(p *ui.Painter, _ ui.Rect) {
				l := p.ShapeText("Shine", s.Of(s.FontSize(28), s.FontWeight(s.Bold)), 0)
				PaintWipeTextAt(p, l, 24, 30, l.Width*0.55, 12, false, s.RGBA(230, 230, 230, 1), s.RGBA(230, 230, 230, 0.35), glow)
			})
		}, 240, 100)
		tt.Advance(16 * time.Millisecond)
		return sumRect(tt.Image(), ui.Rect{X: 20, Y: 20, W: 140, H: 60}, 240, 100)
	}
	if fb0, fb1 := fallback(0), fallback(0.75); fb0 == 0 || fb1 <= fb0 {
		t.Fatalf("expected fallback wipe glow to brighten text: fb0=%d fb1=%d", fb0, fb1)
	}
}

func TestScrollFocusMonotonicLatestActiveMainLine(t *testing.T) {
	assertMonotonic := func(name string, lines []Line, endMs float64) {
		t.Helper()
		prev := -1
		for ms := 0.0; ms <= endMs; ms += 25.0 {
			cur := FindScrollFocusIndex(lines, ms)
			if cur < prev {
				t.Fatalf("%s: scroll focus jumped backward at %.0fms: %d -> %d", name, ms, prev, cur)
			}
			prev = cur
		}
	}

	// 1. Overlapping main/duet lines stay monotonic and focus the latest active main line.
	duet := []Line{
		{Text: "Intro", StartMs: 0, EndMs: 1500},
		{Text: "Duet top vocal", StartMs: 2000, EndMs: 7000},
		{Text: "Duet harmony", StartMs: 2800, EndMs: 6500, OppositeTurn: true},
		{Text: "After duet", StartMs: 7500, EndMs: 9500},
	}
	assertMonotonic("duet", duet, 9500)
	if got := FindScrollFocusIndex(duet, 3500); got != 2 {
		t.Fatalf("duet focus at 3500ms = %d, want 2", got)
	}
	if got := FindScrollFocusIndex(duet, 6600); got != 2 {
		t.Fatalf("duet focus at 6600ms (after harmony ends, top still finishing) = %d, want 2", got)
	}
	if got := FindScrollFocusIndex(duet, 7600); got != 3 {
		t.Fatalf("duet focus at 7600ms = %d, want 3", got)
	}

	// 2. Lingering BackgroundEndMs echo does not hold scroll back from the next main line.
	bgEcho := []Line{
		{Text: "Lead", StartMs: 1000, EndMs: 2500, BackgroundText: "ooh", BackgroundStartMs: 2000, BackgroundEndMs: 5500},
		{Text: "Next lead", StartMs: 3200, EndMs: 5000},
	}
	assertMonotonic("bgEcho", bgEcho, 5500)
	if got := FindScrollFocusIndex(bgEcho, 2600); got != 0 {
		t.Fatalf("bgEcho focus at 2600ms = %d, want 0", got)
	}
	if got := FindScrollFocusIndex(bgEcho, 2620); got != 1 {
		t.Fatalf("bgEcho focus at 2620ms = %d, want 1", got)
	}
	if got := FindScrollFocusIndex(bgEcho, 3500); got != 1 {
		t.Fatalf("bgEcho focus at 3500ms = %d, want 1", got)
	}
	if got := FindScrollFocusIndex(bgEcho, 4500); got != 1 {
		t.Fatalf("bgEcho focus at 4500ms = %d, want 1", got)
	}

	// 3. Standalone background-only lines (explicit and parsed from TTML/KPoe).
	withBG := []Line{
		{Text: "(Intro ooh)", StartMs: 500, EndMs: 1500, IsBackground: true},
		{Text: "Main 1", StartMs: 2000, EndMs: 4000},
		{Text: "(Echo)", StartMs: 2500, EndMs: 5000, IsBackground: true},
		{Text: "Main 2", StartMs: 4500, EndMs: 6500},
	}
	if got := FindScrollFocusIndex(withBG, 300); got != 0 {
		t.Fatalf("withBG intro focus at 300ms = %d, want 0", got)
	}
	if got := FindScrollFocusIndex(withBG, 3000); got != 1 {
		t.Fatalf("withBG focus at 3000ms = %d, want 1 (skip standalone background line)", got)
	}
	if got := FindScrollFocusIndex(withBG, 4500); got != 3 {
		t.Fatalf("withBG focus at 4500ms = %d, want 3", got)
	}

	ttml := `<tt xmlns="http://www.w3.org/ns/ttml" xmlns:ttm="http://www.w3.org/ns/ttml#metadata"><body><div>` +
		`<p begin="00:01.000" end="00:03.000"><span ttm:role="x-bg" begin="00:01.000" end="00:03.000">(Ooh)</span></p>` +
		`<p begin="00:02.000" end="00:04.000">Main</p>` +
		`</div></body></tt>`
	parsedTTML, err := ParseTTML(ttml)
	if err != nil || len(parsedTTML.Lines) != 2 {
		t.Fatalf("ParseTTML bg-only = (%+v, %v)", parsedTTML, err)
	}
	if !parsedTTML.Lines[0].IsBackground || parsedTTML.Lines[1].IsBackground {
		t.Fatalf("ParseTTML IsBackground flags = [%v, %v], want [true, false]",
			parsedTTML.Lines[0].IsBackground, parsedTTML.Lines[1].IsBackground)
	}

	kpoe := []byte(`{"type":"Word","metadata":{"source":"LyricsPlus"},"lyrics":[` +
		`{"time":1000,"duration":1500,"text":"Ooh","syllabus":[{"time":1000,"duration":1500,"text":"Ooh","isBackground":true}]},` +
		`{"time":2000,"duration":2000,"text":"Main","syllabus":[{"time":2000,"duration":2000,"text":"Main"}]}` +
		`]}`)
	parsedKPoe, err := ParseKPoeJSON(kpoe)
	if err != nil || len(parsedKPoe.Lines) != 2 {
		t.Fatalf("ParseKPoeJSON bg-only = (%+v, %v)", parsedKPoe, err)
	}
	if !parsedKPoe.Lines[0].IsBackground || !parsedKPoe.Lines[0].IsWordSynced || parsedKPoe.Lines[1].IsBackground {
		t.Fatalf("ParseKPoeJSON flags = line0(bg=%v,ws=%v) line1(bg=%v)",
			parsedKPoe.Lines[0].IsBackground, parsedKPoe.Lines[0].IsWordSynced, parsedKPoe.Lines[1].IsBackground)
	}

	// 4. Simultaneous same-timestamp main lines advance directly to the latest line of the pair.
	simul := []Line{
		{Text: "First", StartMs: 1000, EndMs: 4000},
		{Text: "Simul A", StartMs: 5000, EndMs: 8000},
		{Text: "Simul B", StartMs: 5000, EndMs: 8000, OppositeTurn: true},
		{Text: "After", StartMs: 9000, EndMs: 11000},
	}
	assertMonotonic("simul", simul, 11000)
	if got := FindScrollFocusIndex(simul, 4420); got != 2 {
		t.Fatalf("simul focus at trigger 4420ms = %d, want 2", got)
	}

	// 5. Shrinking inter-line gaps (1500ms -> 100ms) never snap backward.
	shrinking := []Line{
		{Text: "Line 0", StartMs: 0, EndMs: 1000},
		{Text: "Line 1", StartMs: 2500, EndMs: 3000},
		{Text: "Line 2", StartMs: 3100, EndMs: 3600},
		{Text: "Line 3", StartMs: 3700, EndMs: 4200},
	}
	assertMonotonic("shrinking", shrinking, 4200)
}

func TestFooterStaggersWithLyrics(t *testing.T) {
	st := makeState("footer-stagger", &SourceResult{
		Provider:     "test",
		IsLineSynced: true,
		Songwriters:  []string{"Ada Writer"},
		Lines:        makeSyncLines(12, "Stagger line", 0, 3000, 2500),
	}, 0)
	pos, playing := ui.NewSignal(21.5), ui.NewSignal(false)
	tt := mountLyrics(420, 400, s.RGB(0, 0, 0), true, nil, ViewOptions{
		State: st.Get, PositionSec: pos.Get, Playing: playing.Get, OnDarkBackdrop: true, NoBlur: true,
	})
	tt.SetDark(true)
	advanceFrames(tt, 4, 16*time.Millisecond)
	lastRest, okLast := tt.Find("Stagger line 11")
	ftrRest, okFtr := tt.Find("Written by Ada Writer")
	if !okLast || !okFtr {
		t.Fatalf("missing resting last line or footer: last=%v ftr=%v texts=%q", okLast, okFtr, tt.Texts())
	}
	restGap := ftrRest.Y - lastRest.Y

	pos.Set(24.5)
	tt.Advance(360 * time.Millisecond)
	lastMid, okLast := tt.Find("Stagger line 11")
	ftrMid, okFtr := tt.Find("Written by Ada Writer")
	if !okLast || !okFtr || ftrMid.Y-lastMid.Y <= restGap+1.0 {
		t.Fatalf("expected footer stagger gap > restGap=%.2f: got %.2f (lastRest=%.2f ftrRest=%.2f lastMid=%.2f ftrMid=%.2f)",
			restGap, ftrMid.Y-lastMid.Y, lastRest.Y, ftrRest.Y, lastMid.Y, ftrMid.Y)
	}

	tt.Advance(2200 * time.Millisecond)
	lastEnd, _ := tt.Find("Stagger line 11")
	ftrEnd, _ := tt.Find("Written by Ada Writer")
	if math.Abs(float64((ftrEnd.Y-lastEnd.Y)-restGap)) > 1.5 {
		t.Fatalf("expected settled footer gap near %.2f, got %.2f", restGap, ftrEnd.Y-lastEnd.Y)
	}
	checkHygiene(t, tt)
}

func TestPrebakedAtlasBlurGlowAndZeroOffscreenLayers(t *testing.T) {
	renderAtlas := func(channelMode, glow float32) *image.RGBA {
		tt := ui.NewTester(func() {
			ui.Box().Style(s.Width(240), s.Height(100), s.Background(s.RGB(0, 0, 0))).Draw(func(p *ui.Painter, _ ui.Rect) {
				l := p.ShapeText("Shine", s.Of(s.FontSize(28), s.FontWeight(s.Bold)), 0)
				pad := spritePadDIP
				cw, ch := float32(math.Ceil(float64(l.Width+pad*2))), float32(math.Ceil(float64(l.Height+pad*2)))
				cell := glyphSpriteCell{sx: 0, sy: 0, sw: cw, sh: ch, padPx: pad, contentW: l.Width, contentH: l.Height, texScale: 1}
				cells := []glyphSpriteCell{cell}

				rawCv := ui.NewCanvas(int(cw), int(ch))
				rawCv.Draw(p, func(cp *ui.Painter) {
					cp.Text(l, pad, pad, s.RGBA(255, 255, 255, 255))
				})
				bakedCv := ui.NewCanvas(int(cw), int(ch))
				bakedCv.Draw(p, func(cp *ui.Painter) {
					BakeGlyphAtlas(cp, rawCv.Bitmap(), cells, 1)
				})
				drawBM := bakedCv.Bitmap()
				if channelMode > 0 {
					sNear := lyricBlurNearSigma / 0.955
					sFar := lyricBlurFarSigma / 0.955
					tmpH := ui.NewCanvas(int(cw), int(ch))
					tmpH.Draw(p, func(cp *ui.Painter) {
						BlurGlyphAtlas1D(cp, bakedCv.Bitmap(), cells, 1, 0, sNear, sFar, 0)
					})
					blurCv := ui.NewCanvas(int(cw), int(ch))
					blurCv.Draw(p, func(cp *ui.Painter) {
						BlurGlyphAtlas1D(cp, tmpH.Bitmap(), cells, 0, 1, sNear, sFar, 1)
					})
					drawBM = blurCv.Bitmap()
				}
				drawRect := ui.Rect{X: 16, Y: 20, W: cw, H: ch}
				data := []float32{
					cell.sx, cell.sy, cell.sw, cell.sh,
					cell.contentW, cell.contentH,
					pad, pad,
					1.0, l.Width * 0.55, 12.0, glow,
				}
				PaintAtlasSprites(p, drawBM, []ui.Rect{drawRect}, data, pad, 1, false, channelMode, s.RGBA(255, 255, 255, 1), s.RGBA(255, 255, 255, 0.35))
			})
		}, 240, 100)
		tt.Advance(16 * time.Millisecond)
		return tt.Image()
	}

	sharp0 := renderAtlas(0, 0)
	sharpGlow := renderAtlas(0, 0.7)
	nearBlur := renderAtlas(1, 0)
	farBlur := renderAtlas(2, 0)
	full := ui.Rect{X: 0, Y: 0, W: 240, H: 100}
	if d := diffRect(sharp0, sharpGlow, full, 240, 100, 2); d < 40 {
		t.Fatalf("expected prebaked glow to differ from glow=0, diff=%d", d)
	}
	if halo0, haloG := sumRect(sharp0, ui.Rect{X: 16, Y: 20, W: 7, H: 60}, 240, 100), sumRect(sharpGlow, ui.Rect{X: 16, Y: 20, W: 7, H: 60}, 240, 100); halo0 != 0 || haloG == 0 {
		t.Fatalf("expected prebaked glow halo outside core: halo0=%d haloG=%d", halo0, haloG)
	}
	if d := diffRect(sharp0, nearBlur, full, 240, 100, 2); d < 80 {
		t.Fatalf("expected near blur to differ from sharp, diff=%d", d)
	}
	if d := diffRect(nearBlur, farBlur, full, 240, 100, 2); d < 40 {
		t.Fatalf("expected far blur to differ from near blur, diff=%d", d)
	}

	// Verify 0 offscreen s.Blur layers and no idle animation spin while paused mid-word-synced line.
	lines := make([]Line, 24)
	for i := range lines {
		start := int64(i * 3000)
		lines[i] = Line{
			Text:         fmt.Sprintf("Word line %d", i),
			StartMs:      start,
			EndMs:        start + 2500,
			IsWordSynced: true,
			Syllables: []Syllable{
				{Text: "Word ", StartMs: start, EndMs: start + 800},
				{Text: "line ", StartMs: start + 800, EndMs: start + 1600},
				{Text: fmt.Sprintf("%d", i), StartMs: start + 1600, EndMs: start + 2500},
			},
		}
	}
	st := makeState("zero-layers-ws", &SourceResult{Provider: "test", IsWordSynced: true, IsLineSynced: true, Lines: lines}, 0)
	pos, playing := ui.NewSignal(1.0), ui.NewSignal(false)
	tt := mountLyrics(420, 480, s.RGB(0, 0, 0), true, nil, ViewOptions{
		State: st.Get, PositionSec: pos.Get, Playing: playing.Get, BlurEnabled: func() bool { return true }, OnDarkBackdrop: true,
	})
	tt.SetDark(true)
	_ = tt.Image()
	if layers := tt.Stats().Layers; layers != 0 {
		t.Fatalf("expected 0 offscreen blur layers initially, got %d", layers)
	}
	pos.Set(4.0)
	advanceFrames(tt, 10, 16*time.Millisecond)
	_ = tt.Image()
	if layers := tt.Stats().Layers; layers != 0 {
		t.Fatalf("expected 0 offscreen blur layers during fade-out/scroll, got %d", layers)
	}
	// After focus tween finishes settling while paused, Painting must stop.
	advanceFrames(tt, 70, 16*time.Millisecond)
	_ = tt.Image()
	beforePainted := tt.Stats().Painted
	tt.Advance(16 * time.Millisecond)
	_ = tt.Image()
	if afterPainted := tt.Stats().Painted; afterPainted != beforePainted {
		t.Fatalf("expected no repaints while paused and settled: before=%d after=%d", beforePainted, afterPainted)
	}
	checkHygiene(t, tt)
}

func TestPrewarmShadersAndGroupedWordGluing(t *testing.T) {
	PrewarmShaders()
	if wipeShader == nil || dotsShader == nil || glyphBakeShader == nil || glyphBlur1DShader == nil || lyricAtlasShader == nil {
		t.Fatal("expected all amlyrics lazy shaders compiled by PrewarmShaders")
	}

	st := s.Of(s.FontSize(28), s.FontWeight(s.Bold), s.LineHeight(1.22))
	rows, _ := layoutWordRows([]Syllable{
		{Text: "won", StartMs: 0, EndMs: 200, Part: true},
		{Text: "der", StartMs: 200, EndMs: 400, Part: true},
		{Text: "ful ", StartMs: 400, EndMs: 700},
		{Text: "世界", StartMs: 800, EndMs: 1200},
	}, st, 28, 400)
	if len(rows) != 1 || len(rows[0].items) != 2 {
		t.Fatalf("expected 1 row with 2 items (glued Latin + CJK), got %+v", rows)
	}
	glued := rows[0].items[0]
	if glued.syl.Text != "wonderful" || len(glued.subSyls) != 3 {
		t.Fatalf("unexpected glued syllable: %+v", glued)
	}
	prevX := float32(0)
	for i, sub := range glued.subSyls {
		if sub.x0 < prevX || sub.x1 < sub.x0 {
			t.Fatalf("non-monotonic subSyl[%d]: %+v (prevX=%.2f)", i, sub, prevX)
		}
		prevX = sub.x1
	}

	// Oversized single token still splits across multiple rows.
	longRows, _ := layoutWordRows([]Syllable{{Text: "Supercalifragilisticexpialidocious", EndMs: 1000}}, st, 28, 160)
	if len(longRows) < 2 {
		t.Fatalf("expected oversized token split across rows, got %d", len(longRows))
	}
}

func TestMobileLyricsDeferredMeasureAndBudgetedBaking(t *testing.T) {
	prevDefer := deferOffscreenWordMeasure
	prevAtlas := maxAtlasBakesPerFrame
	prevBlur := maxBlurBakesPerFrame
	prevMobile := isMobileLyricsOS
	t.Cleanup(func() {
		deferOffscreenWordMeasure = prevDefer
		maxAtlasBakesPerFrame = prevAtlas
		maxBlurBakesPerFrame = prevBlur
		isMobileLyricsOS = prevMobile
	})
	isMobileLyricsOS = true
	deferOffscreenWordMeasure = true
	maxAtlasBakesPerFrame = 1
	maxBlurBakesPerFrame = 1

	lines := make([]Line, 12)
	for i := range lines {
		start := int64(i * 3000)
		lines[i] = Line{
			Text:         fmt.Sprintf("Budgeted lyric line %d with words", i),
			StartMs:      start,
			EndMs:        start + 2500,
			IsWordSynced: true,
			Syllables: []Syllable{
				{Text: "Budgeted ", StartMs: start, EndMs: start + 600},
				{Text: "lyric ", StartMs: start + 600, EndMs: start + 1200},
				{Text: fmt.Sprintf("line %d ", i), StartMs: start + 1200, EndMs: start + 1900},
				{Text: "with words", StartMs: start + 1900, EndMs: start + 2500},
			},
		}
	}
	st := makeState("mobile-budget", &SourceResult{Provider: "test", IsWordSynced: true, IsLineSynced: true, Lines: lines}, 0)
	pos, playing := ui.NewSignal(0.5), ui.NewSignal(false)
	tt := mountLyrics(390, 600, s.RGB(0, 0, 0), true, nil, ViewOptions{
		State: st.Get, PositionSec: pos.Get, Playing: playing.Get, BlurEnabled: func() bool { return true }, OnDarkBackdrop: true,
	})
	tt.SetDark(true)
	advanceFrames(tt, 10, 16*time.Millisecond)
	r0, ok := tt.Find("Budgeted lyric line 0 with words")
	if !ok {
		t.Fatalf("missing line 0, texts=%q", tt.Texts())
	}
	if sumRect(tt.Image(), r0, 390, 600) == 0 {
		t.Fatal("expected visible pixels for budgeted lyric line 0")
	}
	if got := lyricRenderScale(3.0); got > 2.01 {
		t.Fatalf("expected mobile lyricRenderScale capped <= 2.0, got %.3f", got)
	}
	checkHygiene(t, tt)
}
