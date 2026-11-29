package export

import (
	"context"
	"net/http"
	"net/http/httptest"
	"net/url"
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
	explainEvent  = explainCheck + "|save"
)

// explainedFixture is the v2 fixture with written explanations as a build
// copies them: an overview, an area, a tour, a domain whose step cites the
// controller's check/2, and a module summary written against other code
// (stale).
func explainedFixture(t *testing.T) string {
	t.Helper()
	dir := testfixture.V2As(t, "v2", "snapshot-20261120T000000Z", "main")
	// A LiveView-style event handler on check/2 (facts and snapshot format 3).
	for name, edit := range map[string][2]string{
		"manifest.json":    {`"snapshot_format": 2`, `"snapshot_format": 3`},
		"facts/admin.json": {`"facts_version": 2`, `"facts_version": 3, "event_handlers": [{"function": "` + explainCheck + `", "event": "save", "source": "head", "line": 5}]`},
	} {
		p := filepath.Join(dir, name)
		b, err := os.ReadFile(p)
		if err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(string(b), edit[0]) {
			t.Fatalf("%s lacks %s", name, edit[0])
		}
		os.WriteFile(p, []byte(strings.Replace(string(b), edit[0], edit[1], 1)), 0o644)
	}
	gen := func(fps string) string {
		return `"generated":{"by":"cartographer:explain","at":"2026-12-01","snapshot":"s0","fingerprints":{` + fps + `}}`
	}
	for name, body := range map[string]string{
		// The overview's body is hostile: it must show as text.
		"overview.json": `{"annotations":[{"kind":"overview","id":"overview:admin","about":"project:v2","title":"Cold calling","summary":"Sales asks admin before it calls a lead.","body":"<img src=x onerror=\"window.pwned=1\"> is not markup.",` + gen("") + `}]}`,
		"area.json":     `{"annotations":[{"kind":"area","id":"area:admin:web","about":"area:admin:web","title":"Admin web","summary":"The admin app's HTTP side.","body":"Routes and the cold check.","members":["ctx:admin:AdminWeb.Router","ctx:admin:AdminWeb.SalesColdController"],` + gen(`"ctx:admin:AdminWeb.Router":"old"`) + `}]}`,
		"tour2.json":    `{"annotations":[{"kind":"journey","draft":true,"id":"tour:` + explainEvent + `","about":"` + explainEvent + `","title":"A verdict is saved","summary":"From the form event to the check.","steps":[{"id":"s1","title":"The form sends save","cites":["` + explainEvent + `"]},{"id":"s2","title":"The check","cites":["` + explainCheck + `"]}],` + gen(`"`+explainCheck+`":"old"`) + `}]}`,
		"event.json":    `{"annotations":[{"kind":"summary","id":"summary:` + explainEvent + `","about":"` + explainEvent + `","title":"save","summary":"Saves a lead's verdict.",` + gen("") + `}]}`,
		"tour.json":     `{"annotations":[{"kind":"journey","draft":true,"id":"tour:` + explainRoute + `","about":"` + explainRoute + `","title":"A lead is checked","summary":"From the route to the controller.","steps":[{"id":"s1","title":"The route","cites":["` + explainRoute + `"]},{"id":"s2","title":"The check","cites":["` + explainCheck + `"]}],` + gen("") + `}]}`,
		"domain.json":   `{"annotations":[{"kind":"domain","id":"domain:admin:sales","about":"domain:admin:sales","title":"Sales","summary":"Cold calling.","steps":[{"id":"check","title":"A lead is checked before a call","steps":[{"id":"ask","title":"Admin decides","cites":["` + explainCheck + `"]}]}],` + gen(`"`+explainCheck+`":"old"`) + `}]}`,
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

	// open loads a page and waits until it has rendered. It goes through
	// about:blank first: a change of hash alone doesn't reload the page, so
	// body.dataset.ready would still be set from the page before.
	open := func(query, hash string) {
		t.Helper()
		if err := chromedp.Do(tctx, chromedp.Navigate("about:blank")); err != nil {
			t.Fatal(err)
		}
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

	// With explanations the map lands on Start here (R3-M4).
	open("?theme=dark", "")
	if hidden := evalStr(t, tctx, `String(document.querySelector("#start-host").hidden)`); hidden != "false" {
		t.Fatalf("the map didn't land on Start here")
	}
	page := evalStr(t, tctx, `document.querySelector("#start-host").innerText`)
	for _, want := range []string{"Cold calling", "Sales asks admin before it calls a lead.", "Read first", "A lead is checked", "Admin web", "The admin app's HTTP side.", "Business", "Sales", "sales"} {
		if !strings.Contains(page, want) {
			t.Errorf("Start here lacks %q:\n%s", want, page)
		}
	}
	if strings.Contains(strings.ToLower(page), "not reviewed") || strings.Contains(page, "AI") {
		t.Errorf("Start here carries a review or AI label:\n%s", page)
	}
	// Hostile prose shows as text and runs nothing.
	if !strings.Contains(page, `<img src=x onerror="window.pwned=1"> is not markup.`) || evalStr(t, tctx, `String(window.pwned)`) != "undefined" {
		t.Errorf("the overview's markup was interpreted:\n%s", page)
	}
	// ⚠ on the stale tour, domain and area cards, not on the fresh tour.
	for sel, want := range map[string]bool{
		`[data-view="tour:` + explainEvent + `"]`: true, `[data-view="tour:` + explainRoute + `"]`: false,
		`[data-business="domain:admin:sales"]`: true, `[data-select="area:admin:web"]`: true,
	} {
		got := evalStr(t, tctx, `String(Boolean(document.querySelector('#start-host `+sel+` .stale-mark')))`)
		if got != map[bool]string{true: "true", false: "false"}[want] {
			t.Errorf("%s: stale mark %s, want %v", sel, got, want)
		}
	}
	// R3-n1: the ⚠ is an image to assistive technology.
	if got := evalStr(t, tctx, `document.querySelector("#start-host .stale-mark").getAttribute("role")||""`); got != "img" {
		t.Errorf("stale mark role %q", got)
	}
	// System overview lists no generated tour (R3-M3).
	open("?theme=dark", "view=home")
	if got := evalStr(t, tctx, `document.querySelector("#journeys").innerText`); strings.Contains(got, "A verdict is saved") || strings.Contains(got, "A lead is checked") {
		t.Errorf("System overview lists generated tours: %q", got)
	}
	// A tour starting at an event handler opens its function, naming the event (R3-M1).
	open("?theme=dark", "view="+url.QueryEscape("tour:"+explainEvent))
	tour := evalStr(t, tctx, `document.querySelector("#journey-host").innerText`)
	if strings.Contains(tour, "not in this snapshot") || !strings.Contains(tour, "event “save”") || !strings.Contains(tour, "⚠ The code changed since this was written") {
		t.Errorf("the handler tour:\n%s", tour)
	}
	shot("tour-night")
	// R3-n2: a generated tour's header names a tour, not a review.
	if got := evalStr(t, tctx, `document.querySelector("#map-type").textContent`); got != "PINNED SNAPSHOT · TOUR IN CALL ORDER" {
		t.Errorf("tour header %q", got)
	}
	// The function's inspector shows its handler's summary (R3-M2).
	open("?theme=dark", "view=entity&entity="+explainCheck+"&focus="+explainCheck)
	if got := evalStr(t, tctx, `document.querySelector("#inspector-content").innerText`); !strings.Contains(got, "EVENT “SAVE”") && !strings.Contains(got, "Event “save”") || !strings.Contains(got, "Saves a lead's verdict.") {
		t.Errorf("check/2 inspector lacks the handler summary:\n%s", got)
	}
	// The area's inspector shows its body and why it is stale (R3-m2).
	open("?theme=dark", "view=start&focus=area:admin:web")
	if got := evalStr(t, tctx, `document.querySelector("#inspector-content").innerHTML`); !strings.Contains(got, "Routes and the cold check.") || !strings.Contains(got, "changed: ctx:admin:AdminWeb.Router") {
		t.Errorf("area inspector:\n%s", got)
	}
	open("?theme=dark", "view=start")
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
	// R3-n1: the selected flow is the current item.
	if got := evalStr(t, tctx, `(document.querySelector('#business-host [aria-current="page"]')||{}).textContent||""`); !strings.Contains(got, "A lead is checked before a call") {
		t.Errorf("business aria-current on %q", got)
	}

	// The stale module summary carries ⚠ in its own inspector and in its
	// function's (as the module summary).
	for _, id := range []string{explainModule, explainCheck} {
		open("?theme=dark", "view=entity&entity="+id+"&focus="+id)
		got := evalStr(t, tctx, `[...document.querySelectorAll("#inspector-content .explanation")].map(x => x.innerText).join("\n")`)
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

// Without explanations the map still lands on System overview (R3-M4), and
// a failing /api/start shows an error, not "no explanations" (R3-m4).
func TestExplainDefaultsAndErrors(t *testing.T) {
	needChrome(t)
	chrome, _ := FindChrome()
	s, err := store.Open(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { s.Close() })
	ctx := context.Background()
	if _, err := s.Import(ctx, testfixture.V2As(t, "v2", "snapshot-20261120T000000Z", "main")); err != nil {
		t.Fatal(err)
	}
	h := server.New(server.Options{Store: s, Version: "test"})
	fail := false
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if fail && r.URL.Path == "/api/start" {
			http.Error(w, `{"error":"boom"}`, http.StatusInternalServerError)
			return
		}
		h.ServeHTTP(w, r)
	}))
	t.Cleanup(srv.Close)
	opts := append(slices.Clone(chromedp.DefaultExecAllocatorOptions[:]), chromedp.ExecPath(chrome))
	if runtime.GOOS == "linux" && os.Geteuid() == 0 {
		opts = append(opts, chromedp.NoSandbox)
	}
	actx, cancelAlloc := chromedp.NewExecAllocator(ctx, opts...)
	defer cancelAlloc()
	cctx, cancel := chromedp.NewContext(actx, chromedp.WithErrorf(func(string, ...any) {}))
	defer cancel()
	tctx, cancelT := context.WithTimeout(cctx, 60*time.Second)
	defer cancelT()
	open := func(hash string) {
		t.Helper()
		if err := chromedp.Do(tctx, chromedp.Navigate("about:blank")); err != nil {
			t.Fatal(err)
		}
		if err := chromedp.Do(tctx, chromedp.Navigate(srv.URL+"/#"+hash)); err != nil {
			t.Fatal(err)
		}
		waitFor(t, tctx, `document.body.dataset.ready === "1"`)
	}
	open("")
	if got := evalStr(t, tctx, `String(document.querySelector("#start-host").hidden)`); got != "true" {
		t.Errorf("with no explanations the map opened Start here")
	}
	open("view=start")
	if got := evalStr(t, tctx, `document.querySelector("#start-host").innerText`); !strings.Contains(got, "/cartographer:explain") {
		t.Errorf("the empty Start here doesn't say how to write explanations:\n%s", got)
	}
	fail = true
	if err := chromedp.Do(tctx, chromedp.Navigate("about:blank")); err != nil {
		t.Fatal(err)
	}
	open("view=start")
	if got := evalStr(t, tctx, `document.querySelector("#start-host").innerText`); !strings.Contains(got, "could not be loaded") {
		t.Errorf("a failing /api/start shows:\n%s", got)
	}
}
