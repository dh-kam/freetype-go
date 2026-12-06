package sfnt

import (
	"encoding/binary"
	"fmt"
)

const maxKernPairs = 1 << 20

// KernTable stores horizontal glyph-pair kerning adjustments parsed from a
// TrueType/OpenType 'kern' table (Format 0 subtables).
type KernTable struct {
	pairs map[uint32]int16
}

// Pair returns the horizontal kerning value in FUnits for (leftGID, rightGID).
func (k *KernTable) Pair(leftGID, rightGID int) int32 {
	if k == nil || len(k.pairs) == 0 {
		return 0
	}
	if leftGID < 0 || leftGID > 0xffff || rightGID < 0 || rightGID > 0xffff {
		return 0
	}
	key := uint32(leftGID)<<16 | uint32(rightGID)
	return int32(k.pairs[key])
}

// parseKern parses horizontal Format 0 kerning subtables from an OpenType (version 0)
// or Apple AAT (version 1.0) 'kern' table.
func parseKern(data []byte) (*KernTable, error) {
	if len(data) < 4 {
		return nil, fmt.Errorf("kern table too short")
	}

	version16 := binary.BigEndian.Uint16(data[0:2])
	var (
		nTables uint32
		offset  int
		isApple bool
	)

	if version16 == 0 {
		nTables = uint32(binary.BigEndian.Uint16(data[2:4]))
		offset = 4
	} else if len(data) >= 8 && binary.BigEndian.Uint32(data[0:4]) == 0x00010000 {
		nTables = binary.BigEndian.Uint32(data[4:8])
		offset = 8
		isApple = true
	} else {
		return nil, fmt.Errorf("unsupported kern table version: 0x%04x", version16)
	}

	if nTables == 0 {
		return &KernTable{}, nil
	}

	kt := &KernTable{}
	for t := uint32(0); t < nTables && offset < len(data); t++ {
		var (
			subLenU64  uint64
			headerSize int
			format     uint8
			isHoriz    bool
			isCross    bool
			override   bool
			minimum    bool
			bodyOff    int
		)

		if !isApple {
			if len(data)-offset < 6 {
				break
			}
			headerSize = 6
			subLenU64 = uint64(binary.BigEndian.Uint16(data[offset+2 : offset+4]))
			coverage := binary.BigEndian.Uint16(data[offset+4 : offset+6])
			format = uint8(coverage >> 8)
			isHoriz = coverage&0x0001 != 0
			minimum = coverage&0x0002 != 0
			isCross = coverage&0x0004 != 0
			override = coverage&0x0008 != 0
			bodyOff = offset + 6
		} else {
			if len(data)-offset < 8 {
				break
			}
			headerSize = 8
			subLenU64 = uint64(binary.BigEndian.Uint32(data[offset : offset+4]))
			coverage := binary.BigEndian.Uint16(data[offset+4 : offset+6])
			format = uint8(coverage & 0x00ff)
			isHoriz = coverage&0x8000 == 0 // Apple bit 15 = vertical
			isCross = coverage&0x4000 != 0 // Apple bit 14 = cross-stream
			bodyOff = offset + 8
		}

		remaining := uint64(len(data) - offset)
		var subLen int
		if subLenU64 < uint64(headerSize) || subLenU64 > remaining {
			// Some fonts encode subtable length as truncated uint16 when nTables == 1;
			// clamp only if this is the final subtable.
			if t == nTables-1 && bodyOff <= len(data) {
				subLen = len(data) - offset
			} else {
				break
			}
		} else {
			subLen = int(subLenU64)
		}
		subEnd := offset + subLen

		if format == 0 && isHoriz && !isCross && !minimum && subEnd-bodyOff >= 8 {
			nPairs := int(binary.BigEndian.Uint16(data[bodyOff : bodyOff+2]))
			pairsStart := bodyOff + 8
			maxAvail := (subEnd - pairsStart) / 6
			if nPairs > maxAvail {
				nPairs = maxAvail
			}
			if nPairs > 0 && len(kt.pairs) < maxKernPairs {
				if kt.pairs == nil {
					initCap := nPairs
					if initCap > maxKernPairs {
						initCap = maxKernPairs
					}
					kt.pairs = make(map[uint32]int16, initCap)
				}
				p := pairsStart
				for i := 0; i < nPairs; i++ {
					left := binary.BigEndian.Uint16(data[p : p+2])
					right := binary.BigEndian.Uint16(data[p+2 : p+4])
					val := int16(binary.BigEndian.Uint16(data[p+4 : p+6]))
					p += 6
					if val == 0 && !override {
						continue
					}
					key := uint32(left)<<16 | uint32(right)
					if _, exists := kt.pairs[key]; !exists && len(kt.pairs) >= maxKernPairs {
						break
					}
					if override {
						kt.pairs[key] = val
					} else {
						kt.pairs[key] += val
					}
				}
			}
		}

		offset = subEnd
	}

	return kt, nil
}
