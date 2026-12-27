import test from 'node:test';
import assert from 'node:assert/strict';
import fs from 'node:fs/promises';
import path from 'node:path';
import { createRequire } from 'node:module';
import { fileURLToPath } from 'node:url';

const __filename = fileURLToPath(import.meta.url);
const __dirname = path.dirname(__filename);
const REPO_ROOT = path.resolve(__dirname, '..');
const WASM_DIR = path.join(REPO_ROOT, 'wasm');
const require = createRequire(import.meta.url);

let wasmReadyPromise = null;

async function ensureWasmRuntime() {
  if (wasmReadyPromise) {
    return wasmReadyPromise;
  }
  wasmReadyPromise = (async () => {
    require(path.join(WASM_DIR, 'wasm_exec.js'));
    const go = new globalThis.Go();
    const wasmBytes = await fs.readFile(path.join(WASM_DIR, 'freetype.wasm'));
    const { instance } = await WebAssembly.instantiate(wasmBytes, go.importObject);
    void go.run(instance);

    const deadline = Date.now() + 5000;
    while (typeof globalThis.loadFont !== 'function' && Date.now() < deadline) {
      await new Promise((r) => setTimeout(r, 10));
    }
    assert.equal(typeof globalThis.loadFont, 'function', 'WASM loadFont should be registered');
    assert.equal(typeof globalThis.renderText, 'function', 'WASM renderText should be registered');
    assert.equal(typeof globalThis.renderGlyph, 'function', 'WASM renderGlyph should be registered');
    assert.equal(typeof globalThis.setFallbackFonts, 'function', 'WASM setFallbackFonts should be registered');
    assert.equal(typeof globalThis.unloadFont, 'function', 'WASM unloadFont should be registered');
  })();
  return wasmReadyPromise;
}

test('WASM runtime loads all 30 bundled fonts and fallback TTFs without syscall/js panics', async () => {
  await ensureWasmRuntime();

  const manifest = JSON.parse(await fs.readFile(path.join(WASM_DIR, 'fonts', 'manifest.json'), 'utf8'));
  assert.ok(Array.isArray(manifest.fonts) && manifest.fonts.length >= 30);

  const loadedIds = [];
  for (const item of manifest.fonts) {
    const bytes = new Uint8Array(await fs.readFile(path.join(WASM_DIR, 'fonts', item.file)));
    const id = `builtin_${item.id}`;
    const meta = globalThis.loadFont(id, bytes, 0);
    assert.equal(typeof meta, 'object', `loadFont failed for ${item.file}: ${String(meta)}`);
    assert.equal(meta.id, id);
    assert.ok(meta.numGlyphs > 0, `${item.file} should expose glyphs`);
    loadedIds.push(id);
  }

  // Load fallback RTL fonts and configure fallback chain.
  const fallbackSpecs = [
    { id: 'fallback_arabic', file: 'fallback/NotoSansArabic-Regular.ttf' },
    { id: 'fallback_hebrew', file: 'fallback/NotoSansHebrew-Regular.ttf' },
  ];
  for (const fb of fallbackSpecs) {
    const bytes = new Uint8Array(await fs.readFile(path.join(WASM_DIR, 'fonts', fb.file)));
    const meta = globalThis.loadFont(fb.id, bytes, 0);
    assert.equal(typeof meta, 'object', `fallback loadFont failed for ${fb.file}: ${String(meta)}`);
    loadedIds.push(fb.id);
  }
  assert.equal(globalThis.setFallbackFonts(fallbackSpecs.map((f) => f.id)), true);

  // Render Latin + RTL BiDi text in both FreeType and Canvas2D profiles with string & boolean hinting args.
  const ftRes = globalThis.renderText('builtin_inter', 'Hello مرحبا שלום 2026', 32, 800, 1.4, 'freetype', false, 'on');
  assert.equal(typeof ftRes, 'object', `FreeType renderText failed: ${String(ftRes)}`);
  assert.ok(ftRes.width > 0 && ftRes.height > 0);
  assert.ok(ftRes.pixels instanceof Uint8Array && ftRes.pixels.length === ftRes.width * ftRes.height);

  const c2dRes = globalThis.renderText('builtin_inter', 'The quick brown fox', 28, 800, 1.4, 'canvas2d', true, true, {
    gammaEnabled: true,
    gammaExponent: 1.8,
    gammaContrast: 0.5,
    stemDarkenX: 0.0,
    stemDarkenY: 0.0,
  });
  assert.equal(typeof c2dRes, 'object', `Canvas2D renderText failed: ${String(c2dRes)}`);
  assert.ok(c2dRes.width > 0 && c2dRes.height > 0);

  // Legacy renderGlyph API.
  const interBytes = new Uint8Array(await fs.readFile(path.join(WASM_DIR, 'fonts', 'Inter-Regular.woff2')));
  const glyphRes = globalThis.renderGlyph(interBytes, 'A'.charCodeAt(0), 48, 0);
  assert.equal(typeof glyphRes, 'object', `renderGlyph failed: ${String(glyphRes)}`);
  assert.ok(glyphRes.width > 0 && glyphRes.height > 0);

  // Guard checks on string lengths must return clean errors (never internal syscall/js panics).
  const hugeIdErr = globalThis.loadFont('x'.repeat(300), interBytes, 0);
  assert.equal(typeof hugeIdErr, 'string');
  assert.match(hugeIdErr, /^Error: fontId exceeds maximum length/);

  const hugeTextErr = globalThis.renderText('builtin_inter', 'a'.repeat(30000), 24);
  assert.equal(typeof hugeTextErr, 'string');
  assert.match(hugeTextErr, /^Error: text exceeds maximum length/);

  const hugeProfileErr = globalThis.renderText('builtin_inter', 'Hi', 24, 600, 1.4, 'p'.repeat(100));
  assert.equal(typeof hugeProfileErr, 'string');
  assert.match(hugeProfileErr, /^Error: render profile exceeds maximum length/);

  const hugeHintErr = globalThis.renderText('builtin_inter', 'Hi', 24, 600, 1.4, 'freetype', false, 'h'.repeat(100));
  assert.equal(typeof hugeHintErr, 'string');
  assert.match(hugeHintErr, /^Error: hinting mode exceeds maximum length/);

  // Cleanly unload all loaded fonts.
  assert.equal(globalThis.setFallbackFonts([]), true);
  for (const id of loadedIds) {
    assert.equal(globalThis.unloadFont(id), true, `unloadFont should return true for ${id}`);
  }
  assert.equal(globalThis.unloadFont('x'.repeat(300)), false);
});

function buildMinimalTTFWithOverlappingNameTable() {
  const pushU16 = (arr, v) => arr.push((v >> 8) & 0xff, v & 0xff);
  const pushU32 = (arr, v) => arr.push((v >>> 24) & 0xff, (v >>> 16) & 0xff, (v >>> 8) & 0xff, v & 0xff);

  // Build a name table with 5,460 overlapping records referencing one 65,534-byte UTF-16BE string storage.
  const strLen = 65534;
  const specCount = 5460;
  const specStringOffset = 6 + specCount * 12; // 65526 <= 65535
  const specName = new Uint8Array(specStringOffset + strLen);
  const dv = new DataView(specName.buffer);
  dv.setUint16(0, 0, false);
  dv.setUint16(2, specCount, false);
  dv.setUint16(4, specStringOffset, false);
  // Record 0: valid short family name "TestName" at offset 0 (len 16), platform 3 enc 1 lang 0x0409 (score 40).
  // Remaining 5459 records: same score 40 (or whitespace-only) pointing to the full 65,534-byte UTF-16BE payload.
  const sample = 'TestName';
  for (let i = 0; i < sample.length; i++) {
    dv.setUint16(specStringOffset + i * 2, sample.charCodeAt(i), false);
  }
  for (let i = sample.length; i < strLen / 2; i++) {
    dv.setUint16(specStringOffset + i * 2, 0x0041, false); // 'A'
  }
  // Put valid short record at index 0 for nameID 1, and make 5459 records for nameID 4 (fullName) with all-space UTF-16BE
  // to test BOTH score-skipping AND the cumulative decode byte cap.
  const spaceStrStart = 16;
  const spaceStrLen = strLen - 16;
  for (let i = spaceStrStart; i < strLen; i += 2) {
    dv.setUint16(specStringOffset + i, 0x0020, false); // UTF-16BE space
  }
  // Record 0: nameID=1 -> "TestName"
  dv.setUint16(6 + 0, 3, false);
  dv.setUint16(6 + 2, 1, false);
  dv.setUint16(6 + 4, 0x0409, false);
  dv.setUint16(6 + 6, 1, false);
  dv.setUint16(6 + 8, 16, false);
  dv.setUint16(6 + 10, 0, false);
  for (let i = 1; i < specCount; i++) {
    const off = 6 + i * 12;
    dv.setUint16(off + 0, 3, false);
    dv.setUint16(off + 2, 1, false);
    dv.setUint16(off + 4, 0x0409, false);
    dv.setUint16(off + 6, i % 2 === 0 ? 1 : 4, false);
    dv.setUint16(off + 8, spaceStrLen, false);
    dv.setUint16(off + 10, spaceStrStart, false);
  }

  const head = new Uint8Array(54);
  head[1] = 1;
  head[12] = 0x5f; head[13] = 0x0f; head[14] = 0x3c; head[15] = 0xf5;
  head[18] = 0x03; head[19] = 0xe8; // UPM 1000
  head[50] = 0; head[51] = 1; // long loca

  const maxp = new Uint8Array(32);
  maxp[1] = 1;
  maxp[4] = 0; maxp[5] = 1; // 1 glyph

  const hhea = new Uint8Array(36);
  hhea[1] = 1;
  hhea[4] = 0x03; hhea[5] = 0x20; // ascender 800
  hhea[34] = 0; hhea[35] = 1;

  const hmtx = new Uint8Array(4);
  hmtx[0] = 0x01; hmtx[1] = 0xf4; // advance 500

  const loca = new Uint8Array(8);
  const glyf = new Uint8Array(4);

  const tables = [
    { tag: 'glyf', data: glyf },
    { tag: 'head', data: head },
    { tag: 'hhea', data: hhea },
    { tag: 'hmtx', data: hmtx },
    { tag: 'loca', data: loca },
    { tag: 'maxp', data: maxp },
    { tag: 'name', data: specName },
  ];

  const headerBytes = [];
  pushU32(headerBytes, 0x00010000);
  pushU16(headerBytes, tables.length);
  pushU16(headerBytes, 64);
  pushU16(headerBytes, 2);
  pushU16(headerBytes, 48);

  let offset = 12 + tables.length * 16;
  for (const t of tables) {
    for (let i = 0; i < 4; i++) headerBytes.push(t.tag.charCodeAt(i));
    pushU32(headerBytes, 0);
    pushU32(headerBytes, offset);
    pushU32(headerBytes, t.data.length);
    offset += (t.data.length + 3) & ~3;
  }

  const out = new Uint8Array(offset);
  out.set(headerBytes, 0);
  let pos = 12 + tables.length * 16;
  for (const t of tables) {
    out.set(t.data, pos);
    pos += (t.data.length + 3) & ~3;
  }
  return out;
}

test('WASM loadFont handles dense overlapping name records without DoS', async () => {
  await ensureWasmRuntime();

  const fontBytes = buildMinimalTTFWithOverlappingNameTable();
  const start = performance.now();
  const meta = globalThis.loadFont('adv_overlap_name', fontBytes, 0);
  const elapsedMs = performance.now() - start;

  assert.equal(typeof meta, 'object', `loadFont failed: ${String(meta)}`);
  assert.equal(meta.family, 'TestName');
  assert.ok(elapsedMs < 1000, `parseNameTable took too long (${elapsedMs.toFixed(1)}ms)`);
  assert.equal(globalThis.unloadFont('adv_overlap_name'), true);
});
