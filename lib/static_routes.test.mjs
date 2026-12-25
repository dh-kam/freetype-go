import test from 'node:test';
import assert from 'node:assert/strict';
import fs from 'node:fs/promises';
import os from 'node:os';
import path from 'node:path';
import { getMimeType, isAllowedResolvedAsset, resolveStaticAsset } from './static_routes.mjs';
import { computeETag, createRequestHandler, getCacheControl, matchesIfNoneMatch } from '../server.mjs';
import {
  ALLOWED_DOWNLOAD_HOSTS,
  FONT_CATALOG,
  downloadBuffer,
  validateDownloadUrl,
  verifyExpectedSha256,
} from '../scripts/fetch-wasm-fonts.mjs';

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

test('isAllowedResolvedAsset validates filesystem paths without URL decoding or prefix stripping', () => {
  const root = '/app/applet/wasm';
  assert.equal(isAllowedResolvedAsset(root, path.join(root, 'index.html')), true);
  assert.equal(isAllowedResolvedAsset(root, path.join(root, 'fonts', '100%.woff2')), true);
  assert.equal(isAllowedResolvedAsset(root, path.join(root, 'fonts', 'name?query.woff2')), true);
  assert.equal(isAllowedResolvedAsset(root, path.join(root, 'fonts', 'a%2fb.woff2')), true);
  assert.equal(isAllowedResolvedAsset(root, path.join(root, 'wasm', 'index.html')), true);
  assert.equal(isAllowedResolvedAsset(root, root), false);
  assert.equal(isAllowedResolvedAsset(root, path.join(root, '..', 'go.mod')), false);
  assert.equal(isAllowedResolvedAsset(root, path.join(root, '.env')), false);
  assert.equal(isAllowedResolvedAsset(root, path.join(root, 'fonts', '.hidden.woff2')), false);
  assert.equal(isAllowedResolvedAsset(root, path.join(root, '.git', 'config.json')), false);
  assert.equal(isAllowedResolvedAsset(root, path.join(root, 'main.go')), false);
  assert.equal(isAllowedResolvedAsset(root, path.join(root, 'fonts', 'LICENSES.md')), false);
  assert.equal(isAllowedResolvedAsset(root, path.join(root, 'fonts', 'evil?.go')), false);
  assert.equal(isAllowedResolvedAsset(root, path.join(root, 'fonts', 'a\0.woff2')), false);
});

test('server serves files containing percent and question characters via isAllowedResolvedAsset, sets CSP/Allow/HEAD properly', async () => {
  const tmpBase = await fs.mkdtemp(path.join(os.tmpdir(), 'ftgo-static-m5-'));
  try {
    const rootDir = path.join(tmpBase, 'root');
    const fontsDir = path.join(rootDir, 'fonts');
    await fs.mkdir(fontsDir, { recursive: true });
    await fs.writeFile(path.join(fontsDir, '100%.woff2'), 'woff2-pct');
    await fs.writeFile(path.join(fontsDir, 'font?v1.woff2'), 'woff2-q');
    await fs.writeFile(path.join(fontsDir, 'a%2fb.woff2'), 'woff2-enc');
    await fs.writeFile(path.join(rootDir, 'bad?.go'), 'package main\n');
    await fs.symlink(path.join(rootDir, 'bad?.go'), path.join(rootDir, 'trick.js'));

    const handler = createRequestHandler(rootDir);
    const invoke = (url, method = 'GET', headers = {}) =>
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
        handler({ method, url, headers }, res);
      });

    const pctResp = await invoke('/fonts/100%25.woff2');
    assert.equal(pctResp.status, 200);
    assert.equal(pctResp.body.toString('utf8'), 'woff2-pct');
    assert.equal(pctResp.headers['Cache-Control'], 'public, max-age=3600');
    assert.ok(pctResp.headers['Content-Security-Policy'].includes("base-uri 'none'"));
    assert.ok(pctResp.headers['Content-Security-Policy'].includes("form-action 'none'"));

    const qResp = await invoke('/fonts/font%3Fv1.woff2');
    assert.equal(qResp.status, 200);
    assert.equal(qResp.body.toString('utf8'), 'woff2-q');

    const encResp = await invoke('/fonts/a%252fb.woff2');
    assert.equal(encResp.status, 200);
    assert.equal(encResp.body.toString('utf8'), 'woff2-enc');

    // Symlink to bad?.go must still be rejected by isAllowedResolvedAsset
    const trickResp = await invoke('/trick.js');
    assert.equal(trickResp.status, 403);

    // 405 Method Not Allowed must emit Allow: GET, HEAD
    const postResp = await invoke('/fonts/100%25.woff2', 'POST');
    assert.equal(postResp.status, 405);
    assert.equal(postResp.headers.Allow, 'GET, HEAD');

    // HEAD /api/health omits body
    const headHealth = await invoke('/api/health', 'HEAD');
    assert.equal(headHealth.status, 200);
    assert.equal(headHealth.body.length, 0);

    const getHealth = await invoke('/api/health', 'GET');
    assert.equal(getHealth.status, 200);
    assert.equal(getHealth.body.toString('utf8'), '{"ok":true}');

    // Missing file returns 404
    const missingResp = await invoke('/fonts/does-not-exist.woff2');
    assert.equal(missingResp.status, 404);
  } finally {
    await fs.rm(tmpBase, { recursive: true, force: true });
  }
});

test('server short-circuits streamToResponse when client already closed response', async () => {
  const handler = createRequestHandler(path.resolve('wasm'));
  let writeCalled = false;
  const res = {
    headersSent: false,
    destroyed: true,
    closed: true,
    writableEnded: false,
    writeHead() {
      this.headersSent = true;
    },
    write() {
      writeCalled = true;
    },
    on() {},
    off() {},
    end() {},
  };

  await handler({ method: 'GET', url: '/fonts/manifest.json', headers: {} }, res);
  assert.equal(writeCalled, false);
});

test('fetch-wasm-fonts pins SHA-256 for all 30 entries and fails closed on missing/invalid/redirected fetches', async () => {
  assert.equal(FONT_CATALOG.length, 30);
  for (const entry of FONT_CATALOG) {
    assert.match(entry.sha256, /^[0-9a-f]{64}$/, `entry ${entry.id} must have 64-char lowercase hex sha256`);
  }

  assert.throws(() => verifyExpectedSha256(Buffer.from('abc'), '', 'empty'), /Invalid expected SHA-256/);
  assert.throws(() => verifyExpectedSha256(Buffer.from('abc'), undefined, 'undef'), /Missing expected SHA-256/);
  assert.throws(() => verifyExpectedSha256(Buffer.from('abc'), 'not-hex', 'bad'), /Invalid expected SHA-256/);
  assert.throws(
    () => verifyExpectedSha256(Buffer.from('abc'), '0'.repeat(64), 'mismatch'),
    /SHA-256 mismatch/
  );

  // Protocol & host validation
  assert.throws(() => validateDownloadUrl('http://cdn.jsdelivr.net/a.woff2'), /HTTPS required/);
  assert.throws(() => validateDownloadUrl('https://evil.example.com/a.woff2'), /Disallowed download host/);
  assert.ok(ALLOWED_DOWNLOAD_HOSTS.has('cdn.jsdelivr.net'));

  // Manual redirect enforcement rejects HTTP downgrade & off-allowlist host
  await assert.rejects(
    downloadBuffer('https://cdn.jsdelivr.net/font.woff2', 1, {
      fetchImpl: async () =>
        new Response(null, { status: 302, headers: { location: 'http://cdn.jsdelivr.net/font.woff2' } }),
    }),
    /HTTPS required/
  );
  await assert.rejects(
    downloadBuffer('https://cdn.jsdelivr.net/font.woff2', 1, {
      fetchImpl: async () =>
        new Response(null, { status: 302, headers: { location: 'https://evil.example.com/font.woff2' } }),
    }),
    /Disallowed download host/
  );

  // Exceeding max redirect hops fails
  await assert.rejects(
    downloadBuffer('https://cdn.jsdelivr.net/loop.woff2', 1, {
      fetchImpl: async () =>
        new Response(null, { status: 302, headers: { location: 'https://cdn.jsdelivr.net/loop.woff2' } }),
    }),
    /Too many redirects/
  );

  // Valid HTTPS redirect on allowlisted host succeeds
  let calls = 0;
  const buf = await downloadBuffer('https://cdn.jsdelivr.net/start.woff2', 1, {
    fetchImpl: async (url, init) => {
      calls++;
      assert.equal(init.redirect, 'manual');
      if (calls === 1) {
        return new Response(null, { status: 302, headers: { location: '/final.woff2' } });
      }
      assert.equal(url, 'https://cdn.jsdelivr.net/final.woff2');
      return new Response('wOF2payload', { status: 200 });
    },
  });
  assert.equal(calls, 2);
  assert.equal(buf.toString('utf8'), 'wOF2payload');
});
