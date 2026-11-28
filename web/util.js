// Helpers shared by the UI modules. Every value interpolated into innerHTML
// goes through esc().
export const esc = s => String(s ?? '').replace(/[&<>"']/g, c => ({'&':'&amp;','<':'&lt;','>':'&gt;','"':'&quot;',"'":'&#39;'}[c]));
export const badge = (text, tone='') => `<span class="badge ${esc(tone)}">${esc(text)}</span>`;
// Generated explanations (D29) say only whether their code changed since
// they were written: no review label (D5 b).
export const GENERATED = 'generated', STALE = 'generated · stale';
export const isGenerated = s => s===GENERATED || s===STALE;
export const isStale = s => s===STALE;
export const reviewText = s => s==='reviewed'?'Reviewed':s==='needs_review'?'Needs review':s===GENERATED?'Explanation':s===STALE?'⚠ Code changed since written':'Not reviewed';
export const reviewBadge = s => badge(reviewText(s), s==='reviewed'||s===GENERATED?'gray':'amber');
// The ⚠ a stale explanation carries wherever its text is shown.
export const staleMark = s => isStale(s) ? '<span class="stale-mark" role="img" title="The code changed since this was written" aria-label="The code changed since this was written">⚠</span>' : '';
// A cite may be an event handler, function|event: it opens its function.
export const citedEntity = (byId, id) => byId(id) || (String(id).includes('|') ? byId(String(id).split('|')[0]) : undefined);
export const citedEvent = id => String(id).includes('|') ? String(id).split('|').slice(1).join('|') : '';
export const text = v => typeof v === 'string' ? v : '';
export const array = v => Array.isArray(v) ? v : [];
export const objects = v => array(v).filter(x => x && typeof x === 'object' && !Array.isArray(x));
