package project_test

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/shermanhuman/cartographer/internal/project"
)

// failed is the header's line for a saved failure with this message.
func failed(t *testing.T, msg string) string {
	t.Helper()
	v := &project.View{Reg: &project.Registration{}, State: &project.State{Failed: &project.Failure{Step: "settings", Message: msg}}, Now: time.Now()}
	p := v.Problems()
	if len(p) != 1 {
		t.Fatalf("problems: %q", p)
	}
	return p[0]
}

// A long message's advised command stays whole; only the prose before it
// is shortened.
func TestFailureAdviceStaysWhole(t *testing.T) {
	prose := "the anchor names project " + strings.Repeat("p", 150) + ", but it is registered as \"shop\":"
	cmd := "run cartographer project remove shop && cartographer project add '/home/someone/" + strings.Repeat("d", 120) + "/admin' --db '/home/someone/.local/share/cartographer/carto.db'"
	line := failed(t, prose+" "+cmd)
	if !strings.Contains(line, "… "+cmd+"; retry") {
		t.Errorf("want the prose cut and the command whole, got:\n%s", line)
	}
	if strings.Contains(line, prose) {
		t.Errorf("the prose should be shortened:\n%s", line)
	}

	// A command longer than the limit on its own is still whole.
	long := "run cartographer project add '/" + strings.Repeat("x", 250) + "'"
	if line := failed(t, "no store: "+long); !strings.Contains(line, ": … "+long+"; retry") {
		t.Errorf("want the long command whole, got:\n%s", line)
	}
}

// A long message without advice is cut at 200 bytes, as before.
func TestFailureWithoutAdviceCut(t *testing.T) {
	msg := "boom: " + strings.Repeat("x", 300) + " rerun later"
	line := failed(t, msg)
	if !strings.Contains(line, ": "+msg[:200]+"…; retry") || strings.Contains(line, msg[:201]) {
		t.Errorf("want the message cut at 200 bytes, got:\n%s", line)
	}
}

// The anchor renames the project upstream: the cycle fails with recovery
// advice, and the header shows the advised command whole, though a cut at
// 200 bytes would fall inside it (`project remove` whole, `project add`'s
// path broken).
func TestRenamedProjectHeaderAdviceWhole(t *testing.T) {
	x := newH(t)
	_, sales, _ := x.world()
	x.register(sales)
	r := x.runner()
	if _, err := r.Cycle(context.Background(), "shop", true); err != nil {
		t.Fatal(err)
	}
	renamed := "shop-" + strings.Repeat("renamed-", 7)
	x.push("admin", map[string]string{".cartographer/repo.toml": settings(renamed, "", `members = [{repo = "acme/admin", branch = "main"}, {repo = "acme/sales"}, {repo = "acme/infra"}]`, `extract = ["elixir"]`, `docs = ["README.md"]`)})
	x.advance(15 * time.Minute)
	if _, err := r.Cycle(context.Background(), "shop", false); err == nil || !strings.Contains(err.Error(), renamed) {
		t.Fatalf("want the rename failure, got %v", err)
	}
	st, err := project.LoadState(x.state, "shop")
	if err != nil || st.Failed == nil {
		t.Fatalf("no saved failure: %+v %v", st, err)
	}
	msg := st.Failed.Message
	i := strings.LastIndex(msg, " run ")
	if i < 0 || i+1 >= 200 || len(msg) <= 200 {
		t.Fatalf("want advice that a cut at 200 bytes would break, got %q", msg)
	}
	cmd := msg[i+1:]
	res := x.command(sales)
	if res.err != nil {
		t.Fatal(res.err)
	}
	if !strings.Contains(res.header, "behind the fetched commits: admin failed at settings") || !strings.Contains(res.header, " "+cmd+"; retry") {
		t.Errorf("header lacks the whole command %q:\n%s", cmd, res.header)
	}
}
