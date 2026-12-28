package query

import (
	"context"
	"strings"
	"testing"

	"github.com/shermanhuman/cartographer/internal/bundle"
	"github.com/shermanhuman/cartographer/internal/facts"
	"github.com/shermanhuman/cartographer/internal/store"
)

// newUncalled maps a made-up Elixir application and a Go package. Each
// function is named after the group it belongs in, or after what calls it.
func newUncalled(t *testing.T, callers bool) *Q {
	t.Helper()
	doc := func(repo, lang string, files map[string]string, functions, calls string) *facts.Doc {
		d := &facts.Doc{FactsVersion: 3, Producer: facts.Producer{Name: "t", Version: "1"}, Repo: repo}
		modules := map[string]bool{}
		for path, category := range files {
			d.Files = append(d.Files, facts.File{Path: path, Category: category})
		}
		// "file module name kind", one a line
		for i, l := range strings.Split(strings.TrimSpace(functions), "\n") {
			f := strings.Fields(l)
			mod := repo + ":" + f[1]
			if !modules[f[1]] {
				modules[f[1]] = true
				m := facts.Module{ID: mod, Name: f[1], File: f[0], Line: 1, Language: lang}
				if lang == "go" {
					m.Namespace = strings.Split(f[1], "/")
				}
				d.Modules = append(d.Modules, m)
			}
			d.Functions = append(d.Functions, facts.Function{ID: mod + "." + f[2] + "/0", Module: mod, Name: f[2], Kind: f[3], File: f[0], Line: i + 1})
		}
		// "from kind to"
		for _, l := range strings.Split(strings.TrimSpace(calls), "\n") {
			f := strings.Fields(l)
			d.Calls = append(d.Calls, facts.Call{From: repo + ":" + f[0] + "/0", Kind: f[1], To: repo + ":" + f[2] + "/0", File: d.Files[0].Path, Line: 7, Precision: "precise"})
		}
		return d
	}
	b := &bundle.Bundle{Manifest: bundle.Manifest{SnapshotFormat: bundle.Format, ID: "snapshot-u", Workspace: "w", CreatedAt: "2026-12-28T00:00:00Z",
		Callers: callers, Tools: map[string]string{"cartographer": "0.7.7"}, Contexts: bundle.ContextCfg{Depth: 2},
		Repos: []bundle.Repo{{Name: "shop", URL: "https://github.com/acme/shop", Revision: "r"}, {Name: "api", URL: "https://github.com/acme/api", Revision: "r"}}}}
	b.Facts = []*facts.Doc{
		doc("shop", "elixir", map[string]string{"lib/a.ex": "source", "test/support/help.ex": "test", "priv/repo/migrations/1.exs": "migration"}, `
lib/a.ex Shop.Cart dead def
lib/a.ex Shop.Cart recursive def
lib/a.ex Shop.Cart private defp
lib/a.ex Shop.Cart check def
lib/a.ex Shop.Cart checked_helper def
lib/a.ex Shop.Cart tested def
lib/a.ex Shop.Pay test_helper def
lib/a.ex Shop.Cart island def
lib/a.ex Shop.Cart loop_a def
lib/a.ex Shop.Cart loop_b def
lib/a.ex Shop.Cart own def
lib/a.ex Shop.Cart.Item nearby def
lib/a.ex Shop.Cart callback def
lib/a.ex Shop.Cart routed def
lib/a.ex Shop.Cart entry def
lib/a.ex Shop.Cart toplevel def
lib/a.ex Shop.Cart (top) top
lib/a.ex Shop.Pay used def
lib/a.ex Shop.Pay mfa def
lib/a.ex Shop.Pay migrated def
lib/a.ex Shop.Pay after_route def
lib/a.ex Shop.Cart shown def
lib/a.ex Shop.Cart deep def
lib/a.ex Shop.Cart shared def
lib/a.ex Shop.Cart both def
lib/a.ex Shop.Cart hidden def
lib/a.ex Shop.Cart guard defguardp
lib/a.ex Shop.Cart maybe def
lib/a.ex Shop.Cart maybe_helper def
test/support/help.ex Shop.Help unused def
priv/repo/migrations/1.exs Shop.Migration change def`, `
Shop.Cart.recursive local Shop.Cart.recursive
Shop.Cart.callback possible Shop.Cart.check
Shop.Cart.check remote Shop.Pay.used
Shop.Cart.check local Shop.Cart.checked_helper
Shop.Help.unused remote Shop.Cart.tested
Shop.Cart.tested remote Shop.Pay.test_helper
Shop.Help.unused remote Shop.Pay.test_helper
Shop.Help.unused remote Shop.Cart.check
Shop.Cart.dead local Shop.Cart.island
Shop.Cart.loop_a local Shop.Cart.loop_b
Shop.Cart.loop_b local Shop.Cart.loop_a
Shop.Cart.callback local Shop.Cart.own
Shop.Cart.callback remote Shop.Cart.Item.nearby
Shop.Cart.callback callback Shop.Cart.callback
Shop.Cart.(top) callback Shop.Cart.callback
Shop.Cart.(top) route Shop.Cart.routed
Shop.Cart.(top) entry Shop.Cart.entry
Shop.Cart.(top) remote Shop.Cart.toplevel
Shop.Cart.callback mfa Shop.Pay.mfa
Shop.Migration.change remote Shop.Pay.migrated
Shop.Cart.shown remote Shop.Pay.after_route
Shop.Cart.own local Shop.Cart.deep
Shop.Cart.Item.nearby remote Shop.Cart.shared
Shop.Pay.mfa remote Shop.Cart.shared
Shop.Cart.callback local Shop.Cart.both
Shop.Cart.Item.nearby remote Shop.Cart.both
Shop.Cart.private local Shop.Cart.hidden
Shop.Cart.dead possible Shop.Cart.maybe
Shop.Cart.maybe local Shop.Cart.maybe_helper`),
		doc("api", "go", map[string]string{"main.go": "source", "x_test.go": "test"}, `
main.go main main function
main.go main init function
main.go main dead function
main.go main Server.Handle method
main.go main handled function
main.go main Handled function
main.go in/lib Captured function
main.go in/lib Started function
x_test.go main TestX function`, `
main.Server.Handle call main.handled
main.Server.Handle call main.Handled
main.main capture in/lib.Captured
main.init call in/lib.Started`),
	}
	b.Facts[0].Routes = []facts.Route{{ID: "shop:route:Shop.Router:GET /", Method: "GET", Path: "/", Handler: "shop:Shop.Cart.shown/0", File: "lib/a.ex", Line: 1}}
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

func TestUncalledGroups(t *testing.T) {
	q := newUncalled(t, true)
	for _, c := range []struct {
		o     UncalledOptions
		want  string // the rows, short
		count int
	}{
		{UncalledOptions{}, `nobody calls it: main.dead Shop.Cart.dead Shop.Cart.recursive
check first: Shop.Cart.check Shop.Cart.maybe
only tests: Shop.Cart.tested
only unused code: Shop.Cart.hidden Shop.Cart.island Shop.Cart.loop_a Shop.Cart.loop_b Shop.Pay.test_helper`, 3},
		{UncalledOptions{Kinds: []string{"same-module", "same-context"}}, `only its own module: main.Handled Shop.Cart.checked_helper Shop.Cart.deep Shop.Cart.maybe_helper Shop.Cart.own Shop.Cart.toplevel
only its own context: Shop.Cart.Item.nearby Shop.Cart.both`, 8},
		{UncalledOptions{Repo: "api"}, "nobody calls it: main.dead", 1},
		{UncalledOptions{Context: "in.lib"}, "", 0}, // as `context` names it; its module is in/lib
		{UncalledOptions{Context: "Shop.Pay"}, "only unused code: Shop.Pay.test_helper", 0},
		{UncalledOptions{Repo: "shop", Limit: 2, Offset: 1}, "nobody calls it: Shop.Cart.recursive\ncheck first: Shop.Cart.check", 2},
	} {
		d, n, err := q.Uncalled(context.Background(), c.o)
		if err != nil {
			t.Fatal(err)
		}
		var got strings.Builder
		for _, l := range d.Body {
			if id, ok := strings.CutPrefix(l, "  FN "); ok {
				id = strings.Fields(id)[0]
				got.WriteString(" " + strings.TrimSuffix(id[strings.Index(id, ":")+1:], "/0"))
			} else {
				got.WriteString("\n" + l + ":")
			}
		}
		if s := strings.TrimSpace(got.String()); s != c.want || n != c.count {
			t.Errorf("%+v: %d\n%s\nwant %d\n%s", c.o, n, s, c.count, c.want)
		}
	}

	out := render(t)(first(q.Uncalled(context.Background(), UncalledOptions{})))
	has(t, out, "uncalled in every repository: 3 nobody calls it · 2 check first · 1 only tests · 5 only unused code · 6 only its own module · 2 only its own context",
		"not judged: Go methods 1", "Shop.Cart.dead/0  lib/a.ex:1", "may be called at ", "  (tests call it)")
	out = render(t)(first(q.Uncalled(context.Background(), UncalledOptions{Limit: 2})))
	has(t, out, "+9 more: offset=2")
}

func first[T any](d T, _ int, err error) (T, error) { return d, err }

func TestUncalledRefusesWhatItCannotJudge(t *testing.T) {
	for _, c := range []struct {
		callers bool
		o       UncalledOptions
		want    string
	}{
		{false, UncalledOptions{}, "built by cartographer 0.7.7, which didn't record every caller: run `cartographer refresh`"},
		{true, UncalledOptions{Repo: "shp"}, `no repository "shp" in this map (it has shop, api)`},
		{true, UncalledOptions{Kinds: []string{"live"}}, `no group "live"`},
		{true, UncalledOptions{Context: "Shop.Crat"}, `no context or module "Shop.Crat"`},
	} {
		d, _, err := newUncalled(t, c.callers).Uncalled(context.Background(), c.o)
		if d != nil || err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%+v: %v, %v; want %q", c.o, d, err, c.want)
		}
	}
}

// A framework's, a person's or a possible call starts a flow: its function
// is still where one starts.
func TestCandidatesKeepWhatRunsFromOutside(t *testing.T) {
	es, err := newUncalled(t, true).candidates(context.Background(), "shop")
	if err != nil {
		t.Fatal(err)
	}
	var got strings.Builder
	for _, e := range es {
		got.WriteString(e.Label + "\n")
	}
	has(t, got.String(), "Shop.Cart.callback/0", "Shop.Cart.entry/0", "Shop.Cart.maybe/0")
}
