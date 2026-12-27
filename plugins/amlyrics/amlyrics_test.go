package amlyrics

import (
	"context"
	"encoding/base64"
	"fmt"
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

func TestParseTTMLSyllablesBGAndDuet(t *testing.T) {
	raw := `<?xml version="1.0" encoding="UTF-8"?>
<tt xmlns="http://www.w3.org/ns/ttml" xmlns:ttm="http://www.w3.org/ns/ttml#metadata" xmlns:itunes="http://music.apple.com/lyric-ttml-internal" xml:lang="en">
  <head>
    <metadata>
      <ttm:agent xml:id="v1" type="person"/>
      <ttm:agent xml:id="v2" type="person"/>
      <iTunesMetadata xmlns="http://music.apple.com/lyric-ttml-internal">
        <songwriters>
          <songwriter>Ada Writer</songwriter>
        </songwriters>
        <translations>
          <translation><text for="L1">Bonjour monde</text></translation>
        </translations>
      </iTunesMetadata>
    </metadata>
  </head>
  <body>
    <div>
      <p begin="00:01.000" end="00:04.000" ttm:agent="v1" itunes:key="L1"><span begin="00:01.000" end="00:01.500">Hel</span><span begin="00:01.500" end="00:02.000">lo</span> <span begin="00:02.100" end="00:03.000">world</span><span ttm:role="x-bg">(<span begin="00:02.500" end="00:03.800">oh yeah</span>)</span></p>
    </div>
    <div>
      <p begin="00:12.000" end="00:15.000" ttm:agent="v2" itunes:key="L2"><span begin="00:12.000" end="00:14.000">Answer</span></p>
    </div>
  </body>
</tt>`

	res, err := ParseTTML(raw)
	if err != nil {
		t.Fatalf("ParseTTML: %v", err)
	}
	if !res.IsWordSynced || len(res.Lines) != 2 {
		t.Fatalf("unexpected TTML result: wordSynced=%v lines=%d", res.IsWordSynced, len(res.Lines))
	}
	if len(res.Songwriters) != 1 || res.Songwriters[0] != "Ada Writer" {
		t.Fatalf("Songwriters = %v, want [Ada Writer]", res.Songwriters)
	}
	l0 := res.Lines[0]
	if l0.Text != "Hello world" {
		t.Fatalf("l0.Text = %q, want %q", l0.Text, "Hello world")
	}
	if len(l0.Syllables) != 3 || !l0.Syllables[0].Part {
		t.Fatalf("l0.Syllables = %+v, want 3 syllables with Part=true on first", l0.Syllables)
	}
	if l0.BackgroundText != "oh yeah" {
		t.Fatalf("l0.BackgroundText = %q, want %q", l0.BackgroundText, "oh yeah")
	}
	if l0.Translation != "Bonjour monde" {
		t.Fatalf("l0.Translation = %q, want %q", l0.Translation, "Bonjour monde")
	}
	l1 := res.Lines[1]
	if !l1.ParagraphBreak || !l1.OppositeTurn {
		t.Fatalf("l1 ParagraphBreak=%v OppositeTurn=%v, want both true", l1.ParagraphBreak, l1.OppositeTurn)
	}
}

func TestParseLrcRedKPoeAndLRC(t *testing.T) {
	lrcRed := []byte(`{
		"songwriters": ["Writer A"],
		"lyrics": {
			"sync": "word",
			"lines": [{
				"text": "Shine bright",
				"begin": 1.0,
				"end": 3.0,
				"voice": "a",
				"words": [[{"text": "Shine", "begin": 1.0, "end": 1.8}], [{"text": "bright", "begin": 1.9, "end": 3.0}]]
			}]
		}
	}`)
	r1, err := ParseLrcRedJSON(lrcRed)
	if err != nil || !r1.IsWordSynced || len(r1.Lines) != 1 || len(r1.Lines[0].Syllables) != 2 {
		t.Fatalf("ParseLrcRedJSON = (%+v, %v)", r1, err)
	}

	kpoe := []byte(`{
		"type": "Word",
		"metadata": {"source": "LyricsPlus", "songWriters": ["K Author"]},
		"lyrics": [{
			"time": 1000, "duration": 2000, "text": "Stay here",
			"syllabus": [
				{"time": 1000, "duration": 900, "text": "Stay ", "isPartOfWord": false},
				{"time": 1900, "duration": 1100, "text": "here", "isPartOfWord": false}
			]
		}]
	}`)
	r2, err := ParseKPoeJSON(kpoe)
	if err != nil || !r2.IsWordSynced || len(r2.Lines) != 1 || r2.Lines[0].Text != "Stay here" {
		t.Fatalf("ParseKPoeJSON = (%+v, %v)", r2, err)
	}

	lrc := ParseLRC("[00:02.50]Line A\n[00:06.00][00:10.00]Line B")
	if len(lrc) != 3 || lrc[0].StartMs != 2500 || lrc[1].StartMs != 6000 || lrc[2].StartMs != 10000 {
		t.Fatalf("ParseLRC = %+v", lrc)
	}

	// KPoe v2 sends "part": false without trailing spaces — spaces must be normalized.
	kpoePart := []byte(`{
		"type": "Word",
		"metadata": {"source": "LyricsPlus"},
		"lyrics": [{
			"time": 1000, "duration": 2000, "text": "",
			"syllabus": [
				{"time": 1000, "duration": 400, "text": "Hel", "part": true},
				{"time": 1400, "duration": 400, "text": "lo", "part": false},
				{"time": 1800, "duration": 1200, "text": "world", "part": false}
			]
		}]
	}`)
	r3, err := ParseKPoeJSON(kpoePart)
	if err != nil || len(r3.Lines) != 1 || r3.Lines[0].Text != "Hello world" {
		t.Fatalf("ParseKPoeJSON part spacing = (%+v, %v), want %q", r3, err, "Hello world")
	}

	// TTML with leading space inside a timed span and punctuation+space between spans.
	ttmlSpace := `<?xml version="1.0" encoding="UTF-8"?>
<tt xmlns="http://www.w3.org/ns/ttml"><body><div>
  <p begin="00:01.000" end="00:03.000"><span begin="00:01.000" end="00:01.500">One</span>, <span begin="00:01.600" end="00:02.000">two</span><span begin="00:02.100" end="00:02.800"> three</span></p>
</div></body></tt>`
	r4, err := ParseTTML(ttmlSpace)
	if err != nil || len(r4.Lines) != 1 || r4.Lines[0].Text != "One two three" {
		t.Fatalf("ParseTTML spacing = (%+v, %v), want %q", r4, err, "One two three")
	}
}

func TestMotionAndInstrumentalGaps(t *testing.T) {
	if got := SampleSpring(1, 0, 0, 5, 4); got != 1 {
		t.Fatalf("SampleSpring(t=0) = %v, want 1", got)
	}
	if rise := WordRiseOffset(1.0, 2.0); rise >= 0 || rise < -2.4 {
		t.Fatalf("WordRiseOffset = %v, expected negative lift", rise)
	}
	if !IsEmphasisEligible("Shine", 1800) || IsEmphasisEligible("LongerWord", 1800) || IsEmphasisEligible("漢字", 1800) {
		t.Fatal("IsEmphasisEligible mismatch")
	}
	sc, glow := EmphasisEnvelope(0.8, 1.8)
	if sc <= 1.0 || glow <= 0 {
		t.Fatalf("EmphasisEnvelope = (%v, %v), want scale>1 glow>0", sc, glow)
	}

	lines := []Line{
		{Text: "Intro later", StartMs: 9000, EndMs: 12000},
		{Text: "After break", StartMs: 21000, EndMs: 24000},
	}
	gaps := FindInstrumentalGaps(lines)
	if len(gaps) != 2 || gaps[0].InsertBeforeIndex != 0 || gaps[1].InsertBeforeIndex != 1 {
		t.Fatalf("FindInstrumentalGaps = %+v, want 2 gaps", gaps)
	}
	vis, layerA, scales, alphas := InstrumentalDotState(2500, 9000, false)
	if !vis || layerA <= 0 || scales[0] <= 0 || alphas[0] <= 0 {
		t.Fatalf("InstrumentalDotState unexpected: vis=%v layerA=%v scales=%v alphas=%v", vis, layerA, scales, alphas)
	}
}

func TestFetcherPriorityAndCache(t *testing.T) {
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

	f := NewFetcher(FetcherConfig{
		HTTPClient:     srv.Client(),
		LRCRedBase:     srv.URL,
		BiniLyricsBase: srv.URL,
		UnisonBase:     srv.URL,
		KPoeBases:      []string{srv.URL},
		LRCLIBBase:     srv.URL,
		CacheTTL:       time.Minute,
	})
	q := TrackQuery{VideoID: "vid1", Title: "Song (Official Video)", Artist: "Artist - Topic", DurationMs: 180000}
	st := f.Fetch(context.Background(), q, func(context.Context) (domain.LyricsData, error) {
		return domain.LyricsData{VideoID: "vid1", Source: "YouTube Music", Plain: "Plain fallback"}, nil
	})
	if len(st.Sources) < 3 {
		t.Fatalf("expected >= 3 sources, got %d (%+v)", len(st.Sources), st.Sources)
	}
	if st.Active().Provider != "lrc.red" || !st.Active().IsWordSynced {
		t.Fatalf("expected lrc.red word-synced first, got %+v", st.Active())
	}

	// Second fetch hits in-memory cache.
	_ = f.Fetch(context.Background(), q, nil)
	if lrcRedHits != 1 {
		t.Fatalf("expected cache hit with lrcRedHits=1, got %d", lrcRedHits)
	}
}

func TestAmLyricsViewRenderingAndInteraction(t *testing.T) {
	stSig := ui.NewSignalFunc(State{
		VideoID: "v1",
		Sources: []*SourceResult{
			{
				Provider:     "lrc.red",
				IsWordSynced: true,
				IsLineSynced: true,
				Songwriters:  []string{"Ada Writer"},
				Lines: []Line{
					{
						Text:         "Hello world",
						StartMs:      8000,
						EndMs:        12000,
						IsWordSynced: true,
						Translation:  "Bonjour monde",
						Syllables: []Syllable{
							{Text: "Hello ", StartMs: 8000, EndMs: 10000},
							{Text: "world", StartMs: 10000, EndMs: 12000},
						},
					},
					{
						Text:         "Second line",
						StartMs:      13000,
						EndMs:        16000,
						IsWordSynced: false,
					},
				},
			},
			{
				Provider:     "LRCLIB",
				IsLineSynced: true,
				Lines:        []Line{{Text: "Alt line", StartMs: 1000, EndMs: 4000}},
			},
		},
		ActiveIndex: 0,
	}, nil)
	pos := ui.NewSignal(9.0)
	playing := ui.NewSignal(false)
	var seeked time.Duration
	switched := false

	view := func() {
		ui.Box().Style(s.Width(400), s.Height(500)).Children(func() {
			View(ViewOptions{
				State:          stSig.Get,
				PositionSec:    pos.Get,
				Playing:        playing.Get,
				Compact:        false,
				OnDarkBackdrop: true,
				OnSeek:         func(d time.Duration) { seeked = d },
				OnSwitchSource: func() {
					switched = true
					cur := stSig.Peek()
					cur.ActiveIndex = (cur.ActiveIndex + 1) % len(cur.Sources)
					stSig.Set(cur)
				},
			})
		})
	}
	tt := ui.NewTester(view, 400, 500)
	tt.SetDark(true)
	tt.Advance(32 * time.Millisecond)

	if !tt.HasText("Hello world") || !tt.HasText("Ada Writer") {
		t.Fatalf("expected lyrics line and songwriter, texts=%q", tt.Texts())
	}
	if err := tt.Click("Second line"); err != nil {
		t.Fatalf("click Second line: %v", err)
	}
	if seeked != 13*time.Second {
		t.Fatalf("seeked = %v, want 13s", seeked)
	}
	if err := tt.Click("Switch Lyrics Source"); err != nil {
		t.Fatalf("click Switch Lyrics Source: %v", err)
	}
	tt.Advance(32 * time.Millisecond)
	if !switched || !tt.HasText("Alt line") {
		t.Fatalf("expected switched lyrics source Alt line, texts=%q", tt.Texts())
	}
	if u := tt.Untracked(); len(u) > 0 {
		t.Errorf("untracked reads: %v", u)
	}
	if se := tt.StaticEffects(); len(se) > 0 {
		t.Errorf("static effects: %v", se)
	}
}

func TestBuildWordRowsSpacesAndWipeAdvances(t *testing.T) {
	// 1. Check horizontal pixel gap between adjacent words in buildWordRows.
	var wordGap float32
	spaceView := func() {
		ui.Box().Style(s.Width(400), s.Height(100)).Draw(func(p *ui.Painter, _ ui.Rect) {
			st := s.Of(s.FontSize(30), s.FontWeight(s.Bold), s.LineHeight(1.22))
			rows, _ := buildWordRows(p, []Syllable{
				{Text: "Hello", StartMs: 0, EndMs: 1000, Part: false},
				{Text: "world", StartMs: 1000, EndMs: 2000, Part: false},
			}, st, 30, 360)
			if len(rows) == 1 && len(rows[0].items) == 2 {
				first := rows[0].items[0]
				second := rows[0].items[1]
				wordGap = second.x - (first.x + first.w)
			}
		})
	}
	st := ui.NewTester(spaceView, 400, 100)
	_ = st.Image()
	if wordGap < 3 {
		t.Fatalf("expected visible space gap >= 3 DIP between words, got %v", wordGap)
	}

	// 2. Check that playing advances the GPU word wipe across frames without stalling.
	stSig := ui.NewSignalFunc(State{
		VideoID: "wipe1",
		Sources: []*SourceResult{
			{
				Provider:     "lrc.red",
				IsWordSynced: true,
				IsLineSynced: true,
				Lines: []Line{
					{
						Text:         "IIIIIIIIII",
						StartMs:      0,
						EndMs:        1000,
						IsWordSynced: true,
						Syllables: []Syllable{
							{Text: "IIIIIIIIII", StartMs: 0, EndMs: 1000, Part: false},
						},
					},
				},
			},
		},
		ActiveIndex: 0,
	}, nil)
	pos := ui.NewSignal(0.0)
	playing := ui.NewSignal(true)
	view := func() {
		ui.Box().Style(s.Width(360), s.Height(160), s.Background(s.RGB(10, 10, 14))).Children(func() {
			View(ViewOptions{
				State:          stSig.Get,
				PositionSec:    pos.Get,
				Playing:        playing.Get,
				Compact:        false,
				OnDarkBackdrop: true,
				NoBlur:         true,
			})
		})
	}
	tt := ui.NewTester(view, 360, 160)
	tt.SetDark(true)
	sumBright := func(img *ui.Tester) int {
		im := img.Image()
		total := 0
		for y := 0; y < 120; y++ {
			for x := 0; x < 300; x++ {
				px := im.RGBAAt(x, y)
				total += int(px.R) + int(px.G) + int(px.B)
			}
		}
		return total
	}
	b0 := sumBright(tt)
	// Advance across 600ms in frames while PositionSec stays at 0 (tests real 60fps clock interpolation + AnimationFrame).
	for range 12 {
		tt.Advance(50 * time.Millisecond)
	}
	b1 := sumBright(tt)
	if b1 <= b0 {
		t.Fatalf("expected wipe brightness to increase while playing (b0=%d, b1=%d)", b0, b1)
	}
	if u := tt.Untracked(); len(u) > 0 {
		t.Errorf("untracked reads: %v", u)
	}
	if se := tt.StaticEffects(); len(se) > 0 {
		t.Errorf("static effects: %v", se)
	}
}

func TestLyricClockSmoothsSmallForwardCorrections(t *testing.T) {
	var clock lyricClock
	start := time.Unix(0, 0)

	clock.sync("smooth", 0, true)
	if got := clock.nowMs(start, false); got != 0 {
		t.Fatalf("initial clock = %v ms, want 0", got)
	}

	reportAt := start.Add(100 * time.Millisecond)
	clock.sync("smooth", 120, true)
	got := clock.nowMs(reportAt, false)
	if got <= 100 || got >= 120 {
		t.Fatalf("clock after small forward correction = %v ms, want a smoothed value between 100 and 120", got)
	}

	next := clock.nowMs(reportAt.Add(16*time.Millisecond), false)
	if next <= got || next-got > 17 {
		t.Fatalf("clock advanced from %v to %v ms across one frame; want smooth forward progress", got, next)
	}
}

func TestWordRowsWrapLongCJKAndMatchMeasurement(t *testing.T) {
	text := strings.Repeat("这是一段很长的歌词没有空格需要自动换行显示", 3)
	var syls []Syllable
	for _, r := range text {
		syls = append(syls, Syllable{Text: string(r), StartMs: 0, EndMs: 1000, Part: true})
	}
	ln := Line{Text: text, IsWordSynced: true, Syllables: syls}

	rows, leadH := layoutWordRows(syls, s.Of(s.FontSize(30), s.FontWeight(s.Bold), s.LineHeight(1.22)), 30, 176)
	if len(rows) < 3 {
		t.Fatalf("expected long CJK word-synced line to wrap to at least 3 rows, got %d", len(rows))
	}
	for i, row := range rows {
		if row.width > 176.5 {
			t.Fatalf("row %d overflows max width: width=%v max=176", i, row.width)
		}
	}

	var cache lineLayoutCache
	cache.ensure(nil, ln, 200, 30, 12, 7, false, "")
	if diff := cache.totalH - measureLineStatic(ln, 200, 30, 12, 7, false, ""); diff < -0.01 || diff > 0.01 {
		t.Fatalf("word-synced layout height %v differs from measured %v", cache.totalH, measureLineStatic(ln, 200, 30, 12, 7, false, ""))
	}
	if diff := cache.leadH - leadH; diff < -0.01 || diff > 0.01 {
		t.Fatalf("cache lead height %v differs from layout %v", cache.leadH, leadH)
	}

	longToken := []Syllable{{Text: "Supercalifragilisticexpialidocious", StartMs: 0, EndMs: 1000, Part: false}}
	tokenRows, _ := layoutWordRows(longToken, s.Of(s.FontSize(30), s.FontWeight(s.Bold), s.LineHeight(1.22)), 30, 176)
	if len(tokenRows) < 2 {
		t.Fatalf("expected long unbroken token to wrap, got %d row(s)", len(tokenRows))
	}
	for i, row := range tokenRows {
		if row.width > 176.5 {
			t.Fatalf("long token row %d overflows max width: width=%v", i, row.width)
		}
	}
}

func TestLyricLayoutUsesThemeFont(t *testing.T) {
	if err := fonts.Register(); err != nil {
		t.Fatal(err)
	}
	base := s.Of(s.FontSize(30), s.FontWeight(s.Bold), s.LineHeight(1.22))
	theme := lyricTextStyle(fonts.Family, s.FontSize(30), s.FontWeight(s.Bold), s.LineHeight(1.22))
	if ui.ShapeText("Hello world", base, 0).Width == ui.ShapeText("Hello world", theme, 0).Width {
		t.Fatal("expected explicit theme font to change lyric text layout")
	}

	syls := []Syllable{
		{Text: "Hello ", StartMs: 0, EndMs: 500},
		{Text: "world", StartMs: 500, EndMs: 1000},
	}
	ln := Line{Text: "Hello world", IsWordSynced: true, Syllables: syls}
	rows, leadH := layoutWordRows(syls, theme, 30, 176)
	var cache lineLayoutCache
	cache.ensure(nil, ln, 200, 30, 12, 7, false, fonts.Family)
	if cache.font != fonts.Family || cache.leadH != leadH || len(cache.leadRows) != len(rows) {
		t.Fatalf("cache did not use theme font layout: font=%q leadH=%v rows=%d, want font=%q leadH=%v rows=%d", cache.font, cache.leadH, len(cache.leadRows), fonts.Family, leadH, len(rows))
	}
	if diff := cache.totalH - measureLineStatic(ln, 200, 30, 12, 7, false, fonts.Family); diff < -0.01 || diff > 0.01 {
		t.Fatalf("theme font cache height %v differs from measurement %v", cache.totalH, measureLineStatic(ln, 200, 30, 12, 7, false, fonts.Family))
	}
	cache.ensure(nil, ln, 200, 30, 12, 7, false, "")
	if cache.font != "" {
		t.Fatalf("cache did not invalidate on font change: font=%q", cache.font)
	}
}

func TestParseLRCBlankLinesSetParagraphBreaks(t *testing.T) {
	lines := ParseLRC("[00:01.00]first\n[00:02.00]second\n\n[00:04.00]third\n[00:05.00]\n[00:06.00]fourth\n\n\n[00:08.00]fifth\n")
	if len(lines) != 5 {
		t.Fatalf("ParseLRC lines = %+v, want 5", lines)
	}
	wantBreaks := []bool{false, false, true, true, true}
	for i, want := range wantBreaks {
		if lines[i].ParagraphBreak != want {
			t.Fatalf("line %d (%q) ParagraphBreak=%v, want %v", i, lines[i].Text, lines[i].ParagraphBreak, want)
		}
	}
}

func TestFromPlainTextPreservesBlankLines(t *testing.T) {
	src := FromPlainText("test", "\n\nfirst\nsecond\n\nthird\n\n\nfourth\n\n")
	if src == nil || len(src.Lines) != 4 {
		t.Fatalf("FromPlainText lines = %+v, want 4", src)
	}
	wantBreaks := []bool{false, false, true, true}
	for i, want := range wantBreaks {
		if src.Lines[i].ParagraphBreak != want {
			t.Fatalf("line %d ParagraphBreak=%v, want %v", i, src.Lines[i].ParagraphBreak, want)
		}
	}
	if got, want := src.PlainText, "first\nsecond\n\nthird\n\n\nfourth"; got != want {
		t.Fatalf("PlainText = %q, want %q", got, want)
	}
}

func TestFindActiveLinesMultiFocus(t *testing.T) {
	lines := []Line{
		{Text: "Main sustained", StartMs: 10000, EndMs: 18000},
		{Text: "Sub overlapping", StartMs: 12000, EndMs: 15000},
		{Text: "Echo lead", StartMs: 20000, EndMs: 22000, BackgroundStartMs: 21500, BackgroundEndMs: 25000},
		{Text: "Next verse", StartMs: 23000, EndMs: 27000},
	}

	at13 := findActiveLines(lines, 13000, true)
	if at13.primary != 1 || !at13.isActive(0) || !at13.isActive(1) {
		t.Fatalf("at 13s expected both lines 0 and 1 active (primary=1), got %+v", at13)
	}

	at16 := findActiveLines(lines, 16000, true)
	if !at16.isActive(0) || !at16.isActive(1) {
		t.Fatalf("at 16s expected sustained line 0 and primary line 1 active, got %+v", at16)
	}

	at185 := findActiveLines(lines, 18500, true)
	if at185.isActive(0) || !at185.isActive(1) {
		t.Fatalf("at 18.5s expected line 0 unfocused and primary line 1 active, got %+v", at185)
	}

	at24 := findActiveLines(lines, 24000, true)
	if at24.primary != 3 || !at24.isActive(2) || !at24.isActive(3) {
		t.Fatalf("at 24s expected echoing line 2 and primary line 3 active, got %+v", at24)
	}
}

func TestInstrumentalDotsSmoothAndSDF(t *testing.T) {
	// Ensure consecutive breathing samples move smoothly with no jumps.
	_, _, prevScales, _ := InstrumentalDotState(1200, 10000, false)
	for ms := 1250.0; ms <= 7000.0; ms += 50.0 {
		vis, _, sc, _ := InstrumentalDotState(ms, 10000, false)
		if !vis {
			t.Fatalf("expected dot visible at %.0fms", ms)
		}
		delta := sc[0] - prevScales[0]
		if delta < 0 {
			delta = -delta
		}
		if delta > 0.03 {
			t.Fatalf("dot scale jumped by %.4f at %.0fms (prev=%.4f cur=%.4f)", delta, ms, prevScales[0], sc[0])
		}
		prevScales = sc
	}

	// Render SDF instrumental dots and verify lit center pixels with transparent background outside.
	view := func() {
		ui.Box().Style(s.Width(100), s.Height(40), s.Background(s.RGB(10, 10, 14))).Draw(func(p *ui.Painter, r ui.Rect) {
			PaintInstrumentalDots(
				p,
				ui.Rect{X: 0, Y: 0, W: 80, H: 40},
				18, 20, 18,
				[3]float32{5.2, 5.2, 5.2},
				[3]float32{1.0, 0.5, 0.25},
				s.RGB(255, 255, 255),
			)
		})
	}
	tt := ui.NewTester(view, 100, 40)
	img := tt.Image()
	d0 := img.RGBAAt(18, 20)
	d2 := img.RGBAAt(54, 20)
	gap := img.RGBAAt(27, 20)
	if d0.R < 220 {
		t.Fatalf("expected bright dot 0 center, got %v", d0)
	}
	if d2.R >= d0.R || d2.R < 40 {
		t.Fatalf("expected dimmer dot 2 center than dot 0, d0=%v d2=%v", d0, d2)
	}
	if gap.R > 30 {
		t.Fatalf("expected dark gap between dots, got %v", gap)
	}
}

func TestNextBoundaryDelayAndFocusedSignals(t *testing.T) {
	lines := []Line{
		{Text: "Line 0", StartMs: 1000, EndMs: 4000},
		{Text: "Line 1", StartMs: 4080, EndMs: 8000},
		{Text: "Line 2", StartMs: 12000, EndMs: 15000},
	}
	if d := nextBoundaryDelay(lines, 10000, false); d != 250*time.Millisecond {
		t.Fatalf("far boundary delay = %v, want 250ms", d)
	}
	if d := nextBoundaryDelay(lines, 11900, false); d < 16*time.Millisecond || d > 120*time.Millisecond {
		t.Fatalf("near boundary delay = %v, want in [16ms,120ms]", d)
	}
	if d := nextBoundaryDelay(lines, 16000, false); d != 250*time.Millisecond {
		t.Fatalf("past-end boundary delay = %v, want 250ms", d)
	}

	sigs := []*ui.Signal[uint8]{
		ui.NewSignal(uint8(0)),
		ui.NewSignal(uint8(1)),
		ui.NewSignal(uint8(2)),
		ui.NewSignal(uint8(2)),
		ui.NewSignal(uint8(2)),
	}
	prev := activeState{primary: 0, indices: []int{0}}
	next := activeState{primary: 1, indices: []int{1}}
	changed := syncLineTiersSlice(sigs, true, prev, next)
	if changed != 3 {
		t.Fatalf("syncLineTiersSlice changed = %d, want 3", changed)
	}
	if sigs[0].Peek() != 1 || sigs[1].Peek() != 0 || sigs[2].Peek() != 1 || sigs[3].Peek() != 2 || sigs[4].Peek() != 2 {
		t.Fatalf("unexpected tier states after transition: %d %d %d %d %d",
			sigs[0].Peek(), sigs[1].Peek(), sigs[2].Peek(), sigs[3].Peek(), sigs[4].Peek())
	}
}

func TestSyllableGluingAndBitChordParsers(t *testing.T) {
	// 1. KPoe omitting part/isPartOfWord and signaling word boundaries with trailing spaces.
	kpoeWS := []byte(`{
		"type": "Word",
		"metadata": {"source": "LyricsPlus"},
		"lyrics": [{
			"time": 1000, "duration": 2000,
			"element": ["opposite"],
			"syllabus": [
				{"time": 1000, "duration": 200, "text": "eve"},
				{"time": 1200, "duration": 200, "text": "ry"},
				{"time": 1400, "duration": 200, "text": "thi"},
				{"time": 1600, "duration": 200, "text": "ng "},
				{"time": 1800, "duration": 400, "text": "now"}
			]
		}]
	}`)
	rWS, err := ParseKPoeJSON(kpoeWS)
	if err != nil {
		t.Fatalf("ParseKPoeJSON whitespace: %v", err)
	}
	if len(rWS.Lines) != 1 || rWS.Lines[0].Text != "everything now" || !rWS.Lines[0].OppositeTurn {
		t.Fatalf("got line=%+v, want Text='everything now' OppositeTurn=true", rWS.Lines)
	}
	if !rWS.Lines[0].Syllables[0].Part || rWS.Lines[0].Syllables[3].Part {
		t.Fatalf("unexpected Part flags: %+v", rWS.Lines[0].Syllables)
	}

	// 2. KPoe omitting both whitespace and part flags falls back to reference line Text.
	kpoeRef := []byte(`{
		"type": "Word",
		"lyrics": [{
			"time": 1000, "duration": 2000,
			"text": "everything shines",
			"syllabus": [
				{"time": 1000, "duration": 200, "text": "eve"},
				{"time": 1200, "duration": 200, "text": "ry"},
				{"time": 1400, "duration": 200, "text": "thi"},
				{"time": 1600, "duration": 200, "text": "ng"},
				{"time": 1800, "duration": 400, "text": "shines"}
			]
		}]
	}`)
	rRef, err := ParseKPoeJSON(kpoeRef)
	if err != nil || len(rRef.Lines) != 1 || rRef.Lines[0].Text != "everything shines" {
		t.Fatalf("ParseKPoeJSON ref align = (%+v, %v)", rRef, err)
	}

	// 3. TTML skips x-translation and x-roman spans and ignores outer timed wrapper spans.
	ttmlSkip := `<?xml version="1.0" encoding="UTF-8"?>
<tt xmlns="http://www.w3.org/ns/ttml" xmlns:ttm="http://www.w3.org/ns/ttml#metadata"><body><div>
  <p begin="00:01.000" end="00:04.000"><span begin="00:01.000" end="00:04.000"><span begin="00:01.000" end="00:01.500">Hel</span><span begin="00:01.500" end="00:02.000">lo</span></span><span ttm:role="x-translation">Hola</span><span ttm:role="x-roman">He-lo</span></p>
</div></body></tt>`
	rTTML, err := ParseTTML(ttmlSkip)
	if err != nil || len(rTTML.Lines) != 1 || rTTML.Lines[0].Text != "Hello" {
		t.Fatalf("ParseTTML skip roles = (%+v, %v)", rTTML, err)
	}

	// 4. Enhanced LRC strips duplicate closing stamps and preserves intra-word gluing.
	elrc := ParseEnhancedLRC("SimpMusic", "[00:19.58]<00:19.584><00:19.584>eve<00:19.822><00:19.822>ry<00:20.000>thi<00:20.200>ng <00:20.400>fi<00:20.600>ne &amp; good")
	if elrc == nil || !elrc.IsWordSynced || len(elrc.Lines) != 1 || elrc.Lines[0].Text != "everything fine & good" {
		t.Fatalf("ParseEnhancedLRC = %+v", elrc)
	}

	// 5. KuGou credits & instrumental notice.
	if !IsInstrumentalNotice("纯音乐，请欣赏") {
		t.Fatal("expected IsInstrumentalNotice true for KuGou placeholder")
	}
	if IsInstrumentalNotice("Real lyric line 1\nReal lyric line 2\nReal lyric line 3\nReal lyric line 4") {
		t.Fatal("expected IsInstrumentalNotice false for normal lyrics")
	}
	stripped := StripKuGouCredits([]Line{{Text: "作词 : Test"}, {Text: "Composed by: Ada"}, {Text: "First sung line"}})
	if len(stripped) != 1 || stripped[0].Text != "First sung line" {
		t.Fatalf("StripKuGouCredits = %+v", stripped)
	}
}

func TestKuGouMetadataStripping(t *testing.T) {
	// 1. Bare music name followed by English credits ("Lyrics by:", "Produced by:").
	s1 := StripKuGouMetadata([]Line{
		{Text: "Midnight Echoes", StartMs: 0},
		{Text: "Lyrics by: Ada Writer", StartMs: 200},
		{Text: "Produced by: Ben Producer", StartMs: 400},
		{Text: "Mixed by: Carl Engineer", StartMs: 600},
		{Text: "First sung line", StartMs: 3000},
	}, "Midnight Echoes", "Sky Band")
	if len(s1) != 1 || s1[0].Text != "First sung line" {
		t.Fatalf("english header+credits = %+v, want [First sung line]", s1)
	}

	// 2. "Artist - Song" followed by Chinese credits.
	s2 := StripKuGouMetadata([]Line{
		{Text: "Sky Band - Midnight Echoes", StartMs: 0},
		{Text: "作词：张三", StartMs: 200},
		{Text: "作曲：李四", StartMs: 400},
		{Text: "编曲：王五", StartMs: 600},
		{Text: "Real line", StartMs: 4000},
	}, "Midnight Echoes", "Sky Band")
	if len(s2) != 1 || s2[0].Text != "Real line" {
		t.Fatalf("chinese header+credits = %+v, want [Real line]", s2)
	}

	// 3. Title-only header at 00:00 with no credits.
	s3 := StripKuGouMetadata([]Line{
		{Text: "Midnight Echoes", StartMs: 0},
		{Text: "Walking through the neon rain", StartMs: 2500},
	}, "Midnight Echoes", "Sky Band")
	if len(s3) != 1 || s3[0].Text != "Walking through the neon rain" {
		t.Fatalf("title-only header at 0ms = %+v", s3)
	}

	// 4. Preserve a real first sung line that equals the title at 00:08 (no credits).
	s4 := StripKuGouMetadata([]Line{
		{Text: "Midnight Echoes", StartMs: 8000},
		{Text: "Second sung line", StartMs: 12000},
	}, "Midnight Echoes", "Sky Band")
	if len(s4) != 2 || s4[0].Text != "Midnight Echoes" {
		t.Fatalf("expected title sung at 8s preserved, got %+v", s4)
	}
}

func TestProviderOrderRankingAndCache(t *testing.T) {
	def := DefaultProviderOrder()
	for _, id := range def {
		if strings.Contains(strings.ToLower(id), "qq") {
			t.Fatalf("DefaultProviderOrder must not contain BetterLyrics QQ, got %v", def)
		}
	}
	norm := NormalizeProviderOrder([]string{"lrclib", "betterlyrics qq", "unknown", "lrclib"})
	if norm[0] != "lrclib" || len(norm) != len(def) {
		t.Fatalf("NormalizeProviderOrder unexpected: %v", norm)
	}

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch {
		case r.URL.Path == "/getLyrics":
			_, _ = w.Write([]byte(`{"ttml":"<tt xmlns=\"http://www.w3.org/ns/ttml\"><body><div><p begin=\"00:01.000\" end=\"00:03.000\"><span begin=\"00:01.000\" end=\"00:03.000\">Better</span></p></div></body></tt>"}`))
		case r.URL.Path == "/api/get":
			_, _ = w.Write([]byte(`{"syncedLyrics":"[00:01.00]LRCLIB line"}`))
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	f := NewFetcher(FetcherConfig{
		HTTPClient:       srv.Client(),
		LRCRedBase:       srv.URL,
		BetterLyricsBase: srv.URL,
		BiniLyricsBase:   srv.URL,
		UnisonBase:       srv.URL,
		SimpMusicBase:    srv.URL,
		KPoeBases:        []string{srv.URL},
		LRCLIBBase:       srv.URL,
		KuGouSearchBase:  srv.URL,
		KuGouLyricsBase:  srv.URL,
		MegalobizBase:    srv.URL,
		GeniusBase:       srv.URL,
		CacheTTL:         time.Minute,
	})
	q := TrackQuery{VideoID: "ord1", Title: "Song", Artist: "Artist", DurationMs: 180000}
	st1 := f.Fetch(context.Background(), q, nil)
	if st1.Active() == nil || st1.Active().Provider != "BetterLyrics" {
		t.Fatalf("default order expected BetterLyrics first, got %+v", st1.Active())
	}

	custom := append([]string{"lrclib"}, slices.Clone(def)...)
	f.SetProviderOrder(custom)
	// Second fetch hits cache but must immediately re-rank to LRCLIB first.
	st2 := f.Fetch(context.Background(), q, nil)
	if st2.Active() == nil || st2.Active().Provider != "LRCLIB" {
		t.Fatalf("custom cached order expected LRCLIB first, got %+v", st2.Active())
	}
}

func TestBitChordProvidersFetchAndRank(t *testing.T) {
	qqRequested := false
	var kugouLines []Line
	kugouB64 := base64.StdEncoding.EncodeToString([]byte("[00:00.00]Song\n[00:00.20]Lyrics by: X\n[00:00.40]Produced by: Y\n[00:02.00]KuGou sung"))
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.URL.Path == "/getLyrics":
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"ttml":"<tt xmlns=\"http://www.w3.org/ns/ttml\"><body><div><p begin=\"00:01.000\" end=\"00:03.000\"><span begin=\"00:01.000\" end=\"00:02.000\">Better</span> <span begin=\"00:02.000\" end=\"00:03.000\">word</span></p></div></body></tt>"}`))
		case r.URL.Path == "/qq/getLyrics":
			qqRequested = true
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"ttml":"<tt xmlns=\"http://www.w3.org/ns/ttml\"><body><div><p begin=\"00:01.000\" end=\"00:03.000\"><span begin=\"00:01.000\" end=\"00:03.000\">Portato</span></p></div></body></tt>"}`))
		case r.URL.Path == "/v1/vidBC":
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`[{"duration":181,"richSyncLyrics":"[00:01.00]<00:01.00>Simp <00:02.00>sync"}]`))
		case r.URL.Path == "/api/get":
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"syncedLyrics":"[00:01.00]LRCLIB exact"}`))
		case r.URL.Path == "/api/v3/search/song":
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"data":{"info":[{"hash":"abc123","duration":180}]}}`))
		case r.URL.Path == "/search":
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"candidates":[{"id":"1","accesskey":"k"}]}`))
		case r.URL.Path == "/download":
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"content":"` + kugouB64 + `"}`))
		case r.URL.Path == "/searchall":
			w.Header().Set("Content-Type", "text/html")
			_, _ = w.Write([]byte(`<html><body><a class="entity_name" href="/lrc/song1">Artist - Song LRC</a></body></html>`))
		case r.URL.Path == "/lrc/song1":
			w.Header().Set("Content-Type", "text/html")
			_, _ = w.Write([]byte(`<html><body><span id="lrc_1">[00:01.00]Megalobiz line</span></body></html>`))
		case r.URL.Path == "/api/search/multi":
			if strings.Contains(r.Header.Get("User-Agent"), "Mozilla") {
				w.WriteHeader(http.StatusForbidden)
				return
			}
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"response":{"sections":[{"type":"song","hits":[{"type":"song","result":{"title":"Song","url":"` + "http://" + r.Host + `/genius-song"}}]}]}}`))
		case r.URL.Path == "/genius-song":
			if strings.Contains(r.Header.Get("User-Agent"), "Mozilla") {
				w.WriteHeader(http.StatusForbidden)
				return
			}
			w.Header().Set("Content-Type", "text/html")
			_, _ = w.Write([]byte(`<html><body><div data-lyrics-container="true">Genius line one<br/>Genius line two</div></body></html>`))
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	f := NewFetcher(FetcherConfig{
		HTTPClient:       srv.Client(),
		LRCRedBase:       srv.URL,
		BetterLyricsBase: srv.URL,
		BiniLyricsBase:   srv.URL,
		UnisonBase:       srv.URL,
		SimpMusicBase:    srv.URL,
		KPoeBases:        []string{srv.URL},
		LRCLIBBase:       srv.URL,
		KuGouSearchBase:  srv.URL,
		KuGouLyricsBase:  srv.URL,
		MegalobizBase:    srv.URL,
		GeniusBase:       srv.URL,
	})
	st := f.Fetch(context.Background(), TrackQuery{
		VideoID:    "vidBC",
		Title:      "Song",
		Artist:     "Artist",
		DurationMs: 180000,
	}, nil)

	if qqRequested {
		t.Fatal("BetterLyrics QQ endpoint /qq/getLyrics must not be requested")
	}
	got := make(map[string]bool)
	for _, src := range st.Sources {
		got[src.Provider] = true
		if src.Provider == "KuGou" {
			kugouLines = src.Lines
		}
	}
	if got["BetterLyrics QQ"] {
		t.Fatalf("BetterLyrics QQ must not be returned, got sources=%+v", got)
	}
	for _, want := range []string{"BetterLyrics", "SimpMusic", "LRCLIB", "KuGou", "Megalobiz", "Genius"} {
		if !got[want] {
			t.Errorf("missing provider %q in fetched sources: %+v", want, got)
		}
	}
	if len(kugouLines) != 1 || kugouLines[0].Text != "KuGou sung" {
		t.Fatalf("expected KuGou header & credits stripped, got %+v", kugouLines)
	}
	if st.Active().Provider != "BetterLyrics" {
		t.Fatalf("expected BetterLyrics ranked first, got %q", st.Active().Provider)
	}
}

func TestMountedLyricsScrollActiveLineIntoPosition(t *testing.T) {
	const viewportH = float32(600)
	lines := make([]Line, 10)
	for i := range lines {
		lines[i] = Line{
			Text:    fmt.Sprintf("Mounted line %d", i),
			StartMs: int64(i) * 1000,
			EndMs:   int64(i+1) * 1000,
		}
	}
	for _, tc := range []struct {
		name      string
		activeIdx int
		position  float64
	}{
		{name: "first", activeIdx: 0, position: 0.5},
		{name: "last", activeIdx: 9, position: 9.5},
	} {
		t.Run(tc.name, func(t *testing.T) {
			state := ui.NewSignalFunc(State{
				VideoID: "mounted-scroll",
				Sources: []*SourceResult{{
					Provider:     "test",
					IsLineSynced: true,
					Lines:        lines,
				}},
				ActiveIndex: tc.activeIdx,
			}, nil)
			view := func() {
				ui.Box().Style(s.Width(360), s.Height(viewportH)).Children(func() {
					View(ViewOptions{
						State:       state.Get,
						PositionSec: func() float64 { return tc.position },
						Playing:     func() bool { return false },
						NoBlur:      true,
					})
				})
			}
			tt := ui.NewTesterWith(view, 360, viewportH, ui.TesterOptions{ReduceMotion: true})
			for range 4 {
				tt.Advance(time.Millisecond)
			}

			active, ok := tt.Find(fmt.Sprintf("Mounted line %d", tc.activeIdx))
			if !ok {
				t.Fatalf("active lyric line %d was not mounted", tc.activeIdx)
			}
			centerY := active.Center().Y
			if tc.activeIdx == 0 && centerY > 150 {
				t.Fatalf("first active line center = %.1f, want near top instead of centered", centerY)
			}
			if tc.activeIdx == len(lines)-1 && centerY < viewportH-150 {
				t.Fatalf("last active line center = %.1f, want near bottom instead of centered", centerY)
			}
		})
	}
}

func TestManualTouchScrollPausesAutoScroll(t *testing.T) {
	lines := make([]Line, 30)
	for i := range lines {
		lines[i] = Line{
			Text:    fmt.Sprintf("Touch scroll line %d", i),
			StartMs: int64(i) * 1000,
			EndMs:   int64(i+1) * 1000,
		}
	}
	state := ui.NewSignalFunc(State{
		VideoID: "touch-scroll",
		Sources: []*SourceResult{{
			Provider:     "test",
			IsLineSynced: true,
			Lines:        lines,
		}},
		ActiveIndex: 15,
	}, nil)
	position := ui.NewSignal(15.5)
	view := func() {
		ui.Box().Style(s.Width(390), s.Height(400)).Children(func() {
			View(ViewOptions{
				State:       state.Get,
				PositionSec: position.Get,
				Playing:     func() bool { return false },
				Compact:     true,
				NoBlur:      true,
			})
		})
	}
	tt := ui.NewTester(view, 390, 400)
	for range 4 {
		tt.Advance(16 * time.Millisecond)
	}

	active, ok := tt.Find("Touch scroll line 15")
	if !ok {
		t.Fatal("active lyric line is missing")
	}
	startY := active.Center().Y
	start := ui.Point{X: active.Center().X, Y: startY}
	end := ui.Point{X: start.X, Y: start.Y - 100}
	tt.FingerDown(start)
	tt.FingerMove(end)
	tt.FingerUp(end)
	tt.Advance(1200 * time.Millisecond)

	next, ok := tt.Find("Touch scroll line 16")
	if !ok {
		t.Fatal("next lyric line is missing after touch scroll")
	}
	manualY := next.Center().Y
	if manualY >= startY {
		t.Fatalf("touch did not scroll lyrics upward: line 15 center=%.1f, line 16 center after scroll=%.1f", startY, manualY)
	}

	position.Set(16.5)
	tt.Advance(16 * time.Millisecond)
	next, ok = tt.Find("Touch scroll line 16")
	if !ok {
		t.Fatal("next lyric line disappeared after playback advanced")
	}
	if moved := next.Center().Y - manualY; moved < -1 || moved > 1 {
		t.Fatalf("playback auto-scroll moved lyric by %.1f px during manual-scroll pause", moved)
	}
}

func TestLyricsViewSidePaddingOption(t *testing.T) {
	lineRect := func(sidePadding float32) ui.Rect {
		state := ui.NewSignalFunc(State{
			VideoID: "side-padding",
			Sources: []*SourceResult{{
				Provider:     "test",
				IsLineSynced: true,
				Lines:        []Line{{Text: "Side padded lyric", StartMs: 0, EndMs: 1000}},
			}},
			ActiveIndex: 0,
		}, nil)
		view := func() {
			ui.Box().Style(s.Width(360), s.Height(500)).Children(func() {
				View(ViewOptions{
					State:       state.Get,
					PositionSec: func() float64 { return 0.5 },
					Playing:     func() bool { return false },
					SidePadding: sidePadding,
					NoBlur:      true,
				})
			})
		}
		tt := ui.NewTesterWith(view, 360, 500, ui.TesterOptions{ReduceMotion: true})
		for range 3 {
			tt.Advance(time.Millisecond)
		}
		rect, ok := tt.Find("Side padded lyric")
		if !ok {
			t.Fatal("lyric line was not rendered")
		}
		return rect
	}

	defaultRect := lineRect(0)
	customRect := lineRect(40)
	if customRect.X-defaultRect.X < 25 {
		t.Fatalf("custom side padding moved lyric by %.1f px; want at least 25 px", customRect.X-defaultRect.X)
	}
}

func TestBlurredLyricMaskAndCentering(t *testing.T) {
	lines := make([]Line, 28)
	for i := range lines {
		lines[i] = Line{
			Text:    fmt.Sprintf("Lyric line number %d", i+1),
			StartMs: int64(i+1) * 3000,
			EndMs:   int64(i+2) * 3000,
		}
	}
	stSig := ui.NewSignalFunc(State{
		VideoID: "blur1",
		Sources: []*SourceResult{{
			Provider:     "LRCLIB",
			IsLineSynced: true,
			Lines:        lines,
		}},
		ActiveIndex: 0,
	}, nil)
	pos := ui.NewSignal(15.5)
	playing := ui.NewSignal(true)
	blurOn := ui.NewSignal(true)

	view := func() {
		ui.Box().Style(s.Width(420), s.Height(520), s.Background(s.RGB(0, 0, 0))).Children(func() {
			View(ViewOptions{
				State:          stSig.Get,
				PositionSec:    pos.Get,
				Playing:        playing.Get,
				BlurEnabled:    blurOn.Get,
				Compact:        false,
				OnDarkBackdrop: true,
			})
		})
	}
	tt := ui.NewTester(view, 420, 520)
	tt.SetDark(true)
	for range 8 {
		pos.Set(pos.Peek() + 0.1)
		tt.Advance(60 * time.Millisecond)
	}
	imgBlur := tt.Image()

	blurOn.Set(false)
	tt.Advance(400 * time.Millisecond)
	imgCrisp := tt.Image()

	diffCount := 0
	litBlur := 0
	for y := 0; y < 520; y += 2 {
		for x := 0; x < 420; x += 2 {
			pb := imgBlur.RGBAAt(x, y)
			pc := imgCrisp.RGBAAt(x, y)
			if pb.R > 10 || pb.G > 10 || pb.B > 10 {
				litBlur++
			}
			if pb != pc {
				diffCount++
			}
		}
	}
	if litBlur < 100 || diffCount < 50 {
		t.Fatalf("expected visible blurred vs crisp difference (litBlur=%d diffCount=%d)", litBlur, diffCount)
	}
	if u := tt.Untracked(); len(u) > 0 {
		t.Errorf("untracked reads: %v", u)
	}
	if se := tt.StaticEffects(); len(se) > 0 {
		t.Errorf("static effects: %v", se)
	}
}

func TestAmLyricsResponsiveFontSizeOnResize(t *testing.T) {
	stSig := ui.NewSignalFunc(State{
		VideoID: "resp1",
		Sources: []*SourceResult{{
			Provider:     "test",
			IsLineSynced: true,
			Lines: []Line{
				{Text: "Hello responsive lyrics", StartMs: 1000, EndMs: 5000},
				{Text: "Second line", StartMs: 6000, EndMs: 10000},
			},
		}},
		ActiveIndex: 0,
	}, nil)
	pos := ui.NewSignal(2.0)
	playing := ui.NewSignal(false)

	view := func() {
		c := ui.Current()
		ui.Box().Style(s.Width(s.Fill), s.Height(s.Fill)).Children(func() {
			View(ViewOptions{
				State:       stSig.Get,
				PositionSec: pos.Get,
				Playing:     playing.Get,
				FontSize: func() float32 {
					if c.Size().Get().Width >= 800 {
						return 44
					}
					return 20
				},
				OnDarkBackdrop: true,
				NoBlur:         true,
			})
		})
	}
	tt := ui.NewTester(view, 400, 400)
	tt.SetDark(true)
	tt.Advance(64 * time.Millisecond)

	small, ok := tt.Find("Hello responsive lyrics")
	if !ok {
		t.Fatalf("missing lyric line at small size, texts=%q", tt.Texts())
	}

	tt.Resize(900, 700)
	tt.Advance(64 * time.Millisecond)
	large, ok := tt.Find("Hello responsive lyrics")
	if !ok {
		t.Fatalf("missing lyric line at large size, texts=%q", tt.Texts())
	}
	if large.H <= small.H*1.35 {
		t.Fatalf("expected lyric line height to grow on resize (small=%.1f large=%.1f)", small.H, large.H)
	}

	tt.Resize(400, 400)
	tt.Advance(64 * time.Millisecond)
	back, ok := tt.Find("Hello responsive lyrics")
	if !ok {
		t.Fatalf("missing lyric line after shrinking back, texts=%q", tt.Texts())
	}
	if back.H >= large.H*0.75 {
		t.Fatalf("expected lyric line height to shrink back on resize (large=%.1f back=%.1f)", large.H, back.H)
	}

	if u := tt.Untracked(); len(u) > 0 {
		t.Errorf("untracked reads: %v", u)
	}
	if se := tt.StaticEffects(); len(se) > 0 {
		t.Errorf("static effects: %v", se)
	}
}

func TestBlurredLyricsViewportCullingAndLowRestyleCost(t *testing.T) {
	for _, n := range []int{60, 20} {
		t.Run(fmt.Sprintf("%d_lines", n), func(t *testing.T) {
			lines := make([]Line, n)
			for i := range lines {
				lines[i] = Line{
					Text:    fmt.Sprintf("Lyric line %d", i+1),
					StartMs: int64(i+1) * 3000,
					EndMs:   int64(i+2) * 3000,
				}
			}
			stSig := ui.NewSignalFunc(State{
				VideoID: fmt.Sprintf("cull-%d", n),
				Sources: []*SourceResult{{
					Provider:     "test",
					IsLineSynced: true,
					Lines:        lines,
				}},
				ActiveIndex: 0,
			}, nil)
			pos := ui.NewSignal(6.5) // line 2 active
			playing := ui.NewSignal(false)
			blurOn := ui.NewSignal(true)

			view := func() {
				ui.Box().Style(s.Width(420), s.Height(400), s.Background(s.RGB(0, 0, 0))).Children(func() {
					View(ViewOptions{
						State:          stSig.Get,
						PositionSec:    pos.Get,
						Playing:        playing.Get,
						BlurEnabled:    blurOn.Get,
						Compact:        false,
						OnDarkBackdrop: true,
					})
				})
			}
			tt := ui.NewTester(view, 420, 400)
			tt.SetDark(true)
			_ = tt.Image()

			// Stats().Layers is cumulative across frames; check single-frame render count.
			layersInit := tt.Stats().Layers
			if layersInit > 14 {
				t.Fatalf("expected initial viewport-culled blur layers <= 14 for %d lines, got %d", n, layersInit)
			}

			// Transition active line from index 1 -> 2 and verify only nearby tiers restyle and repaint.
			beforeRestyle := tt.Stats().Restyled
			beforeLayers := tt.Stats().Layers
			pos.Set(9.5)
			tt.Advance(16 * time.Millisecond)
			_ = tt.Image()
			restyleDelta := tt.Stats().Restyled - beforeRestyle
			layerDelta := tt.Stats().Layers - beforeLayers
			t.Logf("%d lines: layersInit=%d layerDelta=%d restyleDelta=%d", n, layersInit, layerDelta, restyleDelta)
			if layerDelta > 14 {
				t.Fatalf("expected single-transition blur layer delta <= 14 for %d lines, got %d", n, layerDelta)
			}
			if restyleDelta > 20 {
				t.Fatalf("expected restyle delta <= 20 across 1 line transition for %d lines, got %d", n, restyleDelta)
			}

			// Wait briefly for spring scroll to settle so hover pixel diff compares the same line position.
			tt.Advance(64 * time.Millisecond)
			blurredRect, ok := tt.Find("Lyric line 5")
			if !ok {
				t.Fatalf("expected visible blurred line 'Lyric line 5', texts=%q", tt.Texts())
			}
			beforeHover := tt.Image()
			tt.MoveTo(blurredRect.Center())
			tt.Advance(64 * time.Millisecond)
			afterHover := tt.Image()

			diffCount := 0
			x0 := max(int(blurredRect.X), 0)
			y0 := max(int(blurredRect.Y), 0)
			x1 := min(int(blurredRect.X+blurredRect.W), 420)
			y1 := min(int(blurredRect.Y+blurredRect.H), 400)
			for y := y0; y < y1; y += 2 {
				for x := x0; x < x1; x += 2 {
					if beforeHover.RGBAAt(x, y) != afterHover.RGBAAt(x, y) {
						diffCount++
					}
				}
			}
			if diffCount < 20 {
				t.Fatalf("expected hovering blurred line to unblur/change pixels (diffCount=%d rect=%+v)", diffCount, blurredRect)
			}

			if u := tt.Untracked(); len(u) > 0 {
				t.Errorf("untracked reads: %v", u)
			}
			if se := tt.StaticEffects(); len(se) > 0 {
				t.Errorf("static effects: %v", se)
			}
		})
	}
}

func TestBlurredLyricFadesOutWhenLeavingActiveWithoutScrollOrHover(t *testing.T) {
	lines := make([]Line, 12)
	for i := range lines {
		lines[i] = Line{
			Text:    fmt.Sprintf("Lyric line %d", i+1),
			StartMs: int64(i) * 3000,
			EndMs:   int64(i+1) * 3000,
		}
	}
	stSig := ui.NewSignalFunc(State{
		VideoID: "fade-blur",
		Sources: []*SourceResult{{
			Provider:     "test",
			IsLineSynced: true,
			Lines:        lines,
		}},
		ActiveIndex: 0,
	}, nil)
	pos := ui.NewSignal(1.5)
	playing := ui.NewSignal(false)

	view := func() {
		ui.Box().Style(s.Width(420), s.Height(600), s.Background(s.RGB(0, 0, 0))).Children(func() {
			View(ViewOptions{
				State:          stSig.Get,
				PositionSec:    pos.Get,
				Playing:        playing.Get,
				BlurEnabled:    func() bool { return true },
				Compact:        false,
				OnDarkBackdrop: true,
			})
		})
	}
	tt := ui.NewTester(view, 420, 600)
	tt.SetDark(true)
	for range 4 {
		tt.Advance(16 * time.Millisecond)
	}

	line0, ok := tt.Find("Lyric line 1")
	if !ok {
		t.Fatalf("missing 'Lyric line 1', texts=%q", tt.Texts())
	}
	sumRect := func(r ui.Rect) int {
		im := tt.Image()
		x0 := max(int(r.X), 0)
		y0 := max(int(r.Y), 0)
		x1 := min(int(r.X+r.W), 420)
		y1 := min(int(r.Y+r.H), 600)
		total := 0
		for y := y0; y < y1; y++ {
			for x := x0; x < x1; x++ {
				px := im.RGBAAt(x, y)
				total += int(px.R) + int(px.G) + int(px.B)
			}
		}
		return total
	}
	bActive := sumRect(line0)

	// Advance from line 0 to line 1 while scroll stays clamped at 0, with no hover and no next transition.
	pos.Set(4.5)
	for range 28 {
		tt.Advance(16 * time.Millisecond)
	}
	line0After, ok := tt.Find("Lyric line 1")
	if !ok {
		t.Fatalf("missing 'Lyric line 1' after transition, texts=%q", tt.Texts())
	}
	if line0After != line0 {
		t.Fatalf("expected scroll clamped without moving line 0: before=%+v after=%+v", line0, line0After)
	}
	bInactive := sumRect(line0After)
	t.Logf("line 0 brightness: active=%d inactive=%d ratio=%.2f", bActive, bInactive, float64(bInactive)/float64(max(bActive, 1)))
	if bActive == 0 || float64(bInactive) >= float64(bActive)*0.65 {
		t.Fatalf("expected blurred line 0 to fade out after leaving active (active=%d inactive=%d)", bActive, bInactive)
	}
	if u := tt.Untracked(); len(u) > 0 {
		t.Errorf("untracked reads: %v", u)
	}
	if se := tt.StaticEffects(); len(se) > 0 {
		t.Errorf("static effects: %v", se)
	}
}
