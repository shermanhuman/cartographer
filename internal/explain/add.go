package explain

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"regexp"
	"sort"
	"strings"
	"time"

	"github.com/shermanhuman/cartographer/internal/bundle"
	"github.com/shermanhuman/cartographer/internal/query"
	"github.com/shermanhuman/cartographer/internal/store"
)

// Input is the file `explain add` reads: the batch (or the whole todo) the
// writer was given, with the explanations it wrote. The fingerprints are
// the batch's own, so prose is never stamped against code it wasn't
// written from (D24), even when that snapshot is gone.
type Input struct {
	Workspace    string            `json:"workspace"`
	Snapshot     string            `json:"snapshot"`
	Model        string            `json:"model,omitempty"`
	Fingerprints map[string]string `json:"fingerprints"`
	Batches      []Batch           `json:"batches,omitempty"` // a whole todo
	Annotations  []json.RawMessage `json:"annotations"`
}

// ReadInput reads an add file.
func ReadInput(path string) (*Input, error) {
	raw, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	var in Input
	if err := json.Unmarshal(raw, &in); err != nil {
		return nil, fmt.Errorf("explain add: %s: %w", path, err)
	}
	if in.Fingerprints == nil {
		in.Fingerprints = map[string]string{}
	}
	for _, b := range in.Batches {
		for k, v := range b.Fingerprints {
			in.Fingerprints[k] = v
		}
		if in.Snapshot == "" {
			in.Snapshot = b.Snapshot
		}
		if in.Workspace == "" {
			in.Workspace = b.Workspace
		}
	}
	if len(in.Annotations) == 0 {
		return nil, errNoItems
	}
	return &in, nil
}

// Result is what add stored and refused.
type Result struct {
	Stored  []Stored  `json:"stored"`
	Refused []Refusal `json:"refused"`
}

// Stored is one explanation written to the worktree.
type Stored struct {
	ID   string `json:"id"`
	Kind string `json:"kind"`
	File string `json:"file"`
}

// Refusal is one explanation add refused, and why.
type Refusal struct {
	ID     string `json:"id"`
	Reason string `json:"reason"`
}

// AddOptions are add's inputs beyond the file.
type AddOptions struct {
	Anchor string    // the repo the project's overview lives in ("" uses the first)
	Model  string    // generated.model when the file doesn't say
	Now    time.Time // generated.at (UTC date); zero is now
}

var slug = regexp.MustCompile(`^[a-z0-9][a-z0-9._-]*$`)

// candidate is one explanation being added.
type candidate struct {
	a    bundle.Annotation
	raw  map[string]any
	repo string
}

// Add checks every explanation in the input against the snapshot q reads
// (every cite must resolve; tours follow the call graph; a domain's flows
// have steps and its steps cite code; an area set covers each context of
// the repo once), stamps it with the input's fingerprints and writes it to
// the worktree, one file per item.
//
// others are the other repos' worktrees (todo's --from): their unmerged
// explanations count as existing, so add sees the set todo showed (R2-M1).
func Add(ctx context.Context, q *query.Q, in *Input, w Worktree, o AddOptions, others ...Worktree) (*Result, error) {
	wts := []Worktree{w}
	for _, x := range others {
		if x.Dir != w.Dir {
			wts = append(wts, x)
		}
	}
	st, err := load(ctx, q, wts)
	if err != nil {
		return nil, err
	}
	res := &Result{Stored: []Stored{}, Refused: []Refusal{}}
	ws, err := q.S.Workspace(ctx, q.Snapshot)
	if err != nil {
		return nil, err
	}
	if o.Anchor == "" {
		if repos, err := q.S.Repos(ctx, q.Snapshot); err == nil && len(repos) > 0 {
			o.Anchor = repos[0].Name
		}
	}
	refuse := func(id, format string, args ...any) {
		res.Refused = append(res.Refused, Refusal{id, fmt.Sprintf(format, args...)})
	}
	var cands []candidate
	for i, raw := range in.Annotations {
		var c candidate
		if err := json.Unmarshal(raw, &c.a); err != nil {
			refuse(fmt.Sprintf("#%d", i+1), "not an annotation: %v", err)
			continue
		}
		if err := json.Unmarshal(raw, &c.raw); err != nil {
			refuse(fmt.Sprintf("#%d", i+1), "not an annotation: %v", err)
			continue
		}
		a := &c.a
		if a.Kind == kindJourney {
			a.Kind = KindTour
		}
		name := a.ID
		if name == "" {
			name = fmt.Sprintf("#%d (%s %s)", i+1, a.Kind, a.About)
		}
		switch a.Kind {
		case KindSummary, KindArea, KindTour, KindDomain, KindOverview:
		default:
			refuse(name, "kind %q: want summary, area, tour, domain or overview", a.Kind)
			continue
		}
		if a.About == "" {
			refuse(name, "no about: name the one entity, area, domain or project it explains")
			continue
		}
		if empty := emptyCites(*a); empty != "" {
			refuse(name, "%s", empty)
			continue
		}
		id := ID(a.Kind, a.About)
		if a.Kind == KindOverview {
			if a.About != store.ProjectPrefix+ws {
				refuse(name, "an overview's about is %s%s, got %q", store.ProjectPrefix, ws, a.About)
				continue
			}
			id = OverviewID(o.Anchor)
		}
		if a.ID != "" && a.ID != id {
			refuse(name, "id %q: a %s about %s has id %q", a.ID, a.Kind, a.About, id)
			continue
		}
		a.ID = id
		c.repo = q.RepoOf(ctx, a.About)
		if a.Kind == KindOverview {
			c.repo = o.Anchor
		}
		if a.Kind == KindArea || a.Kind == KindDomain {
			prefix := map[string]string{KindArea: store.AreaPrefix, KindDomain: store.DomainPrefix}[a.Kind]
			parts := strings.SplitN(strings.TrimPrefix(a.About, prefix), ":", 2)
			if !strings.HasPrefix(a.About, prefix) || len(parts) != 2 || !slug.MatchString(parts[1]) {
				refuse(id, "a %s's about is %s<repo>:<slug> (lower-case slug), got %q", a.Kind, prefix, a.About)
				continue
			}
			c.repo = parts[0]
		}
		if c.repo != w.Repo {
			where := c.repo
			if where == "" {
				where = "no repo of the map"
			}
			refuse(id, "%s belongs in %s, not the %s worktree", a.About, where, w.Repo)
			continue
		}
		if strings.TrimSpace(a.Summary) == "" && a.Kind != KindTour {
			refuse(id, "no summary: write the one-line summary")
			continue
		}
		cands = append(cands, c)
	}

	// One final set of accepted areas comes first (A2-1): an area is kept
	// only if its own checks pass against the existing areas plus the
	// other kept ones, and the repo's area set they leave is whole. Every
	// other item is then checked, and every item stamped, against that one
	// set, so nothing can cite an area that isn't stored.
	accepted := map[string]bool{}
	for _, c := range cands {
		if c.a.Kind == KindArea {
			accepted[c.a.ID] = true
		}
	}
	areaPrints := func() *store.Prints {
		areas := store.AreasOf(st.list())
		for _, c := range cands {
			if c.a.Kind == KindArea && accepted[c.a.ID] {
				areas[c.a.About] = c.a.Members
			}
		}
		return &store.Prints{Q: q.S.DB, Snapshot: q.Snapshot, Areas: areas}
	}
	areaRefusal := map[string]string{}
	for changed := true; changed; {
		changed = false
		prints := areaPrints()
		var kept []candidate
		for _, c := range cands {
			if c.a.Kind != KindArea || !accepted[c.a.ID] {
				continue
			}
			reason, _, err := checkItem(ctx, q, prints, in, c.a)
			if err != nil {
				return nil, err
			}
			if reason != "" {
				accepted[c.a.ID], areaRefusal[c.a.ID], changed = false, reason, true
				continue
			}
			kept = append(kept, c)
		}
		if changed {
			continue
		}
		areaOK, err := checkAreas(ctx, q, st, kept, w.Repo)
		if err != nil {
			return nil, err
		}
		for id, reason := range areaOK {
			if reason != "" {
				accepted[id], areaRefusal[id], changed = false, reason, true
			}
		}
	}
	prints := areaPrints()
	var keep []candidate
	stamps := map[string]map[string]string{}
	for _, c := range cands {
		a := c.a
		if reason, ok := areaRefusal[a.ID]; ok {
			res.Refused = append(res.Refused, Refusal{a.ID, reason})
			continue
		}
		reason, stamp, err := checkItem(ctx, q, prints, in, a)
		if err != nil {
			return nil, err
		}
		if reason != "" {
			res.Refused = append(res.Refused, Refusal{a.ID, reason})
			continue
		}
		keep = append(keep, c)
		stamps[a.ID] = stamp
	}
	sort.Slice(res.Refused, func(i, j int) bool { return res.Refused[i].ID < res.Refused[j].ID })

	now := o.Now
	if now.IsZero() {
		now = time.Now()
	}
	model := in.Model
	if model == "" {
		model = o.Model
	}
	for _, c := range keep {
		a := c.a
		gen := bundle.Generated{By: By, Model: model, At: now.UTC().Format("2006-01-02"), Snapshot: in.Snapshot, Fingerprints: stamps[a.ID]}
		c.raw["id"] = a.ID
		c.raw["kind"] = a.Kind
		if a.Kind == KindTour {
			c.raw["kind"] = kindJourney
			c.raw["draft"] = true
		}
		c.raw["generated"] = gen
		p, err := writeItem(w, a.ID, c.raw)
		if err != nil {
			return nil, err
		}
		res.Stored = append(res.Stored, Stored{ID: a.ID, Kind: a.Kind, File: p})
	}
	return res, nil
}

// checkItem checks one explanation against the map and returns its
// stamps: every id it names must resolve, and each gets the fingerprint
// the batch carries, or, when the batch was cut from the snapshot add
// checks against, that snapshot's (the same code). An id with neither is
// refused and named: stamping it from a later map would mark prose fresh
// against code it wasn't written from (D24). An area's own id isn't
// stamped (its fingerprint follows its membership); its members are.
func checkItem(ctx context.Context, q *query.Q, prints *store.Prints, in *Input, a bundle.Annotation) (string, map[string]string, error) {
	var missing, unstamped []string
	stamps := map[string]string{}
	for _, id := range a.AllCites() {
		fp, ok, err := prints.Get(ctx, id)
		if err != nil {
			return "", nil, err
		}
		if !ok {
			missing = append(missing, id)
			continue
		}
		if a.Kind == KindArea && id == a.About {
			continue
		}
		switch batch, has := in.Fingerprints[id]; {
		case has:
			stamps[id] = batch
		case in.Snapshot == q.Snapshot:
			stamps[id] = fp
		default:
			unstamped = append(unstamped, id)
		}
	}
	if len(missing) > 0 {
		return "cites what the map doesn't have: " + strings.Join(missing, ", "), nil, nil
	}
	if len(unstamped) > 0 {
		return fmt.Sprintf("no fingerprint for %s: the batch (%s) doesn't carry it and the map is now %s; run explain todo again and rewrite from the new batch",
			strings.Join(unstamped, ", "), orNone(in.Snapshot), q.Snapshot), nil, nil
	}
	reason, err := checkKind(ctx, q, a)
	return reason, stamps, err
}

func orNone(s string) string {
	if s == "" {
		return "no snapshot named"
	}
	return s
}

// emptyCites names an empty id in an explanation's members or cites ("").
func emptyCites(a bundle.Annotation) string {
	for _, m := range a.Members {
		if strings.TrimSpace(m) == "" {
			return "an empty member id"
		}
	}
	for _, c := range a.Cites {
		if strings.TrimSpace(c) == "" {
			return "an empty cite"
		}
	}
	var walk func([]bundle.Step) string
	walk = func(steps []bundle.Step) string {
		for _, st := range steps {
			for _, c := range st.Cites {
				if strings.TrimSpace(c) == "" {
					return fmt.Sprintf("step %q has an empty cite", flowName(st))
				}
			}
			if r := walk(st.Steps); r != "" {
				return r
			}
		}
		return ""
	}
	return walk(a.Steps)
}

// checkAreas checks the repo's area set as it would be after the add: every
// context of the repo in exactly one area, each member a context of the
// repo. It returns a refusal reason per new area id ("" when fine); with
// no new area it checks nothing.
func checkAreas(ctx context.Context, q *query.Q, st *state, cands []candidate, repo string) (map[string]string, error) {
	out := map[string]string{}
	set := map[string][]string{} // area id -> members
	newAreas := false
	for _, a := range st.list() {
		if a.Kind == KindArea && strings.HasPrefix(a.About, store.AreaPrefix+repo+":") {
			set[a.About] = a.Members
		}
	}
	for _, c := range cands {
		if c.a.Kind == KindArea {
			set[c.a.About] = c.a.Members
			out[c.a.ID] = ""
			newAreas = true
		}
	}
	if !newAreas {
		return out, nil
	}
	contexts, err := contextsByRepo(ctx, q)
	if err != nil {
		return nil, err
	}
	known := map[string]bool{}
	for _, c := range contexts[repo] {
		known[c.ID] = true
	}
	in := map[string][]string{} // context -> areas
	var problems []string
	for _, id := range sortedKeys(set) {
		if len(set[id]) == 0 {
			problems = append(problems, id+" lists no contexts")
		}
		for _, m := range set[id] {
			if !known[m] {
				problems = append(problems, fmt.Sprintf("%s lists %s, not a context of %s", id, m, repo))
				continue
			}
			in[m] = append(in[m], id)
		}
	}
	var none, twice []string
	for _, c := range contexts[repo] {
		switch n := len(in[c.ID]); {
		case n == 0:
			none = append(none, c.ID)
		case n > 1:
			twice = append(twice, fmt.Sprintf("%s (in %s)", c.ID, strings.Join(in[c.ID], ", ")))
		}
	}
	if len(none) > 0 {
		problems = append(problems, "in no area: "+strings.Join(none, ", "))
	}
	if len(twice) > 0 {
		problems = append(problems, "in two areas: "+strings.Join(twice, "; "))
	}
	if len(problems) > 0 {
		reason := "the area set of " + repo + " must hold each context once: " + strings.Join(problems, "; ")
		for id := range out {
			out[id] = reason
		}
	}
	return out, nil
}

// checkKind checks what each kind needs beyond resolving cites.
func checkKind(ctx context.Context, q *query.Q, a bundle.Annotation) (string, error) {
	switch a.Kind {
	case KindSummary:
		if e, err := q.Resolve(ctx, a.About); err != nil || e == nil {
			if _, ev, ok := strings.Cut(a.About, "|"); !ok || ev == "" {
				return fmt.Sprintf("about %s is not an entity of the map", a.About), nil
			}
		}
	case KindTour:
		if len(a.Steps) < 2 {
			return "a tour has at least two steps", nil
		}
		if !citesID(a.Steps[0].Cites, a.About) {
			return fmt.Sprintf("a tour's first step cites its entry point %s", a.About), nil
		}
		var steps [][]string
		for _, s := range a.Steps {
			steps = append(steps, s.Cites)
		}
		if err := q.CheckTour(ctx, steps); err != nil {
			return "tour order: " + err.Error(), nil
		}
	case KindDomain:
		if len(a.Steps) == 0 {
			return "a domain holds at least one flow", nil
		}
		for _, flow := range a.Steps {
			if len(flow.Steps) == 0 {
				return fmt.Sprintf("flow %q has no steps", flowName(flow)), nil
			}
			for _, s := range flow.Steps {
				if len(s.Cites) == 0 {
					return fmt.Sprintf("step %q of flow %q cites no code", flowName(s), flowName(flow)), nil
				}
				if len(s.Steps) > 0 {
					return fmt.Sprintf("step %q of flow %q nests steps; a flow's steps nest one level", flowName(s), flowName(flow)), nil
				}
			}
		}
	}
	return "", nil
}

func flowName(s bundle.Step) string {
	if s.Title != "" {
		return s.Title
	}
	return s.ID
}

func citesID(cites []string, id string) bool {
	for _, c := range cites {
		if c == id {
			return true
		}
	}
	return false
}

func sortedKeys[V any](m map[string]V) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return keys
}
