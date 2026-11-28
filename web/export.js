// Print and export helpers: a standalone SVG of the live graph (edges from
// the live <svg> with computed styles inlined, nodes redrawn as SVG) and the
// provenance footer every export carries.
import {esc} from './util.js';
const trunc=(s,n)=>{s=String(s??'');return s.length>n?s.slice(0,n-1)+'…':s};
const STYLE=['fill','stroke','stroke-width','stroke-dasharray','stroke-linejoin','stroke-linecap','paint-order','font-size','font-family','font-weight','opacity'];
// The SVG travels on its own, so it carries literal colours: the brand's day
// tokens (paper), read from the page's own custom properties.
const paper = fn => (window.cartographerTheme ? window.cartographerTheme.withPaper(fn) : fn());
const token = (cs, name) => srgb(cs.getPropertyValue(name).trim());
const attr = s => String(s).replace(/"/g, '&quot;');

export function footerText(status, now = new Date()) {
  if (!status) return '';
  const repos = (status.repos || []).map(r => `${r.name}@${String(r.revision || '').slice(0, 7)}`).join(' ');
  return `cartographer · map ${status.snapshot}${repos ? ' · ' + repos : ''} · generated ${now.toISOString().replace(/\.\d+Z$/, 'Z')}`;
}

// Computed colours from color-mix() tokens serialise as oklab(), which
// standalone SVG renderers (librsvg, Inkscape) don't draw. Paint each one on a
// 1x1 canvas and read back plain sRGB.
let ink;
function srgb(value) {
  if (!/\b(?:oklab|oklch|lab|lch|color|color-mix)\(/.test(value)) return value;
  ink ??= Object.assign(document.createElement('canvas'), {width: 1, height: 1}).getContext('2d', {willReadFrequently: true});
  ink.clearRect(0, 0, 1, 1);
  ink.fillStyle = value;
  ink.fillRect(0, 0, 1, 1);
  const [r, g, b, a] = ink.getImageData(0, 0, 1, 1).data;
  return a === 255 ? `rgb(${r}, ${g}, ${b})` : `rgba(${r}, ${g}, ${b}, ${+(a / 255).toFixed(3)})`;
}

function inlineStyles(source, clone) {
  const from = [source, ...source.querySelectorAll('*')], to = [clone, ...clone.querySelectorAll('*')];
  from.forEach((el, i) => {
    const cs = getComputedStyle(el);
    to[i].setAttribute('style', STYLE.map(p => `${p}:${srgb(cs.getPropertyValue(p))}`).filter(d => !d.endsWith(':')).join(';'));
  });
}

// exportSVG returns a self-contained SVG document for the drawn graph.
// nodes: [{x, y, label, meta, path, badge, full, focused}] in stage space.
export function exportSVG(args) { return paper(() => drawSVG(args)); }

function drawSVG({edges, labels, nodes, width, height, title, subtitle, footer}) {
  const cs = getComputedStyle(document.documentElement);
  const c = {bg: token(cs, '--bg'), card: token(cs, '--surface-raised'), border: token(cs, '--border'), focus: token(cs, '--link'), text: token(cs, '--text'), muted: token(cs, '--text-muted')};
  const FONT = attr(token(cs, '--font-sans'));
  const top = 54, bottom = footer ? 34 : 8, W = Math.max(width, 640), H = height + top + bottom;
  const inline = svg => {
    if (!svg) return '';
    const clone = svg.cloneNode(true);
    inlineStyles(svg, clone);
    const xs = new XMLSerializer();
    return [...clone.childNodes].map(n => xs.serializeToString(n)).join('');
  };
  const edgeMarkup = inline(edges), labelMarkup = inline(labels);
  const node = n => `<g transform="translate(${n.x},${n.y})"><title>${esc(n.full)}</title><rect width="235" height="126" rx="8" fill="${c.card}" stroke="${n.focused ? c.focus : c.border}" stroke-width="${n.focused ? 2 : 1}"/><text x="15" y="30" font-size="13" font-weight="600" fill="${c.text}">${esc(trunc(n.label, 30))}</text><text x="15" y="50" font-size="9" fill="${c.muted}">${esc(trunc(n.meta, 44))}</text>${n.path ? `<text x="15" y="66" font-size="9" fill="${c.muted}">${esc(trunc(n.path, 44))}</text>` : ''}<text x="15" y="110" font-size="9" fill="${c.muted}">${esc(trunc(n.badge, 40))}</text></g>`;
  return `<svg xmlns="http://www.w3.org/2000/svg" width="${W}" height="${H}" viewBox="0 0 ${W} ${H}" font-family="${FONT}" role="img" aria-label="${esc(title)}">`
    + `<rect width="${W}" height="${H}" fill="${c.bg}"/>`
    + `<text x="20" y="26" font-size="15" font-weight="600" fill="${c.text}">${esc(title)}</text>`
    + (subtitle ? `<text x="20" y="44" font-size="10" fill="${c.muted}">${esc(trunc(subtitle, 160))}</text>` : '')
    + `<g transform="translate(0,${top})">${edgeMarkup}${nodes.map(node).join('')}${labelMarkup}</g>`
    + (footer ? `<text x="20" y="${H - 12}" font-size="9" fill="${c.muted}" class="export-footer-text">${esc(footer)}</text>` : '') + '</svg>';
}
