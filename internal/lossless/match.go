package lossless

import (
	"math"
	"regexp"
	"strings"
	"unicode"

	"golang.org/x/text/unicode/norm"

	"takt/internal/domain"
)

var (
	featSuffixRE = regexp.MustCompile(`(?i)\b(?:feat|featuring|ft)\.?\s+.*$`)
	bracketRE    = regexp.MustCompile(`[\(\[\{].*?[\)\]\}]`)
	versionRE    = regexp.MustCompile(`(?i)\b(live|en vivo|ao vivo|remix|acoustic|instrumental|karaoke|demo|sped up|slowed|nightcore|a ?cappella|cover|radio edit|clean|edited|censored)\b`)
	videoNoiseRE = regexp.MustCompile(`(?i)[\(\[\{]\s*(?:official\s+(?:music\s+)?(?:video|audio|visualizer|lyric\s+video)|lyrics?|audio|visualizer|music\s+video|hq|hd)\s*[\)\]\}]`)
)

func cleanString(s string) string {
	s = strings.ToLower(s)
	decomposed := norm.NFD.String(s)
	var b strings.Builder
	b.Grow(len(decomposed))
	for _, r := range decomposed {
		if unicode.Is(unicode.Mn, r) {
			continue
		}
		b.WriteRune(r)
	}
	s = b.String()
	s = featSuffixRE.ReplaceAllString(s, "")
	s = bracketRE.ReplaceAllString(s, "")
	var out strings.Builder
	out.Grow(len(s))
	for _, r := range s {
		if unicode.IsLetter(r) || unicode.IsDigit(r) {
			out.WriteRune(r)
		}
	}
	return strings.TrimSpace(norm.NFC.String(out.String()))
}

func cleanArtistName(name string) string {
	s := strings.TrimSpace(name)
	if len(s) >= len(" - topic") && strings.EqualFold(s[len(s)-len(" - topic"):], " - topic") {
		s = strings.TrimSpace(s[:len(s)-len(" - topic")])
	}
	return s
}

func searchQueryForTrack(track domain.Track) string {
	artist := cleanArtistName(firstArtistName(track))
	title := strings.TrimSpace(videoNoiseRE.ReplaceAllString(track.Title, " "))
	title = strings.Join(strings.Fields(title), " ")
	return strings.TrimSpace(artist + " " + title)
}

func versionTags(title string) map[string]struct{} {
	matches := versionRE.FindAllString(strings.ToLower(title), -1)
	tags := make(map[string]struct{}, len(matches))
	for _, m := range matches {
		tag := strings.Join(strings.Fields(m), " ")
		if tag == "edited" || tag == "censored" {
			tag = "clean"
		}
		tags[tag] = struct{}{}
	}
	return tags
}

func hasUnwantedVersion(candidateTitle, targetTitle string) bool {
	wanted := versionTags(targetTitle)
	for tag := range versionTags(candidateTitle) {
		if _, ok := wanted[tag]; !ok {
			return true
		}
	}
	return false
}

func explicitFit(candidateExplicit, targetExplicit bool) int {
	if !targetExplicit {
		return 0
	}
	if candidateExplicit {
		return 1
	}
	return -2
}

func preferExplicit(candidates []Candidate, targetExplicit bool) []Candidate {
	if !targetExplicit {
		return candidates
	}
	hasExplicit := false
	for _, c := range candidates {
		if c.Explicit {
			hasExplicit = true
			break
		}
	}
	if !hasExplicit {
		return candidates
	}
	out := candidates[:0]
	for _, c := range candidates {
		if c.Explicit {
			out = append(out, c)
		}
	}
	return out
}

func scoreTrackCandidate(candidate Candidate, target domain.Track) int {
	if hasUnwantedVersion(candidate.Title, target.Title) {
		return 0
	}
	targetDur := target.DurationSec
	candDur := candidate.DurationSec
	if targetDur > 0 && candDur > 0 {
		tolerance := math.Max(10, float64(targetDur)*0.05)
		if math.Abs(float64(targetDur-candDur)) > tolerance {
			return 0
		}
	}

	score := 0
	targetTitle := cleanString(target.Title)
	candidateTitle := cleanString(candidate.Title)
	if targetTitle != "" && candidateTitle != "" {
		if targetTitle == candidateTitle {
			score += 100
		} else if strings.Contains(targetTitle, candidateTitle) || strings.Contains(candidateTitle, targetTitle) {
			score += 65
		}
	}

	targetArtists := make([]string, 0, len(target.Artists))
	for _, a := range target.Artists {
		if cleaned := cleanString(cleanArtistName(a.Name)); cleaned != "" {
			targetArtists = append(targetArtists, cleaned)
		}
	}
	if len(targetArtists) > 0 {
		matchedArtist := false
		for _, name := range candidate.ArtistNames {
			candidateArtist := cleanString(cleanArtistName(name))
			if candidateArtist == "" {
				continue
			}
			for _, targetArtist := range targetArtists {
				if candidateArtist == targetArtist ||
					strings.Contains(candidateArtist, targetArtist) ||
					strings.Contains(targetArtist, candidateArtist) {
					score += 50
					matchedArtist = true
					break
				}
			}
			if matchedArtist {
				break
			}
		}
	}

	if targetDur > 0 && candDur > 0 {
		diff := targetDur - candDur
		if diff < 0 {
			diff = -diff
		}
		if diff <= 3 {
			score += 25
		} else if diff <= 7 {
			score += 10
		}
	}

	if score > 0 {
		score += explicitFit(candidate.Explicit, target.Explicit) * 15
	}
	if score < 0 {
		return 0
	}
	return score
}

func findTrackMatch(candidates []Candidate, target domain.Track) *Candidate {
	scored := make([]Candidate, 0, len(candidates))
	for _, candidate := range candidates {
		if scoreTrackCandidate(candidate, target) > 0 {
			scored = append(scored, candidate)
		}
	}
	var best *Candidate
	bestScore := 0
	for _, candidate := range preferExplicit(scored, target.Explicit) {
		score := scoreTrackCandidate(candidate, target)
		if score > bestScore {
			bestScore = score
			copy := candidate
			best = &copy
		}
	}
	if best == nil || bestScore < minScore {
		return nil
	}
	return best
}

func firstArtistName(track domain.Track) string {
	for _, artist := range track.Artists {
		if name := strings.TrimSpace(artist.Name); name != "" {
			return name
		}
	}
	return ""
}
