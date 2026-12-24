package squircleglass

import (
	"sync"

	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/shader"
)

var (
	imageShader = shader.MustCompile(`package main

var Radius float
var Exp float
var Circular float
var HasImage float
var ImageAlpha float
var BgColor vec4

func squircleSDF(pos vec2, sz vec2, r float, expn float, circ float) float {
	half := sz * 0.5
	minHalf := min(half.x, half.y)
	cr := clamp(r, 0.0, minHalf)
	e := expn
	if circ > 0.5 {
		cr = minHalf
		e = 2.0
	} else {
		t := clamp(cr/max(minHalf, 1.0), 0.0, 1.0)
		ss := t * t * (3.0 - 2.0*t)
		e = expn + (2.2-expn)*ss*ss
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
	d := squircleSDF(pos, sz, Radius, Exp, Circular)
	px := 1.0 / max(pixelScale(), 1.0)
	cov := clamp(0.5-d/px, 0.0, 1.0)
	if cov <= 0.001 {
		return vec4(0.0)
	}

	outRGB := BgColor.rgb * BgColor.a
	outA := BgColor.a

	if HasImage > 0.5 {
		imgSz := image0Size()
		sc := max(sz.x/max(imgSz.x, 1.0), sz.y/max(imgSz.y, 1.0))
		off := (imgSz*sc - sz) * 0.5
		uv := (pos + off) / max(sc, 0.0001)
		a := clamp(ImageAlpha, 0.0, 1.0)
		c := image0Sample(uv) * a
		outRGB = c.rgb + outRGB*(1.0-c.a)
		outA = c.a + outA*(1.0-c.a)
	}

	return vec4(outRGB*cov, outA*cov)
}
`)

	iuRadius   = imageShader.Uniform("Radius")
	iuExp      = imageShader.Uniform("Exp")
	iuCircular = imageShader.Uniform("Circular")
	iuHasImage   = imageShader.Uniform("HasImage")
	iuImageAlpha = imageShader.Uniform("ImageAlpha")
	iuBgColor    = imageShader.Uniform("BgColor")

	imageValuesPool = sync.Pool{
		New: func() any { return imageShader.NewValues() },
	}
)

// PaintImage draws bmp (or just the bg placeholder when nil) clipped to an
// adaptive continuous squircle or circle in a single GPU shader pass with zero
// CPU ClipPath rasterization or mask-texture uploads.
func PaintImage(p *ui.Painter, box ui.Rect, bmp *ui.Bitmap, bg style.Color, radius float32, circular bool) {
	PaintImageAlpha(p, box, bmp, bg, radius, circular, 1.0)
}

// PaintImageAlpha draws bmp blended over bg at imgAlpha (0..1), allowing newly
// loaded artwork to fade in cleanly without CPU ClipPath overhead.
func PaintImageAlpha(p *ui.Painter, box ui.Rect, bmp *ui.Bitmap, bg style.Color, radius float32, circular bool, imgAlpha float32) {
	if box.W <= 0 || box.H <= 0 {
		return
	}
	bgResolved := p.Theme().Resolve(bg)
	circ := float32(0)
	if circular {
		circ = 1
	}
	hasImg := float32(0)
	var imgs [4]*ui.Bitmap
	if bmp != nil {
		hasImg = 1
		imgs[0] = bmp
	}

	vals := imageValuesPool.Get().(*shader.Values)
	defer imageValuesPool.Put(vals)
	vals.
		Float(iuRadius, max(radius, 0)).
		Float(iuExp, DefaultExponent).
		Float(iuCircular, circ).
		Float(iuHasImage, hasImg).
		Float(iuImageAlpha, min(max(imgAlpha, 0), 1)).
		Color(iuBgColor, bgResolved)

	imageShader.Draw(p, box, shader.Options{
		Images: imgs,
		Radius: 0,
		Values: vals,
	})
}
