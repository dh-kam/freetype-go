import test from 'node:test';
import assert from 'node:assert/strict';
import fs from 'node:fs/promises';
import os from 'node:os';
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

test('resolveStaticAsset blocks Go source files, dotfiles, and dot-prefixed segments', () => {
  const root = '/app/applet/wasm';
  assert.equal(resolveStaticAsset(root, '/main.go'), null);
  assert.equal(resolveStaticAsset(root, '/wasm/main.go'), null);
  assert.equal(resolveStaticAsset(root, '/.env'), null);
  assert.equal(resolveStaticAsset(root, '/.git/config'), null);
  assert.equal(resolveStaticAsset(root, '/fonts/.secret.json'), null);
  assert.equal(resolveStaticAsset(root, '/..app.mjs'), null);
  assert.equal(resolveStaticAsset(root, '/fonts/LICENSES.md'), null);
  assert.equal(resolveStaticAsset(root, '/fonts/../app.mjs'), path.join(root, 'app.mjs'));
});

test('server blocks /main.go, normalizes /fonts/../app.mjs Cache-Control, and emits security headers', async () => {
  const handler = createRequestHandler(path.resolve('wasm'));

  function invoke(url, headers = {}, method = 'GET') {
    return new Promise((resolve) => {
      let status = 0;
      let resHeaders = {};
      const chunks = [];
      const res = {
        headersSent: false,
        writeHead(code, hdrs) {
          status = code;
          resHeaders = hdrs || {};
          res.headersSent = true;
        },
        end(body) {
          if (body) chunks.push(Buffer.isBuffer(body) ? body : Buffer.from(body));
          resolve({ status, headers: resHeaders, body: Buffer.concat(chunks) });
        },
      };
      handler({ method, url, headers }, res);
    });
  }

  const goResp = await invoke('/main.go');
  assert.equal(goResp.status, 403);
  assert.equal(goResp.headers['X-Content-Type-Options'], 'nosniff');
  assert.equal(goResp.headers['X-Frame-Options'], 'DENY');
  assert.equal(goResp.headers['Referrer-Policy'], 'no-referrer');
  assert.ok(goResp.headers['Content-Security-Policy'].includes("default-src 'self'"));

  assert.equal(getCacheControl('/fonts/../app.mjs'), 'no-cache');
  const normResp = await invoke('/fonts/../app.mjs');
  assert.equal(normResp.status, 200);
  assert.equal(normResp.headers['Cache-Control'], 'no-cache');
  assert.equal(normResp.headers['X-Frame-Options'], 'DENY');
  assert.ok(normResp.headers['Content-Security-Policy'].includes("'wasm-unsafe-eval'"));
});

test('server blocks symlink traversal outside rootDir and in-root symlink to .go', async () => {
  const tmpBase = await fs.mkdtemp(path.join(os.tmpdir(), 'ftgo-static-sec-'));
  try {
    const rootDir = path.join(tmpBase, 'root');
    const outsideFile = path.join(tmpBase, 'secret.json');
    await fs.mkdir(rootDir);
    await fs.writeFile(outsideFile, '{"secret":true}', 'utf8');
    await fs.writeFile(path.join(rootDir, 'main.go'), 'package main\n', 'utf8');
    await fs.writeFile(path.join(rootDir, 'ok.json'), '{"ok":true}', 'utf8');
    await fs.symlink(outsideFile, path.join(rootDir, 'escape.json'));
    await fs.symlink(path.join(rootDir, 'main.go'), path.join(rootDir, 'alias.js'));

    const handler = createRequestHandler(rootDir);
    const invoke = (url) =>
      new Promise((resolve) => {
        let status = 0;
        let resHeaders = {};
        const chunks = [];
        const res = {
          headersSent: false,
          writeHead(code, hdrs) {
            status = code;
            resHeaders = hdrs || {};
            res.headersSent = true;
          },
          end(body) {
            if (body) chunks.push(Buffer.isBuffer(body) ? body : Buffer.from(body));
            resolve({ status, headers: resHeaders, body: Buffer.concat(chunks) });
          },
        };
        handler({ method: 'GET', url, headers: {} }, res);
      });

    const escapeResp = await invoke('/escape.json');
    assert.equal(escapeResp.status, 403);

    const aliasResp = await invoke('/alias.js');
    assert.equal(aliasResp.status, 403);

    const okResp = await invoke('/ok.json');
    assert.equal(okResp.status, 200);
    assert.equal(okResp.body.toString('utf8'), '{"ok":true}');
  } finally {
    await fs.rm(tmpBase, { recursive: true, force: true });
  }
});

test('server does not call writeHead(404) after headersSent on mid-stream error', async () => {
  const handler = createRequestHandler(path.resolve('wasm'));
  let writeHeadCount = 0;
  let destroyed = false;

  const res = {
    headersSent: false,
    writeHead() {
      writeHeadCount++;
      this.headersSent = true;
    },
    end() {
      throw new Error('simulated mid-response failure');
    },
    destroy() {
      destroyed = true;
    },
  };

  await handler({ method: 'GET', url: '/fonts/manifest.json', headers: {} }, res);
  assert.equal(writeHeadCount, 1);
  assert.equal(destroyed, true);
});
