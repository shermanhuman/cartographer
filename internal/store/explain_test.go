package store

import (
	"context"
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
