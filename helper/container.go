package helper

import (
	"encoding/binary"
	"errors"
	"fmt"

	"github.com/dh-kam/freetype-go/api"
	"github.com/dh-kam/freetype-go/core"
)

const (
	maxExtractedBytes      = 64 << 20
	maxExtractedResources  = 256
	maxContainerDirEntries = 4096
)

func readBoundedResource(in api.Stream, offset, length uint64, totalExtracted *uint64, count int) ([]byte, error) {
	if count >= maxExtractedResources {
		return nil, errors.New("too many font resources in container")
	}
	streamSize := in.Size()
	if streamSize < 0 || offset > uint64(streamSize) || length > uint64(streamSize)-offset {
		return nil, errors.New("resource data exceeds stream bounds")
	}
	if length > maxExtractedBytes || *totalExtracted > maxExtractedBytes-length {
		return nil, errors.New("extracted font data exceeds size limit")
	}
	data := make([]byte, int(length))
	if length > 0 {
		if _, err := in.ReadAt(data, int64(offset)); err != nil {
			return nil, err
		}
	}
	*totalExtracted += length
	return data, nil
}

// ExtractMacDFONT extracts 'sfnt' resources from a Mac Resource Fork.
func ExtractMacDFONT(in api.Stream) ([]api.Stream, error) {
	if in == nil {
		return nil, errors.New("nil stream")
	}
	streamSize := in.Size()
	if streamSize < 16 {
		return nil, errors.New("stream too small for Mac Resource Fork")
	}
	uSize := uint64(streamSize)

	var header [16]byte
	if _, err := in.ReadAt(header[:], 0); err != nil {
		return nil, err
	}

	dataOffset := uint64(binary.BigEndian.Uint32(header[0:4]))
	mapOffset := uint64(binary.BigEndian.Uint32(header[4:8]))

	if mapOffset > uSize || uSize-mapOffset < 30 {
		return nil, errors.New("invalid map offset")
	}

	var mapHeader [30]byte
	if _, err := in.ReadAt(mapHeader[:], int64(mapOffset)); err != nil {
		return nil, err
	}

	typeListOffset := mapOffset + uint64(binary.BigEndian.Uint16(mapHeader[24:26]))
	if typeListOffset > uSize || uSize-typeListOffset < 2 {
		return nil, errors.New("invalid type list offset")
	}

	var typeListHeader [2]byte
	if _, err := in.ReadAt(typeListHeader[:], int64(typeListOffset)); err != nil {
		return nil, err
	}

	rawTypeCount := binary.BigEndian.Uint16(typeListHeader[:])
	if rawTypeCount == 0xFFFF {
		return nil, errors.New("no 'sfnt' resources found")
	}
	numTypes := int(rawTypeCount) + 1
	if uint64(numTypes)*8 > uSize-(typeListOffset+2) {
		return nil, errors.New("type list exceeds stream bounds")
	}

	var streams []api.Stream
	var totalExtracted uint64
	visitedResOffsets := make(map[uint64]struct{})
	visitedRefLists := make(map[uint64]struct{})
	walkedEntries := 0

	var typeInfo [8]byte
	var refInfo [12]byte
	var lenBytes [4]byte

	for i := 0; i < numTypes; i++ {
		walkedEntries++
		if walkedEntries > maxContainerDirEntries {
			return nil, errors.New("Mac DFONT resource directory entry limit exceeded")
		}
		typeInfoOff := typeListOffset + 2 + uint64(i)*8
		if _, err := in.ReadAt(typeInfo[:], int64(typeInfoOff)); err != nil {
			return nil, err
		}

		if string(typeInfo[0:4]) == "sfnt" {
			numRes := int(binary.BigEndian.Uint16(typeInfo[4:6])) + 1
			refListOffset := typeListOffset + uint64(binary.BigEndian.Uint16(typeInfo[6:8]))
			if refListOffset > uSize || uint64(numRes)*12 > uSize-refListOffset {
				return nil, errors.New("resource reference list exceeds stream bounds")
			}
			if _, seen := visitedRefLists[refListOffset]; seen {
				continue
			}
			visitedRefLists[refListOffset] = struct{}{}

			for j := 0; j < numRes; j++ {
				walkedEntries++
				if walkedEntries > maxContainerDirEntries {
					return nil, errors.New("Mac DFONT resource directory entry limit exceeded")
				}
				refInfoOff := refListOffset + uint64(j)*12
				if _, err := in.ReadAt(refInfo[:], int64(refInfoOff)); err != nil {
					return nil, err
				}

				// The first byte of the 4-byte offset is attributes, so mask it out.
				resDataOffset := dataOffset + uint64(binary.BigEndian.Uint32(refInfo[4:8])&0x00FFFFFF)
				if _, seen := visitedResOffsets[resDataOffset]; seen {
					continue
				}
				visitedResOffsets[resDataOffset] = struct{}{}

				if resDataOffset > uSize || uSize-resDataOffset < 4 {
					return nil, errors.New("resource data offset exceeds stream bounds")
				}

				if _, err := in.ReadAt(lenBytes[:], int64(resDataOffset)); err != nil {
					return nil, err
				}

				resDataLen := uint64(binary.BigEndian.Uint32(lenBytes[:]))
				fontData, err := readBoundedResource(in, resDataOffset+4, resDataLen, &totalExtracted, len(streams))
				if err != nil {
					return nil, err
				}

				streams = append(streams, core.NewMemoryStream(fontData))
			}
		}
	}

	if len(streams) == 0 {
		return nil, errors.New("no 'sfnt' resources found")
	}

	return streams, nil
}

// ExtractWindowsFNT extracts '.fnt' resources from Windows NE and PE files.
func ExtractWindowsFNT(in api.Stream) ([]api.Stream, error) {
	if in == nil {
		return nil, errors.New("nil stream")
	}
	if in.Size() < 64 {
		return nil, errors.New("stream too small for DOS header")
	}

	var mzHeader [64]byte
	if _, err := in.ReadAt(mzHeader[:], 0); err != nil {
		return nil, err
	}

	if mzHeader[0] != 'M' || mzHeader[1] != 'Z' {
		return nil, errors.New("invalid MZ signature")
	}

	e_lfanew := binary.LittleEndian.Uint32(mzHeader[0x3C:0x40])

	if int64(e_lfanew)+4 > in.Size() {
		return nil, errors.New("invalid e_lfanew offset")
	}

	var magic [4]byte
	if _, err := in.ReadAt(magic[:], int64(e_lfanew)); err != nil {
		return nil, err
	}

	if magic[0] == 'N' && magic[1] == 'E' {
		return extractNE(in, e_lfanew)
	} else if magic[0] == 'P' && magic[1] == 'E' && magic[2] == 0 && magic[3] == 0 {
		return extractPE(in, e_lfanew)
	}

	return nil, errors.New("unsupported executable format")
}

func extractNE(in api.Stream, neOffset uint32) ([]api.Stream, error) {
	streamSize := in.Size()
	if streamSize < 0 {
		return nil, errors.New("invalid stream size")
	}
	uSize := uint64(streamSize)
	if uint64(neOffset) > uSize || uSize-uint64(neOffset) < 64 {
		return nil, errors.New("NE header exceeds stream bounds")
	}

	var neHeader [64]byte
	if _, err := in.ReadAt(neHeader[:], int64(neOffset)); err != nil {
		return nil, err
	}

	rsOffset := binary.LittleEndian.Uint16(neHeader[0x24:0x26])
	rsBase := uint64(neOffset) + uint64(rsOffset)
	if rsBase > uSize || uSize-rsBase < 2 {
		return nil, errors.New("NE resource table offset exceeds stream bounds")
	}

	var shiftBytes [2]byte
	if _, err := in.ReadAt(shiftBytes[:], int64(rsBase)); err != nil {
		return nil, err
	}
	alignShift := binary.LittleEndian.Uint16(shiftBytes[:])
	if alignShift > 31 {
		return nil, errors.New("invalid NE resource alignment shift")
	}

	currOffset := rsBase + 2
	var streams []api.Stream
	var totalExtracted uint64
	walkedEntries := 0

	var typeIDBytes [2]byte
	var typeInfo [8]byte
	var resInfo [12]byte

	for {
		walkedEntries++
		if walkedEntries > maxContainerDirEntries {
			return nil, errors.New("NE resource directory entry limit exceeded")
		}
		if currOffset > uSize || uSize-currOffset < 2 {
			return nil, errors.New("NE resource table truncated")
		}
		if _, err := in.ReadAt(typeIDBytes[:], int64(currOffset)); err != nil {
			return nil, err
		}
		typeID := binary.LittleEndian.Uint16(typeIDBytes[:])
		if typeID == 0 {
			break // End of resource table
		}
		if uSize-currOffset < 8 {
			return nil, errors.New("NE resource type entry truncated")
		}

		if _, err := in.ReadAt(typeInfo[:], int64(currOffset)); err != nil {
			return nil, err
		}

		resCount := binary.LittleEndian.Uint16(typeInfo[2:4])
		currOffset += 8
		if uint64(resCount)*12 > uSize-currOffset {
			return nil, errors.New("NE resource entries exceed stream bounds")
		}

		// Check if it's RT_FONT (type 8, but integer types have 0x8000 set in NE)
		// Or RT_FONTDIR (type 7)
		isFont := typeID == 0x8008 || typeID == 0x0008 || typeID == 0x8007 || typeID == 0x0007

		for i := 0; i < int(resCount); i++ {
			walkedEntries++
			if walkedEntries > maxContainerDirEntries {
				return nil, errors.New("NE resource directory entry limit exceeded")
			}
			if _, err := in.ReadAt(resInfo[:], int64(currOffset)); err != nil {
				return nil, err
			}
			currOffset += 12

			if isFont {
				dataOffset := uint64(binary.LittleEndian.Uint16(resInfo[0:2])) << alignShift
				dataLen := uint64(binary.LittleEndian.Uint16(resInfo[2:4])) << alignShift

				fontData, err := readBoundedResource(in, dataOffset, dataLen, &totalExtracted, len(streams))
				if err != nil {
					return nil, err
				}
				streams = append(streams, core.NewMemoryStream(fontData))
			}
		}
	}

	if len(streams) == 0 {
		return nil, errors.New("no RT_FONT resources found in NE")
	}

	return streams, nil
}

type section struct {
	VirtualAddress   uint32
	VirtualSize      uint32
	SizeOfRawData    uint32
	PointerToRawData uint32
}

func extractPE(in api.Stream, peOffset uint32) ([]api.Stream, error) {
	streamSize := in.Size()
	if streamSize < 0 {
		return nil, errors.New("invalid stream size")
	}
	uSize := uint64(streamSize)
	if uint64(peOffset) > uSize || uSize-uint64(peOffset) < 24 {
		return nil, errors.New("PE header exceeds stream bounds")
	}

	coffHeader := make([]byte, 20)
	if _, err := in.ReadAt(coffHeader, int64(uint64(peOffset)+4)); err != nil {
		return nil, err
	}

	numSections := binary.LittleEndian.Uint16(coffHeader[2:4])
	optHeaderSize := binary.LittleEndian.Uint16(coffHeader[16:18])

	optHeaderOffset := uint64(peOffset) + 24
	if optHeaderOffset > uSize || uint64(optHeaderSize) > uSize-optHeaderOffset {
		return nil, errors.New("PE optional header exceeds stream bounds")
	}
	if optHeaderSize < 2 {
		return nil, errors.New("PE optional header too small")
	}

	optHeader := make([]byte, optHeaderSize)
	if _, err := in.ReadAt(optHeader, int64(optHeaderOffset)); err != nil {
		return nil, err
	}

	magic := binary.LittleEndian.Uint16(optHeader[0:2])
	var numRvaAndSizes uint32
	var dirOffset int

	if magic == 0x10B { // PE32
		if len(optHeader) < 96 {
			return nil, errors.New("PE32 optional header too small")
		}
		numRvaAndSizes = binary.LittleEndian.Uint32(optHeader[92:96])
		dirOffset = 96
	} else if magic == 0x20B { // PE32+
		if len(optHeader) < 112 {
			return nil, errors.New("PE32+ optional header too small")
		}
		numRvaAndSizes = binary.LittleEndian.Uint32(optHeader[108:112])
		dirOffset = 112
	} else {
		return nil, errors.New("unsupported PE optional header magic")
	}

	if numRvaAndSizes < 3 {
		return nil, errors.New("no resource directory in PE")
	}
	if len(optHeader) < dirOffset+20 {
		return nil, errors.New("PE optional header too small for resource directory")
	}

	resDirRVA := binary.LittleEndian.Uint32(optHeader[dirOffset+16 : dirOffset+20])
	if resDirRVA == 0 {
		return nil, errors.New("resource directory RVA is 0")
	}

	sectionHeadersOffset := optHeaderOffset + uint64(optHeaderSize)
	if sectionHeadersOffset > uSize || uint64(numSections)*40 > uSize-sectionHeadersOffset {
		return nil, errors.New("PE section headers exceed stream bounds")
	}
	sections := make([]section, numSections)

	for i := 0; i < int(numSections); i++ {
		secHdr := make([]byte, 40)
		if _, err := in.ReadAt(secHdr, int64(sectionHeadersOffset+uint64(i)*40)); err != nil {
			return nil, err
		}
		sections[i] = section{
			VirtualSize:      binary.LittleEndian.Uint32(secHdr[8:12]),
			VirtualAddress:   binary.LittleEndian.Uint32(secHdr[12:16]),
			SizeOfRawData:    binary.LittleEndian.Uint32(secHdr[16:20]),
			PointerToRawData: binary.LittleEndian.Uint32(secHdr[20:24]),
		}
	}

	rvaToOffset := func(rva uint32) (uint64, error) {
		rva64 := uint64(rva)
		for _, sec := range sections {
			vSize := uint64(sec.VirtualSize)
			if vSize == 0 {
				vSize = uint64(sec.SizeOfRawData)
			}
			secVA := uint64(sec.VirtualAddress)
			if rva64 >= secVA && rva64 < secVA+vSize {
				delta := rva64 - secVA
				if delta < uint64(sec.SizeOfRawData) {
					return uint64(sec.PointerToRawData) + delta, nil
				}
				return 0, fmt.Errorf("RVA points to uninitialized data: %x", rva)
			}
		}
		return 0, fmt.Errorf("RVA not found in sections: %x", rva)
	}

	resDirOffset, err := rvaToOffset(resDirRVA)
	if err != nil {
		return nil, err
	}
	if resDirOffset > uSize || uSize-resDirOffset < 16 {
		return nil, errors.New("PE resource directory exceeds stream bounds")
	}

	var streams []api.Stream
	var totalExtracted uint64
	rootTable := make([]byte, 16)
	if _, err := in.ReadAt(rootTable, int64(resDirOffset)); err != nil {
		return nil, err
	}
	numNamed := int(binary.LittleEndian.Uint16(rootTable[12:14]))
	numID := int(binary.LittleEndian.Uint16(rootTable[14:16]))
	rootEntries := numNamed + numID
	if uint64(rootEntries)*8 > uSize-(resDirOffset+16) {
		return nil, errors.New("PE root resource entries exceed stream bounds")
	}

	visitedTypeDirs := map[uint64]struct{}{resDirOffset: {}}
	visitedLangDirs := map[uint64]struct{}{resDirOffset: {}}
	visitedDataEntries := make(map[uint64]struct{})
	walkedEntries := 0

	for i := 0; i < rootEntries; i++ {
		walkedEntries++
		if walkedEntries > maxContainerDirEntries {
			return nil, errors.New("PE resource directory entry limit exceeded")
		}
		entry := make([]byte, 8)
		if _, err := in.ReadAt(entry, int64(resDirOffset+16+uint64(i)*8)); err != nil {
			return nil, err
		}

		nameOrID := binary.LittleEndian.Uint32(entry[0:4])
		offsetToData := binary.LittleEndian.Uint32(entry[4:8])

		// RT_FONT is 8, RT_FONTDIR is 7
		if nameOrID == 8 || nameOrID == 7 {
			if offsetToData&0x80000000 == 0 {
				continue
			}

			typeDirOffset := resDirOffset + uint64(offsetToData&0x7FFFFFFF)
			if _, seen := visitedTypeDirs[typeDirOffset]; seen {
				continue
			}
			visitedTypeDirs[typeDirOffset] = struct{}{}
			if typeDirOffset > uSize || uSize-typeDirOffset < 16 {
				return nil, errors.New("PE type resource directory exceeds stream bounds")
			}

			typeTable := make([]byte, 16)
			if _, err := in.ReadAt(typeTable, int64(typeDirOffset)); err != nil {
				return nil, err
			}
			numTypeNamed := int(binary.LittleEndian.Uint16(typeTable[12:14]))
			numTypeID := int(binary.LittleEndian.Uint16(typeTable[14:16]))
			typeEntries := numTypeNamed + numTypeID
			if uint64(typeEntries)*8 > uSize-(typeDirOffset+16) {
				return nil, errors.New("PE type resource entries exceed stream bounds")
			}

			for j := 0; j < typeEntries; j++ {
				walkedEntries++
				if walkedEntries > maxContainerDirEntries {
					return nil, errors.New("PE resource directory entry limit exceeded")
				}
				typeEntry := make([]byte, 8)
				if _, err := in.ReadAt(typeEntry, int64(typeDirOffset+16+uint64(j)*8)); err != nil {
					return nil, err
				}

				typeOffset := binary.LittleEndian.Uint32(typeEntry[4:8])
				if typeOffset&0x80000000 == 0 {
					continue
				}

				langDirOffset := resDirOffset + uint64(typeOffset&0x7FFFFFFF)
				if langDirOffset == typeDirOffset {
					continue
				}
				if _, seen := visitedLangDirs[langDirOffset]; seen {
					continue
				}
				visitedLangDirs[langDirOffset] = struct{}{}
				if langDirOffset > uSize || uSize-langDirOffset < 16 {
					return nil, errors.New("PE language resource directory exceeds stream bounds")
				}

				langTable := make([]byte, 16)
				if _, err := in.ReadAt(langTable, int64(langDirOffset)); err != nil {
					return nil, err
				}
				numLangNamed := int(binary.LittleEndian.Uint16(langTable[12:14]))
				numLangID := int(binary.LittleEndian.Uint16(langTable[14:16]))
				langEntries := numLangNamed + numLangID
				if uint64(langEntries)*8 > uSize-(langDirOffset+16) {
					return nil, errors.New("PE language resource entries exceed stream bounds")
				}

				for k := 0; k < langEntries; k++ {
					walkedEntries++
					if walkedEntries > maxContainerDirEntries {
						return nil, errors.New("PE resource directory entry limit exceeded")
					}
					langEntry := make([]byte, 8)
					if _, err := in.ReadAt(langEntry, int64(langDirOffset+16+uint64(k)*8)); err != nil {
						return nil, err
					}

					dataEntryOffset := binary.LittleEndian.Uint32(langEntry[4:8])
					if dataEntryOffset&0x80000000 != 0 {
						continue
					}

					actualDataEntryOffset := resDirOffset + uint64(dataEntryOffset)
					if _, seen := visitedDataEntries[actualDataEntryOffset]; seen {
						continue
					}
					visitedDataEntries[actualDataEntryOffset] = struct{}{}
					if actualDataEntryOffset > uSize || uSize-actualDataEntryOffset < 16 {
						return nil, errors.New("PE resource data entry exceeds stream bounds")
					}

					dataEntry := make([]byte, 16)
					if _, err := in.ReadAt(dataEntry, int64(actualDataEntryOffset)); err != nil {
						return nil, err
					}

					dataRVA := binary.LittleEndian.Uint32(dataEntry[0:4])
					dataSize := uint64(binary.LittleEndian.Uint32(dataEntry[4:8]))

					dataFileOffset, err := rvaToOffset(dataRVA)
					if err != nil {
						return nil, err
					}

					fontData, err := readBoundedResource(in, dataFileOffset, dataSize, &totalExtracted, len(streams))
					if err != nil {
						return nil, err
					}

					streams = append(streams, core.NewMemoryStream(fontData))
				}
			}
		}
	}

	if len(streams) == 0 {
		return nil, errors.New("no RT_FONT resources found in PE")
	}

	return streams, nil
}
