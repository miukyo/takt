package state

import (
	"slices"

	"takt/internal/domain"
)

func equalAudioOutputDevices(a, b []domain.AudioOutputDevice) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i].ID != b[i].ID ||
			a[i].Name != b[i].Name ||
			a[i].Kind != b[i].Kind ||
			a[i].Active != b[i].Active ||
			a[i].MaxBitDepth != b[i].MaxBitDepth ||
			a[i].SupportsFloat != b[i].SupportsFloat ||
			a[i].SupportsDirect != b[i].SupportsDirect ||
			a[i].SupportsBitPerfect != b[i].SupportsBitPerfect ||
			!slices.Equal(a[i].SupportedRates, b[i].SupportedRates) {
			return false
		}
	}
	return true
}

func (s *Store) updateAudioOutputPrefs(fn func(domain.AudioOutputPrefs) domain.AudioOutputPrefs) {
	if fn == nil {
		return
	}
	cur := s.AudioOutputPrefs.Peek().Normalized()
	next := fn(cur).Normalized()
	if next == cur {
		return
	}
	s.AudioOutputPrefs.Set(next)
	if s.Player != nil {
		s.Player.SetAudioOutputPrefs(next)
	}
	s.persistCurrent()
}

// SetAudioOutputDevice selects the preferred Android audio output device (0 for System Default).
func (s *Store) SetAudioOutputDevice(deviceID int32) {
	s.updateAudioOutputPrefs(func(p domain.AudioOutputPrefs) domain.AudioOutputPrefs {
		p.PreferredDeviceID = deviceID
		return p
	})
}

// SetAudioBitPerfectMode updates the Android bit-perfect output mode.
func (s *Store) SetAudioBitPerfectMode(mode string) {
	s.updateAudioOutputPrefs(func(p domain.AudioOutputPrefs) domain.AudioOutputPrefs {
		p.BitPerfectMode = mode
		return p
	})
}

// SetAudioPrecisionMode updates the Android AudioTrack output precision preference.
func (s *Store) SetAudioPrecisionMode(mode string) {
	s.updateAudioOutputPrefs(func(p domain.AudioOutputPrefs) domain.AudioOutputPrefs {
		p.PrecisionMode = mode
		return p
	})
}

// OpenAudioOutputSheet opens the mobile quick Audio Output settings sheet.
func (s *Store) OpenAudioOutputSheet() {
	s.AudioOutputSheetOpen.Set(true)
}

// CloseAudioOutputSheet closes the mobile quick Audio Output settings sheet.
func (s *Store) CloseAudioOutputSheet() {
	s.AudioOutputSheetOpen.Set(false)
}
