package type1

import (
	"errors"
	"fmt"
	"math"
	"sort"
	"strconv"
	"strings"
)

const (
	maxType1MMDesigns     = 16
	maxType1MMAxes        = 16
	maxType1ArrayDepth    = 8
	maxType1ArrayElements = 65536
)

// BlendDesignMapPoint maps a user-space design coordinate to a normalized
// [0, 1] Multiple Masters coordinate along an axis.
type BlendDesignMapPoint struct {
	Design     float64
	Normalized float64
}

// MultipleMasters holds parsed Multiple Masters Type 1 font metadata and
// master-blended Font/Private dictionary arrays.
type MultipleMasters struct {
	NumDesigns      int
	NumAxes         int
	AxisTypes       []string
	WeightVector    []float64
	DesignPositions [][]float64
	DesignMap       [][]BlendDesignMapPoint

	BlendFontBBox   [4][]float64
	HasBlendBBox    bool
	BlendFontMatrix [6][]float64
	HasBlendMatrix  bool

	BlendBlueValues       [][]float64
	BlendOtherBlues       [][]float64
	BlendFamilyBlues      [][]float64
	BlendFamilyOtherBlues [][]float64
	BlendStdHW            [][]float64
	BlendStdVW            [][]float64
	BlendStemSnapH        [][]float64
	BlendStemSnapV        [][]float64
	BlendBlueScale        []float64
	BlendBlueShift        []float64
	BlendBlueFuzz         []float64
	BlendForceBold        []float64
}

// IsMultipleMasters reports whether the font contains Multiple Masters data.
func (f *Font) IsMultipleMasters() bool {
	return f != nil && f.MultipleMasters != nil && f.MultipleMasters.NumDesigns > 0
}

// WeightsForNormalizedCoords computes a Multiple Masters WeightVector for
// normalized axis coordinates in [0, 1].
func (mm *MultipleMasters) WeightsForNormalizedCoords(coords []float64) ([]float64, error) {
	if mm == nil || mm.NumDesigns <= 0 {
		return nil, errors.New("font is not a Multiple Masters Type 1 font")
	}
	if mm.NumAxes <= 0 || len(mm.DesignPositions) != mm.NumDesigns {
		return nil, errors.New("Multiple Masters font lacks valid BlendDesignPositions")
	}
	if len(coords) != mm.NumAxes {
		return nil, fmt.Errorf("expected %d blend coordinates, got %d", mm.NumAxes, len(coords))
	}

	u := make([]float64, mm.NumAxes)
	for a, v := range coords {
		if !type1HintFinite(v) {
			return nil, fmt.Errorf("non-finite blend coordinate at axis %d", a)
		}
		if v < 0 {
			v = 0
		} else if v > 1 {
			v = 1
		}
		u[a] = v
	}

	// Standard Adobe MM hypercube (every master coordinate is 0 or 1).
	if mm.isUnitHypercube() {
		weights := make([]float64, mm.NumDesigns)
		sum := 0.0
		for m := 0; m < mm.NumDesigns; m++ {
			w := 1.0
			for a := 0; a < mm.NumAxes; a++ {
				if mm.DesignPositions[m][a] == 0 {
					w *= 1.0 - u[a]
				} else {
					w *= u[a]
				}
			}
			weights[m] = w
			sum += w
		}
		if sum != 0 && math.Abs(sum-1.0) > 1e-12 {
			for i := range weights {
				weights[i] /= sum
			}
		}
		return weights, nil
	}

	// 1-axis font with intermediate masters (piecewise-linear interpolation).
	if mm.NumAxes == 1 {
		type masterPos struct {
			idx int
			pos float64
		}
		ordered := make([]masterPos, mm.NumDesigns)
		for m := 0; m < mm.NumDesigns; m++ {
			ordered[m] = masterPos{idx: m, pos: mm.DesignPositions[m][0]}
		}
		sort.Slice(ordered, func(i, j int) bool {
			return ordered[i].pos < ordered[j].pos
		})
		weights := make([]float64, mm.NumDesigns)
		x := u[0]
		if x <= ordered[0].pos {
			weights[ordered[0].idx] = 1
			return weights, nil
		}
		if x >= ordered[len(ordered)-1].pos {
			weights[ordered[len(ordered)-1].idx] = 1
			return weights, nil
		}
		for i := 0; i < len(ordered)-1; i++ {
			p0, p1 := ordered[i], ordered[i+1]
			if x <= p1.pos {
				span := p1.pos - p0.pos
				if span <= 0 {
					weights[p0.idx] = 1
					return weights, nil
				}
				t := (x - p0.pos) / span
				weights[p0.idx] = 1 - t
				weights[p1.idx] = t
				return weights, nil
			}
		}
		weights[ordered[len(ordered)-1].idx] = 1
		return weights, nil
	}

	// General multi-axis fallback with non-corner masters: exact at master
	// positions, inverse-squared-distance normalized elsewhere.
	weights := make([]float64, mm.NumDesigns)
	sum := 0.0
	for m := 0; m < mm.NumDesigns; m++ {
		dist2 := 0.0
		for a := 0; a < mm.NumAxes; a++ {
			d := u[a] - mm.DesignPositions[m][a]
			dist2 += d * d
		}
		if dist2 <= 1e-18 {
			clear(weights)
			weights[m] = 1
			return weights, nil
		}
		w := 1.0 / dist2
		weights[m] = w
		sum += w
	}
	if sum == 0 || math.IsNaN(sum) || math.IsInf(sum, 0) {
		return nil, errors.New("Multiple Masters inverse-distance weights did not converge")
	}
	for i := range weights {
		weights[i] /= sum
	}
	if err := mm.ValidateWeights(weights); err != nil {
		return nil, err
	}
	return weights, nil
}

// WeightsForDesignCoords maps user-space design coordinates through
// BlendDesignMap into normalized coordinates and returns the resulting
// WeightVector.
func (mm *MultipleMasters) WeightsForDesignCoords(coords []float64) ([]float64, error) {
	if mm == nil || mm.NumDesigns <= 0 {
		return nil, errors.New("font is not a Multiple Masters Type 1 font")
	}
	if mm.NumAxes <= 0 {
		return nil, errors.New("Multiple Masters font has no axes")
	}
	if len(coords) != mm.NumAxes {
		return nil, fmt.Errorf("expected %d design coordinates, got %d", mm.NumAxes, len(coords))
	}
	norm := make([]float64, mm.NumAxes)
	for a, v := range coords {
		if !type1HintFinite(v) {
			return nil, fmt.Errorf("non-finite design coordinate at axis %d", a)
		}
		if a < len(mm.DesignMap) && len(mm.DesignMap[a]) >= 2 {
			norm[a] = evalBlendDesignMap(mm.DesignMap[a], v)
		} else {
			norm[a] = v
		}
	}
	return mm.WeightsForNormalizedCoords(norm)
}

// ValidateWeights checks that weights has NumDesigns finite elements.
func (mm *MultipleMasters) ValidateWeights(weights []float64) error {
	if mm == nil || mm.NumDesigns <= 0 {
		return errors.New("font is not a Multiple Masters Type 1 font")
	}
	if len(weights) != mm.NumDesigns {
		return fmt.Errorf("expected %d master weights, got %d", mm.NumDesigns, len(weights))
	}
	for i, w := range weights {
		if !type1HintFinite(w) {
			return fmt.Errorf("non-finite weight at master %d", i)
		}
	}
	return nil
}

// BlendFont returns a shallow copy of base with FontBBox, FontMatrix, and
// Private dictionary hint parameters blended according to weights.
func (mm *MultipleMasters) BlendFont(base *Font, weights []float64) *Font {
	if base == nil {
		return nil
	}
	if mm == nil || len(weights) != mm.NumDesigns || mm.NumDesigns == 0 {
		return base
	}
	blended := *base
	if mm.HasBlendBBox {
		for i := 0; i < 4; i++ {
			if len(mm.BlendFontBBox[i]) == mm.NumDesigns {
				blended.FontBBox[i] = blendMasterValues(mm.BlendFontBBox[i], weights)
			}
		}
	}
	if mm.HasBlendMatrix {
		for i := 0; i < 6; i++ {
			if len(mm.BlendFontMatrix[i]) == mm.NumDesigns {
				blended.FontMatrix[i] = blendMasterValues(mm.BlendFontMatrix[i], weights)
			}
		}
	}
	if vals := blendMasterArray(mm.BlendBlueValues, weights); len(vals) > 0 {
		blended.BlueValues = vals
	}
	if vals := blendMasterArray(mm.BlendOtherBlues, weights); len(vals) > 0 {
		blended.OtherBlues = vals
	}
	if vals := blendMasterArray(mm.BlendFamilyBlues, weights); len(vals) > 0 {
		blended.FamilyBlues = vals
	}
	if vals := blendMasterArray(mm.BlendFamilyOtherBlues, weights); len(vals) > 0 {
		blended.FamilyOtherBlues = vals
	}
	if vals := blendMasterArray(mm.BlendStdHW, weights); len(vals) > 0 {
		blended.StdHW = vals
	}
	if vals := blendMasterArray(mm.BlendStdVW, weights); len(vals) > 0 {
		blended.StdVW = vals
	}
	if vals := blendMasterArray(mm.BlendStemSnapH, weights); len(vals) > 0 {
		blended.StemSnapH = vals
	}
	if vals := blendMasterArray(mm.BlendStemSnapV, weights); len(vals) > 0 {
		blended.StemSnapV = vals
	}
	if len(mm.BlendBlueScale) == mm.NumDesigns {
		blended.BlueScale = blendMasterValues(mm.BlendBlueScale, weights)
		blended.HasBlueScale = true
	}
	if len(mm.BlendBlueShift) == mm.NumDesigns {
		blended.BlueShift = int(math.Round(blendMasterValues(mm.BlendBlueShift, weights)))
		blended.HasBlueShift = true
	}
	if len(mm.BlendBlueFuzz) == mm.NumDesigns {
		blended.BlueFuzz = int(math.Round(blendMasterValues(mm.BlendBlueFuzz, weights)))
		blended.HasBlueFuzz = true
	}
	if len(mm.BlendForceBold) == mm.NumDesigns {
		blended.ForceBold = blendMasterValues(mm.BlendForceBold, weights) >= 0.5
		blended.HasForceBold = true
	}
	return &blended
}

func (mm *MultipleMasters) isUnitHypercube() bool {
	if len(mm.DesignPositions) != mm.NumDesigns || mm.NumAxes <= 0 {
		return false
	}
	for _, pos := range mm.DesignPositions {
		if len(pos) != mm.NumAxes {
			return false
		}
		for _, v := range pos {
			if v != 0 && v != 1 {
				return false
			}
		}
	}
	return true
}

func evalBlendDesignMap(pts []BlendDesignMapPoint, x float64) float64 {
	if len(pts) == 0 {
		return x
	}
	if x <= pts[0].Design {
		return pts[0].Normalized
	}
	if x >= pts[len(pts)-1].Design {
		return pts[len(pts)-1].Normalized
	}
	for i := 0; i < len(pts)-1; i++ {
		p0, p1 := pts[i], pts[i+1]
		if x <= p1.Design {
			span := p1.Design - p0.Design
			if span == 0 {
				return p0.Normalized
			}
			t := (x - p0.Design) / span
			return p0.Normalized + t*(p1.Normalized-p0.Normalized)
		}
	}
	return pts[len(pts)-1].Normalized
}

func blendMasterValues(masters, weights []float64) float64 {
	sum := 0.0
	for i := 0; i < len(masters) && i < len(weights); i++ {
		sum += masters[i] * weights[i]
	}
	return sum
}

func blendMasterArray(entries [][]float64, weights []float64) []float64 {
	if len(entries) == 0 {
		return nil
	}
	out := make([]float64, len(entries))
	for i, masters := range entries {
		out[i] = blendMasterValues(masters, weights)
	}
	return out
}

// psArrayNode represents a parsed PostScript scalar token or nested array.
type psArrayNode struct {
	isArray  bool
	token    Token
	children []psArrayNode
}

func parsePSArrayValue(tokens []Token, start int, depth int) (psArrayNode, int, bool) {
	remaining := maxType1ArrayElements
	return parsePSArrayValueBounded(tokens, start, depth, &remaining)
}

func parsePSArrayValueBounded(tokens []Token, start int, depth int, remaining *int) (psArrayNode, int, bool) {
	if start >= len(tokens) || depth > maxType1ArrayDepth {
		return psArrayNode{}, start, false
	}
	tok := tokens[start]
	if tok.Type != "Delim" || (tok.Value != "[" && tok.Value != "{") {
		return psArrayNode{}, start, false
	}
	openVal := tok.Value
	closeVal := "]"
	if openVal == "{" {
		closeVal = "}"
	}
	node := psArrayNode{isArray: true}
	i := start + 1
	for i < len(tokens) {
		t := tokens[i]
		if t.Type == "Delim" && t.Value == closeVal {
			return node, i + 1, true
		}
		if *remaining <= 0 {
			return psArrayNode{}, start, false
		}
		*remaining--
		if t.Type == "Delim" && (t.Value == "[" || t.Value == "{") {
			child, next, ok := parsePSArrayValueBounded(tokens, i, depth+1, remaining)
			if !ok {
				return psArrayNode{}, start, false
			}
			node.children = append(node.children, child)
			i = next
			continue
		}
		node.children = append(node.children, psArrayNode{token: t})
		i++
	}
	return psArrayNode{}, start, false
}

func findPSArrayNodeAfterName(tokens []Token, name string) (psArrayNode, bool) {
	remaining := maxType1ArrayElements
	for i := 0; i+1 < len(tokens) && remaining > 0; i++ {
		if tokens[i].Type == "Name" && tokens[i].Value == name {
			if node, _, ok := parsePSArrayValueBounded(tokens, i+1, 0, &remaining); ok {
				return node, true
			}
		}
	}
	return psArrayNode{}, false
}

func psNodeFloat(n psArrayNode) (float64, bool) {
	if n.isArray {
		return 0, false
	}
	if v, err := strconv.ParseFloat(n.token.Value, 64); err == nil && type1HintFinite(v) {
		return v, true
	}
	switch strings.ToLower(n.token.Value) {
	case "true":
		return 1, true
	case "false":
		return 0, true
	}
	return 0, false
}

func psNodeFloatSlice(n psArrayNode) ([]float64, bool) {
	if !n.isArray {
		return nil, false
	}
	out := make([]float64, 0, len(n.children))
	for _, ch := range n.children {
		v, ok := psNodeFloat(ch)
		if !ok {
			return nil, false
		}
		out = append(out, v)
	}
	return out, true
}

func psNodeFloatMatrix(n psArrayNode) ([][]float64, bool) {
	if !n.isArray {
		return nil, false
	}
	out := make([][]float64, 0, len(n.children))
	for _, ch := range n.children {
		row, ok := psNodeFloatSlice(ch)
		if !ok {
			return nil, false
		}
		out = append(out, row)
	}
	return out, true
}

func extractPSBlendDictTokens(tokens []Token) []Token {
	for i := 0; i+1 < len(tokens); i++ {
		if tokens[i].Type != "Name" || tokens[i].Value != "Blend" {
			continue
		}
		// Form 1: /Blend << ... >>
		if tokens[i+1].Type == "DictStart" {
			depth := 1
			for j := i + 2; j < len(tokens); j++ {
				if tokens[j].Type == "DictStart" {
					depth++
				} else if tokens[j].Type == "DictEnd" {
					depth--
					if depth == 0 {
						return tokens[i+2 : j]
					}
				}
			}
			return tokens[i+2:]
		}
		// Form 2: /Blend N dict dup begin ... end
		for j := i + 1; j < len(tokens) && j < i+8; j++ {
			if tokens[j].Type == "Operator" && tokens[j].Value == "begin" {
				depth := 1
				for k := j + 1; k < len(tokens); k++ {
					if tokens[k].Type == "Operator" && tokens[k].Value == "begin" {
						depth++
					} else if tokens[k].Type == "Operator" && tokens[k].Value == "end" {
						depth--
						if depth == 0 {
							return tokens[j+1 : k]
						}
					}
				}
				return tokens[j+1:]
			}
		}
	}
	return nil
}

func parseType1MultipleMastersClear(tokens []Token, font *Font) {
	var mm MultipleMasters
	found := false

	if node, ok := findPSArrayNodeAfterName(tokens, "WeightVector"); ok {
		if weights, ok := psNodeFloatSlice(node); ok && len(weights) > 0 && len(weights) <= maxType1MMDesigns {
			mm.WeightVector = weights
			mm.NumDesigns = len(weights)
			found = true
		}
	}
	if node, ok := findPSArrayNodeAfterName(tokens, "BlendDesignPositions"); ok {
		if positions, ok := psNodeFloatMatrix(node); ok && len(positions) > 0 && len(positions) <= maxType1MMDesigns {
			axes := len(positions[0])
			valid := axes > 0 && axes <= maxType1MMAxes
			for _, p := range positions {
				if len(p) != axes {
					valid = false
					break
				}
			}
			if valid {
				mm.DesignPositions = positions
				mm.NumAxes = axes
				if mm.NumDesigns == 0 {
					mm.NumDesigns = len(positions)
				}
				found = true
			}
		}
	}
	if node, ok := findPSArrayNodeAfterName(tokens, "BlendDesignMap"); ok && node.isArray {
		var maps [][]BlendDesignMapPoint
		valid := len(node.children) > 0 && len(node.children) <= maxType1MMAxes
		for _, axisNode := range node.children {
			if !axisNode.isArray {
				valid = false
				break
			}
			var pts []BlendDesignMapPoint
			for _, pairNode := range axisNode.children {
				pair, ok := psNodeFloatSlice(pairNode)
				if !ok || len(pair) != 2 {
					valid = false
					break
				}
				pts = append(pts, BlendDesignMapPoint{Design: pair[0], Normalized: pair[1]})
			}
			if !valid || len(pts) < 2 {
				valid = false
				break
			}
			maps = append(maps, pts)
		}
		if valid {
			mm.DesignMap = maps
			if mm.NumAxes == 0 {
				mm.NumAxes = len(maps)
			}
			found = true
		}
	}
	if node, ok := findPSArrayNodeAfterName(tokens, "BlendAxisTypes"); ok && node.isArray {
		var types []string
		for _, ch := range node.children {
			if !ch.isArray && ch.token.Type == "Name" {
				types = append(types, ch.token.Value)
			}
		}
		if len(types) > 0 && len(types) <= maxType1MMAxes {
			mm.AxisTypes = types
			if mm.NumAxes == 0 {
				mm.NumAxes = len(types)
			}
		}
	}

	if blendTokens := extractPSBlendDictTokens(tokens); len(blendTokens) > 0 {
		if node, ok := findPSArrayNodeAfterName(blendTokens, "FontBBox"); ok {
			if mat, ok := psNodeFloatMatrix(node); ok && len(mat) == 4 && len(mat[0]) > 0 && len(mat[0]) <= maxType1MMDesigns {
				n := len(mat[0])
				if len(mat[1]) == n && len(mat[2]) == n && len(mat[3]) == n {
					for i := 0; i < 4; i++ {
						mm.BlendFontBBox[i] = mat[i]
					}
					mm.HasBlendBBox = true
					if mm.NumDesigns == 0 {
						mm.NumDesigns = n
					}
					found = true
				}
			}
		}
		if node, ok := findPSArrayNodeAfterName(blendTokens, "FontMatrix"); ok {
			if mat, ok := psNodeFloatMatrix(node); ok && len(mat) == 6 && len(mat[0]) > 0 && len(mat[0]) <= maxType1MMDesigns {
				n := len(mat[0])
				okAll := true
				for i := 1; i < 6; i++ {
					if len(mat[i]) != n {
						okAll = false
						break
					}
				}
				if okAll {
					for i := 0; i < 6; i++ {
						mm.BlendFontMatrix[i] = mat[i]
					}
					mm.HasBlendMatrix = true
					if mm.NumDesigns == 0 {
						mm.NumDesigns = n
					}
					found = true
				}
			}
		}
	}

	if !found || mm.NumDesigns <= 0 {
		return
	}
	if len(mm.WeightVector) == 0 {
		// Default uniform weight vector when BlendDesignPositions/Blend dict
		// are present without an explicit WeightVector.
		mm.WeightVector = make([]float64, mm.NumDesigns)
		mm.WeightVector[0] = 1
	}
	font.MultipleMasters = &mm
}

func parseType1MultipleMastersPrivate(tokens []Token, font *Font) {
	blendTokens := extractPSBlendDictTokens(tokens)
	if len(blendTokens) == 0 {
		return
	}
	mm := font.MultipleMasters
	if mm == nil {
		mm = &MultipleMasters{}
	}

	parseMatrix := func(name string, maxRows int) [][]float64 {
		node, ok := findPSArrayNodeAfterName(blendTokens, name)
		if !ok {
			return nil
		}
		mat, ok := psNodeFloatMatrix(node)
		if !ok || len(mat) == 0 || (maxRows > 0 && len(mat) > maxRows) {
			return nil
		}
		n := len(mat[0])
		if n == 0 || n > maxType1MMDesigns {
			return nil
		}
		if mm.NumDesigns > 0 && n != mm.NumDesigns {
			return nil
		}
		for _, row := range mat {
			if len(row) != n {
				return nil
			}
		}
		if mm.NumDesigns == 0 {
			mm.NumDesigns = n
		}
		return mat
	}
	parseScalar := func(name string) []float64 {
		node, ok := findPSArrayNodeAfterName(blendTokens, name)
		if !ok {
			return nil
		}
		vals, ok := psNodeFloatSlice(node)
		if !ok || len(vals) == 0 || len(vals) > maxType1MMDesigns {
			return nil
		}
		if mm.NumDesigns > 0 && len(vals) != mm.NumDesigns {
			return nil
		}
		if mm.NumDesigns == 0 {
			mm.NumDesigns = len(vals)
		}
		return vals
	}

	mm.BlendBlueValues = parseMatrix("BlueValues", maxType1BlueValues)
	mm.BlendOtherBlues = parseMatrix("OtherBlues", maxType1OtherBlues)
	mm.BlendFamilyBlues = parseMatrix("FamilyBlues", maxType1BlueValues)
	mm.BlendFamilyOtherBlues = parseMatrix("FamilyOtherBlues", maxType1OtherBlues)
	mm.BlendStdHW = parseMatrix("StdHW", maxType1StdStem)
	mm.BlendStdVW = parseMatrix("StdVW", maxType1StdStem)
	mm.BlendStemSnapH = parseMatrix("StemSnapH", maxType1StemSnap)
	mm.BlendStemSnapV = parseMatrix("StemSnapV", maxType1StemSnap)
	mm.BlendBlueScale = parseScalar("BlueScale")
	mm.BlendBlueShift = parseScalar("BlueShift")
	mm.BlendBlueFuzz = parseScalar("BlueFuzz")
	mm.BlendForceBold = parseScalar("ForceBold")

	if mm.NumDesigns > 0 {
		if len(mm.WeightVector) == 0 {
			mm.WeightVector = make([]float64, mm.NumDesigns)
			mm.WeightVector[0] = 1
		}
		font.MultipleMasters = mm
	}
}

func parseType1OtherSubrsCount(tokens []Token) int {
	remaining := maxType1ArrayElements
	for i := 0; i+1 < len(tokens) && remaining > 0; i++ {
		if tokens[i].Type != "Name" || tokens[i].Value != "OtherSubrs" {
			continue
		}
		// Form 1: /OtherSubrs [ {...} {...} ... ]
		if node, _, ok := parsePSArrayValueBounded(tokens, i+1, 0, &remaining); ok {
			return len(node.children)
		}
		// Form 2: /OtherSubrs N array
		if i+2 < len(tokens) && tokens[i+1].Type == "Number" && tokens[i+2].Type == "Operator" && tokens[i+2].Value == "array" {
			if n, err := strconv.Atoi(tokens[i+1].Value); err == nil && n > 0 && n <= 1024 {
				return n
			}
		}
	}
	return 0
}
