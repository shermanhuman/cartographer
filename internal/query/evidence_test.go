package query

import (
	"strings"
	"testing"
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
