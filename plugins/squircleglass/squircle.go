// Package squircleglass is a pure-Go MyGo plugin providing continuous superellipse
// (squircle) geometry, frosted backdrop-blur glass surfaces with bottom inner glow
// shadows and translucent white borders, non-backdrop squircle surfaces, and
// zero-ClipPath GPU shaders for squircle artwork and interactive meters.
package squircleglass

import (
	"math"

	"github.com/egoist/mygo/ui"
)

// DefaultExponent defines the base Apple-inspired continuous superellipse corner curvature.
const DefaultExponent float32 = 3.0

const cornerSamples = 12

// EffectiveExponent returns the adaptive superellipse exponent for a w×h box
// with corner radius r. Cards and dialogs keep the crisp base exponent (3.0),
// while larger pill/bar radii smoothly ease toward 2.2 so capsules look deeply
// and organically rounded rather than flat-sided.
func EffectiveExponent(w, h, r, base float32) float32 {
	if base < 2 {
		base = DefaultExponent
	}
	minHalf := min(w, h) * 0.5
	t := min(max(r/max(minHalf, 1), 0), 1)
	s := t * t * (3 - 2*t)
	return base + (2.2-base)*s*s
}

// InsetRect returns r shrunk uniformly on all sides by inset, clamped at zero size.
func InsetRect(r ui.Rect, inset float32) ui.Rect {
	return ui.Rect{
		X: r.X + inset,
		Y: r.Y + inset,
		W: max(r.W-2*inset, 0),
		H: max(r.H-2*inset, 0),
	}
}

// SquirclePath returns a closed ui.Path tracing r with adaptive continuous squircle corners.
func SquirclePath(r ui.Rect, radius float32) *ui.Path {
	return SquirclePathExponent(r, radius, DefaultExponent)
}

// SquirclePathExponent returns a closed ui.Path tracing r with superellipse corners
// defined by (|x|/radius)^n + (|y|/radius)^n = 1, using EffectiveExponent(r.W, r.H, cr, n).
func SquirclePathExponent(r ui.Rect, radius, n float32) *ui.Path {
	var p ui.Path
	if r.W <= 0 || r.H <= 0 {
		return &p
	}
	maxR := min(r.W, r.H) * 0.5
	cr := min(max(radius, 0), maxR)
	x0, y0 := r.X, r.Y
	x1, y1 := r.X+r.W, r.Y+r.H

	if cr <= 0.01 {
		p.MoveTo(x0, y0).LineTo(x1, y0).LineTo(x1, y1).LineTo(x0, y1).Close()
		return &p
	}

	eff := EffectiveExponent(r.W, r.H, cr, n)
	exp := float64(2.0 / eff)
	var cosPts, sinPts [cornerSamples + 1]float32
	for i := 0; i <= cornerSamples; i++ {
		t := float64(i) / float64(cornerSamples) * (math.Pi * 0.5)
		cosPts[i] = float32(math.Pow(math.Cos(t), exp))
		sinPts[i] = float32(math.Pow(math.Sin(t), exp))
	}

	// Start at top edge, end of top-left corner.
	p.MoveTo(x0+cr, y0)
	p.LineTo(x1-cr, y0)

	// Top-right corner: t from pi/2 -> 0 (top edge -> right edge).
	cx, cy := x1-cr, y0+cr
	for i := cornerSamples - 1; i >= 0; i-- {
		p.LineTo(cx+cr*cosPts[i], cy-cr*sinPts[i])
	}

	// Right edge -> bottom-right corner: t from 0 -> pi/2 (right edge -> bottom edge).
	p.LineTo(x1, y1-cr)
	cx, cy = x1-cr, y1-cr
	for i := 1; i <= cornerSamples; i++ {
		p.LineTo(cx+cr*cosPts[i], cy+cr*sinPts[i])
	}

	// Bottom edge -> bottom-left corner: t from pi/2 -> 0 (bottom edge -> left edge).
	p.LineTo(x0+cr, y1)
	cx, cy = x0+cr, y1-cr
	for i := cornerSamples - 1; i >= 0; i-- {
		p.LineTo(cx-cr*cosPts[i], cy+cr*sinPts[i])
	}

	// Left edge -> top-left corner: t from 0 -> pi/2 (left edge -> top edge).
	p.LineTo(x0, y0+cr)
	cx, cy = x0+cr, y0+cr
	for i := 1; i <= cornerSamples; i++ {
		p.LineTo(cx-cr*cosPts[i], cy-cr*sinPts[i])
	}

	return p.Close()
}
