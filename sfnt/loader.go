package sfnt

import (
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"math"
	"sort"
	"sync"

	"github.com/dh-kam/freetype-go/api"
	"github.com/dh-kam/freetype-go/autofit"
	"github.com/dh-kam/freetype-go/cff"
	"github.com/dh-kam/freetype-go/color"
	"github.com/dh-kam/freetype-go/core"
	"github.com/dh-kam/freetype-go/layout"
	ftmath "github.com/dh-kam/freetype-go/math"
	"github.com/dh-kam/freetype-go/raster"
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

func (f *Face) getVM() *truetype.ExecutionEnv {
	vm := truetype.NewContext(f.sys)

	maxT := int(f.maxp.MaxTwilightPoints)
	maxS := int(f.maxp.MaxStorage)
	maxStk := int(f.maxp.MaxStackElements)

	if maxT < 16 {
		maxT = 16
	}
	if maxS < 64 {
		maxS = 64
	}
	if maxStk < 64 {
		maxStk = 64
	}

	vm.Prepare(maxT, maxS, maxStk, f.ttMetricsPPEM(), f.pointSize)
	f.configureVM(vm, api.LoadDefault)
	return vm
}

func (f *Face) ttMetricsPPEM() int {
	if f.xPPEM > f.yPPEM {
		return f.xPPEM
	}
	return f.yPPEM
}

func (f *Face) ttMetricsScale266() int32 {
	if f.xPPEM > f.yPPEM {
		return f.xScale266
	}
	return f.yScale266
}

func (f *Face) ttMetricsRatios() (xRatio, yRatio int32) {
	if f.xPPEM <= 0 || f.yPPEM <= 0 || f.xPPEM == f.yPPEM {
		return 1 << 16, 1 << 16
	}
	if f.xPPEM > f.yPPEM {
		return 1 << 16, ftmath.DivFix(int32(f.yPPEM), int32(f.xPPEM))
	}
	return ftmath.DivFix(int32(f.xPPEM), int32(f.yPPEM)), 1 << 16
}

func (f *Face) configureVM(vm *truetype.ExecutionEnv, loadFlags int) {
	if vm == nil {
		return
	}
	vm.PPEM = f.ttMetricsPPEM()
	vm.XPPEM = f.xPPEM
	vm.YPPEM = f.yPPEM
	vm.UnitsPerEm = f.GetUnitsPerEm()
	vm.XScale = f.xScale
	vm.YScale = f.yScale
	vm.XRatio, vm.YRatio = f.ttMetricsRatios()
	vm.TTMetricsScale = f.ttMetricsScale266()
	vm.InterpreterVersion = 40
	vm.Variation = f.varEngine != nil
	vm.RenderMode = renderModeForLoadFlags(loadFlags)
	vm.Grayscale = vm.RenderMode != api.RenderModeNone && vm.RenderMode != api.RenderModeMono
}

func (l *loader) Handles(stream api.Stream) bool {
	if stream.Size() < 4 {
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
	// VM variation state are visible during size setup.
	var fvar *ftvar.FvarTable
	var gvar *ftvar.GvarTable
	var hvar *ftvar.HVARTable
	var vvar *ftvar.VVARTable
	var avar *ftvar.AvarTable
	var cvar *ftvar.CvarTable
	var mvar *ftvar.MVARTable

	if s, err := f.GetTable("fvar"); err == nil {
		fvar, _ = ftvar.ParseFvar(s)
	}
	if s, err := f.GetTable("gvar"); err == nil {
		gvar, _ = ftvar.ParseGvar(s)
	}
	if s, err := f.GetTable("HVAR"); err == nil {
		hvar, _ = ftvar.ParseHVAR(s)
	}
	if s, err := f.GetTable("VVAR"); err == nil {
		vvar, _ = ftvar.ParseVVAR(s)
	}
	if fvar != nil {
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

	vm := f.getVM()
	defer vm.Free()

	if err := f.scaleCVT(); err != nil {
		return nil, fmt.Errorf("failed to apply CVT variations: %w", err)
	}
	copyIntoVMcvt(vm, f.scaledCVT)

	// Run fpgm once at load time to populate functions/instructions
	if len(f.fpgm) > 0 {
		vm.Code = f.fpgm
		vm.IP = 0
		vm.Functions = f.funcs
		vm.Instructions = f.instrs
		f.fpgmErr = vm.Run()
		if f.fpgmErr == nil {
			copy(f.scaledCVT, vm.CVT[:len(f.scaledCVT)])
		}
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

func (f *Face) recomputeSizeMetrics() {
	f.pointSize = int32(f.yPPEM)
	f.xScale = f.computeScale(f.xPPEM)
	f.yScale = f.computeScale(f.yPPEM)
	f.xScale266 = f.computeScale266(f.xPPEM)
	f.yScale266 = f.computeScale266(f.yPPEM)
}

func (f *Face) computeScale(ppem int) int32 {
	unitsPerEm := f.GetUnitsPerEm()
	if unitsPerEm == 0 || ppem <= 0 {
		return 1 << 16
	}
	return ftmath.DivFix(int32(ppem), int32(unitsPerEm))
}

func (f *Face) computeScale266(ppem int) int32 {
	unitsPerEm := f.GetUnitsPerEm()
	if unitsPerEm == 0 || ppem <= 0 {
		return 0
	}
	return ftmath.DivFix(int32(ppem<<6), int32(unitsPerEm))
}

func (f *Face) scaleCVT() error {
	if len(f.cvt) == 0 {
		f.scaledCVT = nil
		return nil
	}
	cvt := make([]int32, len(f.cvt))
	copy(cvt, f.cvt)
	if f.varEngine != nil {
		if err := f.varEngine.ApplyCVTDeltas(cvt); err != nil {
			return err
		}
	}
	f.scaledCVT = make([]int32, len(f.cvt))
	cvtScale266 := f.ttMetricsScale266()
	cvtScale := cvtScale266 >> 6
	for i, v := range cvt {
		if cvtScale266 != 0 {
			f.scaledCVT[i] = ftmath.MulFix(v<<6, cvtScale)
		} else {
			f.scaledCVT[i] = f.scaleFUnitsY(v)
		}
	}
	return nil
}

func copyIntoVMcvt(vm *truetype.ExecutionEnv, src []int32) {
	if cap(vm.CVT) < len(src) {
		vm.CVT = make([]int32, len(src))
	} else {
		vm.CVT = vm.CVT[:len(src)]
	}
	copy(vm.CVT, src)
}

func cloneTwilightZone(src truetype.Zone) truetype.Zone {
	var dst truetype.Zone
	if len(src.Points) > 0 {
		dst.Points = append([]api.Vector(nil), src.Points...)
	}
	if len(src.OriginalPoints) > 0 {
		dst.OriginalPoints = append([]api.Vector(nil), src.OriginalPoints...)
	}
	if len(src.TouchedX) > 0 {
		dst.TouchedX = append([]bool(nil), src.TouchedX...)
	}
	if len(src.TouchedY) > 0 {
		dst.TouchedY = append([]bool(nil), src.TouchedY...)
	}
	if len(src.Tags) > 0 {
		dst.Tags = append([]byte(nil), src.Tags...)
	}
	return dst
}

func copyIntoTwilightZone(dst *truetype.Zone, src truetype.Zone) {
	if dst == nil {
		return
	}
	if len(src.Points) > 0 {
		copy(dst.Points, src.Points)
	}
	if len(src.OriginalPoints) > 0 {
		copy(dst.OriginalPoints, src.OriginalPoints)
	}
	if len(src.TouchedX) > 0 {
		copy(dst.TouchedX, src.TouchedX)
	}
	if len(src.TouchedY) > 0 {
		copy(dst.TouchedY, src.TouchedY)
	}
	if len(src.Tags) > 0 {
		copy(dst.Tags, src.Tags)
	}
}

func (f *Face) runPrep() error {
	return f.runPrepForLoadFlags(api.LoadDefault)
}

func (f *Face) runPrepForLoadFlags(loadFlags int) error {
	f.hasPrepGS = false
	f.prepStorage = nil
	f.prepTwilight = truetype.Zone{}
	f.prepErr = nil
	f.prepRenderMode = renderModeForLoadFlags(loadFlags)
	f.prepReady = true
	if len(f.prep) == 0 {
		return nil
	}
	if f.funcs == nil {
		f.funcs = make(map[int32][]byte)
	}
	if f.instrs == nil {
		f.instrs = make(map[int32][]byte)
	}

	vm := f.getVM()
	defer vm.Free()
	f.configureVM(vm, loadFlags)

	vm.Code = f.prep
	vm.IP = 0
	vm.Functions = f.funcs
	vm.Instructions = f.instrs
	vm.DisallowFunctionDefs = true
	copyIntoVMcvt(vm, f.scaledCVT)
	if err := vm.Run(); err != nil {
		f.prepErr = err
		return err
	}
	copy(f.scaledCVT, vm.CVT[:len(f.scaledCVT)])
	f.prepGS = *vm.GS
	// Vectors and loop count are never inherited from prep into glyph programs.
	f.prepGS.ProjVector = api.Vector{X: 0x4000, Y: 0}
	f.prepGS.FreeVector = f.prepGS.ProjVector
	f.prepGS.DualVector = f.prepGS.ProjVector
	f.prepGS.Loop = 1
	if len(vm.Storage) > 0 {
		f.prepStorage = append([]int32(nil), vm.Storage...)
	}
	f.prepTwilight = cloneTwilightZone(vm.Zones[0])
	f.hasPrepGS = true
	return nil
}

func (f *Face) ensurePrepForLoadFlags(loadFlags int) error {
	if len(f.prep) == 0 && len(f.cvt) == 0 {
		return nil
	}
	mode := renderModeForLoadFlags(loadFlags)
	if f.prepReady && f.prepRenderMode == mode {
		return f.prepErr
	}
	if err := f.scaleCVT(); err != nil {
		return err
	}
	return f.runPrepForLoadFlags(loadFlags)
}

func (f *Face) scaleFUnitsX(v int32) int32 {
	if f.xScale266 != 0 {
		return ftmath.MulFix(v, f.xScale266)
	}
	return scaleTTFUnits(v, f.xPPEM, f.GetUnitsPerEm())
}

func (f *Face) scaleFUnitsY(v int32) int32 {
	if f.yScale266 != 0 {
		return ftmath.MulFix(v, f.yScale266)
	}
	return scaleTTFUnits(v, f.yPPEM, f.GetUnitsPerEm())
}

func (f *Face) scaleFUnitsXForLoadFlags(v int32, loadFlags int) int32 {
	if loadFlags&api.LoadNoScale != 0 {
		return v << 6
	}
	return f.scaleFUnitsX(v)
}

func (f *Face) scaleFUnitsYForLoadFlags(v int32, loadFlags int) int32 {
	if loadFlags&api.LoadNoScale != 0 {
		return v << 6
	}
	return f.scaleFUnitsY(v)
}

func (f *Face) scale26Dot6X(v int32) int32 {
	return ftmath.MulFix(v, f.xScale)
}

func (f *Face) scale26Dot6Y(v int32) int32 {
	return ftmath.MulFix(v, f.yScale)
}

func (f *Face) scale26Dot6XForLoadFlags(v int32, loadFlags int) int32 {
	if loadFlags&api.LoadNoScale != 0 {
		return v
	}
	return f.scale26Dot6X(v)
}

func (f *Face) scale26Dot6YForLoadFlags(v int32, loadFlags int) int32 {
	if loadFlags&api.LoadNoScale != 0 {
		return v
	}
	return f.scale26Dot6Y(v)
}

func shouldHintGlyph(loadFlags int) bool {
	return loadFlags&(api.LoadNoHinting|api.LoadNoScale) == 0
}

func shouldGridFitSlotMetrics(loadFlags int) bool {
	return shouldHintGlyph(loadFlags)
}

func useMinimalSubpixelHinting(loadFlags int) bool {
	mode := renderModeForLoadFlags(loadFlags)
	return shouldHintGlyph(loadFlags) && mode != api.RenderModeNone && mode != api.RenderModeMono
}

func (f *Face) scaleOutline(outline *core.Outline) {
	if outline == nil {
		return
	}
	unitsPerEm := f.GetUnitsPerEm()
	xPPEM := f.xPPEM
	yPPEM := f.yPPEM
	xScale266 := f.xScale266
	if xScale266 == 0 && unitsPerEm > 0 && xPPEM > 0 {
		xScale266 = ftmath.DivFix(int32(xPPEM<<6), int32(unitsPerEm))
	}
	yScale266 := f.yScale266
	if yScale266 == 0 && unitsPerEm > 0 && yPPEM > 0 {
		yScale266 = ftmath.DivFix(int32(yPPEM<<6), int32(unitsPerEm))
	}
	pts := outline.Points
	for i := range pts {
		px := pts[i].X
		if xScale266 != 0 {
			if px&63 == 0 {
				pts[i].X = ftmath.MulFix(px>>6, xScale266)
			} else {
				pts[i].X = scaleFractionalTTOutlineCoord(px, xPPEM, unitsPerEm)
			}
		}
		py := pts[i].Y
		if yScale266 != 0 {
			if py&63 == 0 {
				pts[i].Y = ftmath.MulFix(py>>6, yScale266)
			} else {
				pts[i].Y = scaleFractionalTTOutlineCoord(py, yPPEM, unitsPerEm)
			}
		}
	}
}

func (f *Face) scaleTTOutlineCoordX(v int32) int32 {
	return scaleTTOutlineCoord(v, f.xPPEM, f.GetUnitsPerEm())
}

func (f *Face) scaleTTOutlineCoordY(v int32) int32 {
	return scaleTTOutlineCoord(v, f.yPPEM, f.GetUnitsPerEm())
}

func scaleTTOutlineCoord(v int32, ppem int, unitsPerEm uint16) int32 {
	if unitsPerEm == 0 || ppem <= 0 {
		return v
	}
	// FreeType's TrueType loader scales integer design-unit outline points with
	// size->metrics.[xy]_scale, i.e. a 16.16 scale for 26.6 pixel output.
	if v%64 == 0 {
		return scaleTTFUnits(v>>6, ppem, unitsPerEm)
	}
	return scaleFractionalTTOutlineCoord(v, ppem, unitsPerEm)
}

func scaleTTFUnits(v int32, ppem int, unitsPerEm uint16) int32 {
	if unitsPerEm == 0 || ppem <= 0 {
		return v << 6
	}
	return ftmath.MulFix(v, ftmath.DivFix(int32(ppem<<6), int32(unitsPerEm)))
}

func scaleFractionalTTOutlineCoord(v int32, ppem int, unitsPerEm uint16) int32 {
	num := int64(v) * int64(ppem)
	den := int64(unitsPerEm)
	if num >= 0 {
		return int32((num + den/2) / den)
	}
	return -int32((-num + den/2) / den)
}

func (f *Face) scaleCFFOutline(outline *core.Outline) {
	if outline == nil {
		return
	}
	// OpenType CFF glyph coordinates are already in the SFNT design space.
	// FreeType scales them with head.unitsPerEm; applying the CFF FontMatrix
	// here double-scales fonts whose Top DICT matrix is 1/unitsPerEm.
	unitsPerEm := f.GetUnitsPerEm()
	xScale := f.computeCFFSizeScale(f.xPPEM)
	yScale := f.computeCFFSizeScale(f.yPPEM)
	for i := range outline.Points {
		px := outline.Points[i].X
		py := outline.Points[i].Y
		if px&63 != 0 && unitsPerEm > 0 && f.xPPEM > 0 {
			outline.Points[i].X = scaleFractionalTTOutlineCoord(px, f.xPPEM, unitsPerEm)
		} else {
			outline.Points[i].X = ftmath.MulFix(cffDesignUnit(px), xScale)
		}
		if py&63 != 0 && unitsPerEm > 0 && f.yPPEM > 0 {
			outline.Points[i].Y = scaleFractionalTTOutlineCoord(py, f.yPPEM, unitsPerEm)
		} else {
			outline.Points[i].Y = ftmath.MulFix(cffDesignUnit(py), yScale)
		}
	}
}

func (f *Face) computeCFFSizeScale(ppem int) int32 {
	unitsPerEm := f.GetUnitsPerEm()
	if unitsPerEm == 0 || ppem <= 0 {
		return 1 << 16
	}
	return ftmath.DivFix(int32(ppem)<<6, int32(unitsPerEm))
}

func cffDesignUnit(v int32) int32 {
	return v / 64
}

func copyTTOrusPoints(outline *core.Outline) []api.Vector {
	if outline == nil || len(outline.Points) == 0 {
		return nil
	}
	points := make([]api.Vector, len(outline.Points))
	for i, p := range outline.Points {
		points[i] = api.Vector{X: p.X >> 6, Y: p.Y >> 6}
	}
	return points
}

func cloneVectors(points []api.Vector) []api.Vector {
	if len(points) == 0 {
		return nil
	}
	return append([]api.Vector(nil), points...)
}

func (f *Face) runGlyphProgram(outline *core.Outline, instructions []byte, loadFlags int, unscaledOriginalPoints []api.Vector, isComposite bool) error {
	if outline == nil || len(instructions) == 0 {
		return nil
	}
	if f.hasPrepGS && (f.prepGS.InstructControl&0x01) != 0 {
		return nil
	}

	points := make([]api.Vector, len(outline.Points))
	copy(points, outline.Points)
	originalPoints := make([]api.Vector, len(outline.Points))
	if len(points) >= 4 && !useMinimalSubpixelHinting(loadFlags) {
		pp1 := len(points) - 4
		pp2 := len(points) - 3
		pp3 := len(points) - 2
		pp4 := len(points) - 1
		if origin := roundToPixel26Dot6(points[pp1].X) - points[pp1].X; origin != 0 {
			for i := range points {
				points[i].X += origin
			}
		}
		copy(originalPoints, points)
		points[pp2].X = roundToPixel26Dot6(points[pp2].X)
		points[pp3].Y = roundToPixel26Dot6(points[pp3].Y)
		points[pp4].Y = roundToPixel26Dot6(points[pp4].Y)
	} else {
		copy(originalPoints, points)
	}

	vm := f.getVM()
	defer vm.Free()
	if f.hasPrepGS {
		if f.prepGS.InstructControl&0x02 == 0 {
			*vm.GS = f.prepGS
		} else {
			vm.GS.InstructControl = f.prepGS.InstructControl
		}
	}
	f.configureVM(vm, loadFlags)
	vm.IsComposite = isComposite
	vm.GS.BackwardCompatibility = vm.InterpreterVersion >= 40 && useMinimalSubpixelHinting(loadFlags) && (vm.GS.InstructControl&0x04 == 0)
	// Per TrueType spec and FreeType TT_Run_Context, vectors and loop count always reset at glyph start.
	vm.GS.ProjVector = api.Vector{X: 0x4000, Y: 0}
	vm.GS.FreeVector = vm.GS.ProjVector
	vm.GS.DualVector = vm.GS.ProjVector
	vm.GS.Loop = 1

	vm.Functions = f.funcs
	vm.Instructions = f.instrs
	vm.DisallowFunctionDefs = true
	copyIntoVMcvt(vm, f.scaledCVT)
	if len(f.prepStorage) > 0 {
		copy(vm.Storage, f.prepStorage)
	}
	copyIntoTwilightZone(&vm.Zones[0], f.prepTwilight)
	tags := append([]byte{}, outline.Tags...)
	if isComposite {
		for i := range tags {
			tags[i] &^= outlineTagTouchBoth
		}
	}
	vm.Zones[1] = truetype.Zone{
		Points:                 points,
		OriginalPoints:         originalPoints,
		UnscaledOriginalPoints: nil,
		TouchedX:               make([]bool, len(outline.Points)),
		TouchedY:               make([]bool, len(outline.Points)),
		Contours:               outline.Contours,
		Tags:                   tags,
	}
	if len(unscaledOriginalPoints) == len(outline.Points) {
		vm.Zones[1].UnscaledOriginalPoints = cloneVectors(unscaledOriginalPoints)
	}

	vm.Code = instructions
	vm.IP = 0
	vm.ZP0 = 1
	vm.ZP1 = 1
	vm.ZP2 = 1
	vm.RP0 = 0
	vm.RP1 = 0
	vm.RP2 = 0

	if err := vm.Run(); err != nil {
		return err
	}

	applyScanModeTag(vm.Zones[1].Tags[:clampRealPointCount(realPointCount(outline), outline)], vm.GS.ScanControl, vm.GS.ScanType)
	copy(outline.Points, points)
	if len(vm.Zones[1].Tags) == len(outline.Tags) {
		copy(outline.Tags, vm.Zones[1].Tags)
	}
	return nil
}

func roundOutlinePhantomPoints(points []api.Vector) {
	n := len(points)
	if n < 4 {
		return
	}
	pp1 := n - 4
	pp2 := n - 3
	pp3 := n - 2
	pp4 := n - 1
	if origin := roundToPixel26Dot6(points[pp1].X) - points[pp1].X; origin != 0 {
		for i := range points {
			points[i].X += origin
		}
	}
	points[pp2].X = roundToPixel26Dot6(points[pp2].X)
	points[pp3].Y = roundToPixel26Dot6(points[pp3].Y)
	points[pp4].Y = roundToPixel26Dot6(points[pp4].Y)
}

func applyScanModeTag(tags []byte, scanControl bool, scanType int32) {
	if len(tags) == 0 || !scanControl {
		return
	}
	tags[0] &^= outlineTagHasScanMode | outlineTagScanMode
	tags[0] |= outlineTagHasScanMode | byte(scanType&7)<<5
}

// SetVariationNormalizedCoordinates sets normalized variation coordinates in [-1, 1].
func (f *Face) SetVariationNormalizedCoordinates(coords []float32) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.varEngine == nil {
		return errors.New("font has no variation axes")
	}
	f.varEngine.SetNormalizedCoordinates(coords)
	f.loadedMetrics = nil
	f.bumpSizeGenLocked()
	return f.refreshVariationDependentState()
}

// SetVariationDesignCoordinates sets design-space variation coordinates.
func (f *Face) SetVariationDesignCoordinates(coords []ftvar.Fixed) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.varEngine == nil {
		return errors.New("font has no variation axes")
	}
	f.varEngine.SetDesignCoordinates(coords)
	f.loadedMetrics = nil
	f.bumpSizeGenLocked()
	return f.refreshVariationDependentState()
}

func (f *Face) refreshVariationDependentState() error {
	f.syncCFFVariationCoordinates()
	f.prepReady = false
	if err := f.scaleCVT(); err != nil {
		return fmt.Errorf("failed to apply CVT variations: %w", err)
	}
	if err := f.runPrep(); err != nil {
		return fmt.Errorf("failed to run prep program: %w", err)
	}
	f.applyMVARMetricDeltas()
	return nil
}

func (f *Face) syncCFFVariationCoordinates() {
	if f == nil || f.cff == nil || f.varEngine == nil {
		return
	}
	f.cff.SetVariationCoordinates(f.normalizedVariationCoordinates64())
}

func (f *Face) normalizedVariationCoordinates64() []float64 {
	if f == nil || f.varEngine == nil {
		return nil
	}
	coords := make([]float64, len(f.varEngine.Coords))
	for i, coord := range f.varEngine.Coords {
		coords[i] = float64(coord)
	}
	return coords
}

func (f *Face) applyMVARMetricDeltas() {
	if f.varEngine == nil {
		return
	}
	if f.hasBaseHhea {
		hhea := f.baseHhea
		hhea.CaretSlopeRise = f.mvarInt16("hcrs", hhea.CaretSlopeRise)
		hhea.CaretSlopeRun = f.mvarInt16("hcrn", hhea.CaretSlopeRun)
		hhea.CaretOffset = f.mvarInt16("hcof", hhea.CaretOffset)
		f.hhea = hhea
	}
	if f.hasBaseVhea {
		vhea := f.baseVhea
		vhea.Ascent = f.mvarInt16("vasc", vhea.Ascent)
		vhea.Descent = f.mvarInt16("vdsc", vhea.Descent)
		vhea.LineGap = f.mvarInt16("vlgp", vhea.LineGap)
		vhea.CaretSlopeRise = f.mvarInt16("vcrs", vhea.CaretSlopeRise)
		vhea.CaretSlopeRun = f.mvarInt16("vcrn", vhea.CaretSlopeRun)
		vhea.CaretOffset = f.mvarInt16("vcof", vhea.CaretOffset)
		f.vhea = vhea
	}
	if f.hasBaseOS2 {
		os2 := f.baseOS2
		os2.STypoAscender = f.mvarInt16("hasc", os2.STypoAscender)
		os2.STypoDescender = f.mvarInt16("hdsc", os2.STypoDescender)
		os2.STypoLineGap = f.mvarInt16("hlgp", os2.STypoLineGap)
		os2.UsWinAscent = f.mvarUint16("hcla", os2.UsWinAscent)
		os2.UsWinDescent = f.mvarUint16("hcld", os2.UsWinDescent)
		os2.SxHeight = f.mvarInt16("xhgt", os2.SxHeight)
		os2.SCapHeight = f.mvarInt16("cpht", os2.SCapHeight)
		os2.YSubscriptXSize = f.mvarInt16("sbxs", os2.YSubscriptXSize)
		os2.YSubscriptYSize = f.mvarInt16("sbys", os2.YSubscriptYSize)
		os2.YSubscriptXOffset = f.mvarInt16("sbxo", os2.YSubscriptXOffset)
		os2.YSubscriptYOffset = f.mvarInt16("sbyo", os2.YSubscriptYOffset)
		os2.YSuperscriptXSize = f.mvarInt16("spxs", os2.YSuperscriptXSize)
		os2.YSuperscriptYSize = f.mvarInt16("spys", os2.YSuperscriptYSize)
		os2.YSuperscriptXOffset = f.mvarInt16("spxo", os2.YSuperscriptXOffset)
		os2.YSuperscriptYOffset = f.mvarInt16("spyo", os2.YSuperscriptYOffset)
		os2.YStrikeoutSize = f.mvarInt16("strs", os2.YStrikeoutSize)
		os2.YStrikeoutPosition = f.mvarInt16("stro", os2.YStrikeoutPosition)
		f.os2 = os2
	}
	if f.hasBasePost {
		post := f.basePost
		post.UnderlineThickness = f.mvarInt16("unds", post.UnderlineThickness)
		post.UnderlinePosition = f.mvarInt16("undo", post.UnderlinePosition)
		f.post = post
	}
}

func (f *Face) mvarInt16(tag string, value int16) int16 {
	return clampInt16Metric(int32(value) + f.varEngine.GetMetricDelta(stringToTag(tag)))
}

func (f *Face) mvarUint16(tag string, value uint16) uint16 {
	return clampUint16Metric(int32(value) + f.varEngine.GetMetricDelta(stringToTag(tag)))
}

func clampInt16Metric(value int32) int16 {
	if value < -32768 {
		return -32768
	}
	if value > 32767 {
		return 32767
	}
	return int16(value)
}

func clampUint16Metric(value int32) uint16 {
	if value < 0 {
		return 0
	}
	if value > 65535 {
		return 65535
	}
	return uint16(value)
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
	if metricsGlyphIndex, ok := f.compositeMetricsGlyphIndex(glyphIndex, &active, 0); ok {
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

type activeGlyphSet struct {
	small    [8]int
	count    int
	overflow map[int]bool
}

func (a *activeGlyphSet) enter(glyphIndex int) bool {
	for i := 0; i < a.count; i++ {
		if a.small[i] == glyphIndex {
			return false
		}
	}
	if a.overflow != nil && a.overflow[glyphIndex] {
		return false
	}
	if a.count < len(a.small) {
		a.small[a.count] = glyphIndex
		a.count++
		return true
	}
	if a.overflow == nil {
		a.overflow = make(map[int]bool)
	}
	a.overflow[glyphIndex] = true
	return true
}

func (a *activeGlyphSet) leave(glyphIndex int) {
	if a.overflow != nil {
		if a.overflow[glyphIndex] {
			delete(a.overflow, glyphIndex)
			return
		}
	}
	for i := a.count - 1; i >= 0; i-- {
		if a.small[i] == glyphIndex {
			a.small[i] = a.small[a.count-1]
			a.count--
			return
		}
	}
}

func (f *Face) readLocaRange(glyphIndex int) (absOffset int64, length int64, err error) {
	if glyphIndex < 0 || glyphIndex >= f.GetNumGlyphs() {
		return 0, 0, fmt.Errorf("glyph index %d out of range", glyphIndex)
	}
	locaBase, locaLen, err := f.tableRange(tagLoca)
	if err != nil {
		return 0, 0, err
	}

	var offset, glyphLen uint32
	if f.head.IndexToLocFormat == 0 {
		relOff := int64(glyphIndex * 2)
		if relOff < 0 || relOff+4 > locaLen {
			return 0, 0, io.EOF
		}
		var b []byte
		if bs, ok := f.stream.(bytesStream); ok {
			if raw := bs.Bytes(); raw != nil {
				b = raw[locaBase+relOff : locaBase+relOff+4]
			}
		}
		if b == nil {
			if err := readExactAt(f.stream, f.locaBuf[:4], locaBase+relOff); err != nil {
				return 0, 0, err
			}
			b = f.locaBuf[:4]
		}
		o1 := binary.BigEndian.Uint16(b[0:2])
		o2 := binary.BigEndian.Uint16(b[2:4])
		if o2 < o1 {
			return 0, 0, fmt.Errorf("loca offsets are not monotonic for glyph %d", glyphIndex)
		}
		offset = uint32(o1) * 2
		glyphLen = uint32(o2)*2 - offset
	} else if f.head.IndexToLocFormat == 1 {
		relOff := int64(glyphIndex * 4)
		if relOff < 0 || relOff+8 > locaLen {
			return 0, 0, io.EOF
		}
		var b []byte
		if bs, ok := f.stream.(bytesStream); ok {
			if raw := bs.Bytes(); raw != nil {
				b = raw[locaBase+relOff : locaBase+relOff+8]
			}
		}
		if b == nil {
			if err := readExactAt(f.stream, f.locaBuf[:8], locaBase+relOff); err != nil {
				return 0, 0, err
			}
			b = f.locaBuf[:8]
		}
		o1 := binary.BigEndian.Uint32(b[0:4])
		o2 := binary.BigEndian.Uint32(b[4:8])
		if o2 < o1 {
			return 0, 0, fmt.Errorf("loca offsets are not monotonic for glyph %d", glyphIndex)
		}
		offset = o1
		glyphLen = o2 - offset
	} else {
		return 0, 0, fmt.Errorf("unsupported indexToLocFormat %d", f.head.IndexToLocFormat)
	}

	glyfBase, glyfLen, err := f.tableRange(tagGlyf)
	if err != nil {
		return 0, 0, err
	}
	if int64(offset) > glyfLen || int64(glyphLen) > glyfLen-int64(offset) {
		return 0, 0, fmt.Errorf("glyph %d range [%d,%d) exceeds glyf table length %d", glyphIndex, offset, offset+glyphLen, glyfLen)
	}
	return glyfBase + int64(offset), int64(glyphLen), nil
}

func (f *Face) compositeMetricsGlyphIndex(glyphIndex int, active *activeGlyphSet, depth int) (int, bool) {
	if glyphIndex < 0 || glyphIndex >= f.GetNumGlyphs() {
		return 0, false
	}
	if depth > maxCompositeGlyphDepth {
		return 0, false
	}
	if !active.enter(glyphIndex) {
		return 0, false
	}
	defer active.leave(glyphIndex)

	absOffset, length, err := f.readLocaRange(glyphIndex)
	if err != nil || length < glyphHeaderSize {
		return 0, false
	}

	var data []byte
	if bs, ok := f.stream.(bytesStream); ok {
		if raw := bs.Bytes(); raw != nil && absOffset >= 0 && absOffset+length <= int64(len(raw)) {
			data = raw[absOffset : absOffset+length]
		}
	}
	if data == nil {
		if err := readExactAt(f.stream, f.hdrBuf[:2], absOffset); err != nil {
			return 0, false
		}
		if int16(binary.BigEndian.Uint16(f.hdrBuf[:2])) >= 0 {
			return 0, false
		}
		data = make([]byte, int(length))
		if err := readExactAt(f.stream, data, absOffset); err != nil {
			return 0, false
		}
	} else if int16(binary.BigEndian.Uint16(data[0:2])) >= 0 {
		return 0, false
	}

	currOffset := 10
	selectedGlyph := -1
	componentCount := 0
	for {
		componentCount++
		if componentCount > maxCompositeGlyphComponents {
			return 0, false
		}
		if currOffset+4 > len(data) {
			return 0, false
		}
		flags := binary.BigEndian.Uint16(data[currOffset : currOffset+2])
		subGlyphIndex := binary.BigEndian.Uint16(data[currOffset+2 : currOffset+4])
		currOffset += 4

		if flags&ARG_1_AND_2_ARE_WORDS != 0 {
			currOffset += 4
		} else {
			currOffset += 2
		}

		switch {
		case flags&WE_HAVE_A_SCALE != 0:
			currOffset += 2
		case flags&WE_HAVE_AN_X_AND_Y_SCALE != 0:
			currOffset += 4
		case flags&WE_HAVE_A_TWO_BY_TWO != 0:
			currOffset += 8
		}

		if flags&USE_MY_METRICS != 0 {
			selectedGlyph = int(subGlyphIndex)
		}
		if flags&MORE_COMPONENTS == 0 {
			break
		}
	}

	if selectedGlyph < 0 || selectedGlyph >= f.GetNumGlyphs() {
		return 0, false
	}
	if nestedGlyph, ok := f.compositeMetricsGlyphIndex(selectedGlyph, active, depth+1); ok {
		return nestedGlyph, true
	}
	return selectedGlyph, true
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

const (
	ARG_1_AND_2_ARE_WORDS     = 0x0001
	ARGS_ARE_XY_VALUES        = 0x0002
	ROUND_XY_TO_GRID          = 0x0004
	WE_HAVE_A_SCALE           = 0x0008
	MORE_COMPONENTS           = 0x0020
	WE_HAVE_AN_X_AND_Y_SCALE  = 0x0040
	WE_HAVE_A_TWO_BY_TWO      = 0x0080
	WE_HAVE_INSTRUCTIONS      = 0x0100
	USE_MY_METRICS            = 0x0200
	OVERLAP_COMPOUND          = 0x0400
	SCALED_COMPONENT_OFFSET   = 0x0800
	UNSCALED_COMPONENT_OFFSET = 0x1000

	OVERLAP_SIMPLE = 0x40
)

const (
	glyphHeaderSize             int64 = 10
	maxCompositeGlyphDepth            = 64
	maxCompositeGlyphComponents       = 1024
	maxGlyphPoints                    = 65535
)

type glyphLoadContext struct {
	active         activeGlyphSet
	depth          int
	componentCount int
	compScratch    []byte
}

type glyphBBox struct {
	xMin int32
	yMin int32
	xMax int32
	yMax int32
}

type glyphMetrics26Dot6 struct {
	advance int32
	lsb     int32
}

type glyphLoadResult struct {
	outline          *core.Outline
	realPointCount   int
	metricPointStart int
	metricPointEnd   int
	metrics          glyphMetrics26Dot6
	hasMetrics       bool
	hasBytecodeHints bool
}

func (f *Face) LoadGlyph(glyphIndex int, loadFlags int) (api.GlyphSlot, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.loadGlyphLocked(glyphIndex, loadFlags, 0, 0)
}

// LoadGlyphWithSubpixel loads and optionally rasterizes a glyph with explicit
// 26.6 subpixel phase offsets when a subpixel-capable GlyphRenderer (such as
// Canvas2DRenderer) is active.
func (f *Face) LoadGlyphWithSubpixel(glyphIndex int, loadFlags int, subpixelX26, subpixelY26 int32) (api.GlyphSlot, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.loadGlyphLocked(glyphIndex, loadFlags, subpixelX26, subpixelY26)
}

func roundFloatToInt32(v float64) int32 {
	if v >= 0 {
		return int32(v + 0.5)
	}
	return int32(v - 0.5)
}

func (f *Face) cffHintDataLocked(glyphIndex int, glyphHints cff.GlyphHints) (stdHW26 int32, hasHints bool, hintData *api.CFFHintData) {
	if f.cff == nil || len(f.cff.FontDicts) == 0 {
		return 0, false, nil
	}
	fdIdx := 0
	if f.cff.FDSelect != nil {
		if idx, err := f.cff.FDSelect.FDIndex(glyphIndex); err == nil && idx >= 0 && idx < len(f.cff.FontDicts) {
			fdIdx = idx
		}
	}
	priv := f.cff.FontDicts[fdIdx].PrivateDict.Dict
	if priv == nil {
		return 0, false, nil
	}
	// Standard CFF Private DICT vertical hinting keys:
	//   6    = BlueValues (delta-encoded pairs; pair 0 is bottom/baseline, rest are top)
	//   7    = OtherBlues (delta-encoded bottom pairs)
	//   10   = StdHW
	//   3081 = 12<<8|9  BlueScale (default 0.039625)
	//   3082 = 12<<8|10 BlueShift (default 7)
	//   3083 = 12<<8|11 BlueFuzz  (default 1)
	//   3084 = 12<<8|12 StemSnapH
	if len(priv[6]) > 0 || len(priv[7]) > 0 || len(priv[3084]) > 0 {
		hasHints = true
	}
	if vals := priv[10]; len(vals) > 0 && vals[0] > 0 {
		stdHW26 = f.scaleFUnitsY(roundFloatToInt32(vals[0]))
		hasHints = true
	}
	if !hasHints && len(glyphHints.HStems) == 0 {
		return stdHW26, false, nil
	}

	blueScale := 0.039625
	if vals := priv[3081]; len(vals) > 0 && vals[0] > 0 {
		blueScale = vals[0]
	}
	blueShiftFU := 7.0
	if vals := priv[3082]; len(vals) > 0 && vals[0] >= 0 {
		blueShiftFU = vals[0]
	}
	blueFuzzFU := 1.0
	if vals := priv[3083]; len(vals) > 0 && vals[0] >= 0 {
		blueFuzzFU = vals[0]
	}

	upm := float64(f.head.UnitsPerEm)
	if upm <= 0 {
		upm = 1000
	}
	suppressOvershoot := (float64(f.yPPEM) / upm) < blueScale

	var zones []api.CFFBlueZone
	appendBlues := func(vals []float64, allBottom bool) {
		var cur float64
		for i := 0; i+1 < len(vals); i += 2 {
			cur += vals[i]
			lo := cur
			cur += vals[i+1]
			hi := cur
			isBottom := allBottom || i == 0
			var flatFU, overshootFU float64
			if isBottom {
				overshootFU = lo
				flatFU = hi
			} else {
				flatFU = lo
				overshootFU = hi
			}
			zones = append(zones, api.CFFBlueZone{
				Flat26:      f.scaleFUnitsY(roundFloatToInt32(flatFU)),
				Overshoot26: f.scaleFUnitsY(roundFloatToInt32(overshootFU)),
				IsBottom:    isBottom,
			})
		}
	}
	appendBlues(priv[6], false)
	appendBlues(priv[7], true)

	hStems := make([]api.CFFHStem, 0, len(glyphHints.HStems))
	for _, hs := range glyphHints.HStems {
		var ghostKind int8
		if hs.DY == -20 {
			ghostKind = -20
		} else if hs.DY == -21 {
			ghostKind = -21
		}
		hStems = append(hStems, api.CFFHStem{
			Bottom26:  f.scaleFUnitsY(roundFloatToInt32(hs.Y)),
			Top26:     f.scaleFUnitsY(roundFloatToInt32(hs.Y + hs.DY)),
			GhostKind: ghostKind,
		})
	}

	var masks []api.CFFHintMaskSpan
	if len(glyphHints.HintMasks) > 0 {
		masks = make([]api.CFFHintMaskSpan, len(glyphHints.HintMasks))
		for i, m := range glyphHints.HintMasks {
			masks[i] = api.CFFHintMaskSpan{
				PointStart: m.PointStart,
				Mask:       m.Mask,
			}
		}
	}

	hintData = &api.CFFHintData{
		BlueZones:         zones,
		HStems:            hStems,
		HintMasks:         masks,
		StdHW26:           stdHW26,
		BlueFuzz26:        f.scaleFUnitsY(roundFloatToInt32(blueFuzzFU)),
		BlueShift26:       f.scaleFUnitsY(roundFloatToInt32(blueShiftFU)),
		SuppressOvershoot: suppressOvershoot,
	}
	return stdHW26, hasHints, hintData
}

func (f *Face) cffHintParamsLocked(glyphIndex int, glyphHints cff.GlyphHints, applyHints bool) *autofit.CFFHintParams {
	upm := int32(f.head.UnitsPerEm)
	if upm <= 0 {
		upm = 1000
	}
	params := &autofit.CFFHintParams{
		UnitsPerEm: upm,
		XPPEM:      int32(f.xPPEM),
		YPPEM:      int32(f.yPPEM),
		XScale266:  f.computeCFFSizeScale(f.xPPEM),
		YScale266:  f.computeCFFSizeScale(f.yPPEM),
		BlueScale:  0.039625,
		BlueShift:  7,
		BlueFuzz:   1,
		ApplyHints: applyHints,
	}
	if f.hasBaseOS2 {
		params.HasEmBox = true
		params.EmBoxBottomFU = int32(f.os2.STypoDescender)
		params.EmBoxTopFU = int32(f.os2.STypoAscender)
	}
	if f.cff != nil && len(f.cff.FontDicts) > 0 {
		fdIdx := 0
		if f.cff.FDSelect != nil {
			if idx, err := f.cff.FDSelect.FDIndex(glyphIndex); err == nil && idx >= 0 && idx < len(f.cff.FontDicts) {
				fdIdx = idx
			}
		}
		if priv := f.cff.FontDicts[fdIdx].PrivateDict.Dict; priv != nil {
			params.BlueValues = priv[6]
			params.OtherBlues = priv[7]
			if vals := priv[3081]; len(vals) > 0 && vals[0] > 0 {
				params.BlueScale = vals[0]
			}
			if vals := priv[3082]; len(vals) > 0 && vals[0] >= 0 {
				params.BlueShift = vals[0]
			}
			if vals := priv[3083]; len(vals) > 0 && vals[0] >= 0 {
				params.BlueFuzz = vals[0]
			}
			if vals := priv[12<<8|17]; len(vals) > 0 {
				params.LanguageGroup = int(vals[0])
			}
		}
	}
	if len(glyphHints.HStems) > 0 {
		params.HStems = make([]autofit.CFFHStemFU, len(glyphHints.HStems))
		for i, hs := range glyphHints.HStems {
			params.HStems[i] = autofit.CFFHStemFU{Y: hs.Y, DY: hs.DY}
		}
	}
	if len(glyphHints.HintMasks) > 0 {
		params.HintMasks = make([]api.CFFHintMaskSpan, len(glyphHints.HintMasks))
		for i, m := range glyphHints.HintMasks {
			params.HintMasks[i] = api.CFFHintMaskSpan{
				PointStart: m.PointStart,
				Mask:       m.Mask,
			}
		}
	}
	return params
}

func (f *Face) loadGlyphLocked(glyphIndex int, loadFlags int, subpixelX26, subpixelY26 int32) (api.GlyphSlot, error) {
	renderer, decoder := f.snapshotSystemServicesLocked()
	cacheKey, useCache := f.glyphCacheKeySyncedLocked(glyphIndex, loadFlags, subpixelX26, subpixelY26, renderer, true)
	if useCache {
		if slot, ok := f.lookupCachedGlyphLocked(cacheKey, glyphIndex, loadFlags); ok {
			return slot, nil
		}
	}

	var imagePayload []byte

	if loadFlags&(api.LoadNoBitmap|api.LoadNoScale) == 0 {
		if f.sbix != nil {
			payload, err := f.sbix.GetImage(glyphIndex, embeddedBitmapRequestPPEM(f.yPPEM))
			if err == nil && payload != nil {
				imagePayload = payload
			}
		}
		if imagePayload == nil && f.cblc != nil && f.cbdt != nil {
			payload, err := GetCBLCImageAtPPEM(*f.cblc, *f.cbdt, glyphIndex, embeddedBitmapRequestPPEM(f.yPPEM))
			if err == nil && payload != nil {
				imagePayload = payload
			}
		}
	}

	var decodedImage *api.Image
	if imagePayload != nil && decoder != nil {
		img, err := decoder.Decode(imagePayload)
		if err == nil && isSafeDecodedImage(img) {
			decodedImage = img
		}
	}

	if f.cff != nil {
		f.syncCFFVariationCoordinates()
		outline, glyphHints, err := f.cff.LoadGlyphOutlineWithHintsAt(glyphIndex, f.normalizedVariationCoordinates64())
		if err != nil {
			if decodedImage != nil {
				slot := &GlyphSlot{image: decodedImage}
				return f.finishLoadGlyphLocked(cacheKey, useCache, glyphIndex, loadFlags, slot), nil
			}
			return nil, err
		}
		unscaledMaxY := int32(0)
		if _, _, _, maxY, ok := outlineBounds(outline, realPointCount(outline)); ok {
			unscaledMaxY = cffDesignUnit(maxY)
		}
		isCanvas2D := renderer != nil && renderer.Profile() == api.RenderProfileCanvas2D
		stdHW26, hasCFFHints, cffHintData := f.cffHintDataLocked(glyphIndex, glyphHints)
		useCF2Hinting := !isCanvas2D && shouldHintGlyph(loadFlags) && loadFlags&api.LoadForceAutohint == 0 && f.xPPEM > 0 && f.yPPEM > 0
		if loadFlags&api.LoadNoScale == 0 {
			if useCF2Hinting {
				params := f.cffHintParamsLocked(glyphIndex, glyphHints, hasCFFHints || len(glyphHints.HStems) > 0)
				if err := autofit.ScaleAndHintCFFOutline(outline, params); err != nil {
					return nil, err
				}
			} else {
				f.scaleCFFOutline(outline)
			}
		}
		req := api.RenderRequest{
			PointCount:   realPointCount(outline),
			Mode:         renderModeForLoadFlags(loadFlags),
			LoadFlags:    loadFlags,
			SubpixelX26:  subpixelX26,
			SubpixelY26:  subpixelY26,
			PPEM:         int32(f.yPPEM),
			StdHW26:      stdHW26,
			IsCFF:        true,
			HasFontHints: hasCFFHints,
			CFFHints:     cffHintData,
		}
		if renderer != nil && loadFlags&api.LoadNoScale == 0 {
			if err := renderer.HintOutline(outline, req); err != nil {
				return nil, err
			}
		}
		bitmap, err := f.renderGlyphBitmapWithRequest(outline, req, renderer)
		if err != nil {
			return nil, err
		}
		metrics, hasMetrics := f.glyphMetricsForLoadFlags(glyphIndex, loadFlags)
		syntheticVertAdvance := int32(0)
		if !f.hasExplicitVerticalMetrics() {
			syntheticVertAdvance = f.syntheticVerticalAdvance(loadFlags)
		}
		slotMetrics, hasSlotMetrics := glyphSlotMetricsFromOutline(outline, realPointCount(outline), metrics, hasMetrics, syntheticVertAdvance)
		if minX, _, _, _, ok := outlineBounds(outline, realPointCount(outline)); ok {
			slotMetrics.HoriBearingX = minX
		} else {
			slotMetrics.HoriBearingX = 0
		}
		if hasMetrics {
			metrics.lsb = slotMetrics.HoriBearingX
		}
		if syntheticVertAdvance == 0 {
			f.applyCFFVerticalSlotMetrics(glyphIndex, loadFlags, unscaledMaxY, &slotMetrics)
		}
		if shouldGridFitSlotMetrics(loadFlags) {
			if !isCanvas2D {
				gridFitSlotMetricsFromOutline(outline, realPointCount(outline), &slotMetrics)
			}
			if renderer == nil || !renderer.SupportsSubpixelPositioning() {
				slotMetrics.HoriAdvance = roundToPixel26Dot6(slotMetrics.HoriAdvance)
			} else if hasMetrics {
				slotMetrics.HoriAdvance = metrics.advance
			}
			slotMetrics.VertAdvance = roundToPixel26Dot6(slotMetrics.VertAdvance)
			if hasMetrics {
				metrics.advance = slotMetrics.HoriAdvance
				metrics.lsb = slotMetrics.HoriBearingX
			}
		}
		slot := &GlyphSlot{
			outline:        outline,
			bitmap:         bitmap,
			image:          decodedImage,
			metrics:        metrics,
			hasMetrics:     hasMetrics,
			slotMetrics:    slotMetrics,
			hasSlotMetrics: hasSlotMetrics,
		}
		return f.finishLoadGlyphLocked(cacheKey, useCache, glyphIndex, loadFlags, slot), nil
	}

	isLightTarget := shouldHintGlyph(loadFlags) && isLoadTargetLight(loadFlags)
	forceCanvas2DLight := renderer != nil && renderer.Profile() == api.RenderProfileCanvas2D &&
		shouldHintGlyph(loadFlags) && (loadFlags&api.LoadForceAutohint != 0 || isLightTarget)
	forceDefaultLight := renderer == nil && isLightTarget
	bypassNativeTTHints := forceCanvas2DLight || forceDefaultLight

	if !bypassNativeTTHints && shouldHintGlyph(loadFlags) {
		_ = f.ensurePrepForLoadFlags(loadFlags)
	}
	if !bypassNativeTTHints && loadFlags&api.LoadPedantic != 0 && shouldHintGlyph(loadFlags) {
		if f.fpgmErr != nil {
			return nil, fmt.Errorf("pedantic fpgm execution failed: %w", f.fpgmErr)
		}
		if f.prepErr != nil {
			return nil, fmt.Errorf("pedantic prep execution failed: %w", f.prepErr)
		}
	}

	internalLoadFlags := loadFlags
	if bypassNativeTTHints {
		// Bypass native TrueType bytecode when light/auto hinting is requested.
		internalLoadFlags |= api.LoadNoHinting
	}

	var precomputedLightMetrics *autofit.LightFontMetrics
	var precomputedAdjYScale int32
	origYScale266 := f.yScale266
	useUnscaledLightLoad := bypassNativeTTHints && loadFlags&api.LoadNoScale == 0
	if useUnscaledLightLoad {
		precomputedLightMetrics, precomputedAdjYScale = f.lightFontMetricsLocked(glyphIndex)
		if precomputedLightMetrics != nil {
			precomputedLightMetrics.PreScaledY = true
		}
		// Match FreeType afloader.c af_loader_load_g: load the glyph unscaled
		// (FT_LOAD_NO_SCALE) so composite offsets are combined in FUnits before
		// a single final scaling pass, and unscaled FUnits are preserved for
		// autohinter segment/edge/strong-point geometry.
		internalLoadFlags |= api.LoadNoScale
	}

	result, err := f.loadGlyphInternal(glyphIndex, internalLoadFlags)
	if err != nil {
		f.yScale266 = origYScale266
		if decodedImage != nil {
			slot := &GlyphSlot{image: decodedImage}
			return f.finishLoadGlyphLocked(cacheKey, useCache, glyphIndex, loadFlags, slot), nil
		}
		return nil, err
	}

	// Capture unscaled FUnits and FreeType afloader.c vvector before scaling.
	var lightOrigFU []api.Vector
	var hasLightVVector bool
	var lightVVectorX, lightVVectorY, lightVertAdv26 int32
	if useUnscaledLightLoad {
		unscaledMetrics := result.metrics
		hasUnscaledMetrics := result.hasMetrics
		if !hasUnscaledMetrics {
			if m, ok := f.glyphMetricsForLoadFlags(glyphIndex, internalLoadFlags); ok {
				unscaledMetrics = m
				hasUnscaledMetrics = true
			}
		}
		unscaledSlotMetrics, hasUnscaledSlot := glyphSlotMetricsFromOutline(result.outline, result.realPointCount, unscaledMetrics, hasUnscaledMetrics, 0)
		if hasUnscaledSlot {
			unscaledHBX := unscaledSlotMetrics.HoriBearingX >> 6
			unscaledHBY := unscaledSlotMetrics.HoriBearingY >> 6
			unscaledVBX := unscaledSlotMetrics.VertBearingX >> 6
			unscaledVBY := unscaledSlotMetrics.VertBearingY >> 6
			unscaledVAdv := unscaledSlotMetrics.VertAdvance >> 6
			if !f.hasExplicitVerticalMetrics() {
				unscaledVAdv = f.syntheticVerticalAdvanceFUnits()
				unscaledHeight := unscaledSlotMetrics.Height >> 6
				unscaledHAdv := unscaledSlotMetrics.HoriAdvance >> 6
				unscaledVBX = unscaledHBX - unscaledHAdv/2
				unscaledVBY = (unscaledVAdv - unscaledHeight) / 2
			}
			yScaleForVert := precomputedAdjYScale
			if yScaleForVert == 0 {
				yScaleForVert = origYScale266
			}
			lightVVectorX = ftmath.MulFix(unscaledVBX-unscaledHBX, f.xScale266)
			lightVVectorY = ftmath.MulFix(unscaledVBY-unscaledHBY, yScaleForVert)
			lightVertAdv26 = ftmath.MulFix(unscaledVAdv, yScaleForVert)
			hasLightVVector = true
		}

		// Strip phantoms and apply -pp1.x origin shift in unscaled FUnits,
		// record integer FUnit coordinates, then scale once with (xScale266, adjYScale).
		unscaledOutline := stripGlyphPhantomsAndApplyOrigin(result.outline, result.realPointCount)
		if unscaledOutline != nil && len(unscaledOutline.Points) > 0 {
			lightOrigFU = make([]api.Vector, len(unscaledOutline.Points))
			for i, p := range unscaledOutline.Points {
				lightOrigFU[i] = api.Vector{
					X: p.X >> 6,
					Y: p.Y >> 6,
				}
			}
			if precomputedAdjYScale != 0 {
				f.yScale266 = precomputedAdjYScale
			}
			f.scaleOutline(unscaledOutline)
			f.yScale266 = origYScale266
		}
		result.outline = unscaledOutline
		result.realPointCount = realPointCount(unscaledOutline)
		if metrics, ok := f.glyphMetricsForLoadFlags(glyphIndex, loadFlags); ok {
			result.metrics = metrics
			result.hasMetrics = true
		} else {
			result.hasMetrics = false
		}
	}
	f.yScale266 = origYScale266

	if !result.hasMetrics {
		if metrics, ok := f.glyphMetricsForLoadFlags(glyphIndex, loadFlags); ok {
			result.metrics = metrics
			result.hasMetrics = true
		}
	}
	hasNativeTTHints := !bypassNativeTTHints && (result.hasBytecodeHints || len(f.fpgm) > 0)
	useCanvas2DLight := renderer != nil && renderer.Profile() == api.RenderProfileCanvas2D && shouldHintGlyph(loadFlags) && !hasNativeTTHints

	slotMetrics, hasSlotMetrics := glyphSlotMetricsFromOutline(result.outline, result.realPointCount, result.metrics, result.hasMetrics, 0)
	if !f.hasExplicitVerticalMetrics() {
		f.applySyntheticVerticalSlotMetrics(loadFlags, &slotMetrics)
	}
	if !useCanvas2DLight && !forceDefaultLight && shouldGridFitSlotMetrics(loadFlags) {
		gridFitSlotMetricsFromOutline(result.outline, result.realPointCount, &slotMetrics)
		if renderer != nil && renderer.SupportsSubpixelPositioning() {
			if linearMetrics, ok := f.glyphMetricsForLoadFlags(glyphIndex, loadFlags); ok {
				slotMetrics.HoriAdvance = linearMetrics.advance
			}
		} else {
			slotMetrics.HoriAdvance = roundToPixel26Dot6(slotMetrics.HoriAdvance)
		}
		if result.hasMetrics {
			result.metrics.advance = slotMetrics.HoriAdvance
			result.metrics.lsb = slotMetrics.HoriBearingX
		}
	}
	outline := result.outline
	if !useUnscaledLightLoad {
		outline = stripGlyphPhantomsAndApplyOrigin(result.outline, result.realPointCount)
	}
	attachLightFUnits := func(m *autofit.LightFontMetrics, adjYScale int32) *autofit.LightFontMetrics {
		if len(lightOrigFU) == 0 {
			return m
		}
		if m == nil {
			m = &autofit.LightFontMetrics{
				PreScaledY: true,
			}
		}
		m.OrigFU = lightOrigFU
		m.UnitsPerEm = int32(f.GetUnitsPerEm())
		m.XScaleFix = f.xScale266
		if m.YScaleFix == 0 {
			if adjYScale != 0 {
				m.YScaleFix = adjYScale
			} else {
				m.YScaleFix = origYScale266
			}
		}
		return m
	}
	if forceDefaultLight {
		lightMetrics, adjYScale := precomputedLightMetrics, precomputedAdjYScale
		if lightMetrics == nil && adjYScale == 0 {
			lightMetrics, adjYScale = f.lightFontMetricsLocked(glyphIndex)
		}
		lightMetrics = attachLightFUnits(lightMetrics, adjYScale)
		if err := autofit.NewLightHinter().HintWithMetrics(outline, int32(f.yPPEM), lightMetrics); err != nil {
			return nil, err
		}
		slotMetrics, hasSlotMetrics = glyphSlotMetricsFromOutline(outline, realPointCount(outline), result.metrics, result.hasMetrics, 0)
		if !hasLightVVector && !f.hasExplicitVerticalMetrics() {
			f.applySyntheticVerticalSlotMetricsWithYScale(loadFlags, &slotMetrics, adjYScale)
		}
		gridFitSlotMetricsFromOutline(outline, realPointCount(outline), &slotMetrics)
		if hasLightVVector {
			// Match FreeType afloader.c af_loader_load_glyph:
			// vertBearingX = FT_PIX_FLOOR( bbox.xMin + vvector.x )
			// vertBearingY = FT_PIX_FLOOR( bbox.yMax + vvector.y )
			slotMetrics.VertBearingX = floorToPixel26Dot6(slotMetrics.HoriBearingX + lightVVectorX)
			slotMetrics.VertBearingY = floorToPixel26Dot6(slotMetrics.HoriBearingY + lightVVectorY)
			slotMetrics.VertAdvance = roundToPixel26Dot6(lightVertAdv26)
		}
		slotMetrics.HoriAdvance = roundToPixel26Dot6(slotMetrics.HoriAdvance)
		if result.hasMetrics {
			result.metrics.advance = slotMetrics.HoriAdvance
			result.metrics.lsb = slotMetrics.HoriBearingX
		}
	}
	req := api.RenderRequest{
		PointCount:   realPointCount(outline),
		Mode:         renderModeForLoadFlags(loadFlags),
		LoadFlags:    loadFlags,
		SubpixelX26:  subpixelX26,
		SubpixelY26:  subpixelY26,
		PPEM:         int32(f.yPPEM),
		IsCFF:        false,
		HasFontHints: hasNativeTTHints,
	}
	var canvas2DAdjYScale int32
	if renderer != nil && loadFlags&api.LoadNoScale == 0 {
		if useCanvas2DLight {
			lightMetrics, adjYScale := precomputedLightMetrics, precomputedAdjYScale
			if lightMetrics == nil && adjYScale == 0 {
				lightMetrics, adjYScale = f.lightFontMetricsLocked(glyphIndex)
			}
			canvas2DAdjYScale = adjYScale
			if lightMetrics != nil || f.GetNumGlyphs() > 4 {
				// Non-Latin / icon font: pass an explicit LightFontMetrics
				// (with empty BlueZones + OrigFU) so HintOutlineWithMetrics runs
				// FreeType's AF_STYLE_NONE_DFLT stem-only light hinting.
				lightMetrics = attachLightFUnits(lightMetrics, adjYScale)
				if lightMetrics == nil {
					lightMetrics = &autofit.LightFontMetrics{}
				}
			}
			if c2d, ok := renderer.(*raster.Canvas2DRenderer); ok {
				if err := c2d.HintOutlineWithMetrics(outline, req, lightMetrics); err != nil {
					return nil, err
				}
			} else if err := renderer.HintOutline(outline, req); err != nil {
				return nil, err
			}
		} else if err := renderer.HintOutline(outline, req); err != nil {
			return nil, err
		}
	}
	if useCanvas2DLight {
		if !f.hasExplicitVerticalMetrics() && canvas2DAdjYScale != 0 {
			f.applySyntheticVerticalSlotMetricsWithYScale(loadFlags, &slotMetrics, canvas2DAdjYScale)
		}
		if minX, minY, maxX, maxY, ok := outlineBounds(outline, realPointCount(outline)); ok {
			slotMetrics.Width = maxX - minX
			slotMetrics.Height = maxY - minY
			slotMetrics.HoriBearingY = maxY
		}
		if shouldGridFitSlotMetrics(loadFlags) {
			if !renderer.SupportsSubpixelPositioning() {
				slotMetrics.HoriAdvance = roundToPixel26Dot6(slotMetrics.HoriAdvance)
			}
			slotMetrics.VertAdvance = roundToPixel26Dot6(slotMetrics.VertAdvance)
			if result.hasMetrics {
				result.metrics.advance = slotMetrics.HoriAdvance
			}
		}
	}
	bitmap, err := f.renderGlyphBitmapWithRequest(outline, req, renderer)
	if err != nil {
		return nil, err
	}
	slot := &GlyphSlot{
		outline:        outline,
		bitmap:         bitmap,
		image:          decodedImage,
		metrics:        result.metrics,
		hasMetrics:     result.hasMetrics,
		slotMetrics:    slotMetrics,
		hasSlotMetrics: hasSlotMetrics,
	}
	return f.finishLoadGlyphLocked(cacheKey, useCache, glyphIndex, loadFlags, slot), nil
}

func (f *Face) glyphMetricsForLoadFlags(glyphIndex int, loadFlags int) (glyphMetrics26Dot6, bool) {
	advance, lsb, err := f.getGlyphMetricsFUnits(glyphIndex)
	if err != nil {
		return glyphMetrics26Dot6{}, false
	}
	if loadFlags&api.LoadNoScale != 0 {
		return glyphMetrics26Dot6{advance: advance << 6, lsb: lsb << 6}, true
	}
	return glyphMetrics26Dot6{advance: f.scaleFUnitsX(advance), lsb: f.scaleFUnitsX(lsb)}, true
}

func embeddedBitmapRequestPPEM(ppem int) uint16 {
	if ppem <= 0 {
		return 0
	}
	if ppem > 0xffff {
		return 0xffff
	}
	return uint16(ppem)
}

func (f *Face) renderGlyphBitmap(outline *core.Outline, loadFlags int) (api.Bitmap, error) {
	req := api.RenderRequest{
		PointCount: realPointCount(outline),
		Mode:       renderModeForLoadFlags(loadFlags),
		LoadFlags:  loadFlags,
		PPEM:       int32(f.yPPEM),
		IsCFF:      f.cff != nil,
	}
	return f.renderGlyphBitmapWithRequest(outline, req, f.activeGlyphRendererLocked())
}

func (f *Face) renderGlyphBitmapWithRequest(outline *core.Outline, req api.RenderRequest, renderer api.GlyphRenderer) (api.Bitmap, error) {
	if outline == nil || req.LoadFlags&api.LoadRender == 0 {
		return nil, nil
	}

	if renderer != nil {
		return renderer.RenderOutline(outline, req)
	}

	renderOutline, bitmap, _, ok := core.PrepareBitmapForOutline(outline, req.PointCount, req.Mode)
	if !ok {
		return nil, nil
	}
	if renderOutline == nil {
		return bitmap, nil
	}
	ppem := req.PPEM
	if ppem <= 0 {
		ppem = int32(f.yPPEM)
	}
	if ppem > 0 && ppem < 24 {
		renderOutline.Flags |= outlineHighPrecision
	}

	var rast api.Rasterizer
	if f.sys != nil {
		rast = f.sys.Rasterizer()
	}
	if rast == nil {
		rast = raster.NewSmoothRasterizer()
	}
	if err := rast.Render(renderOutline, bitmap); err != nil {
		return nil, err
	}
	return bitmap, nil
}

func isLoadTargetLight(loadFlags int) bool {
	return loadFlags&api.LoadTargetMask == api.LoadTargetLight
}

func renderModeForLoadFlags(loadFlags int) api.RenderMode {
	if loadFlags&api.LoadMonochrome != 0 {
		return api.RenderModeMono
	}
	switch loadFlags & api.LoadTargetMask {
	case api.LoadTargetLight:
		return api.RenderModeLight
	case api.LoadTargetMono:
		return api.RenderModeMono
	case api.LoadTargetLCD:
		return api.RenderModeLCD
	case api.LoadTargetLCDV:
		return api.RenderModeLCDV
	}
	if loadFlags&api.LoadRender != 0 {
		return api.RenderModeNormal
	}
	return api.RenderModeNormal
}

func (f *Face) hasExplicitVerticalMetrics() bool {
	return f.vhea.NumOfLongVerMetrics > 0 && len(f.vmtx.VMetrics) > 0
}

func (f *Face) syntheticVerticalAdvance(loadFlags int) int32 {
	advance := f.syntheticVerticalAdvanceFUnits()
	if advance == 0 {
		return 0
	}
	if loadFlags&api.LoadNoScale != 0 {
		return advance << 6
	}
	return f.scaleFUnitsY(advance)
}

func (f *Face) syntheticVerticalAdvanceFUnits() int32 {
	if f.hasBaseOS2 {
		return absInt32(int32(f.os2.STypoAscender) - int32(f.os2.STypoDescender))
	}
	if f.hasBaseHhea && (f.hhea.Ascender != 0 || f.hhea.Descender != 0) {
		return absInt32(int32(f.hhea.Ascender) - int32(f.hhea.Descender))
	}
	return int32(f.GetUnitsPerEm())
}

func absInt32(v int32) int32 {
	if v < 0 {
		return -v
	}
	return v
}

func glyphSlotMetricsFromOutline(outline *core.Outline, realPoints int, metrics glyphMetrics26Dot6, hasMetrics bool, syntheticVertAdvance int32) (api.GlyphMetrics, bool) {
	if outline == nil {
		return api.GlyphMetrics{}, false
	}

	minX, minY, maxX, maxY, hasBounds := outlineBounds(outline, realPoints)
	slotMetrics := api.GlyphMetrics{}
	if hasBounds {
		slotMetrics.Width = maxX - minX
		slotMetrics.Height = maxY - minY
		slotMetrics.HoriBearingX = minX
		slotMetrics.HoriBearingY = maxY
	}
	if hasMetrics {
		slotMetrics.HoriBearingX = metrics.lsb
		slotMetrics.HoriAdvance = metrics.advance
	}
	if syntheticVertAdvance != 0 {
		slotMetrics.VertAdvance = syntheticVertAdvance
		return slotMetrics, true
	}
	if phantoms, ok := copyGlyphPhantoms(outline, realPoints); ok {
		slotMetrics.VertBearingX = minX - phantoms[2].X
		slotMetrics.VertBearingY = phantoms[2].Y - maxY
		slotMetrics.VertAdvance = phantoms[2].Y - phantoms[3].Y
	}
	return slotMetrics, true
}

func gridFitSlotMetricsFromOutline(outline *core.Outline, realPoints int, slotMetrics *api.GlyphMetrics) {
	if outline == nil || slotMetrics == nil {
		return
	}
	minX, minY, maxX, maxY, ok := outlineBounds(outline, realPoints)
	if !ok {
		if slotMetrics.HoriAdvance != 0 {
			slotMetrics.HoriAdvance = roundToPixel26Dot6(slotMetrics.HoriAdvance)
		}
		slotMetrics.VertBearingX = floorToPixel26Dot6(slotMetrics.VertBearingX)
		slotMetrics.VertBearingY = floorToPixel26Dot6(slotMetrics.VertBearingY)
		slotMetrics.VertAdvance = roundToPixel26Dot6(slotMetrics.VertAdvance)
		return
	}
	slotMetrics.VertBearingX = floorToPixel26Dot6(slotMetrics.VertBearingX)
	slotMetrics.VertBearingY = floorToPixel26Dot6(slotMetrics.VertBearingY)
	slotMetrics.VertAdvance = roundToPixel26Dot6(slotMetrics.VertAdvance)
	fittedMinX := floorToPixel26Dot6(minX)
	fittedMinY := floorToPixel26Dot6(minY)
	fittedMaxX := ceilToPixel26Dot6(maxX)
	fittedMaxY := ceilToPixel26Dot6(maxY)
	slotMetrics.Width = fittedMaxX - fittedMinX
	slotMetrics.Height = fittedMaxY - fittedMinY
	slotMetrics.HoriBearingX = fittedMinX
	slotMetrics.HoriBearingY = fittedMaxY
	slotMetrics.HoriAdvance = roundToPixel26Dot6(slotMetrics.HoriAdvance)
}

func floorToPixel26Dot6(v int32) int32 {
	return v &^ 63
}

func ceilToPixel26Dot6(v int32) int32 {
	return (v + 63) &^ 63
}

func roundToPixel26Dot6(v int32) int32 {
	return floorToPixel26Dot6(v + 32)
}

func (f *Face) applyCFFVerticalSlotMetrics(glyphIndex int, loadFlags int, unscaledMaxY int32, slotMetrics *api.GlyphMetrics) {
	if slotMetrics == nil {
		return
	}
	advanceHeight, topSideBearing, ok := f.verticalMetricsFUnits(glyphIndex)
	if !ok {
		return
	}
	slotMetrics.VertBearingX = slotMetrics.HoriBearingX - slotMetrics.HoriAdvance/2
	slotMetrics.VertAdvance = f.scaleFUnitsYForLoadFlags(advanceHeight, loadFlags)
	if f.hasVORG {
		originY := f.vorgOriginYFUnits(glyphIndex)
		slotMetrics.VertBearingY = f.scaleFUnitsYForLoadFlags(originY-unscaledMaxY, loadFlags)
		return
	}
	slotMetrics.VertBearingY = f.scaleFUnitsYForLoadFlags(topSideBearing, loadFlags)
}

func (f *Face) applySyntheticVerticalSlotMetrics(loadFlags int, slotMetrics *api.GlyphMetrics) {
	f.applySyntheticVerticalSlotMetricsWithYScale(loadFlags, slotMetrics, f.yScale266)
}

func (f *Face) applySyntheticVerticalSlotMetricsWithYScale(loadFlags int, slotMetrics *api.GlyphMetrics, yScale266 int32) {
	if slotMetrics == nil {
		return
	}
	advance := f.syntheticVerticalAdvanceFUnits()
	if advance == 0 {
		return
	}
	height := ceil26Dot6(slotMetrics.Height)
	if loadFlags&api.LoadNoScale == 0 {
		// FreeType's TrueType loader reverses scaled 26.6 bbox height with
		// size->metrics.y_scale, which is 64 times the f.yScale used for
		// fUnit-to-26.6 scaling here.
		if yScale266 != 0 {
			height = ftmath.DivFix(slotMetrics.Height, yScale266)
		} else if yScale := f.yScale << 6; yScale != 0 {
			height = ftmath.DivFix(slotMetrics.Height, yScale)
		}
	}
	topSideBearing := (advance - height) / 2
	slotMetrics.VertBearingX = slotMetrics.HoriBearingX - slotMetrics.HoriAdvance/2
	if loadFlags&api.LoadNoScale == 0 && yScale266 != 0 {
		slotMetrics.VertBearingY = ftmath.MulFix(topSideBearing, yScale266)
		slotMetrics.VertAdvance = ftmath.MulFix(advance, yScale266)
	} else {
		slotMetrics.VertBearingY = f.scaleFUnitsYForLoadFlags(topSideBearing, loadFlags)
		slotMetrics.VertAdvance = f.scaleFUnitsYForLoadFlags(advance, loadFlags)
	}
}

type latinBlueZoneFU struct {
	ref       int32
	shoot     int32
	ascender  int32
	descender int32
	isTop     bool
	isNeutral bool
	isXHeight bool
	isCap     bool
	isAsc     bool
	isBase    bool
}

func (f *Face) glyphBBoxFUnits(ch rune) (glyphBBox, bool) {
	if f.cmap == nil {
		return glyphBBox{}, false
	}
	gid := int(f.cmap.Lookup(ch))
	if gid <= 0 || gid >= f.GetNumGlyphs() {
		return glyphBBox{}, false
	}
	absOffset, length, err := f.readLocaRange(gid)
	if err != nil || length < glyphHeaderSize {
		return glyphBBox{}, false
	}
	var hdr [10]byte
	if err := readExactAt(f.stream, hdr[:], absOffset); err != nil {
		return glyphBBox{}, false
	}
	return glyphBBox{
		xMin: int32(int16(binary.BigEndian.Uint16(hdr[2:4]))),
		yMin: int32(int16(binary.BigEndian.Uint16(hdr[4:6]))),
		xMax: int32(int16(binary.BigEndian.Uint16(hdr[6:8]))),
		yMax: int32(int16(binary.BigEndian.Uint16(hdr[8:10]))),
	}, true
}

func medianInt32(vals []int32) (int32, bool) {
	if len(vals) == 0 {
		return 0, false
	}
	for i := 1; i < len(vals); i++ {
		v := vals[i]
		j := i - 1
		for j >= 0 && vals[j] > v {
			vals[j+1] = vals[j]
			j--
		}
		vals[j+1] = v
	}
	return vals[len(vals)/2], true
}

// glyphExtremumFUnits matches FreeType 2.13.2's aflatin.c
// af_latin_metrics_init_blues extremum & flat/round classification (including
// AF_LATIN_IS_LONG_BLUE and per-zone ascender/descender tracking).
func (f *Face) glyphExtremumFUnits(ch rune, isTop, isLong, isNeutral bool) (yFU int32, isRound bool, ascFU, descFU int32, ok bool) {
	if f.cmap == nil {
		return 0, false, 0, 0, false
	}
	gid := int(f.cmap.Lookup(ch))
	if gid <= 0 || gid >= f.GetNumGlyphs() {
		return 0, false, 0, 0, false
	}
	res, err := f.loadGlyphInternal(gid, api.LoadNoScale|api.LoadNoHinting)
	if err != nil || res.outline == nil || res.realPointCount <= 2 || len(res.outline.Contours) == 0 {
		return 0, false, 0, 0, false
	}
	rawPts := res.outline.Points[:res.realPointCount]
	tags := res.outline.Tags[:res.realPointCount]
	contours := res.outline.Contours

	pts := make([]api.Vector, len(rawPts))
	for i, p := range rawPts {
		pts[i] = api.Vector{X: p.X >> 6, Y: p.Y >> 6}
	}

	bestPoint := -1
	bestContourFirst := -1
	bestContourLast := -1
	var bestY int32

	last := -1
	for _, cEnd := range contours {
		first := last + 1
		last = cEnd
		if last <= first || last >= len(pts) {
			continue
		}
		if isTop {
			for pp := first; pp <= last; pp++ {
				if bestPoint < 0 || pts[pp].Y > bestY {
					bestPoint = pp
					bestY = pts[pp].Y
					if bestY > ascFU {
						ascFU = bestY
					}
				} else if pts[pp].Y < descFU {
					descFU = pts[pp].Y
				}
			}
		} else {
			for pp := first; pp <= last; pp++ {
				if bestPoint < 0 || pts[pp].Y < bestY {
					bestPoint = pp
					bestY = pts[pp].Y
					if bestY < descFU {
						descFU = bestY
					}
				} else if pts[pp].Y > ascFU {
					ascFU = pts[pp].Y
				}
			}
		}
		if bestPoint > bestContourLast {
			bestContourFirst = first
			bestContourLast = last
		}
	}
	if bestPoint < 0 {
		return 0, false, ascFU, descFU, false
	}

	upm := int32(f.GetUnitsPerEm())
	flatThreshold := upm / 14

	bestX := pts[bestPoint].X
	bestSegFirst := bestPoint
	bestSegLast := bestPoint
	bestOnFirst := -1
	bestOnLast := -1
	if tags[bestPoint]&1 != 0 {
		bestOnFirst = bestPoint
		bestOnLast = bestPoint
	}

	prev := bestPoint
	next := prev
	var dist int32
	for {
		if prev > bestContourFirst {
			prev--
		} else {
			prev = bestContourLast
		}
		dist = absInt32(pts[prev].Y - bestY)
		if dist > 5 && absInt32(pts[prev].X-bestX) <= 20*dist {
			break
		}
		bestSegFirst = prev
		if tags[prev]&1 != 0 {
			bestOnFirst = prev
			if bestOnLast < 0 {
				bestOnLast = prev
			}
		}
		if prev == bestPoint {
			break
		}
	}
	for {
		if next < bestContourLast {
			next++
		} else {
			next = bestContourFirst
		}
		dist = absInt32(pts[next].Y - bestY)
		if dist > 5 && absInt32(pts[next].X-bestX) <= 20*dist {
			break
		}
		bestSegLast = next
		if tags[next]&1 != 0 {
			bestOnLast = next
			if bestOnFirst < 0 {
				bestOnFirst = next
			}
		}
		if next == bestPoint {
			break
		}
	}

	// AF_LATIN_IS_LONG_BLUE (aflatin.c:639-816), e.g. Hebrew top blue zone.
	if isLong {
		lengthThreshold := upm / 25
		dist = absInt32(pts[bestSegLast].X - pts[bestSegFirst].X)
		if dist < lengthThreshold && bestSegLast-bestSegFirst+2 <= bestContourLast-bestContourFirst {
			heightThreshold := upm / 4
			prevDir := bestPoint
			for {
				if prevDir > bestContourFirst {
					prevDir--
				} else {
					prevDir = bestContourLast
				}
				if pts[prevDir].X != bestX {
					break
				}
				if prevDir == bestPoint {
					break
				}
			}
			if prevDir == bestPoint {
				return 0, false, ascFU, descFU, false
			}
			left2right := pts[prevDir].X < pts[bestPoint].X

			first := bestSegLast
			curLast := first
			hit := false
			pFirst := 0
			pLast := 0
			for {
				if !hit {
					first = curLast
					if tags[first]&1 != 0 {
						pFirst = first
						pLast = first
					} else {
						pFirst = -1
						pLast = -1
					}
					hit = true
				}
				if curLast < bestContourLast {
					curLast++
				} else {
					curLast = bestContourFirst
				}
				if absInt32(bestY-pts[first].Y) > heightThreshold {
					hit = false
					if curLast == bestSegFirst {
						break
					}
					continue
				}
				dist = absInt32(pts[curLast].Y - pts[first].Y)
				if dist > 5 && absInt32(pts[curLast].X-pts[first].X) <= 20*dist {
					hit = false
					if curLast == bestSegFirst {
						break
					}
					continue
				}
				if tags[curLast]&1 != 0 {
					pLast = curLast
					if pFirst < 0 {
						pFirst = curLast
					}
				}
				l2r := pts[first].X < pts[curLast].X
				d := absInt32(pts[curLast].X - pts[first].X)
				if l2r == left2right && d >= lengthThreshold {
					for {
						if curLast < bestContourLast {
							curLast++
						} else {
							curLast = bestContourFirst
						}
						d2 := absInt32(pts[curLast].Y - pts[first].Y)
						if d2 > 5 && absInt32(pts[curLast].X-pts[first].X) <= 20*d2 {
							if curLast > bestContourFirst {
								curLast--
							} else {
								curLast = bestContourLast
							}
							break
						}
						pLast = curLast
						if tags[curLast]&1 != 0 {
							pLast = curLast
							if pFirst < 0 {
								pFirst = curLast
							}
						}
						if curLast == bestSegFirst {
							break
						}
					}
					bestY = pts[first].Y
					bestSegFirst = first
					bestSegLast = curLast
					bestOnFirst = pFirst
					bestOnLast = pLast
					break
				}
				if curLast == bestSegFirst {
					break
				}
			}
		}
	}

	if bestOnFirst >= 0 && bestOnLast >= 0 && absInt32(pts[bestOnLast].X-pts[bestOnFirst].X) > flatThreshold {
		isRound = false
	} else {
		isRound = (tags[bestSegFirst]&1 == 0) || (tags[bestSegLast]&1 == 0)
	}
	if isRound && isNeutral {
		return 0, true, ascFU, descFU, false
	}
	return bestY, isRound, ascFU, descFU, true
}

// computeScriptStdHWFUnitsLocked implements FreeType 2.13.2's aflatin.c
// af_latin_metrics_init_widths for AF_DIMENSION_VERT using the script's
// standard character list (e.g. "oO0" for Latin, "لحـ" for Arabic, "ם" for Hebrew).
func (f *Face) computeScriptStdHWFUnitsLocked(standardChars string) (stdHW int32, maxHW int32) {
	upm := int32(f.GetUnitsPerEm())
	fallback := (50 * upm) / 2048
	if f.cmap == nil || upm <= 0 {
		return fallback, 0
	}
	gid := 0
	for _, ch := range standardChars {
		g := int(f.cmap.Lookup(ch))
		if g > 0 && g < f.GetNumGlyphs() {
			gid = g
			break
		}
	}
	if gid <= 0 {
		return fallback, 0
	}
	res, err := f.loadGlyphInternal(gid, api.LoadNoScale|api.LoadNoHinting)
	if err != nil || res.outline == nil || res.realPointCount <= 0 || len(res.outline.Contours) == 0 {
		return fallback, 0
	}
	rawPts := res.outline.Points[:res.realPointCount]
	fuPts := make([]api.Vector, len(rawPts))
	for i, p := range rawPts {
		fuPts[i] = api.Vector{X: p.X >> 6, Y: p.Y >> 6}
	}
	return autofit.ComputeStandardHorzWidthsFU(fuPts, res.outline.Tags[:res.realPointCount], res.outline.Contours, upm)
}

const (
	afStyleUnassigned      uint8 = 0
	afStyleArabic          uint8 = 1
	afStyleArabicNonBase   uint8 = 2
	afStyleCyrillic        uint8 = 3
	afStyleCyrillicNonBase uint8 = 4
	afStyleGreek           uint8 = 5
	afStyleGreekNonBase    uint8 = 6
	afStyleHebrew          uint8 = 7
	afStyleHebrewNonBase   uint8 = 8
	afStyleLatin           uint8 = 9
	afStyleLatinNonBase    uint8 = 10
	afStyleFallbackCJK     uint8 = 11 // FreeType AF_STYLE_FALLBACK = AF_STYLE_HANI_DFLT (af_cjk)
	afStyleDummy           uint8 = 12 // FreeType AF_STYLE_NONE_DFLT (af_dummy: no hinting)
)

type unicodeRange struct {
	first rune
	last  rune
}

func afTag(a, b, c, d byte) uint32 {
	return uint32(a)<<24 | uint32(b)<<16 | uint32(c)<<8 | uint32(d)
}

// FreeType 2.13.2 src/autofit/afranges.c af_arab_uniranges / nonbase.
var afArabicUniRanges = []unicodeRange{
	{0x0600, 0x06FF},
	{0x0750, 0x07FF},
	{0x08A0, 0x08FF},
	{0xFB50, 0xFDFF},
	{0xFE70, 0xFEFF},
	{0x1EE00, 0x1EEFF},
}

var afArabicNonBaseUniRanges = []unicodeRange{
	{0x0600, 0x0605},
	{0x0610, 0x061A},
	{0x064B, 0x065F},
	{0x0670, 0x0670},
	{0x06D6, 0x06DC},
	{0x06DF, 0x06E4},
	{0x06E7, 0x06E8},
	{0x06EA, 0x06ED},
	{0x08D3, 0x08FF},
	{0xFBB2, 0xFBC1},
	{0xFE70, 0xFE70},
	{0xFE72, 0xFE72},
	{0xFE74, 0xFE74},
	{0xFE76, 0xFE76},
	{0xFE78, 0xFE78},
	{0xFE7A, 0xFE7A},
	{0xFE7C, 0xFE7C},
	{0xFE7E, 0xFE7E},
}

// FreeType 2.13.2 src/autofit/afranges.c af_cyrl_uniranges / nonbase.
var afCyrillicUniRanges = []unicodeRange{
	{0x0400, 0x04FF},
	{0x0500, 0x052F},
	{0x2DE0, 0x2DFF},
	{0xA640, 0xA69F},
	{0x1C80, 0x1C8F},
}

var afCyrillicNonBaseUniRanges = []unicodeRange{
	{0x0483, 0x0489},
	{0x2DE0, 0x2DFF},
	{0xA66F, 0xA67F},
	{0xA69E, 0xA69F},
}

// FreeType 2.13.2 src/autofit/afranges.c af_grek_uniranges / nonbase.
var afGreekUniRanges = []unicodeRange{
	{0x0370, 0x03FF},
	{0x1F00, 0x1FFF},
}

var afGreekNonBaseUniRanges = []unicodeRange{
	{0x037A, 0x037A},
	{0x0384, 0x0385},
	{0x1FBD, 0x1FC1},
	{0x1FCD, 0x1FCF},
	{0x1FDD, 0x1FDF},
	{0x1FED, 0x1FEF},
	{0x1FFD, 0x1FFE},
}

// FreeType 2.13.2 src/autofit/afranges.c af_hebr_uniranges / nonbase.
var afHebrewUniRanges = []unicodeRange{
	{0x0590, 0x05FF},
	{0xFB1D, 0xFB4F},
}

var afHebrewNonBaseUniRanges = []unicodeRange{
	{0x0591, 0x05BF},
	{0x05C1, 0x05C2},
	{0x05C4, 0x05C5},
	{0x05C7, 0x05C7},
	{0xFB1E, 0xFB1E},
}

// FreeType 2.13.2 src/autofit/afranges.c af_latn_uniranges / nonbase.
var afLatinUniRanges = []unicodeRange{
	{0x0020, 0x007F},
	{0x00A0, 0x00A9},
	{0x00AB, 0x00B1},
	{0x00B4, 0x00B8},
	{0x00BB, 0x00FF},
	{0x0100, 0x017F},
	{0x0180, 0x024F},
	{0x0250, 0x02AF},
	{0x02B9, 0x02DF},
	{0x02E5, 0x02FF},
	{0x0300, 0x036F},
	{0x1AB0, 0x1ABE},
	{0x1D00, 0x1D2B},
	{0x1D6B, 0x1D77},
	{0x1D79, 0x1D7F},
	{0x1D80, 0x1D9A},
	{0x1DC0, 0x1DFF},
	{0x1E00, 0x1EFF},
	{0x2000, 0x206F},
	{0x20A0, 0x20B8},
	{0x20BA, 0x20CF},
	{0x2150, 0x218F},
	{0x2C60, 0x2C7B},
	{0x2C7E, 0x2C7F},
	{0x2E00, 0x2E7F},
	{0xA720, 0xA76F},
	{0xA771, 0xA7F7},
	{0xA7FA, 0xA7FF},
	{0xAB30, 0xAB5B},
	{0xAB60, 0xAB6F},
	{0xFB00, 0xFB06},
	{0x1D400, 0x1D7FF},
}

var afLatinNonBaseUniRanges = []unicodeRange{
	{0x005E, 0x0060},
	{0x007E, 0x007E},
	{0x00A8, 0x00A9},
	{0x00AE, 0x00B0},
	{0x00B4, 0x00B4},
	{0x00B8, 0x00B8},
	{0x00BC, 0x00BE},
	{0x02B9, 0x02DF},
	{0x02E5, 0x02FF},
	{0x0300, 0x036F},
	{0x1AB0, 0x1ABE},
	{0x1DC0, 0x1DFF},
	{0x2017, 0x2017},
	{0x203E, 0x203E},
	{0xA788, 0xA788},
	{0xA7F8, 0xA7FA},
}

func (f *Face) ensureAFGlyphStylesLocked() []uint8 {
	if f.afStylesReady {
		return f.afGlyphStyles
	}
	f.afStylesReady = true
	if f.cmap == nil {
		return nil
	}
	numGlyphs := f.GetNumGlyphs()
	if numGlyphs <= 0 {
		return nil
	}
	styles := make([]uint8, numGlyphs)
	markRange := func(ranges []unicodeRange, style uint8) {
		for _, rng := range ranges {
			for r := rng.first; r <= rng.last; r++ {
				gid := int(f.cmap.Lookup(r))
				if gid > 0 && gid < numGlyphs && styles[gid] == afStyleUnassigned {
					styles[gid] = style
				}
			}
		}
	}
	overrideNonBase := func(ranges []unicodeRange, baseStyle, nonBaseStyle uint8) {
		for _, rng := range ranges {
			for r := rng.first; r <= rng.last; r++ {
				gid := int(f.cmap.Lookup(r))
				if gid > 0 && gid < numGlyphs && styles[gid] == baseStyle {
					styles[gid] = nonBaseStyle
				}
			}
		}
	}

	// Pass 1: Unicode cmap ranges in FreeType afstyles.h alphabetical script order.
	markRange(afArabicUniRanges, afStyleArabic)
	overrideNonBase(afArabicNonBaseUniRanges, afStyleArabic, afStyleArabicNonBase)
	markRange(afCyrillicUniRanges, afStyleCyrillic)
	overrideNonBase(afCyrillicNonBaseUniRanges, afStyleCyrillic, afStyleCyrillicNonBase)
	markRange(afGreekUniRanges, afStyleGreek)
	overrideNonBase(afGreekNonBaseUniRanges, afStyleGreek, afStyleGreekNonBase)
	markRange(afHebrewUniRanges, afStyleHebrew)
	overrideNonBase(afHebrewNonBaseUniRanges, afStyleHebrew, afStyleHebrewNonBase)
	markRange(afLatinUniRanges, afStyleLatin)
	overrideNonBase(afLatinNonBaseUniRanges, afStyleLatin, afStyleLatinNonBase)

	// Pass 2: OpenType GSUB default-feature coverage in FreeType afglobal.c:239-249
	// alphabetical script order, followed by DFLT for the default script (Latin).
	if f.gsub != nil {
		markGSUB := func(tags []uint32, style uint8) {
			for _, gid := range f.gsub.CollectOutputGlyphsForScripts(tags) {
				if gid > 0 && gid < numGlyphs && styles[gid] == afStyleUnassigned {
					styles[gid] = style
				}
			}
		}
		markGSUB([]uint32{afTag('a', 'r', 'a', 'b')}, afStyleArabic)
		markGSUB([]uint32{afTag('c', 'y', 'r', 'l')}, afStyleCyrillic)
		markGSUB([]uint32{afTag('g', 'r', 'e', 'k')}, afStyleGreek)
		markGSUB([]uint32{afTag('h', 'e', 'b', 'r')}, afStyleHebrew)
		markGSUB([]uint32{afTag('l', 'a', 't', 'n')}, afStyleLatin)
		markGSUB([]uint32{afTag('D', 'F', 'L', 'T'), afTag('d', 'f', 'l', 't')}, afStyleLatin)
	}

	// Pass 3: Unassigned glyphs fall back to AF_STYLE_FALLBACK (AF_STYLE_HANI_DFLT / af_cjk),
	// matching FreeType afglobal.c:266-279.
	for i := 0; i < numGlyphs; i++ {
		if styles[i] == afStyleUnassigned {
			styles[i] = afStyleFallbackCJK
		}
	}

	f.afGlyphStyles = styles
	return styles
}

func (f *Face) afStyleForGlyphLocked(glyphIndex int) uint8 {
	if f.cmap == nil {
		return afStyleLatin
	}
	styles := f.ensureAFGlyphStylesLocked()
	if glyphIndex <= 0 || glyphIndex >= len(styles) {
		return afStyleFallbackCJK
	}
	return styles[glyphIndex]
}

type afBlueSpec struct {
	chars     string
	isTop     bool
	isLong    bool
	isNeutral bool
	isCap     bool
	isAsc     bool
	isXHeight bool
	isBase    bool
}

func (f *Face) buildScriptBluesLocked(specs []afBlueSpec, fallbackOS2 bool) []latinBlueZoneFU {
	var blues []latinBlueZoneFU
	for _, spec := range specs {
		var flats, rounds []int32
		var ascender, descender int32
		for _, ch := range spec.chars {
			if y, isRound, asc, desc, ok := f.glyphExtremumFUnits(ch, spec.isTop, spec.isLong, spec.isNeutral); ok {
				if asc > ascender {
					ascender = asc
				}
				if desc < descender {
					descender = desc
				}
				if isRound {
					rounds = append(rounds, y)
				} else {
					flats = append(flats, y)
				}
			}
		}
		if len(flats) == 0 && len(rounds) == 0 {
			if fallbackOS2 && spec.isXHeight && f.hasBaseOS2 && f.os2.SxHeight > 0 {
				flats = append(flats, int32(f.os2.SxHeight))
			} else if fallbackOS2 && spec.isCap && f.hasBaseOS2 && f.os2.SCapHeight > 0 {
				flats = append(flats, int32(f.os2.SCapHeight))
			} else {
				continue
			}
		}
		var ref, shoot int32
		if len(flats) == 0 {
			ref, _ = medianInt32(rounds)
			shoot = ref
		} else if len(rounds) == 0 {
			ref, _ = medianInt32(flats)
			shoot = ref
		} else {
			ref, _ = medianInt32(flats)
			shoot, _ = medianInt32(rounds)
		}
		if shoot != ref {
			overRef := shoot > ref
			if spec.isTop != overRef {
				ref = (shoot + ref) / 2
				shoot = ref
			}
		}
		blues = append(blues, latinBlueZoneFU{
			ref:       ref,
			shoot:     shoot,
			ascender:  ascender,
			descender: descender,
			isTop:     spec.isTop,
			isNeutral: spec.isNeutral,
			isXHeight: spec.isXHeight,
			isCap:     spec.isCap,
			isAsc:     spec.isAsc,
			isBase:    spec.isBase,
		})
	}

	// Ensure blue zones do not overlap (aflatin.c:978-1031).
	if len(blues) > 1 {
		sorted := make([]*latinBlueZoneFU, len(blues))
		for i := range blues {
			sorted[i] = &blues[i]
		}
		for i := 1; i < len(sorted); i++ {
			for j := i; j > 0; j-- {
				var a, b int32
				if sorted[j-1].isTop {
					a = sorted[j-1].ref
				} else {
					a = sorted[j-1].shoot
				}
				if sorted[j].isTop {
					b = sorted[j].ref
				} else {
					b = sorted[j].shoot
				}
				if b >= a {
					break
				}
				sorted[j], sorted[j-1] = sorted[j-1], sorted[j]
			}
		}
		for i := 0; i < len(sorted)-1; i++ {
			var a, b *int32
			if sorted[i].isTop {
				a = &sorted[i].shoot
			} else {
				a = &sorted[i].ref
			}
			if sorted[i+1].isTop {
				b = &sorted[i+1].shoot
			} else {
				b = &sorted[i+1].ref
			}
			if *a > *b {
				*a = *b
			}
		}
	}

	return blues
}

func (f *Face) ensureArabicBluesLocked() []latinBlueZoneFU {
	if f.arabicBluesDone {
		return f.arabicBlues
	}
	f.arabicBluesDone = true
	f.arabicBlues = f.buildScriptBluesLocked([]afBlueSpec{
		{chars: "اإلكطظ", isTop: true},
		{chars: "تثطظك", isTop: false, isBase: true},
		{chars: "ـ", isTop: false, isNeutral: true},
	}, false)
	f.arabicStdHWFU, f.arabicMaxHWFU = f.computeScriptStdHWFUnitsLocked("لحـ")
	return f.arabicBlues
}

func (f *Face) ensureCyrillicBluesLocked() []latinBlueZoneFU {
	if f.cyrillicBluesDone {
		return f.cyrillicBlues
	}
	f.cyrillicBluesDone = true
	f.cyrillicBlues = f.buildScriptBluesLocked([]afBlueSpec{
		{chars: "БВЕПЗОСЭ", isTop: true, isCap: true},
		{chars: "БВЕШЗОСЭ", isTop: false, isBase: true},
		{chars: "хпншезос", isTop: true, isXHeight: true},
		{chars: "хпншезос", isTop: false, isBase: true},
		{chars: "руф", isTop: false},
	}, false)
	f.cyrillicStdHWFU, f.cyrillicMaxHWFU = f.computeScriptStdHWFUnitsLocked("оО")
	return f.cyrillicBlues
}

func (f *Face) ensureGreekBluesLocked() []latinBlueZoneFU {
	if f.greekBluesDone {
		return f.greekBlues
	}
	f.greekBluesDone = true
	f.greekBlues = f.buildScriptBluesLocked([]afBlueSpec{
		{chars: "ΓΒΕΖΘΟΩ", isTop: true, isCap: true},
		{chars: "ΒΔΖΞΘΟ", isTop: false, isBase: true},
		{chars: "βθδζλξ", isTop: true},
		{chars: "αειοπστω", isTop: true, isXHeight: true},
		{chars: "αειοπστω", isTop: false, isBase: true},
		{chars: "βγημρφχψ", isTop: false},
	}, false)
	f.greekStdHWFU, f.greekMaxHWFU = f.computeScriptStdHWFUnitsLocked("οΟ")
	return f.greekBlues
}

func (f *Face) ensureHebrewBluesLocked() []latinBlueZoneFU {
	if f.hebrewBluesDone {
		return f.hebrewBlues
	}
	f.hebrewBluesDone = true
	f.hebrewBlues = f.buildScriptBluesLocked([]afBlueSpec{
		{chars: "בדהחךכםס", isTop: true, isLong: true},
		{chars: "בטכםסצ", isTop: false, isBase: true},
		{chars: "קךןףץ", isTop: false},
	}, false)
	f.hebrewStdHWFU, f.hebrewMaxHWFU = f.computeScriptStdHWFUnitsLocked("ם")
	return f.hebrewBlues
}

func (f *Face) ensureLatinBluesLocked() []latinBlueZoneFU {
	if f.latinBluesReady {
		return f.latinBlues
	}
	f.latinBluesReady = true

	// FreeType 2.13.2 afblue.dat AF_BLUE_STRINGSET_LATN defines 6 vertical
	// alignment zones in this exact order:
	//   0: CAPITAL_TOP    ("THEZOCQS")
	//   1: CAPITAL_BOTTOM ("HEZLOCUS")
	//   2: SMALL_F_TOP    ("fijkdbh")
	//   3: SMALL_TOP      ("uvxzoesc") [x-height adjustment zone]
	//   4: SMALL_BOTTOM   ("nrxzoesc")
	//   5: SMALL_MINOR    ("pqgjy")    [descender zone]
	f.latinBlues = f.buildScriptBluesLocked([]afBlueSpec{
		{chars: "THEZOCQS", isTop: true, isCap: true},
		{chars: "HEZLOCUS", isTop: false, isBase: true},
		{chars: "fijkdbh", isTop: true, isAsc: true},
		{chars: "uvxzoesc", isTop: true, isXHeight: true},
		{chars: "nrxzoesc", isTop: false, isBase: true},
		{chars: "pqgjy", isTop: false},
	}, false)
	f.latinStdHWFU, f.latinMaxHWFU = f.computeScriptStdHWFUnitsLocked("oO0")
	f.latinHasMaxHW = true
	return f.latinBlues
}

func mulDivRound(a, b, c int32) int32 {
	if c == 0 {
		return 0
	}
	num := int64(a) * int64(b)
	den := int64(c)
	if den < 0 {
		num = -num
		den = -den
	}
	if num >= 0 {
		return int32((num + den/2) / den)
	}
	return -int32((-num + den/2) / den)
}

func (f *Face) lightFontMetricsLocked(glyphIndex int) (*autofit.LightFontMetrics, int32) {
	if glyphIndex <= 0 || f.yScale266 == 0 {
		return nil, f.yScale266
	}
	style := f.afStyleForGlyphLocked(glyphIndex)
	switch style {
	case afStyleFallbackCJK:
		return nil, f.yScale266
	case afStyleDummy:
		return &autofit.LightFontMetrics{DisableHinting: true}, f.yScale266
	}
	var bluesFU []latinBlueZoneFU
	var stdHWFU, maxHWFU int32
	hasMaxHW := false
	skipBlues := false
	switch style {
	case afStyleLatinNonBase:
		bluesFU = f.ensureLatinBluesLocked()
		stdHWFU, maxHWFU, hasMaxHW = f.latinStdHWFU, f.latinMaxHWFU, f.latinHasMaxHW
		skipBlues = true
	case afStyleArabic:
		bluesFU = f.ensureArabicBluesLocked()
		stdHWFU, maxHWFU, hasMaxHW = f.arabicStdHWFU, f.arabicMaxHWFU, true
	case afStyleArabicNonBase:
		bluesFU = f.ensureArabicBluesLocked()
		stdHWFU, maxHWFU, hasMaxHW = f.arabicStdHWFU, f.arabicMaxHWFU, true
		skipBlues = true
	case afStyleCyrillic:
		bluesFU = f.ensureCyrillicBluesLocked()
		stdHWFU, maxHWFU, hasMaxHW = f.cyrillicStdHWFU, f.cyrillicMaxHWFU, true
	case afStyleCyrillicNonBase:
		bluesFU = f.ensureCyrillicBluesLocked()
		stdHWFU, maxHWFU, hasMaxHW = f.cyrillicStdHWFU, f.cyrillicMaxHWFU, true
		skipBlues = true
	case afStyleGreek:
		bluesFU = f.ensureGreekBluesLocked()
		stdHWFU, maxHWFU, hasMaxHW = f.greekStdHWFU, f.greekMaxHWFU, true
	case afStyleGreekNonBase:
		bluesFU = f.ensureGreekBluesLocked()
		stdHWFU, maxHWFU, hasMaxHW = f.greekStdHWFU, f.greekMaxHWFU, true
		skipBlues = true
	case afStyleHebrew:
		bluesFU = f.ensureHebrewBluesLocked()
		stdHWFU, maxHWFU, hasMaxHW = f.hebrewStdHWFU, f.hebrewMaxHWFU, true
	case afStyleHebrewNonBase:
		bluesFU = f.ensureHebrewBluesLocked()
		stdHWFU, maxHWFU, hasMaxHW = f.hebrewStdHWFU, f.hebrewMaxHWFU, true
		skipBlues = true
	default:
		bluesFU = f.ensureLatinBluesLocked()
		stdHWFU, maxHWFU, hasMaxHW = f.latinStdHWFU, f.latinMaxHWFU, f.latinHasMaxHW
	}
	if len(bluesFU) == 0 {
		if f.cmap == nil || f.GetNumGlyphs() <= 4 {
			return nil, f.yScale266
		}
		// Match FreeType aflatin.c:1038-1057: when a Latin-class script has no
		// blue zones in the font (e.g. a subsetted WOFF2 whose GSUB retains a
		// `cyrl` or `arab` script record without those glyphs), hinting is
		// disabled (AF_STYLE_NONE_DFLT / af_dummy).
		return &autofit.LightFontMetrics{DisableHinting: true}, f.yScale266
	}

	// Match FreeType aflatin.c af_latin_metrics_scale_dim:
	// Adjust y_scale so the x-height overshoot (shoot) rounds with the +40 bias
	// to an integer pixel, abandoning excessive scaling (> 2px over max_height).
	adjYScale := f.yScale266
	var scaleNum, scaleDen int32
	upm := int32(f.GetUnitsPerEm())
	for _, b := range bluesFU {
		if !b.isXHeight || b.shoot <= 0 {
			continue
		}
		scaledX := ftmath.MulFix(b.shoot, f.yScale266)
		fittedX := (scaledX + 40) &^ 63
		if scaledX > 0 && fittedX > 0 {
			if fittedX != scaledX {
				newScale := mulDivRound(f.yScale266, fittedX, scaledX)
				maxHeight := upm
				for _, bz := range bluesFU {
					if bz.ascender > maxHeight {
						maxHeight = bz.ascender
					}
					if -bz.descender > maxHeight {
						maxHeight = -bz.descender
					}
				}
				dist := absInt32(ftmath.MulFix(maxHeight, newScale-f.yScale266))
				if dist&^127 == 0 {
					adjYScale = newScale
					scaleNum = fittedX
					scaleDen = scaledX
				}
			} else {
				scaleNum = fittedX
				scaleDen = scaledX
			}
		}
		break
	}

	zones := make([]autofit.LightBlueZone, 0, len(bluesFU))
	if !skipBlues {
		for _, b := range bluesFU {
			// Match FreeType af_latin_metrics_scale_dim (aflatin.c:1370-1427):
			// a blue zone is active iff |MulFix(ref - shoot, scale)| <= 48.
			dist := ftmath.MulFix(b.ref-b.shoot, adjYScale)
			if dist > 48 || dist < -48 {
				continue
			}
			delta2 := absInt32(dist)
			if delta2 < 32 {
				delta2 = 0
			} else if delta2 < 48 {
				delta2 = 32
			} else {
				delta2 = 64
			}
			if dist < 0 {
				delta2 = -delta2
			}

			ref26 := ftmath.MulFix(b.ref, adjYScale)
			shoot26 := ftmath.MulFix(b.shoot, adjYScale)
			fitted := roundToPixel26Dot6(ref26)
			zones = append(zones, autofit.LightBlueZone{
				Ref:            ref26,
				Shoot:          shoot26,
				Fitted:         fitted,
				ShootFitted:    fitted - delta2,
				RefFU:          b.ref,
				ShootFU:        b.shoot,
				HasShootFitted: true,
				IsTop:          b.isTop,
				IsNeutral:      b.isNeutral,
				IsXHeight:      b.isXHeight,
			})
		}
	}

	var stdHW26 int32
	if stdHWFU > 0 {
		stdHW26 = ftmath.MulFix(stdHWFU, adjYScale)
	}

	return &autofit.LightFontMetrics{
		BlueZones:     zones,
		StdHW26:       stdHW26,
		StdHWFU:       stdHWFU,
		MaxHWFU:       maxHWFU,
		HasMaxHWFU:    hasMaxHW,
		UnitsPerEm:    upm,
		XScaleFix:     f.xScale266,
		YScaleNum:     scaleNum,
		YScaleDen:     scaleDen,
		YScaleFix:     adjYScale,
		UseLatinStyle: true,
	}, adjYScale
}

func outlineBounds(outline *core.Outline, realPoints int) (minX, minY, maxX, maxY int32, ok bool) {
	realPoints = clampRealPointCount(realPoints, outline)
	if realPoints == 0 {
		return 0, 0, 0, 0, false
	}
	minX = outline.Points[0].X
	minY = outline.Points[0].Y
	maxX = minX
	maxY = minY
	for i := 1; i < realPoints; i++ {
		p := outline.Points[i]
		if p.X < minX {
			minX = p.X
		}
		if p.Y < minY {
			minY = p.Y
		}
		if p.X > maxX {
			maxX = p.X
		}
		if p.Y > maxY {
			maxY = p.Y
		}
	}
	return minX, minY, maxX, maxY, true
}

func floor26Dot6(v int32) int32 {
	if v >= 0 {
		return v >> 6
	}
	return -int32((int64(-v) + 63) >> 6)
}

func ceil26Dot6(v int32) int32 {
	return -floor26Dot6(-v)
}

func (f *Face) loadGlyphInternal(glyphIndex int, loadFlags int) (glyphLoadResult, error) {
	var ctx glyphLoadContext
	return f.loadGlyphInternalWithContext(glyphIndex, loadFlags, &ctx)
}

func (f *Face) loadGlyphInternalWithContext(glyphIndex int, loadFlags int, ctx *glyphLoadContext) (glyphLoadResult, error) {
	if glyphIndex < 0 || glyphIndex >= f.GetNumGlyphs() {
		return glyphLoadResult{}, fmt.Errorf("glyph index %d out of range", glyphIndex)
	}
	if ctx == nil {
		ctx = &glyphLoadContext{}
	}
	if ctx.depth > maxCompositeGlyphDepth {
		return glyphLoadResult{}, fmt.Errorf("composite glyph depth exceeded at glyph %d", glyphIndex)
	}
	if !ctx.active.enter(glyphIndex) {
		return glyphLoadResult{}, fmt.Errorf("composite glyph cycle references glyph %d", glyphIndex)
	}
	defer ctx.active.leave(glyphIndex)

	absOffset, length, err := f.readLocaRange(glyphIndex)
	if err != nil {
		return glyphLoadResult{}, err
	}
	if length == 0 {
		// Empty glyph
		return glyphLoadResult{outline: &core.Outline{}}, nil
	}
	if length < glyphHeaderSize {
		return glyphLoadResult{}, fmt.Errorf("glyph %d is too short: %d bytes", glyphIndex, length)
	}

	var data []byte
	compScratchBase := -1
	if bs, ok := f.stream.(bytesStream); ok {
		if raw := bs.Bytes(); raw != nil && absOffset >= 0 && absOffset+length <= int64(len(raw)) {
			data = raw[absOffset : absOffset+length]
		}
	}
	if data == nil {
		// Peek header to distinguish simple vs composite without retaining composite bytes in f.simpleBuf.
		if err := readExactAt(f.stream, f.hdrBuf[:], absOffset); err != nil {
			return glyphLoadResult{}, err
		}
		if int16(binary.BigEndian.Uint16(f.hdrBuf[0:2])) >= 0 {
			n := int(length)
			if cap(f.simpleBuf) < n {
				f.simpleBuf = make([]byte, n)
			} else {
				f.simpleBuf = f.simpleBuf[:n]
			}
			copy(f.simpleBuf[:10], f.hdrBuf[:])
			if n > 10 {
				if err := readExactAt(f.stream, f.simpleBuf[10:n], absOffset+10); err != nil {
					return glyphLoadResult{}, err
				}
			}
			data = f.simpleBuf
			defer func() {
				if cap(f.simpleBuf) > maxRetainedGlyphBuf {
					f.simpleBuf = nil
				}
			}()
		} else {
			n := int(length)
			compScratchBase = len(ctx.compScratch)
			if cap(ctx.compScratch)-compScratchBase < n {
				grown := make([]byte, compScratchBase+n)
				copy(grown, ctx.compScratch)
				ctx.compScratch = grown
			} else {
				ctx.compScratch = ctx.compScratch[:compScratchBase+n]
			}
			buf := ctx.compScratch[compScratchBase : compScratchBase+n]
			copy(buf[:10], f.hdrBuf[:])
			if n > 10 {
				if err := readExactAt(f.stream, buf[10:n], absOffset+10); err != nil {
					ctx.compScratch = ctx.compScratch[:compScratchBase]
					return glyphLoadResult{}, err
				}
			}
			data = buf
			defer func() {
				ctx.compScratch = ctx.compScratch[:compScratchBase]
			}()
		}
	}

	numberOfContours := int16(binary.BigEndian.Uint16(data[0:2]))
	bbox := glyphBBox{
		xMin: int32(int16(binary.BigEndian.Uint16(data[2:4]))),
		yMin: int32(int16(binary.BigEndian.Uint16(data[4:6]))),
		xMax: int32(int16(binary.BigEndian.Uint16(data[6:8]))),
		yMax: int32(int16(binary.BigEndian.Uint16(data[8:10]))),
	}

	if numberOfContours >= 0 {
		return f.parseSimpleGlyphBytes(data, numberOfContours, glyphIndex, loadFlags, bbox)
	}
	return f.parseCompositeGlyphBytes(data, glyphIndex, loadFlags, ctx, bbox)
}

func (f *Face) getPhantomPoints(glyphIndex int, bbox glyphBBox, loadFlags int) [4]api.Vector {
	points := f.getPhantomPointsFUnits(glyphIndex, bbox, false)
	if loadFlags&api.LoadNoScale != 0 {
		return points
	}
	for i := range points {
		points[i].X = f.scale26Dot6X(points[i].X)
		points[i].Y = f.scale26Dot6Y(points[i].Y)
	}
	return points
}

func (f *Face) getPhantomPointsFUnits(glyphIndex int, bbox glyphBBox, knownSimple bool) [4]api.Vector {
	var advance, lsb int32
	var err error
	if knownSimple {
		advance, lsb, err = f.getGlyphMetricsFUnitsDirect(glyphIndex)
	} else {
		advance, lsb, err = f.getGlyphMetricsFUnits(glyphIndex)
	}
	if err != nil {
		advance = 0
		lsb = bbox.xMin
	}
	leftOrigin := bbox.xMin - lsb

	advanceHeight := int32(f.GetUnitsPerEm())
	topOrigin := bbox.yMax
	verticalOriginX := (leftOrigin << 6) + (advance<<6)/2

	if verticalAdvance, topSideBearing, ok := f.verticalMetricsFUnits(glyphIndex); ok {
		advanceHeight = verticalAdvance
		topOrigin = bbox.yMax + topSideBearing
	} else {
		advanceHeight = f.syntheticVerticalAdvanceFUnits()
		topSideBearing := (advanceHeight - (bbox.yMax - bbox.yMin)) / 2
		topOrigin = bbox.yMax + topSideBearing
	}

	return [4]api.Vector{
		{X: leftOrigin << 6, Y: 0},
		{X: (leftOrigin + advance) << 6, Y: 0},
		{X: verticalOriginX, Y: topOrigin << 6},
		{X: verticalOriginX, Y: (topOrigin - advanceHeight) << 6},
	}
}

func (f *Face) verticalMetricsFUnits(glyphIndex int) (advanceHeight int32, topSideBearing int32, ok bool) {
	if !f.hasExplicitVerticalMetrics() {
		return 0, 0, false
	}
	numVMetrics := int(f.vhea.NumOfLongVerMetrics)
	if numVMetrics <= 0 || numVMetrics > len(f.vmtx.VMetrics) {
		return 0, 0, false
	}
	if glyphIndex < numVMetrics {
		advanceHeight = int32(f.vmtx.VMetrics[glyphIndex].AdvanceHeight)
		topSideBearing = int32(f.vmtx.VMetrics[glyphIndex].TopSideBearing)
	} else {
		advanceHeight = int32(f.vmtx.VMetrics[numVMetrics-1].AdvanceHeight)
		tsbIndex := glyphIndex - numVMetrics
		if tsbIndex >= 0 && tsbIndex < len(f.vmtx.TopSideBearings) {
			topSideBearing = int32(f.vmtx.TopSideBearings[tsbIndex])
		}
	}
	if f.varEngine != nil {
		advanceHeight += f.varEngine.GetAdvanceHeightDelta(glyphIndex)
		topSideBearing += f.varEngine.GetTSBDelta(glyphIndex)
	}
	return advanceHeight, topSideBearing, true
}

func (f *Face) vorgOriginYFUnits(glyphIndex int) int32 {
	originY := int32(f.vorg.DefaultVertOriginY)
	metrics := f.vorg.VertOriginYMetrics
	if glyphIndex >= 0 && glyphIndex <= 0xffff && len(metrics) > 0 {
		idx := sort.Search(len(metrics), func(i int) bool {
			return int(metrics[i].GlyphIndex) >= glyphIndex
		})
		if idx < len(metrics) && int(metrics[idx].GlyphIndex) == glyphIndex {
			originY = int32(metrics[idx].VertOriginY)
		}
	}
	if f.varEngine != nil {
		originY += f.varEngine.GetVOrgDelta(glyphIndex)
	}
	return originY
}

func (f *Face) applyGlyphVariation(glyphIndex int, outline *core.Outline) error {
	if f.varEngine == nil || outline == nil {
		return nil
	}
	return f.varEngine.ApplyVariation(glyphIndex, outline)
}

func (f *Face) glyphVariationDeltas(glyphIndex int, points []api.Vector, contours []int) ([]api.Vector, error) {
	if f.varEngine == nil {
		return make([]api.Vector, len(points)), nil
	}
	return f.varEngine.GetGlyphDeltas(glyphIndex, points, contours)
}

func (f *Face) parseSimpleGlyphBytes(data []byte, numberOfContours int16, glyphIndex int, loadFlags int, bbox glyphBBox) (glyphLoadResult, error) {
	if numberOfContours <= 0 {
		return glyphLoadResult{outline: &core.Outline{}}, nil
	}
	nContours := int(numberOfContours)
	instrLenOff := 10 + nContours*2
	if instrLenOff+2 > len(data) {
		return glyphLoadResult{}, io.EOF
	}

	prevEnd := -1
	for i := 0; i < nContours; i++ {
		off := 10 + i*2
		endPt := int(binary.BigEndian.Uint16(data[off : off+2]))
		if i > 0 && endPt < prevEnd {
			return glyphLoadResult{}, fmt.Errorf("simple glyph %d contour end points are not monotonic", glyphIndex)
		}
		prevEnd = endPt
	}
	lastPointIndex := prevEnd
	numPoints := lastPointIndex + 1

	instructionLength := int(binary.BigEndian.Uint16(data[instrLenOff : instrLenOff+2]))
	flagsOffset := instrLenOff + 2 + instructionLength
	if flagsOffset > len(data) {
		return glyphLoadResult{}, io.EOF
	}

	if cap(f.flagBuf) < numPoints {
		f.flagBuf = make([]byte, numPoints)
	}
	flags := f.flagBuf[:numPoints]
	defer func() {
		if cap(f.flagBuf) > maxRetainedFlagBuf {
			f.flagBuf = nil
		}
	}()

	currOffset := flagsOffset
	for i := 0; i < numPoints; {
		if currOffset >= len(data) {
			return glyphLoadResult{}, io.EOF
		}
		flag := data[currOffset]
		currOffset++
		flags[i] = flag
		i++
		if flag&0x08 != 0 { // Repeat flag
			if currOffset >= len(data) {
				return glyphLoadResult{}, io.EOF
			}
			repeatCount := int(data[currOffset])
			currOffset++
			for j := 0; j < repeatCount && i < numPoints; j++ {
				flags[i] = flag
				i++
			}
		}
	}

	outline := &core.Outline{
		Points:   make([]api.Vector, numPoints+4),
		Tags:     make([]byte, numPoints+4),
		Contours: make([]int, nContours),
	}
	if numPoints > 0 && flags[0]&OVERLAP_SIMPLE != 0 {
		outline.Flags |= core.OutlineOverlap
	}
	for i := 0; i < nContours; i++ {
		off := 10 + i*2
		outline.Contours[i] = int(binary.BigEndian.Uint16(data[off : off+2]))
	}

	pts := outline.Points
	tags := outline.Tags
	var lastX int32
	for i := 0; i < numPoints; i++ {
		flag := flags[i]
		tags[i] = flag & 0x01 // Bit 0 is onCurve
		if flag&0x02 != 0 {   // X Short Vector
			if currOffset >= len(data) {
				return glyphLoadResult{}, io.EOF
			}
			val := int32(data[currOffset])
			currOffset++
			if flag&0x10 != 0 {
				lastX += val
			} else {
				lastX -= val
			}
		} else if flag&0x10 == 0 {
			if currOffset+2 > len(data) {
				return glyphLoadResult{}, io.EOF
			}
			val := int16(binary.BigEndian.Uint16(data[currOffset : currOffset+2]))
			currOffset += 2
			lastX += int32(val)
		}
		pts[i].X = lastX << 6
	}

	var lastY int32
	for i := 0; i < numPoints; i++ {
		flag := flags[i]
		if flag&0x04 != 0 { // Y Short Vector
			if currOffset >= len(data) {
				return glyphLoadResult{}, io.EOF
			}
			val := int32(data[currOffset])
			currOffset++
			if flag&0x20 != 0 {
				lastY += val
			} else {
				lastY -= val
			}
		} else if flag&0x20 == 0 {
			if currOffset+2 > len(data) {
				return glyphLoadResult{}, io.EOF
			}
			val := int16(binary.BigEndian.Uint16(data[currOffset : currOffset+2]))
			currOffset += 2
			lastY += int32(val)
		}
		pts[i].Y = lastY << 6
	}

	// Populate phantom points directly in the preallocated tail.
	phantomPoints := f.getPhantomPointsFUnits(glyphIndex, bbox, true)
	copy(pts[numPoints:numPoints+4], phantomPoints[:])

	if f.varEngine != nil {
		if err := f.applyGlyphVariation(glyphIndex, outline); err != nil {
			return glyphLoadResult{}, err
		}
	}

	runHinting := instructionLength > 0 && shouldHintGlyph(loadFlags)
	var unscaledOriginalPoints []api.Vector
	if runHinting {
		unscaledOriginalPoints = copyTTOrusPoints(outline)
	}
	if loadFlags&api.LoadNoScale == 0 {
		f.scaleOutline(outline)
	}

	if runHinting {
		instructions := data[instrLenOff+2 : flagsOffset]
		if err := f.runGlyphProgram(outline, instructions, loadFlags, unscaledOriginalPoints, false); err != nil && loadFlags&api.LoadPedantic != 0 {
			return glyphLoadResult{}, err
		}
	} else if shouldHintGlyph(loadFlags) && !useMinimalSubpixelHinting(loadFlags) && len(outline.Points) >= 4 {
		roundOutlinePhantomPoints(outline.Points)
	}

	result := glyphLoadResult{
		outline:          outline,
		realPointCount:   numPoints,
		metricPointStart: 0,
		metricPointEnd:   numPoints,
		hasBytecodeHints: instructionLength > 0,
	}
	updateGlyphMetricsFromPhantoms(&result)
	return result, nil
}

func (f *Face) parseCompositeGlyphBytes(data []byte, glyphIndex int, loadFlags int, ctx *glyphLoadContext, bbox glyphBBox) (glyphLoadResult, error) {
	currOffset := 10 // skip header (numberOfContours + bounding box)

	if ctx == nil {
		ctx = &glyphLoadContext{}
	}

	var componentTotal int
	var componentDeltas []api.Vector
	var componentHasHints bool
	if f.varEngine != nil {
		var err error
		maxRemaining := maxCompositeGlyphComponents - ctx.componentCount
		if maxRemaining < 0 {
			maxRemaining = 0
		}
		componentTotal, err = countCompositeGlyphComponentsBytes(data, currOffset, maxRemaining)
		if err != nil {
			return glyphLoadResult{}, err
		}
		variationPoints := make([]api.Vector, componentTotal+4)
		componentDeltas, err = f.glyphVariationDeltas(glyphIndex, variationPoints, nil)
		if err != nil {
			return glyphLoadResult{}, err
		}
	}

	var finalOutline *core.Outline
	var instructions []byte
	var metricPhantoms [4]api.Vector
	hasMetricPhantoms := false
	metricPointStart := -1
	metricPointEnd := -1
	componentIndex := 0

	for {
		ctx.componentCount++
		if ctx.componentCount > maxCompositeGlyphComponents {
			return glyphLoadResult{}, fmt.Errorf("composite glyph component limit exceeded at glyph %d", glyphIndex)
		}

		if currOffset+4 > len(data) {
			return glyphLoadResult{}, io.EOF
		}
		flags := binary.BigEndian.Uint16(data[currOffset : currOffset+2])
		subGlyphIndex := binary.BigEndian.Uint16(data[currOffset+2 : currOffset+4])
		currOffset += 4

		var arg1, arg2 int32
		if flags&ARG_1_AND_2_ARE_WORDS != 0 {
			if currOffset+4 > len(data) {
				return glyphLoadResult{}, io.EOF
			}
			w1 := binary.BigEndian.Uint16(data[currOffset : currOffset+2])
			w2 := binary.BigEndian.Uint16(data[currOffset+2 : currOffset+4])
			currOffset += 4
			if flags&ARGS_ARE_XY_VALUES != 0 {
				arg1 = int32(int16(w1))
				arg2 = int32(int16(w2))
			} else {
				arg1 = int32(w1)
				arg2 = int32(w2)
			}
		} else {
			if currOffset+2 > len(data) {
				return glyphLoadResult{}, io.EOF
			}
			v1 := data[currOffset]
			v2 := data[currOffset+1]
			currOffset += 2
			if flags&ARGS_ARE_XY_VALUES != 0 {
				arg1 = int32(int8(v1))
				arg2 = int32(int8(v2))
			} else {
				arg1 = int32(v1)
				arg2 = int32(v2)
			}
		}

		var xx, xy, yx, yy int32
		xx = 1 << 14 // 1.0 in 2.14
		yy = 1 << 14

		if flags&WE_HAVE_A_SCALE != 0 {
			if currOffset+2 > len(data) {
				return glyphLoadResult{}, io.EOF
			}
			scale := int32(int16(binary.BigEndian.Uint16(data[currOffset : currOffset+2])))
			currOffset += 2
			xx = scale
			yy = scale
		} else if flags&WE_HAVE_AN_X_AND_Y_SCALE != 0 {
			if currOffset+4 > len(data) {
				return glyphLoadResult{}, io.EOF
			}
			xx = int32(int16(binary.BigEndian.Uint16(data[currOffset : currOffset+2])))
			yy = int32(int16(binary.BigEndian.Uint16(data[currOffset+2 : currOffset+4])))
			currOffset += 4
		} else if flags&WE_HAVE_A_TWO_BY_TWO != 0 {
			if currOffset+8 > len(data) {
				return glyphLoadResult{}, io.EOF
			}
			xx = int32(int16(binary.BigEndian.Uint16(data[currOffset : currOffset+2])))   // xscale
			yx = int32(int16(binary.BigEndian.Uint16(data[currOffset+2 : currOffset+4]))) // scale01
			xy = int32(int16(binary.BigEndian.Uint16(data[currOffset+4 : currOffset+6]))) // scale10
			yy = int32(int16(binary.BigEndian.Uint16(data[currOffset+6 : currOffset+8]))) // yscale
			currOffset += 8
		}

		ctx.depth++
		subResult, err := f.loadGlyphInternalWithContext(int(subGlyphIndex), loadFlags, ctx)
		ctx.depth--
		if err != nil {
			return glyphLoadResult{}, err
		}
		if subResult.hasBytecodeHints {
			componentHasHints = true
		}
		subOutline := subResult.outline
		if subOutline == nil {
			subOutline = &core.Outline{}
		}
		componentMetricPhantoms, hasComponentMetricPhantoms := copyGlyphPhantoms(subOutline, subResult.realPointCount)

		// Apply transform and initial translation
		isIdentity := xx == 1<<14 && yy == 1<<14 && xy == 0 && yx == 0
		var dx, dy int32
		if flags&ARGS_ARE_XY_VALUES != 0 {
			if flags&SCALED_COMPONENT_OFFSET != 0 && !isIdentity {
				multX := compositeOffsetScale(xx, xy)
				multY := compositeOffsetScale(yx, yy)
				if loadFlags&api.LoadNoScale != 0 {
					dx = ftmath.MulFix(arg1, multX) << 6
					dy = ftmath.MulFix(arg2, multY) << 6
				} else {
					dx = ftmath.MulFix(f.scaleFUnitsX(arg1), multX)
					dy = ftmath.MulFix(f.scaleFUnitsY(arg2), multY)
				}
			} else {
				dx = f.scaleFUnitsXForLoadFlags(arg1, loadFlags)
				dy = f.scaleFUnitsYForLoadFlags(arg2, loadFlags)
			}
			if flags&ROUND_XY_TO_GRID != 0 && shouldHintGlyph(loadFlags) {
				if !useMinimalSubpixelHinting(loadFlags) {
					dx = roundToPixel26Dot6(dx)
				}
				dy = roundToPixel26Dot6(dy)
			}
		}

		subPts := subOutline.Points
		if isIdentity {
			if dx != 0 || dy != 0 {
				for i := range subPts {
					subPts[i].X += dx
					subPts[i].Y += dy
				}
			}
		} else {
			for i := range subPts {
				x := subPts[i].X
				y := subPts[i].Y
				nx := int32((int64(x)*int64(xx) + int64(y)*int64(xy)) >> 14)
				ny := int32((int64(x)*int64(yx) + int64(y)*int64(yy)) >> 14)
				subPts[i].X = nx + dx
				subPts[i].Y = ny + dy
			}
		}

		if flags&ARGS_ARE_XY_VALUES == 0 {
			if finalOutline != nil && arg1 >= 0 && arg2 >= 0 && int(arg1) < len(finalOutline.Points) && int(arg2) < len(subPts) {
				p1 := finalOutline.Points[arg1]
				p2 := subPts[arg2]
				matchDx := p1.X - p2.X
				matchDy := p1.Y - p2.Y
				for i := range subPts {
					subPts[i].X += matchDx
					subPts[i].Y += matchDy
				}
			}
		}
		if componentIndex < len(componentDeltas) {
			delta := componentDeltas[componentIndex]
			vdx := f.scale26Dot6XForLoadFlags(delta.X, loadFlags)
			vdy := f.scale26Dot6YForLoadFlags(delta.Y, loadFlags)
			if vdx != 0 || vdy != 0 {
				for i := range subPts {
					subPts[i].X += vdx
					subPts[i].Y += vdy
				}
			}
		}

		mergePointStart := 0
		if finalOutline != nil {
			mergePointStart = len(finalOutline.Points)
		}
		if flags&USE_MY_METRICS != 0 && subResult.hasMetrics {
			if hasComponentMetricPhantoms {
				metricPhantoms = componentMetricPhantoms
				hasMetricPhantoms = true
				metricPointStart = mergePointStart + subResult.metricPointStart
				metricPointEnd = mergePointStart + subResult.metricPointEnd
			}
		}

		// Strip phantom points from subOutline before merging
		realSubPoints := clampRealPointCount(subResult.realPointCount, subOutline)
		if mergePointStart+realSubPoints > maxGlyphPoints {
			return glyphLoadResult{}, fmt.Errorf("composite glyph point limit exceeded at glyph %d", glyphIndex)
		}
		subOutline.Points = subOutline.Points[:realSubPoints]
		subOutline.Tags = subOutline.Tags[:realSubPoints]

		// Merge into finalOutline
		if finalOutline == nil {
			finalOutline = subOutline
		} else {
			numPoints := len(finalOutline.Points)
			finalOutline.Points = append(finalOutline.Points, subOutline.Points...)
			finalOutline.Tags = append(finalOutline.Tags, subOutline.Tags...)
			for _, c := range subOutline.Contours {
				finalOutline.Contours = append(finalOutline.Contours, c+numPoints)
			}
			finalOutline.Flags |= subOutline.Flags
		}
		if componentIndex == 0 && flags&OVERLAP_COMPOUND != 0 {
			finalOutline.Flags |= core.OutlineOverlap
		}

		if flags&MORE_COMPONENTS == 0 {
			if flags&WE_HAVE_INSTRUCTIONS != 0 {
				if currOffset+2 > len(data) {
					return glyphLoadResult{}, io.EOF
				}
				numInstr := int(binary.BigEndian.Uint16(data[currOffset : currOffset+2]))
				currOffset += 2
				if currOffset+numInstr > len(data) {
					return glyphLoadResult{}, io.EOF
				}
				instructions = data[currOffset : currOffset+numInstr]
			}
			break
		}
		componentIndex++
	}

	if finalOutline == nil {
		finalOutline = &core.Outline{}
	}

	// Append phantom points for the composite glyph
	finalRealPointCount := realPointCount(finalOutline)
	var phantomPoints [4]api.Vector
	if hasMetricPhantoms {
		phantomPoints = metricPhantoms
	} else {
		phantomPoints = f.getPhantomPoints(glyphIndex, bbox, loadFlags)
		metricPointStart = 0
		metricPointEnd = finalRealPointCount
	}
	if len(componentDeltas) >= componentTotal+4 {
		for i := 0; i < 4; i++ {
			delta := componentDeltas[componentTotal+i]
			phantomPoints[i].X += f.scale26Dot6XForLoadFlags(delta.X, loadFlags)
			phantomPoints[i].Y += f.scale26Dot6YForLoadFlags(delta.Y, loadFlags)
		}
	}
	finalOutline.Points = append(finalOutline.Points, phantomPoints[:]...)
	finalOutline.Tags = append(finalOutline.Tags, 0, 0, 0, 0)

	if len(instructions) > 0 && shouldHintGlyph(loadFlags) {
		if err := f.runGlyphProgram(finalOutline, instructions, loadFlags, nil, true); err != nil && loadFlags&api.LoadPedantic != 0 {
			return glyphLoadResult{}, err
		}
	} else if shouldHintGlyph(loadFlags) && !useMinimalSubpixelHinting(loadFlags) && len(finalOutline.Points) >= 4 {
		roundOutlinePhantomPoints(finalOutline.Points)
	}

	result := glyphLoadResult{
		outline:          finalOutline,
		realPointCount:   finalRealPointCount,
		metricPointStart: metricPointStart,
		metricPointEnd:   metricPointEnd,
		hasBytecodeHints: componentHasHints || len(instructions) > 0,
	}
	updateGlyphMetricsFromPhantoms(&result)
	return result, nil
}

func isSafeDecodedImage(img *api.Image) bool {
	if img == nil {
		return false
	}
	const (
		maxDecodedImageDim   = 8192
		maxDecodedImageBytes = 64 << 20
	)
	if img.Width < 0 || img.Height < 0 || img.Width > maxDecodedImageDim || img.Height > maxDecodedImageDim {
		return false
	}
	if len(img.Pixels) > maxDecodedImageBytes {
		return false
	}
	return true
}

func countCompositeGlyphComponentsBytes(data []byte, offset int, maxCount int) (int, error) {
	count := 0
	currOffset := offset
	for {
		if currOffset+4 > len(data) {
			return 0, io.EOF
		}
		flags := binary.BigEndian.Uint16(data[currOffset : currOffset+2])
		currOffset += 4

		if flags&ARG_1_AND_2_ARE_WORDS != 0 {
			currOffset += 4
		} else {
			currOffset += 2
		}

		switch {
		case flags&WE_HAVE_A_SCALE != 0:
			currOffset += 2
		case flags&WE_HAVE_AN_X_AND_Y_SCALE != 0:
			currOffset += 4
		case flags&WE_HAVE_A_TWO_BY_TWO != 0:
			currOffset += 8
		}

		count++
		if maxCount >= 0 && count > maxCount {
			return 0, fmt.Errorf("composite glyph component limit exceeded")
		}
		if flags&MORE_COMPONENTS == 0 {
			return count, nil
		}
	}
}

func compositeOffsetScale(a, b int32) int32 {
	a16 := float64(a << 2)
	b16 := float64(b << 2)
	return int32(math.Round(math.Hypot(a16, b16)))
}

func (f *Face) rememberLoadedMetrics(glyphIndex int, metrics glyphMetrics26Dot6) {
	if f.loadedMetrics == nil {
		f.loadedMetrics = make(map[int]glyphMetrics26Dot6)
	} else if len(f.loadedMetrics) >= maxLoadedMetricsEntries {
		if _, exists := f.loadedMetrics[glyphIndex]; !exists {
			clear(f.loadedMetrics)
		}
	}
	f.loadedMetrics[glyphIndex] = metrics
}

func stripGlyphPhantoms(outline *core.Outline, realPointCount int) *core.Outline {
	if outline == nil {
		return nil
	}
	realPointCount = clampRealPointCount(realPointCount, outline)
	outline.Points = outline.Points[:realPointCount]
	outline.Tags = outline.Tags[:realPointCount]
	return outline
}

func stripGlyphPhantomsAndApplyOrigin(outline *core.Outline, realPointCount int) *core.Outline {
	if outline == nil {
		return nil
	}
	phantoms, ok := copyGlyphPhantoms(outline, realPointCount)
	outline = stripGlyphPhantoms(outline, realPointCount)
	if !ok {
		return outline
	}
	translateOutline(outline, -phantoms[0].X, 0)
	return outline
}

func translateOutline(outline *core.Outline, dx, dy int32) {
	if outline == nil || (dx == 0 && dy == 0) {
		return
	}
	for i := range outline.Points {
		outline.Points[i].X += dx
		outline.Points[i].Y += dy
	}
}

func realPointCount(outline *core.Outline) int {
	if outline == nil || len(outline.Contours) == 0 {
		return 0
	}
	n := outline.Contours[len(outline.Contours)-1] + 1
	return clampRealPointCount(n, outline)
}

func clampRealPointCount(n int, outline *core.Outline) int {
	if outline == nil || n < 0 {
		return 0
	}
	if n > len(outline.Points) {
		return len(outline.Points)
	}
	if n > len(outline.Tags) {
		return len(outline.Tags)
	}
	return n
}

func copyGlyphPhantoms(outline *core.Outline, realPointCount int) ([4]api.Vector, bool) {
	var phantoms [4]api.Vector
	if outline == nil {
		return phantoms, false
	}
	realPointCount = clampRealPointCount(realPointCount, outline)
	if len(outline.Points)-realPointCount < 4 {
		return phantoms, false
	}
	copy(phantoms[:], outline.Points[realPointCount:realPointCount+4])
	return phantoms, true
}

func updateGlyphMetricsFromPhantoms(result *glyphLoadResult) {
	if result == nil || result.outline == nil {
		return
	}
	phantoms, ok := copyGlyphPhantoms(result.outline, result.realPointCount)
	if !ok {
		return
	}
	minX, ok := outlineMinXRange(result.outline, 0, result.realPointCount)
	if !ok {
		return
	}
	result.metrics = glyphMetrics26Dot6{
		advance: phantoms[1].X - phantoms[0].X,
		lsb:     minX - phantoms[0].X,
	}
	result.hasMetrics = true
}

func outlineMinXRange(outline *core.Outline, start, end int) (int32, bool) {
	if outline == nil || start < 0 || end <= start || start >= len(outline.Points) {
		return 0, false
	}
	if end > len(outline.Points) {
		end = len(outline.Points)
	}
	minX := outline.Points[start].X
	for i := start + 1; i < end; i++ {
		if outline.Points[i].X < minX {
			minX = outline.Points[i].X
		}
	}
	return minX, true
}

func (f *Face) GetGlyphSlot() api.GlyphSlot {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.glyphSlot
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
