# FreeType-Go (한글)

**FreeType 2.13.2** 폰트 엔진에서 영감을 받은 순수 Go 기반 포팅 작업입니다. 폰트 파싱, 글리프 로딩, 래스터라이징, 레이아웃 실험 및 관련 유틸리티가 하위 패키지로 나뉘어 있습니다.

[![Go Reference](https://pkg.go.dev/badge/github.com/dh-kam/freetype-go.svg)](https://pkg.go.dev/github.com/dh-kam/freetype-go)
[![License: FTL](https://img.shields.io/badge/License-FTL-blue.svg)](https://www.freetype.org/license.html)

## 상태

- **CGO 없는 구조**: 기본적으로 C FreeType 라이브러리에 링크하지 않는 순수 Go로 구현되어 있습니다.
- **실험적인 API**: 필요한 하위 패키지를 직접 import해서 사용하세요. 루트 패키지는 현재 `go list .` 및 pkg.go.dev 발견을 위한 문서만 제공합니다.
- **폭넓은 포맷 및 렌더러 지원**: TrueType(SFNT/VM), OpenType CFF/CFF2(Adobe `cf2` 힌팅 및 Private DICT `blend`/`vsindex`), Type 1(`cf2` 힌팅 및 Multiple Masters 포함), WOFF/WOFF2, Smooth/LCD/LCD-V 및 `ftraster.c` 호환 2-pass 1-bit 모노크롬 래스터라이저, 순수 Go COLR v0/v1 픽셀 렌더러, Bounded LRU 글리프 캐시, OpenType 레이아웃 헬퍼를 포함합니다.
- **검증된 Conformance 진전**: `tools/conformance`(다중 폰트 `corpus-compare` 포함)로 C FreeType 2.14.2와 비교 검증하며, 측정된 TrueType(`default`/`target-lcd`/`target-mono`), CFF/CID-CFF, Type 1, Smooth/LCD/LCD-V, Liberation 1-bit 모노 벤치마크에서 0 diff를 달성했습니다. `target-light` 오토힌팅 및 더 넓은 코퍼스 검증 등 남은 격차는 [Porting Status and Remaining Gaps](docs/porting-status.md)에서 투명하게 추적하며, 아직 범용 완전 대체재를 주장하지는 않습니다.
- **인터랙티브 Web WASM Studio**: 30종의 인기 오픈소스 폰트(Noto Sans, Fira Code, Nerd Fonts, Font Awesome 등), 카테고리 필터링, 브라우저 XOR diff와 함께 웹에서 바로 렌더링을 확인할 수 있습니다.

## 빠른 시작

### 설치
```bash
go get github.com/dh-kam/freetype-go
```

### 기본 사용법
```go
package main

import (
	"github.com/dh-kam/freetype-go/api"
	"github.com/dh-kam/freetype-go/core"
	"github.com/dh-kam/freetype-go/helper"
	"github.com/dh-kam/freetype-go/raster"
	"github.com/dh-kam/freetype-go/sfnt"
	"os"
)

func main() {
	f, _ := os.Open("font.ttf") // TTF, OTF, TTC/OTC, WOFF, WOFF2
	defer f.Close()

	// 1. 폰트 로드
	fileStream, _ := core.NewFileStream(f)
	var stream api.Stream = fileStream
	stream, _ = helper.DecodeWOFFIfNeeded(stream)
	face, _ := sfnt.LoadFaceIndex(core.NewSystem(), stream, 0)

	// 2. 글자 찾기 및 로드
	face.SetPixelSizes(64, 64)
	glyphIndex, _ := face.GetGlyphIndex('A')
	slot, _ := face.LoadGlyph(glyphIndex, api.LoadDefault)

	// 3. 비트맵으로 렌더링
	outline := slot.GetOutline()
	bitmap := core.NewBitmap(64, 64)
	rasterizer := raster.NewSmoothRasterizer()
	rasterizer.Render(outline, bitmap)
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
