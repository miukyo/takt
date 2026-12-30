package amlyrics

import (
	"container/list"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"regexp"
	"slices"
	"strings"
	"sync"
	"time"
	"unicode"
	"unicode/utf8"

	"takt/internal/cache"
)

const (
	defaultTranslateEndpoint   = "https://translate.googleapis.com/translate_a/single"
	defaultInputToolsEndpoint  = "https://inputtools.google.com/request"
	translationCacheVersion    = 3
	maxTranslationCacheBytes   = 2 << 20
	defaultTranslationCacheTTL = 30 * 24 * time.Hour
	maxTranslationBatchChars   = 3500
	maxTranslationParallel     = 2
	maxTranslationMemEntries   = 12
	maxTranslationBodyBytes    = 2 << 20
)

var (
	// Input Tools changes ASCII digits to the destination script, and Chinese
	// responses may replace the closing U+E001 with a second U+E000.
	markerRegex        = regexp.MustCompile("\uE000[^\uE000\uE001]*[\uE000\uE001]")
	translationSpaceRe = regexp.MustCompile(`\s+`)
)

// TranslatorConfig configures endpoints, HTTP client, and caching for Translator.
type TranslatorConfig struct {
	HTTPClient    *http.Client
	TranslateURL  string
	InputToolsURL string
	CacheDir      string
	MaxCacheBytes int64
	CacheTTL      time.Duration
}

// TranslationStatus classifies the result of a Translate call.
type TranslationStatus int

const (
	TranslationUnavailable TranslationStatus = iota
	TranslationOK
	TranslationSameLanguage
)

// TranslationResult holds the outcome of translating lyric lines.
type TranslationResult struct {
	Status         TranslationStatus
	Lines          []Line
	SourceLanguage string
	FromCache      bool
}

// RomanizationStatus classifies the result of a Romanize call.
type RomanizationStatus int

const (
	RomanizationUnavailable RomanizationStatus = iota
	RomanizationOK
	RomanizationAlreadyRomanized
)

// RomanizationResult holds the outcome of romanizing lyric lines.
type RomanizationResult struct {
	Status         RomanizationStatus
	Lines          []Line
	SourceLanguage string
	FromCache      bool
}

type cachedTranslation struct {
	Version        int      `json:"version"`
	SourceLanguage string   `json:"sourceLanguage"`
	TargetLanguage string   `json:"targetLanguage"`
	Texts          []string `json:"texts"`
}

type translationMemItem struct {
	key   string
	value cachedTranslation
}

type textSlot struct {
	lineIndex     int
	background    bool
	text          string
	sectionHeader bool
}

type translationBatch struct {
	slots   []textSlot
	payload string
}

type batchAnswer struct {
	translations   []string
	sourceLanguage string
	sourceWeight   int
}

// Translator performs lightweight, on-demand lyric translation and romanization
// with batching, bounded disk caching, and a small RAM LRU.
type Translator struct {
	hc            *http.Client
	translateURL  string
	inputToolsURL string
	disk          *cache.DiskCache

	mu    sync.Mutex
	mem   map[string]*list.Element
	order *list.List
}

// NewTranslator constructs a Translator with sensible defaults.
func NewTranslator(cfg TranslatorConfig) *Translator {
	hc := cfg.HTTPClient
	if hc == nil {
		hc = &http.Client{
			Timeout: 12 * time.Second,
			Transport: &http.Transport{
				Proxy: http.ProxyFromEnvironment,
				DialContext: (&net.Dialer{
					Timeout:   5 * time.Second,
					KeepAlive: 30 * time.Second,
				}).DialContext,
				MaxIdleConns:        16,
				MaxIdleConnsPerHost: 4,
				IdleConnTimeout:     30 * time.Second,
			},
		}
	}
	translateURL := strings.TrimSpace(cfg.TranslateURL)
	if translateURL == "" {
		translateURL = defaultTranslateEndpoint
	}
	inputToolsURL := strings.TrimSpace(cfg.InputToolsURL)
	if inputToolsURL == "" {
		inputToolsURL = defaultInputToolsEndpoint
	}
	maxBytes := cfg.MaxCacheBytes
	if maxBytes <= 0 {
		maxBytes = maxTranslationCacheBytes
	}
	ttl := cfg.CacheTTL
	if ttl <= 0 {
		ttl = defaultTranslationCacheTTL
	}
	var disk *cache.DiskCache
	if strings.TrimSpace(cfg.CacheDir) != "" {
		disk = cache.NewDiskCache(cfg.CacheDir, maxBytes, ttl)
	}
	return &Translator{
		hc:            hc,
		translateURL:  translateURL,
		inputToolsURL: inputToolsURL,
		disk:          disk,
		mem:           make(map[string]*list.Element),
		order:         list.New(),
	}
}

// PruneCache removes expired entries and enforces the disk cache size limit.
func (t *Translator) PruneCache() {
	if t == nil || t.disk == nil {
		return
	}
	t.disk.Prune()
}

// ClearCache clears both the in-memory LRU and on-disk translation cache.
func (t *Translator) ClearCache() {
	if t == nil {
		return
	}
	t.mu.Lock()
	t.mem = make(map[string]*list.Element)
	t.order.Init()
	t.mu.Unlock()
	if t.disk != nil {
		cache.CleanDir(t.disk.Dir())
	}
}

func (t *Translator) getCached(key string) (cachedTranslation, bool) {
	t.mu.Lock()
	if el, ok := t.mem[key]; ok {
		t.order.MoveToFront(el)
		val := el.Value.(*translationMemItem).value
		t.mu.Unlock()
		return val, true
	}
	t.mu.Unlock()

	if t.disk == nil {
		return cachedTranslation{}, false
	}
	raw, ok := t.disk.Get(key)
	if !ok {
		return cachedTranslation{}, false
	}
	var entry cachedTranslation
	if err := json.Unmarshal(raw, &entry); err != nil || entry.Version != translationCacheVersion {
		t.disk.Delete(key)
		return cachedTranslation{}, false
	}
	t.putMemCached(key, entry)
	return entry, true
}

func (t *Translator) putMemCached(key string, val cachedTranslation) {
	t.mu.Lock()
	defer t.mu.Unlock()
	if el, ok := t.mem[key]; ok {
		el.Value.(*translationMemItem).value = val
		t.order.MoveToFront(el)
		return
	}
	for t.order.Len() >= maxTranslationMemEntries {
		back := t.order.Back()
		if back == nil {
			break
		}
		t.order.Remove(back)
		delete(t.mem, back.Value.(*translationMemItem).key)
	}
	el := t.order.PushFront(&translationMemItem{key: key, value: val})
	t.mem[key] = el
}

func (t *Translator) putCached(key string, val cachedTranslation) {
	val.Version = translationCacheVersion
	t.putMemCached(key, val)
	if t.disk != nil {
		if raw, err := json.Marshal(val); err == nil {
			_ = t.disk.Put(key, raw)
		}
	}
}

// CanonicalLanguage reduces a BCP 47 tag to its canonical lowercase base language code.
func CanonicalLanguage(tag string) string {
	s := strings.ToLower(strings.TrimSpace(strings.ReplaceAll(tag, "_", "-")))
	if s == "" {
		return ""
	}
	if i := strings.IndexByte(s, '-'); i >= 0 {
		s = s[:i]
	}
	switch s {
	case "iw":
		return "he"
	case "in":
		return "id"
	case "ji":
		return "yi"
	default:
		return s
	}
}

// SameLanguage reports whether two BCP 47 tags share the same canonical base language.
func SameLanguage(first, second string) bool {
	a := CanonicalLanguage(first)
	b := CanonicalLanguage(second)
	return a != "" && a == b
}

// ResolveTargetLanguage picks the best translation destination tag from preferred BCP 47 tags,
// preserving zh-CN and zh-TW script distinctions and falling back to "en".
func ResolveTargetLanguage(preferred []string) string {
	for _, raw := range preferred {
		low := strings.ToLower(strings.TrimSpace(strings.ReplaceAll(raw, "_", "-")))
		if low == "" {
			continue
		}
		if low == "zh-cn" || low == "zh-sg" || strings.HasPrefix(low, "zh-hans") {
			return "zh-CN"
		}
		if low == "zh-tw" || low == "zh-hk" || low == "zh-mo" || strings.HasPrefix(low, "zh-hant") {
			return "zh-TW"
		}
		if canon := CanonicalLanguage(low); canon != "" {
			return canon
		}
	}
	return "en"
}

// LinesHaveTransliteration reports whether any line already carries transliteration text.
func LinesHaveTransliteration(lines []Line) bool {
	for _, ln := range lines {
		if strings.TrimSpace(ln.Transliteration) != "" {
			return true
		}
	}
	return false
}

// LinesHaveTranslationFor reports whether lines already carry translation text matching targetLang.
func LinesHaveTranslationFor(lines []Line, providerLang, targetLang string) bool {
	hasAny := false
	for _, ln := range lines {
		if strings.TrimSpace(ln.Translation) != "" {
			hasAny = true
			break
		}
	}
	if !hasAny {
		return false
	}
	if strings.TrimSpace(providerLang) != "" {
		return SameLanguage(providerLang, targetLang)
	}
	return SameLanguage("en", targetLang)
}

// Translate translates lyric lines into targetLanguageTag and returns a cloned slice with Translation populated.
func (t *Translator) Translate(ctx context.Context, trackID string, lines []Line, targetLanguageTag string) TranslationResult {
	target := strings.TrimSpace(targetLanguageTag)
	if t == nil || target == "" || len(lines) == 0 {
		return TranslationResult{Status: TranslationUnavailable}
	}
	slots := flattenSlots(lines)
	if len(slots) == 0 {
		return TranslationResult{Status: TranslationUnavailable}
	}
	key := translationCacheKey(trackID, target, slots)
	if cached, ok := t.getCached(key); ok && cached.Version == translationCacheVersion && len(cached.Texts) == len(slots) {
		if SameLanguage(cached.SourceLanguage, target) {
			return TranslationResult{
				Status:         TranslationSameLanguage,
				SourceLanguage: cached.SourceLanguage,
				FromCache:      true,
			}
		}
		return TranslationResult{
			Status:         TranslationOK,
			Lines:          applySlots(lines, slots, cached.Texts, false),
			SourceLanguage: cached.SourceLanguage,
			FromCache:      true,
		}
	}

	batches := buildBatches(slots)
	answers, ok := runBatches(ctx, batches, func(bctx context.Context, b translationBatch) (*batchAnswer, bool) {
		return t.requestTranslationBatch(bctx, b, target, "auto")
	})
	if !ok {
		return TranslationResult{Status: TranslationUnavailable}
	}
	source := dominantSourceLanguage(answers)
	if source == "" {
		return TranslationResult{Status: TranslationUnavailable}
	}
	translated := flattenBatchTranslations(answers)
	if len(translated) != len(slots) {
		return TranslationResult{Status: TranslationUnavailable}
	}

	totalRunes := slotsTotalRunes(slots)
	if !SameLanguage(source, target) && predominantlyLatin(slots) && unchangedWeight(slots, translated)*3 >= totalRunes {
		if retried, retryOK := t.retryRomanizedTranslation(ctx, batches, source, target); retryOK &&
			len(retried) == len(slots) &&
			unchangedWeight(slots, retried) < unchangedWeight(slots, translated) {
			translated = retried
		}
	}

	t.putCached(key, cachedTranslation{
		Version:        translationCacheVersion,
		SourceLanguage: source,
		TargetLanguage: target,
		Texts:          translated,
	})
	if SameLanguage(source, target) {
		return TranslationResult{
			Status:         TranslationSameLanguage,
			SourceLanguage: source,
		}
	}
	return TranslationResult{
		Status:         TranslationOK,
		Lines:          applySlots(lines, slots, translated, false),
		SourceLanguage: source,
	}
}

// Romanize transliterates non-Latin lyric lines into Latin script and returns a cloned slice with Transliteration populated.
func (t *Translator) Romanize(ctx context.Context, trackID string, lines []Line, targetLanguageTag string) RomanizationResult {
	if t == nil || len(lines) == 0 {
		return RomanizationResult{Status: RomanizationUnavailable}
	}
	slots := flattenSlots(lines)
	if len(slots) == 0 {
		return RomanizationResult{Status: RomanizationUnavailable}
	}
	if !hasNonLatinLetters(slots) {
		return RomanizationResult{Status: RomanizationAlreadyRomanized}
	}

	// Romanization always produces Latin text, so exclude targetLanguageTag from cache key.
	key := translationCacheKey(trackID, "romanize", slots)
	if cached, ok := t.getCached(key); ok && cached.Version == translationCacheVersion && len(cached.Texts) == len(slots) {
		return RomanizationResult{
			Status:         RomanizationOK,
			Lines:          applySlots(lines, slots, cached.Texts, true),
			SourceLanguage: cached.SourceLanguage,
			FromCache:      true,
		}
	}

	target := strings.TrimSpace(targetLanguageTag)
	if target == "" {
		target = "en"
	}
	batches := buildBatches(slots)
	answers, ok := runBatches(ctx, batches, func(bctx context.Context, b translationBatch) (*batchAnswer, bool) {
		return t.requestRomanizationBatch(bctx, b, target)
	})
	if !ok {
		return RomanizationResult{Status: RomanizationUnavailable}
	}
	source := dominantSourceLanguage(answers)
	romanized := flattenBatchTranslations(answers)
	if source == "" || len(romanized) != len(slots) {
		return RomanizationResult{Status: RomanizationUnavailable}
	}
	if unchangedWeight(slots, romanized) == slotsTotalRunes(slots) {
		return RomanizationResult{Status: RomanizationUnavailable}
	}

	t.putCached(key, cachedTranslation{
		Version:        translationCacheVersion,
		SourceLanguage: source,
		TargetLanguage: "Latn",
		Texts:          romanized,
	})
	return RomanizationResult{
		Status:         RomanizationOK,
		Lines:          applySlots(lines, slots, romanized, true),
		SourceLanguage: source,
	}
}

func runBatches(
	ctx context.Context,
	batches []translationBatch,
	fn func(context.Context, translationBatch) (*batchAnswer, bool),
) ([]*batchAnswer, bool) {
	if len(batches) == 0 {
		return nil, false
	}
	out := make([]*batchAnswer, len(batches))
	for start := 0; start < len(batches); start += maxTranslationParallel {
		if ctx.Err() != nil {
			return nil, false
		}
		end := min(start+maxTranslationParallel, len(batches))
		var wg sync.WaitGroup
		failed := false
		var failMu sync.Mutex
		for i := start; i < end; i++ {
			wg.Add(1)
			go func(idx int, b translationBatch) {
				defer wg.Done()
				ans, ok := fn(ctx, b)
				if !ok || ans == nil {
					failMu.Lock()
					failed = true
					failMu.Unlock()
					return
				}
				out[idx] = ans
			}(i, batches[i])
		}
		wg.Wait()
		if failed || ctx.Err() != nil {
			return nil, false
		}
	}
	return out, true
}

func dominantSourceLanguage(answers []*batchAnswer) string {
	weights := make(map[string]int, len(answers))
	var bestLang string
	bestWeight := -1
	for _, ans := range answers {
		if ans == nil {
			continue
		}
		lang := CanonicalLanguage(ans.sourceLanguage)
		if lang == "" {
			continue
		}
		weights[lang] += ans.sourceWeight
		if weights[lang] > bestWeight {
			bestWeight = weights[lang]
			bestLang = lang
		}
	}
	return bestLang
}

func flattenBatchTranslations(answers []*batchAnswer) []string {
	var out []string
	for _, ans := range answers {
		if ans != nil {
			out = append(out, ans.translations...)
		}
	}
	return out
}

func isSectionHeader(text string) bool {
	trimmed := strings.TrimSpace(text)
	if len(trimmed) < 3 || trimmed[0] != '[' || trimmed[len(trimmed)-1] != ']' {
		return false
	}
	inner := strings.TrimSpace(trimmed[1 : len(trimmed)-1])
	return inner != "" && !strings.ContainsAny(inner, "[]")
}

func flattenSlots(lines []Line) []textSlot {
	slots := make([]textSlot, 0, len(lines))
	for i, ln := range lines {
		if strings.TrimSpace(ln.Text) != "" {
			header := isSectionHeader(ln.Text)
			txt := ln.Text
			if header {
				txt = strings.TrimSpace(strings.TrimSuffix(strings.TrimPrefix(strings.TrimSpace(ln.Text), "["), "]"))
			}
			slots = append(slots, textSlot{
				lineIndex:     i,
				background:    false,
				text:          txt,
				sectionHeader: header,
			})
		}
		if strings.TrimSpace(ln.BackgroundText) != "" {
			slots = append(slots, textSlot{
				lineIndex:     i,
				background:    true,
				text:          ln.BackgroundText,
				sectionHeader: false,
			})
		}
	}
	return slots
}

func buildBatches(slots []textSlot) []translationBatch {
	var result []translationBatch
	var cur []textSlot
	length := 0
	flush := func() {
		if len(cur) == 0 {
			return
		}
		copied := slices.Clone(cur)
		result = append(result, translationBatch{
			slots:   copied,
			payload: buildMarkedPayload(copied),
		})
		cur = cur[:0]
		length = 0
	}
	for _, slot := range slots {
		added := utf8.RuneCountInString(slot.text)
		if len(cur) > 0 {
			added += 8
		}
		if len(cur) > 0 && length+added > maxTranslationBatchChars {
			flush()
		}
		cur = append(cur, slot)
		length += added
	}
	flush()
	return result
}

func buildMarkedPayload(slots []textSlot) string {
	var b strings.Builder
	for i, slot := range slots {
		if i > 0 {
			b.WriteByte('\n')
			fmt.Fprintf(&b, "\uE000%04d\uE001", i)
			b.WriteByte('\n')
		}
		b.WriteString(slot.text)
	}
	return b.String()
}

func splitMarked(body string) []string {
	raw := markerRegex.Split(body, -1)
	out := make([]string, len(raw))
	for i, part := range raw {
		out[i] = strings.TrimSpace(part)
	}
	return out
}

func (t *Translator) postForm(ctx context.Context, endpoint string, form url.Values) ([]byte, bool) {
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, strings.NewReader(form.Encode()))
	if err != nil {
		return nil, false
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Header.Set("User-Agent", "Takt/1.0")
	req.Header.Set("Accept", "application/json")
	resp, err := t.hc.Do(req)
	if err != nil {
		return nil, false
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return nil, false
	}
	data, err := io.ReadAll(io.LimitReader(resp.Body, maxTranslationBodyBytes))
	if err != nil {
		return nil, false
	}
	return data, true
}

func (t *Translator) requestTranslationBatch(ctx context.Context, batch translationBatch, target, sourceLang string) (*batchAnswer, bool) {
	form := url.Values{}
	form.Set("client", "dict-chrome-ex")
	form.Set("sl", sourceLang)
	form.Set("tl", target)
	form.Set("dt", "t")
	form.Set("q", batch.payload)

	data, ok := t.postForm(ctx, t.translateURL, form)
	if !ok {
		return nil, false
	}
	return parseTranslateBatchJSON(data, batch, 0, false)
}

func (t *Translator) requestRomanizationBatch(ctx context.Context, batch translationBatch, target string) (*batchAnswer, bool) {
	form := url.Values{}
	form.Set("client", "dict-chrome-ex")
	form.Set("sl", "auto")
	form.Set("tl", target)
	form.Set("dt", "rm")
	form.Set("q", batch.payload)

	data, ok := t.postForm(ctx, t.translateURL, form)
	if !ok {
		return nil, false
	}
	return parseTranslateBatchJSON(data, batch, 3, true)
}

func parseTranslateBatchJSON(data []byte, batch translationBatch, segIndex int, requireSource bool) (*batchAnswer, bool) {
	var root []any
	if err := json.Unmarshal(data, &root); err != nil || len(root) == 0 {
		return nil, false
	}
	segs, ok := root[0].([]any)
	if !ok {
		return nil, false
	}
	var joined strings.Builder
	for _, rawSeg := range segs {
		seg, ok := rawSeg.([]any)
		if !ok || segIndex >= len(seg) {
			continue
		}
		if s, ok := seg[segIndex].(string); ok {
			joined.WriteString(s)
		}
	}
	var source string
	if len(root) > 2 {
		if s, ok := root[2].(string); ok {
			source = s
		}
	}
	if requireSource && strings.TrimSpace(source) == "" {
		return nil, false
	}
	parts := splitMarked(joined.String())
	if len(parts) != len(batch.slots) {
		return nil, false
	}
	for _, part := range parts {
		if part == "" {
			return nil, false
		}
	}
	return &batchAnswer{
		translations:   parts,
		sourceLanguage: source,
		sourceWeight:   utf8.RuneCountInString(batch.payload),
	}, true
}

func (t *Translator) retryRomanizedTranslation(ctx context.Context, batches []translationBatch, sourceLanguage, target string) ([]string, bool) {
	source := CanonicalLanguage(sourceLanguage)
	if source == "" || source == "en" {
		return nil, false
	}
	answers, ok := runBatches(ctx, batches, func(bctx context.Context, b translationBatch) (*batchAnswer, bool) {
		nativePayload, ok := t.requestNativeScript(bctx, b.payload, source)
		if !ok {
			return nil, false
		}
		return t.requestTranslationBatch(bctx, translationBatch{slots: b.slots, payload: nativePayload}, target, source)
	})
	if !ok {
		return nil, false
	}
	return flattenBatchTranslations(answers), true
}

func (t *Translator) requestNativeScript(ctx context.Context, text, sourceLanguage string) (string, bool) {
	form := url.Values{}
	form.Set("text", text)
	form.Set("itc", sourceLanguage+"-t-i0-und")
	form.Set("num", "1")
	form.Set("cp", "0")
	form.Set("cs", "1")
	form.Set("ie", "utf-8")
	form.Set("oe", "utf-8")

	data, ok := t.postForm(ctx, t.inputToolsURL, form)
	if !ok {
		return "", false
	}
	var root []any
	if err := json.Unmarshal(data, &root); err != nil || len(root) < 2 {
		return "", false
	}
	status, ok := root[0].(string)
	if !ok || status != "SUCCESS" {
		return "", false
	}
	outer, ok := root[1].([]any)
	if !ok || len(outer) == 0 {
		return "", false
	}
	first, ok := outer[0].([]any)
	if !ok || len(first) < 2 {
		return "", false
	}
	cands, ok := first[1].([]any)
	if !ok || len(cands) == 0 {
		return "", false
	}
	val, ok := cands[0].(string)
	if !ok || strings.TrimSpace(val) == "" {
		return "", false
	}
	return val, true
}

func predominantlyLatin(slots []textSlot) bool {
	latin := 0
	other := 0
	for _, slot := range slots {
		for _, r := range slot.text {
			if !unicode.IsLetter(r) {
				continue
			}
			if unicode.In(r, unicode.Latin) {
				latin++
			} else {
				other++
			}
		}
	}
	return latin > 0 && latin >= other*4
}

func hasNonLatinLetters(slots []textSlot) bool {
	for _, slot := range slots {
		for _, r := range slot.text {
			if unicode.IsLetter(r) && !unicode.In(r, unicode.Latin) {
				return true
			}
		}
	}
	return false
}

func slotsTotalRunes(slots []textSlot) int {
	total := 0
	for _, slot := range slots {
		total += utf8.RuneCountInString(slot.text)
	}
	return total
}

func unchangedWeight(slots []textSlot, transformed []string) int {
	n := min(len(slots), len(transformed))
	total := 0
	for i := range n {
		if comparableText(slots[i].text) == comparableText(transformed[i]) {
			total += utf8.RuneCountInString(slots[i].text)
		}
	}
	return total
}

func comparableText(s string) string {
	return translationSpaceRe.ReplaceAllString(strings.ToLower(strings.TrimSpace(s)), " ")
}

func applySlots(original []Line, slots []textSlot, values []string, isRomanize bool) []Line {
	out := slices.Clone(original)
	type linePair struct {
		lead string
		bg   string
	}
	pairs := make([]linePair, len(out))
	hasPair := make([]bool, len(out))
	n := min(len(slots), len(values))
	for i := range n {
		slot := slots[i]
		if slot.lineIndex < 0 || slot.lineIndex >= len(out) {
			continue
		}
		val := strings.TrimSpace(values[i])
		if val == "" || comparableText(val) == comparableText(slot.text) {
			continue
		}
		if slot.sectionHeader {
			val = "[" + val + "]"
		}
		hasPair[slot.lineIndex] = true
		if slot.background {
			pairs[slot.lineIndex].bg = val
		} else {
			pairs[slot.lineIndex].lead = val
		}
	}
	for i := range out {
		if !hasPair[i] {
			continue
		}
		combined := pairs[i].lead
		if pairs[i].bg != "" {
			if combined != "" {
				combined += " (" + pairs[i].bg + ")"
			} else {
				combined = "(" + pairs[i].bg + ")"
			}
		}
		if combined == "" {
			continue
		}
		if isRomanize {
			out[i].Transliteration = combined
		} else {
			out[i].Translation = combined
		}
	}
	return out
}

func translationCacheKey(trackID, target string, slots []textSlot) string {
	var b strings.Builder
	b.WriteString(trackID)
	b.WriteByte(0)
	b.WriteString(target)
	for _, slot := range slots {
		b.WriteByte(0)
		b.WriteString(slot.text)
	}
	sum := sha256.Sum256([]byte(b.String()))
	return hex.EncodeToString(sum[:])
}
