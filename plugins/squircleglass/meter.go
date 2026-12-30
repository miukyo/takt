package squircleglass

import (
	"sync"

	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/shader"
)

// MeterStyle configures the single-pass GPU squircle meter shader.
type MeterStyle struct {
	Value       float32
	TrackHeight float32
	KnobSize    float32
	KnobWidth   float32
	KnobHeight  float32
	ShowKnob    bool
	TrackBg     style.Color
	TrackRim    style.Color
	FillFrom    style.Color
	FillTo      style.Color
	KnobFill    style.Color
	KnobBorder  style.Color
}

var (
	meterShaderOnce sync.Once
	meterShader     *shader.Shader
	muValue         shader.Uniform
	muTrackH        shader.Uniform
	muKnobW         shader.Uniform
	muKnobH         shader.Uniform
	muShowKnob      shader.Uniform
	muTrackBg       shader.Uniform
	muTrackRim      shader.Uniform
	muFillFrom      shader.Uniform
	muFillTo        shader.Uniform
	muKnobFill      shader.Uniform
	muKnobBorder    shader.Uniform
	meterValuesPool sync.Pool
)

func ensureMeterShader() {
	meterShaderOnce.Do(func() {
		meterShader = shader.MustCompile(`package main

var Value float
var TrackH float
var KnobW float
var KnobH float
var ShowKnob float
var TrackBg vec4
var TrackRim vec4
var FillFrom vec4
var FillTo vec4
var KnobFill vec4
var KnobBorder vec4

func squircleSDF(pos vec2, sz vec2, r float, expn float) float {
	half := sz * 0.5
	minHalf := min(half.x, half.y)
	cr := clamp(r, 0.0, minHalf)
	t := clamp(cr/max(minHalf, 1.0), 0.0, 1.0)
	ss := t * t * (3.0 - 2.0*t)
	e := expn + (2.2-expn)*ss*ss
	p := abs(pos - half) - (half - vec2(cr))
	if cr > 0.5 && p.x > 0.0 && p.y > 0.0 {
		nx := max(p.x/cr, 0.0001)
		ny := max(p.y/cr, 0.0001)
		s := pow(nx, e) + pow(ny, e)
		L := pow(s, 1.0/e)
		gx := pow(nx/L, e-1.0)
		gy := pow(ny/L, e-1.0)
		glen := max(sqrt(gx*gx+gy*gy), 0.5)
		return (L - 1.0) * cr / glen
	}
	return max(p.x, p.y) - cr
}

func over(dst vec4, rgb vec3, a float) vec4 {
	sa := clamp(a, 0.0, 1.0)
	return vec4(rgb*sa+dst.rgb*(1.0-sa), sa+dst.a*(1.0-sa))
}

func Fragment(dst vec4, pos vec2) vec4 {
	sz := rectSize()
	px := 1.0 / max(pixelScale(), 1.0)
	out := vec4(0.0)

	ty := (sz.y - TrackH) * 0.5
	trPos := pos - vec2(0.0, ty)
	trSz := vec2(sz.x, TrackH)
	trR := TrackH * 0.5
	dTrack := squircleSDF(trPos, trSz, trR, 2.6)
	tCov := clamp(0.5-dTrack/px, 0.0, 1.0)

	if tCov > 0.001 {
		out = over(out, TrackBg.rgb, TrackBg.a*tCov)
	}

	v := clamp(Value, 0.0, 1.0)
	fillW := sz.x * v
	if fillW > 0.5 && tCov > 0.001 {
		dFill := squircleSDF(trPos, vec2(fillW, TrackH), min(trR, fillW*0.5), 2.6)
		fCov := clamp(0.5-max(dTrack, dFill)/px, 0.0, 1.0)
		if fCov > 0.001 {
			gt := clamp(pos.x/max(fillW, 1.0), 0.0, 1.0)
			fc := mix(FillFrom, FillTo, gt)
			out = over(out, fc.rgb, fc.a*fCov)
		}
	}

	if tCov > 0.001 && TrackRim.a > 0.001 {
		inTrack := max(-dTrack, 0.0)
		rMask := (1.0 - smoothstep(max(0.8-px, 0.0), 0.8+px, inTrack)) * tCov
		out = over(out, TrackRim.rgb, TrackRim.a*rMask)
	}

	if ShowKnob > 0.5 && KnobW > 0.5 && KnobH > 0.5 {
		kSz := vec2(KnobW, KnobH)
		kx := clamp(fillW-KnobW*0.5, 0.0, max(sz.x-KnobW, 0.0))
		ky := (sz.y - KnobH) * 0.5
		kPos := pos - vec2(kx, ky)
		kR := min(KnobW, KnobH) * 0.5

		dSh := squircleSDF(kPos-vec2(0.0, 1.4), kSz, kR, 2.4)
		shA := clamp((1.0-smoothstep(-1.0, 4.0, dSh))*0.26, 0.0, 0.26)
		if shA > 0.001 {
			out = over(out, vec3(0.0), shA)
		}

		dKnob := squircleSDF(kPos, kSz, kR, 2.4)
		kCov := clamp(0.5-dKnob/px, 0.0, 1.0)
		if kCov > 0.001 {
			ny := clamp(kPos.y/max(KnobH, 1.0), 0.0, 1.0)
			topHi := (1.0 - smoothstep(0.0, 0.45, ny)) * 0.14
			botShade := smoothstep(0.55, 1.0, ny) * 0.06
			kRGB := clamp(KnobFill.rgb+vec3(topHi)-vec3(botShade), 0.0, 1.0)
			kA := KnobFill.a
			if KnobBorder.a > 0.001 {
				inK := max(-dKnob, 0.0)
				bm := 1.0 - smoothstep(max(1.0-px, 0.0), 1.0+px, inK)
				ba := clamp(bm*KnobBorder.a, 0.0, 1.0)
				outA := ba + kA*(1.0-ba)
				if outA > 0.0001 {
					kRGB = (KnobBorder.rgb*ba + kRGB*kA*(1.0-ba)) / outA
					kA = outA
				}
			}
			out = over(out, kRGB, kA*kCov)
		}
	}

	return out
}
`)
		muValue = meterShader.Uniform("Value")
		muTrackH = meterShader.Uniform("TrackH")
		muKnobW = meterShader.Uniform("KnobW")
		muKnobH = meterShader.Uniform("KnobH")
		muShowKnob = meterShader.Uniform("ShowKnob")
		muTrackBg = meterShader.Uniform("TrackBg")
		muTrackRim = meterShader.Uniform("TrackRim")
		muFillFrom = meterShader.Uniform("FillFrom")
		muFillTo = meterShader.Uniform("FillTo")
		muKnobFill = meterShader.Uniform("KnobFill")
		muKnobBorder = meterShader.Uniform("KnobBorder")
		meterValuesPool.New = func() any { return meterShader.NewValues() }
	})
}

// PaintMeter draws a squircle track, rim, gradient fill, and tactile knob in one GPU shader pass.
func PaintMeter(p *ui.Painter, box ui.Rect, m MeterStyle) {
	if box.W <= 0 || box.H <= 0 {
		return
	}
	ensureMeterShader()
	t := p.Theme()
	showKnob := float32(0)
	if m.ShowKnob {
		showKnob = 1
	}

	knobW, knobH := m.KnobWidth, m.KnobHeight
	if knobW <= 0 && knobH <= 0 && m.KnobSize > 0 {
		knobH = m.KnobSize
		knobW = m.KnobSize * 1.5
	} else if knobW <= 0 && knobH > 0 {
		knobW = knobH * 1.5
	} else if knobH <= 0 && knobW > 0 {
		knobH = knobW / 1.5
	}

	vals := meterValuesPool.Get().(*shader.Values)
	defer meterValuesPool.Put(vals)
	vals.
		Float(muValue, min(max(m.Value, 0), 1)).
		Float(muTrackH, max(m.TrackHeight, 1)).
		Float(muKnobW, max(knobW, 0)).
		Float(muKnobH, max(knobH, 0)).
		Float(muShowKnob, showKnob).
		Color(muTrackBg, t.Resolve(m.TrackBg)).
		Color(muTrackRim, t.Resolve(m.TrackRim)).
		Color(muFillFrom, t.Resolve(m.FillFrom)).
		Color(muFillTo, t.Resolve(m.FillTo)).
		Color(muKnobFill, t.Resolve(m.KnobFill)).
		Color(muKnobBorder, t.Resolve(m.KnobBorder))

	meterShader.Draw(p, box, shader.Options{
		Radius: 0,
		Values: vals,
	})
}
