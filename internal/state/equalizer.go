package state

import (
	"strings"

	"takt/internal/domain"
)

func sanitizeTrackEqualizers(in map[string]domain.EqualizerSettings) map[string]domain.EqualizerSettings {
	if len(in) == 0 {
		return nil
	}
	out := make(map[string]domain.EqualizerSettings, len(in))
	for k, v := range in {
		if tk := strings.TrimSpace(k); tk != "" {
			out[tk] = v.Normalized()
		}
	}
	if len(out) == 0 {
		return nil
	}
	return out
}

func (s *Store) cloneTrackEqualizers() map[string]domain.EqualizerSettings {
	s.eqMu.RLock()
	defer s.eqMu.RUnlock()
	if len(s.trackEqualizers) == 0 {
		return nil
	}
	out := make(map[string]domain.EqualizerSettings, len(s.trackEqualizers))
	for k, v := range s.trackEqualizers {
		out[k] = v
	}
	return out
}

func (s *Store) currentTrackIDPeek() string {
	if tr := s.CurrentTrack.Peek(); tr != nil {
		return strings.TrimSpace(tr.ID)
	}
	return ""
}

func (s *Store) currentTrackIDGet() string {
	if tr := s.CurrentTrack.Get(); tr != nil {
		return strings.TrimSpace(tr.ID)
	}
	return ""
}

func (s *Store) trackEqualizerPeek(trackID string) (domain.EqualizerSettings, bool) {
	trackID = strings.TrimSpace(trackID)
	if trackID == "" {
		return domain.EqualizerSettings{}, false
	}
	s.eqMu.RLock()
	eq, ok := s.trackEqualizers[trackID]
	s.eqMu.RUnlock()
	return eq, ok
}

// TrackHasCustomEqualizer reports whether trackID has a saved per-song equalizer override.
func (s *Store) TrackHasCustomEqualizer(trackID string) bool {
	_, ok := s.trackEqualizerPeek(trackID)
	return ok
}

func (s *Store) refreshActiveEqualizer() {
	trackID := s.currentTrackIDPeek()
	global := s.GlobalEqualizer.Peek().Normalized()
	custom, hasCustom := s.trackEqualizerPeek(trackID)
	s.eqMu.RLock()
	count := len(s.trackEqualizers)
	s.eqMu.RUnlock()
	s.TrackEqualizerCount.Set(count)
	s.CurrentTrackHasCustomEq.Set(hasCustom)
	if hasCustom {
		s.ActiveEqualizer.Set(custom)
	} else {
		s.ActiveEqualizer.Set(global)
	}
}

func (s *Store) pushEqualizerToPlayer() {
	if s.Player == nil {
		return
	}
	s.Player.SetEqualizer(s.GlobalEqualizer.Peek(), s.cloneTrackEqualizers())
}

// OpenEqualizerDialog opens the quick equalizer overlay focused on the current song if playing.
func (s *Store) OpenEqualizerDialog() {
	if s.currentTrackIDPeek() != "" {
		s.EqScope.Set(1)
	} else {
		s.EqScope.Set(0)
	}
	s.EqualizerDialogOpen.Set(true)
}

// CloseEqualizerDialog dismisses the quick equalizer overlay.
func (s *Store) CloseEqualizerDialog() {
	s.EqualizerDialogOpen.Set(false)
}

// EditingEqualizer returns reactively the equalizer settings currently targeted by the editor scope.
func (s *Store) EditingEqualizer() domain.EqualizerSettings {
	scope := s.EqScope.Get()
	trackID := s.currentTrackIDGet()
	hasCustom := s.CurrentTrackHasCustomEq.Get()
	global := s.GlobalEqualizer.Get()
	active := s.ActiveEqualizer.Get()
	if scope == 1 && trackID != "" && hasCustom {
		return active
	}
	return global
}

// EditingEqualizerPeek returns without tracking the equalizer settings currently targeted by the editor scope.
func (s *Store) EditingEqualizerPeek() domain.EqualizerSettings {
	if s.EqScope.Peek() == 1 {
		if trackID := s.currentTrackIDPeek(); trackID != "" {
			if custom, ok := s.trackEqualizerPeek(trackID); ok {
				return custom
			}
		}
	}
	return s.GlobalEqualizer.Peek().Normalized()
}

// UpdateEditingEqualizer mutates either the global equalizer or the current song's saved override.
func (s *Store) UpdateEditingEqualizer(fn func(domain.EqualizerSettings) domain.EqualizerSettings) {
	if fn == nil {
		return
	}
	scope := s.EqScope.Peek()
	trackID := s.currentTrackIDPeek()
	cur := s.EditingEqualizerPeek()
	next := fn(cur).Normalized()

	if scope == 1 && trackID != "" {
		s.eqMu.Lock()
		if s.trackEqualizers == nil {
			s.trackEqualizers = make(map[string]domain.EqualizerSettings)
		}
		prev, existed := s.trackEqualizers[trackID]
		if existed && prev == next {
			s.eqMu.Unlock()
			return
		}
		s.trackEqualizers[trackID] = next
		s.eqMu.Unlock()
	} else {
		if s.GlobalEqualizer.Peek().Normalized() == next {
			return
		}
		s.GlobalEqualizer.Set(next)
	}

	s.refreshActiveEqualizer()
	s.pushEqualizerToPlayer()
	s.persistCurrent()
}

// ResetCurrentTrackEqualizer removes the current song's saved EQ override so it uses the global EQ.
func (s *Store) ResetCurrentTrackEqualizer() {
	trackID := s.currentTrackIDPeek()
	if trackID == "" {
		return
	}
	s.eqMu.Lock()
	if _, ok := s.trackEqualizers[trackID]; !ok {
		s.eqMu.Unlock()
		return
	}
	delete(s.trackEqualizers, trackID)
	if len(s.trackEqualizers) == 0 {
		s.trackEqualizers = nil
	}
	s.eqMu.Unlock()

	s.refreshActiveEqualizer()
	s.pushEqualizerToPlayer()
	s.persistCurrent()
	s.Toast("Using Global Equalizer")
}

// SetLoudnessNormalization toggles real-time loudness normalization and persists the setting.
func (s *Store) SetLoudnessNormalization(enabled bool) {
	if s.LoudnessNormalization.Peek() == enabled {
		return
	}
	s.LoudnessNormalization.Set(enabled)
	if s.Player != nil {
		s.Player.SetLoudnessNormalization(enabled, s.LoudnessTargetLUFS.Peek())
	}
	s.persistCurrent()
}

// SetLoudnessTargetLUFS updates the target loudness level in LUFS and persists the setting.
func (s *Store) SetLoudnessTargetLUFS(target float64) {
	norm := domain.NormalizeLoudnessTargetLUFS(target)
	if s.LoudnessTargetLUFS.Peek() == norm {
		return
	}
	s.LoudnessTargetLUFS.Set(norm)
	if s.Player != nil {
		s.Player.SetLoudnessNormalization(s.LoudnessNormalization.Peek(), norm)
	}
	s.persistCurrent()
}
