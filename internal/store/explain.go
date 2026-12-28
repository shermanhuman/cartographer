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
	// Loaded once (load): every function's fingerprint and module, and
	// each module's functions and each context's modules.
	loaded  bool
	fnPrint map[string]string
	modFns  map[string][]string
	ctxMods map[string][]string
	busy    map[string]bool // ids being computed (an area naming itself)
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
	if err := p.load(ctx); err != nil {
		return "", false, err
	}
	if p.busy[id] {
		return "", false, nil // a cycle (an area among its own members) names nothing
	}
	p.busy[id] = true
	fp, ok, err := p.compute(ctx, id)
	delete(p.busy, id)
	if err != nil {
		return "", false, err
	}
	p.memo[id] = print{fp, ok}
	return fp, ok, nil
}

// load reads every function, module and context of the snapshot in three
// queries, so a module's or context's fingerprint needs no query of its own.
func (p *Prints) load(ctx context.Context) error {
	if p.loaded {
		return nil
	}
	p.loaded = true
	p.busy = map[string]bool{}
	p.fnPrint, p.modFns, p.ctxMods = map[string]string{}, map[string][]string{}, map[string][]string{}
	rows, err := p.Q.QueryContext(ctx, `SELECT id, module, fingerprint FROM functions WHERE snapshot_id = ?`, p.Snapshot)
	if err != nil {
		return err
	}
	for rows.Next() {
		var id, mod, fp string
		if err := rows.Scan(&id, &mod, &fp); err != nil {
			rows.Close()
			return err
		}
		p.fnPrint[id] = fp
		p.modFns[mod] = append(p.modFns[mod], id)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return err
	}
	rows, err = p.Q.QueryContext(ctx, `SELECT id, context FROM modules WHERE snapshot_id = ?`, p.Snapshot)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var id, c string
		if err := rows.Scan(&id, &c); err != nil {
			return err
		}
		if _, ok := p.modFns[id]; !ok {
			p.modFns[id] = []string{}
		}
		p.ctxMods[c] = append(p.ctxMods[c], id)
	}
	return rows.Err()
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

// hashMembers hashes "id=fingerprint" of each member, sorted. One without a
// fingerprint, such as the (top) that stands for a module's own calls, is
// left out: no explanation is written about it.
func (p *Prints) hashMembers(ctx context.Context, kind string, ids []string) (string, error) {
	sort.Strings(ids)
	parts := []string{kind}
	for _, id := range ids {
		fp, _, err := p.Get(ctx, id)
		if err != nil {
			return "", err
		}
		if fp == "" {
			continue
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
		for _, m := range members {
			if !strings.HasPrefix(m, "ctx:") {
				return "", false, nil // an area groups contexts, nothing else
			}
		}
		fp, err := p.hashMembers(ctx, "area", append([]string(nil), members...))
		return fp, true, err
	case strings.HasPrefix(id, "ctx:"):
		mods, ok := p.ctxMods[id]
		if !ok {
			return "", false, nil
		}
		fp, err := p.hashMembers(ctx, "context", append([]string(nil), mods...))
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
	if fp, ok := p.fnPrint[id]; ok {
		return fp, true, nil
	}
	if fns, ok := p.modFns[id]; ok {
		fp, err := p.hashMembers(ctx, "module", append([]string(nil), fns...))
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

// RepoOfID is the repo a generated explanation's file belongs in, from its
// id alone (so an explanation whose subject is gone still has one): ids
// are summary:<about>, tour:<about>, area:<repo>:…, domain:<repo>:…,
// overview:<repo>, and a map id starts with its repo (ctx: and file: ids
// after their prefix).
func RepoOfID(id string) string {
	for _, k := range []string{"summary:", "tour:"} {
		id = strings.TrimPrefix(id, k)
	}
	for _, k := range []string{"ctx:", "file:", AreaPrefix, DomainPrefix, OverviewPrefix} {
		if rest, ok := strings.CutPrefix(id, k); ok {
			id = rest
			break
		}
	}
	repo, _, _ := strings.Cut(id, ":")
	return repo
}

// OverviewPrefix starts an overview's id (overview:<anchor repo>); its
// about is ProjectPrefix and the project's name.
const (
	OverviewPrefix = "overview:"
	ProjectPrefix  = "project:"
)
