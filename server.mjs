import http from 'node:http';
import { constants as fsConstants } from 'node:fs';
import fs from 'node:fs/promises';
import path from 'node:path';
import { fileURLToPath } from 'node:url';
import { getMimeType, isAllowedResolvedAsset, resolveStaticAsset } from './lib/static_routes.mjs';

const __filename = fileURLToPath(import.meta.url);
const __dirname = path.dirname(__filename);
const WASM_ROOT = path.join(__dirname, 'wasm');
const PORT = Number(process.env.PORT) || 3000;
const HOST = process.env.HOST || '127.0.0.1';
const STATIC_OPEN_FLAGS =
  fsConstants.O_RDONLY | (fsConstants.O_NONBLOCK || 0) | (fsConstants.O_NOFOLLOW || 0);

const SECURITY_HEADERS = Object.freeze({
  'X-Content-Type-Options': 'nosniff',
  'X-Frame-Options': 'DENY',
  'Referrer-Policy': 'no-referrer',
  'Content-Security-Policy':
    "default-src 'self'; script-src 'self' 'wasm-unsafe-eval'; style-src 'self' 'unsafe-inline'; img-src 'self' data: blob:; font-src 'self' data: blob:; connect-src 'self'; object-src 'none'; frame-ancestors 'none'; base-uri 'none'; form-action 'none'",
});

/**
 * Returns the Cache-Control header value for a static request path.
 * Font assets under /fonts/ are cached publicly for 1 hour; application and
 * WASM assets use `no-cache` so browsers cache compiled artifacts and
 * revalidate cheaply via ETag / 304 Not Modified instead of disabling caching.
 *
 * @param {string} urlPath
 * @returns {string}
 */
export function getCacheControl(urlPath) {
  const rawPath = (urlPath || '/').split('?')[0];
  let decoded = rawPath;
  try {
    decoded = decodeURIComponent(rawPath);
  } catch {
    return 'no-cache';
  }
  const cleanPath = path.posix.normalize(decoded.startsWith('/') ? decoded : '/' + decoded);
  if (cleanPath.startsWith('/fonts/') || cleanPath.startsWith('/wasm/fonts/')) {
    return 'public, max-age=3600';
  }
  return 'no-cache';
}

export function computeETag(stat) {
  return `W/"${stat.size.toString(16)}-${Math.trunc(stat.mtimeMs).toString(16)}"`;
}

export function matchesIfNoneMatch(headerValue, etag) {
  if (!headerValue || !etag) return false;
  const normalize = (tag) => tag.trim().replace(/^W\//, '');
  const target = normalize(etag);
  for (const part of String(headerValue).split(',')) {
    const token = part.trim();
    if (token === '*' || normalize(token) === target) {
      return true;
    }
  }
  return false;
}

function streamToResponse(stream, res) {
  if (res.destroyed || res.closed || res.writableEnded) {
    stream.destroy();
    return Promise.resolve();
  }

  if (typeof res.write === 'function' && typeof res.on === 'function') {
    return new Promise((resolve, reject) => {
      let settled = false;
      const cleanup = () => {
        if (typeof res.off === 'function') {
          res.off('close', onResClose);
          res.off('error', onResError);
          res.off('finish', onResFinish);
        }
      };
      const finish = (err) => {
        if (settled) return;
        settled = true;
        cleanup();
        if (err) {
          stream.destroy();
          reject(err);
        } else {
          resolve();
        }
      };
      const onResClose = () => {
        if (!res.writableEnded) {
          stream.destroy();
        }
        finish();
      };
      const onResError = (err) => finish(err);
      const onResFinish = () => finish();

      stream.on('error', (err) => finish(err));
      res.on('close', onResClose);
      res.on('error', onResError);
      res.on('finish', onResFinish);
      stream.pipe(res);
    });
  }

  return new Promise((resolve, reject) => {
    const chunks = [];
    stream.on('data', (chunk) => chunks.push(chunk));
    stream.on('error', (err) => {
      stream.destroy();
      reject(err);
    });
    stream.on('end', () => {
      try {
        res.end(Buffer.concat(chunks));
        resolve();
      } catch (err) {
        reject(err);
      }
    });
  });
}

export function createRequestHandler(rootDir = WASM_ROOT) {
  return async (req, res) => {
    const isHead = req.method === 'HEAD';
    if (req.method !== 'GET' && !isHead) {
      res.writeHead(405, {
        ...SECURITY_HEADERS,
        Allow: 'GET, HEAD',
        'Content-Type': 'text/plain; charset=utf-8',
      });
      res.end('Method Not Allowed');
      return;
    }

    const urlPath = (req.url || '/').split('?')[0];
    if (urlPath === '/api/health') {
      const body = JSON.stringify({ ok: true });
      res.writeHead(200, {
        ...SECURITY_HEADERS,
        'Content-Type': 'application/json; charset=utf-8',
        'Content-Length': Buffer.byteLength(body),
      });
      res.end(isHead ? undefined : body);
      return;
    }

    const targetFile = resolveStaticAsset(rootDir, req.url || '/');
    if (!targetFile) {
      res.writeHead(403, {
        ...SECURITY_HEADERS,
        'Content-Type': 'text/plain; charset=utf-8',
      });
      res.end(isHead ? undefined : 'Forbidden');
      return;
    }

    let fh = null;
    try {
      const rootReal = await fs.realpath(rootDir);
      const targetReal = await fs.realpath(targetFile);
      if (!isAllowedResolvedAsset(rootReal, targetReal)) {
        res.writeHead(403, {
          ...SECURITY_HEADERS,
          'Content-Type': 'text/plain; charset=utf-8',
        });
        res.end(isHead ? undefined : 'Forbidden');
        return;
      }

      const canonicalEncodedRel =
        '/' + path.relative(rootReal, targetReal).split(path.sep).map(encodeURIComponent).join('/');

      fh = await fs.open(targetReal, STATIC_OPEN_FLAGS);
      const stat = await fh.stat();
      if (!stat.isFile()) {
        await fh.close();
        fh = null;
        res.writeHead(404, {
          ...SECURITY_HEADERS,
          'Content-Type': 'text/plain; charset=utf-8',
        });
        res.end(isHead ? undefined : 'Not Found');
        return;
      }

      const contentType = getMimeType(targetReal);
      const cacheControl = getCacheControl(canonicalEncodedRel);
      const etag = computeETag(stat);
      const lastModified = stat.mtime.toUTCString();

      if (matchesIfNoneMatch(req.headers && req.headers['if-none-match'], etag)) {
        await fh.close();
        fh = null;
        res.writeHead(304, {
          ...SECURITY_HEADERS,
          'Cache-Control': cacheControl,
          ETag: etag,
          'Last-Modified': lastModified,
        });
        res.end();
        return;
      }

      res.writeHead(200, {
        ...SECURITY_HEADERS,
        'Content-Type': contentType,
        'Content-Length': stat.size,
        'Cache-Control': cacheControl,
        ETag: etag,
        'Last-Modified': lastModified,
      });
      if (isHead) {
        await fh.close();
        fh = null;
        res.end();
        return;
      }

      const stream = fh.createReadStream({ autoClose: true });
      fh = null;
      await streamToResponse(stream, res);
    } catch (err) {
      if (fh) {
        await fh.close().catch(() => {});
      }
      if (!res.headersSent) {
        const code = err && err.code;
        let status = 500;
        let message = 'Internal Server Error';
        if (code === 'ENOENT' || code === 'ENOTDIR') {
          status = 404;
          message = 'Not Found';
        } else if (code === 'ELOOP') {
          status = 403;
          message = 'Forbidden';
        } else if (code === 'EMFILE' || code === 'ENFILE') {
          status = 503;
          message = 'Service Unavailable';
        }
        res.writeHead(status, {
          ...SECURITY_HEADERS,
          'Content-Type': 'text/plain; charset=utf-8',
        });
        res.end(isHead ? undefined : message);
      } else if (typeof res.destroy === 'function') {
        res.destroy();
      }
    }
  };
}

const isMainModule = process.argv[1] && path.resolve(process.argv[1]) === __filename;
if (isMainModule) {
  const server = http.createServer(createRequestHandler(WASM_ROOT));
  server.maxConnections = 256;
  server.headersTimeout = 15_000;
  server.requestTimeout = 30_000;
  server.keepAliveTimeout = 5_000;
  server.on('error', (err) => {
    console.error(`FreeType-Go WASM server error: ${err && err.message ? err.message : err}`);
    process.exitCode = 1;
  });
  server.listen(PORT, HOST, () => {
    console.log(`FreeType-Go WASM server listening on http://${HOST}:${PORT}`);
  });
}
