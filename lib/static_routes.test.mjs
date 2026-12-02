import test from 'node:test';
import assert from 'node:assert/strict';
import path from 'node:path';
import { getMimeType, resolveStaticAsset } from './static_routes.mjs';

test('getMimeType returns application/wasm for .wasm files', () => {
  assert.equal(getMimeType('/wasm/freetype.wasm'), 'application/wasm');
  assert.equal(getMimeType('/wasm/index.html'), 'text/html; charset=utf-8');
  assert.equal(getMimeType('/wasm/wasm_exec.js'), 'text/javascript; charset=utf-8');
});

test('resolveStaticAsset maps root and /wasm prefixes safely', () => {
  const root = '/app/applet/wasm';
  assert.equal(resolveStaticAsset(root, '/'), path.join(root, 'index.html'));
  assert.equal(resolveStaticAsset(root, '/freetype.wasm?v=1'), path.join(root, 'freetype.wasm'));
  assert.equal(resolveStaticAsset(root, '/wasm/wasm_exec.js'), path.join(root, 'wasm_exec.js'));
});

test('resolveStaticAsset blocks directory traversal and malformed encodings', () => {
  const root = '/app/applet/wasm';
  assert.equal(resolveStaticAsset(root, '/../go.mod'), null);
  assert.equal(resolveStaticAsset(root, '/%2e%2e/Makefile'), null);
  assert.equal(resolveStaticAsset(root, '/%E0%A4%A'), null);
});
