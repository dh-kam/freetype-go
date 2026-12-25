#!/usr/bin/env node
// Reproducible downloader & manifest/license generator for the 30 bundled
// open-source fonts used by the FreeType-Go WebAssembly Font Studio.
//
// Usage:
//   node scripts/fetch-wasm-fonts.mjs          # download missing fonts + regenerate manifest.json & LICENSES.md
//   node scripts/fetch-wasm-fonts.mjs --force  # re-download all fonts

import crypto from 'node:crypto';
import fs from 'node:fs/promises';
import path from 'node:path';
import { fileURLToPath } from 'node:url';

const __filename = fileURLToPath(import.meta.url);
const __dirname = path.dirname(__filename);
const REPO_ROOT = path.resolve(__dirname, '..');
const OUTPUT_DIR = path.join(REPO_ROOT, 'wasm', 'fonts');
const DOWNLOAD_TIMEOUT_MS = 30_000;
const MAX_FONT_DOWNLOAD_BYTES = 16 << 20;
const MAX_REDIRECTS = 5;
const SHA256_HEX_RE = /^[0-9a-f]{64}$/i;

export const FONT_CATEGORIES = [
  { id: 'all', label: 'All' },
  { id: 'sans', label: 'Sans' },
  { id: 'serif', label: 'Serif' },
  { id: 'mono', label: 'Mono' },
  { id: 'nerd-icons', label: 'Nerd & Icons' },
];

// Every catalog entry MUST specify a 64-character lowercase hex `sha256`
// digest to pin downloaded font artifacts against upstream CDN modification.
// Both cached files and freshly downloaded buffers are verified fail-closed
// against `entry.sha256` before use or writing.
export const FONT_CATALOG = [
  // --- Sans-Serif (10) ---
  {
    id: 'noto-sans',
    name: 'Noto Sans',
    file: 'NotoSans-Regular.woff2',
    category: 'sans',
    format: 'WOFF2',
    license: 'SIL OFL 1.1',
    licenseUrl: 'https://openfontlicense.org/',
    sourceUrl: 'https://cdn.jsdelivr.net/npm/@fontsource/noto-sans@5.2.5/files/noto-sans-latin-400-normal.woff2',
    sha256: '0d352d8a993d3f79d860e44d74ee3e132649253f2af24caad088c3aed6ec08c8',
    defaultPreset: 'pangram',
  },
  {
    id: 'inter',
    name: 'Inter',
    file: 'Inter-Regular.woff2',
    category: 'sans',
    format: 'WOFF2',
    license: 'SIL OFL 1.1',
    licenseUrl: 'https://openfontlicense.org/',
    sourceUrl: 'https://cdn.jsdelivr.net/npm/@fontsource/inter@5.2.5/files/inter-latin-400-normal.woff2',
    sha256: 'dd05e326cf8eac3b55acecf29c842ed73e6e6dd06491cf47f7e8800680ab3e33',
    defaultPreset: 'pangram',
  },
  {
    id: 'roboto',
    name: 'Roboto',
    file: 'Roboto-Regular.woff2',
    category: 'sans',
    format: 'WOFF2',
    license: 'Apache-2.0',
    licenseUrl: 'https://www.apache.org/licenses/LICENSE-2.0',
    sourceUrl: 'https://cdn.jsdelivr.net/npm/@fontsource/roboto@5.2.5/files/roboto-latin-400-normal.woff2',
    sha256: 'e44c11f4834bdd4d6b6da7b8ee5eaebc8acb41250cd6bce5cc82ea8262140eaa',
    defaultPreset: 'pangram',
  },
  {
    id: 'open-sans',
    name: 'Open Sans',
    file: 'OpenSans-Regular.woff2',
    category: 'sans',
    format: 'WOFF2',
    license: 'SIL OFL 1.1',
    licenseUrl: 'https://openfontlicense.org/',
    sourceUrl: 'https://cdn.jsdelivr.net/npm/@fontsource/open-sans@5.2.5/files/open-sans-latin-400-normal.woff2',
    sha256: 'e7af9d60d875eb1c1b1037bbbfdec41fcb096d0ebcf98a48717ad8b07906ced6',
    defaultPreset: 'pangram',
  },
  {
    id: 'lato',
    name: 'Lato',
    file: 'Lato-Regular.woff2',
    category: 'sans',
    format: 'WOFF2',
    license: 'SIL OFL 1.1',
    licenseUrl: 'https://openfontlicense.org/',
    sourceUrl: 'https://cdn.jsdelivr.net/npm/@fontsource/lato@5.2.5/files/lato-latin-400-normal.woff2',
    sha256: '918b7dc3e2e2d015c16ce08b57bcb64d2253bafc1707658f361e72865498e537',
    defaultPreset: 'pangram',
  },
  {
    id: 'montserrat',
    name: 'Montserrat',
    file: 'Montserrat-Regular.woff2',
    category: 'sans',
    format: 'WOFF2',
    license: 'SIL OFL 1.1',
    licenseUrl: 'https://openfontlicense.org/',
    sourceUrl: 'https://cdn.jsdelivr.net/npm/@fontsource/montserrat@5.2.5/files/montserrat-latin-400-normal.woff2',
    sha256: '1c9c85d0b73b7321eb8ed22e0b6bcd577478dd5f99d1379a5d4cea10884033ac',
    defaultPreset: 'pangram',
  },
  {
    id: 'poppins',
    name: 'Poppins',
    file: 'Poppins-Regular.woff2',
    category: 'sans',
    format: 'WOFF2',
    license: 'SIL OFL 1.1',
    licenseUrl: 'https://openfontlicense.org/',
    sourceUrl: 'https://cdn.jsdelivr.net/npm/@fontsource/poppins@5.2.5/files/poppins-latin-400-normal.woff2',
    sha256: '7d93459d86585bfcdbb7e0376056226adb25821ee54b96236fe2123e9560929f',
    defaultPreset: 'pangram',
  },
  {
    id: 'ibm-plex-sans',
    name: 'IBM Plex Sans',
    file: 'IBMPlexSans-Regular.woff2',
    category: 'sans',
    format: 'WOFF2',
    license: 'SIL OFL 1.1',
    licenseUrl: 'https://openfontlicense.org/',
    sourceUrl: 'https://cdn.jsdelivr.net/npm/@fontsource/ibm-plex-sans@5.2.5/files/ibm-plex-sans-latin-400-normal.woff2',
    sha256: '3b646991d30055a93a4ecc499713d4347953a74a947ecab435ab72070cbdab0e',
    defaultPreset: 'pangram',
  },
  {
    id: 'source-sans-3',
    name: 'Source Sans 3',
    file: 'SourceSans3-Regular.woff2',
    category: 'sans',
    format: 'WOFF2',
    license: 'SIL OFL 1.1',
    licenseUrl: 'https://openfontlicense.org/',
    sourceUrl: 'https://cdn.jsdelivr.net/npm/@fontsource/source-sans-3@5.2.5/files/source-sans-3-latin-400-normal.woff2',
    sha256: '6edbd48bf7fa0e34a5ad9f8da9e73a70d3ae7f51791deb8362c868fed9a7f68c',
    defaultPreset: 'pangram',
  },
  {
    id: 'nunito',
    name: 'Nunito',
    file: 'Nunito-Regular.woff2',
    category: 'sans',
    format: 'WOFF2',
    license: 'SIL OFL 1.1',
    licenseUrl: 'https://openfontlicense.org/',
    sourceUrl: 'https://cdn.jsdelivr.net/npm/@fontsource/nunito@5.2.5/files/nunito-latin-400-normal.woff2',
    sha256: '923963e0a56b84c4438f2359121e855e147a01a78a2591c471179cfc9bf0e784',
    defaultPreset: 'pangram',
  },

  // --- Serif & Display (7) ---
  {
    id: 'noto-serif',
    name: 'Noto Serif',
    file: 'NotoSerif-Regular.woff2',
    category: 'serif',
    format: 'WOFF2',
    license: 'SIL OFL 1.1',
    licenseUrl: 'https://openfontlicense.org/',
    sourceUrl: 'https://cdn.jsdelivr.net/npm/@fontsource/noto-serif@5.2.5/files/noto-serif-latin-400-normal.woff2',
    sha256: 'ae7c05e58a045d762217b2a3933232700c3e6b83ec230ebd7dbe2805940a5d81',
    defaultPreset: 'pangram',
  },
  {
    id: 'merriweather',
    name: 'Merriweather',
    file: 'Merriweather-Regular.woff2',
    category: 'serif',
    format: 'WOFF2',
    license: 'SIL OFL 1.1',
    licenseUrl: 'https://openfontlicense.org/',
    sourceUrl: 'https://cdn.jsdelivr.net/npm/@fontsource/merriweather@5.2.5/files/merriweather-latin-400-normal.woff2',
    sha256: '5c2d662e92bcbf1a5970b97040f901031295e79a96314db8302f549003022087',
    defaultPreset: 'pangram',
  },
  {
    id: 'playfair-display',
    name: 'Playfair Display',
    file: 'PlayfairDisplay-Regular.woff2',
    category: 'serif',
    format: 'WOFF2',
    license: 'SIL OFL 1.1',
    licenseUrl: 'https://openfontlicense.org/',
    sourceUrl: 'https://cdn.jsdelivr.net/npm/@fontsource/playfair-display@5.2.5/files/playfair-display-latin-400-normal.woff2',
    sha256: '51c8eae79bf05bbcc1811da8cb56ff69d87d40bafdce8282fea8a43259b4afcb',
    defaultPreset: 'pangram',
  },
  {
    id: 'lora',
    name: 'Lora',
    file: 'Lora-Regular.woff2',
    category: 'serif',
    format: 'WOFF2',
    license: 'SIL OFL 1.1',
    licenseUrl: 'https://openfontlicense.org/',
    sourceUrl: 'https://cdn.jsdelivr.net/npm/@fontsource/lora@5.2.5/files/lora-latin-400-normal.woff2',
    sha256: '5aaa941328e6c9b4c140a8dfb8ab73187627cbf522c4b3309c71ec68be0b6325',
    defaultPreset: 'pangram',
  },
  {
    id: 'source-serif-4',
    name: 'Source Serif 4',
    file: 'SourceSerif4-Regular.woff2',
    category: 'serif',
    format: 'WOFF2',
    license: 'SIL OFL 1.1',
    licenseUrl: 'https://openfontlicense.org/',
    sourceUrl: 'https://cdn.jsdelivr.net/npm/@fontsource/source-serif-4@5.2.5/files/source-serif-4-latin-400-normal.woff2',
    sha256: '5e7fda9cec061fcef363f78ccd099988e89683633a3ed46bf0bfb460e7246a2c',
    defaultPreset: 'pangram',
  },
  {
    id: 'eb-garamond',
    name: 'EB Garamond',
    file: 'EBGaramond-Regular.woff2',
    category: 'serif',
    format: 'WOFF2',
    license: 'SIL OFL 1.1',
    licenseUrl: 'https://openfontlicense.org/',
    sourceUrl: 'https://cdn.jsdelivr.net/npm/@fontsource/eb-garamond@5.2.5/files/eb-garamond-latin-400-normal.woff2',
    sha256: '84c17105788a238a73b3eb0bfb1014d86bca1cb71e3f35fe2a4f3ff07b0061f8',
    defaultPreset: 'pangram',
  },
  {
    id: 'libre-baskerville',
    name: 'Libre Baskerville',
    file: 'LibreBaskerville-Regular.woff2',
    category: 'serif',
    format: 'WOFF2',
    license: 'SIL OFL 1.1',
    licenseUrl: 'https://openfontlicense.org/',
    sourceUrl: 'https://cdn.jsdelivr.net/npm/@fontsource/libre-baskerville@5.2.5/files/libre-baskerville-latin-400-normal.woff2',
    sha256: '6c6c9c3fad669c3d32227f5cc3467735c8211ddcf4f8c184c2e62e7f3ef7af44',
    defaultPreset: 'pangram',
  },

  // --- Monospace / Coding (8) ---
  {
    id: 'fira-code',
    name: 'Fira Code',
    file: 'FiraCode-Regular.woff2',
    category: 'mono',
    format: 'WOFF2',
    license: 'SIL OFL 1.1',
    licenseUrl: 'https://openfontlicense.org/',
    sourceUrl: 'https://cdn.jsdelivr.net/npm/firacode@6.2.0/distr/woff2/FiraCode-Regular.woff2',
    sha256: 'a6ce59520b90e15d7062ffef214f94c8add5a4085c0bbb1683602ef227a4d1fe',
    defaultPreset: 'code',
  },
  {
    id: 'jetbrains-mono',
    name: 'JetBrains Mono',
    file: 'JetBrainsMono-Regular.woff2',
    category: 'mono',
    format: 'WOFF2',
    license: 'SIL OFL 1.1',
    licenseUrl: 'https://openfontlicense.org/',
    sourceUrl: 'https://cdn.jsdelivr.net/npm/@fontsource/jetbrains-mono@5.2.5/files/jetbrains-mono-latin-400-normal.woff2',
    sha256: '14425ba9c695763c1547f48a206b7aa60350a33ae23de09f0407877f3fcd89eb',
    defaultPreset: 'code',
  },
  {
    id: 'cascadia-code',
    name: 'Cascadia Code',
    file: 'CascadiaCode-Regular.woff2',
    category: 'mono',
    format: 'WOFF2',
    license: 'SIL OFL 1.1',
    licenseUrl: 'https://openfontlicense.org/',
    sourceUrl: 'https://cdn.jsdelivr.net/npm/@fontsource/cascadia-code@5.3.0/files/cascadia-code-latin-400-normal.woff2',
    sha256: '923fd5a61f1618f4597422b66172d0d8615577f81eb9382724390ec8cb8bfd5d',
    defaultPreset: 'code',
  },
  {
    id: 'source-code-pro',
    name: 'Source Code Pro',
    file: 'SourceCodePro-Regular.woff2',
    category: 'mono',
    format: 'WOFF2',
    license: 'SIL OFL 1.1',
    licenseUrl: 'https://openfontlicense.org/',
    sourceUrl: 'https://cdn.jsdelivr.net/npm/@fontsource/source-code-pro@5.2.5/files/source-code-pro-latin-400-normal.woff2',
    sha256: '15057fef797f7f64d90cf20c4647e2697c3ec75b4094c3d3faa9bb3c1124f1e8',
    defaultPreset: 'code',
  },
  {
    id: 'ibm-plex-mono',
    name: 'IBM Plex Mono',
    file: 'IBMPlexMono-Regular.woff2',
    category: 'mono',
    format: 'WOFF2',
    license: 'SIL OFL 1.1',
    licenseUrl: 'https://openfontlicense.org/',
    sourceUrl: 'https://cdn.jsdelivr.net/npm/@fontsource/ibm-plex-mono@5.2.5/files/ibm-plex-mono-latin-400-normal.woff2',
    sha256: '3c5a451f9ec27a354b0c2bcca636c6ec17a651281aabf29f8427e210a1d31e85',
    defaultPreset: 'code',
  },
  {
    id: 'hack',
    name: 'Hack',
    file: 'Hack-Regular.woff2',
    category: 'mono',
    format: 'WOFF2',
    license: 'MIT',
    licenseUrl: 'https://opensource.org/licenses/MIT',
    sourceUrl: 'https://cdn.jsdelivr.net/npm/hack-font@3.3.0/build/web/fonts/hack-regular.woff2',
    sha256: '0b0ef254dfc7afc172528e3166eace813989e1cf77f576ddae5f5e8fb2897c06',
    defaultPreset: 'code',
  },
  {
    id: 'inconsolata',
    name: 'Inconsolata',
    file: 'Inconsolata-Regular.woff2',
    category: 'mono',
    format: 'WOFF2',
    license: 'SIL OFL 1.1',
    licenseUrl: 'https://openfontlicense.org/',
    sourceUrl: 'https://cdn.jsdelivr.net/npm/@fontsource/inconsolata@5.2.5/files/inconsolata-latin-400-normal.woff2',
    sha256: 'b8293f6a4b7a557268b083c68c43f190304a43f755b85af21a57221fd9805663',
    defaultPreset: 'code',
  },
  {
    id: 'space-mono',
    name: 'Space Mono',
    file: 'SpaceMono-Regular.woff2',
    category: 'mono',
    format: 'WOFF2',
    license: 'SIL OFL 1.1',
    licenseUrl: 'https://openfontlicense.org/',
    sourceUrl: 'https://cdn.jsdelivr.net/npm/@fontsource/space-mono@5.2.5/files/space-mono-latin-400-normal.woff2',
    sha256: 'fb4a81a2d0a893e5c38c394a7e716a1cef0b24610a0af49c96f6d529bd66bf2b',
    defaultPreset: 'code',
  },

  // --- Nerd Fonts & Icons (5) ---
  {
    id: 'caskaydia-mono-nerd-font',
    name: 'CaskaydiaMono Nerd Font',
    file: 'CaskaydiaMonoNerdFont-Regular.woff2',
    category: 'nerd-icons',
    format: 'WOFF2',
    license: 'SIL OFL 1.1 / MIT',
    licenseUrl: 'https://github.com/ryanoasis/nerd-fonts/blob/master/LICENSE',
    sourceUrl: 'https://cdn.jsdelivr.net/gh/mshaugh/nerdfont-webfonts@v3.3.0/build/fonts/CaskaydiaMonoNerdFont-Regular.woff2',
    sha256: 'a1b05c973d1cb5fd8e52e790176f32346e078ea4b5211f3cdbe4174d99c4a984',
    defaultPreset: 'fontGlyphs',
  },
  {
    id: 'jetbrains-mono-nerd-font',
    name: 'JetBrainsMono Nerd Font',
    file: 'JetBrainsMonoNerdFont-Regular.woff2',
    category: 'nerd-icons',
    format: 'WOFF2',
    license: 'SIL OFL 1.1 / MIT',
    licenseUrl: 'https://github.com/ryanoasis/nerd-fonts/blob/master/LICENSE',
    sourceUrl: 'https://cdn.jsdelivr.net/gh/mshaugh/nerdfont-webfonts@v3.3.0/build/fonts/JetBrainsMonoNerdFont-Regular.woff2',
    sha256: '72e1e04361a5b9a23de8abf9ba383c0ca420e21d963e603a11496bac0915f554',
    defaultPreset: 'fontGlyphs',
  },
  {
    id: 'meslo-lgs-nerd-font',
    name: 'MesloLGS Nerd Font',
    file: 'MesloLGSNerdFont-Regular.woff2',
    category: 'nerd-icons',
    format: 'WOFF2',
    license: 'Apache-2.0 / MIT',
    licenseUrl: 'https://github.com/ryanoasis/nerd-fonts/blob/master/LICENSE',
    sourceUrl: 'https://cdn.jsdelivr.net/gh/mshaugh/nerdfont-webfonts@v3.3.0/build/fonts/MesloLGSNerdFont-Regular.woff2',
    sha256: '4b6182b596fac728e9ead2f805d293b1d977161e805ec0f486822dac433fe292',
    defaultPreset: 'fontGlyphs',
  },
  {
    id: 'font-awesome-6-solid',
    name: 'Font Awesome 6 Free Solid',
    file: 'FontAwesome6Free-Solid.woff2',
    category: 'nerd-icons',
    format: 'WOFF2',
    license: 'SIL OFL 1.1',
    licenseUrl: 'https://fontawesome.com/license/free',
    sourceUrl: 'https://cdn.jsdelivr.net/npm/@fortawesome/fontawesome-free@6.7.2/webfonts/fa-solid-900.woff2',
    sha256: 'aa75998623a391e61c6901794ace832e3ecdd288b56d608f21bea0411acc0b8e',
    defaultPreset: 'fontGlyphs',
  },
  {
    id: 'font-awesome-6-regular',
    name: 'Font Awesome 6 Free Regular',
    file: 'FontAwesome6Free-Regular.woff2',
    category: 'nerd-icons',
    format: 'WOFF2',
    license: 'SIL OFL 1.1',
    licenseUrl: 'https://fontawesome.com/license/free',
    sourceUrl: 'https://cdn.jsdelivr.net/npm/@fortawesome/fontawesome-free@6.7.2/webfonts/fa-regular-400.woff2',
    sha256: 'e3456d1283b9d75337a773dfd147bf908fd02c01b4bf48576d8603a69b13cbe5',
    defaultPreset: 'fontGlyphs',
  },
];

export const ALLOWED_DOWNLOAD_HOSTS = new Set(
  FONT_CATALOG.map((entry) => new URL(entry.sourceUrl).hostname.toLowerCase())
);

function detectContainerMagic(buf) {
  if (!buf || buf.length < 4) return 'UNKNOWN';
  const sig = buf.subarray(0, 4).toString('latin1');
  if (sig === 'wOF2') return 'WOFF2';
  if (sig === 'wOFF') return 'WOFF';
  if (sig === 'OTTO') return 'OTF';
  if (sig === 'ttcf') return 'TTC';
  if (buf[0] === 0x00 && buf[1] === 0x01 && buf[2] === 0x00 && buf[3] === 0x00) return 'TTF';
  if (sig === 'true') return 'TTF';
  return 'UNKNOWN';
}

function computeSha256Hex(buf) {
  return crypto.createHash('sha256').update(buf).digest('hex');
}

function normalizeExpectedSha256(expectedSha256, label) {
  if (typeof expectedSha256 !== 'string') {
    throw new Error(`Missing expected SHA-256 digest for ${label}`);
  }
  const normalized = expectedSha256.trim().toLowerCase();
  if (!SHA256_HEX_RE.test(normalized)) {
    throw new Error(`Invalid expected SHA-256 digest for ${label}: must be 64 hex characters`);
  }
  return normalized;
}

export function verifyExpectedSha256(buf, expectedSha256, label) {
  const expected = normalizeExpectedSha256(expectedSha256, label);
  const actual = computeSha256Hex(buf);
  if (actual !== expected) {
    throw new Error(`SHA-256 mismatch for ${label}: expected ${expected}, got ${actual}`);
  }
}

export function validateDownloadUrl(rawUrl, allowedHosts = ALLOWED_DOWNLOAD_HOSTS) {
  let parsed;
  try {
    parsed = new URL(rawUrl);
  } catch {
    const err = new Error(`Invalid download URL: ${rawUrl}`);
    err.nonRetryable = true;
    throw err;
  }
  if (parsed.protocol !== 'https:') {
    const err = new Error(`Disallowed download protocol ${parsed.protocol} for ${parsed.href} (HTTPS required)`);
    err.nonRetryable = true;
    throw err;
  }
  if (parsed.username || parsed.password) {
    const err = new Error(`Download URL must not embed credentials: ${parsed.hostname}`);
    err.nonRetryable = true;
    throw err;
  }
  const hostname = parsed.hostname.toLowerCase();
  if (!allowedHosts.has(hostname)) {
    const err = new Error(`Disallowed download host ${hostname} for ${parsed.href}`);
    err.nonRetryable = true;
    throw err;
  }
  return parsed;
}

async function writeFileAtomic(destPath, data, encoding) {
  const tmpPath = `${destPath}.tmp-${process.pid}-${Date.now()}-${crypto.randomBytes(6).toString('hex')}`;
  try {
    if (encoding) {
      await fs.writeFile(tmpPath, data, encoding);
    } else {
      await fs.writeFile(tmpPath, data);
    }
    await fs.rename(tmpPath, destPath);
  } catch (err) {
    await fs.unlink(tmpPath).catch(() => {});
    throw err;
  }
}

async function readBoundedResponse(resp, maxBytes) {
  const contentLengthHeader = resp.headers && resp.headers.get('content-length');
  if (contentLengthHeader) {
    const declared = Number(contentLengthHeader);
    if (Number.isFinite(declared) && declared > maxBytes) {
      throw new Error(`Response Content-Length ${declared} exceeds maximum of ${maxBytes} bytes`);
    }
  }
  if (!resp.body) {
    const buf = Buffer.from(await resp.arrayBuffer());
    if (buf.length > maxBytes) {
      throw new Error(`Response size ${buf.length} exceeds maximum of ${maxBytes} bytes`);
    }
    return buf;
  }
  const chunks = [];
  let total = 0;
  for await (const chunk of resp.body) {
    const buf = Buffer.isBuffer(chunk) ? chunk : Buffer.from(chunk);
    total += buf.length;
    if (total > maxBytes) {
      throw new Error(`Response exceeded maximum size of ${maxBytes} bytes`);
    }
    chunks.push(buf);
  }
  return Buffer.concat(chunks, total);
}

export async function downloadBuffer(url, retries = 3, { fetchImpl = fetch, allowedHosts = ALLOWED_DOWNLOAD_HOSTS } = {}) {
  const initialUrl = validateDownloadUrl(url, allowedHosts).href;
  let lastErr;
  for (let attempt = 1; attempt <= retries; attempt++) {
    try {
      let currentUrl = initialUrl;
      const deadline = Date.now() + DOWNLOAD_TIMEOUT_MS;
      for (let hop = 0; hop <= MAX_REDIRECTS; hop++) {
        const remainingMs = deadline - Date.now();
        if (remainingMs <= 0) {
          throw new Error(`Download timed out after ${DOWNLOAD_TIMEOUT_MS}ms for ${url}`);
        }
        const resp = await fetchImpl(currentUrl, {
          headers: { 'User-Agent': 'freetype-go-fetch-wasm-fonts/1.0' },
          redirect: 'manual',
          signal: AbortSignal.timeout(remainingMs),
        });
        if (resp.status >= 300 && resp.status < 400) {
          if (resp.body && typeof resp.body.cancel === 'function') {
            await resp.body.cancel().catch(() => {});
          }
          if (hop === MAX_REDIRECTS) {
            const err = new Error(`Too many redirects (>${MAX_REDIRECTS}) while fetching ${url}`);
            err.nonRetryable = true;
            throw err;
          }
          const location = resp.headers && resp.headers.get('location');
          if (!location) {
            const err = new Error(`Redirect HTTP ${resp.status} missing Location header for ${currentUrl}`);
            err.nonRetryable = true;
            throw err;
          }
          let nextUrl;
          try {
            nextUrl = new URL(location, currentUrl);
          } catch {
            const err = new Error(`Invalid redirect Location ${location} from ${currentUrl}`);
            err.nonRetryable = true;
            throw err;
          }
          currentUrl = validateDownloadUrl(nextUrl.href, allowedHosts).href;
          continue;
        }
        if (!resp.ok) {
          throw new Error(`HTTP ${resp.status} ${resp.statusText}`);
        }
        return await readBoundedResponse(resp, MAX_FONT_DOWNLOAD_BYTES);
      }
    } catch (err) {
      lastErr = err;
      if (err && err.nonRetryable) {
        throw err;
      }
      if (attempt < retries) {
        await new Promise((r) => setTimeout(r, attempt * 600));
      }
    }
  }
  throw lastErr;
}

function formatKB(bytes) {
  if (bytes < 1024) return `${bytes} B`;
  if (bytes < 1024 * 1024) return `${(bytes / 1024).toFixed(1)} KB`;
  return `${(bytes / (1024 * 1024)).toFixed(2)} MB`;
}

async function main() {
  const force = process.argv.includes('--force');
  await fs.mkdir(OUTPUT_DIR, { recursive: true });

  const manifestEntries = [];
  let totalBytes = 0;

  for (let i = 0; i < FONT_CATALOG.length; i++) {
    const entry = FONT_CATALOG[i];
    const expectedSha256 = normalizeExpectedSha256(entry.sha256, entry.file);
    const destPath = path.join(OUTPUT_DIR, entry.file);
    let buf = null;

    if (!force) {
      try {
        const existing = await fs.readFile(destPath);
        const magic = detectContainerMagic(existing);
        if (magic === entry.format) {
          verifyExpectedSha256(existing, expectedSha256, entry.file);
          buf = existing;
        }
      } catch {
        // file does not exist yet or failed verification
      }
    }

    if (!buf) {
      process.stdout.write(`[${String(i + 1).padStart(2, ' ')}/${FONT_CATALOG.length}] Downloading ${entry.name} (${entry.file})... `);
      buf = await downloadBuffer(entry.sourceUrl);
      const magic = detectContainerMagic(buf);
      if (magic !== entry.format) {
        throw new Error(`Unexpected container magic ${magic} (expected ${entry.format}) for ${entry.file}`);
      }
      verifyExpectedSha256(buf, expectedSha256, entry.file);
      await writeFileAtomic(destPath, buf);
      process.stdout.write(`${formatKB(buf.length)}\n`);
    } else {
      console.log(`[${String(i + 1).padStart(2, ' ')}/${FONT_CATALOG.length}] Cached      ${entry.name} (${entry.file}, ${formatKB(buf.length)})`);
    }

    totalBytes += buf.length;
    manifestEntries.push({
      id: entry.id,
      name: entry.name,
      file: entry.file,
      category: entry.category,
      format: entry.format,
      byteLength: buf.length,
      sha256: expectedSha256,
      license: entry.license,
      sourceUrl: entry.sourceUrl,
      defaultPreset: entry.defaultPreset,
    });
  }

  const manifest = {
    version: 1,
    defaultFontId: 'noto-sans',
    categories: FONT_CATEGORIES,
    fonts: manifestEntries,
  };

  await writeFileAtomic(
    path.join(OUTPUT_DIR, 'manifest.json'),
    JSON.stringify(manifest, null, 2) + '\n',
    'utf8'
  );

  const licenseRows = FONT_CATALOG.map((entry, idx) => {
    const size = formatKB(manifestEntries[idx].byteLength);
    return `| ${idx + 1} | ${entry.name} | \`${entry.file}\` | ${entry.category} | ${entry.format} | ${size} | [${entry.license}](${entry.licenseUrl}) | [Source](${entry.sourceUrl}) |`;
  });

  const licensesMd = [
    '# Bundled Open-Source Fonts & Licenses',
    '',
    'The FreeType-Go WebAssembly Font Studio bundles 30 popular open-source fonts for instant interactive testing and byte-level browser comparison.',
    'All fonts are distributed under permissive open-source licenses (SIL OFL 1.1, Apache-2.0, or MIT) and can be reproduced with `node scripts/fetch-wasm-fonts.mjs`.',
    '',
    `Total bundle size: **${formatKB(totalBytes)}** across **${FONT_CATALOG.length} fonts**.`,
    '',
    '| # | Font | File | Category | Format | Size | License | Source |',
    '|---:|---|---|---|---|---:|---|---|',
    ...licenseRows,
    '',
    '## License Summaries',
    '',
    '- **SIL Open Font License 1.1 (SIL OFL 1.1)**: Free to use, study, modify, and redistribute (including embedding in web/WASM applications), provided the fonts themselves are not sold standalone and modified versions do not use Reserved Font Names. Full text: <https://openfontlicense.org/>.',
    '- **Apache License 2.0**: Permissive open-source license allowing free use, modification, and redistribution with attribution and notice preservation. Full text: <https://www.apache.org/licenses/LICENSE-2.0>.',
    '- **MIT License**: Permissive open-source license allowing free use, modification, and redistribution with copyright notice preservation. Full text: <https://opensource.org/licenses/MIT>.',
    '- **Nerd Fonts**: Patched fonts inherit their base typeface license (SIL OFL 1.1 or Apache-2.0) along with the MIT License for the Nerd Fonts glyph patcher and icon sets (<https://github.com/ryanoasis/nerd-fonts/blob/master/LICENSE>).',
    '- **Font Awesome 6 Free**: Font files (`fa-solid-900.woff2`, `fa-regular-400.woff2`) are licensed under SIL OFL 1.1 (<https://fontawesome.com/license/free>).',
    '',
  ].join('\n');

  await writeFileAtomic(path.join(OUTPUT_DIR, 'LICENSES.md'), licensesMd, 'utf8');

  console.log(`\nDone: ${FONT_CATALOG.length} fonts (${formatKB(totalBytes)} total) -> wasm/fonts/manifest.json & wasm/fonts/LICENSES.md`);
}

if (process.argv[1] && path.resolve(process.argv[1]) === __filename) {
  main().catch((err) => {
    console.error('Failed to fetch WASM fonts:', err);
    process.exit(1);
  });
}
