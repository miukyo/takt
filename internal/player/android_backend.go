package player

import (
	"errors"
	"io"
	"sync"

	"github.com/egoist/mygo/audio"

	"takt/internal/domain"
	"takt/modules/androidaudio"
)

type androidOutputManager struct {
	engine androidaudio.Engine

	mu          sync.Mutex
	prefs       domain.AudioOutputPrefs
	prefsSynced bool
	devices     []domain.AudioOutputDevice
	status    domain.AudioOutputStatus
	active    *androidPlayer
	offDev    io.Closer
	offStatus io.Closer
	offTask   io.Closer
	onChange  func()
	onTaskRm  func()
}

func newAndroidOutputManager(onChange func(), onTaskRemoved func()) *androidOutputManager {
	eng, err := androidaudio.NewEngine()
	if err != nil {
		if !errors.Is(err, errors.ErrUnsupported) {
			return nil
		}
		return nil
	}
	return newAndroidOutputManagerWithEngine(eng, onChange, onTaskRemoved)
}

func newAndroidOutputManagerWithEngine(eng androidaudio.Engine, onChange func(), onTaskRemoved func()) *androidOutputManager {
	if eng == nil {
		return nil
	}
	m := &androidOutputManager{
		engine:   eng,
		prefs:    domain.AudioOutputPrefs{}.Normalized(),
		onChange: onChange,
		onTaskRm: onTaskRemoved,
	}
	m.devices = convertOutputDevices(eng.ListOutputs())
	m.status = convertOutputStatus(eng.Status())
	m.offDev = eng.WatchDevices(func(devs []androidaudio.OutputDevice) {
		m.mu.Lock()
		m.devices = convertOutputDevices(devs)
		cb := m.onChange
		m.mu.Unlock()
		if cb != nil {
			cb()
		}
	})
	m.offStatus = eng.WatchStatus(func(st androidaudio.OutputStatus) {
		m.mu.Lock()
		m.status = convertOutputStatus(st)
		active := m.active
		cb := m.onChange
		m.mu.Unlock()
		if active != nil {
			active.SyncStatus(st)
		}
		if cb != nil {
			cb()
		}
	})
	if m.onTaskRm != nil {
		m.offTask = eng.WatchTaskRemoved(func() {
			m.mu.Lock()
			cb := m.onTaskRm
			m.mu.Unlock()
			if cb != nil {
				cb()
			}
		})
	}
	return m
}

func (m *androidOutputManager) Close() {
	if m == nil {
		return
	}
	m.mu.Lock()
	offDev, offStatus, offTask := m.offDev, m.offStatus, m.offTask
	m.offDev, m.offStatus, m.offTask = nil, nil, nil
	m.active = nil
	m.mu.Unlock()
	if offDev != nil {
		_ = offDev.Close()
	}
	if offStatus != nil {
		_ = offStatus.Close()
	}
	if offTask != nil {
		_ = offTask.Close()
	}
}

func (m *androidOutputManager) Snapshot() (bool, []domain.AudioOutputDevice, domain.AudioOutputStatus) {
	if m == nil {
		return false, nil, domain.AudioOutputStatus{}
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	devs := make([]domain.AudioOutputDevice, len(m.devices))
	copy(devs, m.devices)
	return true, devs, m.status
}

func (m *androidOutputManager) SetPreferences(prefs domain.AudioOutputPrefs) {
	if m == nil {
		return
	}
	norm := prefs.Normalized()
	m.mu.Lock()
	prev := m.prefs
	if m.prefsSynced && prev == norm {
		m.mu.Unlock()
		return
	}
	m.prefs = norm
	m.prefsSynced = true
	active := m.active
	m.mu.Unlock()

	m.engine.SetPreferences(androidaudio.Preferences{
		PreferredDeviceID: norm.PreferredDeviceID,
		BitPerfectMode:    androidaudio.BitPerfectMode(norm.BitPerfectMode),
		PrecisionMode:     androidaudio.PrecisionMode(norm.PrecisionMode),
	})

	if active != nil {
		if prev.BitPerfectMode != norm.BitPerfectMode || prev.PrecisionMode != norm.PrecisionMode {
			active.RequestReopen()
		} else if prev.PreferredDeviceID != norm.PreferredDeviceID {
			if norm.BitPerfectMode != domain.BitPerfectModeOff {
				active.RequestReopen()
			} else {
				active.SetPreferredDevice(norm.PreferredDeviceID)
			}
		}
	}
}

func (m *androidOutputManager) OpenPlayer(dec audio.Decoder, probe streamProbe, lossless bool, dsp *dspController) (*androidPlayer, error) {
	if m == nil {
		return nil, errors.ErrUnsupported
	}
	p, err := newAndroidPlayer(m.engine, dec, probe, lossless, dsp, func(st androidaudio.OutputStatus) {
		m.mu.Lock()
		m.status = convertOutputStatus(st)
		cb := m.onChange
		m.mu.Unlock()
		if cb != nil {
			cb()
		}
	})
	if err != nil {
		return nil, err
	}
	m.mu.Lock()
	m.active = p
	m.mu.Unlock()
	return p, nil
}

func (m *androidOutputManager) ClearActive(p *androidPlayer) {
	if m == nil {
		return
	}
	m.mu.Lock()
	if m.active == p {
		m.active = nil
	}
	m.mu.Unlock()
}

func convertOutputDevices(in []androidaudio.OutputDevice) []domain.AudioOutputDevice {
	if len(in) == 0 {
		return nil
	}
	out := make([]domain.AudioOutputDevice, len(in))
	for i, d := range in {
		var rates []int
		if len(d.SupportedRates) > 0 {
			rates = make([]int, len(d.SupportedRates))
			for j, r := range d.SupportedRates {
				rates[j] = int(r)
			}
		}
		out[i] = domain.AudioOutputDevice{
			ID:                 d.ID,
			Name:               d.Name,
			Kind:               string(d.Kind),
			Active:             d.Active,
			SupportedRates:     rates,
			MaxBitDepth:        int(d.MaxBitDepth),
			SupportsFloat:      d.SupportsFloat,
			SupportsDirect:     d.SupportsDirect,
			SupportsBitPerfect: d.SupportsBitPerfect,
		}
	}
	return out
}

func convertOutputStatus(st androidaudio.OutputStatus) domain.AudioOutputStatus {
	return domain.AudioOutputStatus{
		Active:           st.Active,
		DeviceID:         st.DeviceID,
		DeviceName:       st.DeviceName,
		DeviceKind:       string(st.DeviceKind),
		Transport:        string(st.Transport),
		OutputFormat:     string(st.OutputFormat),
		OutputSampleRate: int(st.OutputSampleRate),
		OutputBitDepth:   int(st.OutputBitDepth),
		SourceSampleRate: int(st.SourceSampleRate),
		SourceBitDepth:   int(st.SourceBitDepth),
		BitPerfect:       st.BitPerfect,
		DirectPath:       st.DirectPath,
		DSPBypassed:      st.DSPBypassed,
		FallbackReason:   st.FallbackReason,
	}
}
