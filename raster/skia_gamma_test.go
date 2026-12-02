package raster

import (
	"testing"

	"github.com/dh-kam/freetype-go/api"
	"github.com/dh-kam/freetype-go/core"
)

func TestSkiaLinuxBlackMaskLUTMatchesChrome156(t *testing.T) {
	// Ground-truth (rawAlpha -> chromeAlpha) samples empirically captured from
	// headless Linux Google Chrome 156 Canvas2D (#000000, SK_GAMMA_EXPONENT=1.2,
	// SK_GAMMA_CONTRAST=0.2) across sizes 12..120px on NotoSans vertical stems.
	want := map[byte]byte{
		0: 0, 4: 4, 8: 8, 12: 12, 16: 16, 20: 20, 24: 24, 28: 28,
		32: 32, 36: 36, 40: 40, 44: 44, 48: 48, 52: 52, 56: 56, 60: 60,
		64: 64, 68: 67, 72: 71, 76: 75, 80: 79, 84: 83, 88: 87, 92: 91,
		96: 95, 100: 98, 104: 102, 108: 106, 112: 110, 116: 114, 120: 118, 124: 121,
		128: 125, 132: 129, 136: 133, 140: 137, 144: 141, 148: 144, 152: 148, 156: 152,
		160: 156, 164: 160, 168: 163, 172: 167, 176: 171, 180: 175, 184: 179, 188: 183,
		192: 187, 196: 190, 200: 194, 204: 198, 208: 202, 212: 206, 216: 210, 220: 214,
		228: 222, 232: 227, 236: 231, 240: 235, 244: 240, 248: 245, 252: 250, 255: 255,
	}

	lut := SkiaLinuxBlackMaskLUT()
	for raw, exp := range want {
		if got := lut[raw]; got != exp {
			t.Errorf("SkiaLinuxBlackMaskLUT[%d] = %d, want %d", raw, got, exp)
		}
	}
}

func TestBuildSkiaMaskGammaLUTAllLuminanceBucketsMatchChrome156(t *testing.T) {
	// Ground-truth samples captured from headless Linux Chrome 156 across all 8
	// SkTMaskGamma<3,3,3> luminance buckets (#000000 .. #ffffff) on NotoSans "H" 34px.
	inAlphas := [5]byte{52, 92, 180, 192, 220}
	buckets := []struct {
		lum  uint8
		want [5]byte
	}{
		{0x00, [5]byte{52, 91, 175, 187, 214}},
		{0x10, [5]byte{52, 91, 175, 187, 214}},
		{0x20, [5]byte{53, 94, 180, 192, 220}},
		{0x40, [5]byte{54, 95, 183, 194, 221}},
		{0x60, [5]byte{55, 96, 184, 196, 222}},
		{0x80, [5]byte{56, 98, 185, 197, 223}},
		{0xa0, [5]byte{58, 100, 186, 198, 223}},
		{0xc0, [5]byte{61, 103, 188, 199, 224}},
		{0xe0, [5]byte{67, 108, 190, 201, 225}},
		{0xff, [5]byte{67, 108, 190, 201, 225}},
	}

	for _, tc := range buckets {
		lut := BuildSkiaMaskGammaLUT(tc.lum, SkiaLinuxGammaExponent, SkiaLinuxGammaContrast)
		for i, a := range inAlphas {
			if got := lut[a]; got != tc.want[i] {
				t.Errorf("lum=0x%02x alpha=%d: got %d, want %d", tc.lum, a, got, tc.want[i])
			}
		}
	}
}

func TestSkMulDiv255RoundExhaustive(t *testing.T) {
	for a := 0; a <= 255; a++ {
		for b := 0; b <= 255; b++ {
			want := uint8((a*b + 127) / 255)
			if got := SkMulDiv255Round(uint8(a), uint8(b)); got != want {
				t.Fatalf("SkMulDiv255Round(%d, %d) = %d, want %d", a, b, got, want)
			}
		}
	}
}

func TestSkiaSrcOverAlpha(t *testing.T) {
	cases := [][3]uint8{
		{0, 0, 0},
		{0, 137, 137},
		{137, 0, 137},
		{255, 100, 255},
		{100, 255, 255},
		{128, 128, 192},
		{64, 64, 112},
	}
	for _, tc := range cases {
		if got := SkiaSrcOverAlpha(tc[0], tc[1]); got != tc[2] {
			t.Errorf("SkiaSrcOverAlpha(%d, %d) = %d, want %d", tc[0], tc[1], got, tc[2])
		}
	}
}

func TestSkiaSuperScanRasterizerSubrowQuantizationAndHorizontalPrecision(t *testing.T) {
	r := NewSkiaSuperScanRasterizer()

	// Horizontal edge inside pixel row 0: Y from 0 to h26 (out of 64).
	// 4 sub-scanlines at y + 1/8, 3/8, 5/8, 7/8 -> thresholds at 8, 24, 40, 56 in 26.6.
	yCases := []struct {
		top26 int32
		want  byte
	}{
		{4, 0},    // 0/4 sub-scanlines
		{16, 64},  // 1/4 sub-scanline
		{32, 128}, // 2/4 sub-scanlines
		{48, 192}, // 3/4 sub-scanlines
		{60, 255}, // 4/4 sub-scanlines
	}
	for _, tc := range yCases {
		outline := &core.Outline{
			Points: []api.Vector{
				{X: 0, Y: 0},
				{X: 128, Y: 0},
				{X: 128, Y: tc.top26},
				{X: 0, Y: tc.top26},
			},
			Tags:     []byte{1, 1, 1, 1},
			Contours: []int{3},
		}
		bmp := core.NewBitmap(2, 1)
		if err := r.Render(outline, bmp); err != nil {
			t.Fatalf("Render failed: %v", err)
		}
		if got := bmp.GetBuffer()[0]; got != tc.want {
			t.Errorf("top26=%d: got coverage %d, want %d", tc.top26, got, tc.want)
		}
	}

	// Vertical edge at X = k/64 should yield 64-level horizontal precision (4*k).
	for _, k := range []int32{1, 5, 13, 23, 32, 45, 55, 63} {
		outline := &core.Outline{
			Points: []api.Vector{
				{X: 0, Y: 0},
				{X: k, Y: 0},
				{X: k, Y: 64},
				{X: 0, Y: 64},
			},
			Tags:     []byte{1, 1, 1, 1},
			Contours: []int{3},
		}
		bmp := core.NewBitmap(1, 1)
		if err := r.Render(outline, bmp); err != nil {
			t.Fatalf("Render failed: %v", err)
		}
		want := byte(k * 4)
		if got := bmp.GetBuffer()[0]; got != want {
			t.Errorf("x=%d/64: got coverage %d, want %d", k, got, want)
		}
	}
}
