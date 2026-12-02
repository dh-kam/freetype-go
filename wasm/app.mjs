import {
  RENDER_PROFILES,
  SAMPLE_PRESETS,
  computeByteBitDiff,
  extractFeatureTags,
  formatBytes,
  formatFontDisplayName,
  hasFractionalAdvances,
  isSupportedFontFile,
  normalizeRenderProfile,
  renderDiffRGBA,
} from './diff_engine.mjs';

const state = {
  wasmReady: false,
  fonts: [], // { id, fileName, meta, fontFace, familyToken, nativeReady, nativeError }
  selectedFontId: null,
  viewMode: 'compare', // 'compare' | 'single'
  surface: 'light', // 'light' | 'dark'
  diffMode: 'xor', // 'xor' | 'signed' | 'hamming'
  renderProfile: 'freetype', // 'freetype' | 'canvas2d'
  lastRender: null, // { width, height, wasmPixels, refPixels, diffStats }
  nextId: 1,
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
  fontCount: document.getElementById('fontCount'),
  clearFontsBtn: document.getElementById('clearFontsBtn'),
  fontList: document.getElementById('fontList'),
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
  stages: Array.from(document.querySelectorAll('.canvas-stage')),
};

function setStatus(message, isError = false) {
  els.status.textContent = message;
  els.status.dataset.error = isError ? 'true' : 'false';
}

function getSelectedFont() {
  return state.fonts.find((f) => f.id === state.selectedFontId) || null;
}

function paintAlphaToCanvas(canvas, alphaPixels, width, height, darkSurface) {
  canvas.width = width;
  canvas.height = height;
  const ctx = canvas.getContext('2d');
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

function detectBrowserSubpixelAdvances(fontEntry, size, text) {
  if (!fontEntry || !fontEntry.nativeReady || typeof document === 'undefined') {
    return false;
  }
  const probeCanvas = document.createElement('canvas');
  const ctx = probeCanvas.getContext('2d');
  if (!ctx) return false;
  ctx.font = `${size}px "${fontEntry.familyToken}"`;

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

function renderBrowserReference(fontEntry, wasmResult, size) {
  const { width, height, lines, originX, baselines } = wasmResult;
  const start = performance.now();
  const offscreen = document.createElement('canvas');
  offscreen.width = width;
  offscreen.height = height;
  const ctx = offscreen.getContext('2d', { willReadFrequently: true });
  ctx.clearRect(0, 0, width, height);
  ctx.fillStyle = '#000000';
  ctx.textBaseline = 'alphabetic';
  ctx.textAlign = 'left';
  ctx.font = `${size}px "${fontEntry.familyToken}"`;

  for (let i = 0; i < lines.length; i++) {
    if (lines[i]) {
      ctx.fillText(lines[i], originX, baselines[i]);
    }
  }

  const rgba = ctx.getImageData(0, 0, width, height).data;
  const alpha = new Uint8Array(width * height);
  for (let i = 0; i < alpha.length; i++) {
    alpha[i] = rgba[i * 4 + 3];
  }
  const elapsedMs = Math.round((performance.now() - start) * 100) / 100;
  return { alpha, elapsedMs };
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

function renderFontList() {
  els.fontCount.textContent = String(state.fonts.length);
  els.clearFontsBtn.hidden = state.fonts.length === 0;
  els.fontList.innerHTML = '';

  if (state.fonts.length === 0) {
    const empty = document.createElement('li');
    empty.className = 'font-empty';
    empty.id = 'fontEmptyState';
    empty.textContent =
      'Drop one or more font files above to inspect SFNT metadata, switch between typefaces, and compare FreeType-Go WASM output against the browser engine byte by byte.';
    els.fontList.appendChild(empty);
    return;
  }

  for (const font of state.fonts) {
    const li = document.createElement('li');
    li.className = 'font-item';
    li.dataset.fontId = font.id;
    li.dataset.selected = font.id === state.selectedFontId ? 'true' : 'false';

    const selectBtn = document.createElement('button');
    selectBtn.type = 'button';
    selectBtn.className = 'font-select-btn';

    const displayName = formatFontDisplayName(font.meta, font.fileName);
    const features = extractFeatureTags(font.meta);
    const primaryMeta = [
      font.meta.container,
      formatBytes(font.meta.byteLength),
      `${font.meta.numGlyphs.toLocaleString()} gl`,
      `UPM ${font.meta.unitsPerEm}`,
    ].join(' · ');

    const subParts = [];
    if (font.fileName && font.fileName !== displayName) {
      subParts.push(font.fileName);
    }
    if (features.length > 0) {
      subParts.push(features.join('/'));
    }
    subParts.push(font.nativeReady ? 'Native OK' : 'WASM only');

    selectBtn.innerHTML = `
      <div class="font-name-row">
        <span class="font-name"></span>
      </div>
      <div class="font-meta mono tabular"></div>
      <div class="font-submeta mono"></div>
    `;
    selectBtn.querySelector('.font-name').textContent = displayName;
    selectBtn.querySelector('.font-meta').textContent = primaryMeta;
    selectBtn.querySelector('.font-submeta').textContent = subParts.join(' · ');

    selectBtn.addEventListener('click', () => {
      if (state.selectedFontId !== font.id) {
        state.selectedFontId = font.id;
        syncSpecimenForFont(font);
        renderFontList();
        renderActiveSpecimen();
      }
    });

    const removeBtn = document.createElement('button');
    removeBtn.type = 'button';
    removeBtn.className = 'font-remove-btn';
    removeBtn.textContent = '×';
    removeBtn.setAttribute('aria-label', `Remove ${displayName}`);
    removeBtn.addEventListener('click', (e) => {
      e.stopPropagation();
      removeFont(font.id);
    });

    li.appendChild(selectBtn);
    li.appendChild(removeBtn);
    els.fontList.appendChild(li);
  }
}

function removeFont(fontId) {
  const idx = state.fonts.findIndex((f) => f.id === fontId);
  if (idx === -1) return;
  const [removed] = state.fonts.splice(idx, 1);
  if (typeof globalThis.unloadFont === 'function') {
    globalThis.unloadFont(removed.id);
  }
  if (removed.fontFace && document.fonts) {
    try {
      document.fonts.delete(removed.fontFace);
    } catch {
      // ignore FontFace cleanup errors
    }
  }
  if (state.selectedFontId === fontId) {
    state.selectedFontId = state.fonts.length > 0 ? state.fonts[Math.max(0, idx - 1)].id : null;
  }
  renderFontList();
  if (state.selectedFontId) {
    renderActiveSpecimen();
  } else {
    clearRenderView();
    setStatus('WASM Ready');
  }
}

function clearAllFonts() {
  for (const font of state.fonts) {
    if (typeof globalThis.unloadFont === 'function') {
      globalThis.unloadFont(font.id);
    }
    if (font.fontFace && document.fonts) {
      try {
        document.fonts.delete(font.fontFace);
      } catch {
        // ignore
      }
    }
  }
  state.fonts = [];
  state.selectedFontId = null;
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

  let loadedCount = 0;
  let lastError = '';
  let lastLoadedId = null;

  for (const file of files) {
    if (!isSupportedFontFile(file.name)) {
      lastError = `Unsupported file skipped: ${file.name}`;
      continue;
    }

    try {
      const arrayBuffer = await file.arrayBuffer();
      const fontBytes = new Uint8Array(arrayBuffer);
      const id = `font_${state.nextId++}`;
      const meta = globalThis.loadFont(id, fontBytes, 0);
      if (typeof meta === 'string') {
        lastError = `${file.name}: ${meta}`;
        continue;
      }

      // Register the exact same bytes with the Browser Native FontFace API for comparison
      const familyToken = `FTGoRef_${id}`;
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

      state.fonts.push({
        id,
        fileName: file.name,
        meta,
        fontFace,
        familyToken,
        nativeReady,
        nativeError,
      });
      loadedCount++;
      lastLoadedId = id;
    } catch (err) {
      lastError = `${file.name}: ${err && err.message ? err.message : String(err)}`;
    }
  }

  if (loadedCount > 0) {
    if (!state.selectedFontId || files.length === 1) {
      state.selectedFontId = lastLoadedId;
    }
    syncSpecimenForFont(getSelectedFont());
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

  const text = els.textInput.value;
  if (!text) {
    setStatus('Enter text to render!', true);
    return;
  }

  const size = parseInt(els.sizeInput.value, 10);
  if (!Number.isFinite(size) || size < 1 || size > 4096) {
    setStatus('Enter a valid pixel size (8–512).', true);
    return;
  }

  const lineHeight = parseFloat(els.lineHeightInput.value);
  const safeLineHeight = Number.isFinite(lineHeight) && lineHeight >= 0.8 && lineHeight <= 3.0 ? lineHeight : 1.35;

  const wrapWidth = parseInt(els.wrapWidthInput.value, 10);
  const safeWrapWidth = Number.isFinite(wrapWidth) && wrapWidth >= 0 ? wrapWidth : 480;

  const useSubpixelLayout =
    state.renderProfile === 'canvas2d' && font.nativeReady
      ? detectBrowserSubpixelAdvances(font, size, text)
      : false;

  const result = globalThis.renderText(
    font.id,
    text,
    size,
    safeWrapWidth,
    safeLineHeight,
    state.renderProfile,
    useSubpixelLayout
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
      const nativeLabel = result.missingGlyphs > 0
        ? `Canvas2D · fallback for ${result.missingGlyphs} missing`
        : 'Canvas2D';
      els.nativeMeta.textContent = `${result.width}×${result.height}px · ${nativeLabel} · ${ref.elapsedMs.toFixed(2)} ms`;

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

  const displayName = formatFontDisplayName(font.meta, font.fileName);
  if (diffStats) {
    setStatus(
      `${displayName} · ${result.width}×${result.height}px · ${diffStats.exactMatchPct.toFixed(2)}% byte match · ${diffStats.bitDiffPct.toFixed(2)}% bit XOR`
    );
  } else {
    setStatus(`Rendered ${displayName} (${result.width}×${result.height}px, ${result.renderMs.toFixed(2)} ms)`);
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
    const { width, height, wasmPixels, refPixels } = state.lastRender;
    paintAlphaToCanvas(els.wasmCanvas, wasmPixels, width, height, isDark);
    if (refPixels) {
      paintAlphaToCanvas(els.nativeCanvas, refPixels, width, height, isDark);
      paintDiffCanvas();
    }
  }
}

function setRenderProfile(profile) {
  const normalized = normalizeRenderProfile(profile);
  state.renderProfile = normalized;
  for (const btn of els.renderProfileBtns) {
    btn.setAttribute('aria-pressed', String(btn.dataset.renderProfile === normalized));
  }
  const meta = RENDER_PROFILES[normalized] || RENDER_PROFILES.freetype;
  if (els.wasmPanelTitle) {
    els.wasmPanelTitle.textContent = `FreeType-Go WASM · ${meta.label}`;
  }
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
  paintDiffCanvas();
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
els.renderBtn.addEventListener('click', renderActiveSpecimen);

for (const btn of els.diffModeBtns) {
  btn.addEventListener('click', () => setDiffMode(btn.dataset.diffMode));
}
for (const btn of els.renderProfileBtns) {
  btn.addEventListener('click', () => setRenderProfile(btn.dataset.renderProfile));
}

function setActivePresetButton(key) {
  for (const b of els.presetBtns) {
    b.dataset.active = String(b.dataset.preset === key);
  }
}

function applyPreset(key) {
  const preset = SAMPLE_PRESETS[key];
  if (!preset) return false;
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
  if (font.meta.isIconFont && font.meta.sampleGlyphs) {
    applyFontGlyphsPreset(font, true);
  } else if (state.autoSwitchedIconPreset && !font.meta.isIconFont) {
    applyPreset('pangram');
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

// Initialize WASM
updateDiffLegend();
const go = new Go();
const wasmUrl = `freetype.wasm?v=${Date.now()}`;
const wasmFetch = fetch(wasmUrl, { cache: 'no-store' });
(typeof WebAssembly.instantiateStreaming === 'function'
  ? WebAssembly.instantiateStreaming(wasmFetch, go.importObject).catch(async () => {
      const resp = await fetch(wasmUrl, { cache: 'no-store' });
      const bytes = await resp.arrayBuffer();
      return WebAssembly.instantiate(bytes, go.importObject);
    })
  : wasmFetch.then((r) => r.arrayBuffer()).then((b) => WebAssembly.instantiate(b, go.importObject))
)
  .then((result) => {
    go.run(result.instance);
    state.wasmReady = true;
    setStatus('WASM Ready');
    console.log('WASM Ready');
  })
  .catch((err) => {
    setStatus('Failed to initialize WASM: ' + err.message, true);
  });
