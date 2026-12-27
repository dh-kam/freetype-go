package core

import (
	"math"

	"github.com/dh-kam/freetype-go/api"
)

// Outline implements api.Outline.
type Outline struct {
	Points   []api.Vector
	Tags     []byte
	Contours []int
	Flags    int
}

const (
	// OutlineOverlap matches FreeType's FT_OUTLINE_OVERLAP flag.
	OutlineOverlap = 0x40
)

func (o *Outline) GetPoints() []api.Vector {
	if o == nil {
		return nil
	}
	return o.Points
}

// Clone returns a deep copy of the outline.
func (o *Outline) Clone() *Outline {
	if o == nil {
		return nil
	}
	return &Outline{
		Points:   append([]api.Vector(nil), o.Points...),
		Tags:     append([]byte(nil), o.Tags...),
		Contours: append([]int(nil), o.Contours...),
		Flags:    o.Flags,
	}
}

func (o *Outline) GetTags() []byte {
	if o == nil {
		return nil
	}
	return o.Tags
}

func (o *Outline) GetContours() []int {
	if o == nil {
		return nil
	}
	return o.Contours
}

func (o *Outline) GetFlags() int {
	if o == nil {
		return 0
	}
	return o.Flags
}

type outlineFlagsProvider interface {
	GetFlags() int
}

// OutlineFlags returns optional FreeType-compatible outline flags.
func OutlineFlags(outline api.Outline) int {
	if outline == nil {
		return 0
	}
	if provider, ok := outline.(outlineFlagsProvider); ok {
		return provider.GetFlags()
	}
	return 0
}

func clampInt64ToInt32(v int64) int32 {
	if v > math.MaxInt32 {
		return math.MaxInt32
	}
	if v < math.MinInt32 {
		return math.MinInt32
	}
	return int32(v)
}

func mulFix64(a, b int32) int64 {
	prod := int64(a) * int64(b)
	if prod >= 0 {
		return (prod + 0x8000) >> 16
	}
	return -((-prod + 0x8000) >> 16)
}

func (o *Outline) Scale(xScale, yScale int32) {
	if o == nil {
		return
	}
	for i := range o.Points {
		o.Points[i].X = clampInt64ToInt32(mulFix64(o.Points[i].X, xScale))
		o.Points[i].Y = clampInt64ToInt32(mulFix64(o.Points[i].Y, yScale))
	}
}

func (o *Outline) Translate(x, y int32) {
	if o == nil {
		return
	}
	for i := range o.Points {
		o.Points[i].X = clampInt64ToInt32(int64(o.Points[i].X) + int64(x))
		o.Points[i].Y = clampInt64ToInt32(int64(o.Points[i].Y) + int64(y))
	}
}

func (o *Outline) Transform(matrix *api.Matrix) {
	if o == nil || matrix == nil {
		return
	}
	for i := range o.Points {
		x := o.Points[i].X
		y := o.Points[i].Y
		nx := mulFix64(x, matrix.XX) + mulFix64(y, matrix.XY)
		ny := mulFix64(x, matrix.YX) + mulFix64(y, matrix.YY)
		o.Points[i].X = clampInt64ToInt32(nx)
		o.Points[i].Y = clampInt64ToInt32(ny)
	}
}
