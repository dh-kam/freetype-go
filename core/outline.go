package core

import (
	"github.com/dh-kam/freetype-go/api"
	ftmath "github.com/dh-kam/freetype-go/math"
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
	return o.Tags
}

func (o *Outline) GetContours() []int {
	return o.Contours
}

func (o *Outline) GetFlags() int {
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

func (o *Outline) Scale(xScale, yScale int32) {
	for i := range o.Points {
		o.Points[i].X = ftmath.MulFix(o.Points[i].X, xScale)
		o.Points[i].Y = ftmath.MulFix(o.Points[i].Y, yScale)
	}
}

func (o *Outline) Translate(x, y int32) {
	for i := range o.Points {
		o.Points[i].X += x
		o.Points[i].Y += y
	}
}

func (o *Outline) Transform(matrix *api.Matrix) {
	if matrix == nil {
		return
	}
	for i := range o.Points {
		x := o.Points[i].X
		y := o.Points[i].Y
		o.Points[i].X = int32((int64(x)*int64(matrix.XX) + int64(y)*int64(matrix.XY)) >> 16)
		o.Points[i].Y = int32((int64(x)*int64(matrix.YX) + int64(y)*int64(matrix.YY)) >> 16)
	}
}
