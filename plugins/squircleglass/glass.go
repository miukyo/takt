package squircleglass

import (
	"fmt"
	"sync"
	"time"

	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/shader"
)

// Glass is a custom MyGo ui.Material rendering a frosted squircle glass surface
// with high-radius backdrop blur, a luminous bottom inner glow shadow, and crisp
// translucent white borders across all platforms.
type Glass struct {
	// CornerRadius sets the squircle corner radius in DIPs. When 0, the
	// element's style radius is used, falling back to 32 DIPs.
	CornerRadius float32
	// BlurRadius sets the Gaussian backdrop blur standard deviation in DIPs.
	// Defaults to 18 DIPs when 0.
	BlurRadius float32
	// Exponent sets the superellipse corner exponent. Defaults to DefaultExponent.
	Exponent float32
	// Tint optionally washes the glass with a semantic color according to its alpha.
	Tint style.Color
	// BottomGlow scales the bottom inner glow shadow (0 -> default 1.0, < 0 disables).
	BottomGlow float32
	// BorderOpacity scales the translucent white border (0 -> default 1.0, < 0 disables).
	BorderOpacity float32
	// Flat disables the floating ambient drop shadow behind the glass pane.
	Flat bool
	// Interactive boosts the white border and bottom glow on hover/press.
	Interactive bool
}

var (
	glassShader = shader.MustCompile(`package main

var Radii vec4
var Exp float
var FrostColor vec4
var TintColor vec4
var BorderColor vec4
var OuterRim vec4
var GlowColor vec4
var GlowStrength float
var GlowDepth float
var BorderWidth float
var TopSheen float
var Saturation float

func squircleSDF(pos vec2, sz vec2, radii vec4, expn float) float {
	half := sz * 0.5
	q := pos - half
	r := radii.w
	if q.x < 0.0 && q.y < 0.0 {
		r = radii.x
	} else if q.x >= 0.0 && q.y < 0.0 {
		r = radii.y
	} else if q.x >= 0.0 && q.y >= 0.0 {
		r = radii.z
	}
	minHalf := min(half.x, half.y)
	cr := clamp(r, 0.0, minHalf)
	t := clamp(cr/max(minHalf, 1.0), 0.0, 1.0)
	ss := t * t * (3.0 - 2.0*t)
	e := expn + (2.2-expn)*ss*ss
	if r > minHalf {
		e = 2.0
	}
	p := abs(q) - (half - vec2(cr))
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

func Fragment(dst vec4, pos vec2) vec4 {
	sz := rectSize()
	d := squircleSDF(pos, sz, Radii, Exp)
	px := 1.0 / max(pixelScale(), 1.0)
	cov := clamp(0.5-d/px, 0.0, 1.0)
	if cov <= 0.001 {
		return vec4(0.0)
	}

	bd := backdropSample(pos)
	bg := FrostColor.rgb
	if bd.a > 0.001 {
		bg = clamp(bd.rgb/bd.a, vec3(0.0), vec3(1.0))
	}

	// Subtle vibrancy boost on blurred backdrop.
	luma := dot(bg, vec3(0.2126, 0.7152, 0.0722))
	bg = clamp(mix(vec3(luma), bg, Saturation), vec3(0.0), vec3(1.0))

	// Adaptive frosted tint + optional semantic tint.
	col := mix(bg, FrostColor.rgb, FrostColor.a)
	if TintColor.a > 0.001 {
		col = mix(col, TintColor.rgb, TintColor.a)
	}

	inDist := max(-d, 0.0)
	ny := clamp(pos.y/max(sz.y, 1.0), 0.0, 1.0)

	// Delicate top specular sheen.
	topSpec := exp(-inDist/8.0) * (1.0 - smoothstep(0.0, 0.45, ny)) * TopSheen
	col = col + (vec3(1.0)-col)*topSpec

	// Slight luminous glow inner shadow curving along the bottom squircle contour.
	if GlowStrength > 0.001 {
		softGlow := exp(-inDist/max(GlowDepth, 1.0)) * smoothstep(0.36, 1.0, ny)
		tightGlow := exp(-inDist/2.8) * smoothstep(0.58, 1.0, ny)
		gAlpha := clamp((softGlow*0.45+tightGlow*0.38)*GlowStrength*GlowColor.a, 0.0, 0.28)
		col = col + (GlowColor.rgb-col*0.45)*gAlpha
	}

	// Slight translucent white border around the squircle rim.
	bw := max(BorderWidth, 0.5)
	bMask := 1.0 - smoothstep(max(bw-px, 0.0), bw+px, inDist)
	edgeWeight := 0.72 + 0.28*max(1.0-smoothstep(0.0, 0.35, ny), smoothstep(0.65, 1.0, ny))
	col = mix(col, BorderColor.rgb, clamp(bMask*BorderColor.a*edgeWeight, 0.0, 1.0))

	// Ultra-thin outer contrast kiss so white glass stays crisp on light surfaces.
	if OuterRim.a > 0.001 {
		oMask := 1.0 - smoothstep(max(0.25-px, 0.0), 0.6+px, inDist)
		col = mix(col, OuterRim.rgb, clamp(oMask*OuterRim.a, 0.0, 1.0))
	}

	col = clamp(col, vec3(0.0), vec3(1.0))
	return vec4(col*cov, cov)
}
`)

	guRadii        = glassShader.Uniform("Radii")
	guExp          = glassShader.Uniform("Exp")
	guFrostColor   = glassShader.Uniform("FrostColor")
	guTintColor    = glassShader.Uniform("TintColor")
	guBorderColor  = glassShader.Uniform("BorderColor")
	guOuterRim     = glassShader.Uniform("OuterRim")
	guGlowColor    = glassShader.Uniform("GlowColor")
	guGlowStrength = glassShader.Uniform("GlowStrength")
	guGlowDepth    = glassShader.Uniform("GlowDepth")
	guBorderWidth  = glassShader.Uniform("BorderWidth")
	guTopSheen     = glassShader.Uniform("TopSheen")
	guSaturation   = glassShader.Uniform("Saturation")

	glassValuesPool = sync.Pool{
		New: func() any { return glassShader.NewValues() },
	}
)

// AttachMaterial ensures the glass surface blocks pointer click-through by default
// and attaches animated hover/press state when Interactive is true.
func (g Glass) AttachMaterial(el ui.Element) ui.Material {
	if el.Valid() {
		// Setting flagHovers stops hit-testing at this glass surface without
		// flagClickable side effects or overriding caller Cursor styles.
		el.OnHover(func(bool) {})
	}
	if !g.Interactive {
		return g
	}
	return &interactiveGlass{Glass: g}
}

type glassTween struct {
	from, to, v float32
	start       time.Time
	set         bool
}

func (t *glassTween) at(target float32, d time.Duration, now time.Time, jump bool) float32 {
	if !t.set || jump {
		t.from, t.to, t.v, t.start, t.set = target, target, target, now, true
		return target
	}
	if target != t.to {
		t.from, t.to, t.start = t.v, target, now
	}
	k := float32(1)
	if d > 0 {
		k = min(max(float32(now.Sub(t.start))/float32(d), 0), 1)
	}
	t.v = t.from + (t.to-t.from)*ui.EaseOut(k)
	if k >= 1 {
		t.from, t.v = t.to, t.to
	}
	return t.v
}

func (t *glassTween) moving() bool { return t.v != t.to }

type interactiveGlass struct {
	Glass
	hover, press glassTween
}

func (g *interactiveGlass) PaintMaterial(p *ui.Painter, box ui.Rect, radii [4]float32) {
	ht, pt := float32(0), float32(0)
	if !DisableHover && p.Hovered() {
		ht = 1
	}
	if p.Pressed() {
		pt = 1
	}
	now := p.Now()
	jump := p.Preferences().ReduceMotion
	hv := g.hover.at(ht, 140*time.Millisecond, now, jump)
	pv := g.press.at(pt, 100*time.Millisecond, now, jump)
	if g.hover.moving() || g.press.moving() {
		p.RepaintNext()
	}
	g.paint(p, box, radii, hv, pv)
}

// PaintMaterial paints the squircle glass surface inside box.
func (g Glass) PaintMaterial(p *ui.Painter, box ui.Rect, radii [4]float32) {
	g.paint(p, box, radii, 0, 0)
}

func (g Glass) paint(p *ui.Painter, box ui.Rect, radii [4]float32, hover, press float32) {
	if box.W <= 0 || box.H <= 0 {
		return
	}
	rr := g.resolveRadii(box, radii)
	maxR := max(rr[0], rr[1], rr[2], rr[3])
	expn := g.Exponent
	if expn < 2 {
		expn = DefaultExponent
	}
	prefs := p.Preferences()
	t := p.Theme()
	dark := t.Dark

	// Floating ambient elevation shadow behind the glass pane (single pass for speed).
	if !g.Flat {
		shadowRadius := min(maxR, min(box.W, box.H)*0.5)
		bottomSheet := rr[2] == 0 && rr[3] == 0 && (rr[0] > 0 || rr[1] > 0)
		if bottomSheet {
			col := style.RGBA(0, 0, 0, 0.14)
			if dark {
				col = style.RGBA(0, 0, 0, 0.36)
			}
			p.Shadow(box, shadowRadius, 0, -6, 24, 0, col)
		} else if dark {
			p.Shadow(box, shadowRadius, 0, 8, 22, 0, style.RGBA(0, 0, 0, 0.40))
		} else {
			p.Shadow(box, shadowRadius, 0, 8, 20, 0, style.RGBA(0, 0, 0, 0.12))
		}
	}

	if prefs.ReduceTransparency {
		paintGlassOpaque(p, box, rr, expn, g)
		return
	}

	blur := g.BlurRadius
	if blur <= 0 {
		blur = 18
	}

	glowScale := float32(1.0)
	if g.BottomGlow < 0 {
		glowScale = 0
	} else if g.BottomGlow > 0 {
		glowScale = g.BottomGlow
	}

	borderScale := float32(1.0)
	if g.BorderOpacity < 0 {
		borderScale = 0
	} else if g.BorderOpacity > 0 {
		borderScale = g.BorderOpacity
	}

	if g.Interactive {
		glowScale *= 1 + 0.25*hover - 0.10*press
		borderScale *= 1 + 0.22*hover - 0.04*press
	}

	var frost, border, outerRim, glowColor style.Color
	var glowStrength, topSheen, saturation float32
	borderW := float32(1.0)
	if prefs.HighContrast {
		borderW = 1.5
		borderScale *= 1.35
	}

	if dark {
		frost = style.RGBA(10, 10, 12, 0.72)
		border = style.RGBA(255, 255, 255, min(0.14*borderScale, 0.60))
		outerRim = style.Transparent
		glowColor = style.RGBA(255, 255, 255, 1.0)
		glowStrength = 0.10 * glowScale
		topSheen = 0.03
		saturation = 1.22
	} else {
		frost = style.RGBA(255, 255, 255, 0.72)
		border = style.RGBA(255, 255, 255, min(0.78*borderScale, 0.96))
		outerRim = style.RGBA(0, 0, 0, min(0.05*borderScale, 0.16))
		glowColor = style.RGBA(255, 255, 255, 1.0)
		glowStrength = 0.16 * glowScale
		topSheen = 0.05
		saturation = 1.12
	}

	tint := style.Transparent
	if g.Tint.A > 0 {
		tint = t.Resolve(g.Tint)
	}

	glowDepth := min(max(box.H*0.26, 8), 18)

	vals := glassValuesPool.Get().(*shader.Values)
	defer glassValuesPool.Put(vals)
	vals.
		Vec4(guRadii, rr[0], rr[1], rr[2], rr[3]).
		Float(guExp, expn).
		Color(guFrostColor, frost).
		Color(guTintColor, tint).
		Color(guBorderColor, border).
		Color(guOuterRim, outerRim).
		Color(guGlowColor, glowColor).
		Float(guGlowStrength, glowStrength).
		Float(guGlowDepth, glowDepth).
		Float(guBorderWidth, borderW).
		Float(guTopSheen, topSheen).
		Float(guSaturation, saturation)

	glassShader.Draw(p, box, shader.Options{
		BackdropBlur: blur,
		Radius:       0,
		Values:       vals,
	})
}

func (g Glass) resolveRadii(box ui.Rect, radii [4]float32) [4]float32 {
	if g.CornerRadius > 0 {
		return [4]float32{g.CornerRadius, g.CornerRadius, g.CornerRadius, g.CornerRadius}
	}
	if radii[0] > 0 || radii[1] > 0 || radii[2] > 0 || radii[3] > 0 {
		return radii
	}
	return [4]float32{32, 32, 32, 32}
}

func opaqueOver(fg, bg style.Color) style.Color {
	if fg.A == 255 {
		return fg
	}
	bg.A = 255
	if fg.A == 0 {
		return bg
	}
	return bg.Mix(style.RGB(fg.R, fg.G, fg.B), float32(fg.A)/255)
}

func paintGlassOpaque(p *ui.Painter, box ui.Rect, rr [4]float32, expn float32, g Glass) {
	t := p.Theme()
	c := opaqueOver(t.Surface, t.Background)
	if g.Tint.A > 0 {
		c = c.Mix(t.Resolve(g.Tint), float32(g.Tint.A)/255*0.85)
	}
	path := SquirclePathCorners(box, rr, expn)
	p.FillPath(path, c)

	if g.BottomGlow >= 0 {
		p.ClipPath(path, func() {
			glowH := min(max(box.H*0.22, 8), 18)
			glowRect := ui.Rect{X: box.X, Y: box.Y + box.H - glowH, W: box.W, H: glowH}
			a := float32(0.04)
			if !t.Dark {
				a = 0.10
			}
			p.FillGradient(glowRect, ui.LinearGradient{
				From:  style.Transparent,
				To:    style.RGBA(255, 255, 255, a),
				Angle: 180,
			}, 0)
		})
	}

	bc := t.BorderStrong
	bw := float32(1)
	if p.Preferences().HighContrast {
		bc = t.Text.Alpha(0.5)
		bw = 1.5
	}
	var insetRadii [4]float32
	for i := range 4 {
		if rr[i] > 0 {
			insetRadii[i] = max(rr[i]-bw*0.5, 0)
		}
	}
	p.StrokePath(SquirclePathCorners(InsetRect(box, bw*0.5), insetRadii, expn), bw, bc)
}

// Paint renders a squircle glass pane inside r during custom Draw callbacks.
func Paint(p *ui.Painter, r ui.Rect, g Glass) {
	cr := g.CornerRadius
	g.PaintMaterial(p, r, [4]float32{cr, cr, cr, cr})
}

// String describes the glass material for the MyGo inspector.
func (g Glass) String() string {
	return fmt.Sprintf("squircleglass(r=%g blur=%g)", g.CornerRadius, g.BlurRadius)
}
