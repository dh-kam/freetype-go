# FreeType-Go 기능 상세

이 문서는 현재 저장소에 구현되어 있는 영역을 요약합니다. FreeType 전체 호환성이나 안정적인 API 범위를 보장하는 문서는 아닙니다.
현재 parity 추적 기준, 좁은 범위의 다음 추적 항목, 남은 gap은 [Porting Status and Remaining Gaps](porting-status.md)를 참고하세요.

## 구현된 영역

### 1. 폰트 포맷 (Font Formats)
- **TrueType (.ttf)**: SFNT 디렉터리 및 주요 테이블 파싱, 글리프 로딩, cmap/hmtx, TrueType VM 힌팅(실제 Liberation 폰트 10,080건 글리프 로드에서 `default`, `target-lcd`, `target-mono`, composite, 비정방 크기 0 diff) 및 size/CVT/prep/cvar/rollback 회귀 테스트를 포함합니다.
- **OpenType/CFF (.otf)**: CFF1/CFF2 파싱 및 CharString 실행(실제 OTF/CID-CFF 4종 `ascii-outline-request` 0 diff, 1,188건 `no-hinting` 100% 일치), Adobe `cf2` 16.16 힌팅, CFF2 Private DICT `blend`/`vsindex`, DICT/CharString 스택 가드를 지원합니다.
- **Type 1 (.pfa/.pfb)**: PFA/PFB 파싱, eexec 복호화, `.notdef` index 0 정렬, Standard/ISOLatin1/Expert 인코딩 및 AGL Unicode 매핑, CharString outline/metric/Subrs/flex/SEAC/확장 `OtherSubrs`, Adobe `cf2` blue-zone/hstem 힌팅(시스템 `.pfb` 12종에서 `no-hinting` 및 `default` 힌팅 0 diff), Multiple Masters(`type1/mm.go`), AFM/PFM companion metric(명시적 연결 및 `FontPathStream`/`core.FileStream` 경로 기반 discovery)을 지원합니다.
- **TrueType/OpenType 컬렉션(.ttc/.otc)**: SFNT 로더가 기본적으로 첫 face를 열거나 `sfnt.LoadFaceIndex`로 지정한 face를 열 수 있습니다.
- **WOFF/WOFF2 컨테이너**: WOFF 및 WOFF2 스트림을 SFNT 또는 TTC로 디코딩하며, 변환된 `glyf`/`loca`, 변환된 `hmtx`, collection directory 재구성, 실제 TTF/OTF/TTC 라운드트립 테스트, 손상 입력 거부 가드를 포함합니다.
- **비트맵 폰트**: `bitmap.NewLoader`(`api.Driver`/`api.Face`, `api.DriversConfig.EnableBitmap` 연동)를 통한 독립형 BDF, PCF(`PCF_BDF_ENCODINGS` 포함), Windows FNT v2.0/v3.0(148바이트 v3 확장 헤더 및 column-major 픽셀 비트 언패킹 포함) 지원 및 PPEM 기반 `sbix`, `CBLC`/`CBDT`, `EBLC`/`EBDT` 내장 비트맵 스트라이크 선택·페이로드 추출을 다룹니다.
- **컬러 폰트**: Paint format 1–32(단색, 선형/방사형/스윕 그라디언트, 2D 변환, `ClipBox`, 28개 Porter-Duff 및 W3C 블렌드 모드, 순환/깊이/크기 가드)를 지원하는 순수 Go COLR v0/v1 픽셀 렌더러(`color/renderer.go`, `sfnt/color_render.go`)와 `CPAL`/`sbix` 헬퍼를 제공합니다.

### 2. 렌더링 엔진 (Rendering Engine)
- **고정소수점 수학 연산**: 26.6 및 16.16 고정소수점 연산(`DivFix`, `MulFix` 등)과 C FreeType parity 테스트를 포함합니다.
- **Smooth 래스터라이저**: 외곽선을 `api.Bitmap` 대상으로 안티앨리어싱 렌더링합니다(`render-normal`, `render-light` conformance 슬라이스 0 diff).
- **모노크롬(1-bit) 래스터라이저**: 12-bit HP / 6-bit LP 정밀도, `SMART` dropout 제어, Pass 2 정렬 스팬, `FT_OUTLINE_SINGLE_PASS`를 지원하는 `ftraster.c` 호환 2-pass B&W 스캔 컨버터(`raster/mono.go`, Liberation `{16, 24}` ppem 574/574 100% 비트 일치).
- **LCD / LCD-V 서브픽셀 렌더링**: FreeType과 동일한 FIR 필터 양자화를 적용한 수평(`MODE_LCD`) 및 수직(`MODE_LCD_V`) 서브픽셀 렌더링(`render-lcd`, `render-lcd-v` 0 diff).
- **Canvas2D / Skia 분석 래스터라이저**: Skia 호환 `SkiaSuperScanRasterizer`(`raster/skia_edges.go`, `raster/skia_aaa.go`), `SkMaskGamma` LUT(`raster/skia_gamma.go`), 설정 가능한 수평 서브픽셀 위상(`api.HintingConfig.SubpixelPhases`), macOS 스타일 스템 다크닝(`api.Canvas2DMacOSConfig()`)을 지원합니다.
- **Outline Stroker**: 벡터 경로 스트로킹 기능이 있습니다.

### 3. 타이포그래피 및 레이아웃 (Typography & Layout)
- **TrueType VM 및 오토힌터**: TrueType 바이트코드 VM(`default`, `target-lcd`, `target-mono`)과 수직 전용 `LightHinter`(`autofit/light_hinter.go`, `light_latin.go`, `light_cjk.go`), Adobe CFF `cf2` 힌터(`autofit/cff_hinter.go`)를 포함합니다.
- **가변 폰트(Variable Fonts)**: `fvar`, `avar`, `gvar`, `cvar`, `HVAR`, `VVAR`, `MVAR` 및 CFF2 Private DICT `blend`/`vsindex`를 지원합니다.
- **OpenType 레이아웃 및 BiDi/RTL**: GSUB/GPOS/GDEF 파싱·적용, UAX #9 BiDi 알고리즘 및 미러링(`layout/bidi.go`), 아랍어 결합(`layout/arabic.go`), 히브리어 마크 재정렬, 다중 폰트 폴백 체인(`sfnt/shape_rtl.go`)을 포함합니다.

### 4. 시스템 유틸리티 및 도구 (System Utilities & Tooling)
- **Bounded LRU 글리프 캐시**: `sfnt/glyph_cache.go`에 통합된 스레드 안전 LRU 글리프 캐시(`DefaultGlyphCacheCapacity = 256`, 크기/가변축/디코더 세대 무효화 및 deep-copy 격리, `BenchmarkLoadGlyphSynthetic` 기준 simple **2.82x** / composite **10.63x** 속도 향상)와 `cache/` 범용 LRU 헬퍼.
- **Stream I/O 및 에러 맵핑**: 파일/메모리 `api.Stream` 추상화와 FreeType 스타일 숫자 에러 값.
- **Conformance 하니스 및 Web WASM Studio**: CGO 없는 Go conformance 덤프, 다중 폰트 `corpus-compare`, 선택적 `-tags freetype_conformance` C FreeType 비교, 그리고 30종의 인기 오픈소스 폰트(Noto Sans, Fira Code, Nerd Fonts, Font Awesome 등)·카테고리 필터·브라우저 XOR diff가 사전 탑재된 WASM 웹 스튜디오를 제공합니다.
