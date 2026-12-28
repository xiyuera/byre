import { readdirSync, readFileSync, statSync } from 'node:fs';
import { join, extname } from 'node:path';
import { gzipSync } from 'node:zlib';

const dist = new URL('../dist/', import.meta.url).pathname;
function walk(dir) {
  return readdirSync(dir).flatMap((name) => {
    const p = join(dir, name);
    return statSync(p).isDirectory() ? walk(p) : [p];
  });
}
const files = walk(dist);
const js = files.filter((f) => extname(f) === '.js');
const css = files.filter((f) => extname(f) === '.css');
const html = files.find((f) => f.endsWith('index.html'));
const htmlText = readFileSync(html, 'utf8');
const entrySrc = htmlText.match(/src="([^"]+\.js)"/)?.[1];
const entryRel = (entrySrc || '').replace(/^\/ui\//, '');
const entry = files.find((f) => f.endsWith(entryRel));
const gzip = (list) => list.reduce((sum, f) => sum + gzipSync(readFileSync(f)).length, 0);
const kib = (n) => (n / 1024).toFixed(1) + ' KiB';
const metrics = {
  entryJsGzip: entry ? gzip([entry]) : Infinity,
  allJsGzip: gzip(js),
  cssGzip: gzip(css),
  initialTotal: gzip(js) + gzip(css) + (html ? Buffer.byteLength(readFileSync(html)) : 0),
};
const limits = { entryJsGzip: 170 * 1024, allJsGzip: 220 * 1024, cssGzip: 35 * 1024, initialTotal: 400 * 1024 };
for (const [k, v] of Object.entries(metrics)) console.log(`${k}: ${kib(v)} (limit ${kib(limits[k])})`);
const failed = Object.entries(limits).filter(([k, max]) => metrics[k] > max);
if (failed.length) {
  console.error('Bundle budget exceeded:', failed.map(([k]) => k).join(', '));
  process.exit(1);
}
