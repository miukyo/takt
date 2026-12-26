package spotify

import (
	"context"
	"encoding/json"
	"fmt"
	"math"
	"regexp"
	"strings"
	"sync"
	"sync/atomic"
	"time"
	"unicode"

	"golang.org/x/text/unicode/norm"

	"takt/internal/cache"
	"takt/internal/domain"
)

const (
	minMatchScore          = 12.0
	confidentMatchScore    = 22.0
	matchCacheVersion      = "v1"
	matchCacheMaxMemory    = 2048
	matchCacheDiskMaxBytes = 8 << 20
	matchCacheDiskTTL      = 30 * 24 * time.Hour
)

var (
	featParenRe = regexp.MustCompile(`(?i)[\(\[\{]\s*(?:feat\.?|featuring|ft\.?|with)\s+([^\)\]\}]*?)[\)\]\}]`)
	featTailRe  = regexp.MustCompile(`(?i)\s+(?:feat\.?|featuring|ft\.?)\s+(.+)$`)
	titleNoiseRe = regexp.MustCompile(
		`(?i)(?:\s*[-–—]\s*(?:\d{4}\s+)?(?:digital\s+)?remaster(?:ed)?(?:\s+\d{4})?(?:\s+version)?\s*$` +
			`|\s*[-–—]\s*(?:radio\s+edit|album\s+version|single\s+version|original\s+mix|explicit|clean)\s*$` +
			`|\s*[\(\[\{]\s*(?:\d{4}\s+)?(?:digital\s+)?remaster(?:ed)?(?:\s+\d{4})?(?:\s+version)?\s*[\)\]\}]` +
			`|\s*[\(\[\{]\s*(?:deluxe|expanded|special|anniversary|collector'?s?|standard|bonus\s+track|explicit|clean|album\s+version|single\s+version|original\s+mix|mono|stereo|official\s+(?:music\s+)?(?:video|audio|visualizer|lyric\s+video)|lyrics?|audio|visualizer|music\s+video|hq|hd|from\s+["'“].*?["'”])\s*(?:edition|version|remaster)?\s*[\)\]\}]` +
			`|\s*[\(\[\{]\s*from\s+[^)\]}]+[\)\]\}]` +
			`)`,
	)
	albumNoiseRe = regexp.MustCompile(
		`(?i)(?:\s*[-–—]\s*(?:deluxe|expanded|special|anniversary|remaster(?:ed)?).*$` +
			`|\s*[\(\[\{]\s*(?:deluxe|expanded|special|anniversary|collector'?s?|bonus\s+track|explicit|clean|remaster(?:ed)?|\d{4}\s+remaster).*?[\)\]\}]` +
			`)`,
	)
	versionRe = regexp.MustCompile(`(?i)\b(live|en vivo|ao vivo|remix|club mix|dub mix|extended mix|vip mix|acoustic|unplugged|instrumental|karaoke|demo|sped up|slowed|reverb|nightcore|a ?cappella|cover|tribute|8d|lo-?fi|piano version|orchestral|radio edit|extended|clean|edited|censored)\b`)
	artistSepRe = regexp.MustCompile(`(?i)\s*(?:,|&|·|\bfeat\.?\b|\bft\.?\b|\bfeaturing\b)\s*`)
)

// MatchCache caches positive Spotify-to-YouTube-Music track matches in memory and on disk.
type MatchCache struct {
	mu   sync.RWMutex
	mem  map[string]domain.Track
	disk *cache.DiskCache
}

// NewMatchCache creates a bounded two-tier match cache rooted at dir (memory-only when dir is empty).
func NewMatchCache(dir string) *MatchCache {
	mc := &MatchCache{
		mem: make(map[string]domain.Track),
	}
	if strings.TrimSpace(dir) != "" {
		mc.disk = cache.NewDiskCache(dir, matchCacheDiskMaxBytes, matchCacheDiskTTL)
	}
	return mc
}

func matchCacheKey(sp TrackItem) string {
	if id := strings.TrimSpace(sp.ID); id != "" {
		return matchCacheVersion + "|id:" + id
	}
	return matchCacheVersion + "|meta:" + normText(sp.Title) + "|" + normText(strings.Join(sp.Artists, ",")) + "|" + fmt.Sprintf("%d", sp.DurationMs/1000)
}

// Get returns a cached YouTube Music match for sp if present and valid.
func (c *MatchCache) Get(sp TrackItem) (domain.Track, bool) {
	if c == nil {
		return domain.Track{}, false
	}
	key := matchCacheKey(sp)
	c.mu.RLock()
	tr, ok := c.mem[key]
	c.mu.RUnlock()
	if ok && tr.ID != "" {
		return tr, true
	}
	if c.disk == nil {
		return domain.Track{}, false
	}
	raw, ok := c.disk.Get(key)
	if !ok {
		return domain.Track{}, false
	}
	var decoded domain.Track
	if err := json.Unmarshal(raw, &decoded); err != nil || decoded.ID == "" {
		return domain.Track{}, false
	}
	c.mu.Lock()
	if c.mem == nil || len(c.mem) >= matchCacheMaxMemory {
		c.mem = make(map[string]domain.Track, matchCacheMaxMemory/4)
	}
	c.mem[key] = decoded
	c.mu.Unlock()
	return decoded, true
}

// Put stores a positive match for sp in memory and on disk.
func (c *MatchCache) Put(sp TrackItem, tr domain.Track) {
	if c == nil || tr.ID == "" {
		return
	}
	key := matchCacheKey(sp)
	c.mu.Lock()
	if c.mem == nil || len(c.mem) >= matchCacheMaxMemory {
		c.mem = make(map[string]domain.Track, matchCacheMaxMemory/4)
	}
	c.mem[key] = tr
	c.mu.Unlock()
	if c.disk != nil {
		if raw, err := json.Marshal(tr); err == nil {
			_ = c.disk.Put(key, raw)
		}
	}
}

// Prune removes expired entries, compacts legacy files, and enforces the disk cache limit.
func (c *MatchCache) Prune() {
	if c == nil || c.disk == nil {
		return
	}
	c.disk.Prune()
}

// Clear removes all cached matches from memory and disk.
func (c *MatchCache) Clear() {
	if c == nil {
		return
	}
	c.mu.Lock()
	c.mem = make(map[string]domain.Track)
	c.mu.Unlock()
	if c.disk != nil {
		cache.CleanDir(c.disk.Dir())
	}
}

// MatchTrack searches YouTube Music using searchFn and selects the best scoring candidate.
func MatchTrack(
	ctx context.Context,
	sp TrackItem,
	searchFn func(context.Context, string) ([]domain.Track, error),
) (domain.Track, bool) {
	if strings.TrimSpace(sp.Title) == "" || searchFn == nil {
		return domain.Track{}, false
	}
	queries := buildSearchQueries(sp)
	if len(queries) == 0 {
		return domain.Track{}, false
	}

	seen := make(map[string]struct{}, 16)
	var best domain.Track
	bestScore := -1e9
	found := false

	for i, q := range queries {
		if ctx.Err() != nil {
			break
		}
		cands, err := searchFn(ctx, q)
		if err != nil {
			continue
		}
		for _, cand := range cands {
			if cand.ID == "" {
				continue
			}
			if _, dup := seen[cand.ID]; dup {
				continue
			}
			seen[cand.ID] = struct{}{}
			sc := scoreCandidate(sp, cand)
			if sc > bestScore {
				bestScore = sc
				best = cand
				found = true
			}
		}
		if i == 0 && found && bestScore >= confidentMatchScore {
			break
		}
	}
	if !found || bestScore < minMatchScore {
		return domain.Track{}, false
	}
	return best, true
}

// MatchTrackCached checks mc before searching YouTube Music and caches positive matches.
func MatchTrackCached(
	ctx context.Context,
	sp TrackItem,
	mc *MatchCache,
	searchFn func(context.Context, string) ([]domain.Track, error),
) (domain.Track, bool) {
	if strings.TrimSpace(sp.Title) == "" {
		return domain.Track{}, false
	}
	if mc != nil {
		if cached, ok := mc.Get(sp); ok {
			return cached, true
		}
	}
	tr, ok := MatchTrack(ctx, sp, searchFn)
	if ok && tr.ID != "" && mc != nil {
		mc.Put(sp, tr)
	}
	return tr, ok
}

func buildSearchQueries(sp TrackItem) []string {
	cleanTitle := cleanQueryTitle(sp.Title)
	if cleanTitle == "" {
		cleanTitle = strings.TrimSpace(sp.Title)
	}
	a1 := cleanArtistName(sp.PrimaryArtist())
	a2 := ""
	normTitle := normText(cleanTitle)
	for _, raw := range sp.Artists {
		cleaned := cleanArtistName(raw)
		if cleaned == "" || strings.EqualFold(cleaned, a1) {
			continue
		}
		na := normText(cleaned)
		if na != "" && !hasWordBoundarySubstr(na, normTitle) {
			a2 = cleaned
			break
		}
	}

	var queries []string
	add := func(q string) {
		q = strings.Join(strings.Fields(q), " ")
		if q == "" {
			return
		}
		for _, prev := range queries {
			if strings.EqualFold(prev, q) {
				return
			}
		}
		queries = append(queries, q)
	}

	if a2 != "" {
		add(cleanTitle + " " + a1 + " " + a2)
		add(cleanTitle + " " + a1)
	} else {
		add(cleanTitle + " " + a1)
		rawQ := strings.Join(strings.Fields(sp.Title+" "+a1), " ")
		if !strings.EqualFold(rawQ, queries[0]) {
			add(rawQ)
		} else if alb := cleanAlbumForMatch(sp.Album); alb != "" {
			add(cleanTitle + " " + a1 + " " + alb)
		}
	}
	if len(queries) > 2 {
		queries = queries[:2]
	}
	return queries
}

func scoreCandidate(sp TrackItem, cand domain.Track) float64 {
	spCore := cleanTitleForMatch(sp.Title)
	cCore := cleanTitleForMatch(cand.Title)
	spFull := normText(sp.Title)
	cFull := normText(cand.Title)

	score := 0.0
	switch {
	case spCore != "" && (spCore == cCore || compactText(spCore) == compactText(cCore)):
		score += 16
		if spFull != "" && spFull == cFull {
			score += 1
		}
	default:
		shorter, longer := spCore, cCore
		if len([]rune(shorter)) > len([]rune(longer)) {
			shorter, longer = longer, shorter
		}
		if len([]rune(shorter)) >= 3 && hasWordBoundarySubstr(shorter, longer) &&
			float64(len([]rune(shorter)))/float64(len([]rune(longer))) >= 0.55 {
			score += 11
		} else {
			dice := diceTokenOverlap(spCore, cCore)
			switch {
			case dice >= 0.5:
				score += dice * 13
			case dice >= 0.35:
				score += dice * 8
			default:
				score -= 12
			}
		}
	}

	spPrimary := normText(cleanArtistName(sp.PrimaryArtist()))
	spArtistsRaw := append([]string(nil), sp.Artists...)
	spArtistsRaw = append(spArtistsRaw, extractFeaturedArtists(sp.Title)...)
	spAll := splitArtistNames(spArtistsRaw)

	candArtistsRaw := make([]string, 0, len(cand.Artists)+2)
	for _, a := range cand.Artists {
		candArtistsRaw = append(candArtistsRaw, a.Name)
	}
	candArtistsRaw = append(candArtistsRaw, extractFeaturedArtists(cand.Title)...)
	candAll := splitArtistNames(candArtistsRaw)

	if len(spAll) > 0 {
		primaryQ := 0.0
		if spPrimary != "" {
			for _, ca := range candAll {
				if q := artistMatchScore(spPrimary, ca); q > primaryQ {
					primaryQ = q
				}
			}
		}
		secondaryTotal := 0
		secondaryMatched := 0
		for _, sa := range spAll {
			if sa == spPrimary {
				continue
			}
			secondaryTotal++
			for _, ca := range candAll {
				if artistMatchScore(sa, ca) >= 0.8 {
					secondaryMatched++
					break
				}
			}
		}
		switch {
		case primaryQ >= 0.99:
			score += 14
		case primaryQ >= 0.8:
			score += 11
		case secondaryMatched > 0:
			score += 6
		case len(cand.Artists) > 0:
			score -= 16
		default:
			score -= 12
		}
		if primaryQ >= 0.8 && secondaryTotal > 0 {
			score += 4 * (float64(secondaryMatched) / float64(secondaryTotal))
		}
	}

	if sp.DurationMs > 0 && cand.DurationSec > 0 {
		targetSec := float64(sp.DurationMs) / 1000.0
		diff := math.Abs(targetSec - float64(cand.DurationSec))
		switch {
		case diff <= 2:
			score += 6
		case diff <= 5:
			score += 4
		case diff <= 10:
			score += 1
		case diff <= 20:
			score -= 4
		case diff > targetSec*0.12:
			score -= 12
		default:
			score -= 6
		}
	}

	spTags := extractVersionTags(sp.Title)
	cTags := extractVersionTags(cand.Title)
	for tag := range cTags {
		if _, ok := spTags[tag]; !ok {
			switch tag {
			case "radio edit", "extended", "clean":
				score -= 8
			default:
				score -= 18
			}
		}
	}
	for tag := range spTags {
		if _, ok := cTags[tag]; ok {
			score += 5
		} else {
			score -= 10
		}
	}

	if sp.Album != "" && cand.Album != nil && cand.Album.Name != "" {
		spAlb := cleanAlbumForMatch(sp.Album)
		cAlb := cleanAlbumForMatch(cand.Album.Name)
		if spAlb != "" && cAlb != "" {
			if spAlb == cAlb || compactText(spAlb) == compactText(cAlb) {
				score += 4
			} else if (len([]rune(spAlb)) >= 3 && hasWordBoundarySubstr(spAlb, cAlb)) ||
				(len([]rune(cAlb)) >= 3 && hasWordBoundarySubstr(cAlb, spAlb)) ||
				diceTokenOverlap(spAlb, cAlb) >= 0.7 {
				score += 2
			}
		}
	}
	return score
}

func normText(s string) string {
	decomposed := norm.NFD.String(strings.ToLower(strings.TrimSpace(s)))
	var b strings.Builder
	b.Grow(len(decomposed))
	prevSpace := false
	for _, r := range decomposed {
		if unicode.Is(unicode.Mn, r) {
			continue
		}
		if unicode.IsLetter(r) || unicode.IsDigit(r) {
			b.WriteRune(r)
			prevSpace = false
		} else if !prevSpace {
			b.WriteByte(' ')
			prevSpace = true
		}
	}
	return strings.TrimSpace(norm.NFC.String(b.String()))
}

func compactText(s string) string {
	return strings.ReplaceAll(s, " ", "")
}

func cleanArtistName(name string) string {
	s := strings.TrimSpace(name)
	if len(s) >= len(" - topic") && strings.EqualFold(s[len(s)-len(" - topic"):], " - topic") {
		s = strings.TrimSpace(s[:len(s)-len(" - topic")])
	}
	return s
}

func splitArtistNames(names []string) []string {
	seen := make(map[string]struct{}, len(names)*2)
	out := make([]string, 0, len(names)*2)
	add := func(raw string) {
		n := normText(cleanArtistName(raw))
		if n == "" {
			return
		}
		if _, ok := seen[n]; ok {
			return
		}
		seen[n] = struct{}{}
		out = append(out, n)
	}
	for _, name := range names {
		cleaned := cleanArtistName(name)
		if cleaned == "" {
			continue
		}
		add(cleaned)
		for _, part := range artistSepRe.Split(cleaned, -1) {
			add(part)
		}
	}
	return out
}

func extractFeaturedArtists(title string) []string {
	var out []string
	for _, m := range featParenRe.FindAllStringSubmatch(title, -1) {
		if len(m) == 2 && strings.TrimSpace(m[1]) != "" {
			out = append(out, m[1])
		}
	}
	stripped := featParenRe.ReplaceAllString(title, " ")
	if m := featTailRe.FindStringSubmatch(stripped); len(m) == 2 && strings.TrimSpace(m[1]) != "" {
		out = append(out, m[1])
	}
	return out
}

func cleanTitleForMatch(title string) string {
	s := featParenRe.ReplaceAllString(title, " ")
	s = featTailRe.ReplaceAllString(s, " ")
	for range 3 {
		next := titleNoiseRe.ReplaceAllString(s, " ")
		if next == s {
			break
		}
		s = next
	}
	s = versionRe.ReplaceAllString(s, " ")
	return normText(s)
}

func cleanQueryTitle(title string) string {
	s := featParenRe.ReplaceAllString(title, " ")
	s = featTailRe.ReplaceAllString(s, " ")
	for range 3 {
		next := titleNoiseRe.ReplaceAllString(s, " ")
		if next == s {
			break
		}
		s = next
	}
	return strings.Join(strings.Fields(s), " ")
}

func cleanAlbumForMatch(album string) string {
	s := albumNoiseRe.ReplaceAllString(album, " ")
	return normText(s)
}

func extractVersionTags(title string) map[string]struct{} {
	matches := versionRe.FindAllString(strings.ToLower(title), -1)
	tags := make(map[string]struct{}, len(matches))
	for _, m := range matches {
		tag := strings.Join(strings.Fields(m), " ")
		switch {
		case tag == "en vivo" || tag == "ao vivo":
			tag = "live"
		case tag == "unplugged":
			tag = "acoustic"
		case tag == "edited" || tag == "censored":
			tag = "clean"
		case tag == "a cappella" || tag == "acappella":
			tag = "acapella"
		case tag == "lo-fi" || tag == "lofi":
			tag = "lofi"
		case strings.HasSuffix(tag, " mix"):
			tag = "remix"
		}
		tags[tag] = struct{}{}
	}
	return tags
}

func artistMatchScore(spArtist, candArtist string) float64 {
	if spArtist == "" || candArtist == "" {
		return 0
	}
	if spArtist == candArtist || compactText(spArtist) == compactText(candArtist) {
		return 1.0
	}
	shorter, longer := spArtist, candArtist
	if len([]rune(shorter)) > len([]rune(longer)) {
		shorter, longer = longer, shorter
	}
	if len([]rune(shorter)) >= 3 && hasWordBoundarySubstr(shorter, longer) {
		return 0.85
	}
	if diceTokenOverlap(spArtist, candArtist) >= 0.7 {
		return 0.85
	}
	return 0
}

func hasWordBoundarySubstr(needle, haystack string) bool {
	if needle == "" || haystack == "" {
		return false
	}
	paddedNeedle := " " + needle + " "
	paddedHaystack := " " + haystack + " "
	return strings.Contains(paddedHaystack, paddedNeedle)
}

func diceTokenOverlap(a, b string) float64 {
	ta := strings.Fields(a)
	tb := strings.Fields(b)
	if len(ta) == 0 || len(tb) == 0 {
		return 0
	}
	countsB := make(map[string]int, len(tb))
	for _, t := range tb {
		countsB[t]++
	}
	hits := 0
	for _, t := range ta {
		if countsB[t] > 0 {
			countsB[t]--
			hits++
		}
	}
	return float64(2*hits) / float64(len(ta)+len(tb))
}

// ResolveTracks matches items concurrently with bounded workers and preserves input order for matched tracks.
func ResolveTracks(
	ctx context.Context,
	items []TrackItem,
	concurrency int,
	searchFn func(context.Context, string) ([]domain.Track, error),
	onProgress func(done, total int),
) []domain.Track {
	return ResolveTracksCached(ctx, items, concurrency, nil, searchFn, onProgress)
}

// ResolveTracksCached matches items concurrently using mc when provided, preserving input order for matched tracks.
func ResolveTracksCached(
	ctx context.Context,
	items []TrackItem,
	concurrency int,
	mc *MatchCache,
	searchFn func(context.Context, string) ([]domain.Track, error),
	onProgress func(done, total int),
) []domain.Track {
	if len(items) == 0 || (searchFn == nil && mc == nil) {
		return nil
	}
	if concurrency <= 0 {
		concurrency = 4
	}
	if concurrency > len(items) {
		concurrency = len(items)
	}
	type slot struct {
		track domain.Track
		ok    bool
	}
	results := make([]slot, len(items))
	jobs := make(chan int, len(items))
	for i := range items {
		jobs <- i
	}
	close(jobs)

	var done atomic.Int32
	total := len(items)
	var wg sync.WaitGroup
	for range concurrency {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for idx := range jobs {
				if ctx.Err() != nil {
					return
				}
				tr, ok := MatchTrackCached(ctx, items[idx], mc, searchFn)
				results[idx] = slot{track: tr, ok: ok}
				cur := int(done.Add(1))
				if onProgress != nil {
					onProgress(cur, total)
				}
			}
		}()
	}
	wg.Wait()

	out := make([]domain.Track, 0, len(items))
	for _, s := range results {
		if s.ok {
			out = append(out, s.track)
		}
	}
	return out
}
