import assert from 'node:assert/strict';
import { execFileSync } from 'node:child_process';
import { chmodSync, mkdtempSync, mkdirSync, rmSync, writeFileSync } from 'node:fs';
import { tmpdir } from 'node:os';
import { join } from 'node:path';
import test from 'node:test';
import { fileURLToPath } from 'node:url';

const scriptPath = fileURLToPath(new URL('./indexnow-site.sh', import.meta.url));

function runIndexNow(urls) {
  const dir = mkdtempSync(join(tmpdir(), 'pail-indexnow-'));
  try {
    const site = join(dir, 'site');
    const bin = join(dir, 'bin');
    mkdirSync(site);
    mkdirSync(bin);
    writeFileSync(join(site, 'abc123.txt'), 'abc123');
    const locs = urls.map(u => `  <url><loc>${u}</loc></url>`).join('\n');
    writeFileSync(join(site, 'sitemap.xml'), `<urlset>\n${locs}\n</urlset>\n`);
    const stubCurl = join(bin, 'curl');
    writeFileSync(stubCurl, '#!/bin/sh\nprintf "200"\n');
    chmodSync(stubCurl, 0o755);

    const posix = p => p.replace(/\\/g, '/').replace(/^([A-Za-z]):/, (_, d) => `/${d.toLowerCase()}`);
    const cmd = `PATH="${posix(bin)}:$PATH" sh "${posix(scriptPath)}" "${posix(site)}" "https://pail.download"`;
    return execFileSync('sh', ['-c', cmd], { encoding: 'utf8' }).trim();
  } finally {
    rmSync(dir, { recursive: true, force: true });
  }
}

test('indexnow-site.sh reports the exact number of submitted URLs', () => {
  assert.equal(
    runIndexNow(['https://pail.download/']),
    'indexnow: submitted 1 URLs (200)',
  );
  assert.equal(
    runIndexNow([
      'https://pail.download/',
      'https://pail.download/zh/',
      'https://pail.download/docs/',
    ]),
    'indexnow: submitted 3 URLs (200)',
  );
});
