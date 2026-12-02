// Package freetype provides the top-level Go SDK facade for freetype-go.
//
// Callers configure the engine with a strongly-typed api.Config and instantiate
// a profile-bound Engine via the thread-safe Factory or top-level convenience
// constructors:
//
//	engine, err := freetype.NewFreeType()
//	if err != nil {
//	    return err
//	}
//	face, err := engine.LoadFaceFromFile("DejaVuSans.ttf")
//
// Built-in profiles include api.RenderProfileFreeType (classic FreeType
// compatibility) and api.RenderProfileCanvas2D (Canvas2D/Skia-style vertical
// light hinting and optional subpixel positioning). Custom render profiles can
// be wired into a dedicated Factory via NewFactory / NewEmptyFactory, or
// registered globally with Register.
//
// Lower-level building blocks remain available in subpackages including api,
// core, sfnt, type1, cff, truetype, raster, autofit, bitmap, color, helper,
// layout, and math.
package freetype
