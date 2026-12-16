package main

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"testing"

	"github.com/shermanhuman/cartographer/internal/explain"
	"github.com/shermanhuman/cartographer/internal/facts"
	"github.com/shermanhuman/cartographer/internal/project"
)

// The two-repo explain fixture, workspace "two": shop (Elixir-like: a
// route, a LiveView handler, three source modules and a test module) and
// engine (Rust-like: no routes or handlers, so entry points are candidates).
const (
	sOrders  = "shop:Shop.Orders"
	sBilling = "shop:Shop.Billing"
	sCtrl    = "shop:ShopWeb.OrderController"
	sLive    = "shop:ShopWeb.OrderLive"
	sTest    = "shop:Shop.OrdersTest"
	eRender  = "engine:core::render"
	route    = "shop:route:POST /orders"
	handler  = "shop:ShopWeb.OrderLive.handle_event/3|save"
)

func fn(mod, name string, arity int, fp, file string) facts.Function {
	return facts.Function{ID: mod + "." + name + "/" + itoa(arity), Module: mod, Name: name, Arity: arity, MinArity: arity, File: file, Line: 1, Fingerprint: fp}
}

func itoa(n int) string { return strconv.Itoa(n) }

// twoRepoSnapshot writes the fixture as snapshot id with Shop.Orders.create's
// fingerprint createFP, and returns its directory.
func twoRepoSnapshot(t *testing.T, id, createFP string) string {
	t.Helper()
	return twoRepoSnapshotEdit(t, id, createFP, nil)
}

// twoRepoSnapshotEdit is twoRepoSnapshot with edit applied to the facts.
func twoRepoSnapshotEdit(t *testing.T, id, createFP string, edit func(shop, engine *facts.Doc)) string {
	t.Helper()
	dir := t.TempDir()
	call := func(from, to string) facts.Call {
		return facts.Call{From: from, To: to, Kind: "remote", Precision: "precise"}
	}
	shop := &facts.Doc{FactsVersion: 3, Producer: facts.Producer{Name: "test", Version: "1"}, Repo: "shop", Revision: strings.Repeat("a", 40),
		Files: []facts.File{
			{Path: "lib/orders.ex", Language: "elixir", Category: "source"}, {Path: "lib/billing.ex", Language: "elixir", Category: "source"},
			{Path: "lib/ctrl.ex", Language: "elixir", Category: "source"}, {Path: "lib/live.ex", Language: "elixir", Category: "source"},
			{Path: "lib/router.ex", Language: "elixir", Category: "source"}, {Path: "test/orders_test.exs", Language: "elixir", Category: "test"},
		},
		Modules: []facts.Module{
			{ID: sOrders, Name: "Shop.Orders", File: "lib/orders.ex"}, {ID: sBilling, Name: "Shop.Billing", File: "lib/billing.ex"},
			{ID: sCtrl, Name: "ShopWeb.OrderController", File: "lib/ctrl.ex"}, {ID: sLive, Name: "ShopWeb.OrderLive", File: "lib/live.ex"},
			{ID: sTest, Name: "Shop.OrdersTest", File: "test/orders_test.exs"},
		},
		Functions: []facts.Function{
			fn(sOrders, "create", 2, createFP, "lib/orders.ex"), fn(sOrders, "total", 1, "o2", "lib/orders.ex"),
			fn(sBilling, "charge", 2, "b1", "lib/billing.ex"), fn(sCtrl, "create", 2, "c1", "lib/ctrl.ex"),
			fn(sLive, "handle_event", 3, "l1", "lib/live.ex"), fn(sTest, "test_create", 1, "t1", "test/orders_test.exs"),
		},
		Calls: []facts.Call{
			call(sCtrl+".create/2", sOrders+".create/2"), call(sOrders+".create/2", sBilling+".charge/2"),
			call(sOrders+".create/2", sOrders+".total/1"), call(sLive+".handle_event/3", sOrders+".create/2"),
			call(sTest+".test_create/1", sOrders+".create/2"),
		},
		Routes:        []facts.Route{{ID: route, Method: "POST", Path: "/orders", Handler: sCtrl + ".create/2", File: "lib/router.ex", Line: 3, Precision: "precise"}},
		EventHandlers: []facts.EventHandler{{Function: sLive + ".handle_event/3", Event: "save", Source: "head", Line: 4}},
	}
	engine := &facts.Doc{FactsVersion: 3, Producer: facts.Producer{Name: "test", Version: "1"}, Repo: "engine", Revision: strings.Repeat("b", 40),
		Files:   []facts.File{{Path: "src/render.rs", Language: "rust", Category: "source"}},
		Modules: []facts.Module{{ID: eRender, Name: "core::render", Namespace: []string{"core", "render"}, File: "src/render.rs"}},
		Functions: []facts.Function{
			fn(eRender, "main", 0, "m1", "src/render.rs"), fn(eRender, "draw", 1, "d1", "src/render.rs"),
			{ID: eRender + ".Frame[impl Display].fmt/2", Module: eRender, Name: "fmt", Arity: 2, MinArity: 2, File: "src/render.rs", Line: 9, Fingerprint: "f1"},
			fn(eRender, "anonymous@3:4", 0, "a1", "src/render.rs"),
		},
		Calls: []facts.Call{call(eRender+".main/0", eRender+".draw/1")},
	}
	if edit != nil {
		edit(shop, engine)
	}
	for name, d := range map[string]*facts.Doc{"shop": shop, "engine": engine} {
		writeJSON(t, filepath.Join(dir, "facts", name+".json"), d)
	}
	writeJSON(t, filepath.Join(dir, "manifest.json"), map[string]any{
		"snapshot_format": 3, "id": id, "created_at": "2026-12-0" + id[len(id)-1:] + "T00:00:00Z", "workspace": "two", "source": "main",
		"repos": []map[string]string{
			{"name": "engine", "url": "https://github.com/acme/engine", "revision": strings.Repeat("b", 40)},
			{"name": "shop", "url": "https://github.com/acme/shop", "revision": strings.Repeat("a", 40)},
		},
		"facts": []string{"facts/engine.json", "facts/shop.json"}, "contexts": map[string]int{"depth": 2},
	})
	return dir
}

func writeJSON(t *testing.T, p string, v any) {
	t.Helper()
	b, err := json.MarshalIndent(v, "", "  ")
	if err != nil {
		t.Fatal(err)
	}
	os.MkdirAll(filepath.Dir(p), 0o755)
	if err := os.WriteFile(p, b, 0o644); err != nil {
		t.Fatal(err)
	}
}

// explainWorld imports snapshot s1 and makes a worktree per repo.
type explainWorld struct {
	t            *testing.T
	db           string
	shop, engine string // worktrees
	dir          string
}

func newExplainWorld(t *testing.T) *explainWorld {
	t.Helper()
	x := &explainWorld{t: t, db: filepath.Join(t.TempDir(), "carto.db"), dir: t.TempDir()}
	t.Chdir(t.TempDir())
	cli(t, x.db, "import", twoRepoSnapshot(t, "snapshot-s1", "o1"))
	for name, p := range map[string]*string{"shop": &x.shop, "engine": &x.engine} {
		*p = filepath.Join(x.dir, name+"-explain")
		os.MkdirAll(*p, 0o755)
		gitIn(t, *p, "init", "-q", "-b", "explain/one")
		gitIn(t, *p, "remote", "add", "origin", "git@github.com:acme/"+name+".git")
	}
	return x
}

func (x *explainWorld) todo(args ...string) *explain.Todo {
	x.t.Helper()
	out := cli(x.t, x.db, append([]string{"explain", "todo", "two"}, args...)...)
	var td explain.Todo
	if err := json.Unmarshal([]byte(out), &td); err != nil {
		x.t.Fatalf("todo output: %v\n%s", err, out)
	}
	return &td
}

func abouts(td *explain.Todo) []string {
	var out []string
	for _, b := range td.Batches {
		for _, it := range b.Items {
			out = append(out, it.About)
		}
	}
	sort.Strings(out)
	return out
}

// add writes an add file holding batch's fingerprints and items, and runs
// explain add into worktree; it returns the output and error.
func (x *explainWorld) add(fps map[string]string, snapshot, worktree string, items ...map[string]any) (string, error) {
	x.t.Helper()
	p := filepath.Join(x.t.TempDir(), "batch.json")
	writeJSON(x.t, p, map[string]any{"workspace": "two", "snapshot": snapshot, "model": "test-model", "fingerprints": fps, "annotations": items})
	var out bytes.Buffer
	err := run(context.Background(), []string{"explain", "add", p, "--to", worktree, "--db", x.db}, &out)
	return out.String(), err
}

func (x *explainWorld) mustAdd(fps map[string]string, worktree string, items ...map[string]any) {
	x.t.Helper()
	if out, err := x.add(fps, "snapshot-s1", worktree, items...); err != nil {
		x.t.Fatalf("add: %v\n%s", err, out)
	}
}

func summaryOf(about string) map[string]any {
	return map[string]any{"kind": "summary", "about": about, "title": about, "summary": "Does " + about + "."}
}

func allFingerprints(td *explain.Todo) map[string]string {
	out := map[string]string{}
	for _, b := range td.Batches {
		for k, v := range b.Fingerprints {
			out[k] = v
		}
	}
	return out
}

var shopModules = []string{sBilling, sOrders, sTest, sCtrl, sLive}

// Step 2: todo lists every module; after add into one repo's worktree,
// todo --from both worktrees lists only the other repo's.
func TestExplainTodoAndAddAcrossWorktrees(t *testing.T) {
	x := newExplainWorld(t)
	td := x.todo("--kind", "summary")
	want := append(append([]string{}, shopModules...), eRender, route, handler)
	sort.Strings(want)
	var mods []string
	for _, b := range td.Batches {
		for _, it := range b.Items {
			mods = append(mods, it.About)
		}
		if b.Commit == "" || b.Snapshot != "snapshot-s1" {
			t.Errorf("batch %s/%s: commit %q snapshot %q", b.Kind, b.Repo, b.Commit, b.Snapshot)
		}
	}
	sort.Strings(mods)
	if strings.Join(mods, " ") != strings.Join(want, " ") {
		t.Fatalf("todo summaries %v, want %v", mods, want)
	}
	fps := allFingerprints(td)
	var items []map[string]any
	for _, m := range append(append([]string{}, shopModules...), route, handler) {
		items = append(items, summaryOf(m))
	}
	x.mustAdd(fps, x.shop, items...)
	td = x.todo("--kind", "summary", "--from", x.shop, "--from", x.engine)
	if got := abouts(td); strings.Join(got, " ") != eRender {
		t.Fatalf("after add into shop: todo lists %v, want only %s", got, eRender)
	}
	// Without --from the worktree's unmerged files don't count.
	if got := abouts(x.todo("--kind", "summary")); len(got) != len(want) {
		t.Errorf("without --from: %v", got)
	}
}

// Step 2: changing one function lists only its module and its area.
func TestExplainTodoAfterOneFunctionChanges(t *testing.T) {
	x := newExplainWorld(t)
	fps := allFingerprints(x.todo())
	var shopItems []map[string]any
	for _, m := range append(append([]string{}, shopModules...), route, handler) {
		shopItems = append(shopItems, summaryOf(m))
	}
	shopItems = append(shopItems,
		area("shop", "orders", "ctx:shop:Shop.Orders", "ctx:shop:Shop.Billing"),
		area("shop", "web", "ctx:shop:ShopWeb.OrderController", "ctx:shop:ShopWeb.OrderLive"),
		area("shop", "tests", "ctx:shop:Shop.OrdersTest"))
	x.mustAdd(fps, x.shop, shopItems...)
	x.mustAdd(fps, x.engine, summaryOf(eRender), area("engine", "render", "ctx:engine:core.render"))
	if got := abouts(x.todo("--kind", "summary,area", "--from", x.shop, "--from", x.engine)); len(got) != 0 {
		t.Fatalf("all written, todo lists %v", got)
	}
	cli(t, x.db, "import", twoRepoSnapshot(t, "snapshot-s2", "o1-edited"))
	got := abouts(x.todo("--kind", "summary,area", "--from", x.shop, "--from", x.engine))
	if strings.Join(got, " ") != "area:shop:orders "+sOrders {
		t.Fatalf("after Shop.Orders.create changed: todo lists %v, want its module and area", got)
	}
}

// Step 2: an add citing an id the map doesn't have is refused, naming it.
func TestExplainAddRefusesUnresolvedCite(t *testing.T) {
	x := newExplainWorld(t)
	item := summaryOf(sOrders)
	item["cites"] = []string{sOrders + ".create/2", "shop:Shop.Gone.fun/0"}
	out, err := x.add(nil, "snapshot-s1", x.shop, item)
	if err == nil || !strings.Contains(out, "refused summary:"+sOrders) || !strings.Contains(out, "shop:Shop.Gone.fun/0") {
		t.Fatalf("want a refusal naming the cite, got %v\n%s", err, out)
	}
	if files, _ := filepath.Glob(filepath.Join(x.shop, ".cartographer/annotations/generated/*.json")); len(files) != 0 {
		t.Fatalf("a refused item was written: %v", files)
	}
	// One that belongs in another repo is refused too.
	if out, err := x.add(nil, "snapshot-s1", x.engine, summaryOf(sOrders)); err == nil || !strings.Contains(out, "belongs in shop") {
		t.Fatalf("wrong worktree: %v\n%s", err, out)
	}
}

// Step 2: an add after a rebuild stamps the batch's fingerprints, not the
// new snapshot's, so the item reads stale against the new map.
func TestExplainAddStampsTheBatchsFingerprints(t *testing.T) {
	x := newExplainWorld(t)
	fps := allFingerprints(x.todo("--kind", "summary"))
	cli(t, x.db, "import", twoRepoSnapshot(t, "snapshot-s2", "o1-edited"))
	x.mustAdd(fps, x.shop, summaryOf(sOrders))
	raw, err := os.ReadFile(filepath.Join(x.shop, ".cartographer/annotations/generated", explain.FileName("summary:"+sOrders)))
	if err != nil {
		t.Fatal(err)
	}
	var doc struct {
		Annotations []struct {
			Generated struct {
				By, Model, Snapshot string
				Fingerprints        map[string]string
			}
		}
	}
	json.Unmarshal(raw, &doc)
	g := doc.Annotations[0].Generated
	if g.Snapshot != "snapshot-s1" || g.Fingerprints[sOrders] != fps[sOrders] || g.By != "cartographer:explain" || g.Model != "test-model" {
		t.Fatalf("stamp %+v, want the batch's (%s)", g, fps[sOrders])
	}
	out := cli(t, x.db, "explain", "list", "two", "--from", x.shop)
	if !strings.Contains(out, "generated · stale") || !strings.Contains(out, "changed: "+sOrders) {
		t.Fatalf("list after the rebuild:\n%s", out)
	}
}

func area(repo, slug string, members ...string) map[string]any {
	return map[string]any{"kind": "area", "about": "area:" + repo + ":" + slug, "title": slug, "summary": "The " + slug + " area.", "members": members}
}

// Step 3: an area set leaving a context out, or holding one twice, is
// refused; a set covering every context once is stored.
func TestExplainAreaSetCoversEachContextOnce(t *testing.T) {
	x := newExplainWorld(t)
	out, err := x.add(nil, "snapshot-s1", x.shop,
		area("shop", "orders", "ctx:shop:Shop.Orders", "ctx:shop:Shop.Billing"),
		area("shop", "web", "ctx:shop:ShopWeb.OrderController"))
	if err == nil || !strings.Contains(out, "in no area: ctx:shop:Shop.OrdersTest, ctx:shop:ShopWeb.OrderLive") {
		t.Fatalf("a context left out: %v\n%s", err, out)
	}
	out, err = x.add(nil, "snapshot-s1", x.shop,
		area("shop", "orders", "ctx:shop:Shop.Orders", "ctx:shop:Shop.Billing"),
		area("shop", "web", "ctx:shop:ShopWeb.OrderController", "ctx:shop:ShopWeb.OrderLive", "ctx:shop:Shop.Orders"),
		area("shop", "tests", "ctx:shop:Shop.OrdersTest"))
	if err == nil || !strings.Contains(out, "in two areas: ctx:shop:Shop.Orders") {
		t.Fatalf("a context twice: %v\n%s", err, out)
	}
	x.mustAdd(nil, x.shop,
		area("shop", "orders", "ctx:shop:Shop.Orders", "ctx:shop:Shop.Billing"),
		area("shop", "web", "ctx:shop:ShopWeb.OrderController", "ctx:shop:ShopWeb.OrderLive"),
		area("shop", "tests", "ctx:shop:Shop.OrdersTest"))
	td := x.todo("--kind", "area", "--from", x.shop)
	for _, c := range td.ContextsInNoArea {
		if strings.HasPrefix(c, "ctx:shop:") {
			t.Errorf("%s in no area", c)
		}
	}
	if got := abouts(td); strings.Join(got, " ") != "area:engine:*" {
		t.Errorf("todo areas %v, want only engine's", got)
	}
	// A refresh of one area keeps the set whole with the others on disk.
	x.mustAdd(nil, x.shop, area("shop", "tests", "ctx:shop:Shop.OrdersTest"))
	// R1-m3: an area is stamped with its members, not its own id (whose
	// fingerprint follows the membership being written).
	raw, _ := os.ReadFile(filepath.Join(x.shop, ".cartographer/annotations/generated", explain.FileName("area:shop:tests")))
	if strings.Contains(string(raw), `"area:shop:tests": "`) || !strings.Contains(string(raw), `"ctx:shop:Shop.OrdersTest": "`) {
		t.Errorf("area stamps:\n%s", raw)
	}
}

func tour(about string, steps ...[]string) map[string]any {
	var ss []map[string]any
	for i, c := range steps {
		ss = append(ss, map[string]any{"id": "s" + itoa(i+1), "title": "Step", "body": "What happens.", "cites": c})
	}
	return map[string]any{"kind": "tour", "about": about, "title": "A tour", "summary": "How it goes.", "steps": ss}
}

// Step 5: each step of a tour after the first is reached by a call from an
// earlier step; a step swapped in from elsewhere is refused.
func TestExplainTourFollowsTheCallGraph(t *testing.T) {
	x := newExplainWorld(t)
	good := tour(route, []string{route}, []string{sCtrl + ".create/2"}, []string{sOrders + ".create/2"}, []string{sBilling + ".charge/2"})
	x.mustAdd(nil, x.shop, good)
	bad := tour(handler, []string{handler}, []string{sOrders + ".create/2"}, []string{sCtrl + ".create/2"})
	out, err := x.add(nil, "snapshot-s1", x.shop, bad)
	if err == nil || !strings.Contains(out, "step 3 (shop:ShopWeb.OrderController.create/2) is not reached") {
		t.Fatalf("a swapped step: %v\n%s", err, out)
	}
	raw, _ := os.ReadFile(filepath.Join(x.shop, ".cartographer/annotations/generated", explain.FileName("tour:"+route)))
	if !strings.Contains(string(raw), `"kind": "journey"`) || !strings.Contains(string(raw), `"draft": true`) {
		t.Errorf("a tour is stored as a draft journey:\n%s", raw)
	}
}

// Step 5: a Rust repo with no routes or handlers still gets entry points
// (named, non-test functions no in-repo code calls; no impl methods or
// anonymous functions) and a tour.
func TestExplainRustRepoGetsEntryPointsAndATour(t *testing.T) {
	x := newExplainWorld(t)
	td := x.todo("--kind", "tour")
	var engine *explain.Item
	for _, b := range td.Batches {
		for i := range b.Items {
			if b.Repo == "engine" {
				engine = &b.Items[i]
			}
		}
	}
	if engine == nil {
		t.Fatalf("no tour item for engine: %+v", td.Batches)
	}
	raw, _ := json.Marshal(engine.Facts["entry_points"])
	if s := string(raw); !strings.Contains(s, eRender+".main/0") || strings.Contains(s, "impl Display") || strings.Contains(s, "anonymous@") {
		t.Fatalf("engine entry points: %s", s)
	}
	if out := cli(t, x.db, "explain", "reach", eRender+".main/0", "two"); !strings.Contains(out, `"id": "`+eRender+`.draw/1"`) {
		t.Fatalf("reach from main:\n%s", out)
	}
	x.mustAdd(nil, x.engine, tour(eRender+".main/0", []string{eRender + ".main/0"}, []string{eRender + ".draw/1"}))
	cli(t, x.db, "explain", "list", "two", "--from", x.engine)
	if got := abouts(x.todo("--kind", "tour", "--from", x.engine)); strings.Join(got, " ") != "shop" {
		t.Errorf("after the engine tour, todo tours %v, want shop's only", got)
	}
}

func domain(flows ...map[string]any) map[string]any {
	return map[string]any{"kind": "domain", "about": "domain:shop:orders", "title": "Orders", "summary": "Taking and charging orders.", "steps": flows}
}

func flow(title string, steps ...map[string]any) map[string]any {
	return map[string]any{"id": strings.ToLower(strings.ReplaceAll(title, " ", "-")), "title": title, "steps": steps}
}

func step(title string, cites ...string) map[string]any {
	return map[string]any{"id": strings.ToLower(strings.ReplaceAll(title, " ", "-")), "title": title, "cites": cites}
}

// Step 6: the business view refuses a step with no cite and a flow with
// no steps, and stores a domain whose steps cite code.
func TestExplainDomainNeedsStepsAndCites(t *testing.T) {
	x := newExplainWorld(t)
	out, err := x.add(nil, "snapshot-s1", x.shop, domain(flow("Customer places an order", step("Fills the order form", route), step("Is told the total"))))
	if err == nil || !strings.Contains(out, `step "Is told the total" of flow "Customer places an order" cites no code`) {
		t.Fatalf("a step with no cite: %v\n%s", err, out)
	}
	out, err = x.add(nil, "snapshot-s1", x.shop, domain(flow("Customer pays")))
	if err == nil || !strings.Contains(out, `flow "Customer pays" has no steps`) {
		t.Fatalf("a flow with no steps: %v\n%s", err, out)
	}
	x.mustAdd(nil, x.shop, domain(flow("Customer places an order", step("Fills the order form", route, handler), step("Is charged", sBilling+".charge/2"))))
	if got := abouts(x.todo("--kind", "domain", "--from", x.shop)); len(got) != 0 {
		t.Errorf("todo domains %v after one was written", got)
	}
}

// snapshotWith writes snapshot id with the worktrees' explanation files
// as a build copies them (annotations/<repo>/generated/), and imports it.
func (x *explainWorld) snapshotWith(id string) {
	x.t.Helper()
	x.snapshotWithEdit(id, "o1", nil)
}

func (x *explainWorld) snapshotWithEdit(id, createFP string, edit func(shop, engine *facts.Doc)) {
	x.t.Helper()
	dir := twoRepoSnapshotEdit(x.t, id, createFP, edit)
	for repo, wt := range map[string]string{"shop": x.shop, "engine": x.engine} {
		files, _ := filepath.Glob(filepath.Join(wt, ".cartographer/annotations/generated/*.json"))
		for _, f := range files {
			b, _ := os.ReadFile(f)
			p := filepath.Join(dir, "annotations", repo, "generated", filepath.Base(f))
			os.MkdirAll(filepath.Dir(p), 0o755)
			os.WriteFile(p, b, 0o644)
		}
	}
	cli(x.t, x.db, "import", dir)
}

// What add writes is what the map reads: status counts it, a coverage
// percentage where entry points are routes and handlers and a tour count
// where they are only candidates (step 5), and map_entity shows it.
func TestExplainStatusCoverage(t *testing.T) {
	x := newExplainWorld(t)
	fps := allFingerprints(x.todo())
	x.mustAdd(fps, x.shop, summaryOf(sOrders), summaryOf(route), summaryOf(sTest),
		tour(route, []string{route}, []string{sCtrl + ".create/2"}, []string{sOrders + ".create/2"}),
		area("shop", "orders", "ctx:shop:Shop.Orders", "ctx:shop:Shop.Billing"),
		area("shop", "web", "ctx:shop:ShopWeb.OrderController", "ctx:shop:ShopWeb.OrderLive"),
		area("shop", "tests", "ctx:shop:Shop.OrdersTest"),
		domain(flow("Customer places an order", step("Fills the order form", route, handler))))
	x.mustAdd(fps, x.engine, tour(eRender+".main/0", []string{eRender + ".main/0"}, []string{eRender + ".draw/1"}))
	x.snapshotWith("snapshot-s3")
	out := cli(t, x.db, "status", "two")
	for _, want := range []string{
		"explained: 9 explanations · 0 stale · business view 1 domains, 1 flows",
		"shop                       areas 3 (5/5 contexts) · modules with a summary 1/4 (25%) · entry points in a tour 1/2 (50%) · stale 0",
		"engine                     areas 0 (0/1 contexts) · modules with a summary 0/1 (0%) · tours 1 (no routes or event handlers) · stale 0",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("status lacks %q:\n%s", want, out)
		}
	}
	if out := cli(t, x.db, "show", sOrders, "--snapshot", "snapshot-s3"); !strings.Contains(out, "summary: Does "+sOrders+".") {
		t.Errorf("show:\n%s", out)
	}
}

// The cartographer:explain skill's commands are ones this binary takes:
// each `cartographer explain` line names a subcommand and flags explain
// accepts.
func TestExplainSkillCommandsExist(t *testing.T) {
	raw, err := os.ReadFile("../../agent-plugin/skills/explain/SKILL.md")
	if err != nil {
		t.Fatal(err)
	}
	flagsOK := map[string]bool{}
	for _, f := range strings.Fields(commandFlags["explain"]) {
		flagsOK[f] = true
	}
	n := 0
	for _, line := range strings.Split(string(raw), "\n") {
		for _, cmd := range strings.Split(line, "cartographer explain ")[1:] {
			n++
			fields := strings.Fields(strings.Trim(cmd, "`"))
			if len(fields) == 0 || !strings.Contains(" todo add list remove reach ", " "+fields[0]+" ") {
				t.Errorf("unknown subcommand in %q", line)
				continue
			}
			for _, f := range fields {
				if name, ok := strings.CutPrefix(strings.Trim(f, "`"), "--"); ok && !flagsOK[name] {
					t.Errorf("explain takes no --%s (%q)", name, line)
				}
			}
		}
	}
	if n < 3 {
		t.Fatalf("found %d explain commands in the skill", n)
	}
}

func (x *explainWorld) list(args ...string) string {
	x.t.Helper()
	return cli(x.t, x.db, append([]string{"explain", "list", "two"}, args...)...)
}

// R1-M1 / A1-1: a domain and a tour stamp every function they cite, so
// they go stale when one changes, even though the batch they came from
// carried only the entry points' fingerprints.
func TestExplainDomainAndTourGoStale(t *testing.T) {
	x := newExplainWorld(t)
	fps := allFingerprints(x.todo("--kind", "domain"))
	x.mustAdd(fps, x.shop,
		domain(flow("Customer places an order", step("Fills the form", route), step("The order is made", sOrders+".create/2"))),
		tour(route, []string{route}, []string{sCtrl + ".create/2"}, []string{sOrders + ".create/2"}))
	x.snapshotWith("snapshot-s2")
	x.snapshotWithEdit("snapshot-s3", "o1-edited", nil)
	out := x.list()
	for _, id := range []string{"domain:shop:orders", "tour:" + route} {
		if !regexpLine(out, id, "generated · stale") {
			t.Errorf("%s is not stale after Shop.Orders.create changed:\n%s", id, out)
		}
	}
}

func regexpLine(out, id, status string) bool {
	for _, l := range strings.Split(out, "\n") {
		if strings.Contains(l, id) && strings.Contains(l, status) {
			return true
		}
	}
	return false
}

// R1-M1: a cite the batch carries no fingerprint for, from a snapshot the
// map has moved past, is refused and named, never stamped from the new map.
func TestExplainAddRefusesUnstampedCite(t *testing.T) {
	x := newExplainWorld(t)
	cli(t, x.db, "import", twoRepoSnapshot(t, "snapshot-s2", "o1-edited"))
	item := summaryOf(sCtrl)
	item["cites"] = []string{sOrders + ".create/2"}
	out, err := x.add(map[string]string{sCtrl: "whatever"}, "snapshot-s1", x.shop, item)
	if err == nil || !strings.Contains(out, "no fingerprint for "+sOrders+".create/2") {
		t.Fatalf("an unstamped cite from an older batch: %v\n%s", err, out)
	}
}

// R1-M2 / A1-10: an explanation whose subject left the map is listed as
// gone; explain remove deletes it; a --from worktree's folder replaces
// the snapshot's for that repo, so a file deleted there is gone.
func TestExplainGoneAndRemove(t *testing.T) {
	x := newExplainWorld(t)
	x.mustAdd(nil, x.shop, summaryOf(sLive), summaryOf(handler), summaryOf(sBilling))
	x.snapshotWith("snapshot-s2")
	// The handler's event is renamed.
	x.snapshotWithEdit("snapshot-s3", "o1", func(shop, _ *facts.Doc) {
		shop.EventHandlers[0].Event = "submit"
	})
	td := x.todo("--kind", "summary", "--from", x.shop)
	var gone []string
	for _, b := range td.Batches {
		for _, it := range b.Items {
			if it.Reason == "gone" {
				gone = append(gone, it.ID)
			}
		}
	}
	if strings.Join(gone, " ") != "summary:"+handler {
		t.Fatalf("gone %v, want the renamed handler's summary", gone)
	}
	if out := cli(t, x.db, "explain", "remove", "summary:"+handler, "--to", x.shop); !strings.Contains(out, "removed ") {
		t.Fatalf("remove: %s", out)
	}
	td = x.todo("--kind", "summary", "--from", x.shop)
	for _, b := range td.Batches {
		for _, it := range b.Items {
			if it.ID == "summary:"+handler {
				t.Fatalf("still listed after remove: %+v", it)
			}
		}
	}
	// Deleting a file in the worktree drops the snapshot's copy too.
	os.Remove(filepath.Join(x.shop, ".cartographer/annotations/generated", explain.FileName("summary:"+sBilling)))
	if got := abouts(x.todo("--kind", "summary", "--from", x.shop)); !contains(got, sBilling) {
		t.Errorf("deleted in the worktree but not listed: %v", got)
	}
}

func contains(list []string, s string) bool {
	for _, x := range list {
		if x == s {
			return true
		}
	}
	return false
}

// R1-M3: the tour and business-view items list every entry point, every
// repo's, with no cut-off.
func TestExplainTodoListsEveryEntryPoint(t *testing.T) {
	x := newExplainWorld(t)
	x.snapshotWithEdit("snapshot-s2", "o1", func(shop, _ *facts.Doc) {
		for i := 0; i < 70; i++ {
			shop.EventHandlers = append(shop.EventHandlers, facts.EventHandler{Function: sLive + ".handle_event/3", Event: "ev" + itoa(i), Source: "head", Line: 5 + i})
		}
	})
	td := x.todo("--kind", "tour,domain")
	n := map[string]int{}
	for _, b := range td.Batches {
		for _, it := range b.Items {
			list, _ := it.Facts["entry_points"].([]any)
			n[it.Kind+"/"+b.Repo] = len(list)
		}
	}
	if n["tour/shop"] != 72 || n["tour/engine"] != 1 || n["domain/engine"] != 73 {
		t.Fatalf("entry points listed: %v, want shop 72, engine 1, the business view all 73", n)
	}
}

// R1-M4 / A1-5: the project's overview (D35) is asked for by todo, added
// to the anchor repo about project:<name>, and stops being listed.
func TestExplainOverview(t *testing.T) {
	x := newExplainWorld(t)
	td := x.todo("--kind", "overview")
	if len(td.Batches) != 1 || td.Batches[0].Items[0].ID != "overview:engine" || td.Batches[0].Items[0].About != "project:two" {
		t.Fatalf("overview todo: %+v", td.Batches)
	}
	ov := map[string]any{"kind": "overview", "about": "project:two", "title": "Two", "summary": "A shop and an engine.", "body": "…", "cites": []string{route}}
	if out, err := x.add(nil, "snapshot-s1", x.engine, map[string]any{"kind": "overview", "about": "project:other", "summary": "x"}); err == nil || !strings.Contains(out, "an overview's about is project:two") {
		t.Fatalf("wrong about: %v\n%s", err, out)
	}
	x.mustAdd(nil, x.engine, ov)
	if got := abouts(x.todo("--kind", "overview", "--from", x.engine)); len(got) != 0 {
		t.Fatalf("overview still listed: %v", got)
	}
}

// A1-2: the area set is checked on what is kept: an area refused for a
// bad cite takes the set with it, so no partial set is written.
func TestExplainAreaSetCheckedAfterRefusals(t *testing.T) {
	x := newExplainWorld(t)
	bad := area("shop", "web", "ctx:shop:ShopWeb.OrderController", "ctx:shop:ShopWeb.OrderLive", "ctx:shop:Shop.OrdersTest")
	bad["cites"] = []string{"shop:Shop.Gone.fun/0"}
	out, err := x.add(nil, "snapshot-s1", x.shop, area("shop", "orders", "ctx:shop:Shop.Orders", "ctx:shop:Shop.Billing"), bad)
	if err == nil || !strings.Contains(out, "refused area:shop:orders: the area set of shop must hold each context once") {
		t.Fatalf("one area refused, the other kept: %v\n%s", err, out)
	}
	if files, _ := filepath.Glob(filepath.Join(x.shop, ".cartographer/annotations/generated/*.json")); len(files) != 0 {
		t.Fatalf("a partial area set was written: %v", files)
	}
}

// A1-8: a step citing only "" cites no code.
func TestExplainDomainRefusesEmptyCite(t *testing.T) {
	x := newExplainWorld(t)
	out, err := x.add(nil, "snapshot-s1", x.shop, domain(flow("Customer pays", step("Pays", ""))))
	if err == nil || !strings.Contains(out, `step "Pays" has an empty cite`) {
		t.Fatalf("an empty cite: %v\n%s", err, out)
	}
}

// A1-7: a worktree file that doesn't parse is reported by todo and list.
func TestExplainReportsUnparsedWorktreeFiles(t *testing.T) {
	x := newExplainWorld(t)
	p := filepath.Join(x.shop, ".cartographer/annotations/generated/broken.json")
	os.MkdirAll(filepath.Dir(p), 0o755)
	os.WriteFile(p, []byte(`{"annotations":[`), 0o644)
	td := x.todo("--kind", "area", "--from", x.shop)
	if len(td.Skipped) != 1 || !strings.HasSuffix(td.Skipped[0].File, "broken.json") {
		t.Fatalf("todo skipped %+v", td.Skipped)
	}
	if out := x.list("--from", x.shop); !strings.Contains(out, "skipped") || !strings.Contains(out, "broken.json") {
		t.Fatalf("list:\n%s", out)
	}
}

func (x *explainWorld) addFrom(worktree string, from []string, items ...map[string]any) (string, error) {
	x.t.Helper()
	p := filepath.Join(x.t.TempDir(), "batch.json")
	writeJSON(x.t, p, map[string]any{"workspace": "two", "snapshot": "snapshot-s1", "fingerprints": map[string]string{}, "annotations": items})
	args := []string{"explain", "add", p, "--to", worktree, "--db", x.db}
	for _, f := range from {
		args = append(args, "--from", f)
	}
	var out bytes.Buffer
	err := run(context.Background(), args, &out)
	return out.String(), err
}

// R2-M1: add sees the other repos' unmerged explanations through --from,
// as todo does, so the overview (in the anchor) can cite shop's areas.
func TestExplainAddSeesOtherWorktrees(t *testing.T) {
	x := newExplainWorld(t)
	x.mustAdd(nil, x.shop,
		area("shop", "orders", "ctx:shop:Shop.Orders", "ctx:shop:Shop.Billing"),
		area("shop", "web", "ctx:shop:ShopWeb.OrderController", "ctx:shop:ShopWeb.OrderLive"),
		area("shop", "tests", "ctx:shop:Shop.OrdersTest"))
	ov := map[string]any{"kind": "overview", "about": "project:two", "title": "Two", "summary": "A shop and an engine.", "cites": []string{"area:shop:orders"}}
	if out, err := x.addFrom(x.engine, nil, ov); err == nil || !strings.Contains(out, "area:shop:orders") {
		t.Fatalf("without --from the unmerged area is unknown: %v\n%s", err, out)
	}
	if out, err := x.addFrom(x.engine, []string{x.shop, x.engine}, ov); err != nil {
		t.Fatalf("with --from shop: %v\n%s", err, out)
	}
}

// A2-1: an area refused for its own cite doesn't resolve for anything
// else in the batch: a summary citing it is refused too, nothing written.
func TestExplainRefusedAreaCitesNothing(t *testing.T) {
	x := newExplainWorld(t)
	bad := area("engine", "render", "ctx:engine:core.render")
	bad["cites"] = []string{"engine:core::render.gone/0"}
	sum := summaryOf(eRender)
	sum["cites"] = []string{"area:engine:render"}
	out, err := x.add(nil, "snapshot-s1", x.engine, bad, sum)
	if err == nil || !strings.Contains(out, "refused area:engine:render") || !strings.Contains(out, "refused summary:"+eRender+": cites what the map doesn't have: area:engine:render") {
		t.Fatalf("want both refused: %v\n%s", err, out)
	}
	if files, _ := filepath.Glob(filepath.Join(x.engine, ".cartographer/annotations/generated/*.json")); len(files) != 0 {
		t.Fatalf("written: %v", files)
	}
}

// A2-2: explain remove finds the map from the --to worktree, not the
// current directory, with two projects in the store.
func TestExplainRemovePicksMapFromWorktree(t *testing.T) {
	x := newExplainWorld(t)
	x.mustAdd(nil, x.shop, summaryOf(sOrders))
	// A second project, imported later, so it is the store's newest map.
	other := twoRepoSnapshot(t, "snapshot-s9", "o1")
	b, _ := os.ReadFile(filepath.Join(other, "manifest.json"))
	m := strings.NewReplacer(`"workspace": "two"`, `"workspace": "other"`, "acme/engine", "acme/other-engine", "acme/shop", "acme/other-shop").Replace(string(b))
	os.WriteFile(filepath.Join(other, "manifest.json"), []byte(m), 0o644)
	cli(t, x.db, "import", other)
	out := cli(t, x.db, "explain", "remove", "summary:"+sOrders, "--to", x.shop)
	if !strings.Contains(out, "removed ") {
		t.Fatalf("remove: %s", out)
	}
}

// A topic project's anchor is its project repository, outside the map:
// every batch todo lists names a mapped repository.
func TestExplainTodoTopicProjectNamesMappedRepos(t *testing.T) {
	x := newExplainWorld(t)
	t.Setenv("CARTOGRAPHER_STATE", filepath.Join(x.dir, "state"))
	if err := project.Save(project.StateDir(), &project.Registration{Name: "two", Membership: "github-topic", Anchor: "acme/project-two"}); err != nil {
		t.Fatal(err)
	}
	td := x.todo()
	kinds := map[string]bool{}
	for _, b := range td.Batches {
		kinds[b.Kind] = true
		if b.Repo != "shop" && b.Repo != "engine" {
			t.Fatalf("%s batch for %q, which isn't in the map", b.Kind, b.Repo)
		}
	}
	if !kinds["overview"] && !kinds["domain"] {
		t.Fatalf("no project-level batch to check: %v", kinds)
	}
}
