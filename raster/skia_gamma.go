package raster

import "math"

const (
	// SkiaLinuxGammaExponent is Chromium's compile-time SK_GAMMA_EXPONENT on Linux.
	SkiaLinuxGammaExponent = 1.2
	// SkiaLinuxGammaContrast is Chromium's compile-time SK_GAMMA_CONTRAST on Linux.
	SkiaLinuxGammaContrast = 0.2
)

var defaultLinuxBlackLUT = BuildSkiaMaskGammaLUT(0, SkiaLinuxGammaExponent, SkiaLinuxGammaContrast)

// QuantizeSkiaGammaExponent replicates SkScalerContextRec's 2.6 fixed-point
// quantization of the device gamma exponent (e.g. 1.2 -> floor(1.2*64)/64 = 76/64 = 1.1875).
func QuantizeSkiaGammaExponent(gamma float64) float64 {
	const minQuantizedGamma = 1.0 / 64.0
	if math.IsNaN(gamma) || math.IsInf(gamma, 0) || gamma <= 0 {
		return 1.0
	}
	if gamma > 3.984375 {
		gamma = 3.984375
	}
	q := math.Floor(gamma*64.0) / 64.0
	if q < minQuantizedGamma {
		return minQuantizedGamma
	}
	return q
}

// QuantizeSkiaGammaContrast replicates SkScalerContextRec's 8-bit quantization
// of the contrast factor in [0, 1] (e.g. 0.2 -> round(0.2*255)/255 = 51/255 = 0.2).
func QuantizeSkiaGammaContrast(contrast float64) float64 {
	if math.IsNaN(contrast) || math.IsInf(contrast, 0) || contrast < 0 {
		contrast = 0
	} else if contrast > 1 {
		contrast = 1
	}
	return math.Round(contrast*255.0) / 255.0
}

// BuildSkiaMaskGammaLUT constructs Skia's exact 256-byte SkTMaskGamma
// pre-blend lookup table (matching SkTMaskGamma_build_correcting_lut in
// Skia's src/core/SkMaskGamma.cpp) for an 8-bit foreground luminance value,
// gamma exponent, and contrast factor.
//
// Skia quantizes luminance into 8 buckets (R_LUM_BITS = 3, bucket = lum >> 5)
// and expands bucket b back to srcI = (b<<5) | (b<<2) | (b>>1) in [0..255].
// For black text (#000000, lum=0), src=0, dst=1, linSrc=0, linDst=1, so:
//
//	srca   = raw + (1 - raw) * contrast * raw
//	result = 1 - (1 - srca)^(1 / quantizedGamma)
func BuildSkiaMaskGammaLUT(lum uint8, gamma, contrast float64) [256]byte {
	var table [256]byte
	g := QuantizeSkiaGammaExponent(gamma)
	c := QuantizeSkiaGammaContrast(contrast)

	bucket := int(lum >> 5)
	srcI := (bucket << 5) | (bucket << 2) | (bucket >> 1)
	src := float64(srcI) / 255.0
	dst := 1.0 - src

	linSrc := math.Pow(src, g)
	linDst := math.Pow(dst, g)
	adjustedContrast := c * linDst
	invG := 1.0 / g

	table[0] = 0
	table[255] = 255
	for i := 1; i < 255; i++ {
		rawSrca := float64(i) / 255.0
		srca := rawSrca + (1.0-rawSrca)*adjustedContrast*rawSrca
		dsta := 1.0 - srca
		linOut := linSrc*srca + dsta*linDst
		if linOut < 0 {
			linOut = 0
		} else if linOut > 1 {
			linOut = 1
		}
		out := math.Pow(linOut, invG)
		var res float64
		if src == dst {
			res = srca
		} else {
			res = (out - dst) / (src - dst)
		}
		v := int(math.Round(res * 255.0))
		if v < 0 {
			v = 0
		} else if v > 255 {
			v = 255
		}
		table[i] = byte(v)
	}
	return table
}

// SkiaLinuxBlackMaskLUT returns the precomputed 256-byte SkMaskGamma lookup
// table for Linux Chromium black (#000000) text masks (SK_GAMMA_EXPONENT=1.2
// quantized to 76/64 = 1.1875, SK_GAMMA_CONTRAST=0.2).
func SkiaLinuxBlackMaskLUT() [256]byte {
	return defaultLinuxBlackLUT
}

// ApplySkiaMaskLUT applies a 256-byte SkMaskGamma lookup table to an 8-bit
// grayscale coverage buffer in place (matching Skia's sk_apply_lut_if).
func ApplySkiaMaskLUT(buf []byte, lut *[256]byte) {
	if lut == nil {
		return
	}
	for i, a := range buf {
		if a != 0 && a != 255 {
			buf[i] = lut[a]
		}
	}
}

// SkMulDiv255Round computes Skia's exact rounded byte multiplication:
// round(a * b / 255), matching Skia's SkMulDiv255Round(a, b).
func SkMulDiv255Round(a, b uint8) uint8 {
	prod := uint32(a)*uint32(b) + 128
	return uint8((prod + (prod >> 8)) >> 8)
}

// SkAlphaMulQ multiplies an 8-bit color component by a 0..256 scale factor,
// matching Skia's SkAlphaMul(c, scale) = (c * scale) >> 8.
func SkAlphaMulQ(c, scale uint32) uint32 {
	return (c * scale) >> 8
}

// SkiaSrcOverAlpha blends a source coverage alpha over a destination alpha
// using Skia's exact SkPMSrcOver / SkARGB32_Blitter formula:
// srcA + SkAlphaMul(dstA, SkAlpha255To256(255 - srcA)) = srcA + ((dstA * (256 - srcA)) >> 8).
func SkiaSrcOverAlpha(srcA, dstA uint8) uint8 {
	if dstA == 0 {
		return srcA
	}
	if srcA == 0 {
		return dstA
	}
	if srcA == 255 || dstA == 255 {
		return 255
	}
	sum := uint32(srcA) + SkAlphaMulQ(uint32(dstA), 256-uint32(srcA))
	if sum > 255 {
		return 255
	}
	return uint8(sum)
}

// FloatOutlineProvider is an optional interface that an api.Outline may
// implement to provide unrounded float32 pixel coordinates directly to
// Canvas2DRenderer / SkiaSuperScanRasterizer without 26.6 fixed-point
// quantization. Coordinates use the same axis convention as api.Outline:
// Y-up in font space for Canvas2DRenderer.RenderOutline, and bitmap-local
// Y-down for direct calls to SkiaSuperScanRasterizer.Render.
type FloatOutlineProvider interface {
	GetFloatPoints() [][2]float32
}
