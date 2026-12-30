package amlyrics

// Syllable represents a single timed word or sub-word syllable in a lyric line.
type Syllable struct {
	Text       string
	StartMs    int64
	EndMs      int64
	Part       bool // True when joined directly to the next syllable without a space.
	Background bool
	LineSynced bool
}

// Line represents a parsed lyric line with optional word timings, background vocals,
// translation, transliteration, and duet alignment.
type Line struct {
	Text                string
	StartMs             int64
	EndMs               int64
	Syllables           []Syllable
	BackgroundText      string
	BackgroundStartMs   int64
	BackgroundEndMs     int64
	BackgroundSyllables []Syllable
	Translation         string
	Transliteration     string
	Agent               string
	OppositeTurn        bool
	IsBackground        bool // True when the entire line is a standalone background vocal.
	ParagraphBreak      bool
	IsWordSynced        bool
	RTL                 bool
}

// SourceResult holds lyrics retrieved from a single provider.
type SourceResult struct {
	Provider            string
	Lines               []Line
	PlainText           string
	IsWordSynced        bool
	IsLineSynced        bool
	Songwriters         []string
	Language            string
	TranslationLanguage string
}

// TrackQuery describes the track to search across lyrics providers.
type TrackQuery struct {
	VideoID    string
	Title      string
	Artist     string
	Album      string
	DurationMs int64
}

// State holds the reactive lyrics state rendered by View.
type State struct {
	VideoID     string
	Loading     bool
	Err         string
	Sources     []*SourceResult
	ActiveIndex int
}

// Active returns the currently selected SourceResult, or nil if none exist.
func (st State) Active() *SourceResult {
	if len(st.Sources) == 0 {
		return nil
	}
	idx := st.ActiveIndex
	if idx < 0 || idx >= len(st.Sources) {
		idx = 0
	}
	return st.Sources[idx]
}

// HasSynced reports whether the active source contains time-synced lines.
func (st State) HasSynced() bool {
	src := st.Active()
	if src == nil {
		return false
	}
	return src.IsWordSynced || src.IsLineSynced
}

// InstrumentalGap represents an intro or inter-line pause of at least InstrumentalThresholdMs.
type InstrumentalGap struct {
	InsertBeforeIndex int // Index in Lines where the indicator appears (0 for intro).
	StartMs           int64
	EndMs             int64
}
