package amlyrics

import (
	"sync"

	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/shader"
)

var (
	wipeOnce        sync.Once
	wipeShader      *shader.Shader
	wuWaveX         shader.Uniform
	wuFeather       shader.Uniform
	wuRTL           shader.Uniform
	wuGlow          shader.Uniform
	wuActiveColor   shader.Uniform
	wuInactiveColor shader.Uniform
	wipeValuesPool  sync.Pool

	dotsOnce       sync.Once
	dotsShader     *shader.Shader
	duDotColor     shader.Uniform
	duCenterY      shader.Uniform
	duFirstX       shader.Uniform
	duSpacing      shader.Uniform
	duRadii        shader.Uniform
	duAlphas       shader.Uniform
	dotsValuesPool sync.Pool

	glyphOnce        sync.Once
	lyricGlyphShader *shader.Shader
	guSrcRect        shader.Uniform
	guPadPx          shader.Uniform
	guContentSize    shader.Uniform
	guTexScale       shader.Uniform
	guDstOrigin      shader.Uniform
	guScale          shader.Uniform
	guWaveX          shader.Uniform
	guFeather        shader.Uniform
	guRTL            shader.Uniform
	guGlow           shader.Uniform
	guActiveColor    shader.Uniform
	guInactiveColor  shader.Uniform
	glyphValuesPool  sync.Pool

	glyphBakeOnce       sync.Once
	glyphBakeShader     *shader.Shader
	gbuTexScale         shader.Uniform
	glyphBakeValuesPool sync.Pool

	glyphBlurOnce       sync.Once
	glyphBlur1DShader   *shader.Shader
	gblDir              shader.Uniform
	gblSigmaNear        shader.Uniform
	gblSigmaFar         shader.Uniform
	gblPassIndex        shader.Uniform
	glyphBlurValuesPool sync.Pool

	atlasShaderOnce  sync.Once
	lyricAtlasShader *shader.Shader
	auPadPx          shader.Uniform
	auTexScale       shader.Uniform
	auRTL            shader.Uniform
	auChannelMode    shader.Uniform
	auActiveColor    shader.Uniform
	auInactiveColor  shader.Uniform
	atlasValuesPool  sync.Pool
)

const atlasSpriteStride = 12

// PrewarmShaders compiles the package's lazy Kage shaders ahead of first paint.
// Safe to call from a background goroutine.
func PrewarmShaders() {
	ensureWipeShader()
	ensureDotsShader()
	ensureGlyphBakeShader()
	ensureGlyphBlur1DShader()
	ensureLyricAtlasShader()
}

func ensureWipeShader() {
	wipeOnce.Do(func() {
		wipeShader = shader.MustCompile(`package main

var WaveX float
var Feather float
var RTL float
var Glow float
var ActiveColor vec4
var InactiveColor vec4

func Fragment(dst vec4, pos vec2) vec4 {
	sz := rectSize()
	w := max(sz.x, 1.0)
	f := max(Feather, 1.0)
	x := pos.x
	if RTL > 0.5 {
		x = w - pos.x
	}
	// Leading-edge wavefront: solid active up to WaveX, feathered ahead into unsung glyphs.
	t := 1.0
	if x > WaveX {
		t = clamp(1.0-(x-WaveX)/f, 0.0, 1.0)
		t = t * t * (3.0 - 2.0*t)
	}

	c := mix(InactiveColor, ActiveColor, t)
	if Glow > 0.001 {
		edge := 4.0 * t * (1.0 - t)
		boost := Glow * (0.16*t + 0.24*edge)
		c.rgb = clamp(c.rgb+vec3(boost), vec3(0.0), vec3(1.0))
	}
	return vec4(c.rgb*c.a, c.a)
}
`)
		wuWaveX = wipeShader.Uniform("WaveX")
		wuFeather = wipeShader.Uniform("Feather")
		wuRTL = wipeShader.Uniform("RTL")
		wuGlow = wipeShader.Uniform("Glow")
		wuActiveColor = wipeShader.Uniform("ActiveColor")
		wuInactiveColor = wipeShader.Uniform("InactiveColor")
		wipeValuesPool.New = func() any { return wipeShader.NewValues() }
	})
}

func ensureDotsShader() {
	dotsOnce.Do(func() {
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
		duCenterY = dotsShader.Uniform("CenterY")
		duFirstX = dotsShader.Uniform("FirstX")
		duSpacing = dotsShader.Uniform("Spacing")
		duRadii = dotsShader.Uniform("Radii")
		duAlphas = dotsShader.Uniform("Alphas")
		dotsValuesPool.New = func() any { return dotsShader.NewValues() }
	})
}

func ensureGlyphShader() {
	glyphOnce.Do(func() {
		// lyricGlyphShader composites pre-rasterized HiDPI glyph sprites from a ui.Canvas atlas
		// with continuous floating-point lift, scale, feathered karaoke wipe, and emphasis glow.
		// Using image0Sample keeps all motion purely on the GPU with zero glyph re-rasterization,
		// scale-bucket jumps, baseline snapping, or LCD-to-grayscale contrast flashes.
		lyricGlyphShader = shader.MustCompile(`package main

var SrcRect vec4
var PadPx float
var ContentSize vec2
var TexScale float
var DstOrigin vec2
var Scale float
var WaveX float
var Feather float
var RTL float
var Glow float
var ActiveColor vec4
var InactiveColor vec4

func Fragment(dst vec4, pos vec2) vec4 {
	sc := max(Scale, 0.001)
	rel := (pos - DstOrigin) / sc
	uv := SrcRect.xy + vec2(PadPx, PadPx) + rel*TexScale
	minUV := SrcRect.xy + vec2(0.5, 0.5)
	maxUV := SrcRect.xy + SrcRect.zw - vec2(0.5, 0.5)
	inX := step(SrcRect.x, uv.x) * (1.0 - step(SrcRect.x+SrcRect.z, uv.x))
	inY := step(SrcRect.y, uv.y) * (1.0 - step(SrcRect.y+SrcRect.w, uv.y))
	inside := inX * inY
	glyphA := image0Sample(clamp(uv, minUV, maxUV)).a * inside

	w := max(ContentSize.x, 1.0)
	f := max(Feather, 1.0)
	lx := clamp(rel.x, 0.0, w)
	if RTL > 0.5 {
		lx = w - lx
	}
	t := 1.0
	if lx > WaveX {
		t = clamp(1.0-(lx-WaveX)/f, 0.0, 1.0)
		t = t * t * (3.0 - 2.0*t)
	}

	c := mix(InactiveColor, ActiveColor, t)
	if Glow > 0.001 {
		edge := 4.0 * t * (1.0 - t)
		litRGB := clamp(c.rgb+vec3(Glow*(0.10*t+0.16*edge)), vec3(0.0), vec3(1.0))
		r1 := 1.6 * TexScale
		d1 := 1.131 * TexScale
		r2 := 3.8 * TexScale
		d2 := 2.687 * TexScale
		r3 := 6.4 * TexScale
		d3 := 4.525 * TexScale
		ring1 := (image0Sample(clamp(uv+vec2(r1, 0.0), minUV, maxUV)).a +
			image0Sample(clamp(uv+vec2(-r1, 0.0), minUV, maxUV)).a +
			image0Sample(clamp(uv+vec2(0.0, r1), minUV, maxUV)).a +
			image0Sample(clamp(uv+vec2(0.0, -r1), minUV, maxUV)).a +
			image0Sample(clamp(uv+vec2(d1, d1), minUV, maxUV)).a +
			image0Sample(clamp(uv+vec2(-d1, d1), minUV, maxUV)).a +
			image0Sample(clamp(uv+vec2(d1, -d1), minUV, maxUV)).a +
			image0Sample(clamp(uv+vec2(-d1, -d1), minUV, maxUV)).a) * 0.08
		ring2 := (image0Sample(clamp(uv+vec2(r2, 0.0), minUV, maxUV)).a +
			image0Sample(clamp(uv+vec2(-r2, 0.0), minUV, maxUV)).a +
			image0Sample(clamp(uv+vec2(0.0, r2), minUV, maxUV)).a +
			image0Sample(clamp(uv+vec2(0.0, -r2), minUV, maxUV)).a +
			image0Sample(clamp(uv+vec2(d2, d2), minUV, maxUV)).a +
			image0Sample(clamp(uv+vec2(-d2, d2), minUV, maxUV)).a +
			image0Sample(clamp(uv+vec2(d2, -d2), minUV, maxUV)).a +
			image0Sample(clamp(uv+vec2(-d2, -d2), minUV, maxUV)).a) * 0.055
		ring3 := (image0Sample(clamp(uv+vec2(r3, 0.0), minUV, maxUV)).a +
			image0Sample(clamp(uv+vec2(-r3, 0.0), minUV, maxUV)).a +
			image0Sample(clamp(uv+vec2(0.0, r3), minUV, maxUV)).a +
			image0Sample(clamp(uv+vec2(0.0, -r3), minUV, maxUV)).a +
			image0Sample(clamp(uv+vec2(d3, d3), minUV, maxUV)).a +
			image0Sample(clamp(uv+vec2(-d3, d3), minUV, maxUV)).a +
			image0Sample(clamp(uv+vec2(d3, -d3), minUV, maxUV)).a +
			image0Sample(clamp(uv+vec2(-d3, -d3), minUV, maxUV)).a) * 0.032
		blurA := clamp((ring1+ring2+ring3)*inside, 0.0, 1.0)
		coreA := glyphA * c.a
		haloMask := clamp(Glow*(0.48*t+0.22*edge), 0.0, 0.68)
		haloA := blurA * haloMask * ActiveColor.a
		rgb := litRGB*coreA + ActiveColor.rgb*haloA*(1.0-coreA)
		outA := coreA + haloA*(1.0-coreA)
		return vec4(rgb, outA)
	}
	outA := glyphA * c.a
	return vec4(c.rgb*outA, outA)
}
`)
		guSrcRect = lyricGlyphShader.Uniform("SrcRect")
		guPadPx = lyricGlyphShader.Uniform("PadPx")
		guContentSize = lyricGlyphShader.Uniform("ContentSize")
		guTexScale = lyricGlyphShader.Uniform("TexScale")
		guDstOrigin = lyricGlyphShader.Uniform("DstOrigin")
		guScale = lyricGlyphShader.Uniform("Scale")
		guWaveX = lyricGlyphShader.Uniform("WaveX")
		guFeather = lyricGlyphShader.Uniform("Feather")
		guRTL = lyricGlyphShader.Uniform("RTL")
		guGlow = lyricGlyphShader.Uniform("Glow")
		guActiveColor = lyricGlyphShader.Uniform("ActiveColor")
		guInactiveColor = lyricGlyphShader.Uniform("InactiveColor")
		glyphValuesPool.New = func() any { return lyricGlyphShader.NewValues() }
	})
}

type glyphSpriteCell struct {
	sx, sy, sw, sh float32
	padPx          float32
	contentW       float32
	contentH       float32
	texScale       float32
}

// PaintGlyphSprite composites one pre-rasterized glyph cell from atlas onto the GPU
// with continuous floating-point destination origin, uniform scale, karaoke wipe, and glow.
func PaintGlyphSprite(
	p *ui.Painter,
	atlas *ui.Bitmap,
	drawRect ui.Rect,
	cell glyphSpriteCell,
	dstOriginX, dstOriginY, scale float32,
	waveX, featherPx float32,
	rtl bool,
	active, inactive style.Color,
	glow float32,
) {
	if atlas == nil || drawRect.W <= 0 || drawRect.H <= 0 || cell.sw <= 0 || cell.sh <= 0 {
		return
	}
	ensureGlyphShader()
	act := p.Theme().Resolve(active)
	inact := p.Theme().Resolve(inactive)
	rtlFlag := float32(0)
	if rtl {
		rtlFlag = 1
	}
	vals := glyphValuesPool.Get().(*shader.Values)
	defer glyphValuesPool.Put(vals)
	vals.
		Vec4(guSrcRect, cell.sx, cell.sy, cell.sw, cell.sh).
		Float(guPadPx, cell.padPx).
		Vec2(guContentSize, cell.contentW, cell.contentH).
		Float(guTexScale, cell.texScale).
		Vec2(guDstOrigin, dstOriginX, dstOriginY).
		Float(guScale, max(scale, 0.001)).
		Float(guWaveX, waveX).
		Float(guFeather, max(featherPx, 1)).
		Float(guRTL, rtlFlag).
		Float(guGlow, max(glow, 0)).
		Color(guActiveColor, act).
		Color(guInactiveColor, inact)

	lyricGlyphShader.Draw(p, drawRect, shader.Options{
		Values: vals,
		Images: [4]*ui.Bitmap{atlas},
	})
}

// PaintWipeText renders a shaped TextLayout with a GPU-accelerated feathered karaoke wipe
// driven by normalized progress in [0, 1].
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
	waveX := prog * l.Width
	effFeather := min(max(featherPx, 0), max(waveX, 0))
	PaintWipeTextAt(p, l, x, y, waveX, effFeather, rtl, active, inactive, glow)
}

// PaintWipeTextAt renders a shaped TextLayout using a leading-edge wavefront at local
// coordinate waveX (solid active for x <= waveX, feathering ahead over featherPx).
func PaintWipeTextAt(
	p *ui.Painter,
	l *ui.TextLayout,
	x, y, waveX, featherPx float32,
	rtl bool,
	active, inactive style.Color,
	glow float32,
) {
	if l == nil || l.Width <= 0 || l.Height <= 0 {
		return
	}
	f := max(featherPx, 0)
	if waveX+f <= 0 {
		p.Text(l, x, y, inactive)
		return
	}
	if waveX >= l.Width && glow <= 0.001 {
		p.Text(l, x, y, active)
		return
	}
	ensureWipeShader()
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
		Float(wuWaveX, waveX).
		Float(wuFeather, max(f, 1)).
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
	ensureDotsShader()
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

func ensureGlyphBakeShader() {
	glyphBakeOnce.Do(func() {
		glyphBakeShader = shader.MustCompile(`package main

var TexScale float

func Fragment(dst vec4, pos vec2) vec4 {
	srcOrigin := vec2(instanceData(0), instanceData(1))
	srcSize := vec2(instanceData(2), instanceData(3))
	uv := srcOrigin + pos
	minUV := srcOrigin + vec2(0.5, 0.5)
	maxUV := srcOrigin + srcSize - vec2(0.5, 0.5)
	glyphA := image0Sample(clamp(uv, minUV, maxUV)).a

	r1 := 1.6 * TexScale
	d1 := 1.131 * TexScale
	r2 := 3.8 * TexScale
	d2 := 2.687 * TexScale
	r3 := 6.4 * TexScale
	d3 := 4.525 * TexScale
	ring1 := (image0Sample(clamp(uv+vec2(r1, 0.0), minUV, maxUV)).a +
		image0Sample(clamp(uv+vec2(-r1, 0.0), minUV, maxUV)).a +
		image0Sample(clamp(uv+vec2(0.0, r1), minUV, maxUV)).a +
		image0Sample(clamp(uv+vec2(0.0, -r1), minUV, maxUV)).a +
		image0Sample(clamp(uv+vec2(d1, d1), minUV, maxUV)).a +
		image0Sample(clamp(uv+vec2(-d1, d1), minUV, maxUV)).a +
		image0Sample(clamp(uv+vec2(d1, -d1), minUV, maxUV)).a +
		image0Sample(clamp(uv+vec2(-d1, -d1), minUV, maxUV)).a) * 0.08
	ring2 := (image0Sample(clamp(uv+vec2(r2, 0.0), minUV, maxUV)).a +
		image0Sample(clamp(uv+vec2(-r2, 0.0), minUV, maxUV)).a +
		image0Sample(clamp(uv+vec2(0.0, r2), minUV, maxUV)).a +
		image0Sample(clamp(uv+vec2(0.0, -r2), minUV, maxUV)).a +
		image0Sample(clamp(uv+vec2(d2, d2), minUV, maxUV)).a +
		image0Sample(clamp(uv+vec2(-d2, d2), minUV, maxUV)).a +
		image0Sample(clamp(uv+vec2(d2, -d2), minUV, maxUV)).a +
		image0Sample(clamp(uv+vec2(-d2, -d2), minUV, maxUV)).a) * 0.055
	ring3 := (image0Sample(clamp(uv+vec2(r3, 0.0), minUV, maxUV)).a +
		image0Sample(clamp(uv+vec2(-r3, 0.0), minUV, maxUV)).a +
		image0Sample(clamp(uv+vec2(0.0, r3), minUV, maxUV)).a +
		image0Sample(clamp(uv+vec2(0.0, -r3), minUV, maxUV)).a +
		image0Sample(clamp(uv+vec2(d3, d3), minUV, maxUV)).a +
		image0Sample(clamp(uv+vec2(-d3, d3), minUV, maxUV)).a +
		image0Sample(clamp(uv+vec2(d3, -d3), minUV, maxUV)).a +
		image0Sample(clamp(uv+vec2(-d3, -d3), minUV, maxUV)).a) * 0.032
	blurA := clamp(ring1+ring2+ring3, 0.0, 1.0)
	return vec4(glyphA, blurA, 0.0, 1.0)
}
`)
		gbuTexScale = glyphBakeShader.Uniform("TexScale")
		glyphBakeValuesPool.New = func() any { return glyphBakeShader.NewValues() }
	})
}

func ensureGlyphBlur1DShader() {
	glyphBlurOnce.Do(func() {
		glyphBlur1DShader = shader.MustCompile(`package main

var Dir vec2
var SigmaNear float
var SigmaFar float
var PassIndex float

func Fragment(dst vec4, pos vec2) vec4 {
	srcOrigin := vec2(instanceData(0), instanceData(1))
	srcSize := vec2(instanceData(2), instanceData(3))
	uv := srcOrigin + pos
	minUV := srcOrigin + vec2(0.5, 0.5)
	maxUV := srcOrigin + srcSize - vec2(0.5, 0.5)

	sNear := max(SigmaNear, 0.25)
	sFar := max(SigmaFar, 0.25)
	inv2Near := 1.0 / (2.0 * sNear * sNear)
	inv2Far := 1.0 / (2.0 * sFar * sFar)
	rNear := 3.0*sNear + 0.5
	rFar := 3.0*sFar + 0.5

	sumNear := 0.0
	wNear := 0.0
	sumFar := 0.0
	wFar := 0.0
	for d := -18; d <= 18; d++ {
		fd := float(d)
		afd := abs(fd)
		if afd <= rFar {
			samp := image0Sample(clamp(uv+Dir*fd, minUV, maxUV))
			wf := exp(-(fd * fd) * inv2Far)
			if PassIndex < 0.5 {
				sumFar += samp.r * wf
			} else {
				sumFar += samp.g * wf
			}
			wFar += wf
			if afd <= rNear {
				wn := exp(-(fd * fd) * inv2Near)
				sumNear += samp.r * wn
				wNear += wn
			}
		}
	}
	center := image0Sample(clamp(uv, minUV, maxUV))
	glow := center.g
	if PassIndex >= 0.5 {
		glow = center.b
	}
	nearOut := clamp(sumNear/max(wNear, 0.0001), 0.0, 1.0)
	farOut := clamp(sumFar/max(wFar, 0.0001), 0.0, 1.0)
	return vec4(nearOut, farOut, glow, 1.0)
}
`)
		gblDir = glyphBlur1DShader.Uniform("Dir")
		gblSigmaNear = glyphBlur1DShader.Uniform("SigmaNear")
		gblSigmaFar = glyphBlur1DShader.Uniform("SigmaFar")
		gblPassIndex = glyphBlur1DShader.Uniform("PassIndex")
		glyphBlurValuesPool.New = func() any { return glyphBlur1DShader.NewValues() }
	})
}

func ensureLyricAtlasShader() {
	atlasShaderOnce.Do(func() {
		lyricAtlasShader = shader.MustCompile(`package main

var PadPx float
var TexScale float
var RTL float
var ChannelMode float
var ActiveColor vec4
var InactiveColor vec4

func Fragment(dst vec4, pos vec2) vec4 {
	srcOrigin := vec2(instanceData(0), instanceData(1))
	srcSize := vec2(instanceData(2), instanceData(3))
	contentW := instanceData(4)
	dstOrigin := vec2(instanceData(6), instanceData(7))
	sc := max(instanceData(8), 0.001)
	waveX := instanceData(9)
	feather := max(instanceData(10), 1.0)
	glow := max(instanceData(11), 0.0)

	rel := (pos - dstOrigin) / sc
	uv := srcOrigin + vec2(PadPx, PadPx) + rel*TexScale
	minUV := srcOrigin + vec2(0.5, 0.5)
	maxUV := srcOrigin + srcSize - vec2(0.5, 0.5)
	inX := step(srcOrigin.x, uv.x) * (1.0 - step(srcOrigin.x+srcSize.x, uv.x))
	inY := step(srcOrigin.y, uv.y) * (1.0 - step(srcOrigin.y+srcSize.y, uv.y))
	inside := inX * inY
	samp := image0Sample(clamp(uv, minUV, maxUV))

	glyphA := samp.r
	blurA := samp.g
	if ChannelMode >= 0.5 && ChannelMode < 1.5 {
		glyphA = samp.r
		blurA = samp.b
	} else if ChannelMode >= 1.5 {
		glyphA = samp.g
		blurA = samp.b
	}
	glyphA = glyphA * inside

	w := max(contentW, 1.0)
	lx := clamp(rel.x, 0.0, w)
	if RTL > 0.5 {
		lx = w - lx
	}
	t := 1.0
	if lx > waveX {
		t = clamp(1.0-(lx-waveX)/feather, 0.0, 1.0)
		t = t * t * (3.0 - 2.0*t)
	}

	c := mix(InactiveColor, ActiveColor, t)
	if glow > 0.001 {
		edge := 4.0 * t * (1.0 - t)
		litRGB := clamp(c.rgb+vec3(glow*(0.10*t+0.16*edge)), vec3(0.0), vec3(1.0))
		haloBlur := blurA * inside
		coreA := glyphA * c.a
		haloMask := clamp(glow*(0.48*t+0.22*edge), 0.0, 0.68)
		haloA := haloBlur * haloMask * ActiveColor.a
		rgb := litRGB*coreA + ActiveColor.rgb*haloA*(1.0-coreA)
		outA := coreA + haloA*(1.0-coreA)
		return vec4(rgb, outA)
	}
	outA := glyphA * c.a
	return vec4(c.rgb*outA, outA)
}
`)
		auPadPx = lyricAtlasShader.Uniform("PadPx")
		auTexScale = lyricAtlasShader.Uniform("TexScale")
		auRTL = lyricAtlasShader.Uniform("RTL")
		auChannelMode = lyricAtlasShader.Uniform("ChannelMode")
		auActiveColor = lyricAtlasShader.Uniform("ActiveColor")
		auInactiveColor = lyricAtlasShader.Uniform("InactiveColor")
		atlasValuesPool.New = func() any { return lyricAtlasShader.NewValues() }
	})
}

func cellInstanceArrays(cells []glyphSpriteCell) ([]ui.Rect, []float32) {
	rects := make([]ui.Rect, len(cells))
	data := make([]float32, len(cells)*4)
	for i, c := range cells {
		rects[i] = ui.Rect{X: c.sx, Y: c.sy, W: c.sw, H: c.sh}
		off := i * 4
		data[off] = c.sx
		data[off+1] = c.sy
		data[off+2] = c.sw
		data[off+3] = c.sh
	}
	return rects, data
}

func drawShaderInstancesChunked(
	p *ui.Painter,
	sh *shader.Shader,
	rects []ui.Rect,
	data []float32,
	stride int,
	opts shader.Options,
) {
	maxInst := shader.MaxInstances
	if maxInst <= 0 {
		maxInst = len(rects)
	}
	for start := 0; start < len(rects); start += maxInst {
		end := min(start+maxInst, len(rects))
		sh.DrawInstances(p, shader.Instances{
			Rects:  rects[start:end],
			Data:   data[start*stride : end*stride],
			Stride: stride,
		}, opts)
	}
}

// BakeGlyphAtlas packs sharp glyph alpha in R and the 24-tap multi-ring glow halo in G.
func BakeGlyphAtlas(p *ui.Painter, raw *ui.Bitmap, cells []glyphSpriteCell, texScale float32) {
	if raw == nil || len(cells) == 0 {
		return
	}
	ensureGlyphBakeShader()
	rects, data := cellInstanceArrays(cells)
	vals := glyphBakeValuesPool.Get().(*shader.Values)
	defer glyphBakeValuesPool.Put(vals)
	vals.Float(gbuTexScale, max(texScale, 1.0))
	drawShaderInstancesChunked(p, glyphBakeShader, rects, data, 4, shader.Options{
		Values: vals,
		Images: [4]*ui.Bitmap{raw},
	})
}

// BlurGlyphAtlas1D runs one separable 1D Gaussian pass over all glyph cells, storing
// near blur in R, far blur in G, and preserving the pre-baked glow halo in B.
func BlurGlyphAtlas1D(p *ui.Painter, src *ui.Bitmap, cells []glyphSpriteCell, dx, dy, sigmaNear, sigmaFar, passIndex float32) {
	if src == nil || len(cells) == 0 {
		return
	}
	ensureGlyphBlur1DShader()
	rects, data := cellInstanceArrays(cells)
	vals := glyphBlurValuesPool.Get().(*shader.Values)
	defer glyphBlurValuesPool.Put(vals)
	vals.
		Vec2(gblDir, dx, dy).
		Float(gblSigmaNear, sigmaNear).
		Float(gblSigmaFar, sigmaFar).
		Float(gblPassIndex, passIndex)
	drawShaderInstancesChunked(p, glyphBlur1DShader, rects, data, 4, shader.Options{
		Values: vals,
		Images: [4]*ui.Bitmap{src},
	})
}

// PaintAtlasSprites draws a batch of pre-baked lyric glyph cells in one instanced GPU draw.
func PaintAtlasSprites(
	p *ui.Painter,
	atlas *ui.Bitmap,
	rects []ui.Rect,
	data []float32,
	padPx, texScale float32,
	rtl bool,
	channelMode float32,
	active, inactive style.Color,
) {
	if atlas == nil || len(rects) == 0 {
		return
	}
	ensureLyricAtlasShader()
	act := p.Theme().Resolve(active)
	inact := p.Theme().Resolve(inactive)
	rtlFlag := float32(0)
	if rtl {
		rtlFlag = 1
	}
	vals := atlasValuesPool.Get().(*shader.Values)
	defer atlasValuesPool.Put(vals)
	vals.
		Float(auPadPx, padPx).
		Float(auTexScale, max(texScale, 1.0)).
		Float(auRTL, rtlFlag).
		Float(auChannelMode, channelMode).
		Color(auActiveColor, act).
		Color(auInactiveColor, inact)
	drawShaderInstancesChunked(p, lyricAtlasShader, rects, data, atlasSpriteStride, shader.Options{
		Values: vals,
		Images: [4]*ui.Bitmap{atlas},
	})
}
