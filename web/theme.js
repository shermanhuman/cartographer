// Day and night themes. Night (the brand's plum) is the default; day is
// data-theme="light" on <html>, the selector the vendored brand/tokens.css uses.
// The choice, in order: ?theme=light|dark (a frame passes Sugarhouse's
// choice this way), the parent page's theme when framed on the same origin,
// what the user picked here (localStorage), then prefers-color-scheme.
// When ?theme= or the parent frame decides, the switch is hidden (the page
// follows its host) and a same-origin parent's changes are followed live.
// Paper (print, the PDF export and the SVG download) always uses day.
// A classic script loaded in <head>, so the page paints in the right theme.
(function () {
  const KEY = 'cartographer-theme';
  const root = document.documentElement;
  const valid = v => v === 'light' || v === 'dark';
  const read = () => { try { return localStorage.getItem(KEY); } catch { return null; } };
  const write = v => { try { localStorage.setItem(KEY, v); } catch { /* private mode: keep it for this page only */ } };
  const query = () => new URLSearchParams(location.search).get('theme');
  const parentTheme = () => {
    try {
      if (window.parent === window) return null;
      const t = window.parent.document.documentElement.dataset.theme || '';
      if (!t) return null;
      return /light/.test(t) ? 'light' : 'dark';
    } catch { return null; }
  };
  const system = () => (window.matchMedia && matchMedia('(prefers-color-scheme: light)').matches ? 'light' : 'dark');
  const hosted = () => valid(query()) || !!parentTheme();
  const chosen = () => [query(), parentTheme(), read()].find(valid) || system();
  const printing = () => /(^|[#&])print=/.test(location.hash);

  let current = chosen();
  function apply(theme) {
    if (theme === 'light') root.dataset.theme = 'light';
    else delete root.dataset.theme;
    const meta = document.querySelector('meta[name="color-scheme"]');
    if (meta) meta.content = theme === 'light' ? 'light' : 'dark';
    document.querySelectorAll('[data-theme-toggle]').forEach(b => {
      const next = theme === 'light' ? 'night' : 'day';
      b.setAttribute('aria-label', `Switch to ${next} theme`);
      b.title = `Switch to ${next} theme`;
      b.dataset.current = theme;
      b.hidden = hosted();
    });
  }
  // Run fn with the day theme in force, then put the chosen theme back. Style
  // reads inside fn see day values; nothing paints in between.
  function withPaper(fn) {
    const was = root.dataset.theme;
    root.dataset.theme = 'light';
    try { return fn(); } finally { if (was === undefined) delete root.dataset.theme; else root.dataset.theme = was; }
  }
  function set(theme) { current = theme; write(theme); apply(theme); }

  apply(printing() ? 'light' : current);
  window.addEventListener('beforeprint', () => apply('light'));
  window.addEventListener('afterprint', () => apply(current));
  if (window.matchMedia) {
    matchMedia('(prefers-color-scheme: light)').addEventListener('change', () => {
      if (!valid(read()) && !hosted()) { current = system(); apply(current); }
    });
  }
  // Follow a same-origin parent (Sugarhouse's frame) when it switches theme.
  try {
    if (window.parent !== window && !valid(query())) {
      new window.parent.MutationObserver(() => {
        const t = parentTheme();
        if (t && t !== current) { current = t; apply(current); }
      }).observe(window.parent.document.documentElement, {attributes: true, attributeFilter: ['data-theme']});
    }
  } catch { /* cross-origin parent: nothing to follow */ }
  document.addEventListener('DOMContentLoaded', () => {
    apply(printing() ? 'light' : current);
    document.querySelectorAll('[data-theme-toggle]').forEach(b => {
      b.addEventListener('click', () => set(current === 'light' ? 'dark' : 'light'));
    });
  });
  window.cartographerTheme = { get: () => current, set, withPaper };
})();
