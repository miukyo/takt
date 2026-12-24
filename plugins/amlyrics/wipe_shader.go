package amlyrics

import (
	"sync"

	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/shader"
)

var (
	wipeShader = shader.MustCompile(`package main

var Progress float
var Feather float
var RTL float
var Glow float
var ActiveColor vec4
var InactiveColor vec4

func Fragment(dst vec4, pos vec2) vec4 {
	sz := rectSize()
	w := max(sz.x, 1.0)
	f := max(Feather, 1.0)
	// Pad sweep range by f so Progress=0 is fully inactive and Progress=1 is fully active.
	x := pos.x
	if RTL > 0.5 {
		x = w - pos.x
	}
	edge := mix(-f, w+f, clamp(Progress, 0.0, 1.0))
	t := clamp((edge+f-x)/(2.0*f), 0.0, 1.0)
	t = t * t * (3.0 - 2.0*t)

	c := mix(InactiveColor, ActiveColor, t)
	if Glow > 0.001 {
		boost := Glow * 0.14 * t
		c.rgb = clamp(c.rgb + vec3(boost), vec3(0.0), vec3(1.0))
	}
	return vec4(c.rgb*c.a, c.a)
}
`)

	wuProgress      = wipeShader.Uniform("Progress")
	wuFeather       = wipeShader.Uniform("Feather")
	wuRTL           = wipeShader.Uniform("RTL")
	wuGlow          = wipeShader.Uniform("Glow")
	wuActiveColor   = wipeShader.Uniform("ActiveColor")
	wuInactiveColor = wipeShader.Uniform("InactiveColor")

	wipeValuesPool = sync.Pool{
		New: func() any { return wipeShader.NewValues() },
	}

	// dotsShader renders all 3 instrumental breathing dots in a single GPU pass with
	// sub-pixel SDF anti-aliasing so radii animate smoothly without whole-pixel snapping.
	dotsShader = shader.MustCompile(`package main

var DotColor vec4
var CenterY float
var FirstX float
var Spacing float
var Radii vec4
var Alphas vec4

func dotCov(pos vec2, cx float, r float) float {
	if r <= 0.01 {
		return 0.0
	}
	d := length(pos - vec2(cx, CenterY)) - r
	return 1.0 - smoothstep(-0.65, 0.65, d)
}

func Fragment(dst vec4, pos vec2) vec4 {
	a := dotCov(pos, FirstX, Radii.x)*Alphas.x
	a = max(a, dotCov(pos, FirstX+Spacing, Radii.y)*Alphas.y)
	a = max(a, dotCov(pos, FirstX+Spacing*2.0, Radii.z)*Alphas.z)
	outA := clamp(a*DotColor.a, 0.0, 1.0)
	return vec4(DotColor.rgb*outA, outA)
}
`)

	duDotColor = dotsShader.Uniform("DotColor")
	duCenterY  = dotsShader.Uniform("CenterY")
	duFirstX   = dotsShader.Uniform("FirstX")
	duSpacing  = dotsShader.Uniform("Spacing")
	duRadii    = dotsShader.Uniform("Radii")
	duAlphas   = dotsShader.Uniform("Alphas")

	dotsValuesPool = sync.Pool{
		New: func() any { return dotsShader.NewValues() },
	}
)

// PaintWipeText renders a shaped TextLayout with a GPU-accelerated feathered karaoke wipe.
func PaintWipeText(
	p *ui.Painter,
	l *ui.TextLayout,
	x, y float32,
	progress, featherPx float32,
	rtl bool,
	active, inactive style.Color,
	glow float32,
) {
	if l == nil || l.Width <= 0 || l.Height <= 0 {
		return
	}
	prog := min(max(progress, 0), 1)
	if prog <= 0 {
		p.Text(l, x, y, inactive)
		return
	}
	if prog >= 1 && glow <= 0.001 {
		p.Text(l, x, y, active)
		return
	}
	act := p.Theme().Resolve(active)
	inact := p.Theme().Resolve(inactive)
	rtlFlag := float32(0)
	if rtl {
		rtlFlag = 1
	}
	box := ui.Rect{X: x, Y: y, W: l.Width, H: l.Height}
	vals := wipeValuesPool.Get().(*shader.Values)
	defer wipeValuesPool.Put(vals)
	vals.
		Float(wuProgress, prog).
		Float(wuFeather, max(featherPx, 1)).
		Float(wuRTL, rtlFlag).
		Float(wuGlow, max(glow, 0)).
		Color(wuActiveColor, act).
		Color(wuInactiveColor, inact)

	wipeShader.Fill(p, box, shader.Options{Values: vals}, func() {
		p.Text(l, x, y, style.Hex("#ffffff"))
	})
}

// PaintInstrumentalDots renders the 3 breathing instrumental dots with sub-pixel
// SDF anti-aliasing in a single fixed-bounds GPU draw call.
func PaintInstrumentalDots(
	p *ui.Painter,
	box ui.Rect,
	firstX, centerY, spacing float32,
	radii, alphas [3]float32,
	col style.Color,
) {
	if box.W <= 0 || box.H <= 0 {
		return
	}
	c := p.Theme().Resolve(col)
	vals := dotsValuesPool.Get().(*shader.Values)
	defer dotsValuesPool.Put(vals)
	vals.
		Color(duDotColor, c).
		Float(duCenterY, centerY-box.Y).
		Float(duFirstX, firstX-box.X).
		Float(duSpacing, spacing).
		Vec4(duRadii, radii[0], radii[1], radii[2], 0).
		Vec4(duAlphas, alphas[0], alphas[1], alphas[2], 0)

	dotsShader.Draw(p, box, shader.Options{Values: vals})
}
