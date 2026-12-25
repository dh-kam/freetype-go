import path from 'node:path';

const MIME_TYPES = {
  '.html': 'text/html; charset=utf-8',
  '.js': 'text/javascript; charset=utf-8',
  '.mjs': 'text/javascript; charset=utf-8',
  '.wasm': 'application/wasm',
  '.css': 'text/css; charset=utf-8',
  '.json': 'application/json; charset=utf-8',
  '.ttf': 'font/ttf',
  '.otf': 'font/otf',
  '.woff': 'font/woff',
  '.woff2': 'font/woff2',
  '.ttc': 'font/collection',
  '.otc': 'font/collection',
  '.png': 'image/png',
  '.svg': 'image/svg+xml',
};

export function getMimeType(filePath) {
  const ext = path.extname(filePath).toLowerCase();
  return MIME_TYPES[ext] || 'application/octet-stream';
}

export function resolveStaticAsset(wasmRoot, rawUrlPath) {
  let pathname;
  try {
    pathname = decodeURIComponent((rawUrlPath || '/').split('?')[0]);
  } catch {
    return null;
  }

  if (pathname.includes('\0') || pathname.includes('\\')) {
    return null;
  }

  let relPath = pathname;
  if (relPath === '/' || relPath === '') {
    relPath = '/index.html';
  } else if (relPath === '/wasm' || relPath === '/wasm/') {
    relPath = '/index.html';
  } else if (relPath.startsWith('/wasm/')) {
    relPath = relPath.slice('/wasm'.length);
  }

  const rootResolved = path.resolve(wasmRoot);
  const candidate = path.resolve(rootResolved, '.' + relPath);
  const relative = path.relative(rootResolved, candidate);
  if (
    relative === '' ||
    relative === '..' ||
    relative.startsWith('..' + path.sep) ||
    path.isAbsolute(relative)
  ) {
    return null;
  }

  const segments = relative.split(path.sep);
  for (const segment of segments) {
    if (!segment || segment.startsWith('.')) {
      return null;
    }
  }

  const ext = path.extname(candidate).toLowerCase();
  if (!Object.hasOwn(MIME_TYPES, ext)) {
    return null;
  }

  return candidate;
}

export function isAllowedResolvedAsset(rootReal, targetReal) {
  if (typeof rootReal !== 'string' || typeof targetReal !== 'string' || !rootReal || !targetReal) {
    return false;
  }
  if (rootReal.includes('\0') || targetReal.includes('\0')) {
    return false;
  }

  const rootResolved = path.resolve(rootReal);
  const targetResolved = path.resolve(targetReal);
  const relative = path.relative(rootResolved, targetResolved);
  if (
    relative === '' ||
    relative === '..' ||
    relative.startsWith('..' + path.sep) ||
    path.isAbsolute(relative)
  ) {
    return false;
  }

  const segments = relative.split(path.sep);
  for (const segment of segments) {
    if (!segment || segment.startsWith('.')) {
      return false;
    }
  }

  const ext = path.extname(relative).toLowerCase();
  return Object.hasOwn(MIME_TYPES, ext);
}
