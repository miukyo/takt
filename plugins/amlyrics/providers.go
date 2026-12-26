package amlyrics

import (
	"container/list"
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"math"
	"net/http"
	"net/url"
	"regexp"
	"slices"
	"sort"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"golang.org/x/net/html"

	"takt/internal/cache"
	"takt/internal/domain"
)

const (
	defaultLRCRedBase       = "https://lrc.red"
	defaultBetterLyricsBase = "https://lyrics-api.boidu.dev"
	defaultBiniLyricsBase   = "https://lyrics-api.binimum.org"
	defaultUnisonBase       = "https://unison.boidu.dev"
	defaultSimpMusicBase    = "https://api-lyrics.simpmusic.org"
	defaultLRCLIBBase       = "https://lrclib.net"
	defaultKuGouSearchBase  = "https://mobileservice.kugou.com"
	defaultKuGouLyricsBase  = "https://lyrics.kugou.com"
	defaultMegalobizBase    = "https://www.megalobiz.com"
	defaultGeniusBase       = "https://genius.com"
	defaultCacheMax         = 8
	defaultCacheTTL         = 6 * time.Hour
	defaultDiskCacheBytes   = 16 << 20
	maxLyricsBodyBytes      = 2 * 1024 * 1024
)

var defaultKPoeBases = []string{
	"https://lyricsplus.prjktla.my.id",
	"https://lyricsplus.atomix.one",
	"https://lyricsplus.binimum.org",
	"https://lyricsplus-seven.vercel.app",
	"https://lyricsplus.prjktla.workers.dev",
	"https://lyrics-plus-backend.vercel.app",
}

var (
	noiseParenRe = regexp.MustCompile(`\s*[\(\[][^)\]]*(?:official|audio|video|lyric|lyrics|visualizer|hd|4k|remaster(?:ed)?|mv|music video|explicit|clean)[^)\]]*[\)\]]`)
	topicSuffix  = regexp.MustCompile(`(?i)\s*-\s*topic$`)
	featSplitRe  = regexp.MustCompile(`(?i)\s+(?:feat\.?|ft\.?|featuring)\s+.*$`)
)

// ProviderInfo describes a configurable lyrics provider in Settings.
type ProviderInfo struct {
	ID          string
	Name        string
	Description string
}

var allProviders = []ProviderInfo{
	{ID: "lrc.red", Name: "lrc.red", Description: "Word-synced TTML / JSON"},
	{ID: "betterlyrics", Name: "BetterLyrics", Description: "Word-synced TTML"},
	{ID: "binilyrics", Name: "BiniLyrics", Description: "Word-synced TTML"},
	{ID: "lyricsplus", Name: "LyricsPlus", Description: "Apple Music / KPoe word-synced"},
	{ID: "simpmusic", Name: "SimpMusic", Description: "Word- & line-synced"},
	{ID: "unison", Name: "Unison", Description: "Word- & line-synced"},
	{ID: "lrclib", Name: "LRCLIB", Description: "Line-synced & plain"},
	{ID: "kugou", Name: "KuGou", Description: "Line-synced LRC"},
	{ID: "megalobiz", Name: "Megalobiz", Description: "Line-synced LRC"},
	{ID: "youtube", Name: "YouTube Music", Description: "Built-in fallback"},
	{ID: "genius", Name: "Genius", Description: "Plain text"},
}

var providerInfoByID = func() map[string]ProviderInfo {
	m := make(map[string]ProviderInfo, len(allProviders))
	for _, p := range allProviders {
		m[p.ID] = p
	}
	return m
}()

// DefaultProviderOrder returns the default ranked lyrics provider IDs.
func DefaultProviderOrder() []string {
	out := make([]string, len(allProviders))
	for i, p := range allProviders {
		out[i] = p.ID
	}
	return out
}

// AllProviders returns metadata for all configurable lyrics providers in default order.
func AllProviders() []ProviderInfo {
	return slices.Clone(allProviders)
}

// ProviderInfoByID looks up provider metadata by canonical ID.
func ProviderInfoByID(id string) (ProviderInfo, bool) {
	info, ok := providerInfoByID[strings.ToLower(strings.TrimSpace(id))]
	return info, ok
}

// NormalizeProviderOrder deduplicates order, drops unknown or removed IDs,
// and appends any missing canonical providers in default order.
func NormalizeProviderOrder(order []string) []string {
	out := make([]string, 0, len(allProviders))
	seen := make(map[string]struct{}, len(allProviders))
	for _, raw := range order {
		id := strings.ToLower(strings.TrimSpace(raw))
		if _, ok := providerInfoByID[id]; !ok {
			continue
		}
		if _, dup := seen[id]; dup {
			continue
		}
		seen[id] = struct{}{}
		out = append(out, id)
	}
	for _, p := range allProviders {
		if _, ok := seen[p.ID]; ok {
			continue
		}
		seen[p.ID] = struct{}{}
		out = append(out, p.ID)
	}
	return out
}

// CanonicalProviderID maps a SourceResult.Provider display name to its canonical provider ID.
func CanonicalProviderID(providerName string) string {
	p := strings.ToLower(strings.TrimSpace(providerName))
	switch {
	case p == "lrc.red":
		return "lrc.red"
	case p == "betterlyrics":
		return "betterlyrics"
	case strings.Contains(p, "binilyrics"):
		return "binilyrics"
	case strings.Contains(p, "apple") || strings.Contains(p, "lyricsplus") || strings.Contains(p, "kpoe") ||
		strings.Contains(p, "musixmatch") || strings.Contains(p, "spotify") || strings.Contains(p, "deezer"):
		return "lyricsplus"
	case strings.Contains(p, "simpmusic"):
		return "simpmusic"
	case strings.Contains(p, "unison"):
		return "unison"
	case strings.Contains(p, "lrclib"):
		return "lrclib"
	case strings.Contains(p, "kugou"):
		return "kugou"
	case strings.Contains(p, "megalobiz"):
		return "megalobiz"
	case strings.Contains(p, "youtube"):
		return "youtube"
	case strings.Contains(p, "genius"):
		return "genius"
	default:
		return p
	}
}

// RankSources returns a sorted clone of sources ordered primarily by providerOrder,
// breaking ties by sync quality (word-synced > line-synced > plain).
func RankSources(sources []*SourceResult, providerOrder []string) []*SourceResult {
	if len(sources) <= 1 {
		return slices.Clone(sources)
	}
	norm := NormalizeProviderOrder(providerOrder)
	orderIdx := make(map[string]int, len(norm))
	for i, id := range norm {
		orderIdx[id] = i
	}
	out := slices.Clone(sources)
	rankOf := func(r *SourceResult) int {
		id := CanonicalProviderID(r.Provider)
		idx, ok := orderIdx[id]
		if !ok {
			idx = len(norm)
		}
		syncTier := 2
		if r.IsWordSynced {
			syncTier = 0
		} else if r.IsLineSynced {
			syncTier = 1
		}
		subTie := 1
		if id == "lyricsplus" && strings.Contains(strings.ToLower(r.Provider), "apple") {
			subTie = 0
		}
		return idx*8 + syncTier*2 + subTie
	}
	sort.SliceStable(out, func(i, j int) bool {
		return rankOf(out[i]) < rankOf(out[j])
	})
	return out
}

// FetcherConfig configures provider base URLs, caching, and HTTP settings for Fetcher.
type FetcherConfig struct {
	HTTPClient       *http.Client
	LRCRedBase       string
	BetterLyricsBase string
	BiniLyricsBase   string
	UnisonBase       string
	SimpMusicBase    string
	KPoeBases        []string
	LRCLIBBase       string
	KuGouSearchBase  string
	KuGouLyricsBase  string
	MegalobizBase    string
	GeniusBase       string
	CacheDir         string
	CacheTTL         time.Duration
	MaxCacheItems    int
	ProviderOrder    []string
}

type cacheItem struct {
	key       string
	state     State
	expiresAt time.Time
}

type diskCacheEntry struct {
	State     State     `json:"state"`
	ExpiresAt time.Time `json:"expiresAt"`
}

// Fetcher queries the pure-Go multi-provider lyrics pipeline ported from binimum/am-lyrics
// and BitChord (lrc.red, BetterLyrics, BiniLyrics, Unison, SimpMusic, LyricsPlus/KPoe,
// LRCLIB, KuGou, Megalobiz, Genius, plus YouTube Music fallback) with a small RAM LRU
// backed by a bounded 6-hour disk cache.
type Fetcher struct {
	hc               *http.Client
	lrcRedBase       string
	betterLyricsBase string
	biniLyricsBase   string
	unisonBase       string
	simpMusicBase    string
	kpoeBases        []string
	lrclibBase       string
	kugouSearchBase  string
	kugouLyricsBase  string
	megalobizBase    string
	geniusBase       string
	cacheTTL         time.Duration
	maxCacheItems    int
	disk             *cache.DiskCache
	lastGoodKPoe     atomic.Value

	mu            sync.Mutex
	providerOrder []string
	cache         map[string]*list.Element
	order         *list.List
}

// NewFetcher constructs a Fetcher with sensible defaults.
func NewFetcher(cfg FetcherConfig) *Fetcher {
	hc := cfg.HTTPClient
	if hc == nil {
		hc = &http.Client{Timeout: 8 * time.Second}
	}
	lrcRed := strings.TrimRight(cfg.LRCRedBase, "/")
	if lrcRed == "" {
		lrcRed = defaultLRCRedBase
	}
	better := strings.TrimRight(cfg.BetterLyricsBase, "/")
	if better == "" {
		better = defaultBetterLyricsBase
	}
	bini := strings.TrimRight(cfg.BiniLyricsBase, "/")
	if bini == "" {
		bini = defaultBiniLyricsBase
	}
	unison := strings.TrimRight(cfg.UnisonBase, "/")
	if unison == "" {
		unison = defaultUnisonBase
	}
	simp := strings.TrimRight(cfg.SimpMusicBase, "/")
	if simp == "" {
		simp = defaultSimpMusicBase
	}
	kpoe := cfg.KPoeBases
	if len(kpoe) == 0 {
		kpoe = defaultKPoeBases
	}
	lrclib := strings.TrimRight(cfg.LRCLIBBase, "/")
	if lrclib == "" {
		lrclib = defaultLRCLIBBase
	}
	kgSearch := strings.TrimRight(cfg.KuGouSearchBase, "/")
	if kgSearch == "" {
		kgSearch = defaultKuGouSearchBase
	}
	kgLyrics := strings.TrimRight(cfg.KuGouLyricsBase, "/")
	if kgLyrics == "" {
		kgLyrics = defaultKuGouLyricsBase
	}
	megalobiz := strings.TrimRight(cfg.MegalobizBase, "/")
	if megalobiz == "" {
		megalobiz = defaultMegalobizBase
	}
	genius := strings.TrimRight(cfg.GeniusBase, "/")
	if genius == "" {
		genius = defaultGeniusBase
	}
	ttl := cfg.CacheTTL
	if ttl <= 0 {
		ttl = defaultCacheTTL
	}
	maxItems := cfg.MaxCacheItems
	if maxItems <= 0 {
		maxItems = defaultCacheMax
	}
	return &Fetcher{
		hc:               hc,
		lrcRedBase:       lrcRed,
		betterLyricsBase: better,
		biniLyricsBase:   bini,
		unisonBase:       unison,
		simpMusicBase:    simp,
		kpoeBases:        kpoe,
		lrclibBase:       lrclib,
		kugouSearchBase:  kgSearch,
		kugouLyricsBase:  kgLyrics,
		megalobizBase:    megalobiz,
		geniusBase:       genius,
		cacheTTL:         ttl,
		maxCacheItems:    maxItems,
		disk:             cache.NewDiskCache(cfg.CacheDir, defaultDiskCacheBytes, ttl),
		providerOrder:    NormalizeProviderOrder(cfg.ProviderOrder),
		cache:            make(map[string]*list.Element),
		order:            list.New(),
	}
}

// SetProviderOrder updates the preferred lyrics provider ranking order.
func (f *Fetcher) SetProviderOrder(order []string) {
	if f == nil {
		return
	}
	norm := NormalizeProviderOrder(order)
	f.mu.Lock()
	f.providerOrder = norm
	f.mu.Unlock()
}

// ProviderOrder returns a copy of the current lyrics provider ranking order.
func (f *Fetcher) ProviderOrder() []string {
	if f == nil {
		return DefaultProviderOrder()
	}
	f.mu.Lock()
	out := slices.Clone(f.providerOrder)
	f.mu.Unlock()
	if len(out) == 0 {
		return DefaultProviderOrder()
	}
	return out
}

// CleanTitle strips noisy YouTube Music suffixes like "(Official Video)" or "[Lyrics]".
func CleanTitle(title string) string {
	s := strings.TrimSpace(title)
	if s == "" {
		return ""
	}
	s = noiseParenRe.ReplaceAllString(s, "")
	return strings.TrimSpace(s)
}

// PrimaryArtist normalizes YouTube Music artist strings for provider lookup.
func PrimaryArtist(artist string) string {
	s := strings.TrimSpace(artist)
	if s == "" {
		return ""
	}
	s = topicSuffix.ReplaceAllString(s, "")
	s = featSplitRe.ReplaceAllString(s, "")
	if idx := strings.IndexAny(s, ",;&"); idx > 0 {
		s = s[:idx]
	}
	return strings.TrimSpace(s)
}

func (f *Fetcher) cacheKey(q TrackQuery) string {
	return "v2|" + strings.ToLower(strings.TrimSpace(q.VideoID)) + "|" +
		strings.ToLower(CleanTitle(q.Title)) + "|" +
		strings.ToLower(PrimaryArtist(q.Artist))
}

func (f *Fetcher) getCached(key string) (State, bool) {
	f.mu.Lock()
	if el, ok := f.cache[key]; ok {
		it := el.Value.(*cacheItem)
		if time.Now().After(it.expiresAt) {
			f.order.Remove(el)
			delete(f.cache, key)
		} else {
			f.order.MoveToFront(el)
			st := it.state
			f.mu.Unlock()
			return st, true
		}
	}
	f.mu.Unlock()

	if f.disk != nil {
		if raw, ok := f.disk.Get(key); ok {
			var entry diskCacheEntry
			if json.Unmarshal(raw, &entry) == nil && len(entry.State.Sources) > 0 {
				if time.Now().After(entry.ExpiresAt) {
					f.disk.Delete(key)
					return State{}, false
				}
				f.putMemoryCached(key, entry.State, entry.ExpiresAt)
				return entry.State, true
			}
			f.disk.Delete(key)
		}
	}
	return State{}, false
}

func (f *Fetcher) putMemoryCached(key string, st State, expiresAt time.Time) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if el, ok := f.cache[key]; ok {
		it := el.Value.(*cacheItem)
		it.state = st
		it.expiresAt = expiresAt
		f.order.MoveToFront(el)
		return
	}
	for f.order.Len() >= f.maxCacheItems {
		back := f.order.Back()
		if back == nil {
			break
		}
		f.order.Remove(back)
		delete(f.cache, back.Value.(*cacheItem).key)
	}
	el := f.order.PushFront(&cacheItem{
		key:       key,
		state:     st,
		expiresAt: expiresAt,
	})
	f.cache[key] = el
}

func (f *Fetcher) putCached(key string, st State) {
	if len(st.Sources) == 0 {
		return
	}
	exp := time.Now().Add(f.cacheTTL)
	f.putMemoryCached(key, st, exp)
	if f.disk != nil {
		if raw, err := json.Marshal(diskCacheEntry{State: st, ExpiresAt: exp}); err == nil {
			_ = f.disk.Put(key, raw)
		}
	}
}

// PruneCache removes expired entries, compacts legacy files, and enforces the disk cache limit.
func (f *Fetcher) PruneCache() {
	if f == nil || f.disk == nil {
		return
	}
	f.disk.Prune()
}

// ClearCache clears both the in-memory LRU cache and the on-disk lyrics cache.
func (f *Fetcher) ClearCache() {
	if f == nil {
		return
	}
	f.mu.Lock()
	f.cache = make(map[string]*list.Element)
	f.order.Init()
	f.mu.Unlock()
	if f.disk != nil {
		cache.CleanDir(f.disk.Dir())
	}
}

// Fetch queries all configured pure-Go lyrics providers in parallel and returns ranked results.
func (f *Fetcher) Fetch(
	ctx context.Context,
	q TrackQuery,
	ytFallback func(context.Context) (domain.LyricsData, error),
) State {
	key := f.cacheKey(q)
	if cached, ok := f.getCached(key); ok {
		cached.VideoID = q.VideoID
		cached.Sources = RankSources(cached.Sources, f.ProviderOrder())
		cached.ActiveIndex = 0
		return cached
	}

	title := CleanTitle(q.Title)
	artist := PrimaryArtist(q.Artist)
	album := strings.TrimSpace(q.Album)
	durSec := 0
	if q.DurationMs > 0 {
		durSec = int((q.DurationMs + 500) / 1000)
	}

	var (
		wg      sync.WaitGroup
		mu      sync.Mutex
		results []*SourceResult
	)
	add := func(src *SourceResult) {
		if src == nil || len(src.Lines) == 0 || IsInstrumentalNotice(src.PlainText) {
			return
		}
		mu.Lock()
		results = append(results, src)
		mu.Unlock()
	}

	if title != "" && artist != "" {
		wg.Add(9)
		go func() {
			defer wg.Done()
			add(f.fetchLRCRed(ctx, title, artist, album, durSec))
		}()
		go func() {
			defer wg.Done()
			add(f.fetchBetterLyrics(ctx, title, artist, album, durSec))
		}()
		go func() {
			defer wg.Done()
			add(f.fetchBiniLyrics(ctx, title, artist, album, durSec))
		}()
		go func() {
			defer wg.Done()
			add(f.fetchUnison(ctx, title, artist, album, durSec))
		}()
		go func() {
			defer wg.Done()
			add(f.fetchLyricsPlus(ctx, title, artist, album, durSec))
		}()
		go func() {
			defer wg.Done()
			add(f.fetchLRCLIB(ctx, title, artist, album, durSec))
		}()
		go func() {
			defer wg.Done()
			add(f.fetchKuGou(ctx, title, artist, durSec))
		}()
		go func() {
			defer wg.Done()
			add(f.fetchMegalobiz(ctx, title, artist))
		}()
		go func() {
			defer wg.Done()
			add(f.fetchGenius(ctx, title, artist))
		}()
	}

	if strings.TrimSpace(q.VideoID) != "" {
		wg.Add(1)
		go func() {
			defer wg.Done()
			add(f.fetchSimpMusic(ctx, q.VideoID, durSec))
		}()
	}

	if ytFallback != nil {
		wg.Add(1)
		go func() {
			defer wg.Done()
			d, err := ytFallback(ctx)
			if err != nil {
				return
			}
			ds := FromDomainLyrics(d)
			for _, src := range ds.Sources {
				add(src)
			}
		}()
	}

	wg.Wait()

	if len(results) == 0 {
		return State{
			VideoID: q.VideoID,
			Err:     "Lyrics unavailable for this track.",
		}
	}

	results = RankSources(results, f.ProviderOrder())

	deduped := make([]*SourceResult, 0, len(results))
	seen := make(map[string]struct{}, len(results))
	for _, r := range results {
		k := strings.ToLower(r.Provider) + "|" + strconv.FormatBool(r.IsWordSynced) + "|" + strconv.FormatBool(r.IsLineSynced)
		if _, dup := seen[k]; dup {
			continue
		}
		seen[k] = struct{}{}
		deduped = append(deduped, r)
	}

	out := State{
		VideoID:     q.VideoID,
		Sources:     deduped,
		ActiveIndex: 0,
	}
	f.putCached(key, out)
	return out
}

func (f *Fetcher) getBytes(ctx context.Context, targetURL string, headers map[string]string) ([]byte, bool) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, targetURL, nil)
	if err != nil {
		return nil, false
	}
	for k, v := range headers {
		req.Header.Set(k, v)
	}
	resp, err := f.hc.Do(req)
	if err != nil {
		return nil, false
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return nil, false
	}
	data, err := io.ReadAll(io.LimitReader(resp.Body, maxLyricsBodyBytes))
	if err != nil {
		return nil, false
	}
	return data, true
}

func (f *Fetcher) fetchLRCRed(ctx context.Context, title, artist, album string, durSec int) *SourceResult {
	params := url.Values{}
	params.Set("track", title)
	params.Set("artist", artist)
	if album != "" {
		params.Set("album", album)
	}
	if durSec > 0 {
		params.Set("duration", strconv.Itoa(durSec))
	}
	matchURL := f.lrcRedBase + "/match.json?" + params.Encode()
	body, ok := f.getBytes(ctx, matchURL, nil)
	if !ok {
		return nil
	}
	var match struct {
		Hits []struct {
			ISRC string `json:"isrc"`
		} `json:"hits"`
	}
	if json.Unmarshal(body, &match) != nil || len(match.Hits) == 0 {
		return nil
	}
	isrc := strings.TrimSpace(match.Hits[0].ISRC)
	if isrc == "" {
		return nil
	}
	songURL := fmt.Sprintf("%s/s/%s.song.json", f.lrcRedBase, url.PathEscape(isrc))
	songBody, ok := f.getBytes(ctx, songURL, nil)
	if !ok {
		return nil
	}
	res, err := ParseLrcRedJSON(songBody)
	if err != nil {
		return nil
	}
	return res
}

func (f *Fetcher) fetchBiniLyrics(ctx context.Context, title, artist, album string, durSec int) *SourceResult {
	params := url.Values{}
	params.Set("track", title)
	params.Set("artist", artist)
	if album != "" {
		params.Set("album", album)
	}
	if durSec > 0 {
		params.Set("duration", strconv.Itoa(durSec))
	}
	searchURL := f.biniLyricsBase + "/?" + params.Encode()
	body, ok := f.getBytes(ctx, searchURL, nil)
	if !ok {
		return nil
	}
	var payload struct {
		Results []struct {
			LyricsURL string `json:"lyricsUrl"`
		} `json:"results"`
	}
	if json.Unmarshal(body, &payload) != nil || len(payload.Results) == 0 {
		return nil
	}
	lyricsURL := strings.TrimSpace(payload.Results[0].LyricsURL)
	if lyricsURL == "" {
		return nil
	}
	ttmlBody, ok := f.getBytes(ctx, lyricsURL, nil)
	if !ok {
		return nil
	}
	res, err := ParseTTML(string(ttmlBody))
	if err != nil {
		return nil
	}
	res.Provider = "BiniLyrics"
	return res
}

func (f *Fetcher) fetchUnison(ctx context.Context, title, artist, album string, durSec int) *SourceResult {
	params := url.Values{}
	params.Set("song", title)
	params.Set("artist", artist)
	if album != "" {
		params.Set("album", album)
	}
	if durSec > 0 {
		params.Set("duration", strconv.Itoa(durSec))
	}
	body, ok := f.getBytes(ctx, f.unisonBase+"/lyrics?"+params.Encode(), nil)
	if !ok {
		return nil
	}
	var payload struct {
		Success bool `json:"success"`
		Data    *struct {
			Format   string `json:"format"`
			SyncType string `json:"syncType"`
			Lyrics   string `json:"lyrics"`
		} `json:"data"`
	}
	if json.Unmarshal(body, &payload) != nil || !payload.Success || payload.Data == nil {
		return nil
	}
	raw := strings.TrimSpace(payload.Data.Lyrics)
	if raw == "" {
		return nil
	}
	format := strings.ToLower(strings.TrimSpace(payload.Data.Format))
	if format == "ttml" || strings.HasPrefix(raw, "<") {
		if res, err := ParseTTML(raw); err == nil {
			res.Provider = "Unison"
			return res
		}
	}
	if format == "json" || strings.HasPrefix(raw, "{") {
		if res, err := ParseKPoeJSON([]byte(raw)); err == nil {
			res.Provider = "Unison"
			return res
		}
	}
	if lines := ParseLRC(raw); len(lines) > 0 {
		var plain strings.Builder
		for i, ln := range lines {
			if i > 0 {
				plain.WriteByte('\n')
			}
			plain.WriteString(ln.Text)
		}
		return &SourceResult{
			Provider:     "Unison",
			Lines:        lines,
			PlainText:    plain.String(),
			IsLineSynced: true,
		}
	}
	return FromPlainText("Unison", raw)
}

func (f *Fetcher) fetchLyricsPlus(ctx context.Context, title, artist, album string, durSec int) *SourceResult {
	if len(f.kpoeBases) == 0 {
		return nil
	}
	params := url.Values{}
	params.Set("title", title)
	params.Set("artist", artist)
	if album != "" {
		params.Set("album", album)
	}
	if durSec > 0 {
		params.Set("duration", strconv.Itoa(durSec))
	}
	params.Set("source", "apple,lyricsplus,musixmatch,spotify,qq,deezer,musixmatch-word")
	qs := params.Encode()

	bases := make([]string, 0, len(f.kpoeBases))
	preferred, _ := f.lastGoodKPoe.Load().(string)
	if preferred != "" {
		bases = append(bases, preferred)
	}
	for _, b := range f.kpoeBases {
		trimmed := strings.TrimRight(b, "/")
		if trimmed == "" || trimmed == preferred {
			continue
		}
		bases = append(bases, trimmed)
	}
	if len(bases) == 0 {
		return nil
	}

	raceCtx, cancel := context.WithCancel(ctx)
	defer cancel()

	type kpoeHit struct {
		base string
		res  *SourceResult
	}
	ch := make(chan kpoeHit, len(bases))
	var wg sync.WaitGroup
	for _, base := range bases {
		wg.Add(1)
		go func(b string) {
			defer wg.Done()
			body, ok := f.getBytes(raceCtx, b+"/v2/lyrics/get?"+qs, nil)
			if !ok {
				return
			}
			res, err := ParseKPoeJSON(body)
			if err != nil || len(res.Lines) == 0 {
				return
			}
			if res.Provider == "" {
				res.Provider = "LyricsPlus"
			}
			select {
			case ch <- kpoeHit{base: b, res: res}:
			default:
			}
		}(base)
	}
	go func() {
		wg.Wait()
		close(ch)
	}()

	for hit := range ch {
		if hit.res != nil {
			f.lastGoodKPoe.Store(hit.base)
			cancel()
			return hit.res
		}
	}
	return nil
}

func (f *Fetcher) fetchBetterLyrics(ctx context.Context, title, artist, album string, durSec int) *SourceResult {
	params := url.Values{}
	params.Set("s", title)
	params.Set("a", artist)
	if album != "" {
		params.Set("al", album)
	}
	if durSec > 0 {
		params.Set("d", strconv.Itoa(durSec))
	}
	body, ok := f.getBytes(ctx, f.betterLyricsBase+"/getLyrics?"+params.Encode(), nil)
	if !ok {
		return nil
	}
	var payload struct {
		TTML   string `json:"ttml"`
		Lyrics string `json:"lyrics"`
	}
	if json.Unmarshal(body, &payload) == nil {
		if strings.TrimSpace(payload.TTML) != "" {
			if res := ParseProviderPayload("BetterLyrics", payload.TTML); res != nil {
				return res
			}
		}
		if strings.TrimSpace(payload.Lyrics) != "" {
			if res := ParseProviderPayload("BetterLyrics", payload.Lyrics); res != nil {
				return res
			}
		}
	}
	return ParseProviderPayload("BetterLyrics", string(body))
}

func (f *Fetcher) fetchSimpMusic(ctx context.Context, videoID string, durSec int) *SourceResult {
	body, ok := f.getBytes(ctx, f.simpMusicBase+"/v1/"+url.PathEscape(strings.TrimSpace(videoID)), nil)
	if !ok {
		return nil
	}
	type simpEntry struct {
		Duration       int    `json:"duration"`
		RichSyncLyrics string `json:"richSyncLyrics"`
		SyncedLyrics   string `json:"syncedLyrics"`
		PlainLyrics    string `json:"plainLyrics"`
	}
	var entries []simpEntry
	if json.Unmarshal(body, &entries) != nil {
		var wrap struct {
			Data []simpEntry `json:"data"`
		}
		if json.Unmarshal(body, &wrap) != nil {
			return nil
		}
		entries = wrap.Data
	}
	if len(entries) == 0 {
		return nil
	}
	bestIdx := -1
	bestDiff := math.MaxInt
	for i, e := range entries {
		if durSec > 0 && e.Duration > 0 {
			diff := e.Duration - durSec
			if diff < 0 {
				diff = -diff
			}
			if diff > 10 {
				continue
			}
			if diff < bestDiff {
				bestDiff = diff
				bestIdx = i
			}
		} else if bestIdx < 0 {
			bestIdx = i
		}
	}
	if bestIdx < 0 {
		return nil
	}
	e := entries[bestIdx]
	if strings.TrimSpace(e.RichSyncLyrics) != "" {
		if res := ParseProviderPayload("SimpMusic", e.RichSyncLyrics); res != nil {
			return res
		}
	}
	if strings.TrimSpace(e.SyncedLyrics) != "" {
		if res := ParseProviderPayload("SimpMusic", e.SyncedLyrics); res != nil {
			return res
		}
	}
	if strings.TrimSpace(e.PlainLyrics) != "" {
		return FromPlainText("SimpMusic", DecodeHTMLEntities(e.PlainLyrics))
	}
	return nil
}

func (f *Fetcher) fetchLRCLIB(ctx context.Context, title, artist, album string, durSec int) *SourceResult {
	headers := map[string]string{
		"Lrclib-Client": "takt-am-lyrics/1.11.2 (https://github.com/binimum/am-lyrics)",
	}
	// Try exact /api/get first when duration or album metadata is known.
	if durSec > 0 || album != "" {
		exact := url.Values{}
		exact.Set("track_name", title)
		exact.Set("artist_name", artist)
		if album != "" {
			exact.Set("album_name", album)
		}
		if durSec > 0 {
			exact.Set("duration", strconv.Itoa(durSec))
		}
		if body, ok := f.getBytes(ctx, f.lrclibBase+"/api/get?"+exact.Encode(), headers); ok {
			var single struct {
				SyncedLyrics string `json:"syncedLyrics"`
				PlainLyrics  string `json:"plainLyrics"`
			}
			if json.Unmarshal(body, &single) == nil {
				if res := parseLRCLIBEntry(single.SyncedLyrics, single.PlainLyrics); res != nil {
					return res
				}
			}
		}
	}

	params := url.Values{}
	params.Set("q", artist+" "+title)
	body, ok := f.getBytes(ctx, f.lrclibBase+"/api/search?"+params.Encode(), headers)
	if !ok {
		return nil
	}
	var results []struct {
		SyncedLyrics string `json:"syncedLyrics"`
		PlainLyrics  string `json:"plainLyrics"`
	}
	if json.Unmarshal(body, &results) != nil || len(results) == 0 {
		return nil
	}
	for _, r := range results {
		if res := parseLRCLIBEntry(r.SyncedLyrics, ""); res != nil {
			return res
		}
	}
	for _, r := range results {
		if res := parseLRCLIBEntry("", r.PlainLyrics); res != nil {
			return res
		}
	}
	return nil
}

func parseLRCLIBEntry(synced, plain string) *SourceResult {
	if strings.TrimSpace(synced) != "" {
		if res := ParseProviderPayload("LRCLIB", synced); res != nil {
			return res
		}
	}
	if strings.TrimSpace(plain) != "" {
		return FromPlainText("LRCLIB (unsynced)", DecodeHTMLEntities(plain))
	}
	return nil
}

func (f *Fetcher) fetchKuGou(ctx context.Context, title, artist string, durSec int) *SourceResult {
	searchParams := url.Values{}
	searchParams.Set("format", "json")
	searchParams.Set("keyword", artist+" "+title)
	searchParams.Set("page", "1")
	searchParams.Set("pagesize", "5")
	searchParams.Set("showtype", "1")
	body, ok := f.getBytes(ctx, f.kugouSearchBase+"/api/v3/search/song?"+searchParams.Encode(), nil)
	if !ok {
		return nil
	}
	var songResp struct {
		Data struct {
			Info []struct {
				Hash     string `json:"hash"`
				Duration int    `json:"duration"`
			} `json:"info"`
		} `json:"data"`
	}
	if json.Unmarshal(body, &songResp) != nil || len(songResp.Data.Info) == 0 {
		return nil
	}
	var chosenHash string
	var chosenDur int
	bestDiff := math.MaxInt
	for _, info := range songResp.Data.Info {
		if info.Hash == "" {
			continue
		}
		if durSec > 0 && info.Duration > 0 {
			diff := info.Duration - durSec
			if diff < 0 {
				diff = -diff
			}
			if diff > 8 {
				continue
			}
			if diff < bestDiff {
				bestDiff = diff
				chosenHash = info.Hash
				chosenDur = info.Duration
			}
		} else if chosenHash == "" {
			chosenHash = info.Hash
			chosenDur = info.Duration
		}
	}
	if chosenHash == "" {
		return nil
	}

	lyrParams := url.Values{}
	lyrParams.Set("ver", "1")
	lyrParams.Set("man", "yes")
	lyrParams.Set("client", "pc")
	lyrParams.Set("keyword", artist+" "+title)
	if chosenDur > 0 {
		lyrParams.Set("duration", strconv.Itoa(chosenDur*1000))
	} else if durSec > 0 {
		lyrParams.Set("duration", strconv.Itoa(durSec*1000))
	}
	lyrParams.Set("hash", chosenHash)
	lyrBody, ok := f.getBytes(ctx, f.kugouLyricsBase+"/search?"+lyrParams.Encode(), nil)
	if !ok {
		return nil
	}
	var candResp struct {
		Candidates []struct {
			ID        string `json:"id"`
			AccessKey string `json:"accesskey"`
		} `json:"candidates"`
	}
	if json.Unmarshal(lyrBody, &candResp) != nil || len(candResp.Candidates) == 0 {
		return nil
	}
	cand := candResp.Candidates[0]
	if cand.ID == "" || cand.AccessKey == "" {
		return nil
	}

	dlParams := url.Values{}
	dlParams.Set("ver", "1")
	dlParams.Set("client", "pc")
	dlParams.Set("id", cand.ID)
	dlParams.Set("accesskey", cand.AccessKey)
	dlParams.Set("fmt", "lrc")
	dlParams.Set("charset", "utf8")
	dlBody, ok := f.getBytes(ctx, f.kugouLyricsBase+"/download?"+dlParams.Encode(), nil)
	if !ok {
		return nil
	}
	var dlResp struct {
		Content string `json:"content"`
	}
	if json.Unmarshal(dlBody, &dlResp) != nil || strings.TrimSpace(dlResp.Content) == "" {
		return nil
	}
	decoded, err := base64.StdEncoding.DecodeString(strings.TrimSpace(dlResp.Content))
	if err != nil {
		return nil
	}
	raw := string(decoded)
	if IsInstrumentalNotice(raw) {
		return nil
	}
	res := ParseProviderPayload("KuGou", raw)
	if res == nil {
		return nil
	}
	res.Lines = StripKuGouMetadata(res.Lines, title, artist)
	if len(res.Lines) == 0 {
		return nil
	}
	var plain strings.Builder
	for i, ln := range res.Lines {
		if i > 0 {
			plain.WriteByte('\n')
		}
		plain.WriteString(ln.Text)
	}
	res.PlainText = plain.String()
	if IsInstrumentalNotice(res.PlainText) {
		return nil
	}
	return res
}

func (f *Fetcher) fetchMegalobiz(ctx context.Context, title, artist string) *SourceResult {
	params := url.Values{}
	params.Set("qry", artist+" "+title)
	body, ok := f.getBytes(ctx, f.megalobizBase+"/searchall?"+params.Encode(), nil)
	if !ok {
		return nil
	}
	doc, err := html.Parse(strings.NewReader(string(body)))
	if err != nil {
		return nil
	}
	wantTitle := strings.ToLower(title)
	var href string
	var walk func(*html.Node)
	walk = func(n *html.Node) {
		if href != "" || n == nil {
			return
		}
		if n.Type == html.ElementNode && n.Data == "a" {
			var cls, h string
			for _, a := range n.Attr {
				if a.Key == "class" {
					cls = a.Val
				} else if a.Key == "href" {
					h = a.Val
				}
			}
			if strings.Contains(cls, "entity_name") && h != "" && strings.Contains(strings.ToLower(nodeText(n)), wantTitle) {
				href = h
				return
			}
		}
		for c := n.FirstChild; c != nil; c = c.NextSibling {
			walk(c)
		}
	}
	walk(doc)
	if href == "" {
		return nil
	}
	target := href
	if strings.HasPrefix(href, "/") {
		target = f.megalobizBase + href
	}
	pageBody, ok := f.getBytes(ctx, target, nil)
	if !ok {
		return nil
	}
	pageDoc, err := html.Parse(strings.NewReader(string(pageBody)))
	if err != nil {
		return nil
	}
	var raw string
	var findLRC func(*html.Node)
	findLRC = func(n *html.Node) {
		if raw != "" || n == nil {
			return
		}
		if n.Type == html.ElementNode && (n.Data == "span" || n.Data == "div") {
			for _, a := range n.Attr {
				if (a.Key == "id" && strings.HasPrefix(a.Val, "lrc_")) || (a.Key == "class" && strings.Contains(a.Val, "lyrics_details")) {
					txt := strings.TrimSpace(nodeTextWithBreaks(n))
					if txt != "" {
						raw = txt
						return
					}
				}
			}
		}
		for c := n.FirstChild; c != nil; c = c.NextSibling {
			findLRC(c)
		}
	}
	findLRC(pageDoc)
	if raw == "" {
		return nil
	}
	return ParseProviderPayload("Megalobiz", raw)
}

func (f *Fetcher) fetchGenius(ctx context.Context, title, artist string) *SourceResult {
	// Genius/Cloudflare blocks browser-claiming User-Agents from Go's TLS stack; send a plain app UA.
	headers := map[string]string{"User-Agent": "Takt/1.0"}
	params := url.Values{}
	params.Set("q", artist+" "+title)
	body, ok := f.getBytes(ctx, f.geniusBase+"/api/search/multi?"+params.Encode(), headers)
	if !ok {
		return nil
	}
	var payload struct {
		Response struct {
			Sections []struct {
				Type string `json:"type"`
				Hits []struct {
					Type   string `json:"type"`
					Result struct {
						URL           string `json:"url"`
						Title         string `json:"title"`
						PrimaryArtist struct {
							Name string `json:"name"`
						} `json:"primary_artist"`
					} `json:"result"`
				} `json:"hits"`
			} `json:"sections"`
		} `json:"response"`
	}
	if json.Unmarshal(body, &payload) != nil {
		return nil
	}
	wantTitle := strings.ToLower(title)
	var songURL string
	for _, sec := range payload.Response.Sections {
		if sec.Type != "song" && sec.Type != "top_hit" {
			continue
		}
		for _, hit := range sec.Hits {
			if hit.Type != "song" && sec.Type != "song" {
				continue
			}
			u := strings.TrimSpace(hit.Result.URL)
			if u == "" {
				continue
			}
			if strings.Contains(strings.ToLower(hit.Result.Title), wantTitle) || songURL == "" {
				songURL = u
				if strings.Contains(strings.ToLower(hit.Result.Title), wantTitle) {
					break
				}
			}
		}
	}
	if songURL == "" {
		return nil
	}
	pageBody, ok := f.getBytes(ctx, songURL, headers)
	if !ok {
		return nil
	}
	doc, err := html.Parse(strings.NewReader(string(pageBody)))
	if err != nil {
		return nil
	}
	var buf strings.Builder
	var collect func(*html.Node)
	collect = func(n *html.Node) {
		if n == nil {
			return
		}
		if n.Type == html.ElementNode && n.Data == "div" {
			for _, a := range n.Attr {
				if a.Key == "data-lyrics-container" && a.Val == "true" {
					if buf.Len() > 0 {
						buf.WriteByte('\n')
					}
					buf.WriteString(nodeTextWithBreaks(n))
					return
				}
			}
		}
		for c := n.FirstChild; c != nil; c = c.NextSibling {
			collect(c)
		}
	}
	collect(doc)
	raw := strings.TrimSpace(buf.String())
	if raw == "" {
		return nil
	}
	return FromPlainText("Genius", raw)
}

func nodeText(n *html.Node) string {
	var b strings.Builder
	var walk func(*html.Node)
	walk = func(cur *html.Node) {
		if cur.Type == html.TextNode {
			b.WriteString(cur.Data)
		}
		for c := cur.FirstChild; c != nil; c = c.NextSibling {
			walk(c)
		}
	}
	walk(n)
	return b.String()
}

func nodeTextWithBreaks(n *html.Node) string {
	var b strings.Builder
	var walk func(*html.Node)
	walk = func(cur *html.Node) {
		if cur.Type == html.TextNode {
			b.WriteString(cur.Data)
			return
		}
		if cur.Type == html.ElementNode {
			if cur.Data == "br" {
				b.WriteByte('\n')
				return
			}
			if cur.Data == "div" {
				for _, a := range cur.Attr {
					if a.Key == "data-exclude-from-selection" && a.Val == "true" {
						return
					}
				}
			}
		}
		for c := cur.FirstChild; c != nil; c = c.NextSibling {
			walk(c)
		}
	}
	walk(n)
	return b.String()
}
