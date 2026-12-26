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
