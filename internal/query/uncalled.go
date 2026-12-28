package query

import (
	"context"
	"fmt"
	"go/token"
	"slices"
	"strings"

	"github.com/shermanhuman/cartographer/internal/output"
)

// The groups Uncalled sorts functions into, surest first. The first four
// are listed unless Kinds names others; the last two are only counted.
const (
	groupDead        = "dead"         // nobody calls it
	groupCheck       = "check"        // only a possible call at runtime, and perhaps tests
	groupTestOnly    = "test-only"    // only tests call it
	groupIsland      = "island"       // only unused or test-only code calls it
	groupSameModule  = "same-module"  // only its own module calls it
	groupSameContext = "same-context" // only its own context calls it
)

var uncalledGroups = []struct{ name, title string }{
	{groupDead, "nobody calls it"}, {groupCheck, "check first"}, {groupTestOnly, "only tests"},
	{groupIsland, "only unused code"}, {groupSameModule, "only its own module"}, {groupSameContext, "only its own context"},
}

// outsideKinds are the edges by which something outside the code calls a
// function: a framework, the router, a person or a script.
var outsideKinds = []string{"callback", "entry", "route"}

// UncalledOptions narrows Uncalled.
type UncalledOptions struct {
	Repo, Context string
	Kinds         []string // groups to list; none: the first four
	Limit, Offset int
}

// judged is one function of the snapshot, as Uncalled sees it.
type judged struct {
	Entity
	module, moduleName, context string
	public, test                bool // public: listed when nothing calls it
	unexported                  bool // Go: already as private as it can be
	root                        bool // reached without a call in the code
}

// callers is who calls one function.
type callers struct {
	outside, tests, own, context, others bool
	possible                             string // where a runtime call may be
}

// code reports a caller in the code that isn't a test.
func (c *callers) code() bool { return c.own || c.context || c.others }

// Uncalled lists the public Elixir functions and the Go functions without a
// real caller, by group, and counts those in the groups named (dead when
// none is). A map whose build didn't record every kind of caller is refused:
// on it, most callbacks would look unused.
func (q *Q) Uncalled(ctx context.Context, o UncalledOptions) (*output.Doc, int, error) {
	m, err := q.S.Manifest(ctx, q.Snapshot)
	if err != nil {
		return nil, 0, err
	}
	if !m.Callers {
		by := m.Tools["cartographer"]
		if by == "" {
			by = "an older version"
		}
		return nil, 0, fmt.Errorf("uncalled: this map was built by cartographer %s, which didn't record every caller: run `cartographer refresh`", by)
	}
	var names []string
	for _, g := range uncalledGroups {
		names = append(names, g.name)
	}
	for _, k := range o.Kinds {
		if !slices.Contains(names, k) {
			return nil, 0, fmt.Errorf("uncalled: no group %q (want %s)", k, strings.Join(names, ", "))
		}
	}
	var repos []string
	for _, r := range m.Repos {
		repos = append(repos, r.Name)
	}
	if o.Repo != "" && !slices.Contains(repos, o.Repo) {
		return nil, 0, fmt.Errorf("uncalled: no repository %q in this map (it has %s)", o.Repo, strings.Join(repos, ", "))
	}

	fns, skipped, err := q.judgedFunctions(ctx, o)
	if err != nil {
		return nil, 0, err
	}
	// A mistyped name isn't "nothing unused": a --max check would pass.
	if o.Context != "" && !slices.ContainsFunc(fns, o.match) {
		return nil, 0, fmt.Errorf("uncalled: no context or module %q with functions in this map (`cartographer find` shows its names)", o.Context)
	}
	by, next, err := q.whoCalls(ctx, fns)
	if err != nil {
		return nil, 0, err
	}
	reached := reach(fns, by, next)

	groups := map[string][]*judged{}
	for _, f := range fns {
		if g := group(by[f.ID], reached[f.ID]); f.public && g != "" && !(f.unexported && (g == groupSameModule || g == groupSameContext)) && o.match(f) {
			groups[g] = append(groups[g], f)
		}
	}
	return q.uncalledDoc(ctx, o, groups, by, skipped)
}

func (o UncalledOptions) match(f *judged) bool {
	return (o.Repo == "" || f.Repo == o.Repo) &&
		(o.Context == "" || f.context == "ctx:"+f.Repo+":"+o.Context || f.moduleName == o.Context || strings.HasPrefix(f.moduleName, o.Context+"."))
}

// group is the function's group, or "" for one with a real caller.
func group(c *callers, reached bool) string {
	switch {
	case c == nil:
		return groupDead
	case c.outside:
		return ""
	case c.code() && !reached:
		return groupIsland
	case c.others:
		return ""
	case c.context:
		return groupSameContext
	case c.own:
		return groupSameModule
	case c.possible != "":
		return groupCheck
	}
	return groupTestOnly
}

// judgedFunctions loads every function, and counts by language the ones in
// o's scope that aren't judged.
func (q *Q) judgedFunctions(ctx context.Context, o UncalledOptions) ([]*judged, map[string]int, error) {
	rows, err := q.S.DB.QueryContext(ctx, `
	  SELECT f.id, f.repo, f.file, f.line, f.name, f.kind, coalesce(f.module, ''), coalesce(m.name, ''), coalesce(m.context, ''),
	         coalesce(m.language, ''), coalesce(fl.category, ''), f.test OR `+TestCode("fl", "f.file")+`
	    FROM functions f
	    LEFT JOIN modules m ON m.snapshot_id = f.snapshot_id AND m.id = f.module
	    LEFT JOIN files fl ON fl.snapshot_id = f.snapshot_id AND fl.repo = f.repo AND fl.path = f.file
	   WHERE f.snapshot_id = ? ORDER BY f.id`, q.Snapshot)
	if err != nil {
		return nil, nil, err
	}
	defer rows.Close()
	var out []*judged
	skipped := map[string]int{}
	for rows.Next() {
		f := &judged{Entity: Entity{Kind: "function"}}
		var name, kind, lang, category string
		if err := rows.Scan(&f.ID, &f.Repo, &f.File, &f.Line, &name, &kind, &f.module, &f.moduleName, &f.context, &lang, &category, &f.test); err != nil {
			return nil, nil, err
		}
		app := !f.test && (category == "" || category == "source")
		private := false
		switch lang {
		case "elixir":
			private = kind == "defp" || kind == "defmacrop" || kind == "defguardp"
			f.public = app && !private && kind != "top"
		case "go":
			f.public = app && kind == "function" && name != "main" && name != "init"
			f.unexported = !token.IsExported(name)
		}
		f.root = !f.public && !private && !f.test
		// Go's methods may be there for an interface; other languages have no
		// record of their exports.
		if app && f.root && kind != "top" && name != "main" && name != "init" && o.match(f) {
			if lang == "go" {
				lang = "Go methods"
			}
			skipped[lang]++
		}
		out = append(out, f)
	}
	return out, skipped, rows.Err()
}

// whoCalls gathers each function's callers, and the calls the other way.
func (q *Q) whoCalls(ctx context.Context, fns []*judged) (map[string]*callers, map[string][]string, error) {
	byID := make(map[string]*judged, len(fns))
	for _, f := range fns {
		byID[f.ID] = f
	}
	rows, err := q.S.DB.QueryContext(ctx, `
	  SELECT from_id, to_id, kind, repo, file, min(line) FROM edges
	   WHERE snapshot_id = ? AND from_id != to_id GROUP BY 1, 2, 3, 4, 5`, q.Snapshot)
	if err != nil {
		return nil, nil, err
	}
	defer rows.Close()
	by, next := map[string]*callers{}, map[string][]string{}
	for rows.Next() {
		var from, to, kind, repo, file string
		var line int
		if err := rows.Scan(&from, &to, &kind, &repo, &file, &line); err != nil {
			return nil, nil, err
		}
		next[from] = append(next[from], to)
		f, caller := byID[to], byID[from]
		if f == nil {
			continue // a route
		}
		c := by[to]
		if c == nil {
			c = &callers{}
			by[to] = c
		}
		switch {
		case slices.Contains(outsideKinds, kind):
			c.outside = true
		case kind == "possible":
			c.possible = q.Loc(repo, file, line)
		case caller != nil && caller.test:
			c.tests = true
		case caller != nil && caller.module == f.module:
			c.own = true
		case caller != nil && caller.context == f.context:
			c.context = true
		default:
			c.others = true
		}
	}
	return by, next, rows.Err()
}

// reach follows every call from what runs without one: roots, what is
// called from outside the code, and what a runtime call may reach.
func reach(fns []*judged, by map[string]*callers, next map[string][]string) map[string]bool {
	reached := map[string]bool{}
	var todo []string
	add := func(id string) {
		if !reached[id] {
			reached[id] = true
			todo = append(todo, id)
		}
	}
	for _, f := range fns {
		if c := by[f.ID]; f.root || c != nil && (c.outside || c.possible != "") {
			add(f.ID)
		}
	}
	for len(todo) > 0 {
		id := todo[len(todo)-1]
		todo = todo[:len(todo)-1]
		for _, to := range next[id] {
			add(to)
		}
	}
	return reached
}

func (q *Q) uncalledDoc(ctx context.Context, o UncalledOptions, groups map[string][]*judged, by map[string]*callers, skipped map[string]int) (*output.Doc, int, error) {
	d := &output.Doc{}
	var counts, unjudged []string
	for _, g := range uncalledGroups {
		counts = append(counts, fmt.Sprintf("%d %s", len(groups[g.name]), g.title))
	}
	in := strings.Trim(o.Repo+" "+o.Context, " ")
	if in == "" {
		in = "every repository"
	}
	d.H("uncalled in %s: %s", in, strings.Join(counts, " · "))
	for lang, n := range skipped {
		unjudged = append(unjudged, fmt.Sprintf("%s %d", lang, n))
	}
	slices.Sort(unjudged)
	var dynamic int
	if err := q.S.DB.QueryRowContext(ctx, `SELECT count(*) FROM calls WHERE snapshot_id = ?1 AND kind = 'dynamic' AND (?2 = '' OR repo = ?2)`, q.Snapshot, o.Repo).Scan(&dynamic); err != nil {
		return nil, 0, err
	}
	if len(unjudged) == 0 {
		unjudged = []string{"nothing"}
	}
	d.H("not judged: %s · %d Elixir calls go to a name known only at runtime", strings.Join(unjudged, ", "), dynamic)

	listed, count := o.Kinds, 0
	if len(listed) == 0 {
		listed = []string{groupDead, groupCheck, groupTestOnly, groupIsland}
		count = len(groups[groupDead])
	}
	for _, k := range o.Kinds {
		count += len(groups[k])
	}
	type row struct {
		group, title string
		f            *judged
	}
	var rows []row
	for _, g := range uncalledGroups {
		if slices.Contains(listed, g.name) {
			for _, f := range groups[g.name] {
				rows = append(rows, row{g.name, g.title, f})
			}
		}
	}
	lo, hi := window(len(rows), o.Limit, o.Offset)
	last := ""
	for _, r := range rows[lo:hi] {
		if r.group != last {
			d.L("%s", r.title)
			last = r.group
		}
		line := fmt.Sprintf("  FN %s  %s", r.f.ID, q.Loc(r.f.Repo, r.f.File, r.f.Line))
		if c := by[r.f.ID]; c != nil {
			if c.possible != "" {
				line += "  may be called at " + c.possible
			}
			if c.tests && r.group != groupTestOnly {
				line += "  (tests call it)"
			}
		}
		d.L("%s", line)
	}
	more(d, len(rows), hi)
	return d, count, nil
}
