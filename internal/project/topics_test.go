package project_test

import (
	"context"
	"os"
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
	for _, bad := range []string{
		"broken",
		first + `[{"id":44,"full_name":"other/project-shop","topics":[]}]]`,
		strings.Replace(both, `"id":2`, `"id":9`, 1),
		"[[]]",
		first + `[{"id":5,"full_name":"other/admin","topics":["project-shop"]}]]`,
		first + `[{"id":6,"full_name":"other/new","topics":["project-shop"]}]]`,
	} {
		write("repos", bad)
		_, err := x.runner().Cycle(context.Background(), "shop", true)
		if err == nil || strings.Contains(bad, "other/new") && !strings.Contains(err.Error(), "project add") {
			t.Fatalf("%s: %v", bad, err)
		}
		r, err := project.Load(x.state, "shop")
		if err != nil || len(r.Members) != 2 {
			t.Fatalf("registration changed: %v %v", r, err)
		}
		if _, current := x.mapped(); current != id {
			t.Fatal("failed cycle replaced map")
		}
	}
	write("repos", first+"[]]")
	cycle()
	if revs, _ := x.mapped(); len(revs) != 1 || revs["admin"] == "" {
		t.Fatal(revs)
	}
	write("repos", both)
	if _, err := x.runner().Cycle(context.Background(), "shop", true); err == nil {
		t.Fatal("rejoined member trusted automatically")
	}
	x.register(home)
	cycle()
}

func TestTopicSettings(t *testing.T) {
	for _, bad := range []string{"project='other'", "project='shop'\nanchor='acme/x'", "project='shop'\nmembers=[]", "project='shop'\nextract=['go']"} {
		if _, err := project.ParseSettings([]byte("membership='github-topic'\n"+bad), "acme/project-shop"); err == nil {
			t.Errorf("accepted %s", bad)
		}
	}
}
