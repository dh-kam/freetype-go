#!/usr/bin/env node
// Reproducible downloader & manifest/license generator for the 30 bundled
// open-source fonts used by the FreeType-Go WebAssembly Font Studio.
//
// Usage:
//   node scripts/fetch-wasm-fonts.mjs          # download missing fonts + regenerate manifest.json & LICENSES.md
//   node scripts/fetch-wasm-fonts.mjs --force  # re-download all fonts

import fs from 'node:fs/promises';
import path from 'node:path';
import { fileURLToPath } from 'node:url';

const __filename = fileURLToPath(import.meta.url);
const __dirname = path.dirname(__filename);
const REPO_ROOT = path.resolve(__dirname, '..');
const OUTPUT_DIR = path.join(REPO_ROOT, 'wasm', 'fonts');

export const FONT_CATEGORIES = [
  { id: 'all', label: 'All' },
  { id: 'sans', label: 'Sans' },
  { id: 'serif', label: 'Serif' },
  { id: 'mono', label: 'Mono' },
  { id: 'nerd-icons', label: 'Nerd & Icons' },
];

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
    defaultPreset: 'fontGlyphs',
  },
];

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

async function downloadBuffer(url, retries = 3) {
  let lastErr;
  for (let attempt = 1; attempt <= retries; attempt++) {
    try {
      const resp = await fetch(url, {
        headers: { 'User-Agent': 'freetype-go-fetch-wasm-fonts/1.0' },
      });
      if (!resp.ok) {
        throw new Error(`HTTP ${resp.status} ${resp.statusText}`);
      }
      const arr = await resp.arrayBuffer();
      return Buffer.from(arr);
    } catch (err) {
      lastErr = err;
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
    const destPath = path.join(OUTPUT_DIR, entry.file);
    let buf = null;

    if (!force) {
      try {
        const existing = await fs.readFile(destPath);
        const magic = detectContainerMagic(existing);
        if (magic === entry.format) {
          buf = existing;
        }
      } catch {
        // file does not exist yet
      }
    }

    if (!buf) {
      process.stdout.write(`[${String(i + 1).padStart(2, ' ')}/${FONT_CATALOG.length}] Downloading ${entry.name} (${entry.file})... `);
      buf = await downloadBuffer(entry.sourceUrl);
      const magic = detectContainerMagic(buf);
      if (magic !== entry.format) {
        throw new Error(`Unexpected container magic ${magic} (expected ${entry.format}) for ${entry.file}`);
      }
      await fs.writeFile(destPath, buf);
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

  await fs.writeFile(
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

  await fs.writeFile(path.join(OUTPUT_DIR, 'LICENSES.md'), licensesMd, 'utf8');

  console.log(`\nDone: ${FONT_CATALOG.length} fonts (${formatKB(totalBytes)} total) -> wasm/fonts/manifest.json & wasm/fonts/LICENSES.md`);
}

if (process.argv[1] && path.resolve(process.argv[1]) === __filename) {
  main().catch((err) => {
    console.error('Failed to fetch WASM fonts:', err);
    process.exit(1);
  });
}
