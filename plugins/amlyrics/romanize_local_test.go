package amlyrics

import (
	"strings"
	"testing"
)

func TestRomanizeSlotsLocalJapanese(t *testing.T) {
	slots := []textSlot{
		{lineIndex: 0, text: "未熟 無ジョウ されど 美しくあれ"},
		{lineIndex: 1, text: "No Destiny ふさわしく無い"},
		{lineIndex: 2, text: "もう「聞き飽きたんだよ、そのセリフ。」"},
		{lineIndex: 3, text: "君は僕へ手を伸ばす"},
		{lineIndex: 4, text: "美しい世界"}, // Pure Kanji line inside a Japanese song must use Romaji, not Pinyin.
	}
	got, lang, ok := romanizeSlotsLocal(slots, "")
	if !ok || lang != "ja" || len(got) != len(slots) {
		t.Fatalf("romanizeSlotsLocal(ja) = ok=%v lang=%q got=%v", ok, lang, got)
	}
	if !strings.Contains(strings.ToLower(got[0]), "mijuku") || !strings.Contains(strings.ToLower(got[0]), "utsukushiku") {
		t.Fatalf("unexpected ja line 0: %q", got[0])
	}
	if !strings.Contains(got[1], "No Destiny") || !strings.Contains(strings.ToLower(got[1]), "fusawashiku") {
		t.Fatalf("unexpected mixed ja line 1: %q", got[1])
	}
	if !strings.Contains(strings.ToLower(got[2]), "mou") || !strings.Contains(strings.ToLower(got[2]), "serifu") {
		t.Fatalf("unexpected ja line 2: %q", got[2])
	}
	if !strings.Contains(strings.ToLower(got[3]), "wa") || !strings.Contains(strings.ToLower(got[3]), "e") || !strings.Contains(strings.ToLower(got[3]), "o") {
		t.Fatalf("expected Japanese particle readings wa/e/o in %q", got[3])
	}
	if !strings.Contains(strings.ToLower(got[4]), "sekai") {
		t.Fatalf("expected pure-Kanji line in Japanese song to produce Romaji 'sekai', got %q", got[4])
	}
}

func TestRomanizeSlotsLocalKorean(t *testing.T) {
	slots := []textSlot{
		{lineIndex: 0, text: "사랑해요"},
		{lineIndex: 1, text: "보고 싶어"},
		{lineIndex: 2, text: "한국어"},
		{lineIndex: 3, text: "감사합니다"},
		{lineIndex: 4, text: "신라"},
		{lineIndex: 5, text: "사랑해요 forever"},
	}
	got, lang, ok := romanizeSlotsLocal(slots, "")
	if !ok || lang != "ko" || len(got) != len(slots) {
		t.Fatalf("romanizeSlotsLocal(ko) = ok=%v lang=%q got=%v", ok, lang, got)
	}
	want := []string{"saranghaeyo", "bogo sipeo", "hangugeo", "gamsahamnida", "silla", "saranghaeyo forever"}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("ko line %d: got %q, want %q", i, got[i], want[i])
		}
	}
}

func TestRomanizeSlotsLocalChineseAndOtherScripts(t *testing.T) {
	zh, lang, ok := romanizeSlotsLocal([]textSlot{
		{lineIndex: 0, text: "我会永远爱你"},
		{lineIndex: 1, text: "say 你好 world"},
	}, "zh")
	if !ok || lang != "zh" {
		t.Fatalf("romanizeSlotsLocal(zh) = ok=%v lang=%q got=%v", ok, lang, zh)
	}
	if !strings.Contains(zh[0], "wo") || !strings.Contains(zh[0], "ai") || !strings.Contains(zh[0], "ni") {
		t.Fatalf("unexpected pinyin: %q", zh[0])
	}
	if !strings.Contains(zh[1], "say") || !strings.Contains(zh[1], "ni hao") || !strings.Contains(zh[1], "world") {
		t.Fatalf("unexpected mixed pinyin: %q", zh[1])
	}

	cyr, lang, ok := romanizeSlotsLocal([]textSlot{{text: "Привет мир"}}, "")
	if !ok || lang != "ru" || cyr[0] != "Privet mir" {
		t.Fatalf("cyrillic = ok=%v lang=%q got=%v", ok, lang, cyr)
	}

	el, lang, ok := romanizeSlotsLocal([]textSlot{{text: "Καλημέρα"}}, "")
	if !ok || lang != "el" || el[0] != "Kalimera" {
		t.Fatalf("greek = ok=%v lang=%q got=%v", ok, lang, el)
	}

	hi, lang, ok := romanizeSlotsLocal([]textSlot{{text: "नमस्ते"}}, "")
	if !ok || lang != "hi" || !strings.Contains(strings.ToLower(hi[0]), "namaste") {
		t.Fatalf("devanagari = ok=%v lang=%q got=%v", ok, lang, hi)
	}

	// Pure Latin and unsupported Thai return ok=false so remote dt=rm can handle Thai.
	if _, _, ok := romanizeSlotsLocal([]textSlot{{text: "Just English lyrics"}}, ""); ok {
		t.Fatal("expected pure Latin to return ok=false")
	}
	if _, _, ok := romanizeSlotsLocal([]textSlot{{text: "สวัสดีครับ"}}, ""); ok {
		t.Fatal("expected Thai to return ok=false for remote fallback")
	}
}
