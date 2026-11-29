package server

import (
	"context"
	"strings"

	"github.com/shermanhuman/cartographer/internal/query"
)

// start is GET /api/start: what a Start here page shows for the snapshot.
// The project's generated overview (null until written), each repo's areas (its contexts stand in, marked stand_in, until it has
// some), the tours and the business view's domains, each with its status
// (generated, or generated · stale when its code changed), and the
// explanation coverage `status` prints.
func start(ctx context.Context, q *query.Q) (any, error) {
	all, err := q.Explanations(ctx)
	if err != nil {
		return nil, err
	}
	cov, err := q.Explained(ctx)
	if err != nil {
		return nil, err
	}
	repos, err := q.S.Repos(ctx, q.Snapshot)
	if err != nil {
		return nil, err
	}
	areas := map[string][]obj{}
	tours, domains := []obj{}, []obj{}
	var overview any // the project's generated overview (D35), or null
	for _, e := range all {
		switch e.Kind {
		case "area":
			repo := q.RepoOf(ctx, e.About)
			areas[repo] = append(areas[repo], obj{"id": e.About, "title": e.Title, "summary": e.Summary, "body": e.Body, "members": nonNil(e.Members), "status": e.Status, "reasons": nonNil(e.Reasons), "stand_in": false})
		case "journey":
			if e.Draft {
				tours = append(tours, obj{"id": e.ID, "annotation": e.ID, "title": e.Title, "summary": e.Summary, "about": e.About, "repo": q.RepoOf(ctx, e.About), "steps": len(e.Steps), "status": e.Status})
			}
		case "overview":
			overview = obj{"id": e.ID, "annotation": e.ID, "title": e.Title, "summary": e.Summary, "body": e.Body, "status": e.Status}
		case "domain":
			flows := []obj{}
			for _, f := range e.Steps {
				flows = append(flows, obj{"id": f.ID, "title": f.Title, "steps": len(f.Steps)})
			}
			domains = append(domains, obj{"id": e.ID, "annotation": e.ID, "title": e.Title, "summary": e.Summary, "flows": flows, "status": e.Status})
		}
	}
	outRepos := []obj{}
	for _, r := range repos {
		list := areas[r.Name]
		if len(list) == 0 {
			rows, err := q.S.DB.QueryContext(ctx, `SELECT c.id, c.name, (SELECT count(*) FROM modules m WHERE m.snapshot_id = c.snapshot_id AND m.context = c.id)
			  FROM contexts c WHERE c.snapshot_id = ? AND c.repo = ? ORDER BY c.id`, q.Snapshot, r.Name)
			if err != nil {
				return nil, err
			}
			for rows.Next() {
				var id, name string
				var n int
				if err := rows.Scan(&id, &name, &n); err != nil {
					rows.Close()
					return nil, err
				}
				list = append(list, obj{"id": id, "title": name, "summary": "", "members": []string{id}, "modules": n, "status": "", "stand_in": true})
			}
			rows.Close()
		}
		outRepos = append(outRepos, obj{"name": r.Name, "revision": r.Revision, "areas": nonNil(list)})
	}
	return obj{"snapshot": q.Snapshot, "overview": overview, "repos": outRepos, "tours": tours, "domains": domains, "coverage": cov}, nil
}

// explanationObj is an explanation as the inspectors show it: its text,
// and status (generated, or generated · stale, shown as ⚠ with its reasons).
func explanationObj(e *query.Explanation, of string) obj {
	return obj{"id": e.ID, "kind": e.Kind, "about": e.About, "of": of, "title": e.Title, "summary": e.Summary, "body": e.Body,
		"status": e.Status, "stale": e.Stale(), "reasons": nonNil(e.Reasons)}
}

// withExplanations adds to an entity payload the summary of the entity
// itself (explanation): a module's, a route's, a context's (with its area),
// and on each of a module's functions its own or else its module's.
func withExplanations(ctx context.Context, q *query.Q, v any) error {
	d, ok := v.(obj)
	if !ok {
		return nil
	}
	id, _ := d["id"].(string)
	of := func(id, label string) (any, error) {
		e, err := q.ExplanationOf(ctx, id)
		if err != nil || e == nil {
			return nil, err
		}
		return explanationObj(e, label), nil
	}
	x, err := of(id, "")
	if err != nil {
		return err
	}
	d["explanation"] = x
	if d["kind"] == "context" {
		a, err := q.AreaOf(ctx, id)
		if err != nil {
			return err
		}
		if a != nil {
			d["area"] = explanationObj(a, "area")
		} else {
			d["area"] = nil
		}
	}
	if fns, ok := d["functions"].(obj); ok {
		for fid, f := range fns {
			fo, ok := f.(obj)
			if !ok {
				continue
			}
			fx, err := of(fid, "")
			if err != nil {
				return err
			}
			if fx == nil {
				fx = x
				if m, ok := x.(obj); ok {
					c := obj{}
					for k, v := range m {
						c[k] = v
					}
					c["of"] = "module"
					fx = c
				}
			}
			fo["explanation"] = fx
			// The summaries of its event handlers (fn|event, R3-M2).
			hs, err := q.HandlerExplanations(ctx, fid)
			if err != nil {
				return err
			}
			events := []obj{}
			for _, h := range hs {
				o := explanationObj(h, "event")
				o["event"] = strings.TrimPrefix(h.About, fid+"|")
				events = append(events, o)
			}
			fo["events"] = events
		}
	}
	return nil
}
