package export

import (
	"context"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/chromedp/chromedp"

	"github.com/shermanhuman/cartographer/internal/server"
	"github.com/shermanhuman/cartographer/internal/store"
	"github.com/shermanhuman/cartographer/internal/testfixture"
)

const (
	explainRoute  = "admin:route:AdminWeb.Router:POST /api/v1/sales/cold/check"
	explainCheck  = "admin:AdminWeb.SalesColdController.check/2"
	explainModule = "admin:AdminWeb.SalesColdController"
)

// explainedFixture is the v2 fixture with written explanations as a build
// copies them: an overview, an area, a tour, a domain whose step cites the
// controller's check/2, and a module summary written against other code
// (stale).
func explainedFixture(t *testing.T) string {
	t.Helper()
	dir := testfixture.V2As(t, "v2", "snapshot-20261120T000000Z", "main")
	gen := func(fps string) string {
		return `"generated":{"by":"cartographer:explain","at":"2026-12-01","snapshot":"s0","fingerprints":{` + fps + `}}`
	}
	for name, body := range map[string]string{
		"overview.json": `{"annotations":[{"kind":"overview","id":"overview:admin","about":"project:v2","title":"Cold calling","summary":"Sales asks admin before it calls a lead.",` + gen("") + `}]}`,
		"area.json":     `{"annotations":[{"kind":"area","id":"area:admin:web","about":"area:admin:web","title":"Admin web","summary":"The admin app's HTTP side.","members":["ctx:admin:AdminWeb.Router","ctx:admin:AdminWeb.SalesColdController"],` + gen("") + `}]}`,
		"tour.json":     `{"annotations":[{"kind":"journey","draft":true,"id":"tour:` + explainRoute + `","about":"` + explainRoute + `","title":"A lead is checked","summary":"From the route to the controller.","steps":[{"id":"s1","title":"The route","cites":["` + explainRoute + `"]},{"id":"s2","title":"The check","cites":["` + explainCheck + `"]}],` + gen("") + `}]}`,
		"domain.json":   `{"annotations":[{"kind":"domain","id":"domain:admin:sales","about":"domain:admin:sales","title":"Sales","summary":"Cold calling.","steps":[{"id":"check","title":"A lead is checked before a call","steps":[{"id":"ask","title":"Admin decides","cites":["` + explainCheck + `"]}]}],` + gen("") + `}]}`,
		"summary.json":  `{"annotations":[{"kind":"summary","id":"summary:` + explainModule + `","about":"` + explainModule + `","title":"Cold check","summary":"Answers whether a lead may be called.",` + gen(`"`+explainModule+`":"old"`) + `}]}`,
	} {
		p := filepath.Join(dir, "annotations", "admin", "generated", name)
		os.MkdirAll(filepath.Dir(p), 0o755)
		if err := os.WriteFile(p, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	return dir
}

// Step 7: Start here lists the overview, areas and tours; a Business step
// opens its function; a stale summary shows ⚠ at the top of the module's
// inspector and its function's.
func TestExplainPagesInTheBrowser(t *testing.T) {
	needChrome(t)
	chrome, _ := FindChrome()
	s, err := store.Open(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { s.Close() })
	ctx := context.Background()
	if _, err := s.Import(ctx, explainedFixture(t)); err != nil {
		t.Fatal(err)
	}
	srv := httptest.NewServer(server.New(server.Options{Store: s, Version: "test"}))
	t.Cleanup(srv.Close)

	opts := append(slices.Clone(chromedp.DefaultExecAllocatorOptions[:]), chromedp.ExecPath(chrome), chromedp.WindowSize(1440, 900))
	if runtime.GOOS == "linux" && os.Geteuid() == 0 {
		opts = append(opts, chromedp.NoSandbox)
	}
	actx, cancelAlloc := chromedp.NewExecAllocator(ctx, opts...)
	defer cancelAlloc()
	cctx, cancel := chromedp.NewContext(actx, chromedp.WithErrorf(func(string, ...any) {}))
	defer cancel()
	tctx, cancelT := context.WithTimeout(cctx, 60*time.Second)
	defer cancelT()

	// open loads a page and waits until it has rendered.
	open := func(query, hash string) {
		t.Helper()
		if err := chromedp.Do(tctx, chromedp.Navigate(srv.URL+"/"+query+"#"+hash)); err != nil {
			t.Fatal(err)
		}
		waitFor(t, tctx, `document.body.dataset.ready === "1" && !document.querySelector("#inspector-content").textContent.includes("Loading")`)
	}
	shot := func(name string) {
		dir := os.Getenv("CARTOGRAPHER_SHOTS")
		if dir == "" {
			return
		}
		time.Sleep(300 * time.Millisecond)
		if png, err := chromedp.Run(tctx, chromedp.FullScreenshot(90)); err == nil {
			os.WriteFile(filepath.Join(dir, name+".png"), png, 0o644)
		}
	}

	open("?theme=dark", "view=start")
	page := evalStr(t, tctx, `document.querySelector("#start-host").innerText`)
	for _, want := range []string{"Cold calling", "Sales asks admin before it calls a lead.", "Read first", "A lead is checked", "Admin web", "The admin app's HTTP side.", "Business", "Sales", "sales"} {
		if !strings.Contains(page, want) {
			t.Errorf("Start here lacks %q:\n%s", want, page)
		}
	}
	if strings.Contains(strings.ToLower(page), "not reviewed") || strings.Contains(page, "AI") {
		t.Errorf("Start here carries a review or AI label:\n%s", page)
	}
	shot("start-night")
	open("?theme=light", "view=start")
	shot("start-day")

	// Business: the step's cite opens its function.
	open("?theme=dark", "view=business")
	shot("business-night")
	if got := evalStr(t, tctx, `document.querySelector("#business-host").innerText`); !strings.Contains(got, "A lead is checked before a call") || !strings.Contains(got, "Admin decides") {
		t.Fatalf("Business page:\n%s", got)
	}
	evalStr(t, tctx, `(document.querySelector('#business-host [data-go="`+explainCheck+`"]').click(), "")`)
	waitFor(t, tctx, `decodeURIComponent(location.hash).includes("entity=`+explainCheck+`")`)
	open("?theme=light", "view=business")
	shot("business-day")

	// The stale module summary carries ⚠ in its own inspector and in its
	// function's (as the module summary).
	for _, id := range []string{explainModule, explainCheck} {
		open("?theme=dark", "view=entity&entity="+id+"&focus="+id)
		got := evalStr(t, tctx, `(document.querySelector("#inspector-content .explanation")||{}).innerText||""`)
		if !strings.Contains(got, "Answers whether a lead may be called.") || !strings.Contains(got, "⚠") {
			t.Errorf("%s inspector summary %q, want the summary with ⚠", id, got)
		}
	}
	shot("inspector-night")
	open("?theme=light", "view=entity&entity="+explainModule+"&focus="+explainModule)
	shot("inspector-day")
}

func waitFor(t *testing.T, ctx context.Context, cond string) {
	t.Helper()
	for deadline := time.Now().Add(10 * time.Second); time.Now().Before(deadline); time.Sleep(50 * time.Millisecond) {
		if ok, err := chromedp.Run(ctx, chromedp.Evaluate[bool](cond)); err == nil && ok {
			return
		}
	}
	t.Fatalf("timed out waiting for %s", cond)
}
