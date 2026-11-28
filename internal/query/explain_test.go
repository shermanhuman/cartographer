package query

import (
	"context"
	"strings"
	"testing"

	"github.com/shermanhuman/cartographer/internal/bundle"
	"github.com/shermanhuman/cartographer/internal/facts"
	"github.com/shermanhuman/cartographer/internal/store"
)

const ordersMod = "shop-app:Shop.Orders"

// newQWith imports the mini fixture with anns as its only annotations.
func newQWith(t *testing.T, anns ...bundle.Annotation) *Q {
	t.Helper()
	return newQEdit(t, nil, anns...)
}

func newQEdit(t *testing.T, edit func(*bundle.Bundle), anns ...bundle.Annotation) *Q {
	t.Helper()
	b, err := bundle.Read("../../testdata/workspace-mini/snapshot")
	if err != nil {
		t.Fatal(err)
	}
	if edit != nil {
		edit(b)
	}
	b.Annotations = anns
	s, err := store.Open(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { s.Close() })
	if err := s.ImportBundle(context.Background(), b); err != nil {
		t.Fatal(err)
	}
	q, err := New(context.Background(), s, "")
	if err != nil {
		t.Fatal(err)
	}
	return q
}

func genSummary(about, text string, stamps map[string]string) bundle.Annotation {
	return bundle.Annotation{Kind: "summary", ID: "summary:" + about, About: about, Title: about, Summary: text,
		Generated: &bundle.Generated{By: "cartographer:explain", At: "2026-12-01", Snapshot: "s0", Fingerprints: stamps}}
}

// map_find on a word found only in a summary returns the module it is
// about, not a separate entry for the explanation.
func TestFindSummaryWordReturnsModule(t *testing.T) {
	q := newQWith(t, genSummary(ordersMod, "Prices quotations for customers.", nil))
	out := render(t)(q.Find(context.Background(), "quotations", 0, 0))
	has(t, out, "1 result(s)", "MOD "+ordersMod)
	if strings.Contains(out, "ANN") || strings.Contains(out, "summary:shop") {
		t.Errorf("the explanation is its own hit:\n%s", out)
	}
}

func genArea(slug, summary string, members ...string) bundle.Annotation {
	id := "area:shop-app:" + slug
	return bundle.Annotation{Kind: "area", ID: id, About: id, Title: slug, Summary: summary, Members: members,
		Generated: &bundle.Generated{By: "cartographer:explain", At: "2026-12-01", Snapshot: "s0", Fingerprints: map[string]string{}}}
}

// Step 3: map_context takes an area id and lists its member contexts.
func TestContextAcceptsAreaID(t *testing.T) {
	q := newQWith(t, genArea("selling", "Orders and billing.", "ctx:shop-app:Shop.Orders", "ctx:shop-app:Shop.Billing"))
	out := render(t)(q.Context(context.Background(), "area:shop-app:selling"))
	has(t, out, `AREA area:shop-app:selling  "selling"`, "summary: Orders and billing.", "CTX ctx:shop-app:Shop.Orders", "MOD shop-app:Shop.Billing")
}

// Step 8 golden: map_entity, map_context and map_find carry the entity's
// own one-line summary (a function its module's, a context its area's),
// marked ⚠ when its code changed; without explanations the output is as
// before.
func TestToolsShowSummaries(t *testing.T) {
	ctx := context.Background()
	fp := func(q *Q, id string) string {
		v, _, err := (&store.Prints{Q: q.S.DB, Snapshot: q.Snapshot}).Get(ctx, id)
		if err != nil {
			t.Fatal(err)
		}
		return v
	}
	plain := newQWith(t)
	ordersFP := fp(plain, ordersMod)
	q := newQWith(t,
		genSummary(ordersMod, "Builds and prices orders.", map[string]string{ordersMod: ordersFP}),
		genSummary("shop-app:Shop.Billing", "Charges cards.", map[string]string{"shop-app:Shop.Billing": "old"}),
		genArea("selling", "Orders and billing.", "ctx:shop-app:Shop.Orders", "ctx:shop-app:Shop.Billing"))
	cases := []struct {
		name      string
		with, out func(*Q) string
	}{
		{"module", nil, func(q *Q) string { return render(t)(q.Show(ctx, ordersMod)) }},
		{"function", nil, func(q *Q) string { return render(t)(q.Show(ctx, "shop-app:Shop.Orders.create/2")) }},
		{"stale", nil, func(q *Q) string { return render(t)(q.Show(ctx, "shop-app:Shop.Billing")) }},
		{"context", nil, func(q *Q) string { return render(t)(q.Context(ctx, "ctx:shop-app:Shop.Orders")) }},
		{"find", nil, func(q *Q) string { return render(t)(q.Find(ctx, "orders", 0, 0)) }},
	}
	want := map[string][]string{
		"module":   {"MOD shop-app:Shop.Orders  lib/shop/orders.ex:1", "summary: Builds and prices orders."},
		"function": {"FN shop-app:Shop.Orders.create/2", "module summary: Builds and prices orders."},
		"stale":    {"summary ⚠ code changed since it was written: Charges cards."},
		"context":  {"CTX ctx:shop-app:Shop.Orders", "area area:shop-app:selling: Orders and billing."},
		"find":     {"MOD shop-app:Shop.Orders  lib/shop/orders.ex:1  — Builds and prices orders."},
	}
	for _, c := range cases {
		got := c.out(q)
		has(t, got, want[c.name]...)
		before := c.out(plain)
		if strings.Contains(before, "summary") || strings.Contains(before, " — ") {
			t.Errorf("%s without explanations shows one:\n%s", c.name, before)
		}
		// Each line the explanations add is the only difference.
		if extra := len(strings.Split(got, "\n")) - len(strings.Split(before, "\n")); extra > 2 {
			t.Errorf("%s: %d extra lines:\n%s", c.name, extra, got)
		}
	}
}

// A1-4: an event handler (function|event) is an entity: its summary's
// words find it, and map_entity shows its summary.
func TestHandlerSummaryFoundAndShown(t *testing.T) {
	ctx := context.Background()
	ctrl := "shop-app:ShopWeb.OrderController.create/2"
	q := newQEdit(t, func(b *bundle.Bundle) {
		for _, d := range b.Facts {
			if d.Repo == "shop-app" {
				d.EventHandlers = append(d.EventHandlers, facts.EventHandler{Function: ctrl, Event: "save", Source: "head", Line: 3})
			}
		}
	}, genSummary(ctrl+"|save", "Saves the draft quotation.", nil))
	has(t, render(t)(q.Find(ctx, "quotation", 0, 0)), "EVENT "+ctrl+"|save", "— Saves the draft quotation.")
	has(t, render(t)(q.Show(ctx, ctrl+"|save")), "summary: Saves the draft quotation.", `event "save", taken by `+ctrl)
}
