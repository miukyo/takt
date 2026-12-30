package amlyrics

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync/atomic"
	"testing"

	"takt/internal/domain"
)

func TestLanguageHelpers(t *testing.T) {
	if got := CanonicalLanguage("iw_IL"); got != "he" {
		t.Fatalf("CanonicalLanguage(iw_IL) = %q, want he", got)
	}
	if !SameLanguage("in-ID", "id") {
		t.Fatal("expected in-ID and id to match")
	}
	if got := ResolveTargetLanguage([]string{"zh-Hant-TW", "en"}); got != "zh-TW" {
		t.Fatalf("ResolveTargetLanguage(zh-Hant-TW) = %q, want zh-TW", got)
	}
	if got := ResolveTargetLanguage([]string{"zh_CN"}); got != "zh-CN" {
		t.Fatalf("ResolveTargetLanguage(zh_CN) = %q, want zh-CN", got)
	}
	if got := ResolveTargetLanguage(nil); got != "en" {
		t.Fatalf("ResolveTargetLanguage(nil) = %q, want en", got)
	}
}

func TestMarkedPayloadSplitHandlesQuirks(t *testing.T) {
	slots := []textSlot{
		{text: "こんにちは"},
		{text: "ありがとう"},
		{text: "さようなら"},
	}
	payload := buildMarkedPayload(slots)
	parts := splitMarked(payload)
	if !slices.Equal(parts, []string{"こんにちは", "ありがとう", "さようなら"}) {
		t.Fatalf("splitMarked(payload) = %v", parts)
	}
	// Chinese response quirk: closing U+E001 replaced by U+E000.
	quirky := "hello\n\uE0000001\uE000\nthanks\n\uE000٠٢\uE001\ngoodbye"
	got := splitMarked(quirky)
	if !slices.Equal(got, []string{"hello", "thanks", "goodbye"}) {
		t.Fatalf("splitMarked(quirky) = %v", got)
	}
}

func TestTranslatorTranslateAndRomanizeWithCache(t *testing.T) {
	var translateCalls atomic.Int32
	var romanizeCalls atomic.Int32
	var inputToolsCalls atomic.Int32

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if err := r.ParseForm(); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		if r.URL.Path == "/inputtools" {
			inputToolsCalls.Add(1)
			resp := []any{"SUCCESS", []any{[]any{"raw", []any{"사랑해요"}}}}
			_ = json.NewEncoder(w).Encode(resp)
			return
		}
		dt := r.FormValue("dt")
		q := r.FormValue("q")
		if dt == "rm" {
			romanizeCalls.Add(1)
			out := strings.ReplaceAll(q, "君が好き", "kimi ga suki")
			out = strings.ReplaceAll(out, "ありがとう", "arigatou")
			resp := []any{
				[]any{[]any{nil, nil, nil, out}},
				nil,
				"ja",
			}
			_ = json.NewEncoder(w).Encode(resp)
			return
		}
		translateCalls.Add(1)
		if strings.Contains(q, "same language") {
			resp := []any{[]any{[]any{q}}, nil, "en"}
			_ = json.NewEncoder(w).Encode(resp)
			return
		}
		if strings.Contains(q, "saranghaeyo") {
			resp := []any{[]any{[]any{q}}, nil, "ko"}
			_ = json.NewEncoder(w).Encode(resp)
			return
		}
		if strings.Contains(q, "사랑해요") {
			resp := []any{[]any{[]any{"I love you"}}, nil, "ko"}
			_ = json.NewEncoder(w).Encode(resp)
			return
		}
		out := strings.ReplaceAll(q, "君が好き", "I like you")
		out = strings.ReplaceAll(out, "ありがとう", "Thank you")
		resp := []any{
			[]any{[]any{out}},
			nil,
			"ja",
		}
		_ = json.NewEncoder(w).Encode(resp)
	}))
	defer srv.Close()

	tr := NewTranslator(TranslatorConfig{
		HTTPClient:    srv.Client(),
		TranslateURL:  srv.URL + "/translate",
		InputToolsURL: srv.URL + "/inputtools",
		CacheDir:      t.TempDir(),
	})
	ctx := context.Background()
	jaLines := []Line{
		{Text: "君が好き"},
		{Text: "ありがとう"},
	}

	// First call fetches from network; second hits cache.
	r1 := tr.Romanize(ctx, "trk-ja", jaLines, "en")
	if r1.Status != RomanizationOK || r1.FromCache {
		t.Fatalf("expected fresh RomanizationOK, got %+v", r1)
	}
	if r1.Lines[0].Transliteration != "kimi ga suki" || r1.Lines[1].Transliteration != "arigatou" {
		t.Fatalf("unexpected romanized lines: %+v", r1.Lines)
	}
	r2 := tr.Romanize(ctx, "trk-ja", jaLines, "en")
	if r2.Status != RomanizationOK || !r2.FromCache || romanizeCalls.Load() != 1 {
		t.Fatalf("expected cached romanization with 1 HTTP call, got %+v calls=%d", r2, romanizeCalls.Load())
	}

	// Pure Latin lines skip romanization HTTP call.
	latin := tr.Romanize(ctx, "trk-en", []Line{{Text: "same language"}}, "en")
	if latin.Status != RomanizationAlreadyRomanized || romanizeCalls.Load() != 1 {
		t.Fatalf("expected RomanizationAlreadyRomanized, got %+v calls=%d", latin, romanizeCalls.Load())
	}

	t1 := tr.Translate(ctx, "trk-ja", jaLines, "en")
	if t1.Status != TranslationOK || t1.FromCache || t1.Lines[0].Translation != "I like you" {
		t.Fatalf("unexpected translation result: %+v", t1)
	}
	t2 := tr.Translate(ctx, "trk-ja", jaLines, "en")
	if t2.Status != TranslationOK || !t2.FromCache || translateCalls.Load() != 1 {
		t.Fatalf("expected cached translation with 1 HTTP call, got %+v calls=%d", t2, translateCalls.Load())
	}

	// Same-language detection.
	same := tr.Translate(ctx, "trk-en", []Line{{Text: "same language"}}, "en")
	if same.Status != TranslationSameLanguage {
		t.Fatalf("expected TranslationSameLanguage, got %+v", same)
	}

	// Romanized foreign lyrics retry via Input Tools native script conversion.
	retried := tr.Translate(ctx, "trk-ko-rom", []Line{{Text: "saranghaeyo"}}, "en")
	if retried.Status != TranslationOK || inputToolsCalls.Load() != 1 || retried.Lines[0].Translation != "I love you" {
		t.Fatalf("expected Input Tools retry success, got %+v inputToolsCalls=%d", retried, inputToolsCalls.Load())
	}
}

func TestDisplayModeAltMask(t *testing.T) {
	if got := displayModeAltMask(domain.LyricsModeBoth); got != altShowTL|altShowTR {
		t.Fatalf("Both mask = %d", got)
	}
	if got := displayModeAltMask(domain.LyricsModeRomanization); got != altShowTL {
		t.Fatalf("Romanization mask = %d", got)
	}
	if got := displayModeAltMask(domain.LyricsModeTranslation); got != altShowTR {
		t.Fatalf("Translation mask = %d", got)
	}
	if got := displayModeAltMask(domain.LyricsModeOff); got != 0 {
		t.Fatalf("Off mask = %d", got)
	}
}

func TestEdgeTranslatorMappingBatchingAndFallback(t *testing.T) {
	if got := edgeLanguageCode("zh-CN"); got != "zh-Hans" {
		t.Fatalf("edgeLanguageCode(zh-CN) = %q", got)
	}
	if got := edgeLanguageCode("zh-TW"); got != "zh-Hant" {
		t.Fatalf("edgeLanguageCode(zh-TW) = %q", got)
	}
	if got := edgeLanguageCode("tl"); got != "fil" {
		t.Fatalf("edgeLanguageCode(tl) = %q", got)
	}
	if !SameLanguage("fil", "tl") {
		t.Fatal("expected fil and tl to match")
	}
	if !SameLanguage("zh-Hans", "zh-CN") {
		t.Fatal("expected zh-Hans and zh-CN to match")
	}

	var edgeCalls atomic.Int32
	var googleCalls atomic.Int32
	var edgeFail atomic.Bool
	var google429 atomic.Bool
	var lastEdgeTo atomic.Value

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/edge":
			edgeCalls.Add(1)
			lastEdgeTo.Store(r.URL.Query().Get("to"))
			if edgeFail.Load() {
				http.Error(w, "edge down", http.StatusServiceUnavailable)
				return
			}
			var req []string
			if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
				http.Error(w, err.Error(), http.StatusBadRequest)
				return
			}
			resp := make([]map[string]any, len(req))
			for i, txt := range req {
				lang := "ja"
				out := "tr:" + txt
				if strings.HasPrefix(txt, "English") {
					lang = "en"
					out = txt
				}
				resp[i] = map[string]any{
					"detectedLanguage": map[string]any{"language": lang, "score": 1.0},
					"translations":     []map[string]any{{"text": out}},
				}
			}
			_ = json.NewEncoder(w).Encode(resp)
		case "/google":
			googleCalls.Add(1)
			if google429.Load() {
				w.WriteHeader(http.StatusTooManyRequests)
				return
			}
			_ = r.ParseForm()
			q := r.FormValue("q")
			out := strings.ReplaceAll(q, "君", "you")
			_ = json.NewEncoder(w).Encode([]any{[]any{[]any{out}}, nil, "ja"})
		case "/sorry/index":
			w.WriteHeader(http.StatusTooManyRequests)
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	tr := NewTranslator(TranslatorConfig{
		HTTPClient:       srv.Client(),
		EdgeTranslateURL: srv.URL + "/edge",
		TranslateURL:     srv.URL + "/google",
		CacheDir:         t.TempDir(),
	})
	ctx := context.Background()

	// >40 lines must split across multiple Edge batches while skipping symbol-only lines.
	lines := make([]Line, 46)
	for i := range 45 {
		lines[i] = Line{Text: fmt.Sprintf("歌詞 %d", i)}
	}
	lines[45] = Line{Text: "♪"}
	res := tr.Translate(ctx, "edge-batch", lines, "zh-CN")
	if res.Status != TranslationOK {
		t.Fatalf("expected Edge TranslationOK, got %+v", res)
	}
	if edgeCalls.Load() != 2 || googleCalls.Load() != 0 {
		t.Fatalf("expected 2 Edge batch calls and 0 Google calls, got edge=%d google=%d", edgeCalls.Load(), googleCalls.Load())
	}
	if got, _ := lastEdgeTo.Load().(string); got != "zh-Hans" {
		t.Fatalf("expected Edge to=zh-Hans, got %q", got)
	}
	if res.Lines[0].Translation != "tr:歌詞 0" || res.Lines[45].Translation != "" {
		t.Fatalf("unexpected Edge translations: first=%q symbol=%q", res.Lines[0].Translation, res.Lines[45].Translation)
	}

	// Same-language detection via Edge.
	same := tr.Translate(ctx, "edge-en", []Line{{Text: "English only line"}}, "en")
	if same.Status != TranslationSameLanguage {
		t.Fatalf("expected TranslationSameLanguage, got %+v", same)
	}

	// Fallback from Edge failure to Google.
	edgeFail.Store(true)
	fb := tr.Translate(ctx, "fb-google", []Line{{Text: "君"}}, "en")
	if fb.Status != TranslationOK || fb.Lines[0].Translation != "you" || googleCalls.Load() != 1 {
		t.Fatalf("expected Google fallback success, got %+v googleCalls=%d", fb, googleCalls.Load())
	}

	// Google HTTP 429 triggers cooldown so Google is not re-hit, and Edge succeeds once recovered.
	google429.Store(true)
	if failed := tr.Translate(ctx, "g-429-1", []Line{{Text: "君"}}, "id"); failed.Status != TranslationUnavailable {
		t.Fatalf("expected Unavailable when both fail, got %+v", failed)
	}
	if googleCalls.Load() != 2 {
		t.Fatalf("expected 2nd Google call to trigger 429, got %d", googleCalls.Load())
	}
	if !tr.isGoogleBlocked() {
		t.Fatal("expected Google cooldown active after HTTP 429")
	}
	if failed2 := tr.Translate(ctx, "g-429-2", []Line{{Text: "君"}}, "fr"); failed2.Status != TranslationUnavailable {
		t.Fatalf("expected Unavailable during cooldown, got %+v", failed2)
	}
	if googleCalls.Load() != 2 {
		t.Fatalf("expected Google skipped during cooldown, got calls=%d", googleCalls.Load())
	}
	edgeFail.Store(false)
	recovered := tr.Translate(ctx, "edge-recover", []Line{{Text: "君"}}, "fr")
	if recovered.Status != TranslationOK || googleCalls.Load() != 2 {
		t.Fatalf("expected Edge recovery without hitting blocked Google, got %+v googleCalls=%d", recovered, googleCalls.Load())
	}
}

func TestGoogleResilientParsingAndBisection(t *testing.T) {
	// Symbol-only lines skipped in flattenSlots.
	slots := flattenSlots([]Line{
		{Text: "♪"},
		{Text: "..."},
		{Text: "君が好き"},
		{Text: "—"},
	})
	if len(slots) != 1 || slots[0].text != "君が好き" {
		t.Fatalf("flattenSlots should skip symbol-only lines, got %+v", slots)
	}

	// Newline fallback when dt=rm strips PUA markers and leaves stray 4-digit counter lines.
	rmJSON := []byte(`[[[null,null,null,"kimi ga suki\n0001\narigatou\n\n"]],null,"ja"]`)
	ans, ok := parseTranslateBatchJSON(rmJSON, translationBatch{slots: []textSlot{{text: "君が好き"}, {text: "ありがとう"}}}, 3, true)
	if !ok || !slices.Equal(ans.translations, []string{"kimi ga suki", "arigatou"}) {
		t.Fatalf("expected newline fallback recovery, ok=%v ans=%+v", ok, ans)
	}

	// Partial empty line must not reject the entire batch.
	partialJSON := []byte(`[[["hello\n\uE0000001\uE001\n"]],null,"ja"]`)
	ans, ok = parseTranslateBatchJSON(partialJSON, translationBatch{slots: []textSlot{{text: "A"}, {text: "B"}}}, 0, false)
	if !ok || ans.translations[0] != "hello" || ans.translations[1] != "" {
		t.Fatalf("expected partial empty slot allowed, ok=%v ans=%+v", ok, ans)
	}

	// Batch bisection recovers when a multi-line request drops markers but single-line requests succeed.
	var calls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = r.ParseForm()
		q := r.FormValue("q")
		calls.Add(1)
		if strings.Contains(q, "\uE000") {
			// Corrupt multi-line response with no markers and wrong line count.
			_ = json.NewEncoder(w).Encode([]any{[]any{[]any{"corrupted merged"}}, nil, "ja"})
			return
		}
		_ = json.NewEncoder(w).Encode([]any{[]any{[]any{"t:" + q}}, nil, "ja"})
	}))
	defer srv.Close()

	tr := NewTranslator(TranslatorConfig{
		HTTPClient:   srv.Client(),
		TranslateURL: srv.URL,
		CacheDir:     t.TempDir(),
	})
	res := tr.Translate(context.Background(), "bisect-1", []Line{
		{Text: "一行目"},
		{Text: "二行目"},
	}, "en")
	if res.Status != TranslationOK {
		t.Fatalf("expected bisection recovery, got %+v", res)
	}
	if res.Lines[0].Translation != "t:一行目" || res.Lines[1].Translation != "t:二行目" || calls.Load() != 3 {
		t.Fatalf("unexpected bisection output: %+v calls=%d", res.Lines, calls.Load())
	}
}

func TestLinesHaveCoverageThresholds(t *testing.T) {
	lines := make([]Line, 10)
	for i := range lines {
		lines[i] = Line{Text: fmt.Sprintf("テスト %d", i)}
	}
	lines[0].Transliteration = "tesuto 0"
	lines[0].Translation = "test 0"
	if LinesHaveTransliteration(lines) {
		t.Fatal("1/10 transliterated should return false")
	}
	if LinesHaveTranslationFor(lines, "en", "en") {
		t.Fatal("1/10 translated should return false")
	}
	for i := 1; i < 8; i++ {
		lines[i].Transliteration = fmt.Sprintf("tesuto %d", i)
		lines[i].Translation = fmt.Sprintf("test %d", i)
	}
	if !LinesHaveTransliteration(lines) {
		t.Fatal("8/10 transliterated should return true")
	}
	if !LinesHaveTranslationFor(lines, "en", "en") {
		t.Fatal("8/10 translated matching language should return true")
	}
	if LinesHaveTranslationFor(lines, "en", "id") {
		t.Fatal("8/10 translated in wrong language should return false")
	}
}

func TestRomanizeMixedEnglishAndJapaneseRemote(t *testing.T) {
	var seenQ atomic.Value
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = r.ParseForm()
		seenQ.Store(r.FormValue("q"))
		_ = json.NewEncoder(w).Encode([]any{
			[]any{[]any{nil, nil, nil, "kimi ga suki"}},
			nil,
			"ja",
		})
	}))
	defer srv.Close()

	tr := NewTranslator(TranslatorConfig{
		HTTPClient:   srv.Client(),
		TranslateURL: srv.URL,
		CacheDir:     t.TempDir(),
	})
	res := tr.Romanize(context.Background(), "mixed-ja", []Line{
		{Text: "No destiny"},
		{Text: "君が好き"},
		{Text: "♪"},
	}, "en")
	if res.Status != RomanizationOK {
		t.Fatalf("expected RomanizationOK, got %+v", res)
	}
	if gotQ, _ := seenQ.Load().(string); gotQ != "君が好き" {
		t.Fatalf("expected pure-Latin and symbol lines excluded from dt=rm request, got q=%q", gotQ)
	}
	if res.Lines[0].Transliteration != "" || res.Lines[1].Transliteration != "kimi ga suki" || res.Lines[2].Transliteration != "" {
		t.Fatalf("unexpected mixed romanization result: %+v", res.Lines)
	}
}
