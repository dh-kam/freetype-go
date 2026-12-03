import test from 'node:test';
import assert from 'node:assert/strict';
import path from 'node:path';
import { getMimeType, resolveStaticAsset } from './static_routes.mjs';
import { computeETag, createRequestHandler, getCacheControl, matchesIfNoneMatch } from '../server.mjs';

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

test('getCacheControl applies public max-age=3600 to /fonts/ and no-cache to app and wasm assets', () => {
  assert.equal(getCacheControl('/fonts/NotoSans-Regular.woff2'), 'public, max-age=3600');
  assert.equal(getCacheControl('/wasm/fonts/manifest.json'), 'public, max-age=3600');
  assert.equal(getCacheControl('/freetype.wasm'), 'no-cache');
  assert.equal(getCacheControl('/app.mjs'), 'no-cache');
  assert.equal(getCacheControl('/'), 'no-cache');
});

test('server request handler emits ETag, Cache-Control, and 304 Not Modified on revalidation', async () => {
  const handler = createRequestHandler(path.resolve('wasm'));

  function invoke(url, headers = {}, method = 'GET') {
    return new Promise((resolve) => {
      let status = 0;
      let resHeaders = {};
      const chunks = [];
      const res = {
        writeHead(code, hdrs) {
          status = code;
          resHeaders = hdrs || {};
        },
        end(body) {
          if (body) chunks.push(Buffer.isBuffer(body) ? body : Buffer.from(body));
          resolve({ status, headers: resHeaders, body: Buffer.concat(chunks) });
        },
      };
      handler({ method, url, headers }, res);
    });
  }

  const fontResp = await invoke('/fonts/manifest.json');
  assert.equal(fontResp.status, 200);
  assert.equal(fontResp.headers['Cache-Control'], 'public, max-age=3600');
  assert.ok(fontResp.headers.ETag, 'expected ETag header on /fonts/manifest.json');

  const revalidated = await invoke('/fonts/manifest.json', { 'if-none-match': fontResp.headers.ETag });
  assert.equal(revalidated.status, 304);
  assert.equal(revalidated.body.length, 0);

  const appResp = await invoke('/app.mjs');
  assert.equal(appResp.status, 200);
  assert.equal(appResp.headers['Cache-Control'], 'no-cache');
  assert.ok(!appResp.headers['Cache-Control'].includes('no-store'));
  assert.ok(matchesIfNoneMatch(appResp.headers.ETag, appResp.headers.ETag));
  assert.ok(computeETag({ size: 123, mtimeMs: 456 }).startsWith('W/"'));
});
