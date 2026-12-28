package store

import (
	"context"
	"database/sql"
	"testing"

	"github.com/shermanhuman/cartographer/internal/bundle"
	"github.com/shermanhuman/cartographer/internal/facts"
)

const (
	orders  = "shop-app:Shop.Orders"
	billing = "shop-app:Shop.Billing"
)

// importWith imports the mini fixture with anns as its annotations, after
// edit changes its facts; it returns the store and the snapshot id.
func importWith(t *testing.T, edit func(*bundle.Bundle), anns ...bundle.Annotation) (*Store, string) {
	t.Helper()
	b, err := bundle.Read(mini)
	if err != nil {
		t.Fatal(err)
	}
	if edit != nil {
		edit(b)
	}
	b.Annotations = anns
	s, err := Open(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { s.Close() })
	if err := s.ImportBundle(context.Background(), b); err != nil {
		t.Fatal(err)
	}
	return s, b.Manifest.ID
}

func printOf(t *testing.T, s *Store, sid, id string) string {
	t.Helper()
	fp, ok, err := (&Prints{Q: s.DB, Snapshot: sid}).Get(context.Background(), id)
	if err != nil || !ok {
		t.Fatalf("%s: %v %v", id, ok, err)
	}
	return fp
}

func summary(about, fp string, cites ...string) bundle.Annotation {
	return bundle.Annotation{Kind: "summary", ID: "summary:" + about, About: about, Summary: "Prices quotations for customers.", Cites: cites,
		Generated: &bundle.Generated{By: "cartographer:explain", At: "2026-12-01", Snapshot: "s1", Fingerprints: map[string]string{about: fp}}}
}

func statusOf(t *testing.T, s *Store, id string) string {
	t.Helper()
	var st string
	if err := s.DB.QueryRow(`SELECT status FROM annotations WHERE id = ?`, id).Scan(&st); err != nil {
		t.Fatal(err)
	}
	return st
}

// setFingerprint changes one function's fingerprint in the bundle's facts.
func setFingerprint(id, fp string) func(*bundle.Bundle) {
	return func(b *bundle.Bundle) {
		for _, d := range b.Facts {
			for i := range d.Functions {
				if d.Functions[i].ID == id {
					d.Functions[i].Fingerprint = fp
				}
			}
		}
	}
}

// A module summary is generated while its functions are as written; it
// goes stale when one of them changes, and not when another module's does.
func TestModuleSummaryStaleness(t *testing.T) {
	s, sid := importWith(t, nil)
	fp := printOf(t, s, sid, orders)
	cases := []struct {
		what string
		edit func(*bundle.Bundle)
		want string
	}{
		{"unchanged", nil, StatusGenerated},
		{"its function changed", setFingerprint("shop-app:Shop.Orders.create/2", "h2-edited"), StatusStale},
		{"its own code calls something", func(b *bundle.Bundle) {
			d := b.Facts[0]
			d.Functions = append(d.Functions, facts.Function{ID: orders + ".(top)/0", Module: orders, Name: "(top)", Kind: "top", File: d.Functions[0].File})
		}, StatusGenerated},
		{"another module's function changed", setFingerprint("shop-app:Shop.Billing.charge/2", "h3-edited"), StatusGenerated},
	}
	for _, c := range cases {
		s, _ := importWith(t, c.edit, summary(orders, fp))
		if got := statusOf(t, s, "summary:"+orders); got != c.want {
			t.Errorf("%s: status %q, want %q", c.what, got, c.want)
		}
	}
	// A vanished cite makes it stale too; review stamps play no part.
	s, _ = importWith(t, nil, summary(orders, fp, "shop-app:Gone.fun/0"))
	if got := statusOf(t, s, "summary:"+orders); got != StatusStale {
		t.Errorf("vanished cite: %q", got)
	}
}

// A generated item never takes "reviewed" from today's code, and is no
// search entity of its own: its summary words find the module.
func TestGeneratedNotReviewedAndIndexedOnAbout(t *testing.T) {
	s, sid := importWith(t, nil)
	fp := printOf(t, s, sid, orders)
	s, _ = importWith(t, nil, summary(orders, fp, "shop-app:Shop.Orders.create/2"))
	if got := statusOf(t, s, "summary:"+orders); got != StatusGenerated {
		t.Fatalf("status %q", got)
	}
	var ids []string
	rows, err := s.DB.Query(`SELECT id FROM entities WHERE entities MATCH 'words : quotations'`)
	if err != nil {
		t.Fatal(err)
	}
	for rows.Next() {
		var id string
		rows.Scan(&id)
		ids = append(ids, id)
	}
	rows.Close()
	if len(ids) != 1 || ids[0] != orders {
		t.Fatalf("summary word hits %v, want only %s", ids, orders)
	}
}

// An event handler is citable as function|event, and an area by its id
// (with its members).
func TestHandlerRouteAndAreaCites(t *testing.T) {
	ctrl := "shop-app:ShopWeb.OrderController.create/2"
	withHandler := func(b *bundle.Bundle) {
		for _, d := range b.Facts {
			if d.Repo == "shop-app" {
				d.EventHandlers = append(d.EventHandlers, facts.EventHandler{Function: ctrl, Event: "save", Source: "head", Line: 3})
			}
		}
	}
	area := bundle.Annotation{Kind: "area", ID: "area:shop-app:orders", About: "area:shop-app:orders", Title: "Orders", Summary: "Order taking.",
		Members: []string{"ctx:shop-app:Shop.Orders"}, Generated: &bundle.Generated{By: "x", At: "2026-12-01", Snapshot: "s1", Fingerprints: map[string]string{}}}
	note := bundle.Annotation{Kind: "summary", ID: "summary:" + ctrl + "|save", About: ctrl + "|save", Summary: "Saves the form.",
		Cites: []string{"area:shop-app:orders"}, Generated: &bundle.Generated{By: "x", At: "2026-12-01", Snapshot: "s1", Fingerprints: map[string]string{}}}
	s, sid := importWith(t, withHandler, area, note)
	for _, id := range []string{area.ID, note.ID} {
		if got := statusOf(t, s, id); got != StatusGenerated {
			t.Errorf("%s: %q", id, got)
		}
	}
	p := &Prints{Q: s.DB, Snapshot: sid, Areas: map[string][]string{area.About: area.Members}}
	for id, want := range map[string]bool{ctrl + "|save": true, ctrl + "|other": false, area.About: true, "area:shop-app:none": false} {
		if ok, err := p.Known(context.Background(), id); err != nil || ok != want {
			t.Errorf("%s known %v (%v), want %v", id, ok, err, want)
		}
	}
	// Without the handler the summary's subject is gone: stale.
	s, _ = importWith(t, nil, area, note)
	if got := statusOf(t, s, note.ID); got != StatusStale {
		t.Errorf("handler gone: %q", got)
	}
}

// A1-3: an area listing itself among its members neither loops nor
// counts as fresh; only contexts are members.
func TestAreaNamingItselfIsStale(t *testing.T) {
	self := bundle.Annotation{Kind: "area", ID: "area:shop-app:loop", About: "area:shop-app:loop", Title: "Loop", Summary: "x",
		Members: []string{"area:shop-app:loop"}, Generated: &bundle.Generated{By: "x", At: "2026-12-01", Snapshot: "s1", Fingerprints: map[string]string{}}}
	s, _ := importWith(t, nil, self)
	if got := statusOf(t, s, self.ID); got != StatusStale {
		t.Fatalf("self-member area: %q", got)
	}
}

// R1-m5: route, table and file fingerprints follow what they stand for:
// a route its handler's code, a table its columns, a file its functions.
func TestRouteTableFileFingerprints(t *testing.T) {
	ctx := context.Background()
	ctrl := "shop-app:ShopWeb.OrderController.create/2"
	withRoute := func(fp string) func(*bundle.Bundle) {
		return func(b *bundle.Bundle) {
			setFingerprint(ctrl, fp)(b)
			for _, d := range b.Facts {
				if d.Repo == "shop-app" {
					d.Routes = []facts.Route{{ID: "shop-app:route:POST /orders", Method: "POST", Path: "/orders", Handler: ctrl, File: "lib/shop_web/order_controller.ex"}}
				}
				for i := range d.Tables {
					if d.Tables[i].ID == "public.orders" && fp != "h1" {
						d.Tables[i].Columns = append(d.Tables[i].Columns, facts.Column{Name: "note", Type: "text"})
					}
				}
			}
		}
	}
	a, sa := importWith(t, withRoute("h1"))
	b, sb := importWith(t, withRoute("h1-edited"))
	for _, id := range []string{"shop-app:route:POST /orders", "public.orders", "file:shop-app:lib/shop_web/order_controller.ex"} {
		pa, oka, _ := (&Prints{Q: a.DB, Snapshot: sa}).Get(ctx, id)
		pb, okb, _ := (&Prints{Q: b.DB, Snapshot: sb}).Get(ctx, id)
		if !oka || !okb || pa == pb {
			t.Errorf("%s: %q (%v) then %q (%v), want two different fingerprints", id, pa, oka, pb, okb)
		}
	}
}

type countingQ struct {
	Querier
	n int
}

func (c *countingQ) QueryContext(ctx context.Context, q string, args ...any) (*sql.Rows, error) {
	c.n++
	return c.Querier.QueryContext(ctx, q, args...)
}

func (c *countingQ) QueryRowContext(ctx context.Context, q string, args ...any) *sql.Row {
	c.n++
	return c.Querier.QueryRowContext(ctx, q, args...)
}

// R1-m1 / A1-11: module and context fingerprints come from one load, not
// a query per module.
func TestModuleFingerprintsLoadOnce(t *testing.T) {
	s, sid := importWith(t, nil)
	cq := &countingQ{Querier: s.DB}
	p := &Prints{Q: cq, Snapshot: sid}
	for _, id := range []string{orders, billing, "shop-app:ShopWeb.OrderController", "ctx:shop-app:Shop.Orders", "ctx:shop-app:Shop.Billing"} {
		if _, ok, err := p.Get(context.Background(), id); err != nil || !ok {
			t.Fatalf("%s: %v %v", id, ok, err)
		}
	}
	if cq.n > 2 {
		t.Fatalf("%d queries for five module and context fingerprints, want the 2 of one load", cq.n)
	}
}

// A1-7 / R1-m5: a generated file bundle.Read skipped is noted at import.
func TestSkippedGeneratedFileIsNoted(t *testing.T) {
	s, _ := importWith(t, func(b *bundle.Bundle) {
		b.Skipped = []bundle.Skipped{{File: "shop-app/generated/bad.json", Reason: "unexpected end of JSON input"}}
	})
	if n := count(t, s, `SELECT count(*) FROM notes WHERE kind = 'explanation_skipped' AND repo = 'shop-app' AND file = 'shop-app/generated/bad.json'`); n != 1 {
		t.Fatalf("%d notes", n)
	}
}
