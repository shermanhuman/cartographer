package project_test

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/shermanhuman/cartographer/internal/project"
	"github.com/shermanhuman/cartographer/internal/query"
)

func readMap(files map[string]string) func(string) ([]byte, error) {
	return func(p string) ([]byte, error) {
		if c, ok := files[p]; ok {
			return []byte(c), nil
		}
		return nil, project.ErrNoFile
	}
}

// #57: each step's pins come from the nearest pin files at or above its
// source roots, up to the repo root; nearer files win per language and the
// root's are the fallback. Go reads the root's.
func TestStepPinsNearestSourceRoot(t *testing.T) {
	files := map[string]string{
		"mise.toml":            "[tools]\ngo = \"1.27\"\nelixir = \"1.18\"\n",
		"board/mise.toml":      "[tools]\nerlang = \"28.3.1\"\n",
		"board/.tool-versions": "elixir 1.19.5-otp-28\n",
	}
	s := &project.Settings{Extract: []string{"go", "javascript", "elixir"}, SourceRoots: []string{"web", "board/lib", "board/assets/js"}, Schema: &project.SchemaSettings{}}
	steps, err := project.ReadStepPins(readMap(files), s)
	if err != nil {
		t.Fatal(err)
	}
	for _, step := range []string{"elixir", "schema"} {
		sp := steps[step]
		if sp.Err != nil || sp.Pins["erlang"] != "28.3.1" || sp.Pins["elixir"] != "1.19.5-otp-28" {
			t.Errorf("%s pins %v %v, want board's erlang and elixir", step, sp.Pins, sp.Err)
		}
	}
	if sp := steps["go"]; sp.Err != nil || sp.Pins["go"] != "1.27" {
		t.Errorf("go pins %v %v", sp.Pins, sp.Err)
	}
	if sp := steps["javascript"]; sp.Err != nil {
		t.Errorf("javascript: %v", sp.Err)
	}

	// Only the root names Elixir; the board names Erlang: the root is the
	// fallback, language by language.
	delete(files, "board/.tool-versions")
	steps, _ = project.ReadStepPins(readMap(files), s)
	if sp := steps["elixir"]; sp.Err != nil || sp.Pins["erlang"] != "28.3.1" || sp.Pins["elixir"] != "1.18" {
		t.Errorf("fallback: %v %v", sp.Pins, sp.Err)
	}
}

// A step with no pin it needs can't run: its refusal names the source
// roots it looked from. Two roots pinning different versions refuse too.
func TestStepPinsRefusalNamesSourceRoot(t *testing.T) {
	files := map[string]string{"mise.toml": "[tools]\ngo = \"1.27\"\n"}
	s := &project.Settings{Extract: []string{"go", "elixir"}, SourceRoots: []string{"board/lib"}}
	steps, err := project.ReadStepPins(readMap(files), s)
	if err != nil {
		t.Fatal(err)
	}
	e := steps["elixir"].Err
	if e == nil || !strings.Contains(e.Error(), "no erlang version") || !strings.Contains(e.Error(), "board/lib") {
		t.Errorf("elixir refusal %v, want no erlang version naming board/lib", e)
	}
	if steps["go"].Err != nil {
		t.Errorf("go: %v", steps["go"].Err)
	}
	// No source_roots: Elixir's default, lib.
	steps, _ = project.ReadStepPins(readMap(files), &project.Settings{Extract: []string{"elixir"}})
	if e := steps["elixir"].Err; e == nil || !strings.Contains(e.Error(), "from lib") {
		t.Errorf("default root refusal: %v", e)
	}
	files["a/.tool-versions"] = elixirPins
	files["b/.tool-versions"] = "erlang 27.3\nelixir 1.18.4-otp-27\n"
	steps, _ = project.ReadStepPins(readMap(files), &project.Settings{Extract: []string{"elixir"}, SourceRoots: []string{"a/lib", "b/lib"}})
	if e := steps["elixir"].Err; e == nil || !strings.Contains(e.Error(), "a/lib") || !strings.Contains(e.Error(), "b/lib") {
		t.Errorf("conflict refusal: %v", e)
	}
}

// #57 end to end: a member pinning Erlang and Elixir in board/ (the root
// pins an Erlang mise can't provide) runs its Elixir extractor with the
// board's pins, through the fake mise.
func TestElixirRunsWithItsSourceRootsPins(t *testing.T) {
	x := newH(t)
	_, sales, _ := x.world()
	x.push("sales", map[string]string{
		".cartographer/repo.toml": settings("shop", "acme/admin", `extract = ["elixir"]`, `source_roots = ["board/lib"]`),
		".tool-versions":          "erlang 0.0.1-missing\n",
		"board/mise.toml":         "[tools]\nerlang = \"28.3.1\"\nelixir = \"1.19.5-otp-28\"\n",
	})
	x.register(sales)
	res, err := x.runner().Cycle(context.Background(), "shop", true)
	if err != nil || !res.Imported {
		t.Fatalf("%+v %v", res, err)
	}
	m, _ := x.s.Manifest(context.Background(), res.Snapshot)
	if m.Tools["sales/erlang"] != "28.3.1" || m.Tools["sales/elixir"] != "1.19.5-otp-28" {
		t.Errorf("manifest tools %v, want board's pins", m.Tools)
	}
	if x.installs("erlang@0.0.1-missing") != 0 {
		t.Error("the root's erlang pin was installed")
	}
}

// An extractor that can't run (no Erlang pinned anywhere it looks) is
// skipped: the refresh imports the rest, and status names the extractor
// and the source root it looked from.
func TestExtractorWithoutPinsIsSkipped(t *testing.T) {
	x := newH(t)
	_, sales, _ := x.world()
	x.push("sales", map[string]string{
		".cartographer/repo.toml": settings("shop", "acme/admin", `extract = ["elixir"]`, `source_roots = ["board/lib"]`),
		".tool-versions":          "",
	})
	x.register(sales)
	res, err := x.runner().Cycle(context.Background(), "shop", true)
	if err != nil || !res.Imported {
		t.Fatalf("want the map imported with elixir skipped: %+v %v", res, err)
	}
	revs, _ := x.mapped()
	if revs["sales"] == "" || revs["admin"] == "" {
		t.Errorf("mapped %v", revs)
	}
	var kind, file, msg string
	if err := x.s.DB.QueryRow(`SELECT kind, file, message FROM notes WHERE snapshot_id = ? AND repo = 'sales'`, res.Snapshot).Scan(&kind, &file, &msg); err != nil || kind != "extractor_skipped" || file != "board/lib" || !strings.HasPrefix(msg, "elixir: ") || !strings.Contains(msg, "no erlang version") {
		t.Errorf("note %q %q %q %v", kind, file, msg, err)
	}
	q := &query.Q{S: x.s, Snapshot: res.Snapshot}
	d, err := q.Status(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	text := d.Render(0)
	if !strings.Contains(text, "elixir: skipped") || !strings.Contains(text, "board/lib") {
		t.Errorf("status doesn't name the skipped extractor:\n%s", text)
	}
	if !strings.Contains(text, "extractor skipped") {
		t.Errorf("coverage doesn't mark sales elixir as skipped:\n%s", text)
	}
	if b, _ := os.ReadFile(filepath.Join(x.dir, "elixir.count")); strings.Count(string(b), "run") != 1 {
		t.Errorf("elixir ran %d times, want once (admin only)", strings.Count(string(b), "run"))
	}
}
