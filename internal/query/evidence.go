package query

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/shermanhuman/cartographer/internal/output"
)

// Evidence describes the selected snapshot only. It never runs a test or reads
// a working tree to fill gaps in a historical map.
type Evidence struct {
	Version  int          `json:"version"`
	Snapshot string       `json:"snapshot"`
	Repo     string       `json:"repo"`
	Revision string       `json:"revision"`
	Status   string       `json:"status"`
	Anchor   *SourceLink  `json:"anchor,omitempty"`
	Links    []SourceLink `json:"links"`
	Missing  []string     `json:"missing_helpers,omitempty"`
	Omitted  int          `json:"omitted,omitempty"`
}

type SourceLink struct {
	Entity
	Revision   string `json:"revision,omitempty"`
	URL        string `json:"url,omitempty"`
	Relation   string `json:"relation,omitempty"`
	Precision  string `json:"precision,omitempty"`
	Provenance string `json:"provenance,omitempty"`
	Review     string `json:"review,omitempty"`
}

// EvidenceFor requires the mapped URL, not a local alias shared by forks.
// Helper references are exact entity IDs in the same repo. They describe
// caller-supplied associations, independently of test edges in the graph.
func (q *Q) EvidenceFor(ctx context.Context, repo, revision, ref string, helpers []string) (*Evidence, error) {
	result := &Evidence{Version: 1, Snapshot: q.Snapshot, Repo: repo, Revision: revision, Status: "unavailable", Links: []SourceLink{}}
	repos, err := q.Repos(ctx)
	if err != nil {
		return nil, err
	}
	byName := map[string]Repo{}
	var name string
	for _, r := range repos {
		byName[r.Name] = r
		if repo != "" && revision != "" && r.URL == repo && r.Revision == revision {
			if name != "" {
				result.Status = "ambiguous"
				return result, nil
			}
			name = r.Name
		}
	}
	if name == "" {
		return result, nil
	}
	result.Status = "missing"
	if strings.TrimSpace(ref) == "" {
		return result, nil
	}
	e, err := q.Resolve(ctx, ref)
	var amb *ErrAmbiguous
	var miss *ErrNotFound
	switch {
	case errors.As(err, &amb):
		result.Status = "ambiguous"
		return result, nil
	case errors.As(err, &miss):
		return result, nil
	case err != nil:
		return nil, err
	// Resolve also suggests fuzzy word matches. A moved anchor must not bind to one.
	case e.Repo != name || (e.ID != ref && e.Label != ref):
		return result, nil
	}
	link := func(e Entity, rel, precision string) SourceLink {
		r := byName[e.Repo]
		l := SourceLink{Entity: e, Revision: r.Revision, Relation: rel, Precision: precision}
		if r.Revision != "" {
			l.URL = BlobURL(r, e.File, e.Line)
		}
		return l
	}
	anchor := link(*e, "", "")
	result.Anchor = &anchor
	result.Status = "ok"
	for _, id := range helpers {
		helper, err := q.get(ctx, id)
		if err != nil {
			return nil, err
		}
		if helper == nil || helper.Repo != name {
			result.Missing = append(result.Missing, id)
			continue
		}
		result.Links = append(result.Links, link(*helper, "helper", "supplied"))
	}
	cites, err := q.AnnotationsCiting(ctx, e.ID)
	if err != nil {
		return nil, err
	}
	for _, c := range cites {
		result.Links = append(result.Links, SourceLink{Entity: Entity{ID: "ann:" + c.ID, Label: c.Title, Kind: c.Kind}, Relation: "citation", Review: c.Status})
	}
	docs, err := q.docsCiting(ctx, e.ID)
	if err != nil {
		return nil, err
	}
	for _, doc := range docs {
		result.Links = append(result.Links, link(doc, "documentation", "mention"))
	}
	// Event edges are grouped by the receiving function, not individual clauses.
	// Never present a sibling event's caller as evidence for this specific clause.
	if e.Kind == "handler" {
		fn, _, _ := strings.Cut(e.ID, "|")
		parent, err := q.get(ctx, fn)
		if err != nil {
			return nil, err
		}
		if parent != nil {
			result.Links = append(result.Links, link(*parent, "function", "parent"))
		}
		return result, nil
	}
	ids, _, err := q.functionsOf(ctx, e)
	var no *ErrNoFunctions
	if errors.As(err, &no) {
		return result, nil
	}
	if err != nil {
		return nil, err
	}
	for _, reverse := range []bool{true, false} {
		hops, err := q.walk(ctx, ids, 1, reverse)
		if err != nil {
			return nil, err
		}
		counts := map[string]int{}
		for _, h := range hops {
			rel := "callee"
			if reverse {
				rel = "caller"
				if h.Test {
					rel = "test"
				}
			}
			// Keep test pointers even when an entry point has many production callers.
			counts[rel]++
			if counts[rel] > 8 {
				result.Omitted++
				continue
			}
			l := link(h.Entity, rel, h.Precision)
			l.Provenance = h.Provenance
			result.Links = append(result.Links, l)
		}
	}
	rows, err := q.S.DB.QueryContext(ctx, `SELECT DISTINCT table_id FROM table_refs WHERE snapshot_id=? AND repo=? AND (function_id=? OR (?='file' AND file=?)) ORDER BY table_id`, q.Snapshot, name, e.ID, e.Kind, e.File)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		result.Links = append(result.Links, SourceLink{Entity: Entity{ID: id, Label: id, Kind: "table"}, Relation: "table", Precision: "candidate"})
	}
	return result, rows.Err()
}

func (e *Evidence) Doc() *output.Doc {
	d := &output.Doc{}
	d.H("map %s · %s@%s · %s", e.Snapshot, e.Repo, e.Revision, e.Status)
	if e.Anchor == nil {
		return d
	}
	d.H("%s  %s", e.Anchor.ID, e.Anchor.URL)
	for _, id := range e.Missing {
		d.H("missing helper %s", id)
	}
	for _, l := range e.Links {
		location := l.URL
		if l.Repo == e.Anchor.Repo || location == "" {
			location = l.File
			if l.File != "" && l.Line > 0 {
				location = fmt.Sprintf("%s:%d", l.File, l.Line)
			}
		}
		d.L("%s %s  %s", l.Relation, l.ID, strings.TrimSpace(l.Precision+l.Review+" "+l.Provenance+" "+location))
	}
	if e.Omitted > 0 {
		d.F("%d more links · expand with callers or callees", e.Omitted)
	}
	d.F("Source evidence only. No verification was run.")
	return d
}
