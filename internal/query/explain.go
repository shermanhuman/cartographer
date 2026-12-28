package query

import (
	"context"
	"encoding/json"
	"fmt"
	"sort"
	"strings"

	"github.com/shermanhuman/cartographer/internal/bundle"
	"github.com/shermanhuman/cartographer/internal/output"
	"github.com/shermanhuman/cartographer/internal/store"
)

// Explanation is a generated explanation as stored with a snapshot.
type Explanation struct {
	bundle.Annotation
	Status  string   `json:"status"`
	Reasons []string `json:"reasons,omitempty"`
}

// Stale reports whether the code it was written against changed.
func (e Explanation) Stale() bool { return e.Status == store.StatusStale }

// Explanations returns the snapshot's generated explanations, by id.
func (q *Q) Explanations(ctx context.Context) ([]Explanation, error) {
	rows, err := q.S.DB.QueryContext(ctx, `SELECT body, status, steps FROM annotations
	  WHERE snapshot_id = ? AND json_extract(body, '$.generated') IS NOT NULL ORDER BY id`, q.Snapshot)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Explanation
	for rows.Next() {
		var body, status, steps string
		if err := rows.Scan(&body, &status, &steps); err != nil {
			return nil, err
		}
		var e Explanation
		if err := json.Unmarshal([]byte(body), &e.Annotation); err != nil {
			continue
		}
		e.Raw = json.RawMessage(body)
		e.Status = status
		for _, s := range decode[[]store.StepStatus](steps) {
			e.Reasons = append(e.Reasons, s.Reasons...)
		}
		out = append(out, e)
	}
	return out, rows.Err()
}

// explainIndex maps each subject to its summary or area, and each context
// to its area, read once per query context.
type explainIndex struct {
	about  map[string]*Explanation
	areaOf map[string]*Explanation
}

func (q *Q) index(ctx context.Context) (*explainIndex, error) {
	if q.explained != nil {
		return q.explained, nil
	}
	all, err := q.Explanations(ctx)
	if err != nil {
		return nil, err
	}
	ix := &explainIndex{about: map[string]*Explanation{}, areaOf: map[string]*Explanation{}}
	for i := range all {
		e := &all[i]
		if e.Kind == "summary" || e.Kind == "area" {
			ix.about[e.About] = e
		}
		if e.Kind == "area" {
			for _, m := range e.Members {
				ix.areaOf[m] = e
			}
		}
	}
	q.explained = ix
	return ix, nil
}

// ExplanationOf returns the generated summary or area explaining id, or nil.
func (q *Q) ExplanationOf(ctx context.Context, id string) (*Explanation, error) {
	ix, err := q.index(ctx)
	if err != nil {
		return nil, err
	}
	return ix.about[id], nil
}

// AreaOf returns the area whose members include context id, or nil.
func (q *Q) AreaOf(ctx context.Context, contextID string) (*Explanation, error) {
	ix, err := q.index(ctx)
	if err != nil {
		return nil, err
	}
	return ix.areaOf[contextID], nil
}

// HandlerExplanations are the summaries of fn's event handlers (about
// fn|event), by event.
func (q *Q) HandlerExplanations(ctx context.Context, fn string) ([]*Explanation, error) {
	ix, err := q.index(ctx)
	if err != nil {
		return nil, err
	}
	var out []*Explanation
	for about, e := range ix.about {
		if strings.HasPrefix(about, fn+"|") && e.Kind == "summary" {
			out = append(out, e)
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].About < out[j].About })
	return out, nil
}

// summaryLines adds the one-line summary of entity e (by about) to d: a
// function's is its module's; a context also names its area.
func (q *Q) summaryLines(ctx context.Context, d *output.Doc, e Entity) {
	ix, err := q.index(ctx)
	if err != nil || len(ix.about) == 0 {
		return
	}
	if x := ix.about[e.ID]; x != nil {
		d.L("%s", SummaryLine("summary", x))
	}
	switch e.Kind {
	case "function":
		var mod string
		q.S.DB.QueryRowContext(ctx, `SELECT module FROM functions WHERE snapshot_id = ? AND id = ?`, q.Snapshot, e.ID).Scan(&mod)
		if x := ix.about[mod]; x != nil && ix.about[e.ID] == nil {
			d.L("%s", SummaryLine("module summary", x))
		}
	case "context":
		if x := ix.areaOf[e.ID]; x != nil {
			d.L("%s", SummaryLine("area "+x.About, x))
		}
	}
}

// hitSummary is a find hit's summary, appended to its line, or "".
func (q *Q) hitSummary(ctx context.Context, id string) string {
	ix, err := q.index(ctx)
	if err != nil {
		return ""
	}
	x := ix.about[id]
	if x == nil {
		return ""
	}
	text := oneLine(x.Summary)
	if r := []rune(text); len(r) > 100 {
		text = string(r[:99]) + "…"
	}
	if x.Stale() {
		return "  — ⚠ " + text
	}
	return "  — " + text
}

// SummaryLine is the one-line form of an explanation for the agent tools:
// "summary: …", with ⚠ when its code changed since it was written.
func SummaryLine(label string, e *Explanation) string {
	text := oneLine(e.Summary)
	if text == "" {
		text = oneLine(e.Title)
	}
	if e.Stale() {
		return fmt.Sprintf("%s ⚠ code changed since it was written: %s", label, text)
	}
	return fmt.Sprintf("%s: %s", label, text)
}

func oneLine(s string) string {
	s = strings.Join(strings.Fields(s), " ")
	if r := []rune(s); len(r) > 200 {
		s = string(r[:199]) + "…"
	}
	return s
}

// TestCode is the SQL test for "this file is test code", the rule
// for explanations: categorised test, or under test/ or tests/ (a Rust
// crate's tests/ too).
// files is the files table's alias and file the path column.
func TestCode(files, file string) string {
	return "(coalesce(" + files + ".category, '') = 'test' OR " + file + " GLOB 'test/*' OR " + file + " GLOB 'tests/*' OR " + file + " GLOB '*/tests/*')"
}

// EntryPoint is where a flow starts: an HTTP route, or a LiveView event
// handler (function plus event). In a repo with neither, the candidates
// are named non-test functions no in-repo code calls (Candidate set).
type EntryPoint struct {
	ID        string `json:"id"`
	Repo      string `json:"repo"`
	Label     string `json:"label"`
	Candidate bool   `json:"candidate,omitempty"`
}

// EntryPoints lists the entry points of every repo, by repo then id.
func (q *Q) EntryPoints(ctx context.Context) ([]EntryPoint, error) {
	rows, err := q.S.DB.QueryContext(ctx, `
	  SELECT id, repo, `+routeLabel+` FROM routes WHERE snapshot_id = ?1
	  UNION
	  SELECT function_id || '|' || event, repo, event FROM event_handlers WHERE snapshot_id = ?1 AND event != ''
	  ORDER BY 2, 1`, q.Snapshot)
	if err != nil {
		return nil, err
	}
	var out []EntryPoint
	has := map[string]bool{}
	for rows.Next() {
		var e EntryPoint
		if err := rows.Scan(&e.ID, &e.Repo, &e.Label); err != nil {
			rows.Close()
			return nil, err
		}
		has[e.Repo] = true
		out = append(out, e)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return nil, err
	}
	repos, err := q.S.Repos(ctx, q.Snapshot)
	if err != nil {
		return nil, err
	}
	for _, r := range repos {
		if has[r.Name] {
			continue
		}
		cands, err := q.candidates(ctx, r.Name)
		if err != nil {
			return nil, err
		}
		out = append(out, cands...)
	}
	return out, nil
}

// candidates are a repo's named non-test functions with no in-repo
// caller (a framework calling it, or a call that may happen, is where a flow
// starts), leaving out anonymous functions, file top-levels and trait-impl
// methods (D28).
func (q *Q) candidates(ctx context.Context, repo string) ([]EntryPoint, error) {
	rows, err := q.S.DB.QueryContext(ctx, `
	  SELECT f.id, coalesce(m.name || '.', '') || f.name || '/' || f.arity FROM functions f
	    LEFT JOIN modules m ON m.snapshot_id = f.snapshot_id AND m.id = f.module
	    LEFT JOIN files fl ON fl.snapshot_id = f.snapshot_id AND fl.repo = f.repo AND fl.path = f.file
	   WHERE f.snapshot_id = ?1 AND f.repo = ?2 AND f.test = 0 AND NOT `+TestCode("fl", "f.file")+`
	     AND f.name NOT GLOB 'anonymous@*' AND f.kind != 'top' AND instr(f.id, '[impl ') = 0
	     AND NOT EXISTS (SELECT 1 FROM edges e WHERE e.snapshot_id = f.snapshot_id AND e.to_id = f.id AND e.repo = f.repo
	       AND e.kind NOT IN ('possible', '`+strings.Join(outsideKinds, "', '")+`'))
	   ORDER BY f.id`, q.Snapshot, repo)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []EntryPoint
	for rows.Next() {
		e := EntryPoint{Repo: repo, Candidate: true}
		if err := rows.Scan(&e.ID, &e.Label); err != nil {
			return nil, err
		}
		out = append(out, e)
	}
	return out, rows.Err()
}

// node is the edge endpoint a cite stands for: a function or route itself,
// an event handler's function; "" for anything else.
func (q *Q) node(ctx context.Context, cite string) string {
	if fn, ev, ok := strings.Cut(cite, "|"); ok && ev != "" {
		cite = fn
	}
	if e, err := q.get(ctx, cite); err == nil && e != nil && (e.Kind == "function" || e.Kind == "route") {
		return e.ID
	}
	return ""
}

// CheckTour checks a tour's order: every step names a function, route or
// event handler, and each step after the first is reached by an edge (a
// call, route, HTTP link or event) from a step before it. steps holds each
// step's cites.
func (q *Q) CheckTour(ctx context.Context, steps [][]string) error {
	var earlier []string
	for i, cites := range steps {
		var nodes []string
		for _, c := range cites {
			if n := q.node(ctx, c); n != "" {
				nodes = append(nodes, n)
			}
		}
		if len(nodes) == 0 {
			return fmt.Errorf("step %d cites no function, route or event handler", i+1)
		}
		if i > 0 {
			es, err := q.edges(ctx, earlier, false)
			if err != nil {
				return err
			}
			reached := false
			for _, e := range es {
				for _, n := range nodes {
					reached = reached || e.To == n
				}
			}
			if !reached {
				return fmt.Errorf("step %d (%s) is not reached by a call from an earlier step", i+1, strings.Join(nodes, ", "))
			}
		}
		earlier = append(earlier, nodes...)
	}
	return nil
}

// Reach is the order a tour from start follows: the nodes the call graph
// reaches from it, breadth first (depth ≤ 3, test code left out), each
// with the node it is reached from.
func (q *Q) Reach(ctx context.Context, start string, max int) ([]ReachStep, error) {
	n := q.node(ctx, start)
	if n == "" {
		return nil, nil
	}
	// Breadth first, stopping as soon as max nodes are collected.
	seen := map[string]bool{n: true}
	frontier := []string{n}
	out := []ReachStep{}
	for d := 1; d <= 3 && len(frontier) > 0 && len(out) < max; d++ {
		es, err := q.edges(ctx, frontier, false)
		if err != nil {
			return nil, err
		}
		var next []string
		for _, e := range es {
			if seen[e.To] || len(out) >= max {
				continue
			}
			seen[e.To] = true
			ent, err := q.get(ctx, e.To)
			if err != nil {
				return nil, err
			}
			if ent == nil {
				continue
			}
			if _, test := q.contextAndTest(ctx, *ent); test {
				continue
			}
			out = append(out, ReachStep{ID: ent.ID, Label: ent.Label, Via: e.From, Depth: d, Loc: q.Loc(ent.Repo, ent.File, ent.Line)})
			next = append(next, e.To)
		}
		frontier = next
	}
	return out, nil
}

// ReachStep is one node a tour may visit after its entry point.
type ReachStep struct {
	ID    string `json:"id"`
	Label string `json:"label"`
	Via   string `json:"via"`
	Depth int    `json:"depth"`
	Loc   string `json:"loc,omitempty"`
}

// ExplainCoverage is the explanation coverage of the snapshot, per repo:
// areas, modules with a summary, entry points inside a tour (a tour count
// where a repo's entry points are only candidates), flows in the business
// view and stale explanations.
type ExplainCoverage struct {
	Repos   []RepoExplained `json:"repos"`
	Domains int             `json:"domains"`
	Flows   int             `json:"flows"`
	Total   int             `json:"explanations"`
	Stale   int             `json:"stale"`
}

// RepoExplained is one repo's explanation coverage.
type RepoExplained struct {
	Repo             string `json:"repo"`
	Areas            int    `json:"areas"`
	Contexts         int    `json:"contexts"`
	ContextsInArea   int    `json:"contexts_in_area"`
	Modules          int    `json:"modules"` // non-test
	ModulesSummary   int    `json:"modules_with_summary"`
	EntryPoints      int    `json:"entry_points"`
	EntryPointsTour  int    `json:"entry_points_in_tour"`
	Candidates       bool   `json:"candidates,omitempty"` // entry points are D28 candidates: count tours
	Tours            int    `json:"tours"`
	EntrySummaries   int    `json:"entry_points_with_summary"`
	StaleExplanation int    `json:"stale"`
}

// Explained computes ExplainCoverage.
func (q *Q) Explained(ctx context.Context) (*ExplainCoverage, error) {
	all, err := q.Explanations(ctx)
	if err != nil {
		return nil, err
	}
	repos, err := q.S.Repos(ctx, q.Snapshot)
	if err != nil {
		return nil, err
	}
	eps, err := q.EntryPoints(ctx)
	if err != nil {
		return nil, err
	}
	cov := &ExplainCoverage{Total: len(all)}
	byRepo := map[string]*RepoExplained{}
	for _, r := range repos {
		re := &RepoExplained{Repo: r.Name}
		byRepo[r.Name] = re
		q.S.DB.QueryRowContext(ctx, `SELECT count(*) FROM contexts WHERE snapshot_id = ? AND repo = ?`, q.Snapshot, r.Name).Scan(&re.Contexts)
		q.S.DB.QueryRowContext(ctx, `SELECT count(*) FROM modules m LEFT JOIN files fl ON fl.snapshot_id = m.snapshot_id AND fl.repo = m.repo AND fl.path = m.file
		  WHERE m.snapshot_id = ? AND m.repo = ? AND NOT `+TestCode("fl", "m.file"), q.Snapshot, r.Name).Scan(&re.Modules)
	}
	inTour := map[string]bool{}
	summarised := map[string]bool{}
	inArea := map[string]bool{}
	for _, e := range all {
		if e.Stale() {
			cov.Stale++
		}
		re := byRepo[store.RepoOfID(e.ID)]
		if re != nil && e.Stale() {
			re.StaleExplanation++
		}
		switch e.Kind {
		case "area":
			if re != nil {
				re.Areas++
			}
			for _, m := range e.Members {
				inArea[m] = true
			}
		case "summary":
			summarised[e.About] = true
		case "journey":
			if re != nil {
				re.Tours++
			}
			for _, c := range e.AllCites() {
				inTour[c] = true
			}
		case "domain":
			cov.Domains++
			cov.Flows += len(e.Steps)
		}
	}
	for ctxID := range inArea {
		var repo string
		q.S.DB.QueryRowContext(ctx, `SELECT repo FROM contexts WHERE snapshot_id = ? AND id = ?`, q.Snapshot, ctxID).Scan(&repo)
		if re := byRepo[repo]; re != nil {
			re.ContextsInArea++
		}
	}
	for id := range summarised {
		var repo string
		if q.S.DB.QueryRowContext(ctx, `SELECT m.repo FROM modules m LEFT JOIN files fl ON fl.snapshot_id = m.snapshot_id AND fl.repo = m.repo AND fl.path = m.file
		  WHERE m.snapshot_id = ? AND m.id = ? AND NOT `+TestCode("fl", "m.file"), q.Snapshot, id).Scan(&repo) == nil {
			if re := byRepo[repo]; re != nil {
				re.ModulesSummary++
			}
		}
	}
	for _, ep := range eps {
		re := byRepo[ep.Repo]
		if re == nil {
			continue
		}
		re.EntryPoints++
		re.Candidates = ep.Candidate
		if inTour[ep.ID] {
			re.EntryPointsTour++
		}
		if summarised[ep.ID] {
			re.EntrySummaries++
		}
	}
	names := make([]string, 0, len(byRepo))
	for n := range byRepo {
		names = append(names, n)
	}
	sort.Strings(names)
	for _, n := range names {
		cov.Repos = append(cov.Repos, *byRepo[n])
	}
	return cov, nil
}

// repoOf is the repo an explanation's subject lives in: the second part
// of an area or domain id, else the entity's repo.
func (q *Q) repoOf(ctx context.Context, about string) string {
	for _, p := range []string{store.AreaPrefix, store.DomainPrefix} {
		if rest, ok := strings.CutPrefix(about, p); ok {
			repo, _, _ := strings.Cut(rest, ":")
			return repo
		}
	}
	if fn, ev, ok := strings.Cut(about, "|"); ok && ev != "" {
		about = fn
	}
	if e, err := q.get(ctx, about); err == nil && e != nil {
		if e.Repo != "" {
			return e.Repo
		}
	}
	return ""
}

// RepoOf is repoOf for other packages.
func (q *Q) RepoOf(ctx context.Context, about string) string { return q.repoOf(ctx, about) }

// explainedLines adds status's explanation coverage.
func (q *Q) explainedLines(ctx context.Context, d *output.Doc) {
	cov, err := q.Explained(ctx)
	if err != nil || len(cov.Repos) == 0 {
		return
	}
	d.L("explained: %d explanations · %d stale · business view %d domains, %d flows", cov.Total, cov.Stale, cov.Domains, cov.Flows)
	for _, r := range cov.Repos {
		if r.Modules == 0 && r.EntryPoints == 0 {
			continue
		}
		tours := fmt.Sprintf("entry points in a tour %d/%d (%s)", r.EntryPointsTour, r.EntryPoints, pct(r.EntryPointsTour, r.EntryPoints))
		if r.Candidates || r.EntryPoints == 0 {
			tours = fmt.Sprintf("tours %d (no routes or event handlers)", r.Tours)
		}
		d.L("  %-26s areas %d (%d/%d contexts) · modules with a summary %d/%d (%s) · %s · stale %d",
			r.Repo, r.Areas, r.ContextsInArea, r.Contexts, r.ModulesSummary, r.Modules, pct(r.ModulesSummary, r.Modules), tours, r.StaleExplanation)
	}
}
