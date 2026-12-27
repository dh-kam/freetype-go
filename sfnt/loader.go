package sfnt

import (
	"errors"
	"fmt"
	"sync"

	"github.com/dh-kam/freetype-go/api"
	"github.com/dh-kam/freetype-go/cff"
	"github.com/dh-kam/freetype-go/color"
	"github.com/dh-kam/freetype-go/core"
	"github.com/dh-kam/freetype-go/layout"
	"github.com/dh-kam/freetype-go/truetype"
	"github.com/dh-kam/freetype-go/var"
)

const (
	tagTTCF = 0x74746366
	tagTrue = 0x74727565 // 'true' (Apple TrueType)
	tagTyp1 = 0x74797031 // 'typ1' (Apple Type 1 in SFNT)
	tagLoca = 0x6c6f6361
	tagGlyf = 0x676c7966

	maxRetainedGlyphBuf     = 16384
	maxRetainedFlagBuf      = 4096
	maxLoadedMetricsEntries = 4096
)

const (
	outlineTagHasScanMode = 0x04
	outlineTagTouchX      = 0x08
	outlineTagTouchY      = 0x10
	outlineTagTouchBoth   = outlineTagTouchX | outlineTagTouchY
	outlineTagScanMode    = 0xE0

	// outlineHighPrecision matches FreeType's FT_OUTLINE_HIGH_PRECISION flag
	// (set by ttgload.c / cffgload.c when y_ppem < 24).
	outlineHighPrecision = 0x100
)

// loader implements api.Driver for SFNT formats.
type loader struct {
	sys api.FreetypeSystem
}

func NewLoader(sys api.FreetypeSystem) api.Driver {
	return &loader{sys: sys}
}

// LoadFaceIndex loads a face from an SFNT stream or collection.
// Non-collection fonts only support faceIndex 0.
func LoadFaceIndex(sys api.FreetypeSystem, stream api.Stream, faceIndex int) (api.Face, error) {
	return (&loader{sys: sys}).LoadFaceIndex(stream, faceIndex)
}

// NumFaces returns the number of faces in an SFNT stream or collection.
func NumFaces(stream api.Stream) (int, error) {
	return sfntFaceCount(stream)
}

func (l *loader) Handles(stream api.Stream) bool {
	if stream == nil || stream.Size() < 4 {
		return false
	}
	var buf [4]byte
	n, err := stream.ReadAt(buf[:], 0)
	if err != nil || n < 4 {
		return false
	}
	magic := uint32(buf[0])<<24 | uint32(buf[1])<<16 | uint32(buf[2])<<8 | uint32(buf[3])
	return magic == 0x00010000 || magic == 0x4F54544F || magic == tagTTCF || magic == tagTrue || magic == tagTyp1
}

func (l *loader) LoadFace(stream api.Stream) (api.Face, error) {
	return l.LoadFaceIndex(stream, 0)
}

func (l *loader) LoadFaceIndex(stream api.Stream, faceIndex int) (api.Face, error) {
	directoryOffset, err := sfntDirectoryOffset(stream, faceIndex)
	if err != nil {
		return nil, err
	}

	f := &Face{
		stream:          stream,
		directoryOffset: directoryOffset,
		tables:          make(map[uint32]Table),
		sys:             l.sys,
		xPPEM:           24,
		yPPEM:           24,
		xScale:          1 << 16,
		yScale:          1 << 16,
		pointSize:       24,
	}

	if err := f.parseDirectory(); err != nil {
		return nil, fmt.Errorf("failed to parse SFNT directory: %v", err)
	}

	// Parse 'head' table
	headStream, err := f.GetTable("head")
	if err != nil {
		return nil, fmt.Errorf("required 'head' table not found: %v", err)
	}
	f.head, err = parseHead(headStream)
	if err != nil {
		return nil, fmt.Errorf("failed to parse 'head' table: %v", err)
	}

	// Parse 'maxp' table
	maxpStream, err := f.GetTable("maxp")
	if err != nil {
		return nil, fmt.Errorf("required 'maxp' table not found: %v", err)
	}
	f.maxp, err = parseMaxp(maxpStream)
	if err != nil {
		return nil, fmt.Errorf("failed to parse 'maxp' table: %v", err)
	}

	// Optional tables for hinting
	if s, err := f.GetTable("fpgm"); err == nil {
		f.fpgm, _ = parseFpgm(s)
	}
	if s, err := f.GetTable("prep"); err == nil {
		f.prep, _ = parsePrep(s)
	}
	if s, err := f.GetTable("cvt "); err == nil {
		f.cvt, _ = parseCvt(s)
	}

	// Variation tables are needed before CVT scaling/prep so cvar deltas and
	// VM variation state are visible during size setup. Only parse companion
	// variation tables when a valid fvar table is present.
	var fvar *ftvar.FvarTable
	if s, err := f.GetTable("fvar"); err == nil {
		fvar, _ = ftvar.ParseFvar(s)
	}
	if fvar != nil {
		var gvar *ftvar.GvarTable
		var hvar *ftvar.HVARTable
		var vvar *ftvar.VVARTable
		var avar *ftvar.AvarTable
		var cvar *ftvar.CvarTable
		var mvar *ftvar.MVARTable

		if s, err := f.GetTable("gvar"); err == nil {
			if parsed, err := ftvar.ParseGvar(s); err == nil && parsed.AxisCount == len(fvar.Axes) {
				gvar = parsed
			}
		}
		if s, err := f.GetTable("HVAR"); err == nil {
			hvar, _ = ftvar.ParseHVAR(s)
		}
		if s, err := f.GetTable("VVAR"); err == nil {
			vvar, _ = ftvar.ParseVVAR(s)
		}
		if s, err := f.GetTable("avar"); err == nil {
			avar, _ = ftvar.ParseAvar(s)
		}
		if s, err := f.GetTable("cvar"); err == nil {
			cvar, _ = ftvar.ParseCvar(s, len(fvar.Axes))
		}
		if s, err := f.GetTable("MVAR"); err == nil {
			mvar, _ = ftvar.ParseMVAR(s)
		}

		f.varEngine = ftvar.NewVariationEngine(fvar, gvar, hvar, vvar)
		f.varEngine.SetAvar(avar)
		f.varEngine.SetCvar(cvar)
		f.varEngine.SetMVAR(mvar)
	}

	f.funcs = make(map[int32][]byte)
	f.instrs = make(map[int32][]byte)
	f.recomputeSizeMetrics()

	if err := f.scaleCVT(); err != nil {
		return nil, fmt.Errorf("failed to apply CVT variations: %w", err)
	}

	// Run fpgm once at load time to populate functions/instructions, releasing
	// the fpgm VM before runPrep allocates its own VM.
	if len(f.fpgm) > 0 {
		func() {
			vm := f.getVM()
			defer vm.Free()
			copyIntoVMcvt(vm, f.scaledCVT)
			vm.Code = f.fpgm
			vm.IP = 0
			vm.Functions = f.funcs
			vm.Instructions = f.instrs
			f.fpgmErr = vm.Run()
			if f.fpgmErr == nil {
				copy(f.scaledCVT, vm.CVT[:len(f.scaledCVT)])
			}
		}()
	}

	// Run prep
	if len(f.prep) > 0 {
		_ = f.runPrep()
	}

	// Parse 'CFF ' table if present
	if cffStream, err := f.GetTable("CFF "); err == nil {
		f.cff, err = cff.ParseCFF(cffStream, 0)
		if err != nil {
			return nil, fmt.Errorf("failed to parse 'CFF ' table: %v", err)
		}
	} else if cff2Stream, err := f.GetTable("CFF2"); err == nil {
		f.cff, err = cff.ParseCFF(cff2Stream, 0)
		if err != nil {
			return nil, fmt.Errorf("failed to parse 'CFF2' table: %v", err)
		}
		f.syncCFFVariationCoordinates()
	}

	f.glyphSlot = &GlyphSlot{}
	f.initGlyphCache()

	// Parse 'hhea' and 'hmtx' tables
	if hheaStream, err := f.GetTable("hhea"); err == nil {
		if hhea, err := parseHhea(hheaStream); err == nil {
			f.hhea = hhea
			f.baseHhea = hhea
			f.hasBaseHhea = true
			if hmtxStream, err := f.GetTable("hmtx"); err == nil {
				if hmtx, err := parseHmtx(hmtxStream, f.GetNumGlyphs(), int(f.hhea.NumberOfHMetrics)); err == nil {
					f.hmtx = hmtx
				}
			}
		}
	}

	// Parse 'cmap' table
	if cmapStream, err := f.GetTable("cmap"); err == nil {
		if cmap, err := parseCMap(cmapStream); err == nil {
			f.cmap = cmap
		}
	}

	// Parse 'GDEF' table before GSUB/GPOS so lookup flags can use glyph classes
	// and mark filtering data.
	if gdefStream, err := f.GetTable("GDEF"); err == nil {
		if data, err := readStreamView(gdefStream); err == nil {
			f.gdef, _ = layout.ParseGDEF(data)
		}
	}

	// Parse 'GSUB' table
	if gsubStream, err := f.GetTable("GSUB"); err == nil {
		if data, err := readStreamView(gsubStream); err == nil {
			f.gsub, _ = layout.ParseGSUB(data)
			if f.gsub != nil {
				f.gsub.GDEF = f.gdef
			}
		}
	}

	// Parse 'GPOS' table
	if gposStream, err := f.GetTable("GPOS"); err == nil {
		if data, err := readStreamView(gposStream); err == nil {
			f.gpos, _ = layout.ParseGPOS(data)
			if f.gpos != nil {
				f.gpos.GDEF = f.gdef
			}
		}
	}

	// Parse legacy TrueType 'kern' table (used when GPOS has no active 'kern' feature)
	if kernStream, err := f.GetTable("kern"); err == nil {
		if data, err := readStreamView(kernStream); err == nil {
			f.kern, _ = parseKern(data)
		}
	}

	// Parse 'OS/2' table
	if s, err := f.GetTable("OS/2"); err == nil {
		if os2, err := parseOS2(s); err == nil {
			f.os2 = os2
			f.baseOS2 = os2
			f.hasBaseOS2 = true
		}
	}

	// Parse 'post' table
	if s, err := f.GetTable("post"); err == nil {
		if post, err := parsePost(s); err == nil {
			f.post = post
			f.basePost = post
			f.hasBasePost = true
		}
	}

	// Parse 'vhea' and 'vmtx' tables
	if vheaStream, err := f.GetTable("vhea"); err == nil {
		f.vhea, err = parseVhea(vheaStream)
		if err == nil {
			f.baseVhea = f.vhea
			f.hasBaseVhea = true
			if vmtxStream, err := f.GetTable("vmtx"); err == nil {
				f.vmtx, err = parseVmtx(vmtxStream, f.GetNumGlyphs(), int(f.vhea.NumOfLongVerMetrics))
			}
		}
	}

	// Parse 'VORG' table
	if s, err := f.GetTable("VORG"); err == nil {
		if vorg, err := parseVORG(s); err == nil {
			f.vorg = vorg
			f.hasVORG = true
		}
	}

	if s, err := f.GetTable("gasp"); err == nil {
		f.gasp, _ = parseGasp(s)
	}
	if s, err := f.GetTable("VDMX"); err == nil {
		f.vdmx, _ = parseVDMX(s)
	}
	if s, err := f.GetTable("hdmx"); err == nil {
		f.hdmx, _ = parseHdmx(s, f.GetNumGlyphs())
	}
	if s, err := f.GetTable("LTSH"); err == nil {
		f.ltsh, _ = parseLTSH(s)
	}
	if s, err := f.GetTable("STAT"); err == nil {
		f.stat, _ = parseSTAT(s)
	}

	if s, err := f.GetTable("sbix"); err == nil {
		if sbix, err := parseSbix(s); err == nil {
			f.sbix = &sbix
		}
	}
	if s, err := f.GetTable("CBLC"); err == nil {
		if cblc, err := parseCBLC(s); err == nil {
			f.cblc = &cblc
		}
	} else if s, err := f.GetTable("EBLC"); err == nil {
		if eblc, err := parseCBLC(s); err == nil {
			f.cblc = &eblc
		}
	}
	if s, err := f.GetTable("CBDT"); err == nil {
		if cbdt, err := parseCBDT(s); err == nil {
			f.cbdt = &cbdt
		}
	} else if s, err := f.GetTable("EBDT"); err == nil {
		if ebdt, err := parseCBDT(s); err == nil {
			f.cbdt = &ebdt
		}
	}

	f.applyMVARMetricDeltas()

	// Parse 'COLR' and 'CPAL' tables
	if s, err := f.GetTable("COLR"); err == nil {
		f.colr, _ = color.ParseCOLR(s)
	}
	if s, err := f.GetTable("CPAL"); err == nil {
		f.cpal, _ = color.ParseCPAL(s)
	}

	return f, nil
}

func sfntFaceCount(stream api.Stream) (int, error) {
	if stream == nil {
		return 0, errors.New("nil stream")
	}
	if stream.Size() < 4 {
		return 0, errors.New("stream too short for SFNT signature")
	}
	magic, err := readUint32(stream, 0)
	if err != nil {
		return 0, err
	}
	if magic != tagTTCF {
		return 1, nil
	}
	if stream.Size() < 16 {
		return 0, errors.New("TTC header too short")
	}
	version, err := readUint32(stream, 4)
	if err != nil {
		return 0, err
	}
	if version != 0x00010000 && version != 0x00020000 {
		return 0, fmt.Errorf("unsupported TTC version 0x%08x", version)
	}
	numFonts, err := readUint32(stream, 8)
	if err != nil {
		return 0, err
	}
	if numFonts == 0 {
		return 0, errors.New("TTC collection has no fonts")
	}
	if uint64(numFonts) > uint64(int(^uint(0)>>1)) {
		return 0, errors.New("TTC collection has too many fonts")
	}
	if uint64(12)+uint64(numFonts)*4 > uint64(stream.Size()) {
		return 0, errors.New("TTC offset table too short")
	}
	return int(numFonts), nil
}

func sfntDirectoryOffset(stream api.Stream, faceIndex int) (int64, error) {
	if stream == nil {
		return 0, errors.New("nil stream")
	}
	if faceIndex < 0 {
		return 0, errors.New("negative face index")
	}
	magic, err := readUint32(stream, 0)
	if err != nil {
		return 0, err
	}
	if magic != tagTTCF {
		if faceIndex != 0 {
			return 0, errors.New("face index out of range")
		}
		return 0, nil
	}

	numFaces, err := sfntFaceCount(stream)
	if err != nil {
		return 0, err
	}
	if faceIndex >= numFaces {
		return 0, errors.New("face index out of range")
	}
	faceOffset, err := readUint32(stream, 12+int64(faceIndex)*4)
	if err != nil {
		return 0, err
	}
	if uint64(faceOffset)+12 > uint64(stream.Size()) {
		return 0, errors.New("TTC face offset out of bounds")
	}
	return int64(faceOffset), nil
}

// Face implements api.Face for SFNT fonts.
type Face struct {
	mu                sync.Mutex
	stream            api.Stream
	directoryOffset   int64
	tables            map[uint32]Table
	head              HeadTable
	maxp              MaxpTable
	hhea              HheaTable
	baseHhea          HheaTable
	hasBaseHhea       bool
	hmtx              HmtxTable
	os2               OS2Table
	baseOS2           OS2Table
	hasBaseOS2        bool
	post              PostTable
	basePost          PostTable
	hasBasePost       bool
	vhea              VheaTable
	baseVhea          VheaTable
	hasBaseVhea       bool
	vmtx              VmtxTable
	vorg              VORGTable
	hasVORG           bool
	gasp              GaspTable
	hdmx              HdmxTable
	vdmx              VDMXTable
	ltsh              LTSHTable
	stat              STATTable
	colr              *color.COLR
	cpal              *color.CPAL
	cmap              CMap
	gdef              *layout.GDEF
	gsub              *layout.GSUB
	gpos              *layout.GPOS
	kern              *KernTable
	fpgm              []byte
	prep              []byte
	cvt               []int32
	scaledCVT         []int32
	funcs             map[int32][]byte
	instrs            map[int32][]byte
	prepGS            truetype.GraphicsState
	prepStorage       []int32
	prepTwilight      truetype.Zone
	prepRenderMode    api.RenderMode
	prepReady         bool
	hasPrepGS         bool
	fpgmErr           error
	prepErr           error
	sys               api.FreetypeSystem
	glyphRenderer     api.GlyphRenderer
	cff               *cff.CFF
	glyphSlot         *GlyphSlot
	glyphSlotEntry    *cachedGlyphEntry
	xPPEM             int
	yPPEM             int
	xScale            int32
	yScale            int32
	xScale266         int32
	yScale266         int32
	pointSize         int32
	varEngine         *ftvar.VariationEngine
	sbix              *SbixTable
	cblc              *CBLCTable
	cbdt              *CBDTTable
	loadedMetrics     map[int]glyphMetrics26Dot6
	latinBluesReady   bool
	latinBlues        []latinBlueZoneFU
	latinStdHWFU      int32
	latinMaxHWFU      int32
	latinHasMaxHW     bool
	arabicBluesDone   bool
	arabicBlues       []latinBlueZoneFU
	arabicStdHWFU     int32
	arabicMaxHWFU     int32
	cyrillicBluesDone bool
	cyrillicBlues     []latinBlueZoneFU
	cyrillicStdHWFU   int32
	cyrillicMaxHWFU   int32
	greekBluesDone    bool
	greekBlues        []latinBlueZoneFU
	greekStdHWFU      int32
	greekMaxHWFU      int32
	hebrewBluesDone   bool
	hebrewBlues       []latinBlueZoneFU
	hebrewStdHWFU     int32
	hebrewMaxHWFU     int32
	afStylesReady     bool
	afGlyphStyles     []uint8
	locaBuf           [8]byte
	hdrBuf            [10]byte
	simpleBuf         []byte
	flagBuf           []byte
	glyphCacheState
}

// UsesCFFOutlines reports whether this SFNT face renders glyph outlines from CFF/CFF2 data.
func (f *Face) UsesCFFOutlines() bool {
	return f != nil && f.cff != nil
}

// SetGlyphRenderer installs a polymorphic api.GlyphRenderer strategy on this face,
// overriding any renderer configured on the parent FreetypeSystem. Pass nil to
// fall back to the system renderer or default FreeType pipeline.
func (f *Face) SetGlyphRenderer(r api.GlyphRenderer) {
	if f == nil {
		return
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	f.glyphRenderer = r
	f.loadedMetrics = nil
	f.bumpSizeGenLocked()
}

// GlyphRenderer returns the active polymorphic api.GlyphRenderer for this face
// (face override first, then FreetypeSystem provider, or nil for default FreeType).
func (f *Face) GlyphRenderer() api.GlyphRenderer {
	if f == nil {
		return nil
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.activeGlyphRendererLocked()
}

func (f *Face) activeGlyphRendererLocked() api.GlyphRenderer {
	if f.glyphRenderer != nil {
		return f.glyphRenderer
	}
	return api.GetGlyphRenderer(f.sys)
}

type GlyphSlot struct {
	outline        *core.Outline
	inlineOutline  core.Outline
	bitmap         api.Bitmap
	image          *api.Image
	metrics        glyphMetrics26Dot6
	hasMetrics     bool
	slotMetrics    api.GlyphMetrics
	hasSlotMetrics bool
}

func (gs *GlyphSlot) GetOutline() api.Outline {
	if gs.outline == nil {
		return nil
	}
	return gs.outline
}

func (gs *GlyphSlot) SetOutline(outline api.Outline) {
	if o, ok := outline.(*core.Outline); ok {
		gs.outline = o
	}
}

func (gs *GlyphSlot) GetBitmap() api.Bitmap {
	return gs.bitmap
}

func (gs *GlyphSlot) GetImage() *api.Image {
	return gs.image
}

func (gs *GlyphSlot) GetMetrics() (api.GlyphMetrics, bool) {
	if gs == nil || !gs.hasSlotMetrics {
		return api.GlyphMetrics{}, false
	}
	return gs.slotMetrics, true
}

func (f *Face) parseDirectory() error {
	// Read offset table (12 bytes)
	base := f.directoryOffset
	if base < 0 || f.stream.Size() < base+12 {
		return errors.New("stream too short for SFNT offset table")
	}

	numTables, err := readUint16(f.stream, base+4)
	if err != nil {
		return err
	}

	// Read table directory
	offset := base + 12
	for i := 0; i < int(numTables); i++ {
		if f.stream.Size() < offset+16 {
			return errors.New("stream too short for table directory")
		}

		tag, err := readUint32(f.stream, offset)
		if err != nil {
			return err
		}
		checksum, err := readUint32(f.stream, offset+4)
		if err != nil {
			return err
		}
		tableOffset, err := readUint32(f.stream, offset+8)
		if err != nil {
			return err
		}
		length, err := readUint32(f.stream, offset+12)
		if err != nil {
			return err
		}

		f.tables[tag] = Table{
			Tag:      tag,
			Checksum: checksum,
			Offset:   tableOffset,
			Length:   length,
		}
		offset += 16
	}

	return nil
}

func (f *Face) GetTable(tagStr string) (api.Stream, error) {
	tag := stringToTag(tagStr)
	table, ok := f.tables[tag]
	if !ok {
		return nil, fmt.Errorf("table %s not found", tagStr)
	}
	streamSize := f.stream.Size()
	if streamSize < 0 || int64(table.Offset) > streamSize || int64(table.Length) > streamSize-int64(table.Offset) {
		return nil, fmt.Errorf("table %s range [%d,%d) exceeds stream size %d", tagStr, table.Offset, uint64(table.Offset)+uint64(table.Length), streamSize)
	}

	return &tableStream{
		base:   f.stream,
		offset: int64(table.Offset),
		length: int64(table.Length),
	}, nil
}

func (f *Face) GetNumGlyphs() int {
	if f.cff != nil {
		return int(f.cff.CharStringsIndex.Count)
	}
	return int(f.maxp.NumGlyphs)
}

func (f *Face) GetUnitsPerEm() uint16 {
	return f.head.UnitsPerEm
}

func (f *Face) GetGlyphName(glyphIndex int) (string, bool) {
	if f == nil || glyphIndex < 0 || glyphIndex >= f.GetNumGlyphs() {
		return "", false
	}
	if f.cff != nil {
		return f.cff.GlyphName(glyphIndex)
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.post.GlyphName(glyphIndex)
}

func (f *Face) tableRange(tag uint32) (int64, int64, error) {
	table, ok := f.tables[tag]
	if !ok {
		return 0, 0, fmt.Errorf("table %s not found", tagToString(tag))
	}
	streamSize := f.stream.Size()
	if streamSize < 0 || int64(table.Offset) > streamSize || int64(table.Length) > streamSize-int64(table.Offset) {
		return 0, 0, fmt.Errorf("table %s range [%d,%d) exceeds stream size %d", tagToString(tag), table.Offset, uint64(table.Offset)+uint64(table.Length), streamSize)
	}
	return int64(table.Offset), int64(table.Length), nil
}

func (f *Face) SetPixelSizes(width, height int) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if width < 0 || height < 0 {
		return errors.New("pixel size must be non-negative")
	}
	if width == 0 {
		width = height
	}
	if height == 0 {
		height = width
	}
	if width <= 0 || height <= 0 {
		return errors.New("pixel size must be positive")
	}
	if width >= 1<<25 || height >= 1<<25 {
		return errors.New("pixel size too large")
	}

	f.xPPEM = width
	f.yPPEM = height
	f.recomputeSizeMetrics()
	f.loadedMetrics = nil
	f.bumpSizeGenLocked()
	f.syncCFFVariationCoordinates()
	f.prepReady = false
	if err := f.scaleCVT(); err != nil {
		return fmt.Errorf("failed to apply CVT variations: %w", err)
	}
	if err := f.runPrep(); err != nil {
		return fmt.Errorf("failed to run prep program: %w", err)
	}
	return nil
}

func (f *Face) GetGlyphIndex(char rune) (int, error) {
	if f.cmap == nil {
		return 0, errors.New("no cmap table found")
	}
	return int(f.cmap.Lookup(char)), nil
}

// GetGlyphVariationIndex resolves a Unicode Variation Sequence (base rune and
// variation selector) using the face's cmap format 14 subtable.
func (f *Face) GetGlyphVariationIndex(r, vs rune) (int, bool) {
	if f == nil || f.cmap == nil {
		return 0, false
	}
	vc, ok := f.cmap.(CMapVariation)
	if !ok {
		return 0, false
	}
	gid, _, found := vc.LookupVariation(r, vs)
	if !found {
		return 0, false
	}
	return int(gid), true
}

func (f *Face) GetGlyphMetrics(glyphIndex int) (advance int32, lsb int32, err error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.getGlyphMetricsLocked(glyphIndex)
}

func (f *Face) getGlyphMetricsLocked(glyphIndex int) (advance int32, lsb int32, err error) {
	if glyphIndex < 0 || glyphIndex >= f.GetNumGlyphs() {
		return 0, 0, fmt.Errorf("glyph index %d out of range", glyphIndex)
	}
	f.syncSystemGenerationsLocked()
	if metrics, ok := f.loadedMetrics[glyphIndex]; ok {
		return metrics.advance, metrics.lsb, nil
	}
	advance, lsb, err = f.getGlyphMetricsFUnits(glyphIndex)
	if err != nil {
		return 0, 0, err
	}
	return f.scaleFUnitsX(advance), f.scaleFUnitsX(lsb), nil
}

func (f *Face) getGlyphMetricsFUnits(glyphIndex int) (advance int32, lsb int32, err error) {
	if glyphIndex < 0 || glyphIndex >= f.GetNumGlyphs() {
		return 0, 0, fmt.Errorf("glyph index %d out of range", glyphIndex)
	}
	var active activeGlyphSet
	var componentCount int
	if metricsGlyphIndex, ok := f.compositeMetricsGlyphIndex(glyphIndex, &active, 0, &componentCount); ok {
		glyphIndex = metricsGlyphIndex
	}
	return f.getGlyphMetricsFUnitsDirect(glyphIndex)
}

func (f *Face) getGlyphMetricsFUnitsDirect(glyphIndex int) (advance int32, lsb int32, err error) {
	if glyphIndex < 0 || glyphIndex >= f.GetNumGlyphs() {
		return 0, 0, fmt.Errorf("glyph index %d out of range", glyphIndex)
	}

	numHMetrics := int(f.hhea.NumberOfHMetrics)
	if numHMetrics == 0 {
		return 0, 0, errors.New("no horizontal metrics found")
	}
	if len(f.hmtx.HMetrics) == 0 {
		return 0, 0, errors.New("hmtx table not found")
	}
	if numHMetrics > len(f.hmtx.HMetrics) {
		return 0, 0, fmt.Errorf("hmtx table has %d long metrics, hhea requires %d", len(f.hmtx.HMetrics), numHMetrics)
	}

	if glyphIndex < numHMetrics {
		advance = int32(f.hmtx.HMetrics[glyphIndex].AdvanceWidth)
		lsb = int32(f.hmtx.HMetrics[glyphIndex].LeftSideBearing)
	} else {
		advance = int32(f.hmtx.HMetrics[numHMetrics-1].AdvanceWidth)
		lsbIndex := glyphIndex - numHMetrics
		if lsbIndex < len(f.hmtx.LeftSideBearings) {
			lsb = int32(f.hmtx.LeftSideBearings[lsbIndex])
		} else {
			lsb = 0
		}
	}

	if f.varEngine != nil {
		advance += f.varEngine.GetAdvanceDelta(glyphIndex)
		lsb += f.varEngine.GetLSBDelta(glyphIndex)
	}

	return advance, lsb, nil
}

// ShapedPosition holds separate advance and placement offsets in 26.6 fixed-point pixels.
type ShapedPosition struct {
	XAdvance       int32
	YAdvance       int32
	XPlacement     int32
	YPlacement     int32
	GPOSXAdvance   int32
	GPOSYAdvance   int32
	XAdvanceFU     int32
	YAdvanceFU     int32
	GPOSXAdvanceFU int32
	XPlacementFU   int32
	YPlacementFU   int32
}

func (f *Face) Shape(text string) ([]int, []api.Vector) {
	glyphs, detailed := f.ShapeDetailed(text)
	positions := make([]api.Vector, len(detailed))
	for i, p := range detailed {
		positions[i] = api.Vector{
			X: p.XAdvance + p.XPlacement,
			Y: p.YAdvance + p.YPlacement,
		}
	}
	return glyphs, positions
}

// ShapeDetailed shapes horizontal text (including UAX #9 BiDi/RTL, Arabic
// joining, and Hebrew mark reordering via DirAuto) using default-on OpenType
// GSUB/GPOS features and returns separate glyph advances and placement offsets
// in 26.6 fixed-point pixels in visual left-to-right order.
func (f *Face) ShapeDetailed(text string) ([]int, []ShapedPosition) {
	return f.ShapeWithOptions(text, ShapeOptions{Direction: layout.DirAuto})
}

func (f *Face) GetGlyphSlot() api.GlyphSlot {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.glyphSlotEntry != nil {
		return cloneCachedEntryToSlot(f.glyphSlotEntry)
	}
	return cloneGlyphSlot(f.glyphSlot)
}

func (f *Face) GetColorLayers(glyphIndex int) ([]color.Layer, error) {
	return f.GetColorLayersForPalette(glyphIndex, 0)
}

func (f *Face) GetColorLayersForPalette(glyphIndex int, paletteIndex int) ([]color.Layer, error) {
	if f == nil || f.colr == nil {
		return nil, nil
	}
	if glyphIndex < 0 || glyphIndex > 0xffff {
		return nil, errors.New("invalid glyph index")
	}
	record, ok := f.colr.BaseGlyphRecords[uint16(glyphIndex)]
	if !ok {
		return nil, nil
	}

	end := int(record.FirstLayerIndex) + int(record.NumLayers)
	if end > len(f.colr.LayerRecords) {
		return nil, errors.New("invalid layer index in COLR table")
	}

	layers := make([]color.Layer, int(record.NumLayers))
	for i := 0; i < int(record.NumLayers); i++ {
		lr := f.colr.LayerRecords[int(record.FirstLayerIndex)+i]
		layerColor := color.RGBA{R: 0, G: 0, B: 0, A: 255}
		if lr.PaletteIndex != 0xffff && f.cpal != nil {
			if c, ok := f.cpal.Color(paletteIndex, lr.PaletteIndex); ok {
				layerColor = c
			}
		}
		layers[i] = color.Layer{
			GlyphID:      lr.GlyphID,
			Color:        layerColor,
			PaletteIndex: lr.PaletteIndex,
		}
	}
	return layers, nil
}

var _ api.Driver = (*loader)(nil)
var _ api.Face = (*Face)(nil)
var _ api.GlyphSlotMetricsProvider = (*GlyphSlot)(nil)
