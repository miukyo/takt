package amlyrics

import (
	"strings"
	"sync"
	"unicode"
	"unicode/utf8"

	"github.com/ikawaha/kagome-dict/ipa"
	"github.com/ikawaha/kagome/v2/tokenizer"
	"github.com/mozillazg/go-pinyin"
)

var (
	jaTokenizerOnce sync.Once
	jaTokenizer     *tokenizer.Tokenizer
	jaTokenizerErr  error

	zhPinyinOnce sync.Once
	zhPinyinArgs pinyin.Args
)

func getJapaneseTokenizer() (*tokenizer.Tokenizer, error) {
	jaTokenizerOnce.Do(func() {
		jaTokenizer, jaTokenizerErr = tokenizer.New(ipa.Dict(), tokenizer.OmitBosEos())
	})
	return jaTokenizer, jaTokenizerErr
}

func getChinesePinyinArgs() pinyin.Args {
	zhPinyinOnce.Do(func() {
		args := pinyin.NewArgs()
		args.Style = pinyin.Normal
		zhPinyinArgs = args
	})
	return zhPinyinArgs
}

// romanizeSlotsLocal transliterates slots offline using pure-Go analyzers/tables for
// Japanese, Korean, Chinese, Cyrillic, Greek, and Devanagari scripts.
// Returns ok=false for unsupported scripts (e.g. Thai, Arabic, Hebrew) or when too much
// non-Latin text cannot be resolved locally.
func romanizeSlotsLocal(slots []textSlot, langHint string) ([]string, string, bool) {
	if len(slots) == 0 {
		return nil, "", false
	}
	script := detectLocalRomanizeScript(slots, langHint)
	if script == "" {
		return nil, "", false
	}
	var (
		out []string
		ok  bool
	)
	switch script {
	case "ja":
		out, ok = romanizeJapaneseSlots(slots)
	case "ko":
		out, ok = romanizeKoreanSlots(slots)
	case "zh":
		out, ok = romanizeChineseSlots(slots)
	case "ru", "uk", "bg", "sr", "be", "mk":
		out, ok = romanizeCyrillicSlots(slots)
	case "el":
		out, ok = romanizeGreekSlots(slots)
	case "hi", "mr", "ne", "sa":
		out, ok = romanizeDevanagariSlots(slots)
	default:
		return nil, "", false
	}
	if !ok || len(out) != len(slots) {
		return nil, "", false
	}
	if unchangedWeight(slots, out) == slotsTotalRunes(slots) {
		return nil, "", false
	}
	return out, script, true
}

func detectLocalRomanizeScript(slots []textSlot, langHint string) string {
	hint := CanonicalLanguage(langHint)
	var (
		hasKana    bool
		hasHangul  bool
		hasHan     bool
		cyrillic   int
		greek      int
		devanagari int
		other      int
	)
	for _, slot := range slots {
		for _, r := range slot.text {
			if !unicode.IsLetter(r) || unicode.In(r, unicode.Latin) {
				continue
			}
			switch {
			case unicode.In(r, unicode.Hiragana, unicode.Katakana):
				hasKana = true
			case unicode.In(r, unicode.Hangul):
				hasHangul = true
			case unicode.In(r, unicode.Han):
				hasHan = true
			case unicode.In(r, unicode.Cyrillic):
				cyrillic++
			case unicode.In(r, unicode.Greek):
				greek++
			case unicode.In(r, unicode.Devanagari):
				devanagari++
			default:
				other++
			}
		}
	}
	// Classify across the whole song so Kanji-only lines in a Japanese track use Romaji, not Pinyin.
	if hint == "ja" || hasKana {
		return "ja"
	}
	if hint == "ko" || hasHangul {
		return "ko"
	}
	if hint == "zh" || hasHan {
		return "zh"
	}
	nonLatin := cyrillic + greek + devanagari + other
	if nonLatin == 0 {
		return ""
	}
	if cyrillic*2 > nonLatin {
		switch hint {
		case "uk", "bg", "sr", "be", "mk":
			return hint
		default:
			return "ru"
		}
	}
	if greek*2 > nonLatin {
		return "el"
	}
	if devanagari*2 > nonLatin {
		switch hint {
		case "mr", "ne", "sa":
			return hint
		default:
			return "hi"
		}
	}
	return ""
}

func romanizeJapaneseSlots(slots []textSlot) ([]string, bool) {
	tk, err := getJapaneseTokenizer()
	if err != nil {
		return nil, false
	}
	out := make([]string, len(slots))
	totalHan := 0
	unromanizedHan := 0

	for i, slot := range slots {
		tokens := tk.Tokenize(slot.text)
		var b strings.Builder
		var (
			prevWritten bool
			prevSpace   bool
			prevOpen    bool
			prevNoSpace bool
			prevPOS0    string
		)
		for _, tok := range tokens {
			if tok.Class == tokenizer.DUMMY {
				continue
			}
			surf := tok.Surface
			if surf == "" {
				continue
			}
			if strings.TrimSpace(surf) == "" {
				if prevWritten && !prevSpace {
					b.WriteByte(' ')
					prevSpace = true
					prevOpen = false
					prevNoSpace = false
				}
				continue
			}
			hanInSurf := countHanRunes(surf)
			totalHan += hanInSurf

			pos := tok.POS()
			pos0, pos1 := "", ""
			if len(pos) > 0 {
				pos0 = pos[0]
			}
			if len(pos) > 1 {
				pos1 = pos[1]
			}

			piece := convertJapaneseToken(surf, pos0, tok)
			if piece == "" {
				continue
			}
			unromanizedHan += countHanRunes(piece)

			firstRune, _ := utf8.DecodeRuneInString(piece)
			lastRune, _ := utf8.DecodeLastRuneInString(piece)
			curCloseOrPunct := isClosingOrPunct(firstRune)
			curOpen := isOpeningPunct(lastRune)
			attach := pos0 == "助動詞" ||
				pos1 == "接尾" ||
				pos1 == "接続助詞" ||
				pos1 == "非自立" ||
				pos0 == "記号" ||
				(prevPOS0 == "接頭詞") ||
				(pos0 == "助詞" && pos1 == "終助詞" && len([]rune(surf)) == 1 && (surf == "の" || surf == "ん")) ||
				(prevPOS0 == "名詞" && pos0 == "動詞" && pos1 == "自立" && surf == "し") ||
				(prevPOS0 == "動詞" && pos0 == "助詞" && (surf == "て" || surf == "で" || surf == "ちゃ" || surf == "じゃ"))

			if prevWritten && !prevSpace && !prevOpen && !prevNoSpace && !curCloseOrPunct && !attach {
				// Avoid splitting inside a Latin word/punctuation sequence if the source had no space.
				if !(isASCIIAlphaNum(firstRune) && prevPOS0 == "LATIN") {
					b.WriteByte(' ')
				}
			}
			b.WriteString(piece)
			prevWritten = true
			prevSpace = false
			prevOpen = curOpen
			prevNoSpace = lastRune == '\'' || lastRune == '-' || lastRune == '/'
			if isASCIIAlphaNum(lastRune) && pos0 != "名詞" && !containsKanaOrHan(surf) {
				prevPOS0 = "LATIN"
			} else {
				prevPOS0 = pos0
			}
		}
		out[i] = strings.TrimSpace(b.String())
	}

	if totalHan > 0 && unromanizedHan*4 > totalHan {
		return nil, false
	}
	return out, true
}

func convertJapaneseToken(surf, pos0 string, tok tokenizer.Token) string {
	// Particle reading overrides for natural Romaji.
	if pos0 == "助詞" {
		switch surf {
		case "は":
			return "wa"
		case "へ":
			return "e"
		case "を":
			return "o"
		}
	}
	if reading, ok := tok.Reading(); ok {
		reading = strings.TrimSpace(reading)
		if reading != "" && reading != "*" {
			rom := kanaToRomaji(reading)
			if rom != "" {
				return rom
			}
		}
	}
	if containsKana(surf) {
		return kanaToRomaji(surf)
	}
	return normalizeJaPunct(surf)
}

func normalizeJaPunct(s string) string {
	var b strings.Builder
	for _, r := range s {
		switch r {
		case '、':
			b.WriteString(", ")
		case '。':
			b.WriteString(". ")
		case '！':
			b.WriteByte('!')
		case '？':
			b.WriteByte('?')
		case '「', '『':
			b.WriteByte('"')
		case '」', '』':
			b.WriteByte('"')
		case '（':
			b.WriteByte('(')
		case '）':
			b.WriteByte(')')
		case '・':
			b.WriteByte(' ')
		case '　':
			b.WriteByte(' ')
		default:
			b.WriteRune(r)
		}
	}
	return strings.TrimSpace(b.String())
}

var kanaDigraphs = map[string]string{
	"キャ": "kya", "キュ": "kyu", "キョ": "kyo", "キェ": "kye",
	"シャ": "sha", "シュ": "shu", "ショ": "sho", "シェ": "she",
	"チャ": "cha", "チュ": "chu", "チョ": "cho", "チェ": "che",
	"ニャ": "nya", "ニュ": "nyu", "ニョ": "nyo", "ニェ": "nye",
	"ヒャ": "hya", "ヒュ": "hyu", "ヒョ": "hyo", "ヒェ": "hye",
	"ミャ": "mya", "ミュ": "myu", "ミョ": "myo", "ミェ": "mye",
	"リャ": "rya", "リュ": "ryu", "リョ": "ryo", "リェ": "rye",
	"ギャ": "gya", "ギュ": "gyu", "ギョ": "gyo", "ギェ": "gye",
	"ジャ": "ja", "ジュ": "ju", "ジョ": "jo", "ジェ": "je",
	"ヂャ": "ja", "ヂュ": "ju", "ヂョ": "jo",
	"ビャ": "bya", "ビュ": "byu", "ビョ": "byo", "ビェ": "bye",
	"ピャ": "pya", "ピュ": "pyu", "ピョ": "pyo", "ピェ": "pye",
	"ファ": "fa", "フィ": "fi", "フェ": "fe", "フォ": "fo", "フュ": "fyu",
	"ティ": "ti", "ディ": "di", "トゥ": "tu", "ドゥ": "du",
	"テュ": "tyu", "デュ": "dyu",
	"ウィ": "wi", "ウェ": "we", "ウォ": "wo",
	"ヴァ": "va", "ヴィ": "vi", "ヴェ": "ve", "ヴォ": "vo", "ヴュ": "vyu",
	"ツァ": "tsa", "ツィ": "tsi", "ツェ": "tse", "ツォ": "tso",
	"クァ": "kwa", "クィ": "kwi", "クェ": "kwe", "クォ": "kwo",
	"グァ": "gwa", "スィ": "si", "ズィ": "zi",
	"イェ": "ye",
}

var kanaMonographs = map[rune]string{
	'ア': "a", 'イ': "i", 'ウ': "u", 'エ': "e", 'オ': "o",
	'ァ': "a", 'ィ': "i", 'ゥ': "u", 'ェ': "e", 'ォ': "o",
	'カ': "ka", 'キ': "ki", 'ク': "ku", 'ケ': "ke", 'コ': "ko",
	'サ': "sa", 'シ': "shi", 'ス': "su", 'セ': "se", 'ソ': "so",
	'タ': "ta", 'チ': "chi", 'ツ': "tsu", 'テ': "te", 'ト': "to",
	'ナ': "na", 'ニ': "ni", 'ヌ': "nu", 'ネ': "ne", 'ノ': "no",
	'ハ': "ha", 'ヒ': "hi", 'フ': "fu", 'ヘ': "he", 'ホ': "ho",
	'マ': "ma", 'ミ': "mi", 'ム': "mu", 'メ': "me", 'モ': "mo",
	'ヤ': "ya", 'ユ': "yu", 'ヨ': "yo",
	'ャ': "ya", 'ュ': "yu", 'ョ': "yo",
	'ラ': "ra", 'リ': "ri", 'ル': "ru", 'レ': "re", 'ロ': "ro",
	'ワ': "wa", 'ヰ': "wi", 'ヱ': "we", 'ヲ': "o",
	'ガ': "ga", 'ギ': "gi", 'グ': "gu", 'ゲ': "ge", 'ゴ': "go",
	'ザ': "za", 'ジ': "ji", 'ズ': "zu", 'ゼ': "ze", 'ゾ': "zo",
	'ダ': "da", 'ヂ': "ji", 'ヅ': "zu", 'デ': "de", 'ド': "do",
	'バ': "ba", 'ビ': "bi", 'ブ': "bu", 'ベ': "be", 'ボ': "bo",
	'パ': "pa", 'ピ': "pi", 'プ': "pu", 'ペ': "pe", 'ポ': "po",
	'ヴ': "vu", 'ヵ': "ka", 'ヶ': "ke",
}

func toKatakanaRune(r rune) rune {
	if r >= 0x3041 && r <= 0x3096 {
		return r + 0x60
	}
	return r
}

func kanaToRomaji(input string) string {
	runes := make([]rune, 0, utf8.RuneCountInString(input))
	for _, r := range input {
		runes = append(runes, toKatakanaRune(r))
	}
	var b strings.Builder
	geminate := false
	lastVowel := rune(0)

	writeRom := func(s string) {
		if geminate && len(s) > 0 {
			if strings.HasPrefix(s, "ch") {
				b.WriteByte('t')
			} else if c := s[0]; c != 'a' && c != 'i' && c != 'u' && c != 'e' && c != 'o' && c != 'n' {
				b.WriteByte(c)
			}
			geminate = false
		}
		b.WriteString(s)
		for i := len(s) - 1; i >= 0; i-- {
			c := s[i]
			if c == 'a' || c == 'i' || c == 'u' || c == 'e' || c == 'o' {
				lastVowel = rune(c)
				break
			}
		}
	}

	for i := 0; i < len(runes); {
		r := runes[i]
		if r == 'ッ' {
			geminate = true
			i++
			continue
		}
		if r == 'ー' {
			if lastVowel != 0 {
				b.WriteRune(lastVowel)
			}
			i++
			continue
		}
		if r == 'ン' {
			geminate = false
			b.WriteByte('n')
			if i+1 < len(runes) {
				next := runes[i+1]
				if nextRom, ok := lookupKanaStart(runes, i+1); ok && len(nextRom) > 0 {
					c := nextRom[0]
					if c == 'a' || c == 'i' || c == 'u' || c == 'e' || c == 'o' || c == 'y' {
						b.WriteByte('\'')
					}
				} else if next == 'ア' || next == 'イ' || next == 'ウ' || next == 'エ' || next == 'オ' {
					b.WriteByte('\'')
				}
			}
			lastVowel = 0
			i++
			continue
		}
		if i+1 < len(runes) {
			pair := string(runes[i : i+2])
			if rom, ok := kanaDigraphs[pair]; ok {
				writeRom(rom)
				i += 2
				continue
			}
		}
		if rom, ok := kanaMonographs[r]; ok {
			writeRom(rom)
			i++
			continue
		}
		geminate = false
		lastVowel = 0
		b.WriteString(normalizeJaPunct(string(r)))
		i++
	}
	return b.String()
}

func lookupKanaStart(runes []rune, idx int) (string, bool) {
	if idx >= len(runes) {
		return "", false
	}
	if idx+1 < len(runes) {
		if rom, ok := kanaDigraphs[string(runes[idx:idx+2])]; ok {
			return rom, true
		}
	}
	rom, ok := kanaMonographs[runes[idx]]
	return rom, ok
}

// Korean Revised Romanization with cross-syllable liaison, nasalization, and liquidization.
var (
	koCho  = []string{"g", "kk", "n", "d", "tt", "r", "m", "b", "pp", "s", "ss", "", "j", "jj", "ch", "k", "t", "p", "h"}
	koJung = []string{"a", "ae", "ya", "yae", "eo", "e", "yeo", "ye", "o", "wa", "wae", "oe", "yo", "u", "wo", "we", "wi", "yu", "eu", "ui", "i"}
	// Representative coda sound at word end or before non-assimilating consonants.
	koJongCoda = []string{"", "k", "k", "k", "n", "n", "n", "t", "l", "k", "m", "l", "l", "l", "p", "l", "m", "p", "p", "t", "t", "ng", "t", "t", "k", "t", "p", "t"}
	// Liaison sound when a single jongseong moves into an empty onset (ㅇ).
	koJongLiaison = []string{"", "g", "kk", "s", "n", "j", "h", "d", "r", "g", "m", "b", "s", "t", "p", "h", "m", "b", "s", "s", "ss", "ng", "j", "ch", "k", "t", "p", "h"}
	// Split double jongseong for liaison (first stays as coda, second moves to next onset).
	koJongDouble = map[int][2]string{
		3:  {"k", "s"}, // ㄳ
		5:  {"n", "j"}, // ㄵ
		6:  {"n", ""},  // ㄶ
		9:  {"l", "g"}, // ㄺ
		10: {"l", "m"}, // ㄻ
		11: {"l", "b"}, // ㄼ
		12: {"l", "s"}, // ㄽ
		13: {"l", "t"}, // ㄾ
		14: {"l", "p"}, // ㄿ
		15: {"l", ""},  // ㅀ
		18: {"p", "s"}, // ㅄ
	}
)

type hangulSyl struct {
	cho, jung, jong int
}

func isHangulSyllable(r rune) bool {
	return r >= 0xAC00 && r <= 0xD7A3
}

func romanizeKoreanSlots(slots []textSlot) ([]string, bool) {
	out := make([]string, len(slots))
	for i, slot := range slots {
		out[i] = romanizeKoreanLine(slot.text)
	}
	return out, true
}

func romanizeKoreanLine(s string) string {
	runes := []rune(s)
	var b strings.Builder
	for i := 0; i < len(runes); {
		if !isHangulSyllable(runes[i]) {
			b.WriteRune(runes[i])
			i++
			continue
		}
		j := i
		for j < len(runes) && isHangulSyllable(runes[j]) {
			j++
		}
		b.WriteString(romanizeHangulRun(runes[i:j]))
		i = j
	}
	return b.String()
}

func romanizeHangulRun(run []rune) string {
	syls := make([]hangulSyl, len(run))
	for i, r := range run {
		off := int(r - 0xAC00)
		syls[i] = hangulSyl{
			cho:  off / 588,
			jung: (off % 588) / 28,
			jong: off % 28,
		}
	}
	var b strings.Builder
	nextOnsetOverride := ""
	for i, sy := range syls {
		onset := koCho[sy.cho]
		if nextOnsetOverride != "" {
			onset = nextOnsetOverride
			nextOnsetOverride = ""
		}
		vowel := koJung[sy.jung]
		coda := koJongCoda[sy.jong]

		if i+1 < len(syls) && sy.jong > 0 {
			nextCho := syls[i+1].cho
			switch {
			case nextCho == 11: // ㅇ: liaison
				if dbl, ok := koJongDouble[sy.jong]; ok {
					coda = dbl[0]
					nextOnsetOverride = dbl[1]
				} else if sy.jong == 21 { // ㅇ keeps ng coda
					coda = "ng"
				} else {
					coda = ""
					nextOnsetOverride = koJongLiaison[sy.jong]
				}
			case nextCho == 18 && sy.jong != 21: // ㅎ: basic aspiration/passthrough
				// Leave default coda.
			case nextCho == 2 || nextCho == 6: // ㄴ, ㅁ: nasalization
				switch coda {
				case "k":
					coda = "ng"
				case "t":
					coda = "n"
				case "p":
					coda = "m"
				case "l":
					if nextCho == 2 { // ㄹ+ㄴ -> ll
						coda = "l"
						nextOnsetOverride = "l"
					}
				case "n":
					// keep
				}
			case nextCho == 5: // ㄹ: liquidization
				if sy.jong == 4 || sy.jong == 8 { // ㄴ+ㄹ or ㄹ+ㄹ -> ll
					coda = "l"
					nextOnsetOverride = "l"
				} else if coda == "k" {
					coda = "ng"
					nextOnsetOverride = "n"
				} else if coda == "p" {
					coda = "m"
					nextOnsetOverride = "n"
				} else if coda == "t" {
					coda = "n"
					nextOnsetOverride = "n"
				}
			case coda == "l" && nextCho == 5:
				nextOnsetOverride = "l"
			}
		}
		b.WriteString(onset)
		b.WriteString(vowel)
		b.WriteString(coda)
	}
	return b.String()
}

func romanizeChineseSlots(slots []textSlot) ([]string, bool) {
	args := getChinesePinyinArgs()
	out := make([]string, len(slots))
	converted := 0
	for i, slot := range slots {
		runes := []rune(slot.text)
		var b strings.Builder
		for j := 0; j < len(runes); {
			if !unicode.In(runes[j], unicode.Han) {
				b.WriteRune(runes[j])
				j++
				continue
			}
			k := j
			for k < len(runes) && unicode.In(runes[k], unicode.Han) {
				k++
			}
			seg := string(runes[j:k])
			pys := pinyin.LazyPinyin(seg, args)
			if len(pys) > 0 {
				converted += len(pys)
				if b.Len() > 0 {
					last, _ := utf8.DecodeLastRuneInString(b.String())
					if !unicode.IsSpace(last) && !isOpeningPunct(last) {
						b.WriteByte(' ')
					}
				}
				b.WriteString(strings.Join(pys, " "))
				if k < len(runes) && !unicode.IsSpace(runes[k]) && !isClosingOrPunct(runes[k]) {
					b.WriteByte(' ')
				}
			} else {
				b.WriteString(seg)
			}
			j = k
		}
		out[i] = strings.TrimSpace(translationSpaceRe.ReplaceAllString(b.String(), " "))
	}
	return out, converted > 0
}

var cyrillicMap = map[rune]string{
	'а': "a", 'б': "b", 'в': "v", 'г': "g", 'д': "d", 'е': "e", 'ё': "yo",
	'ж': "zh", 'з': "z", 'и': "i", 'й': "y", 'к': "k", 'л': "l", 'м': "m",
	'н': "n", 'о': "o", 'п': "p", 'р': "r", 'с': "s", 'т': "t", 'у': "u",
	'ф': "f", 'х': "kh", 'ц': "ts", 'ч': "ch", 'ш': "sh", 'щ': "shch",
	'ъ': "", 'ы': "y", 'ь': "", 'э': "e", 'ю': "yu", 'я': "ya",
	'і': "i", 'ї': "yi", 'є': "ye", 'ґ': "g", 'ў': "u", 'ј': "j",
	'љ': "lj", 'њ': "nj", 'ћ': "c", 'ђ': "dj", 'џ': "dz",
}

func romanizeCyrillicSlots(slots []textSlot) ([]string, bool) {
	return transliterateWithRuneMap(slots, cyrillicMap)
}

var greekMap = map[rune]string{
	'α': "a", 'β': "v", 'γ': "g", 'δ': "d", 'ε': "e", 'ζ': "z", 'η': "i",
	'θ': "th", 'ι': "i", 'κ': "k", 'λ': "l", 'μ': "m", 'ν': "n", 'ξ': "x",
	'ο': "o", 'π': "p", 'ρ': "r", 'σ': "s", 'ς': "s", 'τ': "t", 'υ': "y",
	'φ': "f", 'χ': "ch", 'ψ': "ps", 'ω': "o",
	'ά': "a", 'έ': "e", 'ή': "i", 'ί': "i", 'ό': "o", 'ύ': "y", 'ώ': "o",
	'ϊ': "i", 'ϋ': "y", 'ΐ': "i", 'ΰ': "y",
}

func romanizeGreekSlots(slots []textSlot) ([]string, bool) {
	return transliterateWithRuneMap(slots, greekMap)
}

func transliterateWithRuneMap(slots []textSlot, table map[rune]string) ([]string, bool) {
	out := make([]string, len(slots))
	changed := false
	for i, slot := range slots {
		var b strings.Builder
		for _, r := range slot.text {
			low := unicode.ToLower(r)
			rep, ok := table[low]
			if !ok {
				b.WriteRune(r)
				continue
			}
			changed = true
			if unicode.IsUpper(r) && len(rep) > 0 {
				first, size := utf8.DecodeRuneInString(rep)
				b.WriteRune(unicode.ToUpper(first))
				b.WriteString(rep[size:])
			} else {
				b.WriteString(rep)
			}
		}
		out[i] = strings.TrimSpace(b.String())
	}
	return out, changed
}

var (
	devaIndependentVowels = map[rune]string{
		'अ': "a", 'आ': "aa", 'इ': "i", 'ई': "ee", 'उ': "u", 'ऊ': "oo",
		'ऋ': "ri", 'ए': "e", 'ऐ': "ai", 'ओ': "o", 'औ': "au",
	}
	devaMatras = map[rune]string{
		'ा': "aa", 'ि': "i", 'ी': "ee", 'ु': "u", 'ू': "oo",
		'ृ': "ri", 'े': "e", 'ै': "ai", 'ो': "o", 'ौ': "au",
	}
	devaConsonants = map[rune]string{
		'क': "k", 'ख': "kh", 'ग': "g", 'घ': "gh", 'ङ': "ng",
		'च': "ch", 'छ': "chh", 'ज': "j", 'झ': "jh", 'ञ': "ny",
		'ट': "t", 'ठ': "th", 'ड': "d", 'ढ': "dh", 'ण': "n",
		'त': "t", 'थ': "th", 'द': "d", 'ध': "dh", 'न': "n",
		'प': "p", 'फ': "ph", 'ब': "b", 'भ': "bh", 'म': "m",
		'य': "y", 'र': "r", 'ल': "l", 'व': "v",
		'श': "sh", 'ष': "sh", 'स': "s", 'ह': "h",
		'ळ': "l",
	}
	devaNuktaConsonants = map[rune]string{
		'क': "q", 'ख': "kh", 'ग': "gh", 'ज': "z", 'फ': "f",
	}
)

func romanizeDevanagariSlots(slots []textSlot) ([]string, bool) {
	out := make([]string, len(slots))
	changed := false
	for i, slot := range slots {
		runes := []rune(slot.text)
		var b strings.Builder
		for j := 0; j < len(runes); j++ {
			r := runes[j]
			if r == '़' { // standalone nukta
				continue
			}
			if v, ok := devaIndependentVowels[r]; ok {
				b.WriteString(v)
				changed = true
				continue
			}
			if c, ok := devaConsonants[r]; ok {
				changed = true
				if j+1 < len(runes) && runes[j+1] == '़' {
					if nc, hasNukta := devaNuktaConsonants[r]; hasNukta {
						c = nc
					}
					j++
				}
				b.WriteString(c)
				if j+1 < len(runes) {
					next := runes[j+1]
					if next == '्' { // virama suppresses inherent vowel
						j++
						continue
					}
					if m, isMatra := devaMatras[next]; isMatra {
						b.WriteString(m)
						j++
						continue
					}
					if unicode.In(next, unicode.Devanagari) && next != '।' {
						b.WriteByte('a')
					}
				}
				continue
			}
			switch r {
			case 'ं', 'ँ':
				b.WriteByte('n')
				changed = true
			case 'ः':
				b.WriteByte('h')
				changed = true
			case '्':
				// already consumed
			case '।':
				b.WriteByte('.')
			default:
				b.WriteRune(r)
			}
		}
		out[i] = strings.TrimSpace(b.String())
	}
	return out, changed
}

func countHanRunes(s string) int {
	n := 0
	for _, r := range s {
		if unicode.In(r, unicode.Han) {
			n++
		}
	}
	return n
}

func containsKana(s string) bool {
	for _, r := range s {
		if unicode.In(r, unicode.Hiragana, unicode.Katakana) {
			return true
		}
	}
	return false
}

func containsKanaOrHan(s string) bool {
	for _, r := range s {
		if unicode.In(r, unicode.Hiragana, unicode.Katakana, unicode.Han) {
			return true
		}
	}
	return false
}

func isASCIIAlphaNum(r rune) bool {
	return (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9')
}

func isOpeningPunct(r rune) bool {
	switch r {
	case '(', '[', '{', '"', '\'', '「', '『', '（':
		return true
	default:
		return false
	}
}

func isClosingOrPunct(r rune) bool {
	switch r {
	case '.', ',', '!', '?', ';', ':', ')', ']', '}', '"', '\'', '、', '。', '，', '．', '！', '？', '」', '』', '）', 'ー', '…', '・':
		return true
	default:
		return false
	}
}
