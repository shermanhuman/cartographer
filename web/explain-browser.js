// Start here and Business: the written explanations of a project
// (/api/start, and domains from /api/annotations). Text shows ⚠ when the
// code it was written against changed (staleMark); there is no review tag.
import {esc, badge, staleMark, isStale, text, array, objects} from './util.js';

const plural = (n, one, many = one + 's') => `${n} ${n === 1 ? one : many}`;

// areaEntities turns /api/start's areas into inspector entities.
export {plural};

export function areaEntities(start) {
  const out = [];
  for (const r of array(start?.repos)) for (const a of objects(r.areas)) {
    if (a.stand_in) continue;
    out.push({id: a.id, kind: 'area', label: text(a.title) || a.id, full: `${text(a.title) || a.id} · ${r.name} area`, repo: r.name,
      summary: text(a.summary), body: text(a.body), reasons: array(a.reasons), members: array(a.members), status: text(a.status)});
  }
  return out;
}

// domainsOf picks the generated business-view domains from /api/annotations.
export function domainsOf(annotations) {
  return objects(annotations).filter(a => a.kind === 'domain' && a.generated).map(a => ({
    id: a.id, title: text(a.title) || a.id, summary: text(a.summary), body: text(a.body), status: text(a.status), reasons: array(a.reasons),
    flows: objects(a.steps).map(f => ({id: text(f.id), title: text(f.title) || text(f.id), body: text(f.body),
      steps: objects(f.steps).map(s => ({id: text(s.id), title: text(s.title) || text(s.id), body: text(s.body), cites: array(s.cites).filter(c => typeof c === 'string')}))})),
  }));
}

// HOW_TO says what to type to write explanations (the skill's invocation).
const HOW_TO = 'In Claude Code, run <code>/cartographer:explain</code> (the cartographer plugin\'s explain skill) and name this project: it writes the explanations into each repository through a pull request, and they show here after the map rebuilds.';

export function startHTML(start, {byId, error = ''}) {
  if (error) return `<div class="explain-page start-page"><div class="error-box">The explanations could not be loaded: ${esc(error)}</div></div>`;
  const ov = start?.overview;
  const cov = start?.coverage || {};
  const repos = array(start?.repos);
  const tours = objects(start?.tours);
  const domains = objects(start?.domains);
  const anything = ov || tours.length || domains.length || repos.some(r => objects(r.areas).some(a => !a.stand_in));
  const intro = ov
    ? `<section class="start-overview"><h2>${esc(ov.title)} ${staleMark(ov.status)}</h2><p class="start-lede">${esc(ov.summary)}</p>${text(ov.body) ? text(ov.body).split(/\n\n+/).map(p => `<p>${esc(p)}</p>`).join('') : ''}</section>`
    : `<section class="start-overview"><p class="start-lede">${anything ? 'What each part of the project does, the tours to read first and its business processes.' : 'No explanations are written for this project yet; its contexts are listed below.'}</p>${anything ? '' : `<p>${HOW_TO}</p>`}</section>`;
  const tourCards = tours.length ? `<section class="start-section"><h3>Read first <small>${plural(tours.length, 'tour')} through the main flows, in call order</small></h3><div class="start-grid">${tours.map(t => `<button class="start-card" data-view="${esc(t.id)}"><span class="start-card-title">${esc(t.title)} ${staleMark(t.status)}</span><small>${esc(t.summary || '')}</small><span class="start-card-foot">${badge(plural(t.steps, 'step'), 'gray')}${badge(t.repo || '', 'gray')}</span></button>`).join('')}</div></section>` : '';
  const domainCards = domains.length ? `<section class="start-section"><h3>Business <small>${plural(domains.length, 'domain')}, ${plural(cov.flows || 0, 'flow')}</small></h3><div class="start-grid">${domains.map(d => `<button class="start-card" data-business="${esc(d.id)}"><span class="start-card-title">${esc(d.title)} ${staleMark(d.status)}</span><small>${esc(d.summary || '')}</small><span class="start-card-foot">${badge(plural(array(d.flows).length, 'flow'), 'gray')}</span></button>`).join('')}</div></section>` : '';
  const areaSection = repos.map(r => {
    const areas = objects(r.areas);
    const stand = areas.length && areas.every(a => a.stand_in);
    const rc = objects(cov.repos).find(x => x.repo === r.name);
    const card = a => a.stand_in
      ? `<button class="start-card start-card-plain" data-go="${esc(a.id)}"><span class="start-card-title">${esc(a.title)}</span><span class="start-card-foot">${badge(plural(a.modules || 0, 'module'), 'gray')}</span></button>`
      : `<button class="start-card" data-select="${esc(a.id)}"><span class="start-card-title">${esc(a.title)} ${staleMark(a.status)}</span><small>${esc(a.summary)}</small><span class="start-card-foot">${badge(plural(array(a.members).length, 'context'), 'gray')}</span></button>`;
    const counts = rc ? `${plural(rc.areas, 'area')} · modules with a summary ${rc.modules_with_summary}/${rc.modules}${rc.candidates || !rc.entry_points ? ` · ${plural(rc.tours, 'tour')}` : ` · entry points in a tour ${rc.entry_points_in_tour}/${rc.entry_points}`}${rc.stale ? ` · ⚠ ${rc.stale} stale` : ''}` : '';
    return `<section class="start-section"><h3>${esc(r.name)} <small>${stand ? `${plural(areas.length, 'context')}, standing in until areas are written` : counts}</small></h3><div class="start-grid">${areas.map(card).join('') || '<p class="schema-hint">No contexts.</p>'}</div></section>`;
  }).join('');
  const stale = cov.stale ? `<div class="note">⚠ ${cov.stale === 1 ? '1 explanation describes code that changed since it was written.' : `${cov.stale} explanations describe code that changed since they were written.`}</div>` : '';
  return `<div class="explain-page start-page">${intro}${stale}${tourCards}${domainCards}${areaSection}</div>`;
}

export function businessHTML(domains, {domain, flow, byId}) {
  if (!domains.length) return `<div class="explain-page"><div class="file-welcome"><span>◇</span><h2>No business view yet</h2><p>The business view shows the project's domains, the flows inside each and the code that carries out every step.</p><p>${HOW_TO}</p></div></div>`;
  const d = domains.find(x => x.id === domain) || domains[0];
  const f = d.flows.find(x => x.id === flow) || d.flows[0];
  const rail = domains.map(x => `<div class="business-domain"><button class="tree-file ${x.id === d.id ? 'selected' : ''}" data-business="${esc(x.id)}" ${x.id === d.id && !f ? 'aria-current="page"' : ''}><span class="file-glyph">◇</span><span>${esc(x.title)} ${staleMark(x.status)}</span><small>${x.flows.length}</small></button>${x.id === d.id ? `<div class="tree-children">${x.flows.map(y => `<button class="tree-file ${f && y.id === f.id ? 'selected' : ''}" data-business="${esc(x.id)}" data-flow="${esc(y.id)}" ${f && y.id === f.id ? 'aria-current="page"' : ''}><span class="file-glyph">⇢</span><span>${esc(y.title)}</span><small>${y.steps.length}</small></button>`).join('')}</div>` : ''}</div>`).join('');
  const cite = id => {const e = byId(id) || byId(String(id).split('|')[0]); return `<button class="relationship-row" data-go="${esc(e ? e.id : id)}"><span><b>${esc(e?.label || id)}</b><small>${esc(e?.full || id)}</small></span><span class="badge blue">open code →</span></button>`};
  const steps = f ? f.steps.map((s, i) => `<section class="business-step"><div class="business-step-head"><span class="step-number">${i + 1}</span><h3>${esc(s.title)}</h3></div>${s.body ? `<p>${esc(s.body)}</p>` : ''}${s.cites.map(cite).join('')}</section>`).join('') : '';
  return `<div class="file-browser schema-browser business-page"><section class="file-tree-pane" aria-label="Domains and flows"><div class="file-tree-tools"><div class="tree-commands"><span>${plural(domains.length, 'domain')}</span><span>Business view</span></div></div><div class="repository-tree">${rail}</div></section><section class="file-detail-pane" aria-label="Selected flow"><div class="file-heading"><div class="file-path">DOMAIN / ${esc(d.title)}</div><h2>${esc(f ? f.title : d.title)} ${staleMark(d.status)}</h2><p class="schema-hint">${esc(d.summary)}</p>${isStale(d.status) ? `<div class="note">⚠ The code changed since this was written: ${esc(d.reasons.join(' · '))}</div>` : ''}</div>${f?.body ? `<p>${esc(f.body)}</p>` : ''}${steps}</section></div>`;
}

// summaryHTML is the explanation at the top of an inspector: the entity's
// own (a function shows its module's), and a context's area.
export function summaryHTML(x, area, events = []) {
  const block = (e, label) => e && (text(e.summary) || text(e.body)) ? `<div class="explanation ${isStale(e.status) ? 'stale' : ''}" data-explanation-status="${esc(e.status)}"><div class="explanation-label">${esc(label)} ${staleMark(e.status)}</div><p>${esc(e.summary)}</p>${text(e.body) ? `<details><summary>More</summary>${text(e.body).split(/\n\n+/).map(p => `<p>${esc(p)}</p>`).join('')}</details>` : ''}${isStale(e.status) && array(e.reasons).length ? `<small>Changed since written: ${esc(array(e.reasons).join(' · '))}</small>` : ''}</div>` : '';
  return objects(events).map(e => block(e, `Event “${text(e.event)}”`)).join('') + block(x, x?.of === 'module' ? 'Module summary' : x?.kind === 'area' ? 'Area' : 'Summary') + block(area, `Area · ${area?.title || ''}`);
}
