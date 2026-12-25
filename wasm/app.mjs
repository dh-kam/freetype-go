import {
  CANVAS2D_CALIBRATION_MODES,
  RENDER_PROFILES,
  SAMPLE_PRESETS,
  STEM_DARKEN_CANDIDATES,
  computeByteBitDiff,
  computePreloadSummary,
  detectBrowserEngineInfo,
  extractFeatureTags,
  filterFontEntries,
  fitGammaContrastLUT,
  formatBytes,
  formatCalibrationBadge,
  formatFontDisplayName,
  formatLibraryHeaderText,
  getCategoryLabel,
  hasFractionalAdvances,
  isSupportedFontFile,
  normalizeCalibrationMode,
  normalizeFontCategory,
  normalizeHintingMode,
  normalizeRenderProfile,
  pickDefaultFontId,
  pickHintingProbeText,
  renderDiffRGBA,
} from './diff_engine.mjs';

const MANIFEST_URL = 'fonts/manifest.json';
const MAX_BACKGROUND_PRELOAD_FONTS = 4;
const MAX_PRELOAD_FONT_BYTES = 128 * 1024;
const MAX_UPLOAD_FONT_BYTES = 128 * 1024 * 1024;
const FALLBACK_FONT_SPECS = [
  {
    id: 'fallback_noto_sans_latin',
    name: 'Noto Sans',
    url: 'fonts/NotoSans-Regular.woff2',
    familyToken: 'FTGoFallback_Latin',
  },
  {
    id: 'fallback_noto_sans_arabic',
    name: 'Noto Sans Arabic',
    url: 'fonts/fallback/NotoSansArabic-Regular.ttf',
    familyToken: 'FTGoFallback_Arabic',
  },
  {
    id: 'fallback_noto_sans_hebrew',
    name: 'Noto Sans Hebrew',
    url: 'fonts/fallback/NotoSansHebrew-Regular.ttf',
    familyToken: 'FTGoFallback_Hebrew',
  },
];

const state = {
  wasmReady: false,
  manifest: null,
  fonts: [], // { id, manifestId, name, fileName, url, category, format, byteLength, license, defaultPreset, builtIn, loadStatus, loadError, loadPromise, meta, fontFace, familyToken, nativeReady, nativeError }
  fallbackFonts: [], // { id, name, url, familyToken, loaded, nativeReady, fontFace }
  fallbackLoadPromise: null,
  selectedFontId: null,
  categoryFilter: 'all', // 'all' | 'sans' | 'serif' | 'mono' | 'nerd-icons'
  searchQuery: '',
  preloadGeneration: 0,
  clearGeneration: 0,
  preloadActive: false,
  preloadTargetCount: 0,
  viewMode: 'compare', // 'compare' | 'single'
  surface: 'light', // 'light' | 'dark'
  diffMode: 'xor', // 'xor' | 'signed' | 'hamming'
  renderProfile: 'freetype', // 'freetype' | 'canvas2d'
  hintingMode: 'auto', // 'auto' | 'on' | 'off'
  effectiveHinting: true,
  calibrationMode: 'auto', // 'auto' | 'skia-linux' | 'macos-cg' | 'linear'
  effectiveCalibration: null,
  calibrationCache: new Map(),
  browserEngine: detectBrowserEngineInfo(typeof navigator !== 'undefined' ? navigator.userAgent : ''),
  lastRender: null, // { width, height, wasmPixels, refPixels, diffStats }
  nextId: 1,
  activePreset: 'pangram',
  presetBeforeAutoIcon: 'pangram',
  userEditedText: false,
  autoSwitchedIconPreset: false,
};

const els = {
  status: document.getElementById('status'),
  modeCompareBtn: document.getElementById('modeCompareBtn'),
  modeSingleBtn: document.getElementById('modeSingleBtn'),
  surfaceLightBtn: document.getElementById('surfaceLightBtn'),
  surfaceDarkBtn: document.getElementById('surfaceDarkBtn'),
  dropZone: document.getElementById('dropZone'),
  fontFile: document.getElementById('fontFile'),
  libraryTitle: document.getElementById('libraryTitle'),
  libraryTitlePrefix: document.getElementById('libraryTitlePrefix'),
  fontCount: document.getElementById('fontCount'),
  libraryTitleSuffix: document.getElementById('libraryTitleSuffix'),
  preloadBarWrap: document.getElementById('preloadBarWrap'),
  preloadBarFill: document.getElementById('preloadBarFill'),
  reloadBuiltInBtn: document.getElementById('reloadBuiltInBtn'),
  clearFontsBtn: document.getElementById('clearFontsBtn'),
  fontSearch: document.getElementById('fontSearch'),
  categoryPillBtns: Array.from(document.querySelectorAll('.category-pill')),
  fontList: document.getElementById('fontList'),
  activeFontBar: document.getElementById('activeFontBar'),
  activeFontName: document.getElementById('activeFontName'),
  copyActiveFontBtn: document.getElementById('copyActiveFontBtn'),
  textInput: document.getElementById('textInput'),
  sizeInput: document.getElementById('size'),
  lineHeightInput: document.getElementById('lineHeight'),
  wrapWidthInput: document.getElementById('wrapWidth'),
  renderBtn: document.getElementById('renderBtn'),
  compareGrid: document.getElementById('compareGrid'),
  wasmPanelTitle: document.getElementById('wasmPanelTitle'),
  wasmCanvas: document.getElementById('canvas'),
  wasmMeta: document.getElementById('wasmMeta'),
  wasmPlaceholder: document.getElementById('wasmPlaceholder'),
  nativePanelTitle: document.getElementById('nativePanelTitle'),
  nativeCanvas: document.getElementById('nativeCanvas'),
  nativeMeta: document.getElementById('nativeMeta'),
  nativePlaceholder: document.getElementById('nativePlaceholder'),
  diffSection: document.getElementById('diffSection'),
  diffLegend: document.getElementById('diffLegend'),
  diffCanvas: document.getElementById('diffCanvas'),
  diffPlaceholder: document.getElementById('diffPlaceholder'),
  diffStats: document.getElementById('diffStats'),
  statExactPct: document.getElementById('statExactPct'),
  statExactSub: document.getElementById('statExactSub'),
  statBitPct: document.getElementById('statBitPct'),
  statBitSub: document.getElementById('statBitSub'),
  statInkBytePct: document.getElementById('statInkBytePct'),
  statInkByteSub: document.getElementById('statInkByteSub'),
  statInkBitPct: document.getElementById('statInkBitPct'),
  statInkBitSub: document.getElementById('statInkBitSub'),
  statXorIntensity: document.getElementById('statXorIntensity'),
  statMaeRmse: document.getElementById('statMaeRmse'),
  statIoU: document.getElementById('statIoU'),
  statPsnr: document.getElementById('statPsnr'),
  bitPlanesWrap: document.getElementById('bitPlanesWrap'),
  bitPlanesSummary: document.getElementById('bitPlanesSummary'),
  bitPlanesGrid: document.getElementById('bitPlanesGrid'),
  presetBtns: Array.from(document.querySelectorAll('.preset-btn')),
  diffModeBtns: Array.from(document.querySelectorAll('.diff-mode-btn')),
  renderProfileBtns: Array.from(document.querySelectorAll('[data-render-profile]')),
  hintingModeBtns: Array.from(document.querySelectorAll('[data-hinting-mode]')),
  calibrationField: document.getElementById('calibrationField'),
  calibrationModeBtns: Array.from(document.querySelectorAll('[data-calibration-mode]')),
  stages: Array.from(document.querySelectorAll('.canvas-stage')),
};

function setStatus(message, isError = false) {
  els.status.textContent = message;
  els.status.dataset.error = isError ? 'true' : 'false';
}

function getSelectedFont() {
  return state.fonts.find((f) => f.id === state.selectedFontId) || null;
}

function getFontDisplayName(font) {
  if (!font) return 'Untitled Font';
  if (font.builtIn && font.name) {
    return font.name;
  }
  return formatFontDisplayName(font.meta, font.fileName);
}

async function copyTextToClipboard(text) {
  if (!text) return false;
  if (navigator.clipboard && typeof navigator.clipboard.writeText === 'function') {
    try {
      await navigator.clipboard.writeText(text);
      return true;
    } catch {
      // Fall through to execCommand fallback (e.g. non-HTTPS LAN origins)
    }
  }
  try {
    const ta = document.createElement('textarea');
    ta.value = text;
    ta.setAttribute('readonly', '');
    ta.style.position = 'fixed';
    ta.style.top = '-9999px';
    ta.style.left = '-9999px';
    document.body.appendChild(ta);
    ta.select();
    ta.setSelectionRange(0, text.length);
    const ok = document.execCommand('copy');
    document.body.removeChild(ta);
    return ok;
  } catch {
    return false;
  }
}

function flashCopiedButton(btn, copiedLabel, defaultHTML) {
  if (!btn) return;
  if (btn._copyTimer) {
    clearTimeout(btn._copyTimer);
  }
  btn.dataset.copied = 'true';
  btn.textContent = copiedLabel;
  btn._copyTimer = setTimeout(() => {
    btn.dataset.copied = 'false';
    btn.innerHTML = defaultHTML;
    btn._copyTimer = null;
  }, 1400);
}

const COPY_ICON_SVG =
  '<svg width="13" height="13" viewBox="0 0 16 16" fill="none" aria-hidden="true"><rect x="5" y="5" width="8.5" height="9" rx="1.5" stroke="currentColor" stroke-width="1.4"/><path d="M11 5V3.5A1.5 1.5 0 0 0 9.5 2H4A1.5 1.5 0 0 0 2.5 3.5V9.5A1.5 1.5 0 0 0 4 11H5" stroke="currentColor" stroke-width="1.4"/></svg>';

function updateActiveFontBar() {
  if (!els.activeFontBar || !els.activeFontName) return;
  const font = getSelectedFont();
  if (!font) {
    els.activeFontBar.hidden = true;
    els.activeFontName.textContent = '';
    return;
  }
  const name = getFontDisplayName(font);
  els.activeFontName.textContent = name;
  els.activeFontName.title = name;
  els.activeFontBar.hidden = false;
}

function yieldForBackground() {
  return new Promise((resolve) => {
    if (typeof globalThis.requestIdleCallback === 'function') {
      globalThis.requestIdleCallback(() => resolve(), { timeout: 140 });
    } else {
      setTimeout(resolve, 35);
    }
  });
}

function paintAlphaToCanvas(canvas, alphaPixels, width, height, darkSurface) {
  canvas.width = width;
  canvas.height = height;
  const ctx = canvas.getContext('2d');
  if (!ctx) {
    throw new Error('2D canvas context unavailable');
  }
  const imgData = ctx.createImageData(width, height);
  const inkR = darkSurface ? 245 : 18;
  const inkG = darkSurface ? 245 : 18;
  const inkB = darkSurface ? 242 : 16;

  for (let i = 0; i < alphaPixels.length; i++) {
    const o = i * 4;
    imgData.data[o] = inkR;
    imgData.data[o + 1] = inkG;
    imgData.data[o + 2] = inkB;
    imgData.data[o + 3] = alphaPixels[i];
  }
  ctx.putImageData(imgData, 0, 0);
  canvas.hidden = false;
  canvas.dataset.rendered = 'true';
}

function buildBrowserFontStack(fontEntry, size) {
  const families = [`"${fontEntry.familyToken}"`];
  for (const fb of state.fallbackFonts) {
    if (fb && fb.loaded && fb.nativeReady && fb.familyToken) {
      families.push(`"${fb.familyToken}"`);
    }
  }
  return `${size}px ${families.join(', ')}`;
}

function detectBrowserSubpixelAdvances(fontEntry, size, text) {
  if (!fontEntry || !fontEntry.nativeReady || typeof document === 'undefined') {
    return false;
  }
  const probeCanvas = document.createElement('canvas');
  const ctx = probeCanvas.getContext('2d');
  if (!ctx) return false;
  ctx.font = buildBrowserFontStack(fontEntry, size);

  const samples = [];
  const seen = new Set();
  for (const ch of text || '') {
    if (ch <= ' ' || ch === '\u00a0' || seen.has(ch)) continue;
    seen.add(ch);
    samples.push(ch);
    if (samples.length >= 16) break;
  }
  if (samples.length === 0) {
    for (const ch of 'Haeon0123') samples.push(ch);
  }

  const widths = samples.map((ch) => ctx.measureText(ch).width);
  return hasFractionalAdvances(widths);
}

function detectBrowserHintingEnabled(fontEntry, size, text, useSubpixelLayout, calOpts = null) {
  if (!fontEntry || !fontEntry.nativeReady || typeof globalThis.renderText !== 'function') {
    return true;
  }
  const hasBasicLatin = Boolean(fontEntry.meta && fontEntry.meta.hasBasicLatin);
  const isIconFont = Boolean(fontEntry.meta && fontEntry.meta.isIconFont);
  const probe = pickHintingProbeText(text, hasBasicLatin, isIconFont);
  // Cap probe size so hinting auto-detection stays fast and bounded even at huge font sizes.
  // If the requested size lands on an integer-aligned scale (e.g. 16px/48px at
  // UPM 512) where hinted and unhinted probe glyphs tie, retry with coprime sizes.
  const cappedSize = Math.max(8, Math.min(size, 64));
  const probeSizes = [cappedSize];
  if (cappedSize !== 34) probeSizes.push(34);
  if (cappedSize !== 29) probeSizes.push(29);

  for (const probeSize of probeSizes) {
    try {
      const resOn = globalThis.renderText(fontEntry.id, probe, probeSize, 0, 1.35, 'canvas2d', useSubpixelLayout, true, calOpts);
      const resOff = globalThis.renderText(fontEntry.id, probe, probeSize, 0, 1.35, 'canvas2d', useSubpixelLayout, false, calOpts);
      if (typeof resOn === 'string' || typeof resOff === 'string') {
        continue;
      }
      const refOn = renderBrowserReference(fontEntry, resOn, probeSize);
      const refOff = renderBrowserReference(fontEntry, resOff, probeSize);
      const diffOn = computeByteBitDiff(resOn.pixels, refOn.alpha, resOn.width, resOn.height);
      const diffOff = computeByteBitDiff(resOff.pixels, refOff.alpha, resOff.width, resOff.height);
      if (diffOff.diffBytes !== diffOn.diffBytes) {
        return diffOn.diffBytes < diffOff.diffBytes;
      }
      if (diffOff.meanAbsDiff !== diffOn.meanAbsDiff) {
        return diffOn.meanAbsDiff < diffOff.meanAbsDiff;
      }
    } catch {
      return true;
    }
  }
  return true;
}

function calibrateCanvas2DForBrowser(fontEntry, size, text, useSubpixelLayout, hintingMode) {
  const skiaPreset = CANVAS2D_CALIBRATION_MODES['skia-linux'].preset;
  if (!fontEntry || !fontEntry.nativeReady || typeof globalThis.renderText !== 'function') {
    return {
      hintingEnabled: hintingMode !== 'off',
      ...skiaPreset,
      matchedSkia: true,
    };
  }

  const hasBasicLatin = Boolean(fontEntry.meta && fontEntry.meta.hasBasicLatin);
  const isIconFont = Boolean(fontEntry.meta && fontEntry.meta.isIconFont);
  const probe = pickHintingProbeText(text, hasBasicLatin, isIconFont);
  const probeSize = Math.max(8, Math.min(size, 64));
  const cacheKey = `${fontEntry.id}|${probeSize}|${useSubpixelLayout ? 1 : 0}|${hintingMode}|${probe}`;
  const cached = state.calibrationCache.get(cacheKey);
  if (cached) {
    return cached;
  }

  // Stage 0: Fast exact Linux Skia check. On Linux Chrome 156 this hits ~0% ink diff
  // and immediately exits without running any extra calibration probes.
  const skiaHint =
    hintingMode === 'on'
      ? true
      : hintingMode === 'off'
        ? false
        : detectBrowserHintingEnabled(fontEntry, size, text, useSubpixelLayout, skiaPreset);

  let skiaBaselineRMSE = Infinity;
  let skiaBaselineResult = {
    hintingEnabled: skiaHint,
    ...skiaPreset,
    matchedSkia: true,
  };

  try {
    const skiaRes = globalThis.renderText(
      fontEntry.id,
      probe,
      probeSize,
      0,
      1.35,
      'canvas2d',
      useSubpixelLayout,
      skiaHint,
      skiaPreset
    );
    if (typeof skiaRes !== 'string') {
      const skiaRef = renderBrowserReference(fontEntry, skiaRes, probeSize);
      const skiaDiff = computeByteBitDiff(skiaRes.pixels, skiaRef.alpha, skiaRes.width, skiaRes.height);
      const inkSqErr = skiaDiff.inkUnionBytes > 0
        ? (skiaDiff.rmse * skiaDiff.rmse * skiaDiff.totalBytes) / skiaDiff.inkUnionBytes
        : 0;
      skiaBaselineRMSE = Math.sqrt(Math.max(0, inkSqErr));
      if (skiaDiff.inkDiffBytesPct < 1.0 && skiaDiff.inkMeanAbsDiff < 1.0) {
        if (state.calibrationCache.size >= 128) {
          state.calibrationCache.clear();
        }
        state.calibrationCache.set(cacheKey, skiaBaselineResult);
        return skiaBaselineResult;
      }
    }
  } catch {
    return skiaBaselineResult;
  }

  // Stage 1: Non-Skia host browser (e.g. macOS Safari CoreGraphics, macOS Chrome,
  // Windows DirectWrite, Firefox). Search subtle outline stem darkening + smooth
  // SkMaskGamma (gamma, contrast) on the short 1-3 char probe.
  const hintCandidates = hintingMode === 'on' ? [true] : hintingMode === 'off' ? [false] : [false, true];
  const refByLayout = new Map();
  let bestScore = skiaBaselineRMSE;
  let bestResult = skiaBaselineResult;

  for (const hintOpt of hintCandidates) {
    for (const sd of STEM_DARKEN_CANDIDATES) {
      let rawRes;
      try {
        rawRes = globalThis.renderText(
          fontEntry.id,
          probe,
          probeSize,
          0,
          1.35,
          'canvas2d',
          useSubpixelLayout,
          hintOpt,
          {
            gammaEnabled: false,
            gammaExponent: 1.0,
            gammaContrast: 0.0,
            stemDarkenX: sd.x,
            stemDarkenY: sd.y,
          }
        );
      } catch {
        continue;
      }
      if (typeof rawRes === 'string') {
        continue;
      }
      const layoutKey = `${rawRes.width}|${rawRes.height}|${rawRes.originX}|${rawRes.baselines[0]}`;
      let ref = refByLayout.get(layoutKey);
      if (!ref) {
        ref = renderBrowserReference(fontEntry, rawRes, probeSize);
        refByLayout.set(layoutKey, ref);
      }
      const fit = fitGammaContrastLUT(rawRes.pixels, ref.alpha, rawRes.width, rawRes.height);
      // Small regularization prefers minimal stem dilation when RMSE ties.
      const score = fit.inkRMSE + 0.15 * (sd.x + sd.y);
      if (score + 0.25 < bestScore) {
        bestScore = score;
        bestResult = {
          hintingEnabled: hintOpt,
          gammaEnabled: fit.gammaEnabled,
          gammaExponent: fit.gammaExponent,
          gammaContrast: fit.gammaContrast,
          stemDarkenX: sd.x,
          stemDarkenY: sd.y,
          matchedSkia: false,
        };
      }
    }
  }

  if (state.calibrationCache.size >= 128) {
    state.calibrationCache.clear();
  }
  state.calibrationCache.set(cacheKey, bestResult);
  return bestResult;
}

function updateWasmPanelTitle() {
  if (!els.wasmPanelTitle) return;
  const meta = RENDER_PROFILES[state.renderProfile] || RENDER_PROFILES.freetype;
  const hintLabel = state.effectiveHinting ? 'Hinting On' : 'Hinting Off';
  const suffix = state.hintingMode === 'auto' ? `${hintLabel} (Auto)` : hintLabel;
  if (state.renderProfile === 'canvas2d') {
    const calBadge = formatCalibrationBadge(state.calibrationMode, state.effectiveCalibration);
    els.wasmPanelTitle.textContent = `FreeType-Go WASM · ${meta.label} · ${suffix} · ${calBadge}`;
  } else {
    els.wasmPanelTitle.textContent = `FreeType-Go WASM · ${meta.label} · ${suffix}`;
  }
}

function updateNativePanelTitle() {
  if (!els.nativePanelTitle) return;
  const info = state.browserEngine;
  if (info && info.rasterizer && info.rasterizer !== 'Native') {
    els.nativePanelTitle.textContent = `Browser Native (${info.browser} · ${info.rasterizer})`;
  } else {
    els.nativePanelTitle.textContent = 'Browser Native (Canvas 2D)';
  }
}

function syncCalibrationFieldVisibility() {
  if (els.calibrationField) {
    els.calibrationField.hidden = state.renderProfile !== 'canvas2d';
  }
}

function renderBrowserReference(fontEntry, wasmResult, size) {
  const { width, height, lines, originX, baselines, lineDirections } = wasmResult;
  const start = performance.now();
  const offscreen = document.createElement('canvas');
  offscreen.width = width;
  offscreen.height = height;
  const ctx = offscreen.getContext('2d', { willReadFrequently: true });
  if (!ctx) {
    throw new Error('2D offscreen canvas context unavailable');
  }
  ctx.clearRect(0, 0, width, height);
  ctx.fillStyle = '#000000';
  ctx.textBaseline = 'alphabetic';
  ctx.textAlign = 'left';
  ctx.font = buildBrowserFontStack(fontEntry, size);

  for (let i = 0; i < lines.length; i++) {
    if (lines[i]) {
      ctx.direction = lineDirections && lineDirections[i] === 'rtl' ? 'rtl' : 'ltr';
      ctx.fillText(lines[i], originX, baselines[i]);
    }
  }

  const rgba = ctx.getImageData(0, 0, width, height).data;
  const alpha = new Uint8Array(width * height);
  for (let i = 0; i < alpha.length; i++) {
    alpha[i] = rgba[i * 4 + 3];
  }
  const line0WidthPx = lines[0] ? ctx.measureText(lines[0]).width : 0;
  const elapsedMs = Math.round((performance.now() - start) * 100) / 100;
  return { alpha, elapsedMs, line0WidthPx };
}

function updateDiffLegend() {
  if (state.diffMode === 'signed') {
    els.diffLegend.textContent = 'Blue = FreeType-Go stronger · Red = Browser Native stronger · Gray = match';
  } else if (state.diffMode === 'hamming') {
    els.diffLegend.textContent = 'Teal (1–2 bits) to Amber (4 bits) to Crimson (7–8 bits) per byte';
  } else {
    els.diffLegend.textContent = 'Amber to crimson = higher byte XOR (a ^ b) · Gray = identical ink';
  }
}

function paintDiffCanvas() {
  if (!state.lastRender || !state.lastRender.refPixels) return;
  const { width, height, wasmPixels, refPixels } = state.lastRender;
  const rgba = renderDiffRGBA(wasmPixels, refPixels, state.diffMode, state.surface === 'dark');
  els.diffCanvas.width = width;
  els.diffCanvas.height = height;
  const ctx = els.diffCanvas.getContext('2d');
  if (!ctx) {
    throw new Error('2D diff canvas context unavailable');
  }
  const imgData = new ImageData(rgba, width, height);
  ctx.putImageData(imgData, 0, 0);
  els.diffCanvas.hidden = false;
  els.diffCanvas.dataset.rendered = 'true';
  els.diffPlaceholder.hidden = true;
}

function renderDiffStats(stats) {
  const fmtInt = (n) => Math.round(n).toLocaleString();
  const fmtHex = (v) => '0x' + (v & 0xff).toString(16).toUpperCase().padStart(2, '0');

  els.statExactPct.textContent = `${stats.exactMatchPct.toFixed(2)}%`;
  els.statExactSub.textContent = `${fmtInt(stats.exactMatchBytes)} / ${fmtInt(stats.totalBytes)} B`;

  els.statBitPct.textContent = `${stats.bitDiffPct.toFixed(3)}%`;
  els.statBitSub.textContent = `${fmtInt(stats.xorBitDiffs)} / ${fmtInt(stats.totalBits)} bits`;

  els.statInkBytePct.textContent = `${stats.inkDiffBytesPct.toFixed(1)}%`;
  els.statInkByteSub.textContent = `WASM+${fmtInt(stats.wasmOnlyBytes)} · Native+${fmtInt(stats.refOnlyBytes)}`;

  els.statInkBitPct.textContent = `${stats.inkBitDiffPct.toFixed(1)}%`;
  els.statInkBitSub.textContent = `${fmtInt(stats.inkXorBitDiffs)} bits in ${fmtInt(stats.inkUnionBytes)} B ink`;

  els.statXorIntensity.textContent = `avg ${stats.inkMeanXorByte.toFixed(1)}`;
  els.statMaeRmse.textContent = `max ${fmtHex(stats.maxXorByte)} · MAE ${stats.meanAbsDiff.toFixed(1)} · RMSE ${stats.rmse.toFixed(1)}`;

  els.statIoU.textContent = `${stats.inkIoUPct.toFixed(1)}% IoU`;
  els.statPsnr.textContent = Number.isFinite(stats.psnrDb)
    ? `PSNR ${stats.psnrDb.toFixed(2)} dB`
    : 'PSNR ∞ dB (exact)';

  els.diffStats.hidden = false;

  // Bit-plane breakdown (MSB bit 7 down to LSB bit 0)
  const maxPlane = Math.max(1, ...stats.bitPlaneDiffs);
  const msbTotal = stats.bitPlaneDiffs[7] + stats.bitPlaneDiffs[6] + stats.bitPlaneDiffs[5] + stats.bitPlaneDiffs[4];
  const lsbTotal = stats.bitPlaneDiffs[3] + stats.bitPlaneDiffs[2] + stats.bitPlaneDiffs[1] + stats.bitPlaneDiffs[0];
  els.bitPlanesSummary.textContent = `MSB(b7..b4): ${fmtInt(msbTotal)} · LSB(b3..b0): ${fmtInt(lsbTotal)}`;

  els.bitPlanesGrid.innerHTML = '';
  for (let bit = 7; bit >= 0; bit--) {
    const count = stats.bitPlaneDiffs[bit];
    const pct = stats.inkUnionBytes > 0 ? (count / stats.inkUnionBytes) * 100 : 0;
    const heightPct = count > 0 ? Math.max(8, Math.round((count / maxPlane) * 100)) : 0;

    const col = document.createElement('div');
    col.className = 'bit-plane-col';
    col.dataset.msb = bit >= 4 ? 'true' : 'false';
    col.innerHTML = `
      <div class="bit-plane-bar-track" title="Bit ${bit} (0x${(1 << bit).toString(16).toUpperCase().padStart(2, '0')}): ${fmtInt(count)} differing bytes">
        <div class="bit-plane-bar-fill" style="height: ${heightPct}%"></div>
      </div>
      <div class="bit-plane-label mono tabular">
        <span>b${bit}</span>
        <span>${pct.toFixed(0)}%</span>
      </div>
    `;
    els.bitPlanesGrid.appendChild(col);
  }
  els.bitPlanesWrap.hidden = false;
}

function clearRenderView(message) {
  state.lastRender = null;
  els.wasmCanvas.hidden = true;
  els.wasmCanvas.dataset.rendered = 'false';
  els.wasmPlaceholder.hidden = false;
  els.wasmPlaceholder.textContent = message || 'Drop a font file in the sidebar to rasterize text with FreeType-Go WASM.';
  els.wasmMeta.textContent = 'Waiting for font';

  els.nativeCanvas.hidden = true;
  els.nativeCanvas.dataset.rendered = 'false';
  els.nativePlaceholder.hidden = false;
  els.nativePlaceholder.textContent = 'Reference render from the browser\'s native font rasterizer will appear here.';
  els.nativeMeta.textContent = 'FontFace reference';

  els.diffCanvas.hidden = true;
  els.diffCanvas.dataset.rendered = 'false';
  els.diffPlaceholder.hidden = false;
  els.diffPlaceholder.textContent = 'Load a font to inspect pixel-aligned byte XOR and Hamming bit-plane statistics.';
  els.diffStats.hidden = true;
  els.bitPlanesWrap.hidden = true;
}

function updateLibraryHeader() {
  const summary = computePreloadSummary(state.fonts);
  els.fontCount.textContent = String(summary.total);

  if (state.preloadActive && state.preloadTargetCount > 0) {
    const preloaded = Math.min(summary.builtInLoaded, state.preloadTargetCount);
    const pct = Math.min(100, Math.round((preloaded / state.preloadTargetCount) * 100));
    els.libraryTitlePrefix.textContent = '';
    els.libraryTitleSuffix.textContent = ` fonts (preloading ${preloaded}/${state.preloadTargetCount}...)`;
    els.preloadBarWrap.hidden = false;
    els.preloadBarFill.style.width = `${pct}%`;
    els.libraryTitle.title = `${summary.total} fonts (preloading ${preloaded}/${state.preloadTargetCount} featured...)`;
  } else if (summary.builtInPending > 0) {
    els.libraryTitlePrefix.textContent = 'Fonts (';
    els.libraryTitleSuffix.textContent = `) · ${summary.loadedTotal} loaded`;
    els.preloadBarWrap.hidden = true;
    els.preloadBarFill.style.width = '100%';
    els.libraryTitle.title = `Fonts (${summary.total}) · ${summary.loadedTotal} loaded, ${summary.builtInPending} on demand`;
  } else {
    els.libraryTitlePrefix.textContent = 'Loaded Fonts (';
    els.libraryTitleSuffix.textContent = ')';
    els.preloadBarWrap.hidden = true;
    els.preloadBarFill.style.width = '100%';
    els.libraryTitle.title = formatLibraryHeaderText(summary);
  }

  els.clearFontsBtn.hidden = summary.total === 0;
  const manifestCount = state.manifest && Array.isArray(state.manifest.fonts) ? state.manifest.fonts.length : 0;
  els.reloadBuiltInBtn.hidden = !(manifestCount > 0 && summary.builtInTotal === 0);
}

function populateFontItemContent(li, font) {
  li.dataset.selected = font.id === state.selectedFontId ? 'true' : 'false';
  li.dataset.loadStatus = font.loadStatus || 'loaded';
  li.dataset.builtIn = font.builtIn ? 'true' : 'false';

  const displayName = getFontDisplayName(font);
  const nameEl = li.querySelector('.font-name');
  const badgesEl = li.querySelector('.font-badges');
  const metaEl = li.querySelector('.font-meta');
  const submetaEl = li.querySelector('.font-submeta');
  const removeBtn = li.querySelector('.font-remove-btn');

  if (nameEl) nameEl.textContent = displayName;
  if (removeBtn) removeBtn.setAttribute('aria-label', `Remove ${displayName}`);

  if (badgesEl) {
    badgesEl.innerHTML = '';
    if (font.loadStatus === 'loading') {
      const loadingBadge = document.createElement('span');
      loadingBadge.className = 'font-badge font-badge-loading';
      loadingBadge.textContent = 'Loading';
      badgesEl.appendChild(loadingBadge);
    } else if (font.loadStatus === 'error') {
      const errBadge = document.createElement('span');
      errBadge.className = 'font-badge font-badge-error';
      errBadge.textContent = 'Error';
      badgesEl.appendChild(errBadge);
    } else if (font.loadStatus === 'loaded') {
      const loadedBadge = document.createElement('span');
      loadedBadge.className = 'font-badge font-badge-custom';
      loadedBadge.textContent = 'Loaded';
      badgesEl.appendChild(loadedBadge);
    } else {
      const pendingBadge = document.createElement('span');
      pendingBadge.className = 'font-badge font-badge-builtin';
      pendingBadge.textContent = 'Click to load';
      badgesEl.appendChild(pendingBadge);
    }
    const originBadge = document.createElement('span');
    originBadge.className = font.builtIn ? 'font-badge font-badge-builtin' : 'font-badge font-badge-custom';
    originBadge.textContent = font.builtIn ? 'Built-in' : 'Custom';
    badgesEl.appendChild(originBadge);
  }

  if (font.loadStatus === 'loaded' && font.meta) {
    const features = extractFeatureTags(font.meta);
    const primaryMeta = [
      font.meta.container,
      formatBytes(font.meta.byteLength),
      `${font.meta.numGlyphs.toLocaleString()} gl`,
      `UPM ${font.meta.unitsPerEm}`,
    ].join(' · ');

    const subParts = [];
    if (font.builtIn) {
      subParts.push(getCategoryLabel(font.category));
      if (font.license) subParts.push(font.license);
    } else if (font.fileName && font.fileName !== displayName) {
      subParts.push(font.fileName);
    }
    if (features.length > 0) {
      subParts.push(features.join('/'));
    }
    subParts.push(font.nativeReady ? 'Native OK' : 'WASM only');

    if (metaEl) metaEl.textContent = primaryMeta;
    if (submetaEl) submetaEl.textContent = subParts.join(' · ');
  } else if (font.loadStatus === 'error') {
    if (metaEl) {
      metaEl.textContent = [font.format || 'Font', formatBytes(font.byteLength || 0), 'Load failed'].join(' · ');
    }
    if (submetaEl) {
      submetaEl.textContent = font.loadError || 'Click to retry loading';
    }
  } else {
    const statusLabel = font.loadStatus === 'loading' ? 'Loading into WASM...' : 'Click to load';
    if (metaEl) {
      metaEl.textContent = [font.format || 'WOFF2', formatBytes(font.byteLength || 0), statusLabel].join(' · ');
    }
    const subParts = [getCategoryLabel(font.category)];
    if (font.license) subParts.push(font.license);
    if (submetaEl) submetaEl.textContent = subParts.join(' · ');
  }
}

function updateFontItemDOM(font) {
  if (!font) return;
  const li = els.fontList.querySelector(`li[data-font-id="${CSS.escape(font.id)}"]`);
  if (li) {
    populateFontItemContent(li, font);
  }
}

function syncSelectedStatesInDOM() {
  const items = els.fontList.querySelectorAll('li.font-item');
  for (const li of items) {
    li.dataset.selected = li.dataset.fontId === state.selectedFontId ? 'true' : 'false';
  }
  updateActiveFontBar();
}

function renderFontList() {
  updateLibraryHeader();
  els.fontList.innerHTML = '';

  if (state.fonts.length === 0) {
    const empty = document.createElement('li');
    empty.className = 'font-empty';
    empty.id = 'fontEmptyState';
    empty.textContent =
      'Drop one or more font files above, or click "Load 30 built-in" to browse the bundled open-source font catalog.';
    els.fontList.appendChild(empty);
    return;
  }

  const visibleFonts = filterFontEntries(state.fonts, {
    category: state.categoryFilter,
    query: state.searchQuery,
  });

  if (visibleFonts.length === 0) {
    const empty = document.createElement('li');
    empty.className = 'font-empty';
    empty.id = 'fontEmptyState';
    empty.textContent = `No fonts match "${state.searchQuery || getCategoryLabel(state.categoryFilter)}". Try another search or switch back to All.`;
    els.fontList.appendChild(empty);
    return;
  }

  const frag = document.createDocumentFragment();
  for (const font of visibleFonts) {
    const li = document.createElement('li');
    li.className = 'font-item';
    li.dataset.fontId = font.id;

    const selectBtn = document.createElement('button');
    selectBtn.type = 'button';
    selectBtn.className = 'font-select-btn';
    selectBtn.innerHTML = `
      <div class="font-name-row">
        <span class="font-name"></span>
        <span class="font-badges"></span>
      </div>
      <div class="font-meta mono tabular"></div>
      <div class="font-submeta mono"></div>
    `;
    selectBtn.addEventListener('click', () => {
      selectFont(font);
    });

    const actionsWrap = document.createElement('div');
    actionsWrap.className = 'font-item-actions';

    const copyBtn = document.createElement('button');
    copyBtn.type = 'button';
    copyBtn.className = 'font-copy-btn';
    copyBtn.innerHTML = COPY_ICON_SVG;
    copyBtn.title = `Copy font name (${getFontDisplayName(font)})`;
    copyBtn.setAttribute('aria-label', `Copy font name ${getFontDisplayName(font)}`);
    copyBtn.addEventListener('click', async (e) => {
      e.stopPropagation();
      const name = getFontDisplayName(font);
      const ok = await copyTextToClipboard(name);
      if (ok) {
        flashCopiedButton(copyBtn, '✓', COPY_ICON_SVG);
        setStatus(`Copied font name: ${name}`);
      } else {
        setStatus(`Could not copy "${name}" to clipboard`, true);
      }
    });

    const removeBtn = document.createElement('button');
    removeBtn.type = 'button';
    removeBtn.className = 'font-remove-btn';
    removeBtn.textContent = '×';
    removeBtn.title = `Remove ${getFontDisplayName(font)}`;
    removeBtn.addEventListener('click', (e) => {
      e.stopPropagation();
      removeFont(font.id);
    });

    actionsWrap.appendChild(copyBtn);
    actionsWrap.appendChild(removeBtn);

    li.appendChild(selectBtn);
    li.appendChild(actionsWrap);
    populateFontItemContent(li, font);
    frag.appendChild(li);
  }
  els.fontList.appendChild(frag);
  updateActiveFontBar();
}

function sanitizeFamilyToken(raw) {
  const cleaned = String(raw || '').replace(/[^a-zA-Z0-9_-]/g, '_');
  return cleaned || 'FTGoRef_font';
}

function buildManifestFontUrl(file) {
  if (typeof file !== 'string' || !file || file.includes('\0') || file.includes('\\')) {
    return null;
  }
  const segments = file.split('/');
  for (const segment of segments) {
    if (!segment || segment === '.' || segment === '..' || segment.startsWith('.')) {
      return null;
    }
  }
  if (!isSupportedFontFile(segments[segments.length - 1])) {
    return null;
  }
  return 'fonts/' + segments.map(encodeURIComponent).join('/');
}

async function loadFontBytesIntoEngines(id, fontBytes, familyTokenOverride) {
  const meta = globalThis.loadFont(id, fontBytes, 0);
  if (typeof meta === 'string') {
    throw new Error(meta);
  }

  const familyToken = sanitizeFamilyToken(familyTokenOverride || `FTGoRef_${id}`);
  let fontFace = null;
  let nativeReady = false;
  let nativeError = '';

  if (typeof FontFace !== 'undefined' && document.fonts) {
    try {
      fontFace = new FontFace(familyToken, fontBytes.slice().buffer);
      await fontFace.load();
      document.fonts.add(fontFace);
      nativeReady = true;
    } catch (err) {
      nativeError = err && err.message ? err.message : 'Browser FontFace could not load this container';
    }
  } else {
    nativeError = 'Browser FontFace API unavailable';
  }

  return { meta, fontFace, familyToken, nativeReady, nativeError };
}

async function ensureFallbackFontsLoaded() {
  if (state.fallbackLoadPromise) {
    return state.fallbackLoadPromise;
  }
  if (!state.wasmReady || typeof globalThis.loadFont !== 'function') {
    return [];
  }

  state.fallbackLoadPromise = (async () => {
    try {
      const entries = await Promise.all(
        FALLBACK_FONT_SPECS.map(async (spec) => {
          try {
            const resp = await fetch(spec.url);
            if (!resp.ok) {
              throw new Error(`HTTP ${resp.status}`);
            }
            const bytes = new Uint8Array(await resp.arrayBuffer());
            const loaded = await loadFontBytesIntoEngines(spec.id, bytes, spec.familyToken);
            return {
              id: spec.id,
              name: spec.name,
              url: spec.url,
              familyToken: loaded.familyToken,
              fontFace: loaded.fontFace,
              loaded: true,
              nativeReady: loaded.nativeReady,
            };
          } catch (err) {
            console.warn(`Fallback font ${spec.name} unavailable:`, err);
            return null;
          }
        })
      );

      const ready = entries.filter((e) => e && e.loaded);
      state.fallbackFonts = ready;
      if (typeof globalThis.setFallbackFonts === 'function') {
        globalThis.setFallbackFonts(ready.map((e) => e.id));
      }
      if (ready.length === 0) {
        state.fallbackLoadPromise = null;
      }
      return ready;
    } catch (err) {
      state.fallbackLoadPromise = null;
      throw err;
    }
  })();

  return state.fallbackLoadPromise;
}

function disposeFontResources(font) {
  if (!font) return;
  if (font.loadStatus === 'loaded' && typeof globalThis.unloadFont === 'function') {
    globalThis.unloadFont(font.id);
  }
  if (font.fontFace && document.fonts) {
    try {
      document.fonts.delete(font.fontFace);
    } catch {
      // ignore FontFace cleanup errors
    }
  }
}

async function ensureFontLoaded(font) {
  if (!font) return false;
  if (font.loadStatus === 'loaded') return true;
  if (font.loadPromise) return font.loadPromise;
  if (!font.url || !state.wasmReady || typeof globalThis.loadFont !== 'function') {
    return false;
  }

  font.loadStatus = 'loading';
  font.loadError = '';
  updateFontItemDOM(font);
  updateLibraryHeader();

  const promise = (async () => {
    try {
      const resp = await fetch(font.url);
      if (!resp.ok) {
        throw new Error(`HTTP ${resp.status} loading ${font.fileName}`);
      }
      const arrayBuffer = await resp.arrayBuffer();
      const fontBytes = new Uint8Array(arrayBuffer);

      // Font may have been removed/cleared while fetching.
      if (!state.fonts.some((f) => f.id === font.id)) {
        return false;
      }

      const loaded = await loadFontBytesIntoEngines(font.id, fontBytes);

      // Re-check after awaiting browser FontFace load.
      if (!state.fonts.some((f) => f.id === font.id)) {
        if (typeof globalThis.unloadFont === 'function') {
          globalThis.unloadFont(font.id);
        }
        if (loaded.fontFace && document.fonts) {
          try {
            document.fonts.delete(loaded.fontFace);
          } catch {
            // ignore
          }
        }
        return false;
      }

      font.meta = loaded.meta;
      font.fontFace = loaded.fontFace;
      font.familyToken = loaded.familyToken;
      font.nativeReady = loaded.nativeReady;
      font.nativeError = loaded.nativeError;
      font.byteLength = loaded.meta.byteLength || fontBytes.byteLength;
      font.loadStatus = 'loaded';
      font.loadError = '';
      updateFontItemDOM(font);
      updateLibraryHeader();
      return true;
    } catch (err) {
      font.loadStatus = 'error';
      font.loadError = err && err.message ? err.message : String(err);
      updateFontItemDOM(font);
      updateLibraryHeader();
      return false;
    } finally {
      font.loadPromise = null;
    }
  })();

  font.loadPromise = promise;
  return promise;
}

async function selectFont(font) {
  if (!font) return;
  const alreadySelected = state.selectedFontId === font.id;
  if (alreadySelected && font.loadStatus === 'loaded') {
    return;
  }

  state.selectedFontId = font.id;
  syncSelectedStatesInDOM();

  if (font.loadStatus !== 'loaded') {
    const displayName = getFontDisplayName(font);
    setStatus(`Loading ${displayName}...`);
    if (!state.lastRender) {
      els.wasmPlaceholder.textContent = `Loading ${displayName}...`;
      els.wasmMeta.textContent = 'Loading font...';
    }
    const ok = await ensureFontLoaded(font);
    if (state.selectedFontId !== font.id) {
      return;
    }
    if (!ok) {
      setStatus(`Failed to load ${displayName}: ${font.loadError || 'unknown error'}`, true);
      return;
    }
  }

  syncSpecimenForFont(font);
  renderActiveSpecimen();
}

async function startBackgroundPreload(generation) {
  // Bounded smart preload: warm only a small set of lightweight featured fonts
  // (up to MAX_BACKGROUND_PRELOAD_FONTS total, skipping multi-MB Nerd Fonts)
  // so mobile/low-RAM devices never OOM. All remaining catalog fonts stay
  // listed in the sidebar and load instantly on click.
  const lightweightPending = state.fonts
    .filter((f) => f.builtIn && f.loadStatus === 'pending' && (f.byteLength || 0) <= MAX_PRELOAD_FONT_BYTES);
  const alreadyLoaded = state.fonts.filter((f) => f.builtIn && f.loadStatus === 'loaded').length;
  const remainingBudget = Math.max(0, MAX_BACKGROUND_PRELOAD_FONTS - alreadyLoaded);
  const preloadQueue = lightweightPending.slice(0, remainingBudget);

  if (preloadQueue.length === 0) {
    if (generation === state.preloadGeneration) {
      state.preloadActive = false;
      state.preloadTargetCount = 0;
      updateLibraryHeader();
    }
    return;
  }

  state.preloadActive = true;
  state.preloadTargetCount = alreadyLoaded + preloadQueue.length;
  updateLibraryHeader();

  try {
    for (const nextPending of preloadQueue) {
      if (generation !== state.preloadGeneration || !state.wasmReady) {
        break;
      }
      await yieldForBackground();
      if (generation !== state.preloadGeneration || !state.wasmReady) {
        break;
      }
      if (nextPending.loadStatus === 'pending') {
        await ensureFontLoaded(nextPending);
      }
    }
  } finally {
    if (generation === state.preloadGeneration) {
      state.preloadActive = false;
      state.preloadTargetCount = 0;
      updateLibraryHeader();
    }
  }
}

async function populateBuiltInCatalog(manifest) {
  if (!manifest || !Array.isArray(manifest.fonts) || manifest.fonts.length === 0) {
    return;
  }

  const generation = ++state.preloadGeneration;
  const existingIds = new Set(state.fonts.map((f) => f.id));

  for (const item of manifest.fonts) {
    if (!item || typeof item !== 'object' || typeof item.id !== 'string' || !item.id.trim()) {
      continue;
    }
    const fontUrl = buildManifestFontUrl(item.file);
    if (!fontUrl) {
      continue;
    }
    const id = `builtin_${item.id}`;
    if (existingIds.has(id)) continue;
    existingIds.add(id);
    state.fonts.push({
      id,
      manifestId: item.id,
      name: item.name,
      fileName: item.file,
      url: fontUrl,
      category: normalizeFontCategory(item.category),
      format: item.format || 'WOFF2',
      byteLength: item.byteLength || 0,
      license: item.license || '',
      defaultPreset: item.defaultPreset || 'pangram',
      builtIn: true,
      loadStatus: 'pending',
      loadError: '',
      loadPromise: null,
      meta: null,
      fontFace: null,
      familyToken: sanitizeFamilyToken(`FTGoRef_${id}`),
      nativeReady: false,
      nativeError: '',
    });
  }

  const defaultManifestId = pickDefaultFontId(manifest);
  const defaultEntry =
    state.fonts.find((f) => f.manifestId === defaultManifestId) ||
    state.fonts.find((f) => f.builtIn) ||
    null;

  if (!state.selectedFontId && defaultEntry) {
    state.selectedFontId = defaultEntry.id;
  }

  renderFontList();

  if (defaultEntry && state.selectedFontId === defaultEntry.id) {
    setStatus(`Loading ${defaultEntry.name}...`);
    const [ok] = await Promise.all([ensureFontLoaded(defaultEntry), ensureFallbackFontsLoaded()]);
    if (generation === state.preloadGeneration && state.selectedFontId === defaultEntry.id) {
      if (ok) {
        syncSpecimenForFont(defaultEntry);
        renderActiveSpecimen();
      } else {
        setStatus(`Failed to load ${defaultEntry.name}: ${defaultEntry.loadError}`, true);
      }
    }
  } else {
    await ensureFallbackFontsLoaded();
  }

  if (generation === state.preloadGeneration) {
    startBackgroundPreload(generation);
  }
}

async function loadBuiltInManifest() {
  try {
    setStatus('Loading bundled font catalog...');
    const resp = await fetch(MANIFEST_URL);
    if (!resp.ok) {
      throw new Error(`HTTP ${resp.status}`);
    }
    const manifest = await resp.json();
    state.manifest = manifest;
    await populateBuiltInCatalog(manifest);
  } catch (err) {
    renderFontList();
    setStatus(`WASM Ready (built-in catalog unavailable: ${err && err.message ? err.message : String(err)})`);
  }
}

function removeFont(fontId) {
  const idx = state.fonts.findIndex((f) => f.id === fontId);
  if (idx === -1) return;
  const [removed] = state.fonts.splice(idx, 1);
  disposeFontResources(removed);
  for (const key of state.calibrationCache.keys()) {
    if (key.startsWith(`${fontId}|`)) {
      state.calibrationCache.delete(key);
    }
  }

  if (state.selectedFontId === fontId) {
    const nextFont = state.fonts.length > 0 ? state.fonts[Math.max(0, idx - 1)] : null;
    state.selectedFontId = nextFont ? nextFont.id : null;
    renderFontList();
    if (nextFont) {
      selectFont(nextFont);
    } else {
      clearRenderView();
      setStatus('WASM Ready');
    }
    return;
  }

  renderFontList();
}

function clearAllFonts() {
  state.preloadGeneration++;
  state.clearGeneration++;
  state.preloadActive = false;
  state.preloadTargetCount = 0;
  for (const font of state.fonts) {
    disposeFontResources(font);
  }
  state.fonts = [];
  state.selectedFontId = null;
  state.calibrationCache.clear();
  els.fontFile.value = '';
  renderFontList();
  clearRenderView();
  setStatus('Cleared all loaded fonts.');
}

async function addFontFiles(fileList) {
  if (!state.wasmReady || typeof globalThis.loadFont !== 'function') {
    setStatus('WebAssembly runtime is still loading.', true);
    return;
  }
  const files = Array.from(fileList || []);
  if (files.length === 0) return;

  const uploadGeneration = state.clearGeneration;
  let loadedCount = 0;
  let lastError = '';
  let lastLoadedFont = null;
  const newlyAdded = [];
  const disposePendingAdded = () => {
    for (const entry of newlyAdded) {
      disposeFontResources(entry);
    }
    newlyAdded.length = 0;
  };

  for (const file of files) {
    if (uploadGeneration !== state.clearGeneration) {
      disposePendingAdded();
      return;
    }
    if (!isSupportedFontFile(file.name)) {
      lastError = `Unsupported file skipped: ${file.name}`;
      continue;
    }
    if (typeof file.size === 'number' && file.size > MAX_UPLOAD_FONT_BYTES) {
      lastError = `${file.name}: exceeds maximum file size (${formatBytes(MAX_UPLOAD_FONT_BYTES)})`;
      continue;
    }

    try {
      const arrayBuffer = await file.arrayBuffer();
      if (uploadGeneration !== state.clearGeneration) {
        disposePendingAdded();
        return;
      }
      if (arrayBuffer.byteLength > MAX_UPLOAD_FONT_BYTES) {
        lastError = `${file.name}: exceeds maximum file size (${formatBytes(MAX_UPLOAD_FONT_BYTES)})`;
        continue;
      }
      const fontBytes = new Uint8Array(arrayBuffer);
      const id = `font_${state.nextId++}`;
      const loaded = await loadFontBytesIntoEngines(id, fontBytes);
      const entry = {
        id,
        manifestId: null,
        name: formatFontDisplayName(loaded.meta, file.name),
        fileName: file.name,
        url: null,
        category: 'custom',
        format: loaded.meta.container,
        byteLength: loaded.meta.byteLength || fontBytes.byteLength,
        license: '',
        defaultPreset: loaded.meta.isIconFont ? 'fontGlyphs' : 'pangram',
        builtIn: false,
        loadStatus: 'loaded',
        loadError: '',
        loadPromise: null,
        meta: loaded.meta,
        fontFace: loaded.fontFace,
        familyToken: loaded.familyToken,
        nativeReady: loaded.nativeReady,
        nativeError: loaded.nativeError,
      };
      if (uploadGeneration !== state.clearGeneration) {
        disposeFontResources(entry);
        disposePendingAdded();
        return;
      }
      newlyAdded.push(entry);
      loadedCount++;
      lastLoadedFont = entry;
    } catch (err) {
      lastError = `${file.name}: ${err && err.message ? err.message : String(err)}`;
    }
  }

  if (uploadGeneration !== state.clearGeneration) {
    disposePendingAdded();
    return;
  }

  if (loadedCount > 0) {
    // Prepend user-dropped custom fonts so they appear immediately at the top of the sidebar.
    state.fonts = [...newlyAdded, ...state.fonts];
    if (state.categoryFilter !== 'all' || state.searchQuery) {
      setCategoryFilter('all', false);
      state.searchQuery = '';
      els.fontSearch.value = '';
    }
    state.selectedFontId = lastLoadedFont.id;
    syncSpecimenForFont(lastLoadedFont);
    renderFontList();
    renderActiveSpecimen();
    if (lastError) {
      setStatus(`Loaded ${loadedCount} font(s). Warning: ${lastError}`, true);
    }
  } else if (lastError) {
    setStatus(lastError, true);
  }
}

function renderActiveSpecimen() {
  if (!state.wasmReady || typeof globalThis.renderText !== 'function') {
    setStatus('WebAssembly runtime is still loading.', true);
    return;
  }

  const font = getSelectedFont();
  if (!font) {
    setStatus('Select or drop a font file first!', true);
    return;
  }

  if (font.loadStatus !== 'loaded') {
    selectFont(font);
    return;
  }

  const text = els.textInput.value;
  if (!text) {
    setStatus('Enter text to render!', true);
    return;
  }

  const size = parseInt(els.sizeInput.value, 10);
  if (!Number.isFinite(size) || size < 1 || size > 512) {
    setStatus('Enter a valid pixel size (8–512).', true);
    return;
  }

  const lineHeight = parseFloat(els.lineHeightInput.value);
  const safeLineHeight = Number.isFinite(lineHeight) && lineHeight >= 0.8 && lineHeight <= 3.0 ? lineHeight : 1.35;

  const wrapWidth = parseInt(els.wrapWidthInput.value, 10);
  const safeWrapWidth = Number.isFinite(wrapWidth) && wrapWidth >= 0 ? wrapWidth : 480;

  try {
    const useSubpixelLayout =
      state.renderProfile === 'canvas2d' && font.nativeReady
        ? detectBrowserSubpixelAdvances(font, size, text)
        : false;

    let hintingEnabled = true;
    let activeCalibration = null;
    if (state.renderProfile === 'canvas2d') {
      const calMode = normalizeCalibrationMode(state.calibrationMode);
      if (calMode === 'auto' && font.nativeReady) {
        const cal = calibrateCanvas2DForBrowser(font, size, text, useSubpixelLayout, state.hintingMode);
        hintingEnabled = cal.hintingEnabled;
        activeCalibration = cal;
      } else {
        const preset =
          (CANVAS2D_CALIBRATION_MODES[calMode] && CANVAS2D_CALIBRATION_MODES[calMode].preset) ||
          CANVAS2D_CALIBRATION_MODES['skia-linux'].preset;
        activeCalibration = { ...preset, matchedSkia: calMode === 'skia-linux' };
        if (state.hintingMode === 'off') {
          hintingEnabled = false;
        } else if (state.hintingMode === 'on') {
          hintingEnabled = true;
        } else if (calMode === 'macos-cg') {
          hintingEnabled = false;
        } else if (font.nativeReady) {
          hintingEnabled = detectBrowserHintingEnabled(font, size, text, useSubpixelLayout, activeCalibration);
        }
      }
    } else {
      if (state.hintingMode === 'off') {
        hintingEnabled = false;
      } else if (state.hintingMode === 'on') {
        hintingEnabled = true;
      }
    }
    state.effectiveHinting = hintingEnabled;
    state.effectiveCalibration = activeCalibration;
    updateWasmPanelTitle();

    const result = globalThis.renderText(
      font.id,
      text,
      size,
      safeWrapWidth,
      safeLineHeight,
      state.renderProfile,
      useSubpixelLayout,
      hintingEnabled,
      activeCalibration
    );
    if (typeof result === 'string') {
      setStatus(result, true);
      return;
    }

    const darkSurface = state.surface === 'dark';
    paintAlphaToCanvas(els.wasmCanvas, result.pixels, result.width, result.height, darkSurface);
    els.wasmPlaceholder.hidden = true;

    const metaParts = [
      `${result.width}×${result.height}px`,
      `${result.lineCount} ${result.lineCount === 1 ? 'line' : 'lines'}`,
      `${result.glyphCount} glyphs`,
      `${result.renderMs.toFixed(2)} ms`,
    ];
    if (result.fallbackGlyphs > 0) {
      metaParts.push(`${result.fallbackGlyphs} fallback`);
    }
    if (result.missingGlyphs > 0) {
      metaParts.push(`${result.missingGlyphs} missing`);
    }
    els.wasmMeta.textContent = metaParts.join(' · ');

    let refPixels = null;
    let diffStats = null;

    if (state.viewMode === 'compare') {
      if (font.nativeReady) {
        const ref = renderBrowserReference(font, result, size);
        refPixels = ref.alpha;
        paintAlphaToCanvas(els.nativeCanvas, refPixels, result.width, result.height, darkSurface);
        els.nativePlaceholder.hidden = true;
        let nativeLabel = 'Canvas2D';
        if (result.missingGlyphs > 0) {
          nativeLabel = `Canvas2D · fallback for ${result.missingGlyphs} missing`;
        } else if (result.fallbackGlyphs > 0) {
          nativeLabel = `Canvas2D · ${result.fallbackGlyphs} fallback`;
        }
        const nativeParts = [`${result.width}×${result.height}px`, nativeLabel];
        if (
          typeof ref.line0WidthPx === 'number' &&
          typeof result.line0AdvancePx === 'number' &&
          result.line0AdvancePx > 0
        ) {
          const widthDelta = ref.line0WidthPx - result.line0AdvancePx;
          if (Math.abs(widthDelta) >= 0.5) {
            nativeParts.push(`Δw ${widthDelta >= 0 ? '+' : ''}${widthDelta.toFixed(1)}px`);
          }
        }
        nativeParts.push(`${ref.elapsedMs.toFixed(2)} ms`);
        els.nativeMeta.textContent = nativeParts.join(' · ');

        diffStats = computeByteBitDiff(result.pixels, refPixels, result.width, result.height);
        state.lastRender = {
          width: result.width,
          height: result.height,
          wasmPixels: result.pixels,
          refPixels,
          diffStats,
        };
        paintDiffCanvas();
        renderDiffStats(diffStats);
      } else {
        state.lastRender = {
          width: result.width,
          height: result.height,
          wasmPixels: result.pixels,
          refPixels: null,
          diffStats: null,
        };
        els.nativeCanvas.hidden = true;
        els.nativeCanvas.dataset.rendered = 'false';
        els.nativePlaceholder.hidden = false;
        els.nativePlaceholder.textContent = font.nativeError || 'Browser FontFace cannot render this font container.';
        els.nativeMeta.textContent = 'Unavailable';

        els.diffCanvas.hidden = true;
        els.diffCanvas.dataset.rendered = 'false';
        els.diffPlaceholder.hidden = false;
        els.diffPlaceholder.textContent = 'XOR comparison requires Browser FontFace support for this container.';
        els.diffStats.hidden = true;
        els.bitPlanesWrap.hidden = true;
      }
    } else {
      state.lastRender = {
        width: result.width,
        height: result.height,
        wasmPixels: result.pixels,
        refPixels: null,
        diffStats: null,
      };
    }

    const displayName = getFontDisplayName(font);
    if (diffStats) {
      setStatus(
        `${displayName} · ${result.width}×${result.height}px · ${diffStats.exactMatchPct.toFixed(2)}% byte match · ${diffStats.bitDiffPct.toFixed(2)}% bit XOR`
      );
    } else {
      setStatus(`Rendered ${displayName} (${result.width}×${result.height}px, ${result.renderMs.toFixed(2)} ms)`);
    }
  } catch (err) {
    setStatus(`Render failed: ${err && err.message ? err.message : String(err)}`, true);
  }
}

function setViewMode(mode) {
  state.viewMode = mode;
  const isCompare = mode === 'compare';
  els.modeCompareBtn.setAttribute('aria-pressed', String(isCompare));
  els.modeSingleBtn.setAttribute('aria-pressed', String(!isCompare));
  els.compareGrid.dataset.mode = mode;
  els.diffSection.hidden = !isCompare;
  if (getSelectedFont()) {
    renderActiveSpecimen();
  }
}

function setSurface(surface) {
  state.surface = surface;
  const isDark = surface === 'dark';
  els.surfaceLightBtn.setAttribute('aria-pressed', String(!isDark));
  els.surfaceDarkBtn.setAttribute('aria-pressed', String(isDark));
  for (const stage of els.stages) {
    stage.dataset.surface = surface;
  }
  if (state.lastRender) {
    try {
      const { width, height, wasmPixels, refPixels } = state.lastRender;
      paintAlphaToCanvas(els.wasmCanvas, wasmPixels, width, height, isDark);
      if (refPixels) {
        paintAlphaToCanvas(els.nativeCanvas, refPixels, width, height, isDark);
        paintDiffCanvas();
      }
    } catch (err) {
      setStatus(`Canvas update failed: ${err && err.message ? err.message : String(err)}`, true);
    }
  }
}

function setRenderProfile(profile) {
  const normalized = normalizeRenderProfile(profile);
  state.renderProfile = normalized;
  for (const btn of els.renderProfileBtns) {
    btn.setAttribute('aria-pressed', String(btn.dataset.renderProfile === normalized));
  }
  syncCalibrationFieldVisibility();
  updateWasmPanelTitle();
  if (getSelectedFont()) {
    renderActiveSpecimen();
  }
}

function setCalibrationMode(mode) {
  const normalized = normalizeCalibrationMode(mode);
  state.calibrationMode = normalized;
  for (const btn of els.calibrationModeBtns) {
    btn.setAttribute('aria-pressed', String(btn.dataset.calibrationMode === normalized));
  }
  updateWasmPanelTitle();
  if (getSelectedFont() && state.renderProfile === 'canvas2d') {
    renderActiveSpecimen();
  }
}

function setHintingMode(mode) {
  const normalized = normalizeHintingMode(mode);
  state.hintingMode = normalized;
  for (const btn of els.hintingModeBtns) {
    btn.setAttribute('aria-pressed', String(btn.dataset.hintingMode === normalized));
  }
  if (normalized === 'on') {
    state.effectiveHinting = true;
  } else if (normalized === 'off') {
    state.effectiveHinting = false;
  }
  updateWasmPanelTitle();
  if (getSelectedFont()) {
    renderActiveSpecimen();
  }
}

function setDiffMode(mode) {
  state.diffMode = mode;
  for (const btn of els.diffModeBtns) {
    btn.setAttribute('aria-pressed', String(btn.dataset.diffMode === mode));
  }
  updateDiffLegend();
  try {
    paintDiffCanvas();
  } catch (err) {
    setStatus(`Diff render failed: ${err && err.message ? err.message : String(err)}`, true);
  }
}

function setCategoryFilter(category, rerender = true) {
  const normalized = normalizeFontCategory(category);
  state.categoryFilter = normalized;
  for (const btn of els.categoryPillBtns) {
    btn.setAttribute('aria-pressed', String(btn.dataset.category === normalized));
  }
  if (rerender) {
    renderFontList();
  }
}

// Debounced re-render on interactive edits
let renderTimer = null;
function scheduleRender() {
  if (!getSelectedFont()) return;
  if (renderTimer) clearTimeout(renderTimer);
  renderTimer = setTimeout(() => {
    renderTimer = null;
    renderActiveSpecimen();
  }, 110);
}

// Wire event listeners
els.modeCompareBtn.addEventListener('click', () => setViewMode('compare'));
els.modeSingleBtn.addEventListener('click', () => setViewMode('single'));
els.surfaceLightBtn.addEventListener('click', () => setSurface('light'));
els.surfaceDarkBtn.addEventListener('click', () => setSurface('dark'));
els.clearFontsBtn.addEventListener('click', clearAllFonts);
els.reloadBuiltInBtn.addEventListener('click', () => {
  if (state.manifest) {
    populateBuiltInCatalog(state.manifest);
  } else {
    loadBuiltInManifest();
  }
});
els.renderBtn.addEventListener('click', renderActiveSpecimen);

for (const btn of els.diffModeBtns) {
  btn.addEventListener('click', () => setDiffMode(btn.dataset.diffMode));
}
for (const btn of els.renderProfileBtns) {
  btn.addEventListener('click', () => setRenderProfile(btn.dataset.renderProfile));
}
for (const btn of els.hintingModeBtns) {
  btn.addEventListener('click', () => setHintingMode(btn.dataset.hintingMode));
}
for (const btn of els.calibrationModeBtns) {
  btn.addEventListener('click', () => setCalibrationMode(btn.dataset.calibrationMode));
}
for (const btn of els.categoryPillBtns) {
  btn.addEventListener('click', () => setCategoryFilter(btn.dataset.category));
}

els.fontSearch.addEventListener('input', () => {
  state.searchQuery = els.fontSearch.value;
  renderFontList();
});

function setActivePresetButton(key) {
  for (const b of els.presetBtns) {
    b.dataset.active = String(b.dataset.preset === key);
  }
}

function applyPreset(key) {
  const preset = SAMPLE_PRESETS[key];
  if (!preset) return false;
  state.activePreset = key;
  setActivePresetButton(key);
  els.textInput.value = preset.text;
  els.sizeInput.value = String(preset.size);
  els.lineHeightInput.value = String(preset.lineHeight);
  els.wrapWidthInput.value = String(preset.wrapWidth);
  state.userEditedText = false;
  state.autoSwitchedIconPreset = false;
  return true;
}

function applyFontGlyphsPreset(font, isAuto = false) {
  if (!font || !font.meta || !font.meta.sampleGlyphs) return false;
  state.activePreset = 'fontGlyphs';
  setActivePresetButton('fontGlyphs');
  els.textInput.value = font.meta.sampleGlyphs;
  els.sizeInput.value = '34';
  els.lineHeightInput.value = '1.4';
  els.wrapWidthInput.value = '480';
  state.userEditedText = false;
  state.autoSwitchedIconPreset = isAuto;
  return true;
}

function syncSpecimenForFont(font) {
  if (!font || !font.meta || state.userEditedText) return;
  const prefersGlyphPreset = Boolean(
    (font.meta.isIconFont || font.defaultPreset === 'fontGlyphs') && font.meta.sampleGlyphs
  );
  if (prefersGlyphPreset) {
    if (!state.autoSwitchedIconPreset) {
      state.presetBeforeAutoIcon = state.activePreset !== 'fontGlyphs' ? state.activePreset : 'pangram';
    }
    applyFontGlyphsPreset(font, true);
  } else if (state.autoSwitchedIconPreset) {
    applyPreset(state.presetBeforeAutoIcon || 'pangram');
  }
}

for (const btn of els.presetBtns) {
  btn.addEventListener('click', () => {
    const key = btn.dataset.preset;
    if (key === 'fontGlyphs') {
      const font = getSelectedFont();
      if (!font) {
        setStatus('Select or drop a font file first!', true);
        return;
      }
      if (font.loadStatus !== 'loaded') {
        selectFont(font);
        return;
      }
      if (!applyFontGlyphsPreset(font, false)) {
        setStatus('No sample glyphs detected in this font.', true);
        return;
      }
      renderActiveSpecimen();
      return;
    }
    if (!applyPreset(key)) return;
    if (getSelectedFont()) {
      renderActiveSpecimen();
    }
  });
}

if (els.copyActiveFontBtn) {
  els.copyActiveFontBtn.addEventListener('click', async () => {
    const font = getSelectedFont();
    if (!font) return;
    const name = getFontDisplayName(font);
    const ok = await copyTextToClipboard(name);
    if (ok) {
      flashCopiedButton(els.copyActiveFontBtn, 'Copied', 'Copy');
      setStatus(`Copied font name: ${name}`);
    } else {
      setStatus(`Could not copy "${name}" to clipboard`, true);
    }
  });
}

els.textInput.addEventListener('input', () => {
  state.userEditedText = true;
  state.autoSwitchedIconPreset = false;
  for (const b of els.presetBtns) b.dataset.active = 'false';
  scheduleRender();
});
els.sizeInput.addEventListener('input', scheduleRender);
els.lineHeightInput.addEventListener('input', scheduleRender);
els.wrapWidthInput.addEventListener('input', scheduleRender);

// File input + Drag & Drop (zone + window-level convenience)
els.fontFile.addEventListener('change', async () => {
  if (els.fontFile.files && els.fontFile.files.length > 0) {
    await addFontFiles(els.fontFile.files);
    els.fontFile.value = '';
  }
});

let dragDepth = 0;
function onDragOver(e) {
  e.preventDefault();
  e.dataTransfer.dropEffect = 'copy';
  els.dropZone.dataset.dragover = 'true';
}

window.addEventListener('dragenter', (e) => {
  e.preventDefault();
  dragDepth++;
  els.dropZone.dataset.dragover = 'true';
});

window.addEventListener('dragleave', (e) => {
  e.preventDefault();
  dragDepth = Math.max(0, dragDepth - 1);
  if (dragDepth === 0) {
    els.dropZone.dataset.dragover = 'false';
  }
});

window.addEventListener('dragover', onDragOver);
els.dropZone.addEventListener('dragover', onDragOver);

async function onDropFiles(e) {
  e.preventDefault();
  dragDepth = 0;
  els.dropZone.dataset.dragover = 'false';
  if (e.dataTransfer && e.dataTransfer.files && e.dataTransfer.files.length > 0) {
    await addFontFiles(e.dataTransfer.files);
  }
}

window.addEventListener('drop', onDropFiles);

// Initialize WASM (use standard HTTP caching + ETag revalidation so browsers
// reuse compiled WebAssembly modules across visits).
updateDiffLegend();
updateNativePanelTitle();
syncCalibrationFieldVisibility();
const go = new Go();
const wasmUrl = 'freetype.wasm';
const wasmFetch = fetch(wasmUrl);
(typeof WebAssembly.instantiateStreaming === 'function'
  ? WebAssembly.instantiateStreaming(wasmFetch, go.importObject).catch(async () => {
      const resp = await fetch(wasmUrl);
      const bytes = await resp.arrayBuffer();
      return WebAssembly.instantiate(bytes, go.importObject);
    })
  : wasmFetch.then((r) => r.arrayBuffer()).then((b) => WebAssembly.instantiate(b, go.importObject))
)
  .then((result) => {
    state.wasmReady = true;
    const runPromise = go.run(result.instance);
    if (runPromise && typeof runPromise.catch === 'function') {
      runPromise.catch((err) => {
        state.wasmReady = false;
        const msg = err && err.message ? err.message : String(err);
        setStatus('WebAssembly runtime failed: ' + msg, true);
      });
    }
    setStatus('WASM Ready');
    console.log('WASM Ready');
    loadBuiltInManifest();
  })
  .catch((err) => {
    setStatus('Failed to initialize WASM: ' + err.message, true);
  });
