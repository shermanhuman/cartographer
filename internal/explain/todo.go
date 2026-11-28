package explain

import (
	"context"
	"fmt"
	"sort"
	"strings"

	"github.com/shermanhuman/cartographer/internal/bundle"
	"github.com/shermanhuman/cartographer/internal/query"
)

// TodoOptions narrows a todo.
type TodoOptions struct {
	// Kinds to list: summary (modules and entry points), entry (entry
	// point summaries only), area, tour, domain. Empty lists all, in the
	// order areas, entry points, tours, business view, modules.
	Kinds []string
	Batch int // items per batch, default 20
	// Anchor is the repo a project's business view lives in (the
	// project's anchor); "" uses the first repo.
	Anchor string
}

// Todo is what `explain todo` prints: batches of what has no explanation
// or a stale one, each with the commit its repo was mapped at and the
// fingerprint of every entity in it, which `explain add` stamps.
type Todo struct {
	Workspace string  `json:"workspace"`
	Snapshot  string  `json:"snapshot"`
	Batches   []Batch `json:"batches"`
	// ContextsInNoArea are contexts no area lists (PR3-5): an area set
	// is incomplete until they are added to one.
	ContextsInNoArea []string `json:"contexts_in_no_area"`
	Counts           Counts   `json:"counts"`
}

// Counts sums a todo by reason.
type Counts struct {
	Items   int `json:"items"`
	Missing int `json:"missing"`
	Stale   int `json:"stale"`
}

// Batch is a group of items of one kind in one repo.
type Batch struct {
	Kind         string            `json:"kind"`
	Repo         string            `json:"repo"`
	Commit       string            `json:"commit"`
	Workspace    string            `json:"workspace"`
	Snapshot     string            `json:"snapshot"`
	Items        []Item            `json:"items"`
	Fingerprints map[string]string `json:"fingerprints"`
}

// Item is one explanation to write.
type Item struct {
	Kind    string         `json:"kind"`
	About   string         `json:"about"`
	ID      string         `json:"id"`
	Reason  string         `json:"reason"` // missing, stale
	Changes []string       `json:"changes,omitempty"`
	Facts   map[string]any `json:"facts"`
	ids     []string       // entities whose fingerprints the batch carries
}

// maxEntryPoints caps the entry points one tour or business-view item
// lists; the rest are counted.
const maxEntryPoints = 60

func wants(kinds []string, k string) bool {
	if len(kinds) == 0 {
		return true
	}
	for _, x := range kinds {
		if x == k || (x == KindSummary && k == "entry") {
			return true
		}
	}
	return false
}

// Todo lists what needs writing in the snapshot q reads, counting the
// explanations in the worktrees as written.
func TodoList(ctx context.Context, q *query.Q, worktrees []Worktree, o TodoOptions) (*Todo, error) {
	for _, k := range o.Kinds {
		switch k {
		case KindSummary, "entry", KindArea, KindTour, KindDomain:
		default:
			return nil, fmt.Errorf("explain todo: unknown kind %q (summary, entry, area, tour, domain)", k)
		}
	}
	if o.Batch <= 0 {
		o.Batch = 20
	}
	st, err := load(ctx, q, worktrees)
	if err != nil {
		return nil, err
	}
	ws, err := q.S.Workspace(ctx, q.Snapshot)
	if err != nil {
		return nil, err
	}
	repos, err := q.S.Repos(ctx, q.Snapshot)
	if err != nil {
		return nil, err
	}
	commit := map[string]string{}
	for _, r := range repos {
		commit[r.Name] = r.Revision
	}
	t := &Todo{Workspace: ws, Snapshot: q.Snapshot, Batches: []Batch{}, ContextsInNoArea: []string{}}

	// What exists, and whether it is fresh.
	stale := map[string][]string{} // id -> reasons
	exists := map[string]bundle.Annotation{}
	for _, a := range st.list() {
		s, err := st.status(ctx, a)
		if err != nil {
			return nil, err
		}
		exists[a.ID] = a
		if len(s.Reasons) > 0 {
			stale[a.ID] = s.Reasons
		}
	}
	var items []Item
	add := func(it Item) {
		if r, ok := stale[it.ID]; ok && it.Reason == "" {
			it.Reason, it.Changes = "stale", r
		}
		if it.Reason == "" {
			if _, ok := exists[it.ID]; ok {
				return // written and fresh
			}
			it.Reason = "missing"
		}
		items = append(items, it)
	}

	contexts, err := contextsByRepo(ctx, q)
	if err != nil {
		return nil, err
	}
	inArea := map[string]bool{}
	for _, a := range exists {
		if a.Kind == KindArea {
			for _, m := range a.Members {
				inArea[m] = true
			}
		}
	}
	for _, r := range repos {
		for _, c := range contexts[r.Name] {
			if !inArea[c.ID] {
				t.ContextsInNoArea = append(t.ContextsInNoArea, c.ID)
			}
		}
	}
	eps, err := q.EntryPoints(ctx)
	if err != nil {
		return nil, err
	}

	if wants(o.Kinds, KindArea) {
		for _, r := range repos {
			var none []string
			for _, c := range contexts[r.Name] {
				if !inArea[c.ID] {
					none = append(none, c.ID)
				}
			}
			if len(none) > 0 {
				it := Item{Kind: KindArea, About: "area:" + r.Name + ":*", ID: "", Reason: "contexts in no area", Facts: areaFacts(r.Name, contexts[r.Name], none, exists)}
				for _, c := range contexts[r.Name] {
					it.ids = append(it.ids, c.ID)
				}
				items = append(items, it)
			}
			for _, a := range sortedAnns(exists) {
				if a.Kind == KindArea && q.RepoOf(ctx, a.About) == r.Name {
					if _, ok := stale[a.ID]; ok {
						add(Item{Kind: KindArea, About: a.About, ID: a.ID, Facts: map[string]any{"title": a.Title, "members": a.Members, "contexts": contextFacts(contexts[r.Name], a.Members)}, ids: append([]string{a.About}, a.Members...)})
					}
				}
			}
		}
	}
	if wants(o.Kinds, "entry") {
		for _, ep := range eps {
			if ep.Candidate {
				continue // candidates start tours; they aren't entry points to summarise
			}
			it := Item{Kind: KindSummary, About: ep.ID, ID: ID(KindSummary, ep.ID), Facts: map[string]any{"entry_point": ep.Label, "repo": ep.Repo}}
			it.ids = []string{ep.ID}
			if reach, err := q.Reach(ctx, ep.ID, 8); err == nil && len(reach) > 0 {
				it.Facts["reaches"] = reach
			}
			add(it)
		}
	}
	if wants(o.Kinds, KindTour) {
		tours := map[string]int{}
		for _, a := range exists {
			if a.Kind == kindJourney && a.Draft {
				tours[q.RepoOf(ctx, a.About)]++
				if _, ok := stale[a.ID]; ok {
					reach, _ := q.Reach(ctx, a.About, 12)
					it := Item{Kind: KindTour, About: a.About, ID: a.ID, Facts: map[string]any{"title": a.Title, "reach": reach}}
					it.ids = append([]string{a.About}, reachIDs(reach)...)
					add(it)
				}
			}
		}
		byRepo := map[string][]query.EntryPoint{}
		for _, ep := range eps {
			byRepo[ep.Repo] = append(byRepo[ep.Repo], ep)
		}
		for _, r := range repos {
			list := byRepo[r.Name]
			if len(list) == 0 || tours[r.Name] > 0 {
				continue
			}
			it := Item{Kind: KindTour, About: r.Name, ID: "", Reason: "no tours", Facts: map[string]any{}}
			var starts []map[string]any
			for i, ep := range list {
				if i == maxEntryPoints {
					it.Facts["more_entry_points"] = len(list) - maxEntryPoints
					break
				}
				reach, err := q.Reach(ctx, ep.ID, 12)
				if err != nil {
					return nil, err
				}
				starts = append(starts, map[string]any{"id": ep.ID, "label": ep.Label, "candidate": ep.Candidate, "reach": reach})
				it.ids = append(it.ids, ep.ID)
				it.ids = append(it.ids, reachIDs(reach)...)
			}
			it.Facts["entry_points"] = starts
			items = append(items, it)
		}
	}
	if wants(o.Kinds, KindDomain) {
		anchor := o.Anchor
		if anchor == "" && len(repos) > 0 {
			anchor = repos[0].Name
		}
		domains := 0
		for _, a := range sortedAnns(exists) {
			if a.Kind == KindDomain {
				domains++
				if _, ok := stale[a.ID]; ok {
					add(Item{Kind: KindDomain, About: a.About, ID: a.ID, Facts: map[string]any{"title": a.Title, "flows": a.Steps}, ids: a.AllCites()})
				}
			}
		}
		if domains == 0 && anchor != "" {
			it := Item{Kind: KindDomain, About: "domain:" + anchor + ":*", Reason: "no business view", Facts: map[string]any{"anchor": anchor}}
			var areas []map[string]any
			for _, a := range sortedAnns(exists) {
				if a.Kind == KindArea {
					areas = append(areas, map[string]any{"id": a.About, "title": a.Title, "summary": a.Summary})
				}
			}
			it.Facts["areas"] = areas
			var starts []map[string]any
			for i, ep := range eps {
				if i == maxEntryPoints {
					it.Facts["more_entry_points"] = len(eps) - maxEntryPoints
					break
				}
				e := map[string]any{"id": ep.ID, "label": ep.Label, "repo": ep.Repo}
				if s, ok := exists[ID(KindSummary, ep.ID)]; ok {
					e["summary"] = s.Summary
				}
				starts = append(starts, e)
				it.ids = append(it.ids, ep.ID)
			}
			it.Facts["entry_points"] = starts
			items = append(items, it)
		}
	}
	if wants(o.Kinds, KindSummary) && !onlyEntry(o.Kinds) {
		mods, err := modulesOf(ctx, q)
		if err != nil {
			return nil, err
		}
		for _, m := range mods {
			it := Item{Kind: KindSummary, About: m.ID, ID: ID(KindSummary, m.ID), Facts: map[string]any{"module": m.Name, "file": m.File, "context": m.Context, "functions": m.Functions}}
			if m.Test {
				it.Facts["test"] = true
			}
			it.ids = append([]string{m.ID}, m.Functions...)
			add(it)
		}
	}

	// Batches: one kind in one repo each, at most o.Batch items.
	type key struct{ kind, repo string }
	var order []key
	groups := map[key][]Item{}
	for _, it := range items {
		repo := q.RepoOf(ctx, it.About)
		if repo == "" {
			repo, _, _ = strings.Cut(strings.TrimPrefix(strings.TrimPrefix(it.About, "area:"), "domain:"), ":")
		}
		k := key{it.Kind, repo}
		if _, ok := groups[k]; !ok {
			order = append(order, k)
		}
		groups[k] = append(groups[k], it)
		t.Counts.Items++
		if it.Reason == "stale" {
			t.Counts.Stale++
		} else {
			t.Counts.Missing++
		}
	}
	for _, k := range order {
		list := groups[k]
		for i := 0; i < len(list); i += o.Batch {
			chunk := list[i:min(i+o.Batch, len(list))]
			b := Batch{Kind: k.kind, Repo: k.repo, Commit: commit[k.repo], Workspace: ws, Snapshot: q.Snapshot, Items: chunk, Fingerprints: map[string]string{}}
			for _, it := range chunk {
				for _, id := range append([]string{it.About}, it.ids...) {
					if fp, ok, err := st.prints.Get(ctx, id); err != nil {
						return nil, err
					} else if ok {
						b.Fingerprints[id] = fp
					}
				}
			}
			t.Batches = append(t.Batches, b)
		}
	}
	return t, nil
}

func onlyEntry(kinds []string) bool {
	for _, k := range kinds {
		if k == KindSummary {
			return false
		}
	}
	for _, k := range kinds {
		if k == "entry" {
			return true
		}
	}
	return false
}

func sortedAnns(m map[string]bundle.Annotation) []bundle.Annotation {
	out := make([]bundle.Annotation, 0, len(m))
	for _, a := range m {
		out = append(out, a)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].ID < out[j].ID })
	return out
}

func reachIDs(r []query.ReachStep) []string {
	out := make([]string, len(r))
	for i, s := range r {
		out[i] = s.ID
	}
	return out
}

type ctxRow struct {
	ID, Name string
	Modules  []string
	Test     bool // every module in it is test code
}

func contextsByRepo(ctx context.Context, q *query.Q) (map[string][]ctxRow, error) {
	rows, err := q.S.DB.QueryContext(ctx, `SELECT c.id, c.repo, c.name, m.name, coalesce(fl.category, '') = 'test' OR m.file GLOB 'test/*' OR m.file GLOB 'tests/*'
	  FROM contexts c LEFT JOIN modules m ON m.snapshot_id = c.snapshot_id AND m.context = c.id
	  LEFT JOIN files fl ON fl.snapshot_id = m.snapshot_id AND fl.repo = m.repo AND fl.path = m.file
	  WHERE c.snapshot_id = ? ORDER BY c.repo, c.id, m.name`, q.Snapshot)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string][]ctxRow{}
	for rows.Next() {
		var id, repo, name string
		var mod *string
		var test *bool
		if err := rows.Scan(&id, &repo, &name, &mod, &test); err != nil {
			return nil, err
		}
		list := out[repo]
		if len(list) == 0 || list[len(list)-1].ID != id {
			list = append(list, ctxRow{ID: id, Name: name, Test: true})
		}
		c := &list[len(list)-1]
		if mod != nil {
			c.Modules = append(c.Modules, *mod)
			c.Test = c.Test && test != nil && *test
		}
		out[repo] = list
	}
	return out, rows.Err()
}

func contextFacts(all []ctxRow, only []string) []map[string]any {
	want := map[string]bool{}
	for _, id := range only {
		want[id] = true
	}
	var out []map[string]any
	for _, c := range all {
		if len(only) > 0 && !want[c.ID] {
			continue
		}
		mods := c.Modules
		if len(mods) > 8 {
			mods = mods[:8]
		}
		e := map[string]any{"id": c.ID, "modules": len(c.Modules), "examples": mods}
		if c.Test && len(c.Modules) > 0 {
			e["test"] = true
		}
		out = append(out, e)
	}
	return out
}

func areaFacts(repo string, all []ctxRow, none []string, exists map[string]bundle.Annotation) map[string]any {
	var areas []map[string]any
	for _, a := range sortedAnns(exists) {
		if a.Kind == KindArea && strings.HasPrefix(a.About, "area:"+repo+":") {
			areas = append(areas, map[string]any{"id": a.About, "title": a.Title, "members": a.Members})
		}
	}
	return map[string]any{
		"repo":           repo,
		"contexts":       contextFacts(all, nil),
		"in_no_area":     none,
		"existing_areas": areas,
		"rule":           "every context of the repo in exactly one area; test code in its own area; id area:" + repo + ":<slug>",
	}
}

type modRow struct {
	ID, Name, File, Context string
	Test                    bool
	Functions               []string
}

func modulesOf(ctx context.Context, q *query.Q) ([]modRow, error) {
	rows, err := q.S.DB.QueryContext(ctx, `SELECT m.id, m.name, m.file, m.context, coalesce(fl.category, '') = 'test' OR m.file GLOB 'test/*' OR m.file GLOB 'tests/*',
	    coalesce((SELECT group_concat(f.id, char(10)) FROM (SELECT id FROM functions f WHERE f.snapshot_id = m.snapshot_id AND f.module = m.id ORDER BY line, id) f), '')
	  FROM modules m LEFT JOIN files fl ON fl.snapshot_id = m.snapshot_id AND fl.repo = m.repo AND fl.path = m.file
	  WHERE m.snapshot_id = ? ORDER BY 5, m.repo, m.id`, q.Snapshot)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []modRow
	for rows.Next() {
		var m modRow
		var fns string
		if err := rows.Scan(&m.ID, &m.Name, &m.File, &m.Context, &m.Test, &fns); err != nil {
			return nil, err
		}
		if fns != "" {
			m.Functions = strings.Split(fns, "\n")
		}
		out = append(out, m)
	}
	return out, rows.Err()
}
