import test from 'node:test';
import assert from 'node:assert/strict';
import {
  RENDER_PROFILES,
  popcount8,
  isSupportedFontFile,
  formatBytes,
  formatFontDisplayName,
  extractFeatureTags,
  hasFractionalAdvances,
  normalizeRenderProfile,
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

test('hasFractionalAdvances distinguishes integer Linux advances from fractional macOS/Windows advances', () => {
  assert.equal(hasFractionalAdvances([21, 22, 21, 11, 20]), false);
  assert.equal(hasFractionalAdvances([20.0001, 21.9999]), false);
  assert.equal(hasFractionalAdvances([20.4, 20.4, 20.4]), true);
  assert.equal(hasFractionalAdvances([21, 21.55, 20]), true);
  assert.equal(hasFractionalAdvances([0, NaN, -1.5]), false);
  assert.equal(hasFractionalAdvances([]), false);
});


