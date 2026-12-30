package amlyrics

import (
	"bytes"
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
	"sync/atomic"
	"time"
	"unicode"
	"unicode/utf8"

	"takt/internal/cache"
)

const (
	defaultEdgeTranslateEndpoint = "https://edge.microsoft.com/translate/translatetext"
	defaultTranslateEndpoint     = "https://translate.googleapis.com/translate_a/single"
	defaultInputToolsEndpoint    = "https://inputtools.google.com/request"
	defaultBrowserUserAgent      = "Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/131.0.0.0 Safari/537.36 Edg/131.0.0.0"
	translationCacheVersion      = 4
	maxTranslationCacheBytes     = 2 << 20
	defaultTranslationCacheTTL   = 30 * 24 * time.Hour
	googleRateLimitCooldown      = 10 * time.Minute
	maxTranslationBatchChars     = 3500
	maxEdgeBatchSlots            = 40
	maxTranslationParallel       = 2
	maxTranslationMemEntries     = 12
	maxTranslationBodyBytes      = 2 << 20
	maxGoogleBisectSplits        = 12
)

var (
	// Input Tools changes ASCII digits to the destination script, and Chinese
	// responses may replace the closing U+E001 with a second U+E000.
	markerRegex        = regexp.MustCompile("\uE000[^\uE000\uE001]*[\uE000\uE001]")
	strayMarkerLineRe  = regexp.MustCompile(`^[\p{Nd}]{4}$`)
	translationSpaceRe = regexp.MustCompile(`\s+`)
)

// TranslatorConfig configures endpoints, HTTP client, and caching for Translator.
type TranslatorConfig struct {
	HTTPClient           *http.Client
	EdgeTranslateURL     string
	TranslateURL         string
	InputToolsURL        string
	PreferRemoteRomanize bool
	CacheDir             string
	MaxCacheBytes        int64
	CacheTTL             time.Duration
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
	hc                   *http.Client
	edgeTranslateURL     string
	translateURL         string
	inputToolsURL        string
	preferRemoteRomanize bool
	disk                 *cache.DiskCache
	googleBlockedUntil   atomic.Int64

	mu    sync.Mutex
	mem   map[string]*list.Element
	order *list.List
}

// NewTranslator constructs a Translator with sensible defaults.
// When a caller overrides TranslateURL or EdgeTranslateURL (e.g. in tests),
// unspecified external default endpoints stay disabled so tests never hit the network.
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
	edgeURL := strings.TrimSpace(cfg.EdgeTranslateURL)
	translateURL := strings.TrimSpace(cfg.TranslateURL)
	inputToolsURL := strings.TrimSpace(cfg.InputToolsURL)
	if edgeURL == "" && translateURL == "" {
		edgeURL = defaultEdgeTranslateEndpoint
		translateURL = defaultTranslateEndpoint
		if inputToolsURL == "" {
			inputToolsURL = defaultInputToolsEndpoint
		}
	}
	preferRemoteRomanize := cfg.PreferRemoteRomanize || (strings.TrimSpace(cfg.TranslateURL) != "" && strings.TrimSpace(cfg.EdgeTranslateURL) == "")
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
		hc:                   hc,
		edgeTranslateURL:     edgeURL,
		translateURL:         translateURL,
		inputToolsURL:        inputToolsURL,
		preferRemoteRomanize: preferRemoteRomanize,
		disk:                 disk,
		mem:                  make(map[string]*list.Element),
		order:                list.New(),
	}
}

func (t *Translator) isGoogleBlocked() bool {
	until := t.googleBlockedUntil.Load()
	return until > 0 && time.Now().UnixNano() < until
}

func (t *Translator) markGoogleBlocked() {
	t.googleBlockedUntil.Store(time.Now().Add(googleRateLimitCooldown).UnixNano())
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
	case "fil":
		return "tl"
	case "jv":
		return "jw"
	default:
		return s
	}
}

func edgeLanguageCode(tag string) string {
	low := strings.ToLower(strings.TrimSpace(strings.ReplaceAll(tag, "_", "-")))
	switch {
	case low == "zh-cn" || low == "zh-sg" || strings.HasPrefix(low, "zh-hans"):
		return "zh-Hans"
	case low == "zh-tw" || low == "zh-hk" || low == "zh-mo" || strings.HasPrefix(low, "zh-hant"):
		return "zh-Hant"
	}
	switch CanonicalLanguage(low) {
	case "tl":
		return "fil"
	case "jw":
		return "jv"
	case "he":
		return "he"
	case "id":
		return "id"
	case "yi":
		return "yi"
	default:
		return CanonicalLanguage(low)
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

// LinesHaveTransliteration reports whether at least half of non-Latin lyric lines
// already carry transliteration text (returning true when there are no non-Latin lines).
func LinesHaveTransliteration(lines []Line) bool {
	totalNonLatin := 0
	covered := 0
	for _, ln := range lines {
		if !lineHasNonLatinLetters(ln) {
			continue
		}
		totalNonLatin++
		if strings.TrimSpace(ln.Transliteration) != "" {
			covered++
		}
	}
	if totalNonLatin == 0 {
		return true
	}
	return covered*2 >= totalNonLatin
}

// LinesHaveTranslationFor reports whether at least half of lyric lines with letters
// already carry translation text matching targetLang.
func LinesHaveTranslationFor(lines []Line, providerLang, targetLang string) bool {
	totalText := 0
	covered := 0
	for _, ln := range lines {
		if !hasAnyLetter(ln.Text) && !hasAnyLetter(ln.BackgroundText) {
			continue
		}
		totalText++
		if strings.TrimSpace(ln.Translation) != "" {
			covered++
		}
	}
	if totalText == 0 || covered*2 < totalText {
		return false
	}
	if strings.TrimSpace(providerLang) != "" {
		return SameLanguage(providerLang, targetLang)
	}
	return SameLanguage("en", targetLang)
}

func lineHasNonLatinLetters(ln Line) bool {
	return textHasNonLatinLetters(ln.Text) || textHasNonLatinLetters(ln.BackgroundText)
}

func textHasNonLatinLetters(s string) bool {
	for _, r := range s {
		if unicode.IsLetter(r) && !unicode.In(r, unicode.Latin) {
			return true
		}
	}
	return false
}

func hasAnyLetter(s string) bool {
	for _, r := range s {
		if unicode.IsLetter(r) {
			return true
		}
	}
	return false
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

	answers, ok := t.translateSlots(ctx, slots, target, "auto")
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
		batches := buildBatches(slots)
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

func (t *Translator) translateSlots(ctx context.Context, slots []textSlot, target, sourceLang string) ([]*batchAnswer, bool) {
	if t.edgeTranslateURL != "" {
		edgeBatches := buildEdgeBatches(slots)
		if ans, ok := runBatches(ctx, edgeBatches, func(bctx context.Context, b translationBatch) (*batchAnswer, bool) {
			return t.requestEdgeTranslationBatch(bctx, b, target, sourceLang)
		}); ok {
			return ans, true
		}
	}
	if ctx.Err() != nil {
		return nil, false
	}
	if t.translateURL != "" && !t.isGoogleBlocked() {
		googleBatches := buildBatches(slots)
		if ans, ok := runBatches(ctx, googleBatches, func(bctx context.Context, b translationBatch) (*batchAnswer, bool) {
			return t.requestGoogleBatchResilient(bctx, b, func(rctx context.Context, sb translationBatch) (*batchAnswer, bool) {
				return t.requestTranslationBatch(rctx, sb, target, sourceLang)
			})
		}); ok {
			return ans, true
		}
	}
	return nil, false
}

// Romanize transliterates non-Latin lyric lines into Latin script and returns a cloned slice with Transliteration populated.
func (t *Translator) Romanize(ctx context.Context, trackID string, lines []Line, targetLanguageTag string) RomanizationResult {
	return t.RomanizeWithHint(ctx, trackID, lines, targetLanguageTag, "")
}

// RomanizeWithHint transliterates non-Latin lyric lines into Latin script using sourceLangHint
// (when provided by the lyrics provider) to disambiguate shared scripts such as Han/Kanji.
func (t *Translator) RomanizeWithHint(ctx context.Context, trackID string, lines []Line, targetLanguageTag, sourceLangHint string) RomanizationResult {
	if t == nil || len(lines) == 0 {
		return RomanizationResult{Status: RomanizationUnavailable}
	}
	slots := flattenSlots(lines)
	nonLatinSlots := filterNonLatinSlots(slots)
	if len(nonLatinSlots) == 0 {
		return RomanizationResult{Status: RomanizationAlreadyRomanized}
	}

	// Romanization always produces Latin text, so exclude targetLanguageTag from cache key.
	key := translationCacheKey(trackID, "romanize", nonLatinSlots)
	if cached, ok := t.getCached(key); ok && cached.Version == translationCacheVersion && len(cached.Texts) == len(nonLatinSlots) {
		return RomanizationResult{
			Status:         RomanizationOK,
			Lines:          applySlots(lines, nonLatinSlots, cached.Texts, true),
			SourceLanguage: cached.SourceLanguage,
			FromCache:      true,
		}
	}

	target := strings.TrimSpace(targetLanguageTag)
	if target == "" {
		target = "en"
	}
	tryLocal := func() ([]string, string, bool) {
		return romanizeSlotsLocal(nonLatinSlots, sourceLangHint)
	}
	tryRemote := func() ([]string, string, bool) {
		if t.translateURL == "" || t.isGoogleBlocked() {
			return nil, "", false
		}
		batches := buildBatches(nonLatinSlots)
		answers, ok := runBatches(ctx, batches, func(bctx context.Context, b translationBatch) (*batchAnswer, bool) {
			return t.requestGoogleBatchResilient(bctx, b, func(rctx context.Context, sb translationBatch) (*batchAnswer, bool) {
				return t.requestRomanizationBatch(rctx, sb, target)
			})
		})
		if !ok {
			return nil, "", false
		}
		src := dominantSourceLanguage(answers)
		rom := flattenBatchTranslations(answers)
		if src == "" || len(rom) != len(nonLatinSlots) {
			return nil, "", false
		}
		if unchangedWeight(nonLatinSlots, rom) == slotsTotalRunes(nonLatinSlots) {
			return nil, "", false
		}
		return rom, src, true
	}

	var (
		romanized []string
		source    string
		ok        bool
	)
	if t.preferRemoteRomanize {
		romanized, source, ok = tryRemote()
		if !ok && ctx.Err() == nil {
			romanized, source, ok = tryLocal()
		}
	} else {
		romanized, source, ok = tryLocal()
		if !ok && ctx.Err() == nil {
			romanized, source, ok = tryRemote()
		}
	}
	if !ok || source == "" || len(romanized) != len(nonLatinSlots) {
		return RomanizationResult{Status: RomanizationUnavailable}
	}
	if unchangedWeight(nonLatinSlots, romanized) == slotsTotalRunes(nonLatinSlots) {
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
		Lines:          applySlots(lines, nonLatinSlots, romanized, true),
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
		if strings.TrimSpace(ln.Text) != "" && hasAnyLetter(ln.Text) {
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
		if strings.TrimSpace(ln.BackgroundText) != "" && hasAnyLetter(ln.BackgroundText) {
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

func filterNonLatinSlots(slots []textSlot) []textSlot {
	var out []textSlot
	for _, slot := range slots {
		if textHasNonLatinLetters(slot.text) {
			out = append(out, slot)
		}
	}
	return out
}

func buildEdgeBatches(slots []textSlot) []translationBatch {
	var result []translationBatch
	var cur []textSlot
	length := 0
	flush := func() {
		if len(cur) == 0 {
			return
		}
		result = append(result, translationBatch{slots: slices.Clone(cur)})
		cur = cur[:0]
		length = 0
	}
	for _, slot := range slots {
		added := utf8.RuneCountInString(slot.text)
		if len(cur) > 0 && (len(cur) >= maxEdgeBatchSlots || length+added > maxTranslationBatchChars) {
			flush()
		}
		cur = append(cur, slot)
		length += added
	}
	flush()
	return result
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

func splitNewlineFallback(body string, expected int) ([]string, bool) {
	raw := strings.Split(body, "\n")
	parts := make([]string, 0, len(raw))
	for _, line := range raw {
		trimmed := strings.TrimSpace(line)
		if trimmed == "" || strayMarkerLineRe.MatchString(trimmed) {
			continue
		}
		parts = append(parts, trimmed)
	}
	if len(parts) == expected {
		return parts, true
	}
	return nil, false
}

func (t *Translator) postForm(ctx context.Context, endpoint string, form url.Values) ([]byte, bool) {
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, strings.NewReader(form.Encode()))
	if err != nil {
		return nil, false
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Header.Set("User-Agent", defaultBrowserUserAgent)
	req.Header.Set("Accept", "application/json")
	resp, err := t.hc.Do(req)
	if err != nil {
		return nil, false
	}
	defer resp.Body.Close()
	if resp.StatusCode == http.StatusTooManyRequests || (resp.Request != nil && strings.Contains(resp.Request.URL.Path, "/sorry")) {
		t.markGoogleBlocked()
		return nil, false
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return nil, false
	}
	data, err := io.ReadAll(io.LimitReader(resp.Body, maxTranslationBodyBytes))
	if err != nil {
		return nil, false
	}
	return data, true
}

func (t *Translator) requestEdgeTranslationBatch(ctx context.Context, batch translationBatch, target, sourceLang string) (*batchAnswer, bool) {
	if len(batch.slots) == 0 {
		return nil, false
	}
	u, err := url.Parse(t.edgeTranslateURL)
	if err != nil {
		return nil, false
	}
	q := u.Query()
	from := ""
	if sourceLang != "" && !strings.EqualFold(sourceLang, "auto") {
		from = edgeLanguageCode(sourceLang)
	}
	q.Set("from", from)
	q.Set("to", edgeLanguageCode(target))
	q.Set("isEnterpriseClient", "false")
	u.RawQuery = q.Encode()

	texts := make([]string, len(batch.slots))
	for i, slot := range batch.slots {
		texts[i] = slot.text
	}
	payload, err := json.Marshal(texts)
	if err != nil {
		return nil, false
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, u.String(), bytes.NewReader(payload))
	if err != nil {
		return nil, false
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("User-Agent", defaultBrowserUserAgent)
	req.Header.Set("Accept", "application/json")
	resp, err := t.hc.Do(req)
	if err != nil {
		return nil, false
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return nil, false
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, maxTranslationBodyBytes))
	if err != nil {
		return nil, false
	}
	var items []struct {
		DetectedLanguage *struct {
			Language string  `json:"language"`
			Score    float64 `json:"score"`
		} `json:"detectedLanguage"`
		Translations []struct {
			Text string `json:"text"`
		} `json:"translations"`
	}
	if err := json.Unmarshal(body, &items); err != nil || len(items) != len(batch.slots) {
		return nil, false
	}
	out := make([]string, len(items))
	langWeights := make(map[string]int)
	totalWeight := 0
	for i, it := range items {
		if len(it.Translations) > 0 {
			out[i] = strings.TrimSpace(it.Translations[0].Text)
		}
		w := utf8.RuneCountInString(batch.slots[i].text)
		totalWeight += w
		if from == "" && it.DetectedLanguage != nil && it.DetectedLanguage.Score > 0 {
			if canon := CanonicalLanguage(it.DetectedLanguage.Language); canon != "" {
				langWeights[canon] += w
			}
		}
	}
	source := CanonicalLanguage(from)
	if source == "" {
		bestW := -1
		for lang, w := range langWeights {
			if w > bestW {
				bestW = w
				source = lang
			}
		}
	}
	if source == "" {
		return nil, false
	}
	return &batchAnswer{
		translations:   out,
		sourceLanguage: source,
		sourceWeight:   totalWeight,
	}, true
}

func (t *Translator) requestGoogleBatchResilient(
	ctx context.Context,
	batch translationBatch,
	reqFn func(context.Context, translationBatch) (*batchAnswer, bool),
) (*batchAnswer, bool) {
	splitsLeft := maxGoogleBisectSplits
	return t.requestGoogleBatchBisect(ctx, batch, reqFn, &splitsLeft)
}

func (t *Translator) requestGoogleBatchBisect(
	ctx context.Context,
	batch translationBatch,
	reqFn func(context.Context, translationBatch) (*batchAnswer, bool),
	splitsLeft *int,
) (*batchAnswer, bool) {
	if ctx.Err() != nil || t.isGoogleBlocked() {
		return nil, false
	}
	if ans, ok := reqFn(ctx, batch); ok && ans != nil {
		return ans, true
	}
	if ctx.Err() != nil || t.isGoogleBlocked() || len(batch.slots) <= 1 || *splitsLeft <= 0 {
		return nil, false
	}
	*splitsLeft--
	mid := len(batch.slots) / 2
	leftSlots := batch.slots[:mid]
	rightSlots := batch.slots[mid:]
	leftAns, okL := t.requestGoogleBatchBisect(ctx, translationBatch{slots: leftSlots, payload: buildMarkedPayload(leftSlots)}, reqFn, splitsLeft)
	if !okL {
		return nil, false
	}
	rightAns, okR := t.requestGoogleBatchBisect(ctx, translationBatch{slots: rightSlots, payload: buildMarkedPayload(rightSlots)}, reqFn, splitsLeft)
	if !okR {
		return nil, false
	}
	combined := append(slices.Clone(leftAns.translations), rightAns.translations...)
	src := dominantSourceLanguage([]*batchAnswer{leftAns, rightAns})
	return &batchAnswer{
		translations:   combined,
		sourceLanguage: src,
		sourceWeight:   leftAns.sourceWeight + rightAns.sourceWeight,
	}, true
}

func (t *Translator) requestTranslationBatch(ctx context.Context, batch translationBatch, target, sourceLang string) (*batchAnswer, bool) {
	form := url.Values{}
	form.Set("client", "gtx")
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
	form.Set("client", "gtx")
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
	body := joined.String()
	if strings.TrimSpace(body) == "" && segIndex == 3 && len(root) > 3 {
		if s, ok := root[3].(string); ok {
			body = s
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
	parts := splitMarked(body)
	if len(parts) != len(batch.slots) {
		var fallbackOK bool
		parts, fallbackOK = splitNewlineFallback(body, len(batch.slots))
		if !fallbackOK {
			return nil, false
		}
	}
	anyNonEmpty := false
	for _, part := range parts {
		if part != "" {
			anyNonEmpty = true
			break
		}
	}
	if !anyNonEmpty {
		return nil, false
	}
	return &batchAnswer{
		translations:   parts,
		sourceLanguage: source,
		sourceWeight:   utf8.RuneCountInString(batch.payload),
	}, true
}

func (t *Translator) retryRomanizedTranslation(ctx context.Context, batches []translationBatch, sourceLanguage, target string) ([]string, bool) {
	source := CanonicalLanguage(sourceLanguage)
	if source == "" || source == "en" || t.inputToolsURL == "" {
		return nil, false
	}
	answers, ok := runBatches(ctx, batches, func(bctx context.Context, b translationBatch) (*batchAnswer, bool) {
		nativePayload, ok := t.requestNativeScript(bctx, b.payload, source)
		if !ok {
			return nil, false
		}
		parts := splitMarked(nativePayload)
		if len(parts) == len(b.slots) {
			nativeSlots := slices.Clone(b.slots)
			for i := range nativeSlots {
				if parts[i] != "" {
					nativeSlots[i].text = parts[i]
				}
			}
			if ans, trOK := t.translateSlots(bctx, nativeSlots, target, source); trOK {
				return &batchAnswer{
					translations:   flattenBatchTranslations(ans),
					sourceLanguage: source,
					sourceWeight:   utf8.RuneCountInString(nativePayload),
				}, true
			}
		}
		if t.translateURL == "" || t.isGoogleBlocked() {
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
