package amlyrics

import (
	"context"
	"encoding/json"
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
