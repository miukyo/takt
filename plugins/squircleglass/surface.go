package squircleglass

import (
	"fmt"
	"runtime"
	"sync"

	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/shader"
)

// DisableHover suppresses hover visuals across Glass and Surface materials.
// Enabled by default on Android where touch interaction should not trigger hover states.
var DisableHover = runtime.GOOS == "android"

// Surface is a fast, non-backdrop squircle ui.Material for inputs, tabs, buttons,
// cards, banners, and chips. It shares the same continuous squircle SDF, bottom
// inner glow shadow, and crisp translucent white border as Glass without capturing
// a backdrop pass.
type Surface struct {
	CornerRadius float32
	Exponent     float32
	Fill         style.Color
	HoverFill    style.Color
	PressedFill  style.Color
	FocusFill    style.Color
	Border       style.Color
	FocusBorder  style.Color
	BorderWidth  float32
	// BottomGlow sets the bottom inner glow shadow strength (0..1, < 0 disables).
	BottomGlow float32
	GlowColor  style.Color
	// Shadow draws a subtle elevation shadow underneath the surface.
	Shadow bool
	// StripeFrac optionally fills the leading fraction (0..1) of the squircle
	// with StripeFill using an anti-aliased vertical split in the same GPU pass.
	StripeFrac float32
	StripeFill style.Color
	// Focused reports whether the control is focused; always read with .Peek().
	Focused func() bool
}

var (
	surfaceShader = shader.MustCompile(`package main

var Radius float
var Exp float
var FillColor vec4
var BorderColor vec4
var OuterRim vec4
var GlowColor vec4
var GlowStrength float
var GlowDepth float
var BorderWidth float
var StripeFrac float
var StripeColor vec4

func squircleSDF(pos vec2, sz vec2, r float, expn float) float {
	half := sz * 0.5
	minHalf := min(half.x, half.y)
	cr := clamp(r, 0.0, minHalf)
	t := clamp(cr/max(minHalf, 1.0), 0.0, 1.0)
	ss := t * t * (3.0 - 2.0*t)
	e := expn + (2.2-expn)*ss*ss
	if r > minHalf {
		e = 2.0
	}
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

func Fragment(dst vec4, pos vec2) vec4 {
	sz := rectSize()
	d := squircleSDF(pos, sz, Radius, Exp)
	px := 1.0 / max(pixelScale(), 1.0)
	cov := clamp(0.5-d/px, 0.0, 1.0)
	if cov <= 0.001 {
		return vec4(0.0)
	}

	inDist := max(-d, 0.0)
	ny := clamp(pos.y/max(sz.y, 1.0), 0.0, 1.0)

	// Start with straight fill color and alpha.
	rgb := FillColor.rgb
	alpha := FillColor.a

	if StripeFrac > 0.001 && StripeColor.a > 0.001 {
		sx := sz.x * StripeFrac
		sMask := 1.0 - smoothstep(sx-px*0.5, sx+px*0.5, pos.x)
		if sMask > 0.001 {
			rgb = mix(rgb, StripeColor.rgb, sMask)
			alpha = mix(alpha, StripeColor.a, sMask)
		}
	}

	// Slight luminous glow inner shadow along the bottom contour.
	if GlowStrength > 0.001 {
		softGlow := exp(-inDist/max(GlowDepth, 1.0)) * smoothstep(0.35, 1.0, ny)
		tightGlow := exp(-inDist/2.6) * smoothstep(0.55, 1.0, ny)
		gAlpha := clamp((softGlow*0.45+tightGlow*0.38)*GlowStrength*GlowColor.a, 0.0, 0.25)
		// Composite glow over fill (works for both opaque and translucent fills).
		rgb = rgb + (GlowColor.rgb-rgb*0.35)*gAlpha
		alpha = alpha + (1.0-alpha)*gAlpha*0.5
	}

	// Translucent white border inside the squircle edge.
	bw := max(BorderWidth, 0.5)
	if BorderColor.a > 0.001 {
		bMask := 1.0 - smoothstep(max(bw-px, 0.0), bw+px, inDist)
		ba := clamp(bMask*BorderColor.a, 0.0, 1.0)
		// Over-compositing border over fill.
		outA := ba + alpha*(1.0-ba)
		if outA > 0.0001 {
			rgb = (BorderColor.rgb*ba + rgb*alpha*(1.0-ba)) / outA
			alpha = outA
		}
	}

	if OuterRim.a > 0.001 {
		oMask := 1.0 - smoothstep(max(0.25-px, 0.0), 0.6+px, inDist)
		oa := clamp(oMask*OuterRim.a, 0.0, 1.0)
		outA := oa + alpha*(1.0-oa)
		if outA > 0.0001 {
			rgb = (OuterRim.rgb*oa + rgb*alpha*(1.0-oa)) / outA
			alpha = outA
		}
	}

	finalA := clamp(alpha*cov, 0.0, 1.0)
	return vec4(clamp(rgb, vec3(0.0), vec3(1.0))*finalA, finalA)
}
`)

	suRadius       = surfaceShader.Uniform("Radius")
	suExp          = surfaceShader.Uniform("Exp")
	suFillColor    = surfaceShader.Uniform("FillColor")
	suBorderColor  = surfaceShader.Uniform("BorderColor")
	suOuterRim     = surfaceShader.Uniform("OuterRim")
	suGlowColor    = surfaceShader.Uniform("GlowColor")
	suGlowStrength = surfaceShader.Uniform("GlowStrength")
	suGlowDepth    = surfaceShader.Uniform("GlowDepth")
	suBorderWidth  = surfaceShader.Uniform("BorderWidth")
	suStripeFrac   = surfaceShader.Uniform("StripeFrac")
	suStripeColor  = surfaceShader.Uniform("StripeColor")

	surfaceValuesPool = sync.Pool{
		New: func() any { return surfaceShader.NewValues() },
	}
)

// AttachMaterial ensures the surface blocks pointer click-through by default
// without overriding caller Cursor styles or wrapping the comparable value.
func (s Surface) AttachMaterial(el ui.Element) ui.Material {
	if el.Valid() {
		el.OnHover(func(bool) {})
	}
	return s
}

// PaintMaterial paints the squircle surface over box.
func (s Surface) PaintMaterial(p *ui.Painter, box ui.Rect, radii [4]float32) {
	if box.W <= 0 || box.H <= 0 {
		return
	}
	t := p.Theme()
	dark := t.Dark
	prefs := p.Preferences()

	r := s.CornerRadius
	if r <= 0 {
		r = max(radii[0], radii[1], radii[2], radii[3])
	}
	if r <= 0 {
		r = 16
	}

	expn := s.Exponent
	if expn < 2 {
		expn = DefaultExponent
	}

	focused := s.Focused != nil && s.Focused()
	disabled := p.Disabled()
	hovered := !DisableHover && !disabled && s.HoverFill.A > 0 && p.Hovered()
	pressed := !disabled && s.PressedFill.A > 0 && p.Pressed()

	fill := s.Fill
	if pressed && s.PressedFill.A > 0 {
		fill = s.PressedFill
	} else if hovered && s.HoverFill.A > 0 {
		fill = s.HoverFill
	} else if focused && s.FocusFill.A > 0 {
		fill = s.FocusFill
	}
	if fill.A > 0 {
		fill = t.Resolve(fill)
	} else {
		fill = style.Transparent
	}

	if s.Shadow {
		if dark {
			p.Shadow(box, r, 0, 3, 10, 0, style.RGBA(0, 0, 0, 0.30))
		} else {
			p.Shadow(box, r, 0, 2, 8, 0, style.RGBA(0, 0, 0, 0.08))
		}
	}

	bw := s.BorderWidth
	if bw <= 0 {
		bw = 1
	}
	if prefs.HighContrast {
		bw = max(bw, 1.5)
	}

	var border, outerRim style.Color
	switch {
	case focused && s.FocusBorder.A > 0:
		border = t.Resolve(s.FocusBorder)
		bw = max(bw, 1.5)
	case s.Border.A > 0:
		border = t.Resolve(s.Border)
		if !dark && border.R > 220 && border.G > 220 && border.B > 220 {
			outerRim = style.RGBA(0, 0, 0, 0.07)
		}
	default:
		border = style.Transparent
		outerRim = style.Transparent
	}

	stripeFrac := min(max(s.StripeFrac, 0), 1)
	stripeColor := style.Transparent
	if stripeFrac > 0 && s.StripeFill.A > 0 {
		stripeColor = t.Resolve(s.StripeFill)
	}

	if fill.A == 0 && stripeColor.A == 0 && border.A == 0 && s.BottomGlow <= 0 {
		return
	}

	glowStrength := s.BottomGlow
	if glowStrength < 0 {
		glowStrength = 0
	}
	glowColor := style.RGBA(255, 255, 255, 1)
	if s.GlowColor.A > 0 {
		glowColor = t.Resolve(s.GlowColor)
	}
	glowDepth := min(max(box.H*0.28, 6), 14)

	vals := surfaceValuesPool.Get().(*shader.Values)
	defer surfaceValuesPool.Put(vals)
	vals.
		Float(suRadius, r).
		Float(suExp, expn).
		Color(suFillColor, fill).
		Color(suBorderColor, border).
		Color(suOuterRim, outerRim).
		Color(suGlowColor, glowColor).
		Float(suGlowStrength, glowStrength).
		Float(suGlowDepth, glowDepth).
		Float(suBorderWidth, bw).
		Float(suStripeFrac, stripeFrac).
		Color(suStripeColor, stripeColor)

	surfaceShader.Draw(p, box, shader.Options{
		Radius: 0,
		Values: vals,
	})
}

// PaintSurface renders a squircle Surface inside r during custom Draw callbacks.
func PaintSurface(p *ui.Painter, r ui.Rect, s Surface) {
	cr := s.CornerRadius
	s.PaintMaterial(p, r, [4]float32{cr, cr, cr, cr})
}

// String describes the surface material for the MyGo inspector.
func (s Surface) String() string {
	return fmt.Sprintf("squircle-surface(r=%g)", s.CornerRadius)
}
