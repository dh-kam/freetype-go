import test from 'node:test';
import assert from 'node:assert/strict';
import fs from 'node:fs';
import path from 'node:path';
import {
  CANVAS2D_CALIBRATION_MODES,
  FONT_CATEGORIES,
  RENDER_PROFILES,
  SAMPLE_PRESETS,
  STEM_DARKEN_CANDIDATES,
  buildSkiaMaskGammaLUT,
  detectBrowserEngineInfo,
  fitGammaContrastLUT,
  formatCalibrationBadge,
  popcount8,
  isSupportedFontFile,
  formatBytes,
  formatFontDisplayName,
  extractFeatureTags,
  hasFractionalAdvances,
  normalizeCalibrationMode,
  normalizeHintingMode,
  normalizeRenderProfile,
  normalizeFontCategory,
  getCategoryLabel,
  pickDefaultFontId,
  pickHintingProbeText,
  filterFontEntries,
  computePreloadSummary,
  formatLibraryHeaderText,
  computeByteBitDiff,
  renderDiffRGBA,
} from '../wasm/diff_engine.mjs';

test('popcount8 counts set bits accurately across byte range', () => {
  assert.equal(popcount8(0x00), 0);
  assert.equal(popcount8(0x01), 1);
  assert.equal(popcount8(0x0f), 4);
  assert.equal(popcount8(0xaa), 4);
  assert.equal(popcount8(0xff), 8);
});

test('isSupportedFontFile accepts standard font extensions and rejects others', () => {
  assert.equal(isSupportedFontFile('Inter.ttf'), true);
  assert.equal(isSupportedFontFile('FiraCode-Bold.OTF'), true);
  assert.equal(isSupportedFontFile('NotoSans.woff2'), true);
  assert.equal(isSupportedFontFile('Apple.ttc'), true);
  assert.equal(isSupportedFontFile('readme.txt'), false);
  assert.equal(isSupportedFontFile('image.png'), false);
});

test('formatBytes and metadata formatters handle typical values', () => {
  assert.equal(formatBytes(512), '512 B');
  assert.equal(formatBytes(2048), '2.0 KB');
  assert.equal(formatBytes(2 * 1024 * 1024), '2.00 MB');
  assert.equal(formatFontDisplayName({ family: 'DejaVu Sans', subfamily: 'Bold' }, 'x.ttf'), 'DejaVu Sans Bold');
  assert.equal(formatFontDisplayName({ family: 'DejaVu Sans', subfamily: 'Regular' }, 'x.ttf'), 'DejaVu Sans');
  assert.equal(formatFontDisplayName(null, 'fallback.otf'), 'fallback.otf');
  assert.deepEqual(extractFeatureTags({ hasGSUB: true, hasGPOS: true, hasCOLR: false, hasVariations: true }), [
    'GSUB',
    'GPOS',
    'VAR',
  ]);
});

test('computeByteBitDiff returns 100% match and Infinity PSNR on identical buffers', () => {
  const a = new Uint8Array([0, 128, 255, 0]);
  const b = new Uint8Array([0, 128, 255, 0]);
  const stats = computeByteBitDiff(a, b, 2, 2);

  assert.equal(stats.totalBytes, 4);
  assert.equal(stats.totalBits, 32);
  assert.equal(stats.exactMatchBytes, 4);
  assert.equal(stats.exactMatchPct, 100);
  assert.equal(stats.diffBytes, 0);
  assert.equal(stats.xorBitDiffs, 0);
  assert.equal(stats.bitDiffPct, 0);
  assert.equal(stats.inkUnionBytes, 2);
  assert.equal(stats.inkIoUPct, 100);
  assert.equal(stats.psnrDb, Infinity);
  assert.deepEqual(stats.bitPlaneDiffs, [0, 0, 0, 0, 0, 0, 0, 0]);
});

test('computeByteBitDiff computes exact XOR byte, Hamming bit, ink-region, and bit-plane stats', () => {
  // Byte 0: 0x00 vs 0x00 -> match (non-ink)
  // Byte 1: 0xFF vs 0xFE -> xor 0x01 (1 bit, bit0), abs 1, both ink
  // Byte 2: 0x80 vs 0x00 -> xor 0x80 (1 bit, bit7), abs 128, wasm-only ink
  // Byte 3: 0x00 vs 0x0F -> xor 0x0F (4 bits, bits 0..3), abs 15, ref-only ink
  const a = new Uint8Array([0x00, 0xff, 0x80, 0x00]);
  const b = new Uint8Array([0x00, 0xfe, 0x00, 0x0f]);
  const stats = computeByteBitDiff(a, b, 2, 2);

  assert.equal(stats.exactMatchBytes, 1);
  assert.equal(stats.diffBytes, 3);
  assert.equal(stats.xorBitDiffs, 6); // 1 + 1 + 4
  assert.equal(stats.xorByteSum, 0x01 + 0x80 + 0x0f);
  assert.equal(stats.maxXorByte, 0x80);
  assert.equal(stats.maxAbsDiff, 128);
  assert.equal(stats.inkUnionBytes, 3);
  assert.equal(stats.inkIntersectionBytes, 1);
  assert.equal(stats.wasmOnlyBytes, 1);
  assert.equal(stats.refOnlyBytes, 1);
  assert.deepEqual(stats.bitPlaneDiffs, [2, 1, 1, 1, 0, 0, 0, 1]);
  assert.deepEqual(Array.from(stats.xorBytes), [0x00, 0x01, 0x80, 0x0f]);
});

test('renderDiffRGBA renders non-zero alpha on differing pixels across all modes', () => {
  const a = new Uint8Array([0, 200, 0]);
  const b = new Uint8Array([0, 100, 200]);

  for (const mode of ['xor', 'signed', 'hamming']) {
    const rgba = renderDiffRGBA(a, b, mode, false);
    assert.equal(rgba.length, 12);
    // Pixel 0: both 0 -> transparent
    assert.equal(rgba[3], 0);
    // Pixel 1 & 2: differ -> visible alpha
    assert.ok(rgba[7] > 0, `expected visible alpha for pixel 1 in ${mode}`);
    assert.ok(rgba[11] > 0, `expected visible alpha for pixel 2 in ${mode}`);
  }
});

test('normalizeRenderProfile handles valid profiles and safely defaults unknown inputs', () => {
  assert.equal(normalizeRenderProfile('canvas2d'), 'canvas2d');
  assert.equal(normalizeRenderProfile(' Canvas2D '), 'canvas2d');
  assert.equal(normalizeRenderProfile('freetype'), 'freetype');
  assert.equal(normalizeRenderProfile(''), 'freetype');
  assert.equal(normalizeRenderProfile(null), 'freetype');
  assert.equal(RENDER_PROFILES.freetype.label, 'FreeType');
  assert.equal(RENDER_PROFILES.canvas2d.label, 'Canvas2D');
});

test('normalizeHintingMode and pickHintingProbeText normalize modes and select probe glyphs', () => {
  assert.equal(normalizeHintingMode('auto'), 'auto');
  assert.equal(normalizeHintingMode('on'), 'on');
  assert.equal(normalizeHintingMode('Light'), 'on');
  assert.equal(normalizeHintingMode('off'), 'off');
  assert.equal(normalizeHintingMode('none'), 'off');
  assert.equal(normalizeHintingMode('invalid'), 'auto');
  assert.equal(normalizeHintingMode(null), 'auto');

  assert.equal(pickHintingProbeText('Anything', true), 'Hea');
  assert.equal(pickHintingProbeText('  \uf005 \uf007 \uf013 \uf015', true, true), '\uf005\uf007\uf013');
  assert.equal(pickHintingProbeText('  \uf005 \uf007 \uf013 \uf015', false), '\uf005\uf007\uf013');
  assert.equal(pickHintingProbeText('   ', false), 'H');
});

test('hasFractionalAdvances distinguishes integer Linux advances from fractional macOS/Windows advances', () => {
  assert.equal(hasFractionalAdvances([21, 22, 21, 11, 20]), false);
  assert.equal(hasFractionalAdvances([20.0001, 21.9999]), false);
  assert.equal(hasFractionalAdvances([20.4, 20.4, 20.4]), true);
  assert.equal(hasFractionalAdvances([21, 21.55, 20]), true);
  assert.equal(hasFractionalAdvances([0, NaN, -1.5]), false);
  assert.equal(hasFractionalAdvances([]), false);
});

test('category helpers normalize values and resolve labels', () => {
  assert.equal(FONT_CATEGORIES.length, 5);
  assert.equal(normalizeFontCategory('sans'), 'sans');
  assert.equal(normalizeFontCategory(' NERD-ICONS '), 'nerd-icons');
  assert.equal(normalizeFontCategory('unknown'), 'all');
  assert.equal(normalizeFontCategory(null), 'all');
  assert.equal(getCategoryLabel('nerd-icons'), 'Nerd & Icons');
  assert.equal(getCategoryLabel('mono'), 'Mono');
  assert.equal(getCategoryLabel('custom'), 'Custom');
});

test('pickDefaultFontId selects featured font or falls back to first entry', () => {
  assert.equal(
    pickDefaultFontId({ defaultFontId: 'noto-sans', fonts: [{ id: 'inter' }, { id: 'noto-sans' }] }),
    'noto-sans'
  );
  assert.equal(
    pickDefaultFontId({ defaultFontId: 'missing', fonts: [{ id: 'inter' }, { id: 'roboto' }] }),
    'inter'
  );
  assert.equal(pickDefaultFontId({ fonts: [] }), null);
  assert.equal(pickDefaultFontId(null), null);
});

test('filterFontEntries filters by category and case-insensitive search query', () => {
  const entries = [
    { id: '1', name: 'Noto Sans', fileName: 'NotoSans-Regular.woff2', category: 'sans', builtIn: true, license: 'SIL OFL 1.1' },
    { id: '2', name: 'Fira Code', fileName: 'FiraCode-Regular.woff2', category: 'mono', builtIn: true, license: 'SIL OFL 1.1' },
    { id: '3', name: 'Font Awesome 6 Free Solid', fileName: 'FontAwesome6Free-Solid.woff2', category: 'nerd-icons', builtIn: true, license: 'SIL OFL 1.1' },
    { id: '4', name: 'My Custom Font', fileName: 'Custom.ttf', category: 'custom', builtIn: false, meta: { family: 'My Custom' } },
  ];

  assert.equal(filterFontEntries(entries, { category: 'all' }).length, 4);
  assert.deepEqual(filterFontEntries(entries, { category: 'mono' }).map((e) => e.id), ['2']);
  assert.deepEqual(filterFontEntries(entries, { category: 'nerd-icons' }).map((e) => e.id), ['3']);
  assert.deepEqual(filterFontEntries(entries, { category: 'custom' }).map((e) => e.id), ['4']);
  assert.deepEqual(filterFontEntries(entries, { category: 'all', query: 'fira' }).map((e) => e.id), ['2']);
  assert.deepEqual(filterFontEntries(entries, { category: 'all', query: 'awesome' }).map((e) => e.id), ['3']);
  assert.deepEqual(filterFontEntries(entries, { category: 'sans', query: 'fira' }).map((e) => e.id), []);
});

test('computePreloadSummary and formatLibraryHeaderText track preloading progress accurately', () => {
  const emptySummary = computePreloadSummary([]);
  assert.equal(emptySummary.isPreloading, false);
  assert.equal(formatLibraryHeaderText(emptySummary), 'Loaded Fonts (0)');

  const inProgress = computePreloadSummary([
    { builtIn: true, loadStatus: 'loaded' },
    { builtIn: true, loadStatus: 'loading' },
    { builtIn: true, loadStatus: 'pending' },
    { builtIn: false, loadStatus: 'loaded' },
  ]);
  assert.equal(inProgress.total, 4);
  assert.equal(inProgress.builtInTotal, 3);
  assert.equal(inProgress.builtInLoaded, 1);
  assert.equal(inProgress.customTotal, 1);
  assert.equal(inProgress.isPreloading, true);
  assert.equal(formatLibraryHeaderText(inProgress), '4 fonts (preloading 1/3...)');

  const done = computePreloadSummary([
    { builtIn: true, loadStatus: 'loaded' },
    { builtIn: true, loadStatus: 'loaded' },
  ]);
  assert.equal(done.isPreloading, false);
  assert.equal(done.progressPct, 100);
  assert.equal(formatLibraryHeaderText(done), 'Loaded Fonts (2)');
});

test('SAMPLE_PRESETS includes rtl preset with Arabic, Hebrew, and mixed BiDi text', () => {
  assert.ok(SAMPLE_PRESETS.rtl, 'expected SAMPLE_PRESETS.rtl');
  assert.equal(SAMPLE_PRESETS.rtl.label, 'RTL');
  assert.ok(SAMPLE_PRESETS.rtl.size >= 16 && SAMPLE_PRESETS.rtl.size <= 128);
  assert.ok(SAMPLE_PRESETS.rtl.lineHeight >= 1.0 && SAMPLE_PRESETS.rtl.lineHeight <= 2.5);
  assert.ok(SAMPLE_PRESETS.rtl.wrapWidth > 0);
  assert.match(SAMPLE_PRESETS.rtl.text, /[\u0600-\u06FF]/, 'expected Arabic characters in RTL preset');
  assert.match(SAMPLE_PRESETS.rtl.text, /[\u0590-\u05FF]/, 'expected Hebrew characters in RTL preset');
  assert.match(SAMPLE_PRESETS.rtl.text, /[A-Za-z0-9]/, 'expected embedded LTR text/digits in RTL preset');
});

test('bundled wasm/fonts/manifest.json defines 30 valid existing font files', () => {
  const fontsDir = path.resolve('wasm', 'fonts');
  const manifestPath = path.join(fontsDir, 'manifest.json');
  const manifest = JSON.parse(fs.readFileSync(manifestPath, 'utf8'));

  assert.equal(Array.isArray(manifest.fonts), true);
  assert.equal(manifest.fonts.length, 30);
  assert.equal(pickDefaultFontId(manifest), 'noto-sans');

  const ids = new Set();
  for (const font of manifest.fonts) {
    assert.ok(font.id && !ids.has(font.id), `duplicate or missing id: ${font.id}`);
    ids.add(font.id);
    assert.ok(font.name, `missing name for ${font.id}`);
    assert.ok(isSupportedFontFile(font.file), `unsupported file extension: ${font.file}`);
    assert.ok(['sans', 'serif', 'mono', 'nerd-icons'].includes(font.category), `invalid category: ${font.category}`);
    assert.ok(font.license, `missing license for ${font.id}`);
    assert.ok(font.sourceUrl, `missing sourceUrl for ${font.id}`);
    const fullPath = path.join(fontsDir, font.file);
    assert.equal(fs.existsSync(fullPath), true, `bundled font missing on disk: ${font.file}`);
    assert.ok(fs.statSync(fullPath).size > 1000, `bundled font unexpectedly small: ${font.file}`);
  }
});

test('normalizeCalibrationMode and buildSkiaMaskGammaLUT match Skia LUT math and presets', () => {
  assert.equal(normalizeCalibrationMode('auto'), 'auto');
  assert.equal(normalizeCalibrationMode('skia'), 'skia-linux');
  assert.equal(normalizeCalibrationMode('skia-linux'), 'skia-linux');
  assert.equal(normalizeCalibrationMode('Safari'), 'macos-cg');
  assert.equal(normalizeCalibrationMode('macos-cg'), 'macos-cg');
  assert.equal(normalizeCalibrationMode('CoreGraphics'), 'macos-cg');
  assert.equal(normalizeCalibrationMode('linear'), 'linear');
  assert.equal(normalizeCalibrationMode('unknown'), 'auto');
  assert.ok(CANVAS2D_CALIBRATION_MODES['macos-cg'].preset.stemDarkenX > 0);
  assert.ok(STEM_DARKEN_CANDIDATES.length >= 6);

  const linuxLUT = buildSkiaMaskGammaLUT(0, 1.2, 0.2);
  assert.equal(linuxLUT[0], 0);
  assert.equal(linuxLUT[255], 255);
  assert.equal(linuxLUT[128], 125);
  for (let i = 1; i < 256; i++) {
    assert.ok(linuxLUT[i] >= linuxLUT[i - 1], `LUT must be monotonic at ${i}`);
  }

  const macLUT = buildSkiaMaskGammaLUT(0, 0.85, 0.25);
  assert.ok(macLUT[128] > 145, `expected macOS darkening LUT to lift mid-tones, got ${macLUT[128]}`);
});

test('fitGammaContrastLUT accurately recovers darkened CoreGraphics and Skia curves', () => {
  const raw = new Uint8Array(256);
  for (let i = 0; i < 256; i++) raw[i] = i;

  // Synthetic macOS/CoreGraphics darkened alpha curve
  const targetMacLUT = buildSkiaMaskGammaLUT(0, 0.8125, 0.25);
  const macRef = new Uint8Array(256);
  for (let i = 0; i < 256; i++) macRef[i] = targetMacLUT[raw[i]];

  const macFit = fitGammaContrastLUT(raw, macRef, 16, 16);
  assert.equal(macFit.gammaEnabled, true);
  assert.ok(macFit.inkRMSE < 1.0, `expected tight fit to darkened curve, got RMSE=${macFit.inkRMSE}`);

  // Synthetic Linux Skia curve
  const targetLinuxLUT = buildSkiaMaskGammaLUT(0, 1.2, 0.2);
  const linuxRef = new Uint8Array(256);
  for (let i = 0; i < 256; i++) linuxRef[i] = targetLinuxLUT[raw[i]];
  const linuxFit = fitGammaContrastLUT(raw, linuxRef, 16, 16);
  assert.ok(linuxFit.inkRMSE < 0.5, `expected near-exact fit to Skia curve, got RMSE=${linuxFit.inkRMSE}`);

  // Pure linear identity
  const linearFit = fitGammaContrastLUT(raw, raw, 16, 16);
  assert.equal(linearFit.inkRMSE, 0);
});

test('detectBrowserEngineInfo identifies Safari 27 macOS, Linux Chrome, macOS Chrome, and Windows Edge', () => {
  const safari27 = detectBrowserEngineInfo(
    'Mozilla/5.0 (Macintosh; Intel Mac OS X 10_15_7) AppleWebKit/605.1.15 (KHTML, like Gecko) Version/27.0.1 Safari/605.1.15'
  );
  assert.equal(safari27.browser, 'Safari');
  assert.equal(safari27.rasterizer, 'CoreGraphics');
  assert.equal(safari27.isCoreGraphics, true);
  assert.equal(safari27.isSkiaLinux, false);

  const linuxChrome = detectBrowserEngineInfo(
    'Mozilla/5.0 (X11; Linux x86_64) AppleWebKit/537.36 (KHTML, like Gecko) HeadlessChrome/156.0.0.0 Safari/537.36'
  );
  assert.equal(linuxChrome.browser, 'Chrome');
  assert.equal(linuxChrome.rasterizer, 'Skia/FreeType');
  assert.equal(linuxChrome.isSkiaLinux, true);

  const macChrome = detectBrowserEngineInfo(
    'Mozilla/5.0 (Macintosh; Intel Mac OS X 10_15_7) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/136.0.0.0 Safari/537.36'
  );
  assert.equal(macChrome.browser, 'Chrome');
  assert.equal(macChrome.rasterizer, 'CoreGraphics');
  assert.equal(macChrome.isCoreGraphics, true);

  const winEdge = detectBrowserEngineInfo(
    'Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/136.0.0.0 Safari/537.36 Edg/136.0.0.0'
  );
  assert.equal(winEdge.browser, 'Edge');
  assert.equal(winEdge.rasterizer, 'DirectWrite');
});

test('formatCalibrationBadge formats Auto, Skia, macOS, and Linear badges cleanly', () => {
  assert.equal(formatCalibrationBadge('auto', { matchedSkia: true }), 'Auto · Skia');
  assert.equal(formatCalibrationBadge('skia-linux', { matchedSkia: true }), 'Skia');
  assert.equal(
    formatCalibrationBadge('linear', { gammaEnabled: false, stemDarkenX: 0, stemDarkenY: 0 }),
    'Linear'
  );
  assert.equal(
    formatCalibrationBadge('auto', {
      matchedSkia: false,
      gammaEnabled: true,
      gammaExponent: 0.84375,
      gammaContrast: 0.25,
      stemDarkenX: 0.14,
      stemDarkenY: 0.07,
    }),
    'Auto (stem +0.14px, γ=0.84, c=0.25)'
  );
});


