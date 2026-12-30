package amlyrics

import (
	"bytes"
	"encoding/json"
	"encoding/xml"
	"errors"
	"html"
	"io"
	"math"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"unicode"

	"takt/internal/domain"
)

var (
	lrcLineRe            = regexp.MustCompile(`^((?:\[\d+:\d+(?:[.:]\d+)?\])+)(.*)$`)
	lrcTagRe             = regexp.MustCompile(`\[(\d+):(\d+)(?:[.:](\d+))?\]`)
	enhancedStampRe      = regexp.MustCompile(`<(\d+):(\d+)(?:[.:](\d+))?>`)
	doubleClosingStampRe = regexp.MustCompile(`(<(\d+:\d+(?:[.:]\d+)?)>)\s*<(\d+:\d+(?:[.:]\d+)?)>`)
	kugouWordTagRe       = regexp.MustCompile(`<(\d+),(\d+)(?:,\d+)?>([^<]*)`)
	instrumentalNoticeRe = regexp.MustCompile(`(?i)(纯音乐.*欣赏|没有填词的纯音乐|^\s*\[?\s*instrumental(?:\s+only)?\s*\]?\s*$)`)
	kugouCreditRe        = regexp.MustCompile(`(?i)^\s*(?:` +
		`lyrics?(?:\s*by)?|lyricist|words?(?:\s*by)?|written(?:\s*by)?|` +
		`compos(?:ed|er)(?:\s*by)?|music(?:\s*by)?|song(?:\s*by)?|melody(?:\s*by)?|` +
		`arrang(?:ed|er|ement)(?:\s*by)?|` +
		`(?:co-?|executive\s+)?produc(?:ed|er)(?:\s*by)?|` +
		`mix(?:ed|ing|\s+engineer)?(?:\s*by)?|` +
		`master(?:ed|ing|\s+engineer)?(?:\s*by)?|` +
		`record(?:ed|ing|\s+(?:engineer|studio))?(?:\s*by)?|` +
		`engineer(?:ed)?(?:\s*by)?|studio|` +
		`perform(?:ed|er)(?:\s*by)?|` +
		`(?:lead\s+|backing\s+|background\s+)?vocals?|` +
		`singer|artist|featuring|chorus|` +
		`guitar|bass|drums?|piano|keyboards?|synth(?:esizer)?|strings?|violin|cello|` +
		`program(?:med|ming)(?:\s*by)?|instruments?|` +
		`publish(?:ed|er)(?:\s*by)?|label|copyright|license|distributor|` +
		`translat(?:ion|or)|romanization|title|track|album|` +
		`op/sp|sp/op|op|sp|isrc|` +
		`词曲|作词|作曲|填词|谱曲|编曲|词|曲|` +
		`联合制作人|执行制作人|配唱制作人|音乐制作|制作人|制作|` +
		`音乐监制|监制|出品人|出品|发行方|发行|` +
		`演唱|原唱|翻唱|翻自|歌手|唱|` +
		`和声编写|和声|合声|伴唱|` +
		`混音师|混音室|混音|` +
		`母带处理|母带工程|母带后期|母带师|母带|` +
		`人声录音|录音师|录音棚|录音室|录音|` +
		`木吉他|电吉他|吉他|贝斯|鼓|钢琴|键盘|合成器|弦乐编写|弦乐团|弦乐|小提琴|大提琴|声乐指导|` +
		`企划|策划|统筹|文案|封面|宣传|特别鸣谢|鸣谢|版权声明|版权` +
		`)\s*[:：]`)
	kugouByLineRe = regexp.MustCompile(`(?i)^\s*(?:lyrics|words|written|composed|arranged|produced|co-produced|mixed|mastered|recorded|engineered|performed|music|published)\s+by\s+\S`)
	kugouNoticeRe = regexp.MustCompile(`未经许可|著作权|酷狗音乐|腾讯音乐`)
	metaPunctRe   = regexp.MustCompile(`[^\p{L}\p{N}]+`)
)

type timedRun struct {
	text    string
	startMs int64
	endMs   int64
	isBG    bool
	part    *bool
}

// DecodeHTMLEntities decodes HTML character references commonly returned by lyric providers.
func DecodeHTMLEntities(s string) string {
	if !strings.ContainsRune(s, '&') {
		return s
	}
	return html.UnescapeString(s)
}

func isUnspacedRune(r rune) bool {
	return unicode.Is(unicode.Han, r) ||
		unicode.Is(unicode.Hiragana, r) ||
		unicode.Is(unicode.Katakana, r) ||
		unicode.Is(unicode.Hangul, r) ||
		unicode.Is(unicode.Thai, r) ||
		unicode.Is(unicode.Lao, r) ||
		unicode.Is(unicode.Myanmar, r) ||
		unicode.Is(unicode.Khmer, r)
}

func isUnspacedText(s string) bool {
	for _, r := range s {
		if isUnspacedRune(r) {
			return true
		}
	}
	return false
}

func stripClosingStamps(s string) string {
	// Collapse adjacent duplicate timestamps like <00:19.584><00:19.584> produced by some enhanced LRC sources.
	for {
		next := doubleClosingStampRe.ReplaceAllStringFunc(s, func(m string) string {
			sub := doubleClosingStampRe.FindStringSubmatch(m)
			if len(sub) == 4 && sub[2] == sub[3] {
				return sub[1]
			}
			return m
		})
		if next == s {
			return next
		}
		s = next
	}
}

// IsInstrumentalNotice reports whether a lyric body is only an instrumental placeholder message.
func IsInstrumentalNotice(raw string) bool {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return false
	}
	lines := strings.Split(strings.ReplaceAll(trimmed, "\r\n", "\n"), "\n")
	nonEmpty := 0
	for _, ln := range lines {
		t := strings.TrimSpace(ln)
		if t == "" {
			continue
		}
		nonEmpty++
		if nonEmpty > 3 {
			return false
		}
		if !instrumentalNoticeRe.MatchString(t) {
			return false
		}
	}
	return nonEmpty > 0
}

func isKuGouCreditLine(txt string) bool {
	return kugouCreditRe.MatchString(txt) || kugouByLineRe.MatchString(txt) || kugouNoticeRe.MatchString(txt)
}

func normalizeMetaText(s string) string {
	s = strings.ToLower(strings.TrimSpace(noiseParenRe.ReplaceAllString(s, "")))
	s = metaPunctRe.ReplaceAllString(s, " ")
	return strings.TrimSpace(s)
}

func isTrackHeaderLine(txt, trackTitle, trackArtist string) (isFullHeader bool, isTitleOrArtistOnly bool) {
	nt := normalizeMetaText(txt)
	if nt == "" {
		return false, false
	}
	title := normalizeMetaText(trackTitle)
	artist := normalizeMetaText(trackArtist)
	if title != "" && artist != "" && strings.Contains(nt, title) && strings.Contains(nt, artist) {
		return true, true
	}
	if (title != "" && nt == title) || (artist != "" && nt == artist) {
		return false, true
	}
	return false, false
}

// StripKuGouCredits drops leading metadata/credit lines (e.g. "作词 : ...", "Composed by:").
func StripKuGouCredits(lines []Line) []Line {
	return StripKuGouMetadata(lines, "", "")
}

// StripKuGouMetadata drops leading KuGou music name/artist header lines and credit blocks
// before sung lyrics begin.
func StripKuGouMetadata(lines []Line, trackTitle, trackArtist string) []Line {
	if len(lines) == 0 {
		return nil
	}
	limit := min(len(lines), 20)
	firstCredit := -1
	creditSearch := min(len(lines), 4)
	for i := range creditSearch {
		if isKuGouCreditLine(strings.TrimSpace(lines[i].Text)) {
			firstCredit = i
			break
		}
	}
	if firstCredit >= 0 {
		prefixOK := true
		for i := range firstCredit {
			txt := strings.TrimSpace(lines[i].Text)
			if txt == "" {
				continue
			}
			isFull, isPart := isTrackHeaderLine(txt, trackTitle, trackArtist)
			if isFull || isPart {
				continue
			}
			if firstCredit <= 2 && len([]rune(txt)) <= 120 &&
				(lines[0].StartMs <= 5000 || lines[firstCredit].StartMs-lines[0].StartMs <= 5000 || firstCredit == 1) {
				continue
			}
			prefixOK = false
			break
		}
		if prefixOK {
			start := firstCredit
			for start < limit {
				txt := strings.TrimSpace(lines[start].Text)
				if txt == "" || isKuGouCreditLine(txt) {
					start++
					continue
				}
				if isFull, isPart := isTrackHeaderLine(txt, trackTitle, trackArtist); isFull || isPart {
					start++
					continue
				}
				break
			}
			if start >= len(lines) {
				return nil
			}
			return lines[start:]
		}
	}

	start := 0
	strippedAny := false
	headerLimit := min(len(lines), 3)
	for start < headerLimit {
		txt := strings.TrimSpace(lines[start].Text)
		if txt == "" {
			if strippedAny {
				start++
				continue
			}
			break
		}
		isFull, isPart := isTrackHeaderLine(txt, trackTitle, trackArtist)
		if isFull {
			start++
			strippedAny = true
			continue
		}
		if isPart && lines[start].StartMs <= 1500 {
			start++
			strippedAny = true
			continue
		}
		break
	}
	if start >= len(lines) {
		return nil
	}
	return lines[start:]
}

func buildSyllablesFromRuns(runs []timedRun, refText string, spaceDelimited bool, defaultStartMs, defaultEndMs int64) ([]Syllable, string) {
	if len(runs) == 0 {
		return nil, ""
	}
	hasExplicitPartTrue := false
	hasAnyWS := false
	for _, r := range runs {
		if r.part != nil && *r.part {
			hasExplicitPartTrue = true
		}
		if containsSpace(r.text) {
			hasAnyWS = true
		}
	}

	// If provider omitted both whitespace and explicit part flags, try aligning against refText.
	var refPart []bool
	if !hasAnyWS && !hasExplicitPartTrue && strings.TrimSpace(refText) != "" {
		if aligned, ok := inferPartFromReference(runs, refText); ok {
			refPart = aligned
		}
	}

	var out []Syllable
	pendingSpace := false
	for i, r := range runs {
		if r.text == "" {
			continue
		}
		if strings.TrimSpace(r.text) == "" {
			if len(out) > 0 {
				pendingSpace = true
			}
			continue
		}
		leadWS := startsWithSpace(r.text)
		trailWS := endsWithSpace(r.text)
		if (pendingSpace || leadWS) && len(out) > 0 {
			prev := &out[len(out)-1]
			if !endsWithSpace(prev.Text) {
				prev.Text += " "
			}
			prev.Part = false
		}
		pendingSpace = false

		clean := strings.TrimSpace(r.text)
		sMs := r.startMs
		if sMs < 0 {
			sMs = defaultStartMs
		}
		eMs := r.endMs
		if eMs < sMs {
			eMs = max(defaultEndMs, sMs)
		}

		isPart := false
		if i < len(runs)-1 {
			nextRaw := runs[i+1].text
			nextLeadWS := startsWithSpace(nextRaw) || strings.TrimSpace(nextRaw) == ""
			nextClean := strings.TrimSpace(nextRaw)
			unspacedPair := isUnspacedText(clean) && isUnspacedText(nextClean)
			switch {
			case trailWS || nextLeadWS:
				isPart = false
			case r.part != nil && *r.part:
				isPart = true
			case refPart != nil:
				isPart = refPart[i]
			case unspacedPair:
				isPart = true
			case spaceDelimited || (hasAnyWS && !hasExplicitPartTrue):
				// Source signals word boundaries with whitespace (TTML, Enhanced/Karaoke LRC, or whitespace-delimited KPoe).
				isPart = true
			case r.part != nil:
				isPart = *r.part
			default:
				isPart = false
			}
		}

		txt := clean
		if i < len(runs)-1 && !isPart {
			nextClean := strings.TrimSpace(runs[i+1].text)
			if !(isUnspacedText(clean) && isUnspacedText(nextClean) && !trailWS) {
				txt += " "
			}
		}
		out = append(out, Syllable{
			Text:       txt,
			StartMs:    sMs,
			EndMs:      max(eMs, sMs),
			Part:       isPart,
			Background: r.isBG,
		})
	}
	finalizeSyllableSpaces(out)
	sanitizeSyllableTimings(out, defaultEndMs)
	var sb strings.Builder
	for _, sy := range out {
		sb.WriteString(sy.Text)
	}
	return out, strings.TrimSpace(sb.String())
}

const (
	minSmoothSyllableMs      = int64(140)
	defaultMissingSyllableMs = int64(240)
	maxMissingSyllableMs     = int64(800)
	enhancedTailMs           = int64(800)
	enhancedMaxLastWordMs    = int64(4000)
)

// sanitizeSyllableTimings repairs zero-duration or degenerate micro-duration syllable
// stamps so sweeps progress smoothly instead of snapping instantaneously.
func sanitizeSyllableTimings(syls []Syllable, lineEndMs int64) {
	for i := range syls {
		limit := lineEndMs
		if i+1 < len(syls) && syls[i+1].StartMs > syls[i].StartMs {
			limit = syls[i+1].StartMs
		}
		if syls[i].EndMs <= syls[i].StartMs {
			if limit > syls[i].StartMs {
				syls[i].EndMs = min(limit, syls[i].StartMs+maxMissingSyllableMs)
			} else {
				syls[i].EndMs = syls[i].StartMs + defaultMissingSyllableMs
			}
			continue
		}
		if dur := syls[i].EndMs - syls[i].StartMs; dur < minSmoothSyllableMs && limit > syls[i].EndMs {
			syls[i].EndMs = min(limit, syls[i].StartMs+minSmoothSyllableMs)
		}
	}
}

func inferPartFromReference(runs []timedRun, refText string) ([]bool, bool) {
	ref := strings.TrimSpace(refText)
	pos := 0
	part := make([]bool, len(runs))
	for i, r := range runs {
		tok := strings.TrimSpace(r.text)
		if tok == "" {
			continue
		}
		idx := strings.Index(ref[pos:], tok)
		if idx < 0 {
			return nil, false
		}
		gap := ref[pos : pos+idx]
		if i > 0 && containsSpace(gap) {
			part[i-1] = false
		} else if i > 0 {
			part[i-1] = true
		}
		pos += idx + len(tok)
	}
	return part, true
}

// ParseTTMLTime parses TTML timestamps such as "01:23.456", "1:02:03.5", "45.2s", "1200ms", or "2m".
func ParseTTMLTime(raw string) (int64, bool) {
	s := strings.TrimSpace(raw)
	if s == "" {
		return 0, false
	}
	lower := strings.ToLower(s)
	switch {
	case strings.HasSuffix(lower, "ms"):
		v, err := strconv.ParseFloat(strings.TrimSpace(lower[:len(lower)-2]), 64)
		if err != nil || math.IsNaN(v) || math.IsInf(v, 0) || v < 0 {
			return 0, false
		}
		return int64(math.Round(v)), true
	case strings.HasSuffix(lower, "s"):
		v, err := strconv.ParseFloat(strings.TrimSpace(lower[:len(lower)-1]), 64)
		if err != nil || math.IsNaN(v) || math.IsInf(v, 0) || v < 0 {
			return 0, false
		}
		return int64(math.Round(v * 1000)), true
	case strings.HasSuffix(lower, "m"):
		v, err := strconv.ParseFloat(strings.TrimSpace(lower[:len(lower)-1]), 64)
		if err != nil || math.IsNaN(v) || math.IsInf(v, 0) || v < 0 {
			return 0, false
		}
		return int64(math.Round(v * 60000)), true
	case strings.HasSuffix(lower, "h"):
		v, err := strconv.ParseFloat(strings.TrimSpace(lower[:len(lower)-1]), 64)
		if err != nil || math.IsNaN(v) || math.IsInf(v, 0) || v < 0 {
			return 0, false
		}
		return int64(math.Round(v * 3600000)), true
	}

	parts := strings.Split(s, ":")
	switch len(parts) {
	case 1:
		v, err := strconv.ParseFloat(parts[0], 64)
		if err != nil || math.IsNaN(v) || math.IsInf(v, 0) || v < 0 {
			return 0, false
		}
		return int64(math.Round(v * 1000)), true
	case 2:
		m, err1 := strconv.ParseFloat(parts[0], 64)
		sec, err2 := strconv.ParseFloat(parts[1], 64)
		if err1 != nil || err2 != nil || m < 0 || sec < 0 {
			return 0, false
		}
		return int64(math.Round((m*60 + sec) * 1000)), true
	case 3:
		h, err1 := strconv.ParseFloat(parts[0], 64)
		m, err2 := strconv.ParseFloat(parts[1], 64)
		sec, err3 := strconv.ParseFloat(parts[2], 64)
		if err1 != nil || err2 != nil || err3 != nil || h < 0 || m < 0 || sec < 0 {
			return 0, false
		}
		return int64(math.Round((h*3600 + m*60 + sec) * 1000)), true
	default:
		return 0, false
	}
}

func attrVal(attrs []xml.Attr, localNames ...string) string {
	for _, a := range attrs {
		for _, want := range localNames {
			if strings.EqualFold(a.Name.Local, want) {
				return a.Value
			}
		}
	}
	return ""
}

// ParseTTML parses Apple Music / iTunes TTML lyrics using pure-Go encoding/xml.
func ParseTTML(raw string) (*SourceResult, error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return nil, errors.New("empty TTML")
	}
	dec := xml.NewDecoder(strings.NewReader(trimmed))

	agents := make(map[string]string)
	var songwriters []string
	seenWriter := make(map[string]struct{})
	translations := make(map[string]string)
	transliterations := make(map[string]string)
	var lines []Line
	var language string
	var translationLang string
	hasAnyWordSync := false

	type spanFrame struct {
		isBG          bool
		skip          bool
		hasBegin      bool
		hasTimedChild bool
		startMs       int64
		endMs         int64
		text          strings.Builder
	}

	var (
		inSongwriter bool
		swBuf        strings.Builder

		inTranslations     bool
		inTransliterations bool
		inAltText          bool
		altTextFor         string
		altTextBuf         strings.Builder

		inBody         bool
		divCount       int
		divLineSeen    bool
		inP            bool
		curLine        Line
		curKey         string
		spanStack      []spanFrame
		pendingSpace   bool
		pendingBGSpace bool
		leadRuns       []timedRun
		bgRuns         []timedRun
		rawPlainBuf    strings.Builder
		bgPlainBuf     strings.Builder
		lineKeys       []string
	)

	pushRun := func(target *[]timedRun, pending *bool, rawTxt string, startMs, endMs int64, isBG bool) {
		if rawTxt == "" {
			return
		}
		if *pending && len(*target) > 0 {
			prev := &(*target)[len(*target)-1]
			if !endsWithSpace(prev.text) {
				prev.text += " "
			}
		}
		*pending = false
		if strings.TrimSpace(rawTxt) == "" {
			if len(*target) > 0 {
				prev := &(*target)[len(*target)-1]
				if !endsWithSpace(prev.text) {
					prev.text += " "
				}
			}
			return
		}
		*target = append(*target, timedRun{
			text:    rawTxt,
			startMs: startMs,
			endMs:   max(endMs, startMs),
			isBG:    isBG,
		})
	}

	for {
		tok, err := dec.Token()
		if err == io.EOF {
			break
		}
		if err != nil {
			return nil, err
		}

		switch t := tok.(type) {
		case xml.StartElement:
			name := strings.ToLower(t.Name.Local)
			switch name {
			case "tt":
				if lang := attrVal(t.Attr, "lang"); lang != "" {
					language = lang
				}
			case "agent":
				id := strings.TrimSpace(attrVal(t.Attr, "id"))
				typ := strings.TrimSpace(attrVal(t.Attr, "type"))
				if id != "" {
					agents[id] = typ
				}
			case "songwriter":
				inSongwriter = true
				swBuf.Reset()
			case "translations":
				inTranslations = true
			case "translation":
				if inTranslations && translationLang == "" {
					translationLang = strings.TrimSpace(attrVal(t.Attr, "lang"))
				}
			case "transliterations":
				inTransliterations = true
			case "text":
				if inTranslations || inTransliterations {
					inAltText = true
					altTextFor = strings.TrimSpace(attrVal(t.Attr, "for"))
					altTextBuf.Reset()
				}
			case "body":
				inBody = true
			case "div":
				if inBody {
					divCount++
					divLineSeen = false
				}
			case "p":
				if !inBody {
					continue
				}
				inP = true
				startMs, okStart := ParseTTMLTime(attrVal(t.Attr, "begin"))
				endMs, okEnd := ParseTTMLTime(attrVal(t.Attr, "end"))
				if !okStart {
					startMs = 0
				}
				if !okEnd {
					endMs = startMs
				}
				curLine = Line{
					StartMs:        startMs,
					EndMs:          endMs,
					Agent:          strings.TrimSpace(attrVal(t.Attr, "agent")),
					ParagraphBreak: divCount > 1 && !divLineSeen,
				}
				curKey = strings.TrimSpace(attrVal(t.Attr, "key"))
				spanStack = spanStack[:0]
				pendingSpace = false
				pendingBGSpace = false
				leadRuns = leadRuns[:0]
				bgRuns = bgRuns[:0]
				rawPlainBuf.Reset()
				bgPlainBuf.Reset()
			case "span":
				if !inP {
					continue
				}
				role := strings.ToLower(strings.TrimSpace(attrVal(t.Attr, "role")))
				isBG := role == "x-bg"
				isSkip := role == "x-translation" || role == "x-roman"
				parentSkip := len(spanStack) > 0 && spanStack[len(spanStack)-1].skip
				bStr := attrVal(t.Attr, "begin")
				eStr := attrVal(t.Attr, "end")
				sMs, okS := ParseTTMLTime(bStr)
				eMs, okE := ParseTTMLTime(eStr)
				if !okS {
					sMs = curLine.StartMs
				}
				if !okE {
					eMs = curLine.EndMs
				}
				if okS && !isSkip && !parentSkip && len(spanStack) > 0 {
					for i := len(spanStack) - 1; i >= 0; i-- {
						if spanStack[i].hasBegin {
							spanStack[i].hasTimedChild = true
							break
						}
					}
				}
				spanStack = append(spanStack, spanFrame{
					isBG:     isBG,
					skip:     isSkip || parentSkip,
					hasBegin: okS,
					startMs:  sMs,
					endMs:    eMs,
				})
			}

		case xml.CharData:
			txt := string(t)
			if inSongwriter {
				swBuf.WriteString(txt)
				continue
			}
			if inAltText {
				altTextBuf.WriteString(txt)
				continue
			}
			if !inP {
				continue
			}
			if len(spanStack) > 0 && spanStack[len(spanStack)-1].skip {
				continue
			}
			inBG := false
			for i := range spanStack {
				if spanStack[i].isBG {
					inBG = true
					break
				}
			}
			if len(spanStack) > 0 {
				top := &spanStack[len(spanStack)-1]
				if top.hasBegin {
					top.text.WriteString(txt)
				} else if inBG {
					bgPlainBuf.WriteString(txt)
					if containsSpace(txt) && len(bgRuns) > 0 {
						pendingBGSpace = true
					}
				} else {
					rawPlainBuf.WriteString(txt)
					if containsSpace(txt) && len(leadRuns) > 0 {
						pendingSpace = true
					}
				}
			} else {
				rawPlainBuf.WriteString(txt)
				if containsSpace(txt) && len(leadRuns) > 0 {
					pendingSpace = true
				}
			}

		case xml.EndElement:
			name := strings.ToLower(t.Name.Local)
			switch name {
			case "songwriter":
				if inSongwriter {
					inSongwriter = false
					w := strings.TrimSpace(swBuf.String())
					if w != "" {
						if _, dup := seenWriter[w]; !dup {
							seenWriter[w] = struct{}{}
							songwriters = append(songwriters, w)
						}
					}
				}
			case "text":
				if inAltText {
					inAltText = false
					val := strings.TrimSpace(altTextBuf.String())
					if altTextFor != "" && val != "" {
						if inTranslations {
							if _, exists := translations[altTextFor]; !exists {
								translations[altTextFor] = val
							}
						} else if inTransliterations {
							if _, exists := transliterations[altTextFor]; !exists {
								transliterations[altTextFor] = val
							}
						}
					}
				}
			case "translations":
				inTranslations = false
			case "transliterations":
				inTransliterations = false
			case "body":
				inBody = false
			case "span":
				if !inP || len(spanStack) == 0 {
					continue
				}
				top := spanStack[len(spanStack)-1]
				spanStack = spanStack[:len(spanStack)-1]
				inBG := top.isBG
				for i := range spanStack {
					if spanStack[i].isBG {
						inBG = true
						break
					}
				}
				if !top.skip && top.hasBegin && !top.hasTimedChild {
					chunk := top.text.String()
					if inBG {
						pushRun(&bgRuns, &pendingBGSpace, chunk, top.startMs, top.endMs, true)
					} else {
						pushRun(&leadRuns, &pendingSpace, chunk, top.startMs, top.endMs, false)
					}
				} else if !top.skip && containsSpace(top.text.String()) {
					if inBG && len(bgRuns) > 0 {
						pendingBGSpace = true
					} else if !inBG && len(leadRuns) > 0 {
						pendingSpace = true
					}
				}
			case "p":
				if !inP {
					continue
				}
				inP = false
				if len(leadRuns) > 0 {
					syls, text := buildSyllablesFromRuns(leadRuns, "", true, curLine.StartMs, curLine.EndMs)
					curLine.Syllables = syls
					curLine.Text = text
					curLine.IsWordSynced = true
					hasAnyWordSync = true
					if curLine.StartMs == 0 && len(syls) > 0 {
						curLine.StartMs = syls[0].StartMs
					}
					if len(syls) > 0 {
						lastEnd := syls[len(syls)-1].EndMs
						if lastEnd > curLine.EndMs {
							curLine.EndMs = lastEnd
						}
					}
				} else {
					curLine.Text = normalizeWS(rawPlainBuf.String())
				}

				if len(bgRuns) > 0 {
					bgSyls, _ := buildSyllablesFromRuns(bgRuns, "", true, curLine.StartMs, curLine.EndMs)
					stripBGParens(bgSyls)
					finalizeSyllableSpaces(bgSyls)
					var sb strings.Builder
					for _, sy := range bgSyls {
						sb.WriteString(sy.Text)
					}
					curLine.BackgroundSyllables = bgSyls
					curLine.BackgroundText = strings.TrimSpace(sb.String())
					if len(bgSyls) > 0 {
						curLine.BackgroundStartMs = bgSyls[0].StartMs
						curLine.BackgroundEndMs = bgSyls[len(bgSyls)-1].EndMs
					}
				} else if bgRaw := normalizeWS(bgPlainBuf.String()); bgRaw != "" {
					curLine.BackgroundText = strings.TrimSpace(strings.TrimSuffix(strings.TrimPrefix(bgRaw, "("), ")"))
					curLine.BackgroundStartMs = curLine.StartMs
					curLine.BackgroundEndMs = curLine.EndMs
				}

				if curLine.Text == "" && curLine.BackgroundText == "" {
					continue
				}
				if curLine.Text == "" && curLine.BackgroundText != "" {
					curLine.Text = curLine.BackgroundText
					curLine.Syllables = curLine.BackgroundSyllables
					curLine.IsBackground = true
					if len(curLine.Syllables) > 0 {
						curLine.IsWordSynced = true
						hasAnyWordSync = true
					}
					curLine.BackgroundText = ""
					curLine.BackgroundSyllables = nil
					curLine.BackgroundStartMs = 0
					curLine.BackgroundEndMs = 0
				}
				curLine.RTL = IsRTL(curLine.Text)
				divLineSeen = true
				lines = append(lines, curLine)
				lineKeys = append(lineKeys, curKey)
			}
		}
	}

	if len(lines) == 0 {
		return nil, errors.New("TTML contains no lyric lines")
	}

	for i := range lines {
		if k := lineKeys[i]; k != "" {
			if tr, ok := translations[k]; ok {
				lines[i].Translation = tr
			}
			if tl, ok := transliterations[k]; ok {
				lines[i].Transliteration = tl
			}
		}
		if lines[i].EndMs <= lines[i].StartMs {
			if nextStart, ok := nextDistinctStartMs(lines, i); ok {
				lines[i].EndMs = nextStart
			} else {
				lines[i].EndMs = lines[i].StartMs + 5000
			}
		}
	}

	CalculateLineAlignments(lines, agents)

	var plain strings.Builder
	for i, ln := range lines {
		if i > 0 {
			plain.WriteByte('\n')
		}
		plain.WriteString(ln.Text)
	}

	isLineSynced := !hasAnyWordSync && hasSyncedTimestamps(lines)
	return &SourceResult{
		Provider:            "TTML",
		Lines:               lines,
		PlainText:           plain.String(),
		IsWordSynced:        hasAnyWordSync,
		IsLineSynced:        hasAnyWordSync || isLineSynced,
		Songwriters:         songwriters,
		Language:            language,
		TranslationLanguage: translationLang,
	}, nil
}

func startsWithSpace(s string) bool {
	for _, r := range s {
		return unicode.IsSpace(r)
	}
	return false
}

func endsWithSpace(s string) bool {
	var last rune
	has := false
	for _, r := range s {
		last = r
		has = true
	}
	return has && unicode.IsSpace(last)
}

func containsSpace(s string) bool {
	for _, r := range s {
		if unicode.IsSpace(r) {
			return true
		}
	}
	return false
}

func normalizeSyllableSpaces(syls []Syllable) string {
	for i := range syls {
		if i < len(syls)-1 && !syls[i].Part && !endsWithSpace(syls[i].Text) && !startsWithSpace(syls[i+1].Text) {
			if !(ContainsCJK(syls[i].Text) && ContainsCJK(syls[i+1].Text)) {
				syls[i].Text += " "
			}
		}
	}
	finalizeSyllableSpaces(syls)
	var sb strings.Builder
	for _, sy := range syls {
		sb.WriteString(sy.Text)
	}
	return strings.TrimSpace(sb.String())
}

func finalizeSyllableSpaces(syls []Syllable) {
	for i := range syls {
		if i == len(syls)-1 {
			syls[i].Text = strings.TrimRight(syls[i].Text, " \t\n")
			syls[i].Part = false
		}
	}
}

func stripBGParens(syls []Syllable) {
	if len(syls) == 0 {
		return
	}
	syls[0].Text = strings.TrimLeft(syls[0].Text, "(")
	last := len(syls) - 1
	syls[last].Text = strings.TrimRight(syls[last].Text, ")")
}

func normalizeWS(s string) string {
	return strings.Join(strings.Fields(s), " ")
}

func hasSyncedTimestamps(lines []Line) bool {
	for _, ln := range lines {
		if ln.StartMs > 0 || ln.EndMs > 0 {
			return true
		}
	}
	return false
}

// CalculateLineAlignments mirrors binimum/am-lyrics duet alignment with the 85% flip rule.
func CalculateLineAlignments(lines []Line, agents map[string]string) {
	var primaryAgent string
	agentCounts := make(map[string]int)
	totalWithAgent := 0
	for _, ln := range lines {
		if ln.Agent == "" {
			continue
		}
		if primaryAgent == "" {
			primaryAgent = ln.Agent
		}
		agentCounts[ln.Agent]++
		totalWithAgent++
	}
	if len(agentCounts) <= 1 || totalWithAgent == 0 {
		return
	}
	// If the first agent is explicitly a group/other or accounts for <15%, choose the dominant agent.
	if typ := strings.ToLower(agents[primaryAgent]); typ == "other" || float64(agentCounts[primaryAgent])/float64(totalWithAgent) < 0.15 {
		bestCount := -1
		for id, cnt := range agentCounts {
			if cnt > bestCount {
				bestCount = cnt
				primaryAgent = id
			}
		}
	}
	for i := range lines {
		if lines[i].Agent != "" && lines[i].Agent != primaryAgent {
			lines[i].OppositeTurn = true
		}
	}
	oppCount := 0
	for _, ln := range lines {
		if ln.OppositeTurn {
			oppCount++
		}
	}
	if float64(oppCount)/float64(totalWithAgent) > 0.85 {
		for i := range lines {
			if lines[i].Agent != "" {
				lines[i].OppositeTurn = !lines[i].OppositeTurn
			}
		}
	}
}

// ParseLrcRedJSON parses lrc.red /s/<isrc>.song.json payloads, preferring embedded TTML.
func ParseLrcRedJSON(raw []byte) (*SourceResult, error) {
	var song struct {
		Source      string   `json:"source"`
		Songwriters []string `json:"songwriters"`
		Lyrics      struct {
			Sync  string `json:"sync"`
			Lines []struct {
				Text  string  `json:"text"`
				Begin float64 `json:"begin"`
				End   float64 `json:"end"`
				Voice string  `json:"voice"`
				Words [][]struct {
					Text  string  `json:"text"`
					Begin float64 `json:"begin"`
					End   float64 `json:"end"`
				} `json:"words"`
			} `json:"lines"`
		} `json:"lyrics"`
	}
	if err := json.Unmarshal(raw, &song); err != nil {
		return nil, err
	}
	if strings.TrimSpace(song.Source) != "" {
		if parsed, err := ParseTTML(song.Source); err == nil && len(parsed.Lines) > 0 {
			parsed.Provider = "lrc.red"
			if len(song.Songwriters) > 0 {
				parsed.Songwriters = song.Songwriters
			}
			return parsed, nil
		}
	}

	var lines []Line
	wordSynced := strings.EqualFold(song.Lyrics.Sync, "word")
	hasWord := false
	for _, entry := range song.Lyrics.Lines {
		txt := strings.TrimSpace(entry.Text)
		if txt == "" {
			continue
		}
		startMs := secondsToMs(entry.Begin, 0)
		endMs := secondsToMs(entry.End, startMs)
		ln := Line{
			Text:         txt,
			StartMs:      startMs,
			EndMs:        max(endMs, startMs),
			Agent:        strings.TrimSpace(entry.Voice),
			OppositeTurn: strings.EqualFold(strings.TrimSpace(entry.Voice), "b"),
			RTL:          IsRTL(txt),
		}
		if wordSynced && len(entry.Words) > 0 {
			for wi, word := range entry.Words {
				for si, sy := range word {
					part := si < len(word)-1
					sTxt := sy.Text
					if !part && wi < len(entry.Words)-1 && !strings.HasSuffix(sTxt, " ") {
						sTxt += " "
					}
					ln.Syllables = append(ln.Syllables, Syllable{
						Text:    sTxt,
						StartMs: secondsToMs(sy.Begin, startMs),
						EndMs:   secondsToMs(sy.End, endMs),
						Part:    part,
					})
				}
			}
			if len(ln.Syllables) > 0 {
				normText := normalizeSyllableSpaces(ln.Syllables)
				if normText != "" {
					ln.Text = normText
				}
				sanitizeSyllableTimings(ln.Syllables, ln.EndMs)
				ln.IsWordSynced = true
				hasWord = true
			}
		}
		lines = append(lines, ln)
	}
	if len(lines) == 0 {
		return nil, errors.New("lrc.red payload contains no lyric lines")
	}
	var plain strings.Builder
	for i, ln := range lines {
		if i > 0 {
			plain.WriteByte('\n')
		}
		plain.WriteString(ln.Text)
	}
	return &SourceResult{
		Provider:     "lrc.red",
		Lines:        lines,
		PlainText:    plain.String(),
		IsWordSynced: hasWord,
		IsLineSynced: hasWord || hasSyncedTimestamps(lines),
		Songwriters:  song.Songwriters,
	}, nil
}

// ParseKPoeJSON parses LyricsPlus / KPoe v2 JSON responses.
func ParseKPoeJSON(raw []byte) (*SourceResult, error) {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 {
		return nil, errors.New("empty KPoe JSON")
	}
	type kpoeSyllable struct {
		Time         int64  `json:"time"`
		Duration     int64  `json:"duration"`
		Text         string `json:"text"`
		Part         *bool  `json:"part"`
		IsPartOfWord *bool  `json:"isPartOfWord"`
		IsBackground bool   `json:"isBackground"`
	}
	type kpoeLine struct {
		Time        int64          `json:"time"`
		Duration    int64          `json:"duration"`
		Text        string         `json:"text"`
		Syllabus    []kpoeSyllable `json:"syllabus"`
		Words       []kpoeSyllable `json:"words"`
		Translation *struct {
			Text string `json:"text"`
		} `json:"translation"`
		Transliteration *struct {
			Text string `json:"text"`
		} `json:"transliteration"`
		Element json.RawMessage `json:"element"`
	}
	type kpoePayload struct {
		Type   string     `json:"type"`
		Lyrics []kpoeLine `json:"lyrics"`
		Data   *struct {
			Type   string     `json:"type"`
			Lyrics []kpoeLine `json:"lyrics"`
		} `json:"data"`
		Metadata struct {
			Source      string   `json:"source"`
			Provider    string   `json:"provider"`
			SongWriters []string `json:"songWriters"`
			Language    string   `json:"language"`
			Agents      map[string]struct {
				Type string `json:"type"`
			} `json:"agents"`
		} `json:"metadata"`
	}

	var p kpoePayload
	if err := json.Unmarshal(trimmed, &p); err != nil {
		return nil, err
	}
	entries := p.Lyrics
	typ := p.Type
	if len(entries) == 0 && p.Data != nil {
		entries = p.Data.Lyrics
		if typ == "" {
			typ = p.Data.Type
		}
	}
	if len(entries) == 0 {
		return nil, errors.New("KPoe payload has no lyrics")
	}

	provider := strings.TrimSpace(p.Metadata.Source)
	if provider == "" {
		provider = strings.TrimSpace(p.Metadata.Provider)
	}
	if provider == "" {
		provider = "LyricsPlus"
	}

	agents := make(map[string]string, len(p.Metadata.Agents))
	for id, ag := range p.Metadata.Agents {
		agents[id] = ag.Type
	}

	isLineOnly := strings.EqualFold(typ, "Line")
	hasWord := false
	var lines []Line
	for _, e := range entries {
		sylsRaw := e.Syllabus
		if len(sylsRaw) == 0 {
			sylsRaw = e.Words
		}
		startMs := e.Time
		endMs := e.Time + max(e.Duration, 0)
		agent := ""
		elemBG := false
		elemOpp := false
		elRaw := bytes.TrimSpace(e.Element)
		if len(elRaw) > 0 {
			switch elRaw[0] {
			case '{':
				var elObj struct {
					Singer       string `json:"singer"`
					IsBackground bool   `json:"isBackground"`
				}
				if json.Unmarshal(elRaw, &elObj) == nil {
					agent = strings.TrimSpace(elObj.Singer)
					elemBG = elObj.IsBackground
				}
			case '[':
				var elArr []string
				if json.Unmarshal(elRaw, &elArr) == nil {
					for _, tag := range elArr {
						low := strings.ToLower(strings.TrimSpace(tag))
						if low == "opposite" {
							elemOpp = true
						} else if low == "bg" || low == "background" {
							elemBG = true
						}
					}
				}
			}
		}
		ln := Line{
			StartMs:      startMs,
			EndMs:        endMs,
			Agent:        agent,
			OppositeTurn: elemOpp,
			IsBackground: elemBG,
		}
		if e.Translation != nil {
			ln.Translation = strings.TrimSpace(DecodeHTMLEntities(e.Translation.Text))
		}
		if e.Transliteration != nil {
			ln.Transliteration = strings.TrimSpace(DecodeHTMLEntities(e.Transliteration.Text))
		}

		if !isLineOnly && len(sylsRaw) > 0 {
			var leadRuns, bgRuns []timedRun
			for _, sy := range sylsRaw {
				txt := DecodeHTMLEntities(sy.Text)
				if txt == "" {
					continue
				}
				var partPtr *bool
				if sy.Part != nil {
					v := *sy.Part
					partPtr = &v
				} else if sy.IsPartOfWord != nil {
					v := *sy.IsPartOfWord
					partPtr = &v
				}
				syEnd := sy.Time + max(sy.Duration, 0)
				run := timedRun{
					text:    txt,
					startMs: sy.Time,
					endMs:   max(syEnd, sy.Time),
					isBG:    sy.IsBackground || elemBG,
					part:    partPtr,
				}
				if run.isBG {
					bgRuns = append(bgRuns, run)
				} else {
					leadRuns = append(leadRuns, run)
				}
			}
			refText := DecodeHTMLEntities(e.Text)
			if len(leadRuns) > 0 {
				syls, text := buildSyllablesFromRuns(leadRuns, refText, false, startMs, endMs)
				if len(syls) > 0 {
					ln.Syllables = syls
					ln.Text = text
					ln.IsWordSynced = true
					hasWord = true
				}
			}
			if len(bgRuns) > 0 {
				bgSyls, bgText := buildSyllablesFromRuns(bgRuns, "", false, startMs, endMs)
				if len(bgSyls) > 0 {
					ln.BackgroundSyllables = bgSyls
					ln.BackgroundText = bgText
					ln.BackgroundStartMs = bgSyls[0].StartMs
					ln.BackgroundEndMs = bgSyls[len(bgSyls)-1].EndMs
				}
			}
		}
		if ln.Text == "" && ln.BackgroundText != "" {
			ln.Text = ln.BackgroundText
			ln.Syllables = ln.BackgroundSyllables
			ln.IsBackground = true
			if len(ln.Syllables) > 0 {
				ln.IsWordSynced = true
				hasWord = true
			}
			ln.BackgroundText = ""
			ln.BackgroundSyllables = nil
			ln.BackgroundStartMs = 0
			ln.BackgroundEndMs = 0
		}
		if ln.Text == "" {
			ln.Text = strings.TrimSpace(DecodeHTMLEntities(e.Text))
		}
		if ln.Text == "" {
			continue
		}
		if ln.EndMs <= ln.StartMs {
			_, maxEnd := lineTimeBounds(ln)
			if maxEnd > ln.StartMs {
				ln.EndMs = maxEnd
			}
		}
		ln.RTL = IsRTL(ln.Text)
		lines = append(lines, ln)
	}
	if len(lines) == 0 {
		return nil, errors.New("KPoe payload yielded no non-empty lines")
	}
	for i := range lines {
		if lines[i].EndMs <= lines[i].StartMs {
			if nextStart, ok := nextDistinctStartMs(lines, i); ok {
				lines[i].EndMs = nextStart
			} else {
				lines[i].EndMs = lines[i].StartMs + 5000
			}
		}
	}
	CalculateLineAlignments(lines, agents)

	var plain strings.Builder
	for i, ln := range lines {
		if i > 0 {
			plain.WriteByte('\n')
		}
		plain.WriteString(ln.Text)
	}
	return &SourceResult{
		Provider:     provider,
		Lines:        lines,
		PlainText:    plain.String(),
		IsWordSynced: hasWord,
		IsLineSynced: hasWord || hasSyncedTimestamps(lines),
		Songwriters:  p.Metadata.SongWriters,
		Language:     p.Metadata.Language,
	}, nil
}

// ParseLRC parses standard LRC timestamped lyrics into sorted Line entries.
func ParseLRC(raw string) []Line {
	var lines []Line
	pendingBreak := false
	for _, rawLine := range strings.Split(strings.ReplaceAll(raw, "\r\n", "\n"), "\n") {
		rawLine = strings.TrimSpace(rawLine)
		if rawLine == "" {
			if len(lines) > 0 {
				pendingBreak = true
			}
			continue
		}
		m := lrcLineRe.FindStringSubmatch(rawLine)
		if len(m) != 3 {
			continue
		}
		txt := strings.TrimSpace(m[2])
		if txt == "" {
			if len(lines) > 0 {
				pendingBreak = true
			}
			continue
		}
		tags := lrcTagRe.FindAllStringSubmatch(m[1], -1)
		for ti, tg := range tags {
			mins, _ := strconv.ParseInt(tg[1], 10, 64)
			secs, _ := strconv.ParseInt(tg[2], 10, 64)
			ms := int64(0)
			if tg[3] != "" {
				frac := tg[3]
				switch len(frac) {
				case 1:
					ms, _ = strconv.ParseInt(frac+"00", 10, 64)
				case 2:
					ms, _ = strconv.ParseInt(frac+"0", 10, 64)
				default:
					ms, _ = strconv.ParseInt(frac[:3], 10, 64)
				}
			}
			startMs := mins*60000 + secs*1000 + ms
			lines = append(lines, Line{
				Text:           txt,
				StartMs:        startMs,
				ParagraphBreak: pendingBreak && ti == 0,
				RTL:            IsRTL(txt),
			})
		}
		pendingBreak = false
	}
	sort.SliceStable(lines, func(i, j int) bool {
		return lines[i].StartMs < lines[j].StartMs
	})
	for i := range lines {
		if nextStart, ok := nextDistinctStartMs(lines, i); ok {
			lines[i].EndMs = nextStart
		} else {
			lines[i].EndMs = lines[i].StartMs + 5000
		}
	}
	return lines
}

func nextDistinctStartMs(lines []Line, idx int) (int64, bool) {
	if idx < 0 || idx >= len(lines) {
		return 0, false
	}
	cur := lines[idx].StartMs
	for j := idx + 1; j < len(lines); j++ {
		if lines[j].StartMs > cur {
			return lines[j].StartMs, true
		}
	}
	return 0, false
}

// FromSyncedLines wraps domain.LyricLine entries into an am-lyrics SourceResult.
func FromSyncedLines(provider string, in []domain.LyricLine) *SourceResult {
	if len(in) == 0 {
		return nil
	}
	lines := make([]Line, 0, len(in))
	var plain strings.Builder
	for _, ln := range in {
		txt := strings.TrimSpace(ln.Text)
		if txt == "" {
			continue
		}
		if plain.Len() > 0 {
			plain.WriteByte('\n')
		}
		plain.WriteString(txt)
		lines = append(lines, Line{
			Text:    txt,
			StartMs: ln.StartMs,
			EndMs:   ln.EndMs,
			RTL:     IsRTL(txt),
		})
	}
	for i := range lines {
		if lines[i].EndMs <= lines[i].StartMs {
			if nextStart, ok := nextDistinctStartMs(lines, i); ok {
				lines[i].EndMs = nextStart
			} else {
				lines[i].EndMs = lines[i].StartMs + 5000
			}
		}
	}
	if len(lines) == 0 {
		return nil
	}
	return &SourceResult{
		Provider:     provider,
		Lines:        lines,
		PlainText:    plain.String(),
		IsLineSynced: true,
	}
}

// FromPlainText wraps unsynced multi-line lyrics into an am-lyrics SourceResult.
func FromPlainText(provider, raw string) *SourceResult {
	raw = strings.ReplaceAll(raw, "\r\n", "\n")
	var lines []Line
	var plain strings.Builder
	pendingBlanks := 0
	seenText := false
	for _, ln := range strings.Split(raw, "\n") {
		txt := strings.TrimSpace(ln)
		if txt == "" {
			if seenText {
				pendingBlanks++
			}
			continue
		}
		if plain.Len() > 0 {
			plain.WriteByte('\n')
			for range pendingBlanks {
				plain.WriteByte('\n')
			}
		}
		plain.WriteString(txt)
		lines = append(lines, Line{
			Text:           txt,
			ParagraphBreak: seenText && pendingBlanks > 0,
			RTL:            IsRTL(txt),
		})
		seenText = true
		pendingBlanks = 0
	}
	if len(lines) == 0 {
		return nil
	}
	return &SourceResult{
		Provider:  provider,
		Lines:     lines,
		PlainText: plain.String(),
	}
}

// FromDomainLyrics converts a domain.LyricsData value (e.g. YouTube Music fallback or test fixtures)
// into an am-lyrics State.
func FromDomainLyrics(d domain.LyricsData) State {
	st := State{
		VideoID: d.VideoID,
		Loading: d.Loading,
		Err:     d.Err,
	}
	provider := strings.TrimSpace(d.Source)
	if provider == "" {
		provider = "YouTube Music"
	}
	if len(d.Synced) > 0 {
		if src := FromSyncedLines(provider, d.Synced); src != nil {
			st.Sources = []*SourceResult{src}
			return st
		}
	}
	if strings.TrimSpace(d.Plain) != "" {
		if src := FromPlainText(provider, d.Plain); src != nil {
			st.Sources = []*SourceResult{src}
			return st
		}
	}
	return st
}

func secondsToMs(v float64, fallback int64) int64 {
	if math.IsNaN(v) || math.IsInf(v, 0) || v < 0 {
		return fallback
	}
	return int64(math.Round(v * 1000))
}

func parseLRCTimestampMatch(minsStr, secsStr, frac string) int64 {
	mins, _ := strconv.ParseInt(minsStr, 10, 64)
	secs, _ := strconv.ParseInt(secsStr, 10, 64)
	ms := int64(0)
	if frac != "" {
		switch len(frac) {
		case 1:
			ms, _ = strconv.ParseInt(frac+"00", 10, 64)
		case 2:
			ms, _ = strconv.ParseInt(frac+"0", 10, 64)
		default:
			ms, _ = strconv.ParseInt(frac[:3], 10, 64)
		}
	}
	return mins*60000 + secs*1000 + ms
}

// ParseEnhancedLRC parses Enhanced LRC / SimpMusic rich-sync lyrics containing inline <mm:ss.xx> word timestamps.
func ParseEnhancedLRC(provider, raw string) *SourceResult {
	decoded := DecodeHTMLEntities(strings.ReplaceAll(raw, "\r\n", "\n"))
	var lines []Line
	var needsTailExtend []bool
	hasWord := false
	for _, rawLine := range strings.Split(decoded, "\n") {
		rawLine = strings.TrimSpace(rawLine)
		m := lrcLineRe.FindStringSubmatch(rawLine)
		if len(m) != 3 {
			continue
		}
		tags := lrcTagRe.FindAllStringSubmatch(m[1], -1)
		if len(tags) == 0 {
			continue
		}
		body := stripClosingStamps(m[2])
		if strings.TrimSpace(body) == "" {
			continue
		}
		lineStart := parseLRCTimestampMatch(tags[0][1], tags[0][2], tags[0][3])
		stamps := enhancedStampRe.FindAllStringSubmatchIndex(body, -1)
		if len(stamps) == 0 {
			txt := strings.TrimSpace(body)
			if txt == "" {
				continue
			}
			for _, tg := range tags {
				st := parseLRCTimestampMatch(tg[1], tg[2], tg[3])
				lines = append(lines, Line{
					Text:    txt,
					StartMs: st,
					RTL:     IsRTL(txt),
				})
				needsTailExtend = append(needsTailExtend, false)
			}
			continue
		}

		lastStamp := stamps[len(stamps)-1]
		hasClosingStamp := strings.TrimSpace(body[lastStamp[1]:]) == ""

		var runs []timedRun
		for si, loc := range stamps {
			sMs := parseLRCTimestampMatch(body[loc[2]:loc[3]], body[loc[4]:loc[5]], func() string {
				if loc[6] >= 0 && loc[7] >= 0 {
					return body[loc[6]:loc[7]]
				}
				return ""
			}())
			textStart := loc[1]
			textEnd := len(body)
			var eMs int64
			if si+1 < len(stamps) {
				nextLoc := stamps[si+1]
				textEnd = nextLoc[0]
				eMs = parseLRCTimestampMatch(body[nextLoc[2]:nextLoc[3]], body[nextLoc[4]:nextLoc[5]], func() string {
					if nextLoc[6] >= 0 && nextLoc[7] >= 0 {
						return body[nextLoc[6]:nextLoc[7]]
					}
					return ""
				}())
			} else {
				eMs = sMs + enhancedTailMs
			}
			chunk := body[textStart:textEnd]
			if chunk == "" {
				continue
			}
			runs = append(runs, timedRun{
				text:    chunk,
				startMs: sMs,
				endMs:   max(eMs, sMs),
			})
		}
		if len(runs) == 0 {
			continue
		}
		syls, text := buildSyllablesFromRuns(runs, "", true, lineStart, lineStart+5000)
		if len(syls) == 0 || text == "" {
			continue
		}
		endMs := syls[len(syls)-1].EndMs
		if lineStart == 0 {
			lineStart = syls[0].StartMs
		}
		lines = append(lines, Line{
			Text:         text,
			StartMs:      lineStart,
			EndMs:        max(endMs, lineStart),
			Syllables:    syls,
			IsWordSynced: true,
			RTL:          IsRTL(text),
		})
		needsTailExtend = append(needsTailExtend, !hasClosingStamp)
		hasWord = true
	}
	if len(lines) == 0 {
		return nil
	}
	type indexedLine struct {
		ln     Line
		extend bool
	}
	wrapped := make([]indexedLine, len(lines))
	for i := range lines {
		wrapped[i] = indexedLine{ln: lines[i], extend: needsTailExtend[i]}
	}
	sort.SliceStable(wrapped, func(i, j int) bool {
		return wrapped[i].ln.StartMs < wrapped[j].ln.StartMs
	})
	for i := range wrapped {
		lines[i] = wrapped[i].ln
		needsTailExtend[i] = wrapped[i].extend
	}
	for i := range lines {
		if needsTailExtend[i] && len(lines[i].Syllables) > 0 {
			last := &lines[i].Syllables[len(lines[i].Syllables)-1]
			if nextStart, ok := nextDistinctStartMs(lines, i); ok && nextStart > last.StartMs {
				last.EndMs = min(nextStart, last.StartMs+enhancedMaxLastWordMs)
			} else {
				last.EndMs = last.StartMs + enhancedTailMs
			}
			if last.EndMs > lines[i].EndMs {
				lines[i].EndMs = last.EndMs
			}
		}
		if lines[i].EndMs <= lines[i].StartMs {
			if nextStart, ok := nextDistinctStartMs(lines, i); ok {
				lines[i].EndMs = nextStart
			} else {
				lines[i].EndMs = lines[i].StartMs + 5000
			}
		}
	}
	var plain strings.Builder
	for i, ln := range lines {
		if i > 0 {
			plain.WriteByte('\n')
		}
		plain.WriteString(ln.Text)
	}
	return &SourceResult{
		Provider:     provider,
		Lines:        lines,
		PlainText:    plain.String(),
		IsWordSynced: hasWord,
		IsLineSynced: true,
	}
}

// ParseKaraokeLRC parses KuGou/KRC-style "<start,dur,0>word" karaoke lines or Enhanced LRC.
func ParseKaraokeLRC(provider, raw string) *SourceResult {
	decoded := DecodeHTMLEntities(strings.ReplaceAll(raw, "\r\n", "\n"))
	if enhancedStampRe.MatchString(decoded) {
		if res := ParseEnhancedLRC(provider, decoded); res != nil {
			return res
		}
	}
	var lines []Line
	hasWord := false
	for _, rawLine := range strings.Split(decoded, "\n") {
		rawLine = strings.TrimSpace(rawLine)
		var lineStart, lineDur int64
		var body string
		if strings.HasPrefix(rawLine, "[") {
			closeIdx := strings.IndexByte(rawLine, ']')
			if closeIdx > 1 {
				header := rawLine[1:closeIdx]
				if parts := strings.Split(header, ","); len(parts) == 2 {
					s, err1 := strconv.ParseInt(strings.TrimSpace(parts[0]), 10, 64)
					d, err2 := strconv.ParseInt(strings.TrimSpace(parts[1]), 10, 64)
					if err1 == nil && err2 == nil {
						lineStart, lineDur = s, max(d, 0)
						body = rawLine[closeIdx+1:]
					}
				}
			}
		}
		if body == "" {
			continue
		}
		matches := kugouWordTagRe.FindAllStringSubmatch(body, -1)
		if len(matches) == 0 {
			continue
		}
		var runs []timedRun
		for _, m := range matches {
			off, _ := strconv.ParseInt(m[1], 10, 64)
			dur, _ := strconv.ParseInt(m[2], 10, 64)
			if m[3] == "" {
				continue
			}
			sMs := lineStart + max(off, 0)
			runs = append(runs, timedRun{
				text:    m[3],
				startMs: sMs,
				endMs:   sMs + max(dur, 0),
			})
		}
		syls, text := buildSyllablesFromRuns(runs, "", true, lineStart, lineStart+lineDur)
		if len(syls) == 0 || text == "" {
			continue
		}
		hasWord = true
		lines = append(lines, Line{
			Text:         text,
			StartMs:      lineStart,
			EndMs:        lineStart + max(lineDur, syls[len(syls)-1].EndMs-lineStart),
			Syllables:    syls,
			IsWordSynced: true,
			RTL:          IsRTL(text),
		})
	}
	if len(lines) == 0 {
		return nil
	}
	var plain strings.Builder
	for i, ln := range lines {
		if i > 0 {
			plain.WriteByte('\n')
		}
		plain.WriteString(ln.Text)
	}
	return &SourceResult{
		Provider:     provider,
		Lines:        lines,
		PlainText:    plain.String(),
		IsWordSynced: hasWord,
		IsLineSynced: true,
	}
}

// ParseProviderPayload auto-detects TTML, KPoe JSON, Enhanced/Karaoke LRC, standard LRC, or plain text.
func ParseProviderPayload(provider, raw string) *SourceResult {
	s := strings.TrimSpace(DecodeHTMLEntities(raw))
	if s == "" {
		return nil
	}
	switch {
	case strings.HasPrefix(s, "<tt") || strings.HasPrefix(s, "<?xml") || strings.Contains(s[:min(len(s), 160)], "<tt"):
		if res, err := ParseTTML(s); err == nil {
			res.Provider = provider
			return res
		}
	case strings.HasPrefix(s, "{"):
		if res, err := ParseKPoeJSON([]byte(s)); err == nil {
			res.Provider = provider
			return res
		}
	}
	if enhancedStampRe.MatchString(s) {
		if res := ParseEnhancedLRC(provider, s); res != nil {
			return res
		}
	}
	if kugouWordTagRe.MatchString(s) {
		if res := ParseKaraokeLRC(provider, s); res != nil {
			return res
		}
	}
	if lines := ParseLRC(s); len(lines) > 0 {
		var plain strings.Builder
		for i, ln := range lines {
			if i > 0 {
				plain.WriteByte('\n')
				if ln.ParagraphBreak {
					plain.WriteByte('\n')
				}
			}
			plain.WriteString(ln.Text)
		}
		return &SourceResult{
			Provider:     provider,
			Lines:        lines,
			PlainText:    plain.String(),
			IsLineSynced: true,
		}
	}
	return FromPlainText(provider, s)
}
