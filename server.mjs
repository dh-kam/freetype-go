import http from 'node:http';
import fs from 'node:fs/promises';
import path from 'node:path';
import { fileURLToPath } from 'node:url';
import { getMimeType, resolveStaticAsset } from './lib/static_routes.mjs';

const __filename = fileURLToPath(import.meta.url);
const __dirname = path.dirname(__filename);
const WASM_ROOT = path.join(__dirname, 'wasm');
const PORT = Number(process.env.PORT) || 3000;
const HOST = '0.0.0.0';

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
  const cleanPath = (urlPath || '/').split('?')[0];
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

export function createRequestHandler(rootDir = WASM_ROOT) {
  return async (req, res) => {
    if (req.method !== 'GET' && req.method !== 'HEAD') {
      res.writeHead(405, { 'Content-Type': 'text/plain; charset=utf-8' });
      res.end('Method Not Allowed');
      return;
    }

    const urlPath = (req.url || '/').split('?')[0];
    if (urlPath === '/api/health') {
      res.writeHead(200, { 'Content-Type': 'application/json; charset=utf-8' });
      res.end(JSON.stringify({ ok: true }));
      return;
    }

    const targetFile = resolveStaticAsset(rootDir, req.url || '/');
    if (!targetFile) {
      res.writeHead(403, { 'Content-Type': 'text/plain; charset=utf-8' });
      res.end('Forbidden');
      return;
    }

    try {
      const stat = await fs.stat(targetFile);
      if (!stat.isFile()) {
        res.writeHead(404, { 'Content-Type': 'text/plain; charset=utf-8' });
        res.end('Not Found');
        return;
      }

      const contentType = getMimeType(targetFile);
      const cacheControl = getCacheControl(urlPath);
      const etag = computeETag(stat);
      const lastModified = stat.mtime.toUTCString();

      if (matchesIfNoneMatch(req.headers && req.headers['if-none-match'], etag)) {
        res.writeHead(304, {
          'Cache-Control': cacheControl,
          ETag: etag,
          'Last-Modified': lastModified,
          'X-Content-Type-Options': 'nosniff',
        });
        res.end();
        return;
      }

      res.writeHead(200, {
        'Content-Type': contentType,
        'Content-Length': stat.size,
        'Cache-Control': cacheControl,
        ETag: etag,
        'Last-Modified': lastModified,
        'X-Content-Type-Options': 'nosniff',
      });
      if (req.method === 'HEAD') {
        res.end();
        return;
      }
      const data = await fs.readFile(targetFile);
      res.end(data);
    } catch {
      res.writeHead(404, { 'Content-Type': 'text/plain; charset=utf-8' });
      res.end('Not Found');
    }
  };
}

const isMainModule = process.argv[1] && path.resolve(process.argv[1]) === __filename;
if (isMainModule) {
  const server = http.createServer(createRequestHandler(WASM_ROOT));
  server.listen(PORT, HOST, () => {
    console.log(`FreeType-Go WASM server listening on http://${HOST}:${PORT}`);
  });
}
