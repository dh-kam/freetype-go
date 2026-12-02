#!/usr/bin/env node
import http from 'node:http';
import fs from 'node:fs/promises';
import os from 'node:os';
import path from 'node:path';
import { spawn } from 'node:child_process';
import { fileURLToPath } from 'node:url';
import { getMimeType, resolveStaticAsset } from '../lib/static_routes.mjs';

const __dirname = path.dirname(fileURLToPath(import.meta.url));
const REPO_ROOT = path.resolve(__dirname, '..');
const WASM_ROOT = path.join(REPO_ROOT, 'wasm');
const CHROME_BIN = process.env.CHROME_BIN || '/usr/bin/google-chrome';

const DEFAULT_FONTS = [
  { id: 'noto-sans', file: 'NotoSans-Regular.woff2', kind: 'latin' },
  { id: 'roboto', file: 'Roboto-Regular.woff2', kind: 'latin' },
  { id: 'inter', file: 'Inter-Regular.woff2', kind: 'latin' },
  { id: 'open-sans', file: 'OpenSans-Regular.woff2', kind: 'latin' },
  { id: 'lato', file: 'Lato-Regular.woff2', kind: 'latin' },
  { id: 'merriweather', file: 'Merriweather-Regular.woff2', kind: 'latin' },
  { id: 'fira-code', file: 'FiraCode-Regular.woff2', kind: 'mono' },
  { id: 'jetbrains-mono', file: 'JetBrainsMono-Regular.woff2', kind: 'mono' },
  { id: 'source-code-pro', file: 'SourceCodePro-Regular.woff2', kind: 'mono' },
  { id: 'fa6-solid', file: 'FontAwesome6Free-Solid.woff2', kind: 'icon' },
];

const DEFAULT_SIZES = [16, 24, 34, 48];
const LATIN_SINGLE_GLYPHS = ['A', 'g', 'e', 'O', 'H', 'm', '0'];
const PANGRAM_TEXT = 'The quick brown fox jumps over the lazy dog.';
const CODE_TEXT = 'const fn = (a, b) => a + b;';
const ICON_GLYPHS = ['\uf000', '\uf002', '\uf015'];
const ICON_RUN = '\uf005 \uf007 \uf013 \uf015';

function parseArgs(argv) {
  const opts = {
    fontFilter: null,
    sizes: DEFAULT_SIZES,
    caseFilter: null,
    profile: 'canvas2d',
    verbose: false,
    dumpPairs: false,
    json: false,
    subpixelMode: 'auto', // 'auto' | 'true' | 'false'
  };
  for (let i = 0; i < argv.length; i++) {
    const a = argv[i];
    if (a === '--font' && argv[i + 1]) {
      opts.fontFilter = argv[++i].toLowerCase();
    } else if (a === '--size' && argv[i + 1]) {
      opts.sizes = argv[++i].split(',').map((s) => Number(s.trim())).filter((n) => n > 0);
    } else if (a === '--case' && argv[i + 1]) {
      opts.caseFilter = argv[++i].toLowerCase();
    } else if (a === '--profile' && argv[i + 1]) {
      opts.profile = argv[++i];
    } else if (a === '--subpixel' && argv[i + 1]) {
      opts.subpixelMode = argv[++i].toLowerCase();
    } else if (a === '--verbose' || a === '-v') {
      opts.verbose = true;
    } else if (a === '--dump-pairs') {
      opts.dumpPairs = true;
    } else if (a === '--json') {
      opts.json = true;
    }
  }
  return opts;
}

const HARNESS_HTML = `<!DOCTYPE html>
<html lang="en">
<head>
  <meta charset="utf-8">
  <title>Canvas2D Parity Harness</title>
  <script src="/wasm_exec.js"></script>
</head>
<body>
<script type="module">
  import { computeByteBitDiff, hasFractionalAdvances } from '/diff_engine.mjs';

  window.__parityReady = (async () => {
    const go = new Go();
    const resp = await fetch('/freetype.wasm');
    const bytes = await resp.arrayBuffer();
    const { instance } = await WebAssembly.instantiate(bytes, go.importObject);
    go.run(instance);
    // Wait until WASM registers loadFont and renderText
    for (let i = 0; i < 200; i++) {
      if (typeof globalThis.loadFont === 'function' && typeof globalThis.renderText === 'function') {
        break;
      }
      await new Promise((r) => setTimeout(r, 10));
    }
    return {
      ok: typeof globalThis.loadFont === 'function',
      userAgent: navigator.userAgent,
      dpr: window.devicePixelRatio,
    };
  })();

  const loadedFonts = new Map();

  window.__loadFont = async (fontId, file) => {
    if (loadedFonts.has(fontId)) {
      return loadedFonts.get(fontId).meta;
    }
    const resp = await fetch('/fonts/' + encodeURIComponent(file));
    if (!resp.ok) {
      throw new Error('HTTP ' + resp.status + ' fetching ' + file);
    }
    const buf = await resp.arrayBuffer();
    const u8 = new Uint8Array(buf);
    const meta = globalThis.loadFont(fontId, u8, 0);
    if (typeof meta === 'string') {
      throw new Error('WASM loadFont failed: ' + meta);
    }
    const familyToken = 'FTParity_' + fontId.replace(/[^a-zA-Z0-9_]/g, '_');
    const ff = new FontFace(familyToken, u8.slice().buffer);
    await ff.load();
    document.fonts.add(ff);
    loadedFonts.set(fontId, { meta, familyToken, ff });
    return meta;
  };

  window.__runCase = (fontId, text, size, profile, subpixelMode, dumpPairs) => {
    const entry = loadedFonts.get(fontId);
    if (!entry) throw new Error('Font not loaded: ' + fontId);

    // Measure fractional advances just like wasm/app.mjs
    const probeCanvas = document.createElement('canvas');
    const probeCtx = probeCanvas.getContext('2d');
    probeCtx.font = size + 'px "' + entry.familyToken + '"';
    const sampleWidths = [];
    const seen = new Set();
    for (const ch of text) {
      if (ch <= ' ' || ch === '\\u00a0' || seen.has(ch)) continue;
      seen.add(ch);
      sampleWidths.push(probeCtx.measureText(ch).width);
      if (sampleWidths.length >= 16) break;
    }
    const chromeFractional = hasFractionalAdvances(sampleWidths);
    let subpixelLayout = false;
    if (subpixelMode === 'true') subpixelLayout = true;
    else if (subpixelMode === 'false') subpixelLayout = false;
    else subpixelLayout = (profile === 'canvas2d') && chromeFractional;

    const wasmRes = globalThis.renderText(fontId, text, size, 0, 1.35, profile, subpixelLayout);
    if (typeof wasmRes === 'string') {
      throw new Error('WASM renderText failed: ' + wasmRes);
    }

    const { width, height, lines, originX, baselines } = wasmRes;
    const canvas = document.createElement('canvas');
    canvas.width = width;
    canvas.height = height;
    const ctx = canvas.getContext('2d', { willReadFrequently: true });
    ctx.clearRect(0, 0, width, height);
    ctx.fillStyle = '#000000';
    ctx.textBaseline = 'alphabetic';
    ctx.textAlign = 'left';
    ctx.font = size + 'px "' + entry.familyToken + '"';

    for (let i = 0; i < lines.length; i++) {
      if (lines[i]) {
        ctx.fillText(lines[i], originX, baselines[i]);
      }
    }

    const rgba = ctx.getImageData(0, 0, width, height).data;
    const refAlpha = new Uint8Array(width * height);
    for (let i = 0; i < refAlpha.length; i++) {
      refAlpha[i] = rgba[i * 4 + 3];
    }

    const wasmAlpha = wasmRes.pixels;
    const stats = computeByteBitDiff(wasmAlpha, refAlpha, width, height);

    // Collect sample differing pixels
    const sampleDiffs = [];
    const pairMap = dumpPairs ? new Map() : null;
    for (let y = 0; y < height; y++) {
      for (let x = 0; x < width; x++) {
        const idx = y * width + x;
        const w = wasmAlpha[idx];
        const c = refAlpha[idx];
        if (w !== c) {
          if (sampleDiffs.length < 12) {
            sampleDiffs.push({ x, y, wasm: w, chrome: c, diff: w - c });
          }
        }
        if (pairMap && (w > 0 || c > 0)) {
          const key = (w << 8) | c;
          pairMap.set(key, (pairMap.get(key) || 0) + 1);
        }
      }
    }

    // Measure text width from Chrome for diagnostics
    const chromeMeasureWidth = ctx.measureText(lines[0] || '').width;

    // Also compute bounding boxes of ink in WASM vs Chrome
    let wMinX = width, wMinY = height, wMaxX = -1, wMaxY = -1;
    let cMinX = width, cMinY = height, cMaxX = -1, cMaxY = -1;
    for (let y = 0; y < height; y++) {
      for (let x = 0; x < width; x++) {
        const idx = y * width + x;
        if (wasmAlpha[idx] > 0) {
          if (x < wMinX) wMinX = x;
          if (x > wMaxX) wMaxX = x;
          if (y < wMinY) wMinY = y;
          if (y > wMaxY) wMaxY = y;
        }
        if (refAlpha[idx] > 0) {
          if (x < cMinX) cMinX = x;
          if (x > cMaxX) cMaxX = x;
          if (y < cMinY) cMinY = y;
          if (y > cMaxY) cMaxY = y;
        }
      }
    }

    const pairs = pairMap
      ? Array.from(pairMap.entries()).map(([k, count]) => ({ w: k >> 8, c: k & 0xff, count }))
      : null;

    return {
      width,
      height,
      originX,
      baseline: baselines[0],
      chromeFractional,
      subpixelLayout,
      chromeMeasureWidth,
      wasmBox: wMaxX >= 0 ? [wMinX, wMinY, wMaxX, wMaxY] : null,
      chromeBox: cMaxX >= 0 ? [cMinX, cMinY, cMaxX, cMaxY] : null,
      exactMatchPct: stats.exactMatchPct,
      bitDiffPct: stats.bitDiffPct,
      inkDiffBytesPct: stats.inkDiffBytesPct,
      inkBitDiffPct: stats.inkBitDiffPct,
      inkIoUPct: stats.inkIoUPct,
      diffBytes: stats.diffBytes,
      totalBytes: stats.totalBytes,
      inkUnionBytes: stats.inkUnionBytes,
      inkDiffBytes: stats.inkDiffBytes,
      wasmOnlyBytes: stats.wasmOnlyBytes,
      refOnlyBytes: stats.refOnlyBytes,
      maxAbsDiff: stats.maxAbsDiff,
      inkMeanAbsDiff: stats.inkMeanAbsDiff,
      sampleDiffs,
      pairs,
    };
  };
</script>
</body>
</html>`;

async function startStaticServer() {
  const server = http.createServer(async (req, res) => {
    const urlPath = (req.url || '/').split('?')[0];
    if (urlPath === '/harness.html') {
      res.writeHead(200, {
        'Content-Type': 'text/html; charset=utf-8',
        'Cache-Control': 'no-store',
      });
      res.end(HARNESS_HTML);
      return;
    }

    const targetFile = resolveStaticAsset(WASM_ROOT, req.url || '/');
    if (!targetFile) {
      res.writeHead(403);
      res.end('Forbidden');
      return;
    }
    try {
      const stat = await fs.stat(targetFile);
      if (!stat.isFile()) {
        res.writeHead(404);
        res.end('Not Found');
        return;
      }
      const data = await fs.readFile(targetFile);
      res.writeHead(200, {
        'Content-Type': getMimeType(targetFile),
        'Content-Length': data.length,
        'Cache-Control': 'no-store',
      });
      res.end(data);
    } catch {
      res.writeHead(404);
      res.end('Not Found');
    }
  });

  await new Promise((resolve) => server.listen(0, '127.0.0.1', resolve));
  const { port } = server.address();
  return { server, baseUrl: `http://127.0.0.1:${port}` };
}

async function launchChrome() {
  const userDataDir = await fs.mkdtemp(path.join(os.tmpdir(), 'ftgo-chrome-parity-'));
  const args = [
    '--headless=new',
    '--no-sandbox',
    '--disable-gpu',
    '--disable-dev-shm-usage',
    '--disable-extensions',
    '--remote-debugging-port=0',
    `--user-data-dir=${userDataDir}`,
    'about:blank',
  ];

  const proc = spawn(CHROME_BIN, args, { stdio: ['ignore', 'pipe', 'pipe'] });

  const wsBrowserUrl = await new Promise((resolve, reject) => {
    let stderrBuf = '';
    const timer = setTimeout(() => {
      reject(new Error(`Timed out waiting for Chrome DevTools WS URL. stderr:\n${stderrBuf}`));
    }, 15000);

    proc.stderr.on('data', (chunk) => {
      stderrBuf += chunk.toString('utf8');
      const m = stderrBuf.match(/DevTools listening on (ws:\/\/[^\s]+)/);
      if (m) {
        clearTimeout(timer);
        resolve(m[1]);
      }
    });
    proc.on('exit', (code) => {
      clearTimeout(timer);
      reject(new Error(`Chrome exited early with code ${code}. stderr:\n${stderrBuf}`));
    });
  });

  const u = new URL(wsBrowserUrl);
  const listResp = await fetch(`http://${u.host}/json/list`);
  const targets = await listResp.json();
  const pageTarget = targets.find((t) => t.type === 'page' && t.webSocketDebuggerUrl);
  if (!pageTarget) {
    throw new Error('No page target found in Chrome DevTools /json/list');
  }

  return {
    proc,
    userDataDir,
    pageWsUrl: pageTarget.webSocketDebuggerUrl,
  };
}

class CDPClient {
  constructor(wsUrl) {
    this.ws = new WebSocket(wsUrl);
    this.nextId = 1;
    this.pending = new Map();
    this.listeners = new Map();
  }

  async connect() {
    await new Promise((resolve, reject) => {
      this.ws.addEventListener('open', resolve, { once: true });
      this.ws.addEventListener('error', reject, { once: true });
    });
    this.ws.addEventListener('message', (evt) => {
      const msg = JSON.parse(evt.data.toString());
      if (msg.id) {
        const entry = this.pending.get(msg.id);
        if (entry) {
          this.pending.delete(msg.id);
          if (msg.error) {
            entry.reject(new Error(`CDP ${entry.method}: ${msg.error.message}`));
          } else {
            entry.resolve(msg.result);
          }
        }
      } else if (msg.method) {
        const set = this.listeners.get(msg.method);
        if (set) {
          for (const fn of set) fn(msg.params);
        }
      }
    });
  }

  send(method, params = {}) {
    const id = this.nextId++;
    return new Promise((resolve, reject) => {
      this.pending.set(id, { resolve, reject, method });
      this.ws.send(JSON.stringify({ id, method, params }));
    });
  }

  once(eventMethod) {
    return new Promise((resolve) => {
      let set = this.listeners.get(eventMethod);
      if (!set) {
        set = new Set();
        this.listeners.set(eventMethod, set);
      }
      const wrapper = (params) => {
        set.delete(wrapper);
        resolve(params);
      };
      set.add(wrapper);
    });
  }

  async evaluate(expression) {
    const res = await this.send('Runtime.evaluate', {
      expression,
      awaitPromise: true,
      returnByValue: true,
    });
    if (res.exceptionDetails) {
      const desc = res.exceptionDetails.exception?.description || res.exceptionDetails.text;
      throw new Error(`Page JS exception: ${desc}`);
    }
    return res.result?.value;
  }

  close() {
    try {
      this.ws.close();
    } catch {}
  }
}

function buildTestCases(font) {
  if (font.kind === 'icon') {
    const cases = [];
    for (const g of ICON_GLYPHS) {
      const cp = 'U+' + g.codePointAt(0).toString(16).toUpperCase();
      cases.push({ name: `icon:${cp}`, text: g });
    }
    cases.push({ name: 'icon:run', text: ICON_RUN });
    return cases;
  }
  const cases = [];
  for (const g of LATIN_SINGLE_GLYPHS) {
    cases.push({ name: `glyph:${g}`, text: g });
  }
  cases.push({ name: 'pangram', text: PANGRAM_TEXT });
  if (font.kind === 'mono') {
    cases.push({ name: 'code', text: CODE_TEXT });
  }
  return cases;
}

async function main() {
  const opts = parseArgs(process.argv.slice(2));
  const { server, baseUrl } = await startStaticServer();
  let chrome = null;
  let cdp = null;

  try {
    chrome = await launchChrome();
    cdp = new CDPClient(chrome.pageWsUrl);
    await cdp.connect();
    await cdp.send('Page.enable');
    await cdp.send('Runtime.enable');

    const loadDone = cdp.once('Page.loadEventFired');
    await cdp.send('Page.navigate', { url: `${baseUrl}/harness.html` });
    await loadDone;

    const ready = await cdp.evaluate('window.__parityReady');
    if (!ready || !ready.ok) {
      throw new Error('WASM parity harness failed to initialize');
    }

    if (!opts.json) {
      console.log(`Chrome UA: ${ready.userAgent} (dpr=${ready.dpr})`);
      console.log(`Profile: ${opts.profile} | SubpixelMode: ${opts.subpixelMode} | Sizes: ${opts.sizes.join(',')}`);
      console.log('');
    }

    const fonts = opts.fontFilter
      ? DEFAULT_FONTS.filter((f) => f.id.includes(opts.fontFilter) || f.file.toLowerCase().includes(opts.fontFilter))
      : DEFAULT_FONTS;

    const allResults = [];
    const globalPairCounts = new Map();

    for (const font of fonts) {
      const meta = await cdp.evaluate(`window.__loadFont(${JSON.stringify(font.id)}, ${JSON.stringify(font.file)})`);
      let cases = buildTestCases(font);
      if (opts.caseFilter) {
        cases = cases.filter((c) => c.name.toLowerCase().includes(opts.caseFilter));
      }

      const fontResults = [];
      for (const size of opts.sizes) {
        for (const tc of cases) {
          const res = await cdp.evaluate(
            `window.__runCase(${JSON.stringify(font.id)}, ${JSON.stringify(tc.text)}, ${size}, ${JSON.stringify(opts.profile)}, ${JSON.stringify(opts.subpixelMode)}, ${opts.dumpPairs})`
          );
          const row = {
            fontId: font.id,
            file: font.file,
            format: meta.format,
            size,
            caseName: tc.name,
            ...res,
          };
          fontResults.push(row);
          allResults.push(row);

          if (opts.dumpPairs && res.pairs) {
            for (const p of res.pairs) {
              const key = (p.w << 8) | p.c;
              globalPairCounts.set(key, (globalPairCounts.get(key) || 0) + p.count);
            }
          }
        }
      }

      if (!opts.json) {
        const totalBytes = fontResults.reduce((s, r) => s + r.totalBytes, 0);
        const diffBytes = fontResults.reduce((s, r) => s + r.diffBytes, 0);
        const inkUnion = fontResults.reduce((s, r) => s + r.inkUnionBytes, 0);
        const inkDiff = fontResults.reduce((s, r) => s + r.inkDiffBytes, 0);
        const exactCases = fontResults.filter((r) => r.diffBytes === 0).length;
        const avgExact = totalBytes > 0 ? ((totalBytes - diffBytes) / totalBytes) * 100 : 100;
        const inkDiffPct = inkUnion > 0 ? (inkDiff / inkUnion) * 100 : 0;
        const maxAbs = Math.max(0, ...fontResults.map((r) => r.maxAbsDiff));
        const anyFrac = fontResults.some((r) => r.chromeFractional);

        console.log(
          `[${font.id}] (${meta.format}, UPM=${meta.unitsPerEm}, fracAdv=${anyFrac}) ` +
          `exact=${exactCases}/${fontResults.length} cases | ` +
          `byteMatch=${avgExact.toFixed(4)}% | inkDiff=${inkDiffPct.toFixed(2)}% | ` +
          `diffB=${diffBytes} | maxAbs=${maxAbs}`
        );

        for (const r of fontResults) {
          if (opts.verbose || r.diffBytes > 0) {
            const boxInfo =
              JSON.stringify(r.wasmBox) !== JSON.stringify(r.chromeBox)
                ? ` boxW=${JSON.stringify(r.wasmBox)} boxC=${JSON.stringify(r.chromeBox)}`
                : '';
            console.log(
              `  ${String(r.size).padStart(2)}px ${r.caseName.padEnd(10)} | ` +
              `match=${r.exactMatchPct.toFixed(3)}% bitDiff=${r.bitDiffPct.toFixed(4)}% ` +
              `inkDiff=${r.inkDiffBytesPct.toFixed(2)}% diffB=${String(r.diffBytes).padStart(4)} ` +
              `maxAbs=${String(r.maxAbsDiff).padStart(3)} (w+${r.wasmOnlyBytes}/c+${r.refOnlyBytes})${boxInfo}`
            );
            if (opts.verbose && r.sampleDiffs.length > 0) {
              const sampleStr = r.sampleDiffs
                .slice(0, 8)
                .map((d) => `(${d.x},${d.y}:w=${d.wasm},c=${d.chrome})`)
                .join(' ');
              console.log(`    diffs: ${sampleStr}`);
            }
          }
        }
      }
    }

    if (opts.dumpPairs && !opts.json) {
      // For each wasm alpha 0..255, find dominant chrome alpha
      const byWasm = new Map();
      for (const [key, count] of globalPairCounts.entries()) {
        const w = key >> 8;
        const c = key & 0xff;
        if (!byWasm.has(w)) byWasm.set(w, []);
        byWasm.get(w).push({ c, count });
      }
      console.log('\n=== Empirical (wasmAlpha -> dominant chromeAlpha) table ===');
      for (let w = 0; w < 256; w++) {
        const list = byWasm.get(w);
        if (!list) continue;
        list.sort((a, b) => b.count - a.count);
        const top = list.slice(0, 3).map((e) => `${e.c}(${e.count})`).join(', ');
        console.log(`  w=${String(w).padStart(3)} -> ${top}`);
      }
    }

    const grandTotalBytes = allResults.reduce((s, r) => s + r.totalBytes, 0);
    const grandDiffBytes = allResults.reduce((s, r) => s + r.diffBytes, 0);
    const grandInkUnion = allResults.reduce((s, r) => s + r.inkUnionBytes, 0);
    const grandInkDiff = allResults.reduce((s, r) => s + r.inkDiffBytes, 0);
    const grandExactCases = allResults.filter((r) => r.diffBytes === 0).length;
    const grandMaxAbs = Math.max(0, ...allResults.map((r) => r.maxAbsDiff));

    if (opts.json) {
      console.log(JSON.stringify({
        summary: {
          cases: allResults.length,
          exactCases: grandExactCases,
          totalBytes: grandTotalBytes,
          diffBytes: grandDiffBytes,
          byteMatchPct: grandTotalBytes > 0 ? ((grandTotalBytes - grandDiffBytes) / grandTotalBytes) * 100 : 100,
          inkUnionBytes: grandInkUnion,
          inkDiffBytes: grandInkDiff,
          inkDiffPct: grandInkUnion > 0 ? (grandInkDiff / grandInkUnion) * 100 : 0,
          maxAbsDiff: grandMaxAbs,
        },
        results: allResults,
      }, null, 2));
    } else {
      console.log('\n=== SUMMARY ===');
      console.log(
        `Cases: ${grandExactCases}/${allResults.length} exact | ` +
        `Byte match: ${(((grandTotalBytes - grandDiffBytes) / grandTotalBytes) * 100).toFixed(4)}% ` +
        `(${grandDiffBytes} / ${grandTotalBytes} diff bytes) | ` +
        `Ink diff: ${((grandInkDiff / Math.max(1, grandInkUnion)) * 100).toFixed(2)}% ` +
        `(${grandInkDiff} / ${grandInkUnion} ink bytes) | ` +
        `Max abs diff: ${grandMaxAbs}`
      );
    }
  } finally {
    if (cdp) cdp.close();
    if (chrome) {
      chrome.proc.kill('SIGKILL');
      await fs.rm(chrome.userDataDir, { recursive: true, force: true }).catch(() => {});
    }
    server.close();
  }
}

main().catch((err) => {
  console.error(err);
  process.exit(1);
});
