package project_test

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/shermanhuman/cartographer/internal/project"
	"github.com/shermanhuman/cartographer/internal/session"
)

func TestTopicMembership(t *testing.T) {
	x := newH(t)
	_, sales, _ := x.world()
	home := x.repo("project-shop", map[string]string{project.SettingsFile: "project = \"shop\"\nmembership = \"github-topic\"\n"})
	if err := os.Rename(sales, filepath.Join(home, "sales")); err != nil {
		t.Fatal(err)
	}
	write := func(name, body string) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(x.dir, name), []byte(body), 0755); err != nil {
			t.Fatal(err)
		}
	}
	write("gh", `#!/bin/sh
[ "$*" = "api --hostname github.com --paginate --slurp user/repos?per_page=100" ] || exit 1
[ "$(cat "$TOPIC_FIXTURE")" = fail ] && { echo 'gh: HTTP 401: Bad credentials' >&2; exit 1; }
cat "$TOPIC_FIXTURE"
`)
	t.Setenv("PATH", x.dir+":"+os.Getenv("PATH"))
	t.Setenv("TOPIC_FIXTURE", filepath.Join(x.dir, "repos"))
	const first = `[[{"id":1,"full_name":"acme/project-shop","topics":["project-shop"]},{"id":2,"full_name":"acme/admin","topics":["project-shop"]},{"id":3,"full_name":"acme/infra","topics":["project-other"]}],`
	const both = first + `[{"id":4,"full_name":"acme/sales","topics":["project-shop","project-other"]}]]`
	write("repos", first+`[{"id":7,"full_name":"other/missing","topics":["project-shop"]}]]`)
	plan, err := x.runner().Plan(context.Background(), home)
	if err != nil || len(plan.Missing) != 1 || !strings.Contains(plan.Missing[0], "other/missing") {
		t.Fatalf("missing checkout: %v %v", plan, err)
	}
	write("repos", both)
	reg := x.register(home)
	if len(reg.Members) != 2 || !project.SamePath(reg.Members[1].Path, filepath.Join(home, "sales")) {
		t.Fatal(reg.Members)
	}
	cycle := func() {
		t.Helper()
		if _, err := x.runner().Cycle(context.Background(), "shop", true); err != nil {
			t.Fatal(err)
		}
	}
	cycle()
	sess := &session.Session{Store: x.s, DataDir: filepath.Dir(x.db), DB: x.db, Cwd: home, StateDir: x.state, Now: x.clock}
	q, _, err := sess.Query(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(strings.Join(q.Notes, " "), "GitHub topic project-shop") {
		t.Fatal(q.Notes)
	}
	revs, id := x.mapped()
	if len(revs) != 2 || revs["sales"] == "" || revs["admin"] == "" {
		t.Fatal(revs)
	}
	view := func() *project.View {
		t.Helper()
		reg, err := project.Load(x.state, "shop")
		if err != nil {
			t.Fatal(err)
		}
		st, err := project.LoadState(x.state, "shop")
		if err != nil {
			t.Fatal(err)
		}
		return &project.View{Reg: reg, State: st, Now: x.clock()}
	}
	// A failed discovery changes neither the registration nor the map. Each
	// fixture isolates one check: want is the reason it must give.
	for _, c := range []struct{ repos, want string }{
		{"fail", "HTTP 401: Bad credentials"},
		{"broken", "reading GitHub repositories"},
		{first + `[{"id":44,"full_name":"other/project-shop","topics":[]}]]`, "ambiguous project repositories"},
		{first + `[{"id":5,"full_name":"other/admin","topics":["project-shop"]}]]`, "with the same repository name"},
		{`[[{"id":2,"full_name":"acme/admin","topics":["project-shop"]},{"id":4,"full_name":"acme/sales","topics":["project-shop"]}]]`, "cannot see project repository"},
		{`[[{"id":1,"full_name":"acme/project-shop","topics":["project-shop"]},{"id":3,"full_name":"acme/infra","topics":["project-other"]}]]`, "no visible members"},
		{"[[]]", "cannot see project repository"},
		// Every approved member replaced: nothing approved is left to build.
		{`[[{"id":1,"full_name":"acme/project-shop","topics":[]},{"id":9,"full_name":"acme/admin","topics":["project-shop"]},{"id":8,"full_name":"other/sales","topics":["project-shop"]}]]`, "no approved member is still tagged"},
	} {
		write("repos", c.repos)
		_, err := x.runner().Cycle(context.Background(), "shop", true)
		if err == nil || !strings.Contains(err.Error(), c.want) {
			t.Fatalf("%s: want %q, got %v", c.repos, c.want, err)
		}
		r, err := project.Load(x.state, "shop")
		if err != nil || len(r.Members) != 2 {
			t.Fatalf("registration changed: %v %v", r, err)
		}
		if _, current := x.mapped(); current != id {
			t.Fatal("failed cycle replaced map")
		}
	}
	// A new repository waits for review; the approved ones keep refreshing.
	write("repos", strings.TrimSuffix(both, "]")+`,[{"id":6,"full_name":"other/new","topics":["project-shop"]}]]`)
	cycle()
	if _, current := x.mapped(); current != id {
		t.Fatal("an unapproved repository changed the map")
	}
	if p := strings.Join(view().Problems(), "\n"); !strings.Contains(p, "awaiting your review, so not mapped: other/new (new); run cartographer project add "+home+" --db "+x.db) {
		t.Fatal(p)
	}
	// A same-name replacement (same owner or another) is left out of the
	// build, but its approved record stays, so it still reads as replaced.
	for _, repl := range []string{`"id":9,"full_name":"acme/admin"`, `"id":5,"full_name":"other/admin"`} {
		write("repos", strings.Replace(both, `"id":2,"full_name":"acme/admin"`, repl, 1))
		cycle()
		if revs, _ := x.mapped(); len(revs) != 1 || revs["sales"] == "" {
			t.Fatalf("%s: mapped %v", repl, revs)
		}
		r, _ := project.Load(x.state, "shop")
		if m, ok := r.Member("acme/admin"); !ok || m.GitHubID != 2 {
			t.Fatalf("%s: approved record lost: %v", repl, r.Members)
		}
		if p := strings.Join(view().Problems(), "\n"); !strings.Contains(p, "acme/admin replaced by ") || !strings.Contains(p, "(GitHub id 2 -> ") {
			t.Fatal(p)
		}
	}
	// project add approves the replacement: the line is gone before any refresh.
	firstNine := strings.Replace(first, `"id":2,`, `"id":9,`, 1)
	bothNine := strings.Replace(both, `"id":2,`, `"id":9,`, 1)
	write("repos", bothNine)
	x.register(home)
	if p := strings.Join(view().Problems(), "\n"); strings.Contains(p, "awaiting") {
		t.Fatal(p)
	}
	cycle()
	if revs, _ := x.mapped(); len(revs) != 2 {
		t.Fatal(revs)
	}
	write("repos", firstNine+"[]]")
	cycle()
	if revs, _ := x.mapped(); len(revs) != 1 || revs["admin"] == "" {
		t.Fatal(revs)
	}
	if st, _ := project.LoadState(x.state, "shop"); len(st.Left) != 1 || st.Left[0] != "acme/sales" {
		t.Fatalf("departure not recorded: %v", st.Left)
	}
	write("repos", bothNine)
	cycle()
	if revs, _ := x.mapped(); len(revs) != 1 {
		t.Fatalf("rejoined member trusted automatically: %v", revs)
	}
	if p := strings.Join(view().Problems(), "\n"); !strings.Contains(p, "acme/sales (new)") {
		t.Fatal(p)
	}
	x.register(home)
	cycle()
	if revs, _ := x.mapped(); len(revs) != 2 {
		t.Fatal(revs)
	}
	// admin is renamed admin-old (same GitHub id) and a new repository takes
	// the old name: the renamed one stays approved and built, the newcomer waits.
	git := func(args ...string) {
		t.Helper()
		if out, err := exec.Command("git", args...).CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
	}
	git("config", "--file", x.gitcfg, "--add", "url."+filepath.Join(x.dir, "origins", "admin.git")+".insteadOf", "https://github.com/acme/admin-old")
	write("repos", strings.TrimSuffix(strings.Replace(bothNine, `{"id":9,"full_name":"acme/admin",`, `{"id":9,"full_name":"acme/admin-old",`, 1), "]")+`,[{"id":10,"full_name":"acme/admin","topics":["project-shop"]}]]`)
	cycle()
	if revs, _ := x.mapped(); len(revs) != 2 || revs["admin-old"] == "" || revs["sales"] == "" {
		t.Fatalf("renamed member not built: %v", revs)
	}
	if p := strings.Join(view().Problems(), "\n"); !strings.Contains(p, "awaiting your review, so not mapped: acme/admin (new)") {
		t.Fatal(p)
	}
}

func TestTopicSettings(t *testing.T) {
	for _, bad := range []string{"project='other'", "project='shop'\nanchor='acme/x'", "project='shop'\nmembers=[]", "project='shop'\nextract=['go']"} {
		if _, err := project.ParseSettings([]byte("membership='github-topic'\n"+bad), "acme/project-shop"); err == nil {
			t.Errorf("accepted %s", bad)
		}
	}
}

// Commands in status are runnable as pasted: quoted paths and the store.
func TestAwaitingReviewCommand(t *testing.T) {
	reg := &project.Registration{Name: "shop", Entry: "/p/my projects/shop", Store: "/d/my maps/carto.db",
		Members: []project.Member{{Repo: "acme/admin", GitHubID: 2}}}
	st := &project.State{Awaiting: &project.MembershipChange{
		Added:    []project.Candidate{{Repo: "acme/new", GitHubID: 7}},
		Replaced: []project.Replacement{{Old: "acme/admin", New: "other/admin", From: 2, To: 9}},
	}}
	p := strings.Join((&project.View{Reg: reg, State: st}).Problems(), "\n")
	want := "awaiting your review, so not mapped: acme/new (new), acme/admin replaced by other/admin (GitHub id 2 -> 9); run cartographer project add '/p/my projects/shop' --db '/d/my maps/carto.db'"
	if !strings.Contains(p, want) {
		t.Fatalf("want %q in\n%s", want, p)
	}
}

// A same-name replacement's clone hint works as pasted although the
// replaced repository's checkout holds the short-name folder.
func TestCloneCommandForSameNameReplacement(t *testing.T) {
	dir := t.TempDir()
	cfg := filepath.Join(dir, "gitconfig")
	bare := filepath.Join(dir, "other-admin.git")
	run := func(args ...string) {
		t.Helper()
		if out, err := exec.Command(args[0], args[1:]...).CombinedOutput(); err != nil {
			t.Fatalf("%v: %v\n%s", args, err, out)
		}
	}
	run("git", "init", "-q", "--bare", bare)
	if err := os.WriteFile(cfg, []byte("[url \""+bare+"\"]\n\tinsteadOf = https://github.com/other/admin\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	t.Setenv("GIT_CONFIG_GLOBAL", cfg)
	t.Setenv("GIT_CONFIG_NOSYSTEM", "1")
	root := filepath.Join(dir, "my project")
	if err := os.MkdirAll(filepath.Join(root, "admin", ".git"), 0o755); err != nil { // acme/admin's checkout
		t.Fatal(err)
	}
	cmd := project.CloneCommand("other/admin", []string{root})
	run("sh", "-c", cmd)
	if _, err := os.Stat(filepath.Join(root, "other-admin", ".git")); err != nil {
		t.Fatalf("%s: %v", cmd, err)
	}
	if again := project.CloneCommand("other/admin", []string{root}); !strings.Contains(again, "other-admin-2") {
		t.Fatalf("taken again, want a numbered folder: %s", again)
	}
	if free := project.CloneCommand("acme/sales", []string{root}); !strings.HasSuffix(free, "/sales'") {
		t.Fatalf("a free folder keeps its short name: %s", free)
	}
}
