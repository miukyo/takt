package domain

import "strings"

// LyricsDisplayMode controls whether romanization and/or translation lines appear below lyrics.
type LyricsDisplayMode string

const (
	LyricsModeBoth         LyricsDisplayMode = "both"
	LyricsModeRomanization LyricsDisplayMode = "romanization"
	LyricsModeTranslation  LyricsDisplayMode = "translation"
	LyricsModeOff          LyricsDisplayMode = "off"
)

// AllLyricsDisplayModes returns the four supported display modes in menu order.
func AllLyricsDisplayModes() []LyricsDisplayMode {
	return []LyricsDisplayMode{
		LyricsModeBoth,
		LyricsModeRomanization,
		LyricsModeTranslation,
		LyricsModeOff,
	}
}

// ShowRomanization reports whether romanization/transliteration lines should be shown.
func (m LyricsDisplayMode) ShowRomanization() bool {
	return m == LyricsModeBoth || m == LyricsModeRomanization
}

// ShowTranslation reports whether translated lines should be shown.
func (m LyricsDisplayMode) ShowTranslation() bool {
	return m == LyricsModeBoth || m == LyricsModeTranslation
}

// Enabled reports whether either romanization or translation is active.
func (m LyricsDisplayMode) Enabled() bool {
	return m != LyricsModeOff
}

// Label returns the full user-facing label for the display mode.
func (m LyricsDisplayMode) Label() string {
	switch m {
	case LyricsModeRomanization:
		return "Romanization Only"
	case LyricsModeTranslation:
		return "Translation Only"
	case LyricsModeOff:
		return "Disable"
	default:
		return "Romanization & Translation"
	}
}

// ShortLabel returns a compact label suitable for pill controls.
func (m LyricsDisplayMode) ShortLabel() string {
	switch m {
	case LyricsModeRomanization:
		return "Romanization"
	case LyricsModeTranslation:
		return "Translation"
	case LyricsModeOff:
		return "Off"
	default:
		return "Roman & Translate"
	}
}

// Next cycles through Both -> Romanization -> Translation -> Off -> Both.
func (m LyricsDisplayMode) Next() LyricsDisplayMode {
	switch m {
	case LyricsModeBoth:
		return LyricsModeRomanization
	case LyricsModeRomanization:
		return LyricsModeTranslation
	case LyricsModeTranslation:
		return LyricsModeOff
	default:
		return LyricsModeBoth
	}
}

// NormalizeLyricsDisplayMode maps stored or user-supplied strings to a canonical LyricsDisplayMode.
func NormalizeLyricsDisplayMode(raw string) LyricsDisplayMode {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "both", "all":
		return LyricsModeBoth
	case "romanization", "romanize", "transliteration":
		return LyricsModeRomanization
	case "translation", "translate":
		return LyricsModeTranslation
	case "off", "disable", "disabled", "none":
		return LyricsModeOff
	default:
		return LyricsModeBoth
	}
}

// ResolveInitialLyricsDisplayMode resolves the initial mode while honoring the legacy HideLyricsTranslations flag.
func ResolveInitialLyricsDisplayMode(mode string, legacyHide bool) LyricsDisplayMode {
	if strings.TrimSpace(mode) != "" {
		return NormalizeLyricsDisplayMode(mode)
	}
	if legacyHide {
		return LyricsModeOff
	}
	return LyricsModeBoth
}

// LyricsLanguageOption represents a selectable translation target language in Settings.
type LyricsLanguageOption struct {
	Code  string
	Label string
}

var lyricsTranslationLanguages = []LyricsLanguageOption{
	{Code: "", Label: "System Default"},
	{Code: "en", Label: "English"},
	{Code: "id", Label: "Indonesian"},
	{Code: "ja", Label: "Japanese"},
	{Code: "ko", Label: "Korean"},
	{Code: "zh-CN", Label: "Chinese (Simplified)"},
	{Code: "zh-TW", Label: "Chinese (Traditional)"},
	{Code: "es", Label: "Spanish"},
	{Code: "fr", Label: "French"},
	{Code: "de", Label: "German"},
	{Code: "pt", Label: "Portuguese"},
	{Code: "ru", Label: "Russian"},
	{Code: "ar", Label: "Arabic"},
	{Code: "hi", Label: "Hindi"},
	{Code: "th", Label: "Thai"},
	{Code: "vi", Label: "Vietnamese"},
	{Code: "tr", Label: "Turkish"},
	{Code: "it", Label: "Italian"},
	{Code: "nl", Label: "Dutch"},
	{Code: "pl", Label: "Polish"},
	{Code: "tl", Label: "Filipino"},
	{Code: "ms", Label: "Malay"},
}

// LyricsTranslationLanguages returns the ordered list of translation target language options.
func LyricsTranslationLanguages() []LyricsLanguageOption {
	out := make([]LyricsLanguageOption, len(lyricsTranslationLanguages))
	copy(out, lyricsTranslationLanguages)
	return out
}

// NormalizeLyricsTranslationLanguage normalizes a stored or user-supplied language tag.
// An empty string means follow the system language.
func NormalizeLyricsTranslationLanguage(code string) string {
	s := strings.TrimSpace(code)
	if s == "" {
		return ""
	}
	low := strings.ToLower(strings.ReplaceAll(s, "_", "-"))
	switch low {
	case "auto", "system":
		return ""
	case "zh-cn", "zh-sg":
		return "zh-CN"
	case "zh-tw", "zh-hk", "zh-mo":
		return "zh-TW"
	case "iw":
		return "he"
	case "in":
		return "id"
	case "ji":
		return "yi"
	}
	if strings.HasPrefix(low, "zh-hans") {
		return "zh-CN"
	}
	if strings.HasPrefix(low, "zh-hant") {
		return "zh-TW"
	}
	return low
}

// LyricsTranslationLanguageLabel returns the display name for a translation target language code.
func LyricsTranslationLanguageLabel(code string) string {
	norm := NormalizeLyricsTranslationLanguage(code)
	if norm == "" {
		return "System Default"
	}
	for _, opt := range lyricsTranslationLanguages {
		if opt.Code == norm {
			return opt.Label
		}
	}
	return norm
}
