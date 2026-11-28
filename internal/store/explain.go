package store

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"errors"
	"fmt"
	"sort"
	"strings"

	"github.com/shermanhuman/cartographer/internal/bundle"
)

// Generated explanation statuses. They say only whether the code an
// explanation was written against has changed; they never claim a review.
const (
	StatusGenerated = "generated"
	StatusStale     = "generated · stale"
)

// Querier is what fingerprints read from: the store's DB or an import's
// transaction.
type Querier interface {
	QueryContext(ctx context.Context, query string, args ...any) (*sql.Rows, error)
	QueryRowContext(ctx context.Context, query string, args ...any) *sql.Row
}

// Prints computes the fingerprints of map entities in one snapshot, the
// one definition both import (staleness) and `explain todo` (stamps) use:
//
//   - a function: its extractor fingerprint
//   - a module: a hash of its functions' fingerprints
//   - a context: a hash of its modules'; an area: of its member contexts'
//   - a route: its method, path and handler, and the handler's fingerprint
//   - an event handler (fn|event): the function's fingerprint and the event
//   - a table: its columns, constraints and indexes
//   - a file: a hash of the fingerprints of its functions and routes
//
// Areas maps an area id to its member contexts; ids starting "area:" that
// aren't in it are unknown.
type Prints struct {
	Q        Querier
	Snapshot string
	Areas    map[string][]string
	memo     map[string]print
}

type print struct {
	fp string
	ok bool
}

// AreaID and DomainID prefixes: area:<repo>:<slug>, domain:<repo>:<slug>.
const (
	AreaPrefix   = "area:"
	DomainPrefix = "domain:"
)

func hashOf(parts ...string) string {
	h := sha256.New()
	for _, p := range parts {
		fmt.Fprintf(h, "%d:%s", len(p), p)
	}
	return hex.EncodeToString(h.Sum(nil))[:16]
}

// Get returns id's fingerprint, and false when id names nothing in the
// snapshot.
func (p *Prints) Get(ctx context.Context, id string) (string, bool, error) {
	if p.memo == nil {
		p.memo = map[string]print{}
	}
	if v, ok := p.memo[id]; ok {
		return v.fp, v.ok, nil
	}
	fp, ok, err := p.compute(ctx, id)
	if err != nil {
		return "", false, err
	}
	p.memo[id] = print{fp, ok}
	return fp, ok, nil
}

// Known reports whether id names something in the snapshot.
func (p *Prints) Known(ctx context.Context, id string) (bool, error) {
	_, ok, err := p.Get(ctx, id)
	return ok, err
}

func (p *Prints) list(ctx context.Context, query string, args ...any) ([]string, error) {
	rows, err := p.Q.QueryContext(ctx, query, append([]any{p.Snapshot}, args...)...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var s string
		if err := rows.Scan(&s); err != nil {
			return nil, err
		}
		out = append(out, s)
	}
	return out, rows.Err()
}

// hashMembers hashes "id=fingerprint" of each member, sorted.
func (p *Prints) hashMembers(ctx context.Context, kind string, ids []string) (string, error) {
	sort.Strings(ids)
	parts := []string{kind}
	for _, id := range ids {
		fp, _, err := p.Get(ctx, id)
		if err != nil {
			return "", err
		}
		parts = append(parts, id+"="+fp)
	}
	return hashOf(parts...), nil
}

func (p *Prints) row(ctx context.Context, query string, args []any, dest ...any) (bool, error) {
	err := p.Q.QueryRowContext(ctx, query, append([]any{p.Snapshot}, args...)...).Scan(dest...)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	return err == nil, err
}

func (p *Prints) compute(ctx context.Context, id string) (string, bool, error) {
	switch {
	case strings.HasPrefix(id, AreaPrefix):
		members, ok := p.Areas[id]
		if !ok {
			return "", false, nil
		}
		fp, err := p.hashMembers(ctx, "area", append([]string(nil), members...))
		return fp, true, err
	case strings.HasPrefix(id, "ctx:"):
		var n int
		if ok, err := p.row(ctx, `SELECT count(*) FROM contexts WHERE snapshot_id = ? AND id = ?`, []any{id}, &n); err != nil || !ok || n == 0 {
			return "", false, err
		}
		mods, err := p.list(ctx, `SELECT id FROM modules WHERE snapshot_id = ? AND context = ?`, id)
		if err != nil {
			return "", false, err
		}
		fp, err := p.hashMembers(ctx, "context", mods)
		return fp, true, err
	case strings.HasPrefix(id, "file:"):
		var n int
		if ok, err := p.row(ctx, `SELECT count(*) FROM files WHERE snapshot_id = ? AND 'file:' || repo || ':' || path = ?`, []any{id}, &n); err != nil || !ok || n == 0 {
			return "", false, err
		}
		nodes, err := p.list(ctx, `SELECT id FROM nodes WHERE snapshot_id = ? AND 'file:' || repo || ':' || file = ?`, id)
		if err != nil {
			return "", false, err
		}
		fp, err := p.hashMembers(ctx, "file", nodes)
		return fp, true, err
	}
	var fp string
	if ok, err := p.row(ctx, `SELECT fingerprint FROM functions WHERE snapshot_id = ? AND id = ?`, []any{id}, &fp); err != nil || ok {
		return fp, ok, err
	}
	var n int
	if ok, err := p.row(ctx, `SELECT count(*) FROM modules WHERE snapshot_id = ? AND id = ?`, []any{id}, &n); err != nil {
		return "", false, err
	} else if ok && n > 0 {
		fns, err := p.list(ctx, `SELECT id FROM functions WHERE snapshot_id = ? AND module = ?`, id)
		if err != nil {
			return "", false, err
		}
		fp, err := p.hashMembers(ctx, "module", fns)
		return fp, true, err
	}
	var method, path, handler string
	if ok, err := p.row(ctx, `SELECT method, path, handler_id FROM routes WHERE snapshot_id = ? AND id = ?`, []any{id}, &method, &path, &handler); err != nil || ok {
		if err != nil {
			return "", false, err
		}
		hfp := ""
		if handler != "" {
			if hfp, _, err = p.Get(ctx, handler); err != nil {
				return "", false, err
			}
		}
		return hashOf("route", method, path, handler, hfp), true, nil
	}
	var cols, cons, idx string
	if ok, err := p.row(ctx, `SELECT columns, constraints, indexes FROM db_tables WHERE snapshot_id = ? AND id = ?`, []any{id}, &cols, &cons, &idx); err != nil || ok {
		return hashOf("table", cols, cons, idx), ok, err
	}
	if fn, event, ok := strings.Cut(id, "|"); ok && event != "" {
		var n int
		if _, err := p.row(ctx, `SELECT count(*) FROM event_handlers WHERE snapshot_id = ? AND function_id = ? AND event = ?`, []any{fn, event}, &n); err != nil || n == 0 {
			return "", false, err
		}
		ffp, _, err := p.Get(ctx, fn)
		if err != nil {
			return "", false, err
		}
		return hashOf("handler", ffp, event), true, nil
	}
	return "", false, nil
}

// AreasOf returns the member contexts of every area among anns (generated
// items of kind area, by their about id).
func AreasOf(anns []bundle.Annotation) map[string][]string {
	out := map[string][]string{}
	for _, a := range anns {
		if a.Kind == "area" && a.Generated != nil && a.About != "" {
			out[a.About] = a.Members
		}
	}
	return out
}

// GeneratedStatus is a generated explanation's freshness against the
// snapshot p reads: stale when a fingerprint it was written against
// differs from the snapshot's, or something it names is gone.
func GeneratedStatus(ctx context.Context, p *Prints, a bundle.Annotation) (StepStatus, error) {
	st := StepStatus{ID: a.ID, Status: StatusGenerated}
	stamps := map[string]string{}
	if a.Generated != nil {
		stamps = a.Generated.Fingerprints
	}
	for _, id := range a.AllCites() {
		ok, err := p.Known(ctx, id)
		if err != nil {
			return st, err
		}
		if !ok {
			st.Reasons = append(st.Reasons, "missing: "+id)
		}
	}
	for _, id := range sortedKeys(stamps) {
		fp, ok, err := p.Get(ctx, id)
		if err != nil {
			return st, err
		}
		switch {
		case !ok:
			if !contains(st.Reasons, "missing: "+id) {
				st.Reasons = append(st.Reasons, "missing: "+id)
			}
		case fp != stamps[id]:
			st.Reasons = append(st.Reasons, "changed: "+id)
		}
	}
	if len(st.Reasons) > 0 {
		st.Status = StatusStale
	}
	return st, nil
}

func sortedKeys(m map[string]string) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return keys
}

func contains(list []string, s string) bool {
	for _, x := range list {
		if x == s {
			return true
		}
	}
	return false
}
