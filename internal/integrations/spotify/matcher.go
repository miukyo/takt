package spotify

import (
	"context"
	"strings"
	"sync"
	"sync/atomic"
	"unicode"

	"takt/internal/domain"
)

// MatchTrack searches YouTube Music using searchFn and selects the best scoring candidate.
func MatchTrack(
	ctx context.Context,
	sp TrackItem,
	searchFn func(context.Context, string) ([]domain.Track, error),
) (domain.Track, bool) {
	if strings.TrimSpace(sp.Title) == "" || searchFn == nil {
		return domain.Track{}, false
	}
	q := strings.TrimSpace(sp.Title + " " + sp.PrimaryArtist())
	cands, err := searchFn(ctx, q)
	if err != nil || len(cands) == 0 {
		return domain.Track{}, false
	}
	bestIdx := -1
	bestScore := -1e9
	for i, cand := range cands {
		if cand.ID == "" {
			continue
		}
		sc := scoreCandidate(sp, cand)
		if sc > bestScore {
			bestScore = sc
			bestIdx = i
		}
	}
	if bestIdx < 0 {
		return domain.Track{}, false
	}
	return cands[bestIdx], true
}

func scoreCandidate(sp TrackItem, cand domain.Track) float64 {
	spTitle := normMatch(sp.Title)
	cTitle := normMatch(cand.Title)
	score := 0.0
	switch {
	case spTitle == cTitle:
		score += 10
	case strings.Contains(cTitle, spTitle) || strings.Contains(spTitle, cTitle):
		score += 5
	default:
		score += tokenOverlap(spTitle, cTitle) * 6
	}

	spArtist := normMatch(sp.PrimaryArtist())
	if spArtist != "" {
		matchedArtist := false
		for _, a := range cand.Artists {
			ca := normMatch(a.Name)
			if ca == spArtist || strings.Contains(ca, spArtist) || strings.Contains(spArtist, ca) {
				matchedArtist = true
				break
			}
		}
		if matchedArtist {
			score += 6
		}
	}

	if sp.DurationMs > 0 && cand.DurationSec > 0 {
		diff := float64(sp.DurationMs)/1000.0 - float64(cand.DurationSec)
		if diff < 0 {
			diff = -diff
		}
		switch {
		case diff <= 3:
			score += 4
		case diff <= 8:
			score += 1
		case diff > 15:
			score -= 5
		}
	}

	// Avoid picking remix/live/karaoke versions unless the Spotify title asks for them.
	for _, kw := range []string{"remix", "live", "karaoke", "cover", "sped up", "slowed"} {
		spHas := strings.Contains(spTitle, kw)
		cHas := strings.Contains(cTitle, kw)
		if cHas && !spHas {
			score -= 4
		}
	}
	return score
}

func normMatch(s string) string {
	var b strings.Builder
	prevSpace := false
	for _, r := range strings.ToLower(strings.TrimSpace(s)) {
		if unicode.IsLetter(r) || unicode.IsDigit(r) {
			b.WriteRune(r)
			prevSpace = false
		} else if !prevSpace {
			b.WriteByte(' ')
			prevSpace = true
		}
	}
	return strings.TrimSpace(b.String())
}

func tokenOverlap(a, b string) float64 {
	ta := strings.Fields(a)
	tb := strings.Fields(b)
	if len(ta) == 0 || len(tb) == 0 {
		return 0
	}
	setB := make(map[string]struct{}, len(tb))
	for _, t := range tb {
		setB[t] = struct{}{}
	}
	hits := 0
	for _, t := range ta {
		if _, ok := setB[t]; ok {
			hits++
		}
	}
	return float64(hits) / float64(len(ta))
}

// ResolveTracks matches items concurrently with bounded workers and preserves input order for matched tracks.
func ResolveTracks(
	ctx context.Context,
	items []TrackItem,
	concurrency int,
	searchFn func(context.Context, string) ([]domain.Track, error),
	onProgress func(done, total int),
) []domain.Track {
	if len(items) == 0 || searchFn == nil {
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
				tr, ok := MatchTrack(ctx, items[idx], searchFn)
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
