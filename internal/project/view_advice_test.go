package project_test

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/shermanhuman/cartographer/internal/project"
)

// failed is the header's line for a saved failure with this message and
// advice (Failure.Advice).
func failed(t *testing.T, msg, advice string) string {
	t.Helper()
	v := &project.View{Reg: &project.Registration{}, State: &project.State{Failed: &project.Failure{Step: "settings", Message: msg, Advice: advice}}, Now: time.Now()}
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
	line := failed(t, prose+" "+cmd, cmd)
	if !strings.Contains(line, "… "+cmd+"; retry") {
		t.Errorf("want the prose cut and the command whole, got:\n%s", line)
	}
	if strings.Contains(line, prose) {
		t.Errorf("the prose should be shortened:\n%s", line)
	}

	// A command longer than the limit on its own is still whole.
	long := "run cartographer project add '/" + strings.Repeat("x", 250) + "'"
	if line := failed(t, "no store: "+long, long); !strings.Contains(line, ": … "+long+"; retry") {
		t.Errorf("want the long command whole, got:\n%s", line)
	}

	// " run " inside the command's own path is still the command.
	cmd = "run cartographer project remove solo && cartographer project add '/home/u/first run data/github/solo' --db '/home/u/.local/share/cartographer/carto.db'"
	prose = ".cartographer/repo.toml names project \"" + strings.Repeat("s", 60) + "\", but it is registered as \"solo\":"
	if line := failed(t, prose+" "+cmd, cmd); !strings.Contains(line, "… "+cmd+"; retry") {
		t.Errorf("want the command whole though its path holds \" run \", got:\n%s", line)
	}
}

// A long one-line message that holds " run " but carries no advice is cut
// at 200 bytes from its start, as is advice the message doesn't end in.
func TestFailureMentioningRunCut(t *testing.T) {
	msg := "schema: build: schema database: initdb: exit status 1: initdb: error: cannot be run as root " + strings.Repeat("detail ", 400)
	for _, advice := range []string{"", "run cartographer refresh"} {
		line := failed(t, msg, advice)
		if !strings.Contains(line, ": "+msg[:200]+"…; retry") || len(line) > 400 {
			t.Errorf("advice %q: want the message cut at 200 bytes, got %d bytes:\n%s", advice, len(line), line)
		}
	}
}

// A long message without advice is cut at 200 bytes, as before.
func TestFailureWithoutAdviceCut(t *testing.T) {
	msg := "boom: " + strings.Repeat("x", 300) + " rerun later"
	line := failed(t, msg, "")
	if !strings.Contains(line, ": "+msg[:200]+"…; retry") || strings.Contains(line, msg[:201]) {
		t.Errorf("want the message cut at 200 bytes, got:\n%s", line)
	}
}

// The anchor renames the project upstream: the cycle fails with recovery
// advice, and the header shows the advised command whole, though a cut at
// 200 bytes would fall inside it (`project remove` whole, `project add`'s
// path broken). The checkouts sit under "first run data": " run " in a
// path is no mark of where the advice starts.
func TestRenamedProjectHeaderAdviceWhole(t *testing.T) {
	x := newH(t)
	x.root = filepath.Join(x.dir, "first run data", "github")
	if err := os.MkdirAll(x.root, 0o755); err != nil {
		t.Fatal(err)
	}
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
	msg, cmd := st.Failed.Message, st.Failed.Advice
	i := len(msg) - len(cmd)
	if !strings.HasPrefix(cmd, "run ") || !strings.HasSuffix(msg, ": "+cmd) || i >= 200 || len(msg) <= 200 || !strings.Contains(cmd, "/first run data/") {
		t.Fatalf("want advice under \"first run data\" that a cut at 200 bytes would break, got %q (advice %q)", msg, cmd)
	}
	res := x.command(sales)
	if res.err != nil {
		t.Fatal(res.err)
	}
	if !strings.Contains(res.header, "behind the fetched commits: admin failed at settings") || !strings.Contains(res.header, " "+cmd+"; retry") {
		t.Errorf("header lacks the whole command %q:\n%s", cmd, res.header)
	}
}
