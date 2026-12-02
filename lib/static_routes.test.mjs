import test from 'node:test';
import assert from 'node:assert/strict';
import path from 'node:path';
import { getMimeType, resolveStaticAsset } from './static_routes.mjs';

test('getMimeType returns application/wasm for .wasm files', () => {
  assert.equal(getMimeType('/wasm/freetype.wasm'), 'application/wasm');
  assert.equal(getMimeType('/wasm/index.html'), 'text/html; charset=utf-8');
  assert.equal(getMimeType('/wasm/wasm_exec.js'), 'text/javascript; charset=utf-8');
});

test('getMimeType returns font MIME types for WOFF, WOFF2, TTF, OTF, and collections', () => {
  assert.equal(getMimeType('/fonts/NotoSans-Regular.woff2'), 'font/woff2');
  assert.equal(getMimeType('/fonts/Legacy.WOFF'), 'font/woff');
  assert.equal(getMimeType('/fonts/Inter.ttf'), 'font/ttf');
  assert.equal(getMimeType('/fonts/SourceSans.otf'), 'font/otf');
  assert.equal(getMimeType('/fonts/Apple.ttc'), 'font/collection');
  assert.equal(getMimeType('/fonts/NotoCJK.otc'), 'font/collection');
  assert.equal(getMimeType('/fonts/manifest.json'), 'application/json; charset=utf-8');
});

test('resolveStaticAsset maps root and /wasm prefixes safely', () => {
  const root = '/app/applet/wasm';
  assert.equal(resolveStaticAsset(root, '/'), path.join(root, 'index.html'));
  assert.equal(resolveStaticAsset(root, '/freetype.wasm?v=1'), path.join(root, 'freetype.wasm'));
  assert.equal(resolveStaticAsset(root, '/wasm/wasm_exec.js'), path.join(root, 'wasm_exec.js'));
  assert.equal(resolveStaticAsset(root, '/fonts/manifest.json'), path.join(root, 'fonts', 'manifest.json'));
  assert.equal(
    resolveStaticAsset(root, '/fonts/NotoSans-Regular.woff2'),
    path.join(root, 'fonts', 'NotoSans-Regular.woff2')
  );
});

test('resolveStaticAsset blocks directory traversal and malformed encodings', () => {
  const root = '/app/applet/wasm';
  assert.equal(resolveStaticAsset(root, '/../go.mod'), null);
  assert.equal(resolveStaticAsset(root, '/%2e%2e/Makefile'), null);
  assert.equal(resolveStaticAsset(root, '/%E0%A4%A'), null);
});
