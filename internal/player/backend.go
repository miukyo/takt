package player

import (
	"time"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/audio"
)

// playbackPlayer abstracts *audio.Player and the Android native audio sink player.
type playbackPlayer interface {
	mygo.MediaPlayer
	Close()
	SetVolume(v float64)
	SetPrimary(on bool)
	OnEnd(fn func()) (off func())
	Err() error
}

type mygoAudioPlayer struct {
	p *audio.Player
}

func wrapMyGoPlayer(p *audio.Player) playbackPlayer {
	if p == nil {
		return nil
	}
	return mygoAudioPlayer{p: p}
}

func (m mygoAudioPlayer) Play()                       { m.p.Play() }
func (m mygoAudioPlayer) Pause()                      { m.p.Pause() }
func (m mygoAudioPlayer) Stop()                       { m.p.Stop() }
func (m mygoAudioPlayer) Playing() bool               { return m.p.Playing() }
func (m mygoAudioPlayer) Seek(t time.Duration)        { m.p.Seek(t) }
func (m mygoAudioPlayer) Position() time.Duration     { return m.p.Position() }
func (m mygoAudioPlayer) Duration() time.Duration     { return m.p.Duration() }
func (m mygoAudioPlayer) Close()                      { m.p.Close() }
func (m mygoAudioPlayer) SetVolume(v float64)         { m.p.SetVolume(v) }
func (m mygoAudioPlayer) SetPrimary(on bool)          { m.p.SetPrimary(on) }
func (m mygoAudioPlayer) OnEnd(fn func()) func()      { return m.p.OnEnd(fn) }
func (m mygoAudioPlayer) Err() error                  { return m.p.Err() }
