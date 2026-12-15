package main

import (
	"bytes"
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/shermanhuman/cartographer/internal/project"
)

// adviceFixture is one throwaway machine: acme/solo behind a bare origin
// reached through url.insteadOf, a checkout root and a store under
// directories whose names contain spaces, its own state and user config.
type adviceFixture struct {
	dir      string
	root     string // the configured checkout root: <dir>/my code/github
	checkout string // <root>/solo, when cloned
	upstream string // a clone that pushes to the bare origin
	bare     string
	db       string // <dir>/my maps/carto.db
}

func newAdviceFixture(t *testing.T, clone bool) *adviceFixture {
	t.Helper()
	dir := t.TempDir()
	f := &adviceFixture{
		dir:      dir,
		root:     filepath.Join(dir, "my code", "github"),
		upstream: filepath.Join(dir, "up"),
		bare:     filepath.Join(dir, "origin", "solo.git"),
		db:       filepath.Join(dir, "my maps", "carto.db"),
	}
	gitcfg := filepath.Join(dir, "gitconfig")
	os.WriteFile(gitcfg, []byte("[protocol \"file\"]\n\tallow = always\n[init]\n\tdefaultBranch = main\n"), 0o644)
	t.Setenv("GIT_CONFIG_GLOBAL", gitcfg)
	t.Setenv("GIT_CONFIG_NOSYSTEM", "1")
	t.Setenv("CARTOGRAPHER_STATE", filepath.Join(dir, "state"))
	cfg := filepath.Join(dir, "config.toml")
	os.WriteFile(cfg, []byte(fmt.Sprintf("checkout_roots = [%q]\n", f.root)), 0o644)
	t.Setenv("CARTOGRAPHER_CONFIG", cfg)
	for _, d := range []string{f.root, filepath.Dir(f.db), f.bare, filepath.Join(f.upstream, ".cartographer")} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	gitIn(t, f.bare, "init", "-q", "--bare", "-b", "main")
	gitIn(t, dir, "config", "--file", gitcfg, "url."+f.bare+".insteadOf", "https://github.com/acme/solo")
	os.WriteFile(filepath.Join(f.upstream, ".cartographer", "repo.toml"), []byte("project = \"solo\"\nmembers = [{repo = \"acme/solo\"}]\nextract = []\n"), 0o644)
	os.WriteFile(filepath.Join(f.upstream, "README.md"), []byte("# Solo\n"), 0o644)
	gitIn(t, f.upstream, "init", "-q", "-b", "main")
	gitIn(t, f.upstream, "add", ".")
	gitIn(t, f.upstream, "commit", "-qm", "init")
	gitIn(t, f.upstream, "push", "-q", f.bare, "HEAD:main")
	if clone {
		f.checkout = filepath.Join(f.root, "solo")
		gitIn(t, dir, "clone", "-q", f.bare, f.checkout)
		gitIn(t, f.checkout, "remote", "set-url", "origin", "git@github.com:acme/solo.git")
	}
	t.Chdir(dir) // outside any checkout, as a person running the advice may be
	return f
}

// sq quotes s for POSIX sh as the contract says the advice does: bare when
// it holds only [A-Za-z0-9/._-+:@], else single-quoted.
func sq(s string) string {
	safe := s != ""
	for _, r := range s {
		if !(r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' || strings.ContainsRune("/._-+:@", r)) {
			safe = false
			break
		}
	}
	if safe {
		return s
	}
	return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'"
}

// cliFails runs the CLI in-process and returns its error text; the case's
// fixture must make it fail.
func cliFails(t *testing.T, args ...string) string {
	t.Helper()
	stdin = strings.NewReader("")
	defer func() { stdin = os.Stdin }()
	var out bytes.Buffer
	err := run(context.Background(), args, &out)
	if err == nil {
		t.Fatalf("fixture broken: %v succeeded, want the failure that carries the advice\n%s", args, out.String())
	}
	return err.Error()
}

// cliOK runs the CLI in-process and fails the test unless it succeeds.
func cliOK(t *testing.T, args ...string) string {
	t.Helper()
	stdin = strings.NewReader("")
	defer func() { stdin = os.Stdin }()
	var out bytes.Buffer
	if err := run(context.Background(), args, &out); err != nil {
		t.Fatalf("%v: %v\n%s", args, err, out.String())
	}
	return out.String()
}

// adviceTranscript appends to $ADVICE_TRANSCRIPT, when set.
func adviceTranscript(t *testing.T, format string, a ...any) {
	t.Helper()
	path := os.Getenv("ADVICE_TRANSCRIPT")
	if path == "" {
		return
	}
	f, err := os.OpenFile(path, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o644)
	if err != nil {
		t.Errorf("ADVICE_TRANSCRIPT: %v", err)
		return
	}
	defer f.Close()
	fmt.Fprintf(f, format, a...)
}

// advised records the error, checks the fixture reached the intended error
// (msg contains reached), and returns the command after its last "run ".
func advised(t *testing.T, name, msg, reached string) string {
	t.Helper()
	cmd := ""
	if i := strings.LastIndex(msg, "run "); i >= 0 {
		cmd = strings.TrimSpace(msg[i+len("run "):])
	}
	adviceTranscript(t, "=== %s\nerror: %s\ncommand: %s\n", name, msg, cmd)
	if !strings.Contains(msg, reached) {
		adviceTranscript(t, "(fixture broken: not the intended error)\n\n")
		t.Fatalf("fixture broken: the error isn't the intended one (want %q in it):\n%s", reached, msg)
	}
	if cmd == "" {
		adviceTranscript(t, "(no command to run)\n\n")
		t.Fatalf("the error ends in no `run <command>`:\n%s", msg)
	}
	return cmd
}

// mentions fails unless the advised command contains each want.
func mentions(t *testing.T, cmd string, wants ...string) {
	t.Helper()
	for _, w := range wants {
		if !strings.Contains(cmd, w) {
			t.Errorf("the advised command doesn't contain %s\ncommand: %s", w, cmd)
		}
	}
	if t.Failed() {
		adviceTranscript(t, "(not run: the command doesn't name the paths as wanted)\n\n")
		t.FailNow()
	}
}

// runAdvice runs cmd through sh -c with the cartographer wrapper first on
// PATH, answering y to the registration prompt, and fails unless it exits 0.
func runAdvice(t *testing.T, bin, cmd string) string {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	c := exec.CommandContext(ctx, "sh", "-c", cmd)
	c.Env = append(os.Environ(), "PATH="+bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	c.Stdin = strings.NewReader("y\n")
	out, err := c.CombinedOutput()
	status := "exit 0"
	if err != nil {
		status = err.Error()
	}
	adviceTranscript(t, "output:\n%s%s\n\n", out, status)
	if err != nil {
		t.Fatalf("the advised command failed (%v)\ncommand: %s\noutput:\n%s", err, cmd, out)
	}
	return string(out)
}

// registeredIn fails unless project name is registered against db.
func registeredIn(t *testing.T, name, db string) *project.Registration {
	t.Helper()
	reg, err := project.Load(project.StateDir(), name)
	if err != nil {
		t.Fatalf("after the advice, project %s is not registered: %v", name, err)
	}
	if !project.SamePath(reg.Store, db) {
		t.Fatalf("after the advice, project %s records store %q, want %s", name, reg.Store, db)
	}
	return reg
}

// #40: each of the four recovery messages ends in a command a person can
// paste into sh as written, naming the right checkout and store even when
// their paths contain spaces; running it recovers.
func TestRecoveryAdviceRuns(t *testing.T) {
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	bin := t.TempDir()
	wrapper := "#!/bin/sh\nCARTOGRAPHER_TEST_CLI=1 exec " + sq(exe) + " \"$@\"\n"
	if err := os.WriteFile(filepath.Join(bin, "cartographer"), []byte(wrapper), 0o755); err != nil {
		t.Fatal(err)
	}

	// A registration from before stores were recorded ("store": "").
	t.Run("store", func(t *testing.T) {
		f := newAdviceFixture(t, true)
		cliOK(t, "project", "add", f.checkout, "--yes", "--db", f.db)
		sd := project.StateDir()
		reg, err := project.Load(sd, "solo")
		if err != nil {
			t.Fatal(err)
		}
		reg.Store = ""
		if err := project.Save(sd, reg); err != nil {
			t.Fatal(err)
		}
		msg := cliFails(t, "refresh", "solo", "--db", f.db)
		cmd := advised(t, "store", msg, "records no store")
		mentions(t, cmd, "cartographer project add "+sq(f.checkout), "--db "+sq(f.db))
		runAdvice(t, bin, cmd)
		registeredIn(t, "solo", f.db)
		if out := cliOK(t, "refresh", "solo", "--db", f.db); !strings.Contains(out, "solo: imported map ") {
			t.Errorf("refresh after the advice:\n%s", out)
		}
	})

	// No recorded store and no recorded checkout: the anchor's owner/name.
	t.Run("store-anchor", func(t *testing.T) {
		f := newAdviceFixture(t, true)
		cliOK(t, "project", "add", f.checkout, "--yes", "--db", f.db)
		sd := project.StateDir()
		reg, err := project.Load(sd, "solo")
		if err != nil {
			t.Fatal(err)
		}
		reg.Store, reg.Entry = "", ""
		for i := range reg.Members {
			reg.Members[i].Path = ""
		}
		if err := project.Save(sd, reg); err != nil {
			t.Fatal(err)
		}
		msg := cliFails(t, "refresh", "solo", "--db", f.db)
		cmd := advised(t, "store-anchor", msg, "records no store")
		mentions(t, cmd, "cartographer project add acme/solo --db "+sq(f.db))
		runAdvice(t, bin, cmd)
		registeredIn(t, "solo", f.db)
	})

	// No recorded store, a project registered from a member checkout
	// outside the checkout roots whose anchor was found beside it, and that
	// member checkout since deleted: project add acme/admin would find no
	// checkout, so the advice names the anchor's recorded checkout.
	t.Run("store-outside-roots", func(t *testing.T) {
		f := newAdviceFixture(t, false)
		away := filepath.Join(f.dir, "away from roots")
		gitcfg := os.Getenv("GIT_CONFIG_GLOBAL")
		repos := map[string]string{
			"admin": "project = \"shop\"\nmembers = [{repo = \"acme/admin\"}, {repo = \"acme/app\"}]\nextract = []\n",
			"app":   "project = \"shop\"\nanchor = \"acme/admin\"\nextract = []\n",
		}
		for name, toml := range repos {
			bare := filepath.Join(f.dir, "origin", name+".git")
			up := filepath.Join(f.dir, "up "+name)
			if err := os.MkdirAll(filepath.Join(up, ".cartographer"), 0o755); err != nil {
				t.Fatal(err)
			}
			gitIn(t, f.dir, "init", "-q", "--bare", "-b", "main", bare)
			gitIn(t, f.dir, "config", "--file", gitcfg, "url."+bare+".insteadOf", "https://github.com/acme/"+name)
			os.WriteFile(filepath.Join(up, ".cartographer", "repo.toml"), []byte(toml), 0o644)
			gitIn(t, up, "init", "-q", "-b", "main")
			gitIn(t, up, "add", ".")
			gitIn(t, up, "commit", "-qm", "init")
			gitIn(t, up, "push", "-q", bare, "HEAD:main")
			co := filepath.Join(away, name)
			gitIn(t, f.dir, "clone", "-q", bare, co)
			gitIn(t, co, "remote", "set-url", "origin", "git@github.com:acme/"+name+".git")
		}
		admin, app := filepath.Join(away, "admin"), filepath.Join(away, "app")
		cliOK(t, "project", "add", app, "--yes", "--db", f.db)
		sd := project.StateDir()
		reg, err := project.Load(sd, "shop")
		if err != nil {
			t.Fatal(err)
		}
		if m, ok := reg.Member("acme/admin"); !ok || !project.SamePath(m.Path, admin) {
			t.Fatalf("fixture broken: acme/admin's recorded checkout is %+v, want %s", m, admin)
		}
		reg.Store = ""
		if err := project.Save(sd, reg); err != nil {
			t.Fatal(err)
		}
		if err := os.RemoveAll(app); err != nil {
			t.Fatal(err)
		}
		msg := cliFails(t, "refresh", "shop", "--db", f.db)
		cmd := advised(t, "store-outside-roots", msg, "records no store")
		mentions(t, cmd, "cartographer project add "+sq(admin)+" --db "+sq(f.db))
		runAdvice(t, bin, cmd)
		if reg := registeredIn(t, "shop", f.db); reg.Anchor != "acme/admin" {
			t.Errorf("after the advice, project shop's anchor is %s, want acme/admin", reg.Anchor)
		}
	})

	// Another store than the recorded one: both stores quoted, no
	// placeholder for the checkout.
	t.Run("store-mismatch", func(t *testing.T) {
		f := newAdviceFixture(t, true)
		cliOK(t, "project", "add", f.checkout, "--yes", "--db", f.db)
		other := filepath.Join(filepath.Dir(f.db), "other one.db")
		msg := cliFails(t, "refresh", "solo", "--db", other)
		adviceTranscript(t, "=== store-mismatch\nerror: %s\n\n", msg)
		for _, want := range []string{"pass --db " + sq(f.db) + ",", "cartographer project add " + sq(f.checkout) + " --db " + sq(other) + " --move"} {
			if !strings.Contains(msg, want) {
				t.Errorf("the store-mismatch message lacks %s:\n%s", want, msg)
			}
		}
		if strings.Contains(msg, "<") {
			t.Errorf("the store-mismatch message has a placeholder:\n%s", msg)
		}
	})

	// A fork clone: origin is the fork, the project's repo another remote.
	// The advice names acme/solo, since project add <path> would take the
	// fork for the anchor.
	fork := func(t *testing.T) *adviceFixture {
		f := newAdviceFixture(t, true)
		gitIn(t, f.checkout, "remote", "set-url", "origin", "git@github.com:me/solo.git")
		gitIn(t, f.checkout, "remote", "add", "upstream", "git@github.com:acme/solo.git")
		cliOK(t, "project", "add", "acme/solo", "--yes", "--db", f.db)
		return f
	}
	anchorIs := func(t *testing.T, name string, db string) {
		t.Helper()
		if reg := registeredIn(t, name, db); reg.Anchor != "acme/solo" {
			t.Errorf("after the advice, project %s's anchor is %s, want acme/solo", name, reg.Anchor)
		}
	}
	t.Run("fork-rename", func(t *testing.T) {
		f := fork(t)
		os.WriteFile(filepath.Join(f.upstream, ".cartographer", "repo.toml"), []byte("project = \"solo2\"\nmembers = [{repo = \"acme/solo\"}]\nextract = []\n"), 0o644)
		gitIn(t, f.upstream, "commit", "-qam", "rename")
		gitIn(t, f.upstream, "push", "-q", f.bare, "HEAD:main")
		msg := cliFails(t, "refresh", "solo", "--db", f.db)
		cmd := advised(t, "fork-rename", msg, `names project "solo2", but it is registered as "solo"`)
		mentions(t, cmd, "cartographer project remove solo && cartographer project add acme/solo --db "+sq(f.db))
		runAdvice(t, bin, cmd)
		anchorIs(t, "solo2", f.db)
	})
	t.Run("fork-store", func(t *testing.T) {
		f := fork(t)
		sd := project.StateDir()
		reg, err := project.Load(sd, "solo")
		if err != nil {
			t.Fatal(err)
		}
		reg.Store = ""
		if err := project.Save(sd, reg); err != nil {
			t.Fatal(err)
		}
		msg := cliFails(t, "refresh", "solo", "--db", f.db)
		cmd := advised(t, "fork-store", msg, "records no store")
		mentions(t, cmd, "cartographer project add acme/solo --db "+sq(f.db))
		runAdvice(t, bin, cmd)
		anchorIs(t, "solo", f.db)
	})

	// The anchor's repo.toml now names another project.
	t.Run("rename", func(t *testing.T) {
		f := newAdviceFixture(t, true)
		cliOK(t, "project", "add", f.checkout, "--yes", "--db", f.db)
		os.WriteFile(filepath.Join(f.upstream, ".cartographer", "repo.toml"), []byte("project = \"solo2\"\nmembers = [{repo = \"acme/solo\"}]\nextract = []\n"), 0o644)
		gitIn(t, f.upstream, "commit", "-qam", "rename")
		gitIn(t, f.upstream, "push", "-q", f.bare, "HEAD:main")
		msg := cliFails(t, "refresh", "solo", "--db", f.db)
		cmd := advised(t, "rename", msg, `names project "solo2", but it is registered as "solo"`)
		mentions(t, cmd, "cartographer project remove solo && ", "cartographer project add "+sq(f.checkout), "--db "+sq(f.db))
		runAdvice(t, bin, cmd)
		regs, err := project.List(project.StateDir())
		if err != nil {
			t.Fatal(err)
		}
		var names []string
		for _, r := range regs {
			names = append(names, r.Name)
		}
		if !slices.Contains(names, "solo2") || slices.Contains(names, "solo") {
			t.Fatalf("after the advice, registered %v; want solo2 and not solo", names)
		}
		registeredIn(t, "solo2", f.db)
	})

	// Nothing registered, but a checkout under the checkout root names it.
	t.Run("notreg-found", func(t *testing.T) {
		f := newAdviceFixture(t, true)
		msg := cliFails(t, "refresh", "solo", "--db", f.db)
		cmd := advised(t, "notreg-found", msg, "project solo is not registered")
		mentions(t, cmd, "cartographer project add "+sq(f.checkout), "--db "+sq(f.db))
		runAdvice(t, bin, cmd)
		registeredIn(t, "solo", f.db)
	})

	// Nothing registered and no checkout names it.
	t.Run("notreg-none", func(t *testing.T) {
		f := newAdviceFixture(t, true)
		msg := cliFails(t, "refresh", "nosuch", "--db", f.db)
		cmd := advised(t, "notreg-none", msg, "project nosuch is not registered")
		if cmd != "cartographer project list" {
			adviceTranscript(t, "(not run: want cartographer project list)\n\n")
			t.Fatalf("advised %q, want cartographer project list\nerror: %s", cmd, msg)
		}
		runAdvice(t, bin, cmd)
	})

	// project add owner/name with nothing cloned under the checkout root.
	t.Run("clone", func(t *testing.T) {
		f := newAdviceFixture(t, false)
		want := filepath.Join(f.root, "solo")
		msg := cliFails(t, "project", "add", "acme/solo", "--db", f.db)
		cmd := advised(t, "clone", msg, "no checkout of acme/solo (nothing is cloned)")
		mentions(t, cmd, "git clone https://github.com/acme/solo "+sq(want)+" && ", "cartographer project add "+sq(want), "--db "+sq(f.db))
		runAdvice(t, bin, cmd)
		if _, err := os.Stat(filepath.Join(want, ".git")); err != nil {
			t.Fatalf("after the advice, no clone at %s: %v", want, err)
		}
		reg := registeredIn(t, "solo", f.db)
		if m, ok := reg.Member("acme/solo"); !ok || !project.SamePath(m.Path, want) {
			t.Errorf("after the advice, acme/solo's checkout is %+v, want %s", m, want)
		}
	})
}
