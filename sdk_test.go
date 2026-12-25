package freetype_test

import (
	"encoding/binary"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"sync"
	"testing"

	freetype "github.com/dh-kam/freetype-go"
	"github.com/dh-kam/freetype-go/api"
	"github.com/dh-kam/freetype-go/autofit"
	"github.com/dh-kam/freetype-go/core"
	"github.com/dh-kam/freetype-go/raster"
	"github.com/dh-kam/freetype-go/sfnt"
)

func TestSDKBuiltInConstructorsAndProfiles(t *testing.T) {
	ftEngine, err := freetype.NewFreeType()
	if err != nil {
		t.Fatalf("NewFreeType() failed: %v", err)
	}
	if got := ftEngine.Config().Profile; got != api.RenderProfileFreeType {
		t.Fatalf("FreeType engine profile = %q, want %q", got, api.RenderProfileFreeType)
	}
	if ftEngine.Renderer() == nil || ftEngine.Renderer().Profile() != api.RenderProfileFreeType {
		t.Fatalf("FreeType renderer profile mismatch: %v", ftEngine.Renderer())
	}
	if ftEngine.System() == nil || api.GetGlyphRenderer(ftEngine.System()) != ftEngine.Renderer() {
		t.Fatal("FreeType system does not expose engine renderer")
	}
	if ftEngine.Library() == nil || len(ftEngine.Library().Drivers()) != 3 {
		t.Fatalf("FreeType library drivers = %d, want 3 (SFNT + Type1 + Bitmap)", len(ftEngine.Library().Drivers()))
	}

	c2dEngine, err := freetype.NewCanvas2D()
	if err != nil {
		t.Fatalf("NewCanvas2D() failed: %v", err)
	}
	if got := c2dEngine.Config().Profile; got != api.RenderProfileCanvas2D {
		t.Fatalf("Canvas2D engine profile = %q, want %q", got, api.RenderProfileCanvas2D)
	}
	if c2dEngine.Renderer() == nil || c2dEngine.Renderer().Profile() != api.RenderProfileCanvas2D {
		t.Fatalf("Canvas2D renderer profile mismatch: %v", c2dEngine.Renderer())
	}
	if c2dEngine.Renderer().SupportsSubpixelPositioning() {
		t.Fatal("Canvas2D default subpixel positioning = true, want false")
	}

	c2dSub, err := freetype.New(api.Canvas2DConfig().With(api.WithSubpixelPositioning(true, 8)))
	if err != nil {
		t.Fatalf("New(Canvas2D + subpixel) failed: %v", err)
	}
	if !c2dSub.Renderer().SupportsSubpixelPositioning() {
		t.Fatal("Canvas2D subpixel positioning = false, want true")
	}
	if c2dRend, ok := c2dSub.Renderer().(*raster.Canvas2DRenderer); !ok || c2dRend.SubpixelPhases() != 8 {
		t.Fatalf("Canvas2D SubpixelPhases() = %v, want 8", c2dSub.Renderer())
	}
	if whole, sub := c2dSub.Renderer().QuantizeSubpixelOffset(8); whole != 0 || sub != 8 {
		t.Fatalf("QuantizeSubpixelOffset(8) with 8 phases = (%d, %d), want (0, 8)", whole, sub)
	}

	zeroEngine, err := freetype.New(api.Config{})
	if err != nil {
		t.Fatalf("New(Config{}) failed: %v", err)
	}
	if zeroEngine.Config() != api.DefaultConfig() {
		t.Fatalf("New(Config{}).Config() = %+v, want %+v", zeroEngine.Config(), api.DefaultConfig())
	}
}

func TestSDKConfigWiresRasterizerAndHinter(t *testing.T) {
	cfg := api.FreeTypeConfig().With(
		api.WithOverlapRender(false),
		api.WithFreeTypeFillRule(false),
		api.WithLCDFilter(api.LCD_FILTER_LIGHT),
		api.WithHintingMode(api.HintingLight),
	)
	eng, err := freetype.New(cfg)
	if err != nil {
		t.Fatalf("New(cfg) failed: %v", err)
	}

	sr, ok := eng.System().Rasterizer().(*raster.SmoothRasterizer)
	if !ok {
		t.Fatalf("rasterizer type = %T, want *raster.SmoothRasterizer", eng.System().Rasterizer())
	}
	if sr.OverlapRender() {
		t.Fatal("OverlapRender() = true, want false when disabled in config")
	}
	if _, ok := eng.System().Hinter().(*autofit.LightHinter); !ok {
		t.Fatalf("hinter type = %T, want *autofit.LightHinter", eng.System().Hinter())
	}

	autoEng, err := freetype.New(api.FreeTypeConfig().With(api.WithHintingMode(api.HintingAuto)))
	if err != nil {
		t.Fatalf("New(HintingAuto) failed: %v", err)
	}
	if _, ok := autoEng.System().Hinter().(*autofit.AutoHinter); !ok {
		t.Fatalf("hinter type = %T, want *autofit.AutoHinter", autoEng.System().Hinter())
	}
}

func TestSDKEngineLoadsRendersCachesAndDecodesWOFF(t *testing.T) {
	ttfBytes := buildTestTTF(t, 1000, 100, -50, 700, 650, 800)
	woffBytes := wrapUncompressedWOFF(ttfBytes)
	ttcBytes := buildTestTTC(ttfBytes, buildTestTTF(t, 2048, 120, 0, 800, 700, 900))

	// Load from bytes, file, stream, WOFF, and TTC across both built-in profiles.
	for _, cfg := range []api.Config{
		api.FreeTypeConfig().With(api.WithGlyphCache(true, 32)),
		api.Canvas2DConfig().With(api.WithGlyphCache(false, 0)),
	} {
		eng, err := freetype.New(cfg)
		if err != nil {
			t.Fatalf("New(%s) failed: %v", cfg.Profile, err)
		}

		face, err := eng.LoadFaceFromBytes(ttfBytes)
		if err != nil {
			t.Fatalf("LoadFaceFromBytes(%s) failed: %v", cfg.Profile, err)
		}
		sfntFace, ok := face.(*sfnt.Face)
		if !ok {
			t.Fatalf("loaded face type = %T, want *sfnt.Face", face)
		}
		if cfg.Cache.Enabled {
			if sfntFace.GlyphCache() == nil || sfntFace.GlyphCache().Capacity() != 32 {
				t.Fatalf("cache capacity = %v, want 32", sfntFace.GlyphCache())
			}
		} else if sfntFace.GlyphCache() != nil {
			t.Fatal("expected nil glyph cache when Cache.Enabled == false")
		}

		if err := face.SetPixelSizes(24, 24); err != nil {
			t.Fatalf("SetPixelSizes failed: %v", err)
		}
		gid, err := face.GetGlyphIndex('A')
		if err != nil || gid != 1 {
			t.Fatalf("GetGlyphIndex('A') = (%d, %v), want (1, nil)", gid, err)
		}
		slot, err := face.LoadGlyph(gid, api.LoadDefault|api.LoadRender)
		if err != nil {
			t.Fatalf("LoadGlyph failed: %v", err)
		}
		if slot == nil || slot.GetBitmap() == nil || slot.GetBitmap().GetWidth() == 0 {
			t.Fatalf("expected rendered bitmap for profile %s", cfg.Profile)
		}

		// File loading (verifying file is readable and closed after load).
		fontPath := filepath.Join(t.TempDir(), "test.ttf")
		if err := os.WriteFile(fontPath, ttfBytes, 0o600); err != nil {
			t.Fatalf("WriteFile failed: %v", err)
		}
		fileFace, err := eng.LoadFaceFromFile(fontPath)
		if err != nil {
			t.Fatalf("LoadFaceFromFile failed: %v", err)
		}
		if err := fileFace.SetPixelSizes(16, 16); err != nil {
			t.Fatalf("fileFace.SetPixelSizes failed: %v", err)
		}
		if _, err := fileFace.LoadGlyph(1, api.LoadDefault|api.LoadRender); err != nil {
			t.Fatalf("fileFace.LoadGlyph failed: %v", err)
		}

		// WOFF auto-decoding.
		woffFace, err := eng.LoadFaceFromBytes(woffBytes)
		if err != nil {
			t.Fatalf("LoadFaceFromBytes(WOFF) failed: %v", err)
		}
		if woffFace.GetUnitsPerEm() != 1000 {
			t.Fatalf("WOFF UnitsPerEm = %d, want 1000", woffFace.GetUnitsPerEm())
		}

		// TTC collection indexing.
		secondFace, err := eng.LoadFaceIndex(core.NewMemoryStream(ttcBytes), 1)
		if err != nil {
			t.Fatalf("LoadFaceIndex(1) failed: %v", err)
		}
		if secondFace.GetUnitsPerEm() != 2048 {
			t.Fatalf("TTC face[1] UnitsPerEm = %d, want 2048", secondFace.GetUnitsPerEm())
		}
	}

	// Disabling WOFF auto-decoding must reject WOFF streams.
	noWOFF, err := freetype.New(api.FreeTypeConfig().With(api.WithAutoDecodeWOFF(false)))
	if err != nil {
		t.Fatalf("New(noWOFF) failed: %v", err)
	}
	if _, err := noWOFF.LoadFaceFromBytes(woffBytes); !errors.Is(err, core.ErrUnknownFontFormat) {
		t.Fatalf("LoadFaceFromBytes(WOFF) with AutoDecodeWOFF=false err = %v, want core.ErrUnknownFontFormat", err)
	}

	// Disabling SFNT driver must reject SFNT streams for both face index 0 and 1.
	noSFNT, err := freetype.New(api.FreeTypeConfig().With(api.WithDrivers(api.DriversConfig{
		EnableSFNT:     false,
		EnableType1:    true,
		EnableBitmap:   false,
		AutoDecodeWOFF: true,
	})))
	if err != nil {
		t.Fatalf("New(noSFNT) failed: %v", err)
	}
	if _, err := noSFNT.LoadFaceFromBytes(ttfBytes); !errors.Is(err, core.ErrUnknownFontFormat) {
		t.Fatalf("LoadFaceFromBytes(TTF) with EnableSFNT=false err = %v, want core.ErrUnknownFontFormat", err)
	}
	if _, err := noSFNT.LoadFaceIndex(core.NewMemoryStream(ttcBytes), 1); !errors.Is(err, core.ErrUnknownFontFormat) {
		t.Fatalf("LoadFaceIndex(1) with EnableSFNT=false err = %v, want core.ErrUnknownFontFormat", err)
	}

	// Error edge cases.
	eng, _ := freetype.NewFreeType()
	if _, err := eng.LoadFace(nil); !errors.Is(err, core.ErrInvalidStream) {
		t.Fatalf("LoadFace(nil) err = %v, want core.ErrInvalidStream", err)
	}
	if _, err := eng.LoadFaceIndex(core.NewMemoryStream(ttfBytes), -1); err == nil {
		t.Fatal("LoadFaceIndex(-1) = nil, want error")
	}
	if _, err := eng.LoadFaceFromFile(filepath.Join(t.TempDir(), "missing.ttf")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("LoadFaceFromFile(missing) err = %v, want os.ErrNotExist", err)
	}
}

func TestFactoryLifecycleValidationAndCustomProfiles(t *testing.T) {
	factory := freetype.NewFactory()
	wantProfiles := []api.RenderProfile{api.RenderProfileCanvas2D, api.RenderProfileFreeType}
	if got := factory.Profiles(); !reflect.DeepEqual(got, wantProfiles) {
		t.Fatalf("NewFactory().Profiles() = %v, want %v", got, wantProfiles)
	}
	if !factory.Has(api.RenderProfileFreeType) || !factory.Has(api.RenderProfileCanvas2D) || factory.Has("unknown") {
		t.Fatal("NewFactory().Has() returned unexpected results")
	}

	// Duplicate Register fails; Replace succeeds.
	if err := factory.Register(api.RenderProfileFreeType, func(cfg api.Config) (freetype.Engine, error) {
		return nil, nil
	}); !errors.Is(err, freetype.ErrProfileExists) {
		t.Fatalf("duplicate Register err = %v, want ErrProfileExists", err)
	}
	if err := factory.Register("", func(cfg api.Config) (freetype.Engine, error) {
		return nil, nil
	}); !errors.Is(err, freetype.ErrInvalidProfile) {
		t.Fatalf("empty profile Register err = %v, want ErrInvalidProfile", err)
	}
	if err := factory.Register("custom", nil); !errors.Is(err, freetype.ErrNilBuilder) {
		t.Fatalf("nil builder Register err = %v, want ErrNilBuilder", err)
	}

	// Empty factory rejects unregistered profiles.
	empty := freetype.NewEmptyFactory()
	if len(empty.Profiles()) != 0 {
		t.Fatalf("NewEmptyFactory().Profiles() = %v, want empty", empty.Profiles())
	}
	if _, err := empty.Create(api.FreeTypeConfig()); !errors.Is(err, freetype.ErrProfileNotFound) {
		t.Fatalf("empty.Create err = %v, want ErrProfileNotFound", err)
	}

	// Custom profile registration + Create / NewSystem / NewRenderer.
	const customProfile api.RenderProfile = "custom-hd"
	customBuilderCalls := 0
	if err := empty.Register(customProfile, func(cfg api.Config) (freetype.Engine, error) {
		customBuilderCalls++
		return freetype.NewFreeType()
	}); err != nil {
		t.Fatalf("empty.Register(custom) failed: %v", err)
	}
	if !empty.Has(customProfile) {
		t.Fatal("empty.Has(custom) = false, want true")
	}

	if _, err := empty.Create(api.Config{Profile: customProfile}); err != nil {
		t.Fatalf("empty.Create(custom) failed: %v", err)
	}
	if sys, err := empty.NewSystem(api.Config{Profile: customProfile}); err != nil || sys == nil {
		t.Fatalf("empty.NewSystem(custom) = (%v, %v), want non-nil system", sys, err)
	}
	if rend, err := empty.NewRenderer(api.Config{Profile: customProfile}); err != nil || rend == nil {
		t.Fatalf("empty.NewRenderer(custom) = (%v, %v), want non-nil renderer", rend, err)
	}
	if customBuilderCalls != 3 {
		t.Fatalf("custom builder calls = %d, want 3", customBuilderCalls)
	}

	// Replace swaps builder cleanly; builder returning nil engine is rejected.
	if err := empty.Replace(customProfile, func(cfg api.Config) (freetype.Engine, error) {
		return nil, nil
	}); err != nil {
		t.Fatalf("empty.Replace(custom) failed: %v", err)
	}
	if _, err := empty.Create(api.Config{Profile: customProfile}); err == nil {
		t.Fatal("Create with nil-returning builder = nil error, want error")
	}

	// Invalid config is rejected before builder lookup.
	badCfg := api.NewConfig(api.WithGlyphCache(true, -10))
	if _, err := factory.Create(badCfg); err == nil {
		t.Fatal("Create(invalidCfg) = nil, want validation error")
	}

	// Nil Factory safety.
	var nilFactory *freetype.Factory
	if nilFactory.Has(api.RenderProfileFreeType) || nilFactory.Profiles() != nil {
		t.Fatal("nil Factory Has/Profiles returned unexpected values")
	}
	if err := nilFactory.Register("x", func(api.Config) (freetype.Engine, error) { return nil, nil }); !errors.Is(err, freetype.ErrNilFactory) {
		t.Fatalf("nil Factory Register err = %v, want ErrNilFactory", err)
	}
	if err := nilFactory.Replace("x", func(api.Config) (freetype.Engine, error) { return nil, nil }); !errors.Is(err, freetype.ErrNilFactory) {
		t.Fatalf("nil Factory Replace err = %v, want ErrNilFactory", err)
	}
	if _, err := nilFactory.Create(api.DefaultConfig()); !errors.Is(err, freetype.ErrNilFactory) {
		t.Fatalf("nil Factory Create err = %v, want ErrNilFactory", err)
	}
}

func TestFactoryConcurrency(t *testing.T) {
	factory := freetype.NewFactory()

	var wg sync.WaitGroup
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func(id int) {
			defer wg.Done()
			profile := api.RenderProfile("concurrent-" + string(rune('a'+id)))
			_ = factory.Register(profile, func(cfg api.Config) (freetype.Engine, error) {
				return freetype.NewFreeType()
			})
			for j := 0; j < 20; j++ {
				_ = factory.Has(profile)
				_ = factory.Profiles()
				if _, err := factory.Create(api.FreeTypeConfig()); err != nil {
					t.Errorf("concurrent Create(FreeType) failed: %v", err)
					return
				}
				if _, err := factory.Create(api.Canvas2DConfig()); err != nil {
					t.Errorf("concurrent Create(Canvas2D) failed: %v", err)
					return
				}
				if _, err := factory.Create(api.Config{Profile: profile}); err != nil {
					t.Errorf("concurrent Create(%s) failed: %v", profile, err)
					return
				}
			}
			_ = factory.Replace(profile, func(cfg api.Config) (freetype.Engine, error) {
				return freetype.NewCanvas2D()
			})
		}(i)
	}
	wg.Wait()
}

func TestTopLevelRegisterDelegatesToDefaultFactory(t *testing.T) {
	const profile api.RenderProfile = "test-global-profile"
	if err := freetype.Register(profile, func(cfg api.Config) (freetype.Engine, error) {
		return freetype.NewCanvas2D()
	}); err != nil {
		t.Fatalf("freetype.Register(%s) failed: %v", profile, err)
	}
	if !freetype.DefaultFactory().Has(profile) {
		t.Fatalf("DefaultFactory().Has(%s) = false, want true", profile)
	}
	eng, err := freetype.New(api.Config{Profile: profile})
	if err != nil {
		t.Fatalf("freetype.New(%s) failed: %v", profile, err)
	}
	if eng.Renderer().Profile() != api.RenderProfileCanvas2D {
		t.Fatalf("custom global profile renderer = %q, want %q", eng.Renderer().Profile(), api.RenderProfileCanvas2D)
	}
}

func buildTestTTF(t *testing.T, upm uint16, xMin, yMin, xMax, yMax int16, advance uint16) []byte {
	t.Helper()
	appendU16 := func(b *[]byte, v uint16) { *b = append(*b, byte(v>>8), byte(v)) }
	appendI16 := func(b *[]byte, v int16) { appendU16(b, uint16(v)) }
	appendU32 := func(b *[]byte, v uint32) { *b = append(*b, byte(v>>24), byte(v>>16), byte(v>>8), byte(v)) }

	glyph1 := make([]byte, 0, 48)
	appendI16(&glyph1, 1)
	appendI16(&glyph1, xMin)
	appendI16(&glyph1, yMin)
	appendI16(&glyph1, xMax)
	appendI16(&glyph1, yMax)
	appendU16(&glyph1, 3)
	appendU16(&glyph1, 0)
	glyph1 = append(glyph1, 0x01, 0x01, 0x01, 0x01)
	appendI16(&glyph1, xMin)
	appendI16(&glyph1, xMax-xMin)
	appendI16(&glyph1, 0)
	appendI16(&glyph1, xMin-xMax)
	appendI16(&glyph1, yMin)
	appendI16(&glyph1, 0)
	appendI16(&glyph1, yMax-yMin)
	appendI16(&glyph1, 0)
	for len(glyph1)%4 != 0 {
		glyph1 = append(glyph1, 0)
	}

	head := make([]byte, 54)
	head[1] = 1
	head[12], head[13], head[14], head[15] = 0x5F, 0x0F, 0x3C, 0xF5
	head[18], head[19] = byte(upm>>8), byte(upm)
	head[50], head[51] = 0, 1

	maxp := make([]byte, 32)
	maxp[1] = 1
	maxp[4], maxp[5] = 0, 2

	hhea := make([]byte, 36)
	hhea[1] = 1
	binary.BigEndian.PutUint16(hhea[4:6], 800)
	desc := int16(-200)
	binary.BigEndian.PutUint16(hhea[6:8], uint16(desc))
	hhea[34], hhea[35] = 0, 2

	hmtx := make([]byte, 8)
	binary.BigEndian.PutUint16(hmtx[0:2], advance)
	binary.BigEndian.PutUint16(hmtx[4:6], advance)
	binary.BigEndian.PutUint16(hmtx[6:8], uint16(xMin))

	loca := make([]byte, 0, 12)
	appendU32(&loca, 0)
	appendU32(&loca, 0)
	appendU32(&loca, uint32(len(glyph1)))

	cmap := make([]byte, 0, 64)
	appendU16(&cmap, 0)
	appendU16(&cmap, 1)
	appendU16(&cmap, 3)
	appendU16(&cmap, 1)
	appendU32(&cmap, 12)
	appendU16(&cmap, 4)
	appendU16(&cmap, 32)
	appendU16(&cmap, 0)
	appendU16(&cmap, 4)
	appendU16(&cmap, 4)
	appendU16(&cmap, 1)
	appendU16(&cmap, 0)
	appendU16(&cmap, 65)
	appendU16(&cmap, 0xFFFF)
	appendU16(&cmap, 0)
	appendU16(&cmap, 65)
	appendU16(&cmap, 0xFFFF)
	appendI16(&cmap, -64)
	appendI16(&cmap, 1)
	appendU16(&cmap, 0)
	appendU16(&cmap, 0)

	type tbl struct {
		tag  string
		data []byte
	}
	tables := []tbl{
		{"cmap", cmap},
		{"glyf", glyph1},
		{"head", head},
		{"hhea", hhea},
		{"hmtx", hmtx},
		{"loca", loca},
		{"maxp", maxp},
	}

	out := make([]byte, 0, 512)
	appendU32(&out, 0x00010000)
	appendU16(&out, uint16(len(tables)))
	appendU16(&out, 64)
	appendU16(&out, 2)
	appendU16(&out, 48)

	offset := uint32(12 + len(tables)*16)
	for _, tb := range tables {
		out = append(out, tb.tag...)
		appendU32(&out, 0)
		appendU32(&out, offset)
		appendU32(&out, uint32(len(tb.data)))
		offset += uint32((len(tb.data) + 3) &^ 3)
	}
	for _, tb := range tables {
		out = append(out, tb.data...)
		for len(out)%4 != 0 {
			out = append(out, 0)
		}
	}
	return out
}

func wrapUncompressedWOFF(sfntData []byte) []byte {
	numTables := int(binary.BigEndian.Uint16(sfntData[4:6]))
	flavor := binary.BigEndian.Uint32(sfntData[0:4])

	headerSize := 44
	dirSize := numTables * 20
	dataOffset := uint32(headerSize + dirSize)

	dir := make([]byte, 0, dirSize)
	payload := make([]byte, 0, len(sfntData))
	for i := 0; i < numTables; i++ {
		rec := sfntData[12+i*16 : 12+(i+1)*16]
		tag := rec[0:4]
		checksum := binary.BigEndian.Uint32(rec[4:8])
		origOff := binary.BigEndian.Uint32(rec[8:12])
		origLen := binary.BigEndian.Uint32(rec[12:16])
		tblData := sfntData[origOff : origOff+origLen]

		var entry [20]byte
		copy(entry[0:4], tag)
		binary.BigEndian.PutUint32(entry[4:8], dataOffset+uint32(len(payload)))
		binary.BigEndian.PutUint32(entry[8:12], origLen) // uncompressed: compLen == origLen
		binary.BigEndian.PutUint32(entry[12:16], origLen)
		binary.BigEndian.PutUint32(entry[16:20], checksum)
		dir = append(dir, entry[:]...)

		payload = append(payload, tblData...)
		for len(payload)%4 != 0 {
			payload = append(payload, 0)
		}
	}

	totalLen := uint32(headerSize + len(dir) + len(payload))
	header := make([]byte, headerSize)
	copy(header[0:4], "wOFF")
	binary.BigEndian.PutUint32(header[4:8], flavor)
	binary.BigEndian.PutUint32(header[8:12], totalLen)
	binary.BigEndian.PutUint16(header[12:14], uint16(numTables))
	binary.BigEndian.PutUint32(header[16:20], uint32(len(sfntData)))
	binary.BigEndian.PutUint16(header[20:22], 1)

	out := make([]byte, 0, totalLen)
	out = append(out, header...)
	out = append(out, dir...)
	out = append(out, payload...)
	return out
}

func buildTestTTC(fonts ...[]byte) []byte {
	headerSize := 12 + 4*len(fonts)
	offsets := make([]uint32, len(fonts))
	cur := uint32(headerSize)
	for i, f := range fonts {
		offsets[i] = cur
		cur += uint32((len(f) + 3) &^ 3)
	}

	out := make([]byte, 0, cur)
	out = append(out, 't', 't', 'c', 'f')
	out = binary.BigEndian.AppendUint32(out, 0x00010000)
	out = binary.BigEndian.AppendUint32(out, uint32(len(fonts)))
	for _, off := range offsets {
		out = binary.BigEndian.AppendUint32(out, off)
	}
	for idx, f := range fonts {
		base := offsets[idx]
		cp := append([]byte(nil), f...)
		numTables := int(binary.BigEndian.Uint16(cp[4:6]))
		for i := 0; i < numTables; i++ {
			offPos := 12 + i*16 + 8
			origOff := binary.BigEndian.Uint32(cp[offPos : offPos+4])
			binary.BigEndian.PutUint32(cp[offPos:offPos+4], origOff+base)
		}
		out = append(out, cp...)
		for len(out)%4 != 0 {
			out = append(out, 0)
		}
	}
	return out
}

func TestSDKCanvas2DGammaConfigWiring(t *testing.T) {
	eng, err := freetype.NewCanvas2D()
	if err != nil {
		t.Fatalf("NewCanvas2D() error = %v", err)
	}
	c2d, ok := eng.Renderer().(*raster.Canvas2DRenderer)
	if !ok {
		t.Fatalf("Renderer() = %T, want *raster.Canvas2DRenderer", eng.Renderer())
	}
	gotLUT := c2d.GammaLUT()
	if gotLUT == nil {
		t.Fatal("default Canvas2DConfig GammaLUT() = nil, want Linux Skia LUT")
	}
	wantLUT := raster.SkiaLinuxBlackMaskLUT()
	if *gotLUT != wantLUT {
		t.Fatalf("default Canvas2DConfig GammaLUT mismatch at index 128: got %d, want %d", gotLUT[128], wantLUT[128])
	}

	disabledCfg := api.Canvas2DConfig().With(api.WithGamma(api.GammaConfig{Enabled: false}))
	engNoGamma, err := freetype.New(disabledCfg)
	if err != nil {
		t.Fatalf("New(gamma disabled) error = %v", err)
	}
	c2dNoGamma, ok := engNoGamma.Renderer().(*raster.Canvas2DRenderer)
	if !ok {
		t.Fatalf("Renderer() = %T, want *raster.Canvas2DRenderer", engNoGamma.Renderer())
	}
	if c2dNoGamma.GammaLUT() != nil {
		t.Fatal("disabled GammaConfig GammaLUT() != nil, want nil")
	}
}

func TestSDKHintingNoneDisablesHinting(t *testing.T) {
	// Canvas2D with HintingNone must disable renderer hinting so HintOutline leaves
	// non-grid-aligned Y coordinates untouched.
	c2dHinted, err := freetype.New(api.Canvas2DConfig())
	if err != nil {
		t.Fatalf("New(Canvas2DConfig) error = %v", err)
	}
	c2dUnhinted, err := freetype.New(api.Canvas2DConfig().With(api.WithHintingMode(api.HintingNone)))
	if err != nil {
		t.Fatalf("New(Canvas2D + HintingNone) error = %v", err)
	}

	c2dRend, ok := c2dUnhinted.Renderer().(*raster.Canvas2DRenderer)
	if !ok {
		t.Fatalf("Renderer() = %T, want *raster.Canvas2DRenderer", c2dUnhinted.Renderer())
	}
	if c2dRend.HintingEnabled() {
		t.Fatal("Canvas2DRenderer.HintingEnabled() = true for HintingNone, want false")
	}

	makeOutline := func() *core.Outline {
		return &core.Outline{
			Points: []api.Vector{
				{X: 0, Y: 19},
				{X: 256, Y: 19},
				{X: 256, Y: 531},
				{X: 0, Y: 531},
			},
			Tags:     []byte{1, 1, 1, 1},
			Contours: []int{3},
		}
	}
	orig := makeOutline()
	unhintedOut := makeOutline()
	hintedOut := makeOutline()

	req := api.RenderRequest{PointCount: 4, PPEM: 16, LoadFlags: api.LoadDefault}
	if err := c2dUnhinted.Renderer().HintOutline(unhintedOut, req); err != nil {
		t.Fatalf("unhinted HintOutline error = %v", err)
	}
	if err := c2dHinted.Renderer().HintOutline(hintedOut, req); err != nil {
		t.Fatalf("hinted HintOutline error = %v", err)
	}
	if !reflect.DeepEqual(unhintedOut.Points, orig.Points) {
		t.Fatalf("HintingNone modified outline points: got %+v, want %+v", unhintedOut.Points, orig.Points)
	}
	if reflect.DeepEqual(hintedOut.Points, orig.Points) {
		t.Fatalf("expected Canvas2D hinted outline to snap Y coordinates, but points remained %+v", hintedOut.Points)
	}

	// End-to-end face loading on Canvas2D + HintingNone vs explicit LoadNoHinting.
	ttfBytes := buildTestTTF(t, 1000, 100, 17, 700, 683, 800)
	faceUnhinted, err := c2dUnhinted.LoadFaceFromBytes(ttfBytes)
	if err != nil {
		t.Fatalf("c2dUnhinted.LoadFaceFromBytes failed: %v", err)
	}
	if err := faceUnhinted.SetPixelSizes(16, 16); err != nil {
		t.Fatalf("SetPixelSizes failed: %v", err)
	}
	slotFromConfig, err := faceUnhinted.LoadGlyph(1, api.LoadDefault|api.LoadRender)
	if err != nil {
		t.Fatalf("LoadGlyph(LoadDefault|LoadRender) failed: %v", err)
	}

	faceHinted, err := c2dHinted.LoadFaceFromBytes(ttfBytes)
	if err != nil {
		t.Fatalf("c2dHinted.LoadFaceFromBytes failed: %v", err)
	}
	if err := faceHinted.SetPixelSizes(16, 16); err != nil {
		t.Fatalf("SetPixelSizes failed: %v", err)
	}
	slotExplicitNoHint, err := faceHinted.LoadGlyph(1, api.LoadDefault|api.LoadNoHinting|api.LoadRender)
	if err != nil {
		t.Fatalf("LoadGlyph(LoadNoHinting|LoadRender) failed: %v", err)
	}
	if !reflect.DeepEqual(slotFromConfig.GetOutline().GetPoints(), slotExplicitNoHint.GetOutline().GetPoints()) {
		t.Fatalf("HintingNone LoadGlyph outline = %+v, want explicit LoadNoHinting %+v",
			slotFromConfig.GetOutline().GetPoints(), slotExplicitNoHint.GetOutline().GetPoints())
	}

	// Partial zero-Profile config with HintingNone must still register default drivers
	// and disable hinting cleanly.
	partialEng, err := freetype.New(api.Config{
		Hinting: api.HintingConfig{Mode: api.HintingNone},
	})
	if err != nil {
		t.Fatalf("New(partial HintingNone) failed: %v", err)
	}
	ftRend, ok := partialEng.Renderer().(*raster.FreeTypeRenderer)
	if !ok {
		t.Fatalf("partial engine renderer = %T, want *raster.FreeTypeRenderer", partialEng.Renderer())
	}
	if ftRend.HintingEnabled() {
		t.Fatal("FreeTypeRenderer.HintingEnabled() = true for HintingNone, want false")
	}
	partialFace, err := partialEng.LoadFaceFromBytes(ttfBytes)
	if err != nil {
		t.Fatalf("partial HintingNone LoadFaceFromBytes failed: %v", err)
	}
	if err := partialFace.SetPixelSizes(16, 16); err != nil {
		t.Fatalf("partialFace.SetPixelSizes failed: %v", err)
	}
	if _, err := partialFace.LoadGlyph(1, api.LoadDefault|api.LoadRender); err != nil {
		t.Fatalf("partialFace.LoadGlyph failed: %v", err)
	}
}

func TestSDKCanvas2DConcurrentGammaAndSubpixelMutation(t *testing.T) {
	eng, err := freetype.NewCanvas2D()
	if err != nil {
		t.Fatalf("NewCanvas2D() error = %v", err)
	}
	c2d, ok := eng.Renderer().(*raster.Canvas2DRenderer)
	if !ok {
		t.Fatalf("Renderer() = %T, want *raster.Canvas2DRenderer", eng.Renderer())
	}
	ttfBytes := buildTestTTF(t, 1000, 100, -50, 700, 650, 800)
	lut1 := raster.SkiaLinuxBlackMaskLUT()
	lut2 := raster.BuildSkiaMaskGammaLUT(0, 2.0, 0.3)

	var wg sync.WaitGroup
	for g := 0; g < 6; g++ {
		wg.Add(1)
		go func(id int) {
			defer wg.Done()
			face, err := eng.LoadFaceFromBytes(ttfBytes)
			if err != nil {
				t.Errorf("concurrent LoadFaceFromBytes failed: %v", err)
				return
			}
			if err := face.SetPixelSizes(20, 20); err != nil {
				t.Errorf("concurrent SetPixelSizes failed: %v", err)
				return
			}
			for i := 0; i < 30; i++ {
				if (id+i)%3 == 0 {
					c2d.SetGammaLUT(&lut1)
				} else if (id+i)%3 == 1 {
					c2d.SetGammaLUT(&lut2)
				} else {
					c2d.SetGammaLUT(nil)
				}
				c2d.SetSubpixelPositioning((id+i)%2 == 0)
				_ = c2d.SupportsSubpixelPositioning()
				_ = c2d.GammaLUT()
				slot, err := face.LoadGlyph(1, api.LoadDefault|api.LoadRender)
				if err != nil {
					t.Errorf("concurrent LoadGlyph failed: %v", err)
					return
				}
				if slot == nil || slot.GetBitmap() == nil {
					t.Errorf("concurrent LoadGlyph returned nil bitmap")
					return
				}
			}
		}(g)
	}
	wg.Wait()
}

func TestSDKLoadFaceFromFileRejectsDirectory(t *testing.T) {
	eng, err := freetype.NewFreeType()
	if err != nil {
		t.Fatalf("NewFreeType() failed: %v", err)
	}
	if _, err := eng.LoadFaceFromFile(t.TempDir()); err == nil {
		t.Fatal("expected LoadFaceFromFile to reject directory path")
	}
}

func TestSDKCanvas2DMacOSPresetWiresStemDarkeningAndUnhintedMode(t *testing.T) {
	eng, err := freetype.New(api.Canvas2DMacOSConfig())
	if err != nil {
		t.Fatalf("New(Canvas2DMacOSConfig) failed: %v", err)
	}
	c2d, ok := eng.Renderer().(*raster.Canvas2DRenderer)
	if !ok {
		t.Fatalf("Renderer() = %T, want *raster.Canvas2DRenderer", eng.Renderer())
	}
	if c2d.HintingEnabled() {
		t.Fatal("expected Canvas2DMacOSConfig renderer to disable hinting")
	}
	sx, sy := c2d.StemDarkening()
	if sx <= 0 || sy <= 0 {
		t.Fatalf("expected positive stem darkening wired on renderer, got (%v, %v)", sx, sy)
	}
	lut := c2d.GammaLUT()
	if lut == nil || lut[128] <= 128 {
		t.Fatalf("expected darkening gamma LUT for macOS preset, got lut[128]=%v", lut)
	}
}

func TestSDKEnableBitmapDriverWiring(t *testing.T) {
	bdfBytes := []byte("STARTFONT 2.1\nFONT -test-sdk\nSIZE 8 75 75\nCHARS 1\nSTARTCHAR A\nENCODING 65\nDWIDTH 8 0\nBBX 8 8 0 0\nBITMAP\nFF\n81\n81\n81\n81\n81\n81\nFF\nENDCHAR\nENDFONT\n")

	// Default config enables the bitmap driver.
	eng, err := freetype.NewFreeType()
	if err != nil {
		t.Fatalf("NewFreeType() failed: %v", err)
	}
	face, err := eng.LoadFaceFromBytes(bdfBytes)
	if err != nil {
		t.Fatalf("LoadFaceFromBytes(BDF) failed: %v", err)
	}
	gid, err := face.GetGlyphIndex('A')
	if err != nil || gid == 0 {
		t.Fatalf("GetGlyphIndex('A') = (%d, %v), want non-zero", gid, err)
	}
	slot, err := face.LoadGlyph(gid, api.LoadDefault|api.LoadRender)
	if err != nil {
		t.Fatalf("LoadGlyph('A') failed: %v", err)
	}
	if bm := slot.GetBitmap(); bm == nil || bm.GetWidth() != 8 || bm.GetRows() != 8 {
		t.Fatalf("BDF bitmap = %v, want 8x8", bm)
	}

	// Disabling EnableBitmap must remove the bitmap driver and reject BDF streams.
	noBitmapCfg := api.FreeTypeConfig().With(api.WithDrivers(api.DriversConfig{
		EnableSFNT:     true,
		EnableType1:    true,
		EnableBitmap:   false,
		AutoDecodeWOFF: true,
	}))
	noBitmapEng, err := freetype.New(noBitmapCfg)
	if err != nil {
		t.Fatalf("New(noBitmap) failed: %v", err)
	}
	if got := len(noBitmapEng.Library().Drivers()); got != 2 {
		t.Fatalf("drivers count with EnableBitmap=false = %d, want 2", got)
	}
	if _, err := noBitmapEng.LoadFaceFromBytes(bdfBytes); !errors.Is(err, core.ErrUnknownFontFormat) {
		t.Fatalf("LoadFaceFromBytes(BDF) with EnableBitmap=false err = %v, want core.ErrUnknownFontFormat", err)
	}
}

type badSizeStream struct {
	size int64
}

func (s badSizeStream) ReadAt(p []byte, off int64) (int, error) { return 0, nil }
func (s badSizeStream) Size() int64                             { return s.size }

func TestSDKLoadFaceIndexRejectsNegativeOrOversizedStream(t *testing.T) {
	eng, err := freetype.NewFreeType()
	if err != nil {
		t.Fatalf("NewFreeType() failed: %v", err)
	}
	for _, size := range []int64{-1, -100, (128 << 20) + 1} {
		if _, err := eng.LoadFaceIndex(badSizeStream{size: size}, 0); err == nil {
			t.Fatalf("LoadFaceIndex(size=%d) = nil, want error", size)
		}
	}
}
