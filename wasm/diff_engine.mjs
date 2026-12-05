// Pure byte-level and bit-level XOR diff engine + font studio helpers.
// Shared between the browser WASM studio and Node unit tests (no DOM dependency).

const POPCOUNT8 = new Uint8Array(256);
for (let i = 0; i < 256; i++) {
  let x = i;
  let c = 0;
  while (x) {
    c += x & 1;
    x >>= 1;
  }
  POPCOUNT8[i] = c;
}

export function popcount8(byte) {
  return POPCOUNT8[byte & 0xff];
}

export const SUPPORTED_FONT_EXTENSIONS = ['.ttf', '.otf', '.woff', '.woff2', '.ttc', '.otc'];

export function isSupportedFontFile(fileName) {
  if (typeof fileName !== 'string') return false;
  const lower = fileName.trim().toLowerCase();
  return SUPPORTED_FONT_EXTENSIONS.some((ext) => lower.endsWith(ext));
}

export function formatBytes(bytes) {
  if (!Number.isFinite(bytes) || bytes < 0) return '0 B';
  if (bytes < 1024) return `${Math.round(bytes)} B`;
  if (bytes < 1024 * 1024) return `${(bytes / 1024).toFixed(1)} KB`;
  return `${(bytes / (1024 * 1024)).toFixed(2)} MB`;
}

export function formatFontDisplayName(meta, fileName = '') {
  if (meta && meta.fullName) return meta.fullName;
  if (meta && meta.family) {
    if (meta.subfamily && meta.subfamily.toLowerCase() !== 'regular') {
      return `${meta.family} ${meta.subfamily}`;
    }
    return meta.family;
  }
  return fileName || 'Untitled Font';
}

export function extractFeatureTags(meta) {
  if (!meta) return [];
  const tags = [];
  if (meta.hasGSUB) tags.push('GSUB');
  if (meta.hasGPOS) tags.push('GPOS');
  if (meta.hasCOLR) tags.push('COLR');
  if (meta.hasVariations) tags.push('VAR');
  return tags;
}

export const RENDER_PROFILES = {
  freetype: {
    id: 'freetype',
    label: 'FreeType',
    description: 'Standard FreeType pipeline (native hinting, integer pixel grid)',
  },
  canvas2d: {
    id: 'canvas2d',
    label: 'Canvas2D',
    description: 'Canvas2D/Skia-compatible pipeline (Y-axis light hinting, 1/4px subpixel phases)',
  },
};

export function normalizeRenderProfile(profile) {
  if (typeof profile === 'string' && profile.trim().toLowerCase() === 'canvas2d') {
    return 'canvas2d';
  }
  return 'freetype';
}

export const HINTING_MODES = {
  auto: {
    id: 'auto',
    label: 'Auto',
    description: 'Match browser Canvas2D hinting automatically (Light at 1x, None on HiDPI/fractional DPR); native hinting in FreeType mode',
  },
  on: {
    id: 'on',
    label: 'On',
    description: 'Enable hinting (Light hinting in Canvas2D mode, native hinting in FreeType mode)',
  },
  off: {
    id: 'off',
    label: 'Off',
    description: 'Disable outline hinting (FT_LOAD_NO_HINTING / SkFontHinting::kNone)',
  },
};

export function normalizeHintingMode(mode) {
  if (typeof mode === 'string') {
    const lower = mode.trim().toLowerCase();
    if (lower === 'on' || lower === 'light' || lower === 'native' || lower === 'true') {
      return 'on';
    }
    if (lower === 'off' || lower === 'none' || lower === 'false') {
      return 'off';
    }
  }
  return 'auto';
}

/**
 * Selects a short 1-3 character probe string for detecting whether the browser's
 * native Canvas2D engine applies vertical hinting on the active font.
 *
 * @param {string} text
 * @param {boolean} hasBasicLatin
 * @param {boolean} isIconFont
 * @returns {string}
 */
export function pickHintingProbeText(text, hasBasicLatin = true, isIconFont = false) {
  if (hasBasicLatin && !isIconFont) {
    return 'Hea';
  }
  const picked = [];
  const seen = new Set();
  for (const ch of text || '') {
    if (ch <= ' ' || ch === '\u00a0' || seen.has(ch)) continue;
    seen.add(ch);
    picked.push(ch);
    if (picked.length >= 3) break;
  }
  return picked.length > 0 ? picked.join('') : 'H';
}

/**
 * Reports whether any measured glyph advance width from a Canvas2D engine is
 * non-integer (indicating subpixel fractional linear advances such as macOS/Windows).
 *
 * @param {Iterable<number>} widths
 * @returns {boolean}
 */
export function hasFractionalAdvances(widths) {
  if (!widths) return false;
  for (const w of widths) {
    if (typeof w === 'number' && Number.isFinite(w) && w > 0) {
      if (Math.abs(w - Math.round(w)) > 1e-3) {
        return true;
      }
    }
  }
  return false;
}

export const SAMPLE_PRESETS = {
  glyph: {
    label: 'Glyph',
    size: 140,
    lineHeight: 1.25,
    wrapWidth: 480,
    text: 'G',
  },
  pangram: {
    label: 'Pangram',
    size: 34,
    lineHeight: 1.35,
    wrapWidth: 480,
    text: 'The quick brown fox jumps over the lazy dog.\nSphinx of black quartz, judge my vow. 0123456789',
  },
  paragraph: {
    label: 'Paragraph',
    size: 22,
    lineHeight: 1.45,
    wrapWidth: 480,
    text: 'Typography is the craft of endowing human language with a durable visual form. Every contour, stem weight, and sidebearing affects legibility across scales.\n\nCompare FreeType-Go rasterization against your browser engine byte by byte and inspect XOR bit-plane differences in real time.',
  },
  code: {
    label: 'Code',
    size: 22,
    lineHeight: 1.45,
    wrapWidth: 480,
    text: 'func xorDiff(a, b uint8) (uint8, int) {\n    x := a ^ b // 0x00..0xFF\n    return x, bits.OnesCount8(x)\n}',
  },
  rtl: {
    label: 'RTL',
    size: 36,
    lineHeight: 1.55,
    wrapWidth: 480,
    text: 'مرحبا بالعالم — العربية 2026\nمَرْحَباً (Hello 123) شָׁלוֹם עוֹלָם',
  },
};

export const FONT_CATEGORIES = [
  { id: 'all', label: 'All' },
  { id: 'sans', label: 'Sans' },
  { id: 'serif', label: 'Serif' },
  { id: 'mono', label: 'Mono' },
  { id: 'nerd-icons', label: 'Nerd & Icons' },
];

const CATEGORY_LABELS = {
  all: 'All',
  sans: 'Sans',
  serif: 'Serif',
  mono: 'Mono',
  'nerd-icons': 'Nerd & Icons',
  custom: 'Custom',
};

export function normalizeFontCategory(category) {
  if (typeof category !== 'string') return 'all';
  const normalized = category.trim().toLowerCase();
  if (Object.prototype.hasOwnProperty.call(CATEGORY_LABELS, normalized)) {
    return normalized;
  }
  return 'all';
}

export function getCategoryLabel(category) {
  const key = normalizeFontCategory(category);
  return CATEGORY_LABELS[key] || 'All';
}

/**
 * Picks the featured default font ID from a manifest object.
 *
 * @param {{ defaultFontId?: string, fonts?: Array<{ id?: string }> } | null | undefined} manifest
 * @returns {string | null}
 */
export function pickDefaultFontId(manifest) {
  if (!manifest || !Array.isArray(manifest.fonts) || manifest.fonts.length === 0) {
    return null;
  }
  if (
    typeof manifest.defaultFontId === 'string' &&
    manifest.fonts.some((f) => f && f.id === manifest.defaultFontId)
  ) {
    return manifest.defaultFontId;
  }
  const first = manifest.fonts.find((f) => f && typeof f.id === 'string' && f.id.length > 0);
  return first ? first.id : null;
}

/**
 * Filters sidebar font entries by category pill and search query.
 *
 * @param {Array<object>} entries
 * @param {{ category?: string, query?: string }} [options]
 * @returns {Array<object>}
 */
export function filterFontEntries(entries, options = {}) {
  if (!Array.isArray(entries) || entries.length === 0) return [];
  const category = normalizeFontCategory(options.category);
  const query = typeof options.query === 'string' ? options.query.trim().toLowerCase() : '';

  return entries.filter((entry) => {
    if (!entry) return false;
    if (category !== 'all') {
      if (category === 'custom') {
        if (entry.builtIn) return false;
      } else if (entry.category !== category) {
        return false;
      }
    }
    if (!query) return true;

    const haystacks = [
      entry.name,
      entry.fileName,
      entry.category,
      getCategoryLabel(entry.category),
      entry.license,
      entry.format,
      entry.meta && entry.meta.family,
      entry.meta && entry.meta.fullName,
    ];
    return haystacks.some((val) => typeof val === 'string' && val.toLowerCase().includes(query));
  });
}

/**
 * Computes preload progress statistics across built-in and custom font entries.
 *
 * @param {Array<object>} entries
 */
export function computePreloadSummary(entries) {
  const list = Array.isArray(entries) ? entries : [];
  let builtInTotal = 0;
  let builtInLoaded = 0;
  let builtInLoading = 0;
  let builtInPending = 0;
  let builtInError = 0;
  let customTotal = 0;
  let loadedTotal = 0;

  for (const entry of list) {
    if (!entry) continue;
    const status = entry.loadStatus || 'loaded';
    if (entry.builtIn) {
      builtInTotal++;
      if (status === 'loaded') {
        builtInLoaded++;
        loadedTotal++;
      } else if (status === 'loading') {
        builtInLoading++;
      } else if (status === 'error') {
        builtInError++;
      } else {
        builtInPending++;
      }
    } else {
      customTotal++;
      if (status === 'loaded') {
        loadedTotal++;
      }
    }
  }

  const remaining = builtInPending + builtInLoading;
  const isPreloading = builtInTotal > 0 && remaining > 0;
  const progressPct = builtInTotal > 0 ? Math.round(((builtInLoaded + builtInError) / builtInTotal) * 100) : 100;

  return {
    total: list.length,
    builtInTotal,
    builtInLoaded,
    builtInLoading,
    builtInPending,
    builtInError,
    customTotal,
    loadedTotal,
    isPreloading,
    progressPct,
  };
}

/**
 * Formats the sidebar library header label based on preload state.
 *
 * @param {ReturnType<typeof computePreloadSummary>} summary
 * @returns {string}
 */
export function formatLibraryHeaderText(summary) {
  if (!summary || summary.total === 0) {
    return 'Loaded Fonts (0)';
  }
  if (summary.isPreloading) {
    return `${summary.total} fonts (preloading ${summary.builtInLoaded}/${summary.builtInTotal}...)`;
  }
  return `Loaded Fonts (${summary.total})`;
}

/**
 * Computes byte-level and bit-level XOR diff statistics between two 8-bit
 * alpha coverage buffers of identical dimensions (width * height).
 *
 * @param {Uint8Array} wasmPixels
 * @param {Uint8Array} refPixels
 * @param {number} width
 * @param {number} height
 */
export function computeByteBitDiff(wasmPixels, refPixels, width, height) {
  const totalBytes = Math.min(wasmPixels.length, refPixels.length, Math.max(0, width * height));
  const totalBits = totalBytes * 8;
  const xorBytes = new Uint8Array(totalBytes);
  const bitPlaneDiffs = [0, 0, 0, 0, 0, 0, 0, 0]; // index 0 = bit 0 (LSB), index 7 = bit 7 (MSB)

  let exactMatchBytes = 0;
  let diffBytes = 0;
  let xorBitDiffs = 0;
  let xorByteSum = 0;
  let maxXorByte = 0;

  let absDiffSum = 0;
  let maxAbsDiff = 0;
  let sqDiffSum = 0;

  let inkUnionBytes = 0;
  let inkIntersectionBytes = 0;
  let inkDiffBytes = 0;
  let inkXorBitDiffs = 0;
  let inkXorByteSum = 0;
  let inkAbsDiffSum = 0;
  let wasmOnlyBytes = 0;
  let refOnlyBytes = 0;

  for (let i = 0; i < totalBytes; i++) {
    const a = wasmPixels[i];
    const b = refPixels[i];
    const x = a ^ b;
    xorBytes[i] = x;

    const aInk = a > 0;
    const bInk = b > 0;
    const inUnion = aInk || bInk;

    if (inUnion) {
      inkUnionBytes++;
      if (aInk && bInk) {
        inkIntersectionBytes++;
      } else if (aInk) {
        wasmOnlyBytes++;
      } else {
        refOnlyBytes++;
      }
    }

    if (x === 0) {
      exactMatchBytes++;
      continue;
    }

    diffBytes++;
    const bits = POPCOUNT8[x];
    xorBitDiffs += bits;
    xorByteSum += x;
    if (x > maxXorByte) maxXorByte = x;

    const abs = a > b ? a - b : b - a;
    absDiffSum += abs;
    if (abs > maxAbsDiff) maxAbsDiff = abs;
    sqDiffSum += abs * abs;

    if (inUnion) {
      inkDiffBytes++;
      inkXorBitDiffs += bits;
      inkXorByteSum += x;
      inkAbsDiffSum += abs;
    }

    // Track per-bit-plane XOR set counts
    if (x & 0x01) bitPlaneDiffs[0]++;
    if (x & 0x02) bitPlaneDiffs[1]++;
    if (x & 0x04) bitPlaneDiffs[2]++;
    if (x & 0x08) bitPlaneDiffs[3]++;
    if (x & 0x10) bitPlaneDiffs[4]++;
    if (x & 0x20) bitPlaneDiffs[5]++;
    if (x & 0x40) bitPlaneDiffs[6]++;
    if (x & 0x80) bitPlaneDiffs[7]++;
  }

  const exactMatchPct = totalBytes > 0 ? (exactMatchBytes / totalBytes) * 100 : 100;
  const diffBytesPct = totalBytes > 0 ? (diffBytes / totalBytes) * 100 : 0;
  const bitDiffPct = totalBits > 0 ? (xorBitDiffs / totalBits) * 100 : 0;
  const meanXorByte = totalBytes > 0 ? xorByteSum / totalBytes : 0;
  const meanAbsDiff = totalBytes > 0 ? absDiffSum / totalBytes : 0;
  const mse = totalBytes > 0 ? sqDiffSum / totalBytes : 0;
  const rmse = Math.sqrt(mse);
  const psnrDb = mse === 0 ? Infinity : 20 * Math.log10(255 / rmse);

  const inkIoUPct = inkUnionBytes > 0 ? (inkIntersectionBytes / inkUnionBytes) * 100 : 100;
  const inkDiffBytesPct = inkUnionBytes > 0 ? (inkDiffBytes / inkUnionBytes) * 100 : 0;
  const inkBitDiffPct = inkUnionBytes > 0 ? (inkXorBitDiffs / (inkUnionBytes * 8)) * 100 : 0;
  const inkMeanXorByte = inkUnionBytes > 0 ? inkXorByteSum / inkUnionBytes : 0;
  const inkMeanAbsDiff = inkUnionBytes > 0 ? inkAbsDiffSum / inkUnionBytes : 0;

  return {
    width,
    height,
    totalBytes,
    totalBits,
    exactMatchBytes,
    exactMatchPct,
    diffBytes,
    diffBytesPct,
    xorBitDiffs,
    bitDiffPct,
    xorByteSum,
    meanXorByte,
    maxXorByte,
    meanAbsDiff,
    maxAbsDiff,
    rmse,
    psnrDb,
    inkUnionBytes,
    inkIntersectionBytes,
    inkIoUPct,
    inkDiffBytes,
    inkDiffBytesPct,
    inkXorBitDiffs,
    inkBitDiffPct,
    inkMeanXorByte,
    inkMeanAbsDiff,
    wasmOnlyBytes,
    refOnlyBytes,
    bitPlaneDiffs,
    xorBytes,
  };
}

/**
 * Generates an RGBA pixel buffer visualizing the diff between two 8-bit coverage buffers.
 *
 * @param {Uint8Array} wasmPixels
 * @param {Uint8Array} refPixels
 * @param {'xor'|'signed'|'hamming'} mode
 * @param {boolean} darkSurface
 * @returns {Uint8ClampedArray}
 */
export function renderDiffRGBA(wasmPixels, refPixels, mode = 'xor', darkSurface = false) {
  const n = Math.min(wasmPixels.length, refPixels.length);
  const rgba = new Uint8ClampedArray(n * 4);

  for (let i = 0; i < n; i++) {
    const a = wasmPixels[i];
    const b = refPixels[i];
    const x = a ^ b;
    const o = i * 4;

    if (mode === 'signed') {
      if (a === b) {
        if (a > 0) {
          // Matching ink shown faintly in neutral gray so glyph silhouette remains anchored
          const shade = darkSurface ? 160 : 140;
          rgba[o] = shade;
          rgba[o + 1] = shade;
          rgba[o + 2] = shade;
          rgba[o + 3] = Math.round(a * 0.28);
        }
        continue;
      }
      const delta = a - b;
      const mag = Math.min(255, Math.abs(delta) + 45);
      if (delta > 0) {
        // FreeType-Go WASM stronger -> Cobalt/Cyan
        rgba[o] = darkSurface ? 56 : 29;
        rgba[o + 1] = darkSurface ? 189 : 78;
        rgba[o + 2] = darkSurface ? 248 : 216;
        rgba[o + 3] = mag;
      } else {
        // Browser Native stronger -> Crimson/Coral
        rgba[o] = darkSurface ? 248 : 220;
        rgba[o + 1] = darkSurface ? 113 : 38;
        rgba[o + 2] = darkSurface ? 113 : 38;
        rgba[o + 3] = mag;
      }
      continue;
    }

    if (mode === 'hamming') {
      if (x === 0) {
        if (a > 0) {
          const shade = darkSurface ? 140 : 150;
          rgba[o] = shade;
          rgba[o + 1] = shade;
          rgba[o + 2] = shade;
          rgba[o + 3] = Math.round(a * 0.16);
        }
        continue;
      }
      const bits = POPCOUNT8[x]; // 1..8
      const t = bits / 8;
      // 1-2 bits: Teal -> 4-5 bits: Amber -> 7-8 bits: Crimson
      if (t <= 0.5) {
        const k = t * 2;
        rgba[o] = Math.round(14 + k * (245 - 14));
        rgba[o + 1] = Math.round(165 + k * (158 - 165));
        rgba[o + 2] = Math.round(165 + k * (11 - 165));
      } else {
        const k = (t - 0.5) * 2;
        rgba[o] = Math.round(245 + k * (220 - 245));
        rgba[o + 1] = Math.round(158 + k * (38 - 158));
        rgba[o + 2] = Math.round(11 + k * (38 - 11));
      }
      rgba[o + 3] = Math.min(255, 80 + bits * 22);
      continue;
    }

    // Default: 'xor' byte intensity heatmap
    if (x === 0) {
      if (a > 0) {
        const shade = darkSurface ? 140 : 150;
        rgba[o] = shade;
        rgba[o + 1] = shade;
        rgba[o + 2] = shade;
        rgba[o + 3] = Math.round(a * 0.14);
      }
      continue;
    }
    const norm = x / 255;
    // Perceptual ramp: amber (low XOR) -> vivid orange -> deep crimson (high XOR)
    if (norm < 0.5) {
      const k = norm * 2;
      rgba[o] = Math.round(245 + k * (234 - 245));
      rgba[o + 1] = Math.round(158 + k * (88 - 158));
      rgba[o + 2] = Math.round(11 + k * (12 - 11));
    } else {
      const k = (norm - 0.5) * 2;
      rgba[o] = Math.round(234 + k * (190 - 234));
      rgba[o + 1] = Math.round(88 + k * (18 - 88));
      rgba[o + 2] = Math.round(12 + k * (60 - 12));
    }
    rgba[o + 3] = Math.min(255, Math.round(70 + norm * 185));
  }

  return rgba;
}
