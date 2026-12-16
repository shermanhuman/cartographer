package query

import (
	"strings"
	"testing"

	"github.com/shermanhuman/cartographer/internal/store"
	"github.com/shermanhuman/cartographer/internal/testfixture"
)

func TestEvidenceRequiresExactMap(t *testing.T) {
	q := newQ(t)
	const repo = "https://github.com/example/shop-app"
	rev := strings.Repeat("a", 40)
	const id = "shop-app:Shop.Orders.create/2"
	const helper = "file:shop-app:test/shop/orders_test.exs"
	for _, tc := range []struct{ url, sha, ref, status string }{
		{repo, rev, id, "ok"},
		{repo, rev, "create", "ambiguous"},
		{repo, rev, "total", "missing"},
		{repo, rev, "shop-app:Moved/3", "missing"},
		{repo, rev[:7], id, "unavailable"},
		{repo, rev[:39] + "b", id, "unavailable"},
		{repo + "-fork", rev, id, "unavailable"},
		{"https://github.com/example/shop-worker", strings.Repeat("b", 40), id, "missing"},
	} {
		e, err := q.EvidenceFor(t.Context(), tc.url, tc.sha, tc.ref, []string{helper})
		if err != nil || e.Status != tc.status {
			t.Fatalf("%+v got %+v %v", tc, e, err)
		}
		text := e.Doc().Render(0)
		if e.Note != EvidenceNote || !strings.Contains(text, EvidenceNote) {
			t.Fatalf("%+v: no-run note missing\n%s", tc, text)
		}
		if e.Status != "ok" {
			if e.Anchor != nil || len(e.Links) > 0 {
				t.Fatal(e)
			}
			// Only the requested URL's own mapped commit, never a fork's or another repo's.
			wantMapped := tc.status == "unavailable" && tc.url == repo
			if got := len(e.Mapped) == 1 && e.Mapped[0] == rev; got != wantMapped || (!wantMapped && len(e.Mapped) > 0) {
				t.Fatalf("%+v: mapped %v", tc, e.Mapped)
			}
			if wantMapped && !strings.Contains(text, "mapped "+rev) {
				t.Fatalf("%+v: mapped commit missing from text\n%s", tc, text)
			}
			continue
		}
		if !strings.Contains(e.Anchor.URL, "/blob/"+rev+"/lib/shop/orders.ex#L") {
			t.Fatal(e.Anchor)
		}
		if strings.Count(e.Doc().Render(0), "/blob/"+rev+"/") != 1 {
			t.Fatal("repeated local revision in compact response")
		}
		has(t, e.Doc().Render(0), "helper "+helper, "citation ann:checkout", "table public.orders", "Source evidence only")
	}
	if _, err := q.S.DB.Exec("DELETE FROM files WHERE path = 'test/shop/orders_test.exs'"); err != nil {
		t.Fatal(err)
	}
	e, err := q.EvidenceFor(t.Context(), repo, rev, id, []string{helper})
	if err != nil || e.Status != "ok" || len(e.Missing) != 1 || e.Missing[0] != helper {
		t.Fatal(e, err)
	}
}

func TestRouteEvidence(t *testing.T) {
	q := newQV2(t)
	e, err := q.EvidenceFor(t.Context(), "https://github.com/example/admin", strings.Repeat("c", 40), v2Route, nil)
	if err != nil {
		t.Fatal(err)
	}
	has(t, e.Doc().Render(0), v2Handler, v2Caller, "heuristic", "/blob/"+strings.Repeat("d", 40)+"/")
}

func TestEventEvidence(t *testing.T) {
	q := newQEvents(t)
	const fn = "web:Page.handle_event/3"
	e, err := q.EvidenceFor(t.Context(), "https://github.com/acme/web", "r", fn, nil)
	if err != nil {
		t.Fatal(err)
	}
	has(t, e.Doc().Render(0), "phx-click", "pushEvent", "signed", "save")
	clause, err := q.EvidenceFor(t.Context(), "https://github.com/acme/web", "r", fn+"|delete", nil)
	if err != nil || len(clause.Links) != 1 || clause.Links[0].ID != fn {
		t.Fatal(clause, err)
	}
}

// A head map holds working copies, uncommitted files included: its repo row's
// revision is HEAD, but the files mapped need not be that commit's (review M1).
func TestEvidenceRefusesAWorkingCopyMap(t *testing.T) {
	s, err := store.Open(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { s.Close() })
	if _, err := s.Import(t.Context(), testfixture.V2As(t, "v2", "snapshot-20261120T000000Z-head", "head")); err != nil {
		t.Fatal(err)
	}
	q, err := New(t.Context(), s, "")
	if err != nil {
		t.Fatal(err)
	}
	e, err := q.EvidenceFor(t.Context(), "https://github.com/example/admin", strings.Repeat("c", 40), v2Route, nil)
	if err != nil || e.Status != "unavailable" || e.Anchor != nil || len(e.Links) > 0 || len(e.Mapped) > 0 || !e.WorkingCopy {
		t.Fatalf("%+v %v", e, err)
	}
	has(t, e.Doc().Render(0), "working copies", EvidenceNote)
}

// An aggregate anchor lists its own test code that calls it (review M2) and
// the tables its functions mention (review M3).
func TestModuleEvidenceListsItsOwnTestsAndTables(t *testing.T) {
	q := newQ(t)
	const mod = "shop-app:Shop.Orders"
	const inPackage = "shop-app:Shop.Orders.test_inline/0"
	for _, stmt := range []string{
		`INSERT INTO functions (snapshot_id, id, repo, module, name, arity, min_arity, kind, file, line, test) SELECT snapshot_id, '` + inPackage + `', repo, module, 'test_inline', 0, 0, kind, file, 40, 1 FROM functions WHERE id = 'shop-app:Shop.Orders.total/1'`,
		`INSERT INTO calls (snapshot_id, from_id, to_id, target, kind, repo, file, line, precision) SELECT snapshot_id, '` + inPackage + `', 'shop-app:Shop.Orders.total/1', 'total', 'call', repo, file, 41, 'precise' FROM functions WHERE id = 'shop-app:Shop.Orders.total/1'`,
	} {
		if _, err := q.S.DB.Exec(stmt); err != nil {
			t.Fatal(err)
		}
	}
	e, err := q.EvidenceFor(t.Context(), "https://github.com/example/shop-app", strings.Repeat("a", 40), mod, nil)
	if err != nil || e.Status != "ok" {
		t.Fatal(e, err)
	}
	has(t, e.Doc().Render(0), "test "+inPackage, "test shop-app:Shop.OrdersTest.test_total/1", "table public.orders")
}
