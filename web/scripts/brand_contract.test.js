// The UI takes every colour from the vendored Mapleset tokens (web/brand/).
// brandkit lint checks the stylesheets and index.html in CI; it doesn't read
// JavaScript, so this checks the scripts for raw colours too.
import {test} from 'node:test';
import assert from 'node:assert/strict';
import {readFileSync, readdirSync} from 'node:fs';
import {fileURLToPath} from 'node:url';
import path from 'node:path';

const web = path.join(path.dirname(fileURLToPath(import.meta.url)), '..');
const own = readdirSync(web).filter(f => /\.(css|js|html)$/.test(f));
// #abc, #aabbcc, #aabbccdd as a colour; an id or hash route (#view=home) has other letters.
const HEX = /(?<![\w&/$-])#(?:[0-9a-fA-F]{8}|[0-9a-fA-F]{6}|[0-9a-fA-F]{3})(?![\w-])/g;
const FUNC = /\b(?:rgba?|hsla?)\(\s*[\d.]/g; // a literal, not a template like rgb(${r}, …)

test('no raw colours outside the vendored brand files', () => {
  const found = [];
  for (const f of own) {
    readFileSync(path.join(web, f), 'utf8').split('\n').forEach((line, i) => {
      for (const m of line.matchAll(HEX)) found.push(`${f}:${i + 1}: ${m[0]}`);
      for (const m of line.matchAll(FUNC)) found.push(`${f}:${i + 1}: ${m[0]}`);
    });
  }
  assert.deepEqual(found, [], 'use a token from web/brand/tokens.css (var(--text), var(--link), ...)');
});

test('the page loads the brand fonts, tokens, theme switch and favicon', () => {
  const html = readFileSync(path.join(web, 'index.html'), 'utf8');
  for (const href of ['brand/fonts/manrope.css', 'brand/fonts/jetbrains-mono-nl.css', 'brand/tokens.css', 'brand/brand.css', 'brand/favicon.svg', 'theme.js']) {
    assert.ok(html.includes(`"${href}"`), href);
  }
  assert.ok(html.indexOf('brand/tokens.css') < html.indexOf('styles.css'), 'tokens load before the stylesheets that use them');
  assert.match(html, /data-theme-toggle/);
});
