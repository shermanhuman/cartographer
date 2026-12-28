package scip

import (
	"bytes"
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	scipb "github.com/scip-code/scip/bindings/go/scip"
	"google.golang.org/protobuf/proto"

	"github.com/shermanhuman/cartographer/internal/facts"
)

// go test ./internal/scip -update re-runs the indexers on the fixtures and
// rewrites the committed indexes and goldens. The indexers must be on PATH:
//
//	mise exec github:scip-code/scip-go@0.2.9 aqua:rust-lang/rust-analyzer@2026-11-16 rust@1.99.1 -- go test ./internal/scip -update
var update = flag.Bool("update", false, "re-index the fixtures and rewrite the goldens")

type fixture struct {
	dir, lang string
}

var (
	goFixture    = fixture{"../../testdata/scip-go", Go}
	statsFixture = fixture{"../../testdata/scip-go-stats", Go}
	rustFixture  = fixture{"../../testdata/scip-rust", Rust}
	rustRoot     = fixture{"../../testdata/scip-rust-root", Rust}
)

// haveTools skips the test unless the indexers are on PATH; with
// CARTOGRAPHER_REQUIRE_INDEXERS set (CI's indexer step) it fails instead, so
// a missing tool can't turn the step into a silent skip.
func haveTools(t *testing.T, names ...string) {
	t.Helper()
	for _, n := range names {
		arg := "--version"
		if n == "go" {
			arg = "version"
		}
		if err := exec.Command(n, arg).Run(); err != nil {
			if os.Getenv("CARTOGRAPHER_REQUIRE_INDEXERS") != "" {
				t.Fatalf("%s is not usable on PATH: %v", n, err)
			}
			t.Skipf("%s is not usable on PATH: %v", n, err)
		}
	}
}

func tools(lang string) []string {
	if lang == Go {
		return []string{"scip-go", "go"}
	}
	return []string{"rust-analyzer", "cargo"}
}

// regenerate indexes a fixture and writes its index.scip, with the
// machine-specific metadata (project root, arguments) removed.
func regenerate(t *testing.T, fx fixture) {
	t.Helper()
	haveTools(t, tools(fx.lang)...)
	idx, err := RunIndexer(context.Background(), RunOptions{Options: Options{Lang: fx.lang, Repo: "fixture", Root: fx.dir}, RustBuildScripts: true, CargoTargetDir: t.TempDir(), Log: testWriter{t}}, t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if len(idx) != 1 {
		t.Fatalf("want one index, got %d", len(idx))
	}
	ix := idx[0].Index
	ix.Metadata.ProjectRoot = "file:///fixture"
	ix.Metadata.ToolInfo.Arguments = nil
	b, err := proto.MarshalOptions{Deterministic: true}.Marshal(ix)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(fx.dir, "index.scip"), b, 0o644); err != nil {
		t.Fatal(err)
	}
}

type testWriter struct{ t *testing.T }

func (w testWriter) Write(p []byte) (int, error) {
	w.t.Log(strings.TrimRight(string(p), "\n"))
	return len(p), nil
}

// convertFixture converts a fixture's committed index and compares it with
// its golden.
func convertFixture(t *testing.T, fx fixture) *facts.Doc {
	t.Helper()
	if *update {
		regenerate(t, fx)
	}
	ix, err := ReadIndex(filepath.Join(fx.dir, "index.scip"))
	if err != nil {
		t.Fatal(err)
	}
	d, err := Convert(Options{Lang: fx.lang, Repo: "fixture", Root: fx.dir, Revision: "r1"}, []Index{{Dir: ".", Index: ix}})
	if err != nil {
		t.Fatal(err)
	}
	got, _ := json.MarshalIndent(d, "", "  ")
	got = append(got, '\n')
	golden := filepath.Join(fx.dir, "facts.golden.json")
	if *update {
		os.WriteFile(golden, got, 0o644)
	}
	want, err := os.ReadFile(golden)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(got, want) {
		t.Errorf("facts differ from %s (go test -update rewrites it):\n%s", golden, lineDiff(string(want), string(got)))
	}
	for _, n := range d.Notes {
		if n.Kind == "signature_unparsed" || n.Kind == "parse_error" {
			t.Errorf("note: %+v", n)
		}
	}
	return d
}

// lineDiff lists lines only in want (-) or got (+), for a readable failure.
func lineDiff(want, got string) string {
	w, g := strings.Split(want, "\n"), strings.Split(got, "\n")
	var out []string
	for _, l := range w {
		if !slices.Contains(g, l) {
			out = append(out, "- "+l)
		}
	}
	for _, l := range g {
		if !slices.Contains(w, l) {
			out = append(out, "+ "+l)
		}
	}
	if len(out) > 40 {
		out = append(out[:40], "...")
	}
	return strings.Join(out, "\n")
}

func fnIDs(d *facts.Doc) []string {
	var ids []string
	for _, f := range d.Functions {
		ids = append(ids, f.ID)
	}
	return ids
}

func function(t *testing.T, d *facts.Doc, id string) facts.Function {
	t.Helper()
	for _, f := range d.Functions {
		if f.ID == id {
			return f
		}
	}
	t.Fatalf("no function %s in %v", id, fnIDs(d))
	return facts.Function{}
}

// edges lists "to kind precision" for every call from one function at one line.
func edges(d *facts.Doc, from string, line int) []string {
	var out []string
	for _, c := range d.Calls {
		if c.From == from && c.Line == line {
			to := c.To
			if to == "" {
				to = "?" + c.Target.Name
			}
			out = append(out, to+" "+c.Kind+" "+c.Precision)
		}
	}
	slices.Sort(out)
	return out
}

func wantEdges(t *testing.T, d *facts.Doc, from string, line int, want ...string) {
	t.Helper()
	slices.Sort(want)
	if got := edges(d, from, line); !slices.Equal(got, want) {
		t.Errorf("calls from %s at line %d:\n got %q\nwant %q", from, line, got, want)
	}
}

func TestConvertGo(t *testing.T) {
	d := convertFixture(t, goFixture)
	const app = "fixture:app."
	run := app + "Server.run/1"
	// f() is a call; the method value s.f in register(s.f) is a capture.
	wantEdges(t, d, run, 21, app+"Server.f/0 call precise")
	wantEdges(t, d, run, 22, app+"register/1 call precise", app+"Server.f/0 capture precise")
	// Handlers passed to a mux, wrapped or not.
	wantEdges(t, d, app+"Server.Routes/2", 38, app+"Server.items/2 capture precise")
	wantEdges(t, d, "fixture:./Routes/1", 13, "fixture:./health/2 capture precise")
	// The interface call dispatches to both implementations; the concrete
	// one is precise.
	wantEdges(t, d, run, 23, app+"diskStore.Save/2 dispatch heuristic", app+"memStore.Save/2 dispatch heuristic")
	wantEdges(t, d, run, 24, app+"memStore.Save/2 call precise")
	wantEdges(t, d, run, 25, app+"Keys/1 call precise") // Keys[string](...)
	wantEdges(t, d, run, 26)                            // strings.ToUpper: external
	// Same-named methods on two types; variadic counts once; generated test
	// main dropped; GOOS fixed to linux.
	ids := fnIDs(d)
	for _, id := range []string{app + "memStore.Save/2", app + "diskStore.Save/2", app + "Store.Save/2", app + "Keys/1", "fixture:osdep.OnLinux/0", "fixture:cmd/tool.main/0"} {
		if !slices.Contains(ids, id) {
			t.Errorf("missing %s", id)
		}
	}
	for _, id := range ids {
		if strings.Contains(id, "OnDarwin") || strings.Contains(id, ".test") || strings.Contains(id, "..") {
			t.Errorf("unexpected function %s", id)
		}
	}
	// The root package's ids start with ./ (its config.Load is not
	// config/'s Load). An external test package is its directory with
	// [test], at the root too (F2-P3): app's (package app_test) helper is
	// not app's.
	for _, id := range []string{"fixture:./config.Load/0", "fixture:./Routes/1", "fixture:config.Load/0", app + "helper/0",
		"fixture:app[test].helper/0", "fixture:app[test].TestExternal/1", "fixture:./[test].helper/0", "fixture:./[test].TestRoot/1"} {
		if !slices.Contains(ids, id) {
			t.Errorf("missing %s", id)
		}
	}
	wantEdges(t, d, "fixture:app[test].TestExternal/1", 9, "fixture:app[test].helper/0 call precise")
	wantEdges(t, d, "fixture:./[test].TestRoot/1", 9, "fixture:./[test].helper/0 call precise")
	// Module ids: the root is ./ (as Rust's root crate), never ".".
	var mods []string
	for _, m := range d.Modules {
		mods = append(mods, m.ID)
	}
	for _, id := range []string{"fixture:./", "fixture:./[test]", "fixture:app", "fixture:app[test]"} {
		if !slices.Contains(mods, id) {
			t.Errorf("missing module %s (have %q)", id, mods)
		}
	}
	if slices.Contains(mods, "fixture:.") {
		t.Errorf("a module id fixture:. (want fixture:./)")
	}
	for _, n := range d.Notes {
		if n.Kind == "duplicate_definition" {
			t.Errorf("note: %+v", n)
		}
	}
	for _, f := range d.Files {
		if strings.HasPrefix(f.Path, "..") {
			t.Errorf("file outside root: %s", f.Path)
		}
		if want := map[bool]string{true: "test", false: "source"}[strings.HasSuffix(f.Path, "_test.go")]; f.Category != want || f.Language != "go" {
			t.Errorf("file %+v: want category %s, language go", f, want)
		}
	}
	// Routes: the wrapped handler resolves to the innermost function value;
	// the closure and the computed pattern are not extracted.
	var routes []string
	for _, r := range d.Routes {
		routes = append(routes, r.ID+" -> "+r.Handler+" "+r.Precision)
	}
	wantRoutes := []string{
		"fixture:route:./:GET /healthz -> fixture:./health/2 precise",
		"fixture:route:app:* /items/{id} -> " + app + "Server.items/2 precise",
		"fixture:route:app:POST /dial/events -> " + app + "Server.dialEvent/2 heuristic",
	}
	if !slices.Equal(routes, wantRoutes) {
		t.Errorf("routes:\n got %q\nwant %q", routes, wantRoutes)
	}
	// HTTP refs: post fixes POST; do takes the call site's method; get
	// forwards its path to do; a computed path is not extracted.
	var refs []string
	for _, r := range d.HTTPRefs {
		refs = append(refs, r.From+" "+r.Method+" "+r.Path+" base="+r.Base)
	}
	wantRefs := []string{
		app + "adminClient.Check/2 POST /api/v1/sales/cold/check base=baseURL",
		app + "adminClient.Suppress/2 POST /api/v1/sales/cold/suppress base=baseURL",
		app + "adminClient.Lookup/2 GET /api/v1/people/:id base=baseURL",
		app + "adminClient.Lookup/2 DELETE /api/v1/cache base=baseURL",
		app + "adminClient.Message/3 GET /gmail/v1/messages/:id base=baseURL",
	}
	if !slices.Equal(refs, wantRefs) {
		t.Errorf("http refs:\n got %q\nwant %q", refs, wantRefs)
	}
	if s := d.Stats[0]; s.NotExtracted != 3 || s.Refs != 5 || s.Unresolved != 0 || s.CallSites != s.InRepo+s.Dispatch+s.External+s.Unresolved {
		t.Errorf("stats %+v: want 3 not extracted (closure, computed pattern, computed path), 5 refs (s.f, four handlers), sites = sum", s)
	}
	if d.Producer.Name != "scip-go" || d.Producer.Version != "0.2.9" || d.FactsVersion != facts.Version || d.Revision != "r1" {
		t.Errorf("header: %+v", d)
	}
}

func TestConvertGoStats(t *testing.T) {
	d := convertFixture(t, statsFixture)
	want := facts.Stats{Language: "go", CallSites: 2, InRepo: 1, External: 1, Refs: 2}
	if len(d.Stats) != 1 || d.Stats[0] != want {
		t.Errorf("stats %+v, want %+v", d.Stats, want)
	}
	wantEdges(t, d, "fixture:./Use/0", 15, "fixture:./helper/0 call precise") // the root package
	wantEdges(t, d, "fixture:./Use/0", 17, "fixture:./T.M/0 capture precise") // not strings.ToLower: external
	if len(d.Calls) != 2 {
		t.Errorf("calls %+v: want only the two in-repo ones", d.Calls)
	}
}

// edit replaces one line of a fixture's file. refs are the ends of the
// symbols of the functions the new line refers to.
type edit struct {
	file string
	line int
	src  string
	refs []string
}

// convertEdited converts a copy of a fixture whose edited lines the index
// refers to functions from, so package-level code needs no indexer run. The
// edited lines are blank ones and comments: no occurrence moves.
func convertEdited(t *testing.T, fx fixture, edits ...edit) *facts.Doc {
	t.Helper()
	root := t.TempDir()
	if err := os.CopyFS(root, os.DirFS(fx.dir)); err != nil {
		t.Fatal(err)
	}
	ix, err := ReadIndex(filepath.Join(fx.dir, "index.scip"))
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range edits {
		file := filepath.Join(root, e.file)
		b, err := os.ReadFile(file)
		if err != nil {
			t.Fatal(err)
		}
		lines := strings.Split(string(b), "\n")
		if old := strings.TrimSpace(lines[e.line-1]); old != "" && !strings.HasPrefix(old, "//") {
			t.Fatalf("%s:%d is code: %s", e.file, e.line, old)
		}
		lines[e.line-1] = e.src
		if err := os.WriteFile(file, []byte(strings.Join(lines, "\n")), 0o644); err != nil {
			t.Fatal(err)
		}
		di := slices.IndexFunc(ix.Documents, func(d *scipb.Document) bool { return d.RelativePath == e.file })
		for _, ref := range e.refs {
			sym := ""
			for _, d := range ix.Documents {
				for _, s := range d.Symbols {
					if strings.HasSuffix(s.Symbol, ref) {
						sym = s.Symbol
					}
				}
			}
			name := strings.TrimRight(ref[strings.LastIndexAny(ref, "/#")+1:], "().")
			col := strings.Index(e.src, name)
			if sym == "" || col < 0 {
				t.Fatalf("%s:%d: no symbol or name for %s", e.file, e.line, ref)
			}
			ix.Documents[di].Occurrences = append(ix.Documents[di].Occurrences, &scipb.Occurrence{Symbol: sym, Range: []int32{int32(e.line - 1), int32(col), int32(col + len(name))}})
		}
	}
	d, err := Convert(Options{Lang: fx.lang, Repo: "fixture", Root: root, Revision: "r1"}, []Index{{Dir: ".", Index: ix}})
	if err != nil {
		t.Fatal(err)
	}
	return d
}

// Package-level code calls and captures from its package's (top), one for
// its test files and one for the rest.
func TestConvertGoPackageLevel(t *testing.T) {
	const app = "fixture:app."
	d := convertEdited(t, goFixture,
		edit{"root.go", 7, `var handlers = map[string]any{"health": health}`, []string{"fixture`/health()."}},
		edit{"app/server.go", 8, `var keys, save = Keys("a"), Store.Save`, []string{"app`/Keys().", "app`/Store#Save."}},
		edit{"app/store.go", 4, `var first = helper`, []string{"app`/helper()."}},
		edit{"app/server_test.go", 4, `var inTest = helper()`, []string{"app`/helper()."}},
		edit{"app/external_test.go", 4, `var external = helper`, []string{"app_test`/helper()."}},
	)
	wantEdges(t, d, "fixture:./(top)/0", 7, "fixture:./health/2 capture precise")
	// An interface method value is the method itself, not its implementations.
	wantEdges(t, d, app+"(top)/0", 8, app+"Keys/1 call precise", app+"Store.Save/2 capture precise")
	wantEdges(t, d, app+"(top)/0", 4, app+"helper/0 capture precise")
	wantEdges(t, d, app+"(top)[test]/0", 4, app+"helper/0 call precise")
	wantEdges(t, d, "fixture:app[test].(top)/0", 4, "fixture:app[test].helper/0 capture precise")
	var tops []string
	for _, f := range d.Functions {
		if f.Name == "(top)" {
			tops = append(tops, fmt.Sprintf("%s %s %s %s:%d", f.ID, f.Module, f.Kind, f.File, f.Line))
			if f.Fingerprint != "" {
				t.Errorf("%s has a fingerprint: explanations of its module would go stale", f.ID)
			}
		}
	}
	want := []string{
		"fixture:./(top)/0 fixture:./ top root.go:1",
		"fixture:app.(top)/0 fixture:app top app/server.go:1",
		"fixture:app.(top)[test]/0 fixture:app top app/server_test.go:1",
		"fixture:app[test].(top)/0 fixture:app[test] top app/external_test.go:1",
	}
	if !slices.Equal(tops, want) {
		t.Errorf("tops:\n got %q\nwant %q", tops, want)
	}
	// Package-level code stays out of the stats.
	if plain := convertEdited(t, goFixture); d.Stats[0] != plain.Stats[0] {
		t.Errorf("stats %+v, want the fixture's own %+v", d.Stats[0], plain.Stats[0])
	}
}

// Module-level Rust code calls from its module's (top); a use item never
// does, at module level or in a function.
func TestConvertRustModuleLevel(t *testing.T) {
	const alpha, geo = "fixture:crates/alpha.", "fixture:crates/shapes::geo"
	d := convertEdited(t, rustFixture,
		edit{"crates/alpha/src/main.rs", 3, `use shapes::geo::area_of; static F: fn() -> &'static str = shapes::geo::linux_only;`, []string{"lib/geo/area_of().", "lib/geo/linux_only()."}},
		edit{"crates/alpha/src/main.rs", 11, `    use shapes::geo::{area_of, /* ; */ linux_only};`, []string{"lib/geo/area_of().", "lib/geo/linux_only()."}},
		edit{"crates/shapes/src/geo.rs", 76, `    const H: fn() -> f64 = helper;`, []string{"lib/geo/tests/helper()."}},
	)
	wantEdges(t, d, alpha+"(top)/0", 3, geo+".linux_only/0 capture precise")
	wantEdges(t, d, alpha+"main/0", 11)
	wantEdges(t, d, geo+"::tests.(top)/0", 76, geo+"::tests.helper/0 capture precise")
	if f := function(t, d, geo+"::tests.(top)/0"); !f.Test || f.Module != geo+"::tests" || f.Kind != "top" {
		t.Errorf("the test module's top level: %+v", f)
	}
	if f := function(t, d, alpha+"(top)/0"); f.Test {
		t.Errorf("alpha's top level is not a test: %+v", f)
	}
}

// use items end at their ;. A raw identifier and a use<...> bound aren't one.
func TestRustUses(t *testing.T) {
	src := "use a::{b, /* ; */ c};\nfn f<'a>() -> impl Fn() + use<'a> { r#use(d); \"use e;\"; use g; }\n"
	_, uses := rustBlocks([]byte(src))
	var got []string
	for _, u := range uses {
		got = append(got, src[u.start:u.end])
	}
	if want := []string{"use a::{b, /* ; */ c}", "use g"}; !slices.Equal(got, want) {
		t.Errorf("uses %q, want %q", got, want)
	}
}

// A crate at the repository root has ./ as its directory part.
func TestConvertRustRootCrate(t *testing.T) {
	d := convertFixture(t, rustRoot)
	function(t, d, "fixture:./.top/0")
	wantEdges(t, d, "fixture:./::a.call_a/1", 7, "fixture:./.top/0 call precise")
	for _, m := range d.Modules {
		if strings.HasPrefix(m.ID, "fixture:.") && !strings.HasPrefix(m.ID, "fixture:./") {
			t.Errorf("module %s", m.ID)
		}
	}
}

func TestConvertRust(t *testing.T) {
	d := convertFixture(t, rustFixture)
	const geo = "fixture:crates/shapes::geo."
	// Two crates each with main: distinct ids.
	function(t, d, "fixture:crates/alpha.main/0")
	function(t, d, "fixture:crates/beta.main/0")
	// Concrete calls are precise; an associated function; trait impls
	// carry [impl Trait], two From impls stay apart.
	wantEdges(t, d, geo+"grow/1", 59, geo+"Circle.scale/1 call precise")
	wantEdges(t, d, geo+"grow/1", 60, geo+"Circle[impl Shape].area/0 call precise")
	wantEdges(t, d, "fixture:crates/alpha.main/0", 5, geo+"Circle.new/1 call precise")
	wantEdges(t, d, "fixture:crates/alpha.main/0", 9, geo+"Circle[impl From<f64>].from/1 call precise")
	function(t, d, geo+"Circle[impl From<u32>].from/1")
	if f := function(t, d, geo+"Circle.new/1"); f.Kind != "associated_function" || f.Module != "fixture:crates/shapes::geo.Circle" {
		t.Errorf("Circle::new: %+v", f)
	}
	// dyn and generic calls dispatch to both impls.
	both := []string{geo + "Circle[impl Shape].area/0 dispatch heuristic", geo + "Square[impl Shape].area/0 dispatch heuristic"}
	wantEdges(t, d, geo+"total/1", 49, both...)
	wantEdges(t, d, geo+"area_of/1", 54, both...)
	// Two traits named Service (in a and b): a call through one dispatches
	// to its own impls only, also one in the other trait's file (A-M8).
	const shapes = "fixture:crates/shapes::"
	// Wrap's impl of a's Service names b's in its generic bound first: it is
	// still a's impl, and its self.0.run() is a call through b's (F3-M1).
	const wrap = "fixture:crates/shapes.Wrap<T>[impl Service].run/0 dispatch heuristic"
	bImpls := []string{shapes + "a.A2[impl Service].run/0 dispatch heuristic", shapes + "b.B[impl Service].run/0 dispatch heuristic"}
	wantEdges(t, d, shapes+"a.call_a/1", 25, shapes+"a.A[impl Service].run/0 dispatch heuristic", wrap)
	wantEdges(t, d, shapes+"b.call_b/1", 16, bImpls...)
	wantEdges(t, d, "fixture:crates/shapes.Wrap<T>[impl Service].run/0", 28, bImpls...)
	// A turbofish function value is a capture; the turbofish call is a call.
	wantEdges(t, d, "fixture:crates/alpha.main/0", 12, geo+"area_of/1 capture precise")
	wantEdges(t, d, "fixture:crates/alpha.main/0", 13, geo+"area_of/1 call precise")
	// Tests: #[test] and a helper in #[cfg(test)], and the #[test] in an
	// integration test target (its own crate, a test file); nothing else.
	for _, f := range d.Functions {
		want := strings.Contains(f.ID, "::tests.") || f.ID == "fixture:crates/shapes/tests/api.api/0"
		if f.Test != want {
			t.Errorf("%s: test = %v", f.ID, f.Test)
		}
	}
	wantEdges(t, d, "fixture:crates/shapes/tests/api.setup/0", 11, geo+"Circle.new/1 call precise")
	for _, f := range d.Files {
		if want := map[bool]string{true: "test", false: "source"}[strings.Contains(f.Path, "/tests/")]; f.Category != want || f.Language != "rust" {
			t.Errorf("file %+v: want category %s, language rust", f, want)
		}
	}
	// The default target: linux_only present, macos_only absent. Build
	// scripts and proc macros ran: built_by_script exists, and generated()
	// resolves to a symbol with no definition in a document (external, like
	// a derive impl). Code a #[cfg] turns off is not unresolved.
	ids := fnIDs(d)
	function(t, d, geo+"linux_only/0")
	function(t, d, "fixture:crates/shapes.built_by_script/0")
	function(t, d, "fixture:crates/shapes/build.main/0")
	for _, id := range ids {
		if strings.Contains(id, "macos_only") {
			t.Errorf("unexpected %s", id)
		}
	}
	wantEdges(t, d, "fixture:crates/beta.main/0", 4)
	function(t, d, geo+"copy_tile/1")
	for _, c := range d.Calls {
		if c.From == geo+"copy_tile/1" {
			t.Errorf("copy_tile calls nothing in the repository: %+v", c)
		}
	}
	if s := d.Stats[0]; s.CallSites != s.InRepo+s.Dispatch+s.External+s.Unresolved || s.Dispatch != 6 || s.Refs != 1 || s.Unresolved != 0 {
		t.Errorf("stats %+v", s)
	}
}

// The indexer runs with GOOS=linux whatever the environment says.
func TestIndexGoFixesGOOS(t *testing.T) {
	haveTools(t, tools(Go)...)
	// In the extractor's environment, not the test binary's: the test binary
	// itself would build for darwin otherwise.
	// The user's GOFLAGS, from the environment and from a go env file,
	// don't reach it either.
	goenv := filepath.Join(t.TempDir(), "go.env")
	os.WriteFile(goenv, []byte("GOFLAGS=-tags=cartographer_extra\n"), 0o644)
	for _, extra := range [][]string{{"GOFLAGS=-tags=cartographer_extra"}, {"GOENV=" + goenv}} {
		env := append(append(os.Environ(), "GOOS=darwin", "CGO_ENABLED=1"), extra...)
		d, err := Extract(context.Background(), RunOptions{Options: Options{Lang: Go, Repo: "fixture", Root: goFixture.dir}, Env: env, Log: testWriter{t}})
		if err != nil {
			t.Fatal(err)
		}
		ids := fnIDs(d)
		if !slices.Contains(ids, "fixture:osdep.OnLinux/0") || slices.Contains(ids, "fixture:osdep.OnDarwin/0") {
			t.Errorf("GOOS=darwin leaked into the indexer: %v", ids)
		}
		if slices.Contains(ids, "fixture:osdep.OnExtra/0") {
			t.Errorf("%s leaked into the indexer", extra[0])
		}
	}
}

// Indexing the fixture now gives the committed facts, and turning build
// scripts off loses what they and the proc macro make.
func TestIndexRust(t *testing.T) {
	haveTools(t, tools(Rust)...)
	opt := RunOptions{Options: Options{Lang: Rust, Repo: "fixture", Root: rustFixture.dir, Revision: "r1"}, RustBuildScripts: true, CargoTargetDir: t.TempDir(), Log: testWriter{t}}
	on, err := Extract(context.Background(), opt)
	if err != nil {
		t.Fatal(err)
	}
	ix, err := ReadIndex(filepath.Join(rustFixture.dir, "index.scip"))
	if err != nil {
		t.Fatal(err)
	}
	committed, err := Convert(opt.Options, []Index{{Dir: ".", Index: ix}})
	if err != nil {
		t.Fatal(err)
	}
	a, _ := json.Marshal(on)
	b, _ := json.Marshal(committed)
	if !bytes.Equal(a, b) {
		t.Errorf("a fresh index differs from the committed one:\n%s", lineDiff(string(b), string(a)))
	}
	opt.RustBuildScripts = false
	off, err := Extract(context.Background(), opt)
	if err != nil {
		t.Fatal(err)
	}
	if slices.Contains(fnIDs(off), "fixture:crates/shapes.built_by_script/0") {
		t.Error("build scripts ran with --rust-build-scripts=false")
	}
	wantEdges(t, off, "fixture:crates/beta.main/0", 3, "?built_by_script unresolved ")
	wantEdges(t, off, "fixture:crates/beta.main/0", 4, "?generated unresolved ")
}

func TestRustArity(t *testing.T) {
	for sig, want := range map[string]int{
		"fn area(&self) -> f64":                                 0,
		"pub fn scale(&mut self, k: f64)":                       1,
		"pub fn area_of<S>(s: &S) -> f64\nwhere\n    S: Shape,": 1,
		"fn f<'a>(&'a self, m: HashMap<K, V>, g: impl Fn(u8, u8) -> u8, (a, b): (u8, u8),) -> bool": 3,
		"pub(crate) async unsafe fn r#match(self: Box<Self>, x: [u8; 4])":                           1,
		"fn new() -> Self": 0,
	} {
		got, err := rustArity(sig)
		if err != nil || got != want {
			t.Errorf("rustArity(%q) = %d, %v; want %d", sig, got, err, want)
		}
	}
	if _, err := rustArity("struct X"); err == nil {
		t.Error("an unparsable signature must fail")
	}
}

func TestStripLifetimes(t *testing.T) {
	for in, want := range map[string]string{"Prepared<'a>": "Prepared", "Typing<'_, '_>": "Typing", "Map<'a, K, V>": "Map<K, V>", "From<f64>": "From<f64>", "Visitor<'de>": "Visitor"} {
		if got := stripLifetimes(in); got != want {
			t.Errorf("stripLifetimes(%q) = %q, want %q", in, got, want)
		}
	}
}

// The trait's place in an impl header: after impl<...>, before the for at
// depth 0 (F3-M1).
func TestImplTraitSpan(t *testing.T) {
	for in, want := range map[string]string{
		"impl<T: b::Service> a::Service for Wrap<T> ":                  "a::Service ",
		"/// impl x for y\n#[cfg(all())]\nunsafe impl a::S<T> for X ":  "a::S<T> ",
		"impl<F: Fn() -> u8, G: for<'a> Fn(&'a u8)> a::S for W<F, G> ": "a::S ",
		"impl a::S<Box<dyn for<'a> Fn(&'a u8)>> for X where T: b::S ":  "a::S<Box<dyn for<'a> Fn(&'a u8)>> ",
		"impl<T: b::Service> r#for::Service for W4<T> ":                "r#for::Service ",
		"impl /* for */ a::S for X ":                                   "/* for */ a::S ",
		"impl<T> X<T> ":                                                "",
		// A ] inside an attribute's string doesn't end it (F5-P1).
		"#[doc = r#\"]\"#]\n#[doc = \"]\"]\nimpl a::S for X ": "a::S ",
	} {
		src := []byte(in + "{")
		got := ""
		if s, e, ok := implTraitSpan(src, 0, len(src)-1); ok {
			got = string(src[s:e])
		}
		if got != want {
			t.Errorf("implTraitSpan(%q) = %q, want %q", in, got, want)
		}
	}
}

// skipAttr ends an attribute at its own ], never at one inside a string,
// raw string or char literal (F5-P1, R1-m2). Each input starts at the [.
func TestSkipAttr(t *testing.T) {
	for in, want := range map[string]string{
		`[a] x`:                     `[a]`,
		`[a(b[c])] x`:               `[a(b[c])]`,
		`[doc = "]"] x`:             `[doc = "]"]`,
		`[doc = "\"]"] x`:           `[doc = "\"]"]`,
		`[doc = r"]"] x`:            `[doc = r"]"]`,
		`[doc = r#"]"#] x`:          `[doc = r#"]"#]`,
		`[doc = r##"]"#]"##] x`:     `[doc = r##"]"#]"##]`,
		`[x = b"]"] x`:              `[x = b"]"]`,
		`[x = br#"]"#] x`:           `[x = br#"]"#]`,
		`[x = c"]"] x`:              `[x = c"]"]`,
		`[x = cr#"a"]"#] x`:         `[x = cr#"a"]"#]`,
		`[x = ']'] x`:               `[x = ']']`,
		`[x = '''] ']'`:             `[x = ''']`,
		`[x = 'é',']'] x`:           `[x = 'é',']']`,
		`[x(for<'a> Fn(&'a u8))] x`: `[x(for<'a> Fn(&'a u8))]`,
		`[bar(r)] x`:                `[bar(r)]`,
		`[doc = r#"]"# x`:           ``, // unterminated
		`[doc = "never closed] x`:   ``,
	} {
		got := ""
		if k := skipAttr([]byte(in), 0, len(in)); k > 0 {
			got = in[:k]
		}
		if got != want {
			t.Errorf("skipAttr(%q) = %q, want %q", in, got, want)
		}
	}
	// end bounds the search.
	if k := skipAttr([]byte("[a] x"), 0, 2); k != -1 {
		t.Errorf("skipAttr past end = %d", k)
	}
}

// The call scan skips an attribute the same way: a ] in its string doesn't
// end it, so the call after it is still seen (R1-m2, rust.go's rustSyntax).
func TestRustSyntaxSkipsAttributeStrings(t *testing.T) {
	src := []byte("fn f() {\n    #[allow(x, reason = \"]\")]\n    #[doc = r#\"]\"#]\n    g(1);\n}\n")
	d := &doc{path: "src/lib.rs", src: src, lines: lineStarts(src), d: &scipb.Document{}, occ: map[int][]int{}}
	f := &fn{d: d, name: span{3, 4}, body: span{0, len(src)}, f: facts.Function{ID: "fixture:f/0"}}
	d.fns = []*fn{f}
	c := &conv{opt: Options{Lang: Rust}, out: &facts.Doc{}, docs: []*doc{d}}
	c.rustSyntax()
	var got []string
	for _, call := range c.out.Calls {
		got = append(got, fmt.Sprintf("%s/%d line %d", call.Target.Name, call.Target.Arity, call.Line))
	}
	if !slices.Equal(got, []string{"g/1 line 4"}) {
		t.Errorf("calls %q, want g/1 at line 4", got)
	}
}

func TestInvoked(t *testing.T) {
	c := &conv{opt: Options{Lang: Go}}
	for src, want := range map[string]bool{"f()": true, "f[int](x)": true, "f)": false, "f[i]": false, "f": false, "f (x)": true} {
		if got := c.invoked([]byte(src), 1); got != want {
			t.Errorf("go %q: %v", src, got)
		}
	}
	c.opt.Lang = Rust
	for src, want := range map[string]bool{"f()": true, "f::<Vec<u8>>()": true, "f::<fn() -> u8>(g)": true, "f::<T>;": false, "f::g()": false, "f\n  (x)": true} {
		if got := c.invoked([]byte(src), 1); got != want {
			t.Errorf("rust %q: %v", src, got)
		}
	}
}

func TestGoModulesAndEnv(t *testing.T) {
	root := t.TempDir()
	for _, p := range []string{"go.mod", "svc/go.mod", "vendor/x/go.mod", "testdata/y/go.mod", ".hidden/go.mod"} {
		os.MkdirAll(filepath.Dir(filepath.Join(root, p)), 0o755)
		os.WriteFile(filepath.Join(root, p), []byte("module x\n"), 0o644)
	}
	mods, err := GoModules(root)
	if err != nil || !slices.Equal(mods, []string{".", "svc"}) {
		t.Errorf("modules %v, %v", mods, err)
	}
	env := setEnv([]string{"GOOS=darwin", "PATH=/bin", "CGO_ENABLED=1", "GOFLAGS=-tags=x", "GOEXPERIMENT=rangefunc"}, GoEnv...)
	if !slices.Equal(env, []string{"PATH=/bin", "GOOS=linux", "GOARCH=amd64", "CGO_ENABLED=0", "GOENV=off", "GOFLAGS=", "GOEXPERIMENT="}) {
		t.Errorf("env %v", env)
	}
	if got := withoutEnv([]string{"PATH=/bin", "RUSTFLAGS=-Cx", "CARGO_ENCODED_RUSTFLAGS=x", "CARGO_BUILD_TARGET=y", "CARGO_TARGET_DIR=/t", "CARGO_PROFILE_DEV_OPT_LEVEL=3", "CARGO_HOME=/h"}, rustAmbient); !slices.Equal(got, []string{"PATH=/bin", "CARGO_HOME=/h"}) {
		t.Errorf("rust env %v", got)
	}
	var cfg map[string]any
	json.Unmarshal(RustConfig(false), &cfg)
	if cfg["cargo"].(map[string]any)["target"] != RustTarget || cfg["cargo"].(map[string]any)["buildScripts"] == nil {
		t.Errorf("config %v", cfg)
	}
	json.Unmarshal(RustConfig(true), &cfg)
	if _, ok := cfg["cargo"].(map[string]any)["buildScripts"]; ok {
		t.Errorf("build scripts on: config %v", cfg)
	}
}

// Documents outside the root are dropped even when another index puts
// them there through its directory.
func TestDropsDocumentsOutsideRoot(t *testing.T) {
	ix, err := ReadIndex(filepath.Join(goFixture.dir, "index.scip"))
	if err != nil {
		t.Fatal(err)
	}
	ix = proto.Clone(ix).(*scipb.Index)
	ix.Documents = append(ix.Documents, &scipb.Document{RelativePath: "../../elsewhere.go", Language: "go"})
	d, err := Convert(Options{Lang: Go, Repo: "fixture", Root: goFixture.dir}, []Index{{Dir: ".", Index: ix}})
	if err != nil {
		t.Fatal(err)
	}
	// Two generated test mains (app's and the root package's) and the one
	// added here.
	if d.Notes[0].Kind != "dropped_documents" || !strings.HasPrefix(d.Notes[0].Message, "3 ") {
		t.Errorf("notes %+v", d.Notes)
	}
}

// The Rust runner fetches --locked when there is a Cargo.lock, builds in the
// target directory it is given (not the caller's CARGO_TARGET_DIR), and
// passes none of the caller's RUSTFLAGS to cargo or rust-analyzer.
func TestRustRunnerEnvAndLockedFetch(t *testing.T) {
	bin, log := t.TempDir(), filepath.Join(t.TempDir(), "log")
	ix, _ := filepath.Abs(filepath.Join(rustFixture.dir, "index.scip"))
	os.WriteFile(filepath.Join(bin, "cargo"), []byte("#!/bin/sh\necho \"cargo $* target=$CARGO_TARGET_DIR flags=$RUSTFLAGS\" >> '"+log+"'\n"), 0o755)
	os.WriteFile(filepath.Join(bin, "rust-analyzer"), []byte("#!/bin/sh\necho \"rust-analyzer target=$CARGO_TARGET_DIR flags=$RUSTFLAGS\" >> '"+log+"'\nwhile [ $# -gt 0 ]; do [ \"$1\" = --output ] && /bin/cp '"+ix+"' \"$2\"; shift; done\n"), 0o755)
	root, target := t.TempDir(), t.TempDir()
	os.WriteFile(filepath.Join(root, "Cargo.toml"), []byte("[package]\nname = \"x\"\n"), 0o644)
	env := []string{"PATH=" + bin, "RUSTFLAGS=-Ctarget-cpu=native", "CARGO_TARGET_DIR=/ambient"}
	for _, lock := range []bool{false, true} {
		if lock {
			os.WriteFile(filepath.Join(root, "Cargo.lock"), []byte("version = 4\n"), 0o644)
		}
		os.Remove(log)
		if _, err := RunIndexer(context.Background(), RunOptions{Options: Options{Lang: Rust, Repo: "x", Root: root}, CargoTargetDir: target, Env: env, Log: io.Discard}, t.TempDir()); err != nil {
			t.Fatal(err)
		}
		b, _ := os.ReadFile(log)
		fetch := "cargo fetch"
		if lock {
			fetch += " --locked"
		}
		want := fetch + " target=" + target + " flags=\nrust-analyzer target=" + target + " flags=\n"
		if string(b) != want {
			t.Errorf("Cargo.lock %v: ran\n%s\nwant\n%s", lock, b, want)
		}
	}
}

// cfg(test) is read as a predicate: only one that can't hold with test off
// marks code as test.
func TestCfgTest(t *testing.T) {
	for attr, want := range map[string]bool{
		"#[cfg(test)]":                          true,
		"#[cfg(all(test, unix))]":               true,
		"#[cfg(all(unix, any(test, doctest)))]": false,
		"#[cfg(not(test))]":                     false,
		"#[cfg(not(any(test, miri)))]":          false,
		`#[cfg(feature = "test-utils")]`:        false,
		`#[cfg(any(test, feature = "test"))]`:   false,
		`#[cfg(all(test, feature = "x"))]`:      true,
		"#[cfg(not(not(test)))]":                true,
		"#[cfg(target_os = \"linux\")]":         false,
		// An unclosed quote or a trailing backslash (comment lines reach
		// the parser too) is no predicate, not a panic (F2-P2).
		`#[cfg(any(test, feature = "a)]"))]`: false,
		`#[cfg(all(test, feature = "x\)]`:    false,
	} {
		if got := cfgTest(attr); got != want {
			t.Errorf("cfgTest(%s) = %v, want %v", attr, got, want)
		}
	}
}

// A nested Go module in a directory named like app's external test package
// (app_test/, its own go.mod, beside app/'s package app_test): both are
// indexed, and their ids stay apart (A-M9). The two committed indexes
// stand in for the two modules.
func TestConvertGoNestedModuleNamedLikeATestPackage(t *testing.T) {
	root := t.TempDir()
	if err := os.CopyFS(root, os.DirFS(goFixture.dir)); err != nil {
		t.Fatal(err)
	}
	if err := os.CopyFS(filepath.Join(root, "app_test"), os.DirFS(statsFixture.dir)); err != nil {
		t.Fatal(err)
	}
	var idx []Index
	for _, m := range []struct{ dir, fx string }{{".", goFixture.dir}, {"app_test", statsFixture.dir}} {
		ix, err := ReadIndex(filepath.Join(m.fx, "index.scip"))
		if err != nil {
			t.Fatal(err)
		}
		idx = append(idx, Index{Dir: m.dir, Index: ix})
	}
	d, err := Convert(Options{Lang: Go, Repo: "fixture", Root: root, Revision: "r1"}, idx)
	if err != nil {
		t.Fatal(err)
	}
	ids := fnIDs(d)
	for _, id := range []string{"fixture:app[test].helper/0", "fixture:app[test].TestExternal/1", "fixture:app_test.helper/0", "fixture:app_test.Use/0"} {
		if !slices.Contains(ids, id) {
			t.Errorf("missing %s", id)
		}
	}
	wantEdges(t, d, "fixture:app[test].TestExternal/1", 9, "fixture:app[test].helper/0 call precise")
	wantEdges(t, d, "fixture:app_test.Use/0", 15, "fixture:app_test.helper/0 call precise")
	for _, n := range d.Notes {
		if n.Kind == "duplicate_definition" {
			t.Errorf("note: %+v", n)
		}
	}
}
