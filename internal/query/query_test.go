package query

import (
	"context"
	"database/sql"
	"errors"
	"strings"
	"testing"

	"github.com/shermanhuman/cartographer/internal/bundle"
	"github.com/shermanhuman/cartographer/internal/facts"
	"github.com/shermanhuman/cartographer/internal/output"
	"github.com/shermanhuman/cartographer/internal/store"
)

func newQ(t *testing.T) *Q {
	t.Helper()
	s, err := store.Open(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { s.Close() })
	if _, err := s.Import(context.Background(), "../../testdata/workspace-mini/snapshot"); err != nil {
		t.Fatal(err)
	}
	q, err := New(context.Background(), s, "")
	if err != nil {
		t.Fatal(err)
	}
	return q
}

func render(t *testing.T) func(*output.Doc, error) string {
	return func(d *output.Doc, err error) string {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
		return d.Render(0)
	}
}

func has(t *testing.T, out string, want ...string) {
	t.Helper()
	for _, w := range want {
		if !strings.Contains(out, w) {
			t.Errorf("missing %q in:\n%s", w, out)
		}
	}
}

func TestResolve(t *testing.T) {
	q, ctx := newQ(t), context.Background()
	for ref, want := range map[string]string{
		"shop-app:Shop.Orders.total/1": "shop-app:Shop.Orders.total/1",
		"Shop.Orders.total/1":          "shop-app:Shop.Orders.total/1",
		"Orders.total":                 "shop-app:Shop.Orders.total/1",
		"Shop.Billing":                 "shop-app:Shop.Billing",
		"public.orders":                "public.orders",
		"customers":                    "public.customers",
		"checkout":                     "ann:checkout",
	} {
		e, err := q.Resolve(ctx, ref)
		if err != nil || e.ID != want {
			t.Errorf("Resolve(%q) = %v, %v; want %s", ref, e, err, want)
		}
	}
	_, err := q.Resolve(ctx, "create")
	var amb *ErrAmbiguous
	if !errors.As(err, &amb) || len(amb.Candidates) < 2 {
		t.Errorf("create: want ambiguous, got %v", err)
	}
	_, err = q.Resolve(ctx, "invoise")
	var nf *ErrNotFound
	if !errors.As(err, &nf) {
		t.Fatalf("want not found, got %v", err)
	}
}

func TestFindAndVocabularyOnMiss(t *testing.T) {
	q, ctx := newQ(t), context.Background()
	out := render(t)(q.Find(ctx, "order total", 10, 0))
	has(t, out, "map snapshot-20261015T120000Z · shop-app@aaaaaaa shop-worker@bbbbbbb", "FN shop-app:Shop.Orders.total/1  lib/shop/orders.ex:20")
	out = render(t)(q.Find(ctx, "ordr", 10, 0))
	has(t, out, `no match for "ordr"`, "map vocabulary near your words", "orders")
}

func TestCallersAndCallees(t *testing.T) {
	q, ctx := newQ(t), context.Background()
	out := render(t)(q.Calls(ctx, "Shop.Orders.total/1", 2, true, 0, 0))
	has(t, out,
		"callers of FN shop-app:Shop.Orders.total/1",
		"d1 FN shop-app:Shop.Billing.charge/2  lib/shop/billing.ex:5  [precise]",
		"d2 FN shop-app:ShopWeb.OrderController.create/2",
		"d2 FN shop-worker:Worker.Nightly.run/0  lib/worker/nightly.ex:3  [heuristic]  via shop-app:Shop.Billing.charge/2  ⇄ cross-repo",
	)
	out = render(t)(q.Calls(ctx, "Shop.Orders.create/2", 1, false, 0, 0))
	has(t, out, "d1 FN shop-app:Shop.Orders.validate/1  lib/shop/orders.ex:30  [precise] ×2")
	out = render(t)(q.Calls(ctx, "Shop.Billing.charge/2", 1, false, 0, 0))
	has(t, out, "+2 unresolved/external call sites")
}

func TestImpactGroupsReposAndTests(t *testing.T) {
	q, ctx := newQ(t), context.Background()
	out := render(t)(q.Impact(ctx, "Shop.Orders.total/1", 3, 0, 0))
	has(t, out, "4 callers in 2 repo(s) · 1 cross-repo · 1 tests", "shop-worker ⇄ cross-repo", "\ntests\n", "Shop.OrdersTest.test_total/1")
	// impact of a table starts from functions that mention it
	out = render(t)(q.Impact(ctx, "public.orders", 2, 0, 0))
	has(t, out, "starting from functions whose source mentions the table (candidate)", "ShopWeb.OrderController.create/2")
}

func TestPath(t *testing.T) {
	q, ctx := newQ(t), context.Background()
	out := render(t)(q.Path(ctx, "Worker.Nightly.run/0", "Shop.Orders.total/1"))
	has(t, out, "2 hop(s), calls", "0 FN shop-worker:Worker.Nightly.run/0", "2 FN shop-app:Shop.Orders.total/1")
	out = render(t)(q.Path(ctx, "Shop.Orders.total/1", "Worker.Nightly.run/0"))
	has(t, out, "reverse direction")
}

func TestShowTableContextStatus(t *testing.T) {
	q, ctx := newQ(t), context.Background()
	out := render(t)(q.Show(ctx, "Shop.Orders.create/2"))
	has(t, out, "arity 1..2", "callers (1):", "callees (1):", `TBL public.orders  lib/shop/orders.ex:12`, `DOC shop-app:docs/orders.md:3  "Orders"`, `ANN ann:checkout  "Checkout"  (needs_review)`)
	out = render(t)(q.Table(ctx, "orders"))
	has(t, out, "total_cents integer not null default 0", "FK public.orders.customer_id → public.customers.id")
	out = render(t)(q.Context(ctx, "Shop.Orders"))
	has(t, out, "MOD shop-app:Shop.Orders  lib/shop/orders.ex  3 fn", "TBL public.orders ×1")
	out = render(t)(q.Status(ctx))
	has(t, out, "5 modules · 7 functions · 9 call sites", "6 of 8 call sites in repo (75%)", "annotations: 1 needs_review")
}

func TestChangedFilesAreMarked(t *testing.T) {
	q, ctx := newQ(t), context.Background()
	q.Changed = func(repo, file string) bool { return repo == "shop-app" && file == "lib/shop/billing.ex" }
	q.Staleness = "shop-app 2 commits behind"
	out := render(t)(q.Calls(ctx, "Shop.Orders.total/1", 1, true, 0, 0))
	has(t, out, "· shop-app 2 commits behind", "lib/shop/billing.ex:5 ⚠")
}

func TestBudgetAndPaging(t *testing.T) {
	q, ctx := newQ(t), context.Background()
	d, err := q.Calls(ctx, "Shop.Orders.total/1", 3, true, 1, 0)
	if err != nil {
		t.Fatal(err)
	}
	has(t, d.Render(0), "more: offset=1")
}

func TestTableFallsBackToNameContains(t *testing.T) {
	q, ctx := newQ(t), context.Background()
	out := render(t)(q.Table(ctx, "custom"))
	has(t, out, "TBL public.customers")
	_, err := q.Table(ctx, "o")
	var amb *ErrAmbiguous
	if !errors.As(err, &amb) || !strings.Contains(err.Error(), "TBL public.orders") {
		t.Errorf("want table candidates, got %v", err)
	}
}

func TestNegativePagingIsClamped(t *testing.T) {
	q, ctx := newQ(t), context.Background()
	out := render(t)(q.Calls(ctx, "Shop.Orders.total/1", 2, true, -1, -1))
	has(t, out, "d1 FN shop-app:Shop.Billing.charge/2")
	out = render(t)(q.Calls(ctx, "Shop.Orders.total/1", 2, true, 1, -5))
	has(t, out, "d1 FN shop-app:Shop.Billing.charge/2", "more: offset=1")
	out = render(t)(q.Find(ctx, "order total", -1, -1))
	has(t, out, "FN shop-app:Shop.Orders.total/1")
}

func TestGlobCharactersAreLiteral(t *testing.T) {
	q, ctx := newQ(t), context.Background()
	for _, ref := range []string{"*", "?", "[a-z]*", "*/1"} {
		_, err := q.Resolve(ctx, ref)
		var amb *ErrAmbiguous
		if errors.As(err, &amb) {
			t.Errorf("Resolve(%q) matched %d entities as a pattern", ref, len(amb.Candidates))
		}
	}
	if got := globLiteral("a*b?c[d]"); got != "a[*]b[?]c[[]d]" {
		t.Errorf("globLiteral = %q", got)
	}
}

func TestAmbiguousSearchSaysWhenThereAreMore(t *testing.T) {
	q, ctx := newQ(t), context.Background()
	_, err := q.Resolve(ctx, "shop")
	var amb *ErrAmbiguous
	if !errors.As(err, &amb) {
		t.Fatalf("want ambiguous, got %v", err)
	}
	if !amb.More || len(amb.Candidates) != maxSearchCandidates || !strings.Contains(err.Error(), "more than 10 entities; narrow it with map_find") {
		t.Errorf("more=%v n=%d: %v", amb.More, len(amb.Candidates), err)
	}
	_, err = q.Resolve(ctx, "create")
	if !errors.As(err, &amb) || amb.More || strings.Contains(err.Error(), "more than") {
		t.Errorf("a short candidate list is exact: %v", err)
	}
}

func TestAnnotationCitationsMatchExactly(t *testing.T) {
	q, ctx := newQ(t), context.Background()
	out := render(t)(q.Show(ctx, "Shop.Billing.charge/2"))
	has(t, out, `ANN ann:checkout  "Checkout"`)
	// "_" is a LIKE wildcard; the id must match literally.
	d := &output.Doc{}
	q.docsAbout(ctx, d, "shop_app:Shop.Billing.charge/2")
	if strings.Contains(strings.Join(d.Body, "\n"), "ann:checkout") {
		t.Errorf("wildcard id matched: %v", d.Body)
	}
}

func TestPathExpandsModulesContextsAndFiles(t *testing.T) {
	q, ctx := newQ(t), context.Background()
	// A module reaches a function through one of its own functions.
	out := render(t)(q.Path(ctx, "Shop.Billing", "Shop.Orders.total/1"))
	has(t, out, "path shop-app:Shop.Billing.charge/2 → shop-app:Shop.Orders.total/1: 1 hop(s), calls",
		"MOD shop-app:Shop.Billing → FN shop-app:Shop.Billing.charge/2",
		"0 FN shop-app:Shop.Billing.charge/2", "1 FN shop-app:Shop.Orders.total/1")
	// Both ends expanded: a context and a file.
	out = render(t)(q.Path(ctx, "ctx:shop-worker:Worker.Nightly", "file:shop-app:lib/shop/orders.ex"))
	has(t, out, "path shop-worker:Worker.Nightly.run/0 → shop-app:Shop.Orders.total/1: 2 hop(s), calls")
	// Reverse direction still found from a module.
	out = render(t)(q.Path(ctx, "Shop.Orders.total/1", "Shop.Billing"))
	has(t, out, "1 hop(s), calls (reverse direction)")
}

func TestCalleesFooterCountsEveryStartFunction(t *testing.T) {
	q, ctx := newQ(t), context.Background()
	out := render(t)(q.Calls(ctx, "Shop.Billing", 1, false, 0, 0))
	has(t, out, "+2 unresolved/external call sites from MOD shop-app:Shop.Billing")
}

func TestImpactPages(t *testing.T) {
	q, ctx := newQ(t), context.Background()
	out := render(t)(q.Impact(ctx, "Shop.Orders.total/1", 3, 1, 0))
	has(t, out, "4 callers in 2 repo(s)", "d1 FN shop-app:Shop.Billing.charge/2", "+3 more: offset=1")
	if strings.Contains(out, "OrderController") || strings.Contains(out, "\ntests\n") {
		t.Errorf("page 1 shows more than one caller:\n%s", out)
	}
	out = render(t)(q.Impact(ctx, "Shop.Orders.total/1", 3, 2, 2))
	has(t, out, "shop-worker ⇄ cross-repo", "\ntests\n", "Shop.OrdersTest.test_total/1")
	if strings.Contains(out, "more: offset") || strings.Contains(out, "d1 FN shop-app:Shop.Billing.charge/2") {
		t.Errorf("last page:\n%s", out)
	}
}

func TestAnnotationsCitingQuotesLikeJSON(t *testing.T) {
	q, ctx := newQ(t), context.Background()
	if _, err := q.S.DB.ExecContext(ctx, `INSERT INTO annotations(snapshot_id, id, kind, title, body, status, steps) VALUES (?, 'q', 'note', 'Quoted', ?, 'reviewed', '[]')`,
		q.Snapshot, `{"cites": ["odd\"id\\x<y>"]}`); err != nil {
		t.Fatal(err)
	}
	got, err := q.AnnotationsCiting(ctx, `odd"id\x<y>`)
	if err != nil || len(got) != 1 || got[0].ID != "q" || got[0].Kind != "note" || got[0].Title != "Quoted" {
		t.Fatalf("AnnotationsCiting = %+v, %v", got, err)
	}
	if got, _ := q.AnnotationsCiting(ctx, `odd`); len(got) != 0 {
		t.Errorf("a prefix matched: %+v", got)
	}
}

// markView makes a table a view.
func markView(t *testing.T, db *sql.DB, id string) {
	t.Helper()
	if _, err := db.Exec(`UPDATE db_tables SET kind = 'view' WHERE id = ?`, id); err != nil {
		t.Fatal(err)
	}
}

func TestTableShowsItsKind(t *testing.T) {
	q, ctx := newQ(t), context.Background()
	has(t, render(t)(q.Table(ctx, "public.customers")), "TBL public.customers\n") // a plain table, or no kind column
	markView(t, q.S.DB, "public.customers")
	has(t, render(t)(q.Table(ctx, "public.customers")), "TBL public.customers [view]")
	has(t, render(t)(q.Table(ctx, "public.orders")), "TBL public.orders\n")
}

// A Go method's label is its package and name (server.Handle/2); its id
// carries the receiver type. Type.Method resolves by that, not by search.
func TestResolveGoMethodByType(t *testing.T) {
	s, err := store.Open(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { s.Close() })
	b := &bundle.Bundle{Manifest: bundle.Manifest{SnapshotFormat: bundle.Format, ID: "snapshot-go", Workspace: "w", CreatedAt: "2026-11-28T00:00:00Z",
		Repos: []bundle.Repo{{Name: "api", URL: "https://github.com/acme/api", Revision: "r"}}}}
	fn := func(id, name string, arity int) facts.Function {
		return facts.Function{ID: id, Name: name, Module: "api:internal/server", Arity: arity, MinArity: arity, File: "internal/server/server.go", Line: 1}
	}
	b.Facts = []*facts.Doc{{FactsVersion: 3, Producer: facts.Producer{Name: "t", Version: "1"}, Repo: "api",
		Modules: []facts.Module{{ID: "api:internal/server", Name: "internal/server", File: "internal/server/server.go", Line: 1, Language: "go"}},
		Functions: []facts.Function{
			fn("api:internal/server.Server.Handle/2", "Handle", 2),
			fn("api:internal/server.Client.Handle/2", "Handle", 2),
			fn("api:internal/server.Handle/1", "Handle", 1),
		}}, {FactsVersion: 3, Producer: facts.Producer{Name: "t", Version: "1"}, Repo: "api",
		// A function named like a folder on its path (R1-M1): Card is
		// still one entity, not every function under Card/.
		Functions: []facts.Function{
			{ID: "api:src/components/Card/index.tsx:Card/0", Name: "Card", File: "src/components/Card/index.tsx", Line: 1},
			{ID: "api:src/components/Card/index.tsx:(top)/0", Name: "(top)", File: "src/components/Card/index.tsx", Line: 1},
			{ID: "api:src/components/Card/helpers.ts:fmt/0", Name: "fmt", File: "src/components/Card/helpers.ts", Line: 1},
		}}}
	if err := s.ImportBundle(context.Background(), b); err != nil {
		t.Fatal(err)
	}
	q, err := New(context.Background(), s, "")
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	for ref, want := range map[string]string{
		"Server.Handle":                   "api:internal/server.Server.Handle/2",
		"Server.Handle/2":                 "api:internal/server.Server.Handle/2",
		"server.Client.Handle":            "api:internal/server.Client.Handle/2",
		"internal/server.Client.Handle/2": "api:internal/server.Client.Handle/2",
		"Card":                            "api:src/components/Card/index.tsx:Card/0",
	} {
		e, err := q.Resolve(ctx, ref)
		if err != nil || e.ID != want {
			t.Errorf("Resolve(%q) = %v, %v; want %s", ref, e, err, want)
		}
	}
}
