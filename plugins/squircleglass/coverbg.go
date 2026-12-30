package squircleglass

import (
	"sync"

	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/shader"
)

const coverBlurSize = 64

var (
	coverBlurShadersOnce  sync.Once
	coverDownShader       *shader.Shader
	coverBlur1DShader     *shader.Shader
	cb1DDirection         shader.Uniform
	coverBlur1DValuesPool sync.Pool

	coverBgShaderOnce sync.Once
	coverBgShader     *shader.Shader
	cbgHasCurrent     shader.Uniform
	cbgHasPrev        shader.Uniform
	cbgCrossfade      shader.Uniform
	cbgScrimAlpha     shader.Uniform
	cbgFallbackA      shader.Uniform
	cbgFallbackB      shader.Uniform
	coverBgValuesPool sync.Pool
)

// PrewarmShaders compiles the package's lazy Kage shaders ahead of first paint.
// Safe to call from a background goroutine.
func PrewarmShaders() {
	ensureCoverBlurShaders()
	ensureCoverBgShader()
	ensureMeterShader()
}

func ensureCoverBlurShaders() {
	coverBlurShadersOnce.Do(func() {
		// coverDownShader runs an alias-free 4×4 box-filter downsample from the source cover into 64×64.
		coverDownShader = shader.MustCompile(`package main

func Fragment(dst vec4, pos vec2) vec4 {
	sz := max(rectSize(), vec2(1.0))
	imgSz := max(image0Size(), vec2(1.0))
	hi := max(imgSz-vec2(0.5), vec2(0.5))
	uv := pos / sz
	step := vec2(0.25) / sz

	sum := vec3(0.0)
	for dy := 0; dy < 4; dy++ {
		for dx := 0; dx < 4; dx++ {
			off := (vec2(float(dx), float(dy)) - vec2(1.5)) * step
			c := clamp((uv+off)*imgSz, vec2(0.5), hi)
			sum += image0Sample(c).rgb
		}
	}
	return vec4(clamp(sum*(1.0/16.0), vec3(0.0), vec3(1.0)), 1.0)
}
`)

		// coverBlur1DShader runs a contiguous 33-tap 1D Gaussian blur (sigma = 6.5 texels) at exact 1-texel steps.
		coverBlur1DShader = shader.MustCompile(`package main

var Direction vec2

func Fragment(dst vec4, pos vec2) vec4 {
	imgSz := max(image0Size(), vec2(1.0))
	hi := max(imgSz-vec2(0.5), vec2(0.5))

	sum := vec3(0.0)
	weight := 0.0
	for d := -16; d <= 16; d++ {
		fd := float(d)
		w := exp(-(fd * fd) / 84.5)
		c := clamp(pos+Direction*fd, vec2(0.5), hi)
		sum += image0Sample(c).rgb * w
		weight += w
	}
	return vec4(clamp(sum/max(weight, 0.0001), vec3(0.0), vec3(1.0)), 1.0)
}
`)
		cb1DDirection = coverBlur1DShader.Uniform("Direction")
		coverBlur1DValuesPool.New = func() any { return coverBlur1DShader.NewValues() }
	})
}

func ensureCoverBgShader() {
	coverBgShaderOnce.Do(func() {
		// coverBgShader renders a single aspect-filled heavily blurred cover texture with
		// optional track-change crossfade and a legibility scrim (no per-frame animation/trig lobes).
		coverBgShader = shader.MustCompile(`package main

var HasCurrent float
var HasPrev float
var Crossfade float
var ScrimAlpha float
var FallbackA vec4
var FallbackB vec4

func coverUV(uv vec2, viewSz vec2, imgSz vec2) vec2 {
	va := viewSz.x / max(viewSz.y, 1.0)
	ia := imgSz.x / max(imgSz.y, 1.0)
	u := uv
	if va > ia {
		sc := ia / va
		u.y = (uv.y-0.5)*sc + 0.5
	} else {
		sc := va / ia
		u.x = (uv.x-0.5)*sc + 0.5
	}
	return clamp(u*imgSz, vec2(0.5), max(imgSz-vec2(0.5), vec2(0.5)))
}

func grade(c vec3) vec3 {
	luma := dot(c, vec3(0.2126, 0.7152, 0.0722))
	c = mix(vec3(luma), c, 1.30)
	c = clamp(c, vec3(0.0), vec3(1.0))*0.90 + vec3(0.02, 0.02, 0.03)
	return clamp(c, vec3(0.0), vec3(1.0))
}

func fallbackGradient(uv vec2) vec3 {
	return mix(FallbackA.rgb, FallbackB.rgb, clamp(uv.y*0.75+uv.x*0.25, 0.0, 1.0))
}

func Fragment(dst vec4, pos vec2) vec4 {
	sz := max(rectSize(), vec2(1.0))
	uv := clamp(pos/sz, vec2(0.0), vec2(1.0))
	cf := clamp(Crossfade, 0.0, 1.0)

	curCol := fallbackGradient(uv)
	if HasCurrent > 0.5 {
		curCol = grade(image0Sample(coverUV(uv, sz, max(image0Size(), vec2(1.0)))).rgb)
	}

	out := curCol
	if cf < 0.999 {
		prevCol := fallbackGradient(uv)
		if HasPrev > 0.5 {
			prevCol = grade(image1Sample(coverUV(uv, sz, max(image1Size(), vec2(1.0)))).rgb)
		}
		out = mix(prevCol, curCol, cf)
	}

	edge := length((uv - vec2(0.5)) * vec2(1.05, 1.15))
	vignette := clamp(edge*0.30, 0.0, 0.26)
	scrim := clamp(ScrimAlpha+uv.y*0.16+vignette, 0.0, 0.82)
	out = mix(out, vec3(0.04, 0.04, 0.06), scrim)

	dither := (fract(sin(dot(dst.xy, vec2(12.9898, 78.233)))*43758.5453) - 0.5) / 255.0
	return vec4(clamp(out+vec3(dither), vec3(0.0), vec3(1.0)), 1.0)
}
`)
		cbgHasCurrent = coverBgShader.Uniform("HasCurrent")
		cbgHasPrev = coverBgShader.Uniform("HasPrev")
		cbgCrossfade = coverBgShader.Uniform("Crossfade")
		cbgScrimAlpha = coverBgShader.Uniform("ScrimAlpha")
		cbgFallbackA = coverBgShader.Uniform("FallbackA")
		cbgFallbackB = coverBgShader.Uniform("FallbackB")
		coverBgValuesPool.New = func() any { return coverBgShader.NewValues() }
	})
}

type coverBlurSlot struct {
	key   *ui.Bitmap
	down  *ui.Canvas
	blurH *ui.Canvas
	blurV *ui.Canvas
}

var (
	coverBlurMu       sync.Mutex
	coverBlurSlots    [2]coverBlurSlot
	coverBlurNextSlot int
)

// ClearCoverBackgroundCache releases retained cover-art bitmaps and cached blur canvases.
func ClearCoverBackgroundCache() {
	coverBlurMu.Lock()
	coverBlurSlots = [2]coverBlurSlot{}
	coverBlurNextSlot = 0
	coverBlurMu.Unlock()
}

func coverBlurCanvasCount() int {
	coverBlurMu.Lock()
	defer coverBlurMu.Unlock()
	n := 0
	for i := range coverBlurSlots {
		if coverBlurSlots[i].blurV != nil {
			n++
		}
	}
	return n
}

func blurredCoverBitmap(p *ui.Painter, src, avoid *ui.Bitmap) *ui.Bitmap {
	if src == nil {
		return nil
	}
	coverBlurMu.Lock()
	for i := range coverBlurSlots {
		if coverBlurSlots[i].key == src && coverBlurSlots[i].blurV != nil {
			coverBlurNextSlot = (i + 1) % len(coverBlurSlots)
			bm := coverBlurSlots[i].blurV.Bitmap()
			coverBlurMu.Unlock()
			return bm
		}
	}
	idx := coverBlurNextSlot % len(coverBlurSlots)
	if avoid != nil && coverBlurSlots[idx].key == avoid {
		idx = (idx + 1) % len(coverBlurSlots)
	}
	coverBlurNextSlot = (idx + 1) % len(coverBlurSlots)
	slot := &coverBlurSlots[idx]
	if slot.down == nil {
		slot.down = ui.NewCanvas(coverBlurSize, coverBlurSize)
	}
	if slot.blurH == nil {
		slot.blurH = ui.NewCanvas(coverBlurSize, coverBlurSize)
	}
	if slot.blurV == nil {
		slot.blurV = ui.NewCanvas(coverBlurSize, coverBlurSize)
	}
	slot.key = src
	down, blurH, blurV := slot.down, slot.blurH, slot.blurV
	coverBlurMu.Unlock()

	ensureCoverBlurShaders()
	dstRect := ui.Rect{W: coverBlurSize, H: coverBlurSize}
	down.Draw(p, func(cp *ui.Painter) {
		var imgs [4]*ui.Bitmap
		imgs[0] = src
		coverDownShader.Draw(cp, dstRect, shader.Options{Images: imgs})
	})

	run1D := func(dst *ui.Canvas, in *ui.Bitmap, dx, dy float32) {
		dst.Draw(p, func(cp *ui.Painter) {
			vals := coverBlur1DValuesPool.Get().(*shader.Values)
			defer coverBlur1DValuesPool.Put(vals)
			vals.Vec2(cb1DDirection, dx, dy)
			var imgs [4]*ui.Bitmap
			imgs[0] = in
			coverBlur1DShader.Draw(cp, dstRect, shader.Options{Images: imgs, Values: vals})
		})
	}
	run1D(blurH, down.Bitmap(), 1, 0)
	run1D(blurV, blurH.Bitmap(), 0, 1)
	return blurV.Bitmap()
}

// PaintCoverBackground draws a static, heavily blurred aspect-filled cover image background
// (crossfading smoothly from prev when non-nil) with a dark legibility scrim.
// timeSec is kept for API compatibility and ignored.
func PaintCoverBackground(p *ui.Painter, box ui.Rect, cur, prev *ui.Bitmap, crossfade, _ float32) {
	if box.W <= 0 || box.H <= 0 {
		return
	}
	var imgs [4]*ui.Bitmap
	hasCur := float32(0)
	if cur != nil {
		hasCur = 1
		imgs[0] = blurredCoverBitmap(p, cur, prev)
	}
	hasPrev := float32(0)
	if prev != nil {
		hasPrev = 1
		imgs[1] = blurredCoverBitmap(p, prev, cur)
	}

	ensureCoverBgShader()
	vals := coverBgValuesPool.Get().(*shader.Values)
	defer coverBgValuesPool.Put(vals)
	vals.
		Float(cbgHasCurrent, hasCur).
		Float(cbgHasPrev, hasPrev).
		Float(cbgCrossfade, min(max(crossfade, 0), 1)).
		Float(cbgScrimAlpha, 0.38).
		Color(cbgFallbackA, style.RGB(62, 22, 42)).
		Color(cbgFallbackB, style.RGB(20, 26, 48))

	coverBgShader.Draw(p, box, shader.Options{
		Images: imgs,
		Radius: 0,
		Values: vals,
	})
}
