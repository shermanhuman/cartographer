package server

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/shermanhuman/cartographer/internal/testfixture"
)

// GET /api/start lists each repo's areas (contexts standing in where a
// repo has none), the tours and the domains, with their status.
func TestStartPage(t *testing.T) {
	dir := testfixture.V2As(t, "v2", "snapshot-20261120T000000Z", "main")
	gen := `"generated":{"by":"cartographer:explain","at":"2026-12-01","snapshot":"s0","fingerprints":{}}`
	for name, body := range map[string]string{
		"area.json":     `{"annotations":[{"kind":"area","id":"area:admin:web","about":"area:admin:web","title":"Web","summary":"The admin web app.","members":["ctx:admin:AdminWeb.Router","ctx:admin:AdminWeb.SalesColdController"],` + gen + `}]}`,
		"tour.json":     `{"annotations":[{"kind":"journey","draft":true,"id":"tour:admin:route:AdminWeb.Router:POST /api/v1/sales/cold/check","about":"admin:route:AdminWeb.Router:POST /api/v1/sales/cold/check","title":"A cold check","steps":[{"id":"s1","title":"Route","cites":["admin:route:AdminWeb.Router:POST /api/v1/sales/cold/check"]}],` + gen + `}]}`,
		"overview.json": `{"annotations":[{"kind":"overview","id":"overview:admin","about":"project:v2","title":"V2","summary":"Admin and sales.",` + gen + `}]}`,
		"domain.json":   `{"annotations":[{"kind":"domain","id":"domain:admin:sales","about":"domain:admin:sales","title":"Sales","summary":"Cold calling.","steps":[{"id":"check","title":"A lead is checked","steps":[{"id":"s","title":"Checked","cites":["admin:AdminWeb.SalesColdController.check/2"]}]}],` + gen + `}]}`,
	} {
		p := filepath.Join(dir, "annotations", "admin", "generated", name)
		os.MkdirAll(filepath.Dir(p), 0o755)
		if err := os.WriteFile(p, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	srv := serverOver(t, dir)
	got := getJSON[obj](t, srv, "/api/start")
	repos := map[string]obj{}
	for _, r := range list(got["repos"]) {
		repos[asObj(r)["name"].(string)] = asObj(r)
	}
	admin := list(repos["admin"]["areas"])
	if len(admin) != 1 || asObj(admin[0])["id"] != "area:admin:web" || asObj(admin[0])["status"] != "generated" || asObj(admin[0])["stand_in"] != false {
		t.Errorf("admin areas %v", admin)
	}
	sales := list(repos["sales"]["areas"])
	if len(sales) == 0 || asObj(sales[0])["stand_in"] != true {
		t.Errorf("sales has no areas, so its contexts stand in: %v", sales)
	}
	if tours := list(got["tours"]); len(tours) != 1 || asObj(tours[0])["title"] != "A cold check" {
		t.Errorf("tours %v", tours)
	}
	if ds := list(got["domains"]); len(ds) != 1 || len(list(asObj(ds[0])["flows"])) != 1 {
		t.Errorf("domains %v", ds)
	}
	if ov := asObj(got["overview"]); ov["summary"] != "Admin and sales." || ov["status"] != "generated" {
		t.Errorf("overview %v", got["overview"])
	}
	// A1-6: a generated tour's steps carry its own status, never unreviewed.
	for _, a := range getJSON[[]obj](t, srv, "/api/annotations") {
		if a["id"] == "tour:admin:route:AdminWeb.Router:POST /api/v1/sales/cold/check" {
			if st := asObj(list(a["steps"])[0])["status"]; st != "generated" {
				t.Errorf("tour step status %v", st)
			}
		}
	}
	if asObj(got["coverage"])["explanations"] != float64(4) {
		t.Errorf("coverage %v", got["coverage"])
	}
}
