# FreeType-Go (한글)

**FreeType 2.13.2** 폰트 엔진에서 영감을 받은 순수 Go 기반 포팅 작업입니다. 폰트 파싱, 글리프 로딩, 래스터라이징, 레이아웃 실험 및 관련 유틸리티가 하위 패키지로 나뉘어 있습니다.

[![Go Reference](https://pkg.go.dev/badge/github.com/dh-kam/freetype-go.svg)](https://pkg.go.dev/github.com/dh-kam/freetype-go)
[![License: FTL](https://img.shields.io/badge/License-FTL-blue.svg)](https://www.freetype.org/license.html)

## 상태

- **CGO 없는 구조**: 기본적으로 C FreeType 라이브러리에 링크하지 않는 순수 Go로 구현되어 있습니다.
- **SDK Config + Factory**: 루트 패키지(`github.com/dh-kam/freetype-go`)에서 `api.Config`와 `Factory` 기반 SDK(`freetype.New(cfg)`, `freetype.NewFreeType()`, `freetype.NewCanvas2D()`, `freetype.DefaultFactory()`)를 제공합니다. 엔진 내부의 환경변수 분기 없이 명시적 설정으로 프로파일·래스터라이저·감마 LUT·힌팅·캐시·드라이버를 제어할 수 있습니다.
- **Linux Chromium/Skia Canvas2D 프로파일**: `api.Canvas2DConfig()`는 Skia `SkMaskGamma` LUT(Linux `gamma=1.2`, `contrast=0.2`), 1/4px `SnapY` `SkiaSuperScanRasterizer`, `FT_LOAD_TARGET_LIGHT` 오토힌팅 및 Skia SrcOver 블리터를 제공하며 `scripts/verify-canvas2d-parity.mjs`로 실제 Headless Chrome 156과 대조 검증합니다.
- **폭넓은 포맷 및 렌더러 지원**: TrueType(SFNT/VM), OpenType CFF/CFF2(Adobe `cf2` 힌팅 및 Private DICT `blend`/`vsindex`), Type 1(`cf2` 힌팅 및 Multiple Masters 포함), WOFF/WOFF2, Smooth/LCD/LCD-V 및 `ftraster.c` 호환 2-pass 1-bit 모노크롬 래스터라이저, 순수 Go COLR v0/v1 픽셀 렌더러, Bounded LRU 글리프 캐시, OpenType 레이아웃 헬퍼를 포함합니다.
- **검증된 Conformance 진전**: `tools/conformance`(다중 폰트 `corpus-compare` 포함)로 C FreeType 2.14.2와 비교 검증하며, 측정된 TrueType(`default`/`target-lcd`/`target-mono`), CFF/CID-CFF, Type 1, Smooth/LCD/LCD-V, Liberation 1-bit 모노 벤치마크에서 0 diff를 달성했습니다. `target-light` 오토힌팅 및 더 넓은 코퍼스 검증 등 남은 격차는 [Porting Status and Remaining Gaps](docs/porting-status.md)에서 투명하게 추적하며, 아직 범용 완전 대체재를 주장하지는 않습니다.
- **인터랙티브 Web WASM Studio**: 30종의 인기 오픈소스 폰트(Noto Sans, Fira Code, Nerd Fonts, Font Awesome 등), 카테고리 필터링, 브라우저 XOR diff와 함께 웹에서 바로 렌더링을 확인할 수 있습니다.

## 빠른 시작

### 설치
```bash
go get github.com/dh-kam/freetype-go
```

### 기본 사용법 (SDK + Config + Factory)
```go
package main

import (
	freetype "github.com/dh-kam/freetype-go"
	"github.com/dh-kam/freetype-go/api"
)

func main() {
	// 1. Config 기반으로 Factory에서 엔진 생성 (FreeType 또는 Linux Chrome Canvas2D 프로파일)
	engine, _ := freetype.New(api.FreeTypeConfig()) // 또는 freetype.NewCanvas2D()

	// 2. 폰트 로드 (TTF, OTF, TTC/OTC, WOFF, WOFF2, Type 1 자동 감지/디코딩)
	face, _ := engine.LoadFaceFromFile("font.ttf")

	// 3. 크기 설정 및 글리프 렌더링
	face.SetPixelSizes(64, 64)
	glyphIndex, _ := face.GetGlyphIndex('A')
	slot, _ := face.LoadGlyph(glyphIndex, api.LoadDefault|api.LoadRender)
	_ = slot.GetBitmap()
}
```

## 문서
- [상세 기능 목록](docs/features.ko.md)
- [포팅 상태 및 남은 격차](docs/porting-status.md)
- [아키텍처 가이드](docs/architecture.md)
- [Conformance Workflow](docs/conformance.md)
- [성능 벤치마크 및 글리프 캐시](docs/performance-cache-plan.md)
- [CLI ASCII 렌더러](cmd/ftgo)
- [웹 데모 (WASM — 30종 오픈소스 폰트 내장)](https://dh-kam.github.io/freetype-go/)

## 라이선스
본 프로젝트는 오리지널 FreeType 프로젝트에 대한 존중을 담아 **FreeType License (FTL)** 하에 배포됩니다. 자세한 내용은 [LICENSE](LICENSE) 파일을 참조하세요.

---
*Maintained by dh-kam and the Gemini CLI Panel.*
