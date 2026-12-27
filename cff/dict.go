package cff

import (
	"fmt"
	"math"
	"strconv"
	"strings"
)

const maxCFFDictOps = 1_000_000

// ParseDict parses a CFF DICT structure.
func ParseDict(data []byte) (map[int][]float64, error) {
	return parseDictWithBudget(data, nil, nil, nil)
}

func parseDict(data []byte, varStore *VariationStore, varCoords []float64) (map[int][]float64, error) {
	return parseDictWithBudget(data, varStore, varCoords, nil)
}

func consumeDictOps(budget *int, n int) error {
	if n <= 0 {
		return nil
	}
	if n > *budget {
		*budget = 0
		return fmt.Errorf("CFF DICT operation budget exceeded")
	}
	*budget -= n
	return nil
}

func parseDictWithBudget(data []byte, varStore *VariationStore, varCoords []float64, opsBudget *int) (map[int][]float64, error) {
	return parseDictWithBudgetAndCache(data, varStore, varCoords, opsBudget, nil)
}

func parseDictWithBudgetAndCache(data []byte, varStore *VariationStore, varCoords []float64, opsBudget *int, blendCache *blendVectorCache) (map[int][]float64, error) {
	if opsBudget == nil {
		budget := maxCFFDictOps
		opsBudget = &budget
	}
	dict := make(map[int][]float64)
	var stack []float64
	vsIndex := 0

	i := 0
	for i < len(data) {
		if err := consumeDictOps(opsBudget, 1); err != nil {
			return nil, err
		}
		b0 := data[i]
		i++

		if b0 <= 25 {
			// Operator
			var op int
			if b0 == 12 {
				if i >= len(data) {
					return nil, fmt.Errorf("missing second byte for operator 12")
				}
				b1 := data[i]
				i++
				op = 12<<8 | int(b1)
			} else {
				op = int(b0)
			}
			if varStore != nil && op == 23 {
				// CFF2 Private DICT blend operator: consumes N and N*K deltas,
				// leaving N blended values on the operand stack.
				if len(stack) < 1 {
					return nil, fmt.Errorf("stack underflow in DICT blend")
				}
				nFloat := stack[len(stack)-1]
				if math.IsNaN(nFloat) || math.IsInf(nFloat, 0) || nFloat <= 0 || nFloat >= float64(math.MaxInt) {
					return nil, fmt.Errorf("invalid operand count in DICT blend")
				}
				n := int(nFloat)
				if float64(n) != nFloat || n <= 0 {
					return nil, fmt.Errorf("invalid operand count in DICT blend")
				}
				stack = stack[:len(stack)-1]
				k, ok := varStore.ActiveRegionCount(vsIndex)
				if !ok {
					return nil, fmt.Errorf("variation store index %d out of range in DICT blend", vsIndex)
				}
				if k <= 0 {
					return nil, fmt.Errorf("invalid zero region count in DICT blend")
				}
				if n > len(stack)/(k+1) {
					return nil, fmt.Errorf("stack underflow in DICT blend")
				}
				if blendCache == nil {
					blendCache = newBlendVectorCache(varStore, varCoords)
				}
				blendVector, err := blendCache.blendVector(vsIndex, func(cost int) error {
					return consumeDictOps(opsBudget, cost)
				})
				if err != nil {
					return nil, err
				}
				if err := consumeDictOps(opsBudget, n*(k+1)); err != nil {
					return nil, err
				}
				baseIdx := len(stack) - n - n*k
				deltasIdx := len(stack) - n*k
				for bi := 0; bi < n; bi++ {
					val := stack[baseIdx+bi]
					for bj := 0; bj < k; bj++ {
						val += stack[deltasIdx+bi*k+bj] * blendVector[bj]
					}
					stack[baseIdx+bi] = val
				}
				stack = stack[:baseIdx+n]
				continue
			}
			if varStore != nil && op == opPrivateVSIndex && len(stack) > 0 {
				v, err := dictUint(stack, 0, "Private DICT vsindex")
				if err != nil {
					return nil, err
				}
				if v > math.MaxInt {
					return nil, fmt.Errorf("Private DICT vsindex out of range")
				}
				vsIndex = int(v)
			}
			dict[op] = append([]float64(nil), stack...)
			stack = stack[:0]
		} else if b0 == 28 {
			// 16-bit integer
			if i+1 >= len(data) {
				return nil, fmt.Errorf("unexpected EOF reading 16-bit int")
			}
			val := int16(uint16(data[i])<<8 | uint16(data[i+1]))
			var err error
			stack, err = pushDictOperand(stack, float64(val))
			if err != nil {
				return nil, err
			}
			i += 2
		} else if b0 == 29 {
			// 32-bit integer
			if i+3 >= len(data) {
				return nil, fmt.Errorf("unexpected EOF reading 32-bit int")
			}
			val := int32(uint32(data[i])<<24 | uint32(data[i+1])<<16 | uint32(data[i+2])<<8 | uint32(data[i+3]))
			var err error
			stack, err = pushDictOperand(stack, float64(val))
			if err != nil {
				return nil, err
			}
			i += 4
		} else if b0 == 30 {
			// Real number (BCD)
			var sb strings.Builder
			done := false
			for !done {
				if i >= len(data) {
					return nil, fmt.Errorf("unexpected EOF reading BCD")
				}
				if err := consumeDictOps(opsBudget, 1); err != nil {
					return nil, err
				}
				b := data[i]
				i++
				for _, nibble := range []byte{b >> 4, b & 0x0f} {
					switch nibble {
					case 0x0, 0x1, 0x2, 0x3, 0x4, 0x5, 0x6, 0x7, 0x8, 0x9:
						sb.WriteByte('0' + nibble)
					case 0xa:
						sb.WriteByte('.')
					case 0xb:
						sb.WriteByte('E')
					case 0xc:
						sb.WriteString("E-")
					case 0xd:
						// Reserved
						return nil, fmt.Errorf("invalid BCD nibble 0xd")
					case 0xe:
						sb.WriteByte('-')
					case 0xf:
						done = true
						break
					}
					if done {
						break
					}
				}
			}
			val, err := strconv.ParseFloat(sb.String(), 64)
			if err != nil {
				return nil, fmt.Errorf("failed to parse BCD float %q: %v", sb.String(), err)
			}
			stack, err = pushDictOperand(stack, val)
			if err != nil {
				return nil, err
			}
		} else if b0 >= 32 && b0 <= 246 {
			var err error
			stack, err = pushDictOperand(stack, float64(int(b0)-139))
			if err != nil {
				return nil, err
			}
		} else if b0 >= 247 && b0 <= 250 {
			if i >= len(data) {
				return nil, fmt.Errorf("unexpected EOF reading short int")
			}
			b1 := data[i]
			i++
			val := (int(b0)-247)*256 + int(b1) + 108
			var err error
			stack, err = pushDictOperand(stack, float64(val))
			if err != nil {
				return nil, err
			}
		} else if b0 >= 251 && b0 <= 254 {
			if i >= len(data) {
				return nil, fmt.Errorf("unexpected EOF reading short int")
			}
			b1 := data[i]
			i++
			val := -(int(b0)-251)*256 - int(b1) - 108
			var err error
			stack, err = pushDictOperand(stack, float64(val))
			if err != nil {
				return nil, err
			}
		} else {
			return nil, fmt.Errorf("invalid DICT byte %d", b0)
		}
	}
	if len(stack) != 0 {
		return nil, fmt.Errorf("unterminated DICT operands")
	}

	return dict, nil
}

func pushDictOperand(stack []float64, v float64) ([]float64, error) {
	if len(stack) >= maxCFF2ArgumentStack {
		return nil, fmt.Errorf("DICT operand stack overflow")
	}
	return append(stack, v), nil
}
