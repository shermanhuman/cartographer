package workspace

import (
	"context"
	"encoding/base64"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/shermanhuman/cartographer/internal/bundle"
	"github.com/shermanhuman/cartographer/internal/store"
)

func run(t *testing.T, dir string, args ...string) string {
	t.Helper()
	cmd := exec.Command(args[0], args[1:]...)
	cmd.Dir = dir
	cmd.Env = append(os.Environ(), "GIT_AUTHOR_NAME=t", "GIT_AUTHOR_EMAIL=t@t", "GIT_COMMITTER_NAME=t", "GIT_COMMITTER_EMAIL=t@t")
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("%v: %v\n%s", args, err, out)
	}
	return strings.TrimSpace(string(out))
}

func write(t *testing.T, p, content string) {
	t.Helper()
	os.MkdirAll(filepath.Dir(p), 0o755)
	if err := os.WriteFile(p, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

// setup makes a git repo "shop-app" and a workspace whose plugins cat the
// mini fixture's facts, and whose schema prepare appends to a log.
func setup(t *testing.T) (ws, repo, log string) {
	t.Helper()
	root := t.TempDir()
	repo = filepath.Join(root, "shop-app")
	write(t, filepath.Join(repo, "lib/shop/orders.ex"), "defmodule Shop.Orders do end\n")
	write(t, filepath.Join(repo, "docs/orders.md"), "# Orders\nSee Shop.Orders.\n")
	write(t, filepath.Join(repo, "priv/repo/migrations/001.exs"), "create table(:orders)\n")
	write(t, filepath.Join(repo, "README.md"), "# Shop\n")
	run(t, repo, "git", "init", "-q", "-b", "main")
	run(t, repo, "git", "add", ".")
	run(t, repo, "git", "commit", "-qm", "init")
	write(t, filepath.Join(repo, "untracked.md"), "# not tracked\n")

	ws = filepath.Join(root, "ws")
	fixture, _ := filepath.Abs("../../testdata/workspace-mini/snapshot")
	log = filepath.Join(ws, "prepare.log")
	write(t, filepath.Join(ws, "annotations/journeys.json"), mustRead(t, filepath.Join(fixture, "annotations/journeys.json")))
	write(t, filepath.Join(ws, FileName), `
name = "mini"
publish = "example/mini-map"
[contexts]
depth = 2
[[repos]]
name = "shop-app"
url = "https://github.com/example/shop-app"
path = "../shop-app"
plugins = ["fake"]
[plugins.fake]
version = "1"
command = ["sh", "-c", "test -f \"$1/lib/shop/orders.ex\" && test -n \"$SF\" && test -f ./cartographer.toml && cat `+fixture+`/facts/shop-app.json", "plugin", "{root}"]
env = { SF = "set" }
[schema]
prepare_repo = "shop-app"
prepare = "echo prepared >> `+log+`"
cache_key = ["priv/repo/migrations"]
version = "1"
command = ["cat", "`+fixture+`/facts/schema.json"]
`)
	return ws, repo, log
}

func mustRead(t *testing.T, p string) string {
	b, err := os.ReadFile(p)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func TestBuildProducesReadableSnapshot(t *testing.T) {
	ws, repo, log := setup(t)
	c, err := Load(ws)
	if err != nil {
		t.Fatal(err)
	}
	cache := t.TempDir()
	out := filepath.Join(t.TempDir(), "snap")
	now := time.Date(2026, 10, 15, 12, 0, 0, 0, time.UTC)
	m, err := Build(context.Background(), c, BuildOptions{Out: out, CacheDir: cache, Now: now})
	if err != nil {
		t.Fatal(err)
	}
	if m.ID != bundle.SnapshotID(c.Name, now) || !strings.HasPrefix(m.ID, "snapshot-20261015T120000Z-") || m.Repos[0].Revision != run(t, repo, "git", "rev-parse", "HEAD") || !m.Callers {
		t.Errorf("manifest = %+v", m)
	}
	b, err := bundle.Read(out)
	if err != nil {
		t.Fatal(err)
	}
	if len(b.Facts) != 2 || len(b.Annotations) != 1 {
		t.Errorf("facts=%d annotations=%d", len(b.Facts), len(b.Annotations))
	}
	var docs []string
	for _, d := range b.Docs {
		docs = append(docs, d.Path)
	}
	if strings.Join(docs, ",") != "README.md,docs/orders.md" {
		t.Errorf("docs = %v (untracked files must be excluded)", docs)
	}

	// Second build reuses the cached schema; prepare ran once.
	if _, err := Build(context.Background(), c, BuildOptions{Out: filepath.Join(t.TempDir(), "s2"), CacheDir: cache}); err != nil {
		t.Fatal(err)
	}
	if n := strings.Count(mustRead(t, log), "prepared"); n != 1 {
		t.Errorf("prepare ran %d times, want 1 (cache)", n)
	}
	// A migration change invalidates the cache.
	write(t, filepath.Join(repo, "priv/repo/migrations/002.exs"), "alter table(:orders)\n")
	run(t, repo, "git", "add", ".")
	run(t, repo, "git", "commit", "-qm", "m2")
	if _, err := Build(context.Background(), c, BuildOptions{Out: filepath.Join(t.TempDir(), "s3"), CacheDir: cache}); err != nil {
		t.Fatal(err)
	}
	if n := strings.Count(mustRead(t, log), "prepared"); n != 2 {
		t.Errorf("prepare ran %d times, want 2", n)
	}
}

func TestBuildRefOverride(t *testing.T) {
	ws, repo, _ := setup(t)
	first := run(t, repo, "git", "rev-parse", "HEAD")
	write(t, filepath.Join(repo, "lib/shop/billing.ex"), "defmodule Shop.Billing do end\n")
	run(t, repo, "git", "add", ".")
	run(t, repo, "git", "commit", "-qm", "two")
	c, _ := Load(ws)
	m, err := Build(context.Background(), c, BuildOptions{Out: filepath.Join(t.TempDir(), "s"), CacheDir: t.TempDir(), Refs: map[string]string{"shop-app": first}})
	if err != nil {
		t.Fatal(err)
	}
	if m.Repos[0].Revision != first {
		t.Errorf("revision = %s, want %s", m.Repos[0].Revision, first)
	}
}

func TestPluginRepoMismatchFails(t *testing.T) {
	ws, _, _ := setup(t)
	c, _ := Load(ws)
	c.Repos[0].Name = "other"
	c.Schema = nil
	_, err := Build(context.Background(), c, BuildOptions{Out: filepath.Join(t.TempDir(), "s"), CacheDir: t.TempDir()})
	if err == nil || !strings.Contains(err.Error(), `facts repo is "shop-app", want "other"`) {
		t.Fatalf("got %v", err)
	}
}

func TestExpandDropsEmptyOptionalFlag(t *testing.T) {
	got := expand([]string{"x", "--root", "{root}", "--schema-facts", "{schema_facts}", "--keep"}, map[string]string{"root": "/r", "schema_facts": ""})
	if strings.Join(got, " ") != "x --root /r --keep" {
		t.Errorf("got %v", got)
	}
}

func TestLoadRejectsUnknownKeysAndPlugins(t *testing.T) {
	dir := t.TempDir()
	write(t, filepath.Join(dir, FileName), "name = \"x\"\nbogus = 1\n")
	if _, err := Load(dir); err == nil || !strings.Contains(err.Error(), "bogus") {
		t.Errorf("unknown key: %v", err)
	}
	write(t, filepath.Join(dir, FileName), "name = \"x\"\n[[repos]]\nname = \"a\"\npath = \"a\"\nplugins = [\"nope\"]\n")
	if _, err := Load(dir); err == nil || !strings.Contains(err.Error(), `unknown plugin "nope"`) {
		t.Errorf("unknown plugin: %v", err)
	}
}

func TestLoadRejectsNegativeContextDepth(t *testing.T) {
	dir := t.TempDir()
	write(t, filepath.Join(dir, FileName), "name = \"x\"\n[contexts]\ndepth = -1\n")
	if _, err := Load(dir); err == nil || !strings.Contains(err.Error(), "contexts.depth") {
		t.Errorf("negative depth: %v", err)
	}
}

func TestTemplateLoads(t *testing.T) {
	dir := t.TempDir()
	write(t, filepath.Join(dir, FileName), Template)
	if _, err := Load(dir); err != nil {
		t.Fatal(err)
	}
}

func TestBuildFetchClonesMissingCheckout(t *testing.T) {
	ws, repo, _ := setup(t)
	c, _ := Load(ws)
	c.Schema = nil
	c.Repos[0].URL = repo // a local path works as a clone URL
	c.Repos[0].Path = filepath.Join(t.TempDir(), "clone", "shop-app")
	m, err := Build(context.Background(), c, BuildOptions{Out: filepath.Join(t.TempDir(), "s"), CacheDir: t.TempDir(), Fetch: true})
	if err != nil {
		t.Fatal(err)
	}
	if m.Repos[0].Revision != run(t, repo, "git", "rev-parse", "HEAD") {
		t.Errorf("revision = %s", m.Repos[0].Revision)
	}
}

func TestReviewStampsFingerprints(t *testing.T) {
	ws, _, _ := setup(t)
	c, _ := Load(ws)
	s, err := store.Open(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	sid, err := s.Import(context.Background(), "../../testdata/workspace-mini/snapshot")
	if err != nil {
		t.Fatal(err)
	}
	n, err := Review(context.Background(), c, s.DB, sid, "checkout")
	if err != nil || n != 3 {
		t.Fatalf("Review = %d, %v", n, err)
	}
	b := mustRead(t, filepath.Join(ws, "annotations/journeys.json"))
	for _, want := range []string{`"shop-app:Shop.Orders.create/2": "h2-changed"`, `"shop-app:Shop.Billing.charge/2": "h3"`, `"outcome": "An order row exists."`} {
		if !strings.Contains(b, want) {
			t.Errorf("missing %s in\n%s", want, b)
		}
	}
	if _, err := Review(context.Background(), c, s.DB, sid, "nope"); err == nil {
		t.Error("unknown annotation should fail")
	}
}

// A filtered (blobless) clone from a remote that honours --filter: git
// archive must lazily fetch blobs through the same environment.
func TestBuildFetchPartialCloneFromFilteredRemote(t *testing.T) {
	t.Setenv("GH_TOKEN", "tok-partial")
	ws, repo, _ := setup(t)
	// A PR head that the default refspec doesn't fetch.
	run(t, repo, "git", "checkout", "-qb", "pr")
	write(t, filepath.Join(repo, "lib/shop/billing.ex"), "defmodule Shop.Billing do end\n")
	run(t, repo, "git", "add", ".")
	run(t, repo, "git", "commit", "-qm", "pr")
	head := run(t, repo, "git", "rev-parse", "HEAD")
	run(t, repo, "git", "checkout", "-q", "main")
	bare := filepath.Join(t.TempDir(), "remote.git")
	run(t, repo, "git", "clone", "-q", "--bare", repo, bare)
	run(t, bare, "git", "update-ref", "refs/pull/1/head", head)
	run(t, bare, "git", "branch", "-D", "pr")
	run(t, bare, "git", "config", "uploadpack.allowFilter", "true")
	run(t, bare, "git", "config", "uploadpack.allowAnySHA1InWant", "true")

	c, _ := Load(ws)
	c.Schema = nil
	c.Repos[0].URL = "file://" + bare
	clone := filepath.Join(t.TempDir(), "clone", "shop-app")
	c.Repos[0].Path = clone
	m, err := Build(context.Background(), c, BuildOptions{Out: filepath.Join(t.TempDir(), "s"), CacheDir: t.TempDir(), Fetch: true, Refs: map[string]string{"shop-app": head}})
	if err != nil {
		t.Fatal(err)
	}
	if m.Repos[0].Revision != head {
		t.Errorf("revision = %s, want %s", m.Repos[0].Revision, head)
	}
	if got := run(t, clone, "git", "config", "remote.origin.partialclonefilter"); got != "blob:none" {
		t.Errorf("clone is not partial (filter %q): the test would not exercise lazy fetch", got)
	}
}

func TestGitEnvCarriesAuthOffArgv(t *testing.T) {
	t.Setenv("GH_TOKEN", "tok-env")
	t.Setenv("GIT_CONFIG_COUNT", "")
	dir := t.TempDir()
	run(t, dir, "git", "init", "-q")
	got, err := git(context.Background(), dir, "config", "--get", extraHeaderKey)
	if err != nil {
		t.Fatal(err)
	}
	want := "AUTHORIZATION: basic " + base64.StdEncoding.EncodeToString([]byte("x-access-token:tok-env"))
	if strings.TrimSpace(got) != want {
		t.Errorf("extraheader = %q, want %q", got, want)
	}
}

func TestFetchErrorDoesNotLeakToken(t *testing.T) {
	const tok = "ghs_supersecret123"
	t.Setenv("GH_TOKEN", tok)
	basic := base64.StdEncoding.EncodeToString([]byte("x-access-token:" + tok))
	r := Repo{Name: "x", URL: "file://" + filepath.Join(t.TempDir(), "missing.git")}
	err := fetchRepo(context.Background(), r, filepath.Join(t.TempDir(), "x"), "")
	if err == nil {
		t.Fatal("fetch of a missing remote should fail")
	}
	for _, s := range []string{tok, basic} {
		if strings.Contains(err.Error(), s) {
			t.Errorf("error leaks credential: %v", err)
		}
	}
	got := redact("fatal: bad config http.https://github.com/.extraheader=AUTHORIZATION: basic " + basic + "\nnext " + tok)
	if strings.Contains(got, basic) || strings.Contains(got, tok) || !strings.Contains(got, "next") {
		t.Errorf("redact = %q", got)
	}
}

func TestPluginsAndPrepareDoNotSeeTokens(t *testing.T) {
	for _, k := range []string{"GH_TOKEN", "GITHUB_TOKEN", "GH_ENTERPRISE_TOKEN", "GITHUB_ENTERPRISE_TOKEN"} {
		t.Setenv(k, "secret-"+k)
	}
	t.Setenv("GIT_CONFIG_COUNT", "1")
	t.Setenv("GIT_CONFIG_KEY_0", "http.extraheader")
	t.Setenv("GIT_CONFIG_VALUE_0", "secret-header")
	ws, _, _ := setup(t)
	c, _ := Load(ws)
	envOut := filepath.Join(t.TempDir(), "env")
	p := c.Plugins["fake"]
	p.Command = []string{"sh", "-c", "env >> " + envOut + " && " + p.Command[2], "plugin", "{root}"}
	c.Plugins["fake"] = p
	c.Schema.Prepare = "env >> " + envOut
	if _, err := Build(context.Background(), c, BuildOptions{Out: filepath.Join(t.TempDir(), "s"), CacheDir: t.TempDir()}); err != nil {
		t.Fatal(err)
	}
	env := mustRead(t, envOut)
	if !strings.Contains(env, "SF=set") {
		t.Fatalf("plugin env not captured:\n%s", env)
	}
	if strings.Contains(env, "secret") || strings.Contains(env, "GIT_CONFIG_") {
		t.Errorf("child env carries credentials:\n%s", env)
	}
}

func TestSchemaCacheRebuildsInvalidEntryAndKeysOnEnv(t *testing.T) {
	ws, _, log := setup(t)
	c, _ := Load(ws)
	cache := t.TempDir()
	build := func() {
		t.Helper()
		if _, err := Build(context.Background(), c, BuildOptions{Out: filepath.Join(t.TempDir(), "s"), CacheDir: cache}); err != nil {
			t.Fatal(err)
		}
	}
	build()
	entries, _ := filepath.Glob(filepath.Join(cache, "schema", "*.json"))
	if len(entries) != 1 {
		t.Fatalf("cache entries = %v", entries)
	}
	// A truncated entry is rebuilt, not trusted.
	os.WriteFile(entries[0], []byte(`{"facts_version":`), 0o644)
	build()
	if n := strings.Count(mustRead(t, log), "prepared"); n != 2 {
		t.Errorf("prepare ran %d times, want 2 (invalid cache rebuilt)", n)
	}
	build()
	if n := strings.Count(mustRead(t, log), "prepared"); n != 2 {
		t.Errorf("prepare ran %d times, want 2 (rebuilt entry reused)", n)
	}
	// Changing schema env or the plugin code misses the cache.
	c.Schema.Env = map[string]string{"MIX_ENV": "test"}
	build()
	if _, err := Build(context.Background(), c, BuildOptions{Out: filepath.Join(t.TempDir(), "s"), CacheDir: cache, PluginsDigest: "other"}); err != nil {
		t.Fatal(err)
	}
	if n := strings.Count(mustRead(t, log), "prepared"); n != 4 {
		t.Errorf("prepare ran %d times, want 4 (env and plugins in key)", n)
	}
	if tmps, _ := filepath.Glob(filepath.Join(cache, "schema", ".*")); len(tmps) != 0 {
		t.Errorf("temp files left: %v", tmps)
	}
}

func TestLoadValidatesKeepAndPrepareRepo(t *testing.T) {
	dir := t.TempDir()
	for _, keep := range []string{"0", "-1"} {
		write(t, filepath.Join(dir, FileName), "name = \"x\"\nkeep = "+keep+"\n")
		if _, err := Load(dir); err == nil || !strings.Contains(err.Error(), "keep must be at least 1") {
			t.Errorf("keep=%s: %v", keep, err)
		}
	}
	write(t, filepath.Join(dir, FileName), "name = \"x\"\n")
	if c, err := Load(dir); err != nil || c.Keep != 30 {
		t.Errorf("default keep: %v %v", c, err)
	}
	write(t, filepath.Join(dir, FileName), "name = \"x\"\n[schema]\nprepare = \"true\"\ncommand = [\"cat\"]\n")
	if _, err := Load(dir); err == nil || !strings.Contains(err.Error(), "prepare_repo") {
		t.Errorf("prepare without prepare_repo: %v", err)
	}
}

// An extraction error with git archive output still unread must fail fast,
// not block on the pipe (the old code waited on git before draining it).
func TestArchiveErrorDoesNotHang(t *testing.T) {
	repo := t.TempDir()
	run(t, repo, "git", "init", "-q", "-b", "main")
	big := strings.Repeat("x", 4096)
	for i := 0; i < 200; i++ { // ~800 KB of archive, far beyond a pipe buffer
		write(t, filepath.Join(repo, fmt.Sprintf("f%03d.txt", i)), big+fmt.Sprint(i))
	}
	run(t, repo, "git", "add", ".")
	run(t, repo, "git", "commit", "-qm", "big")
	blocker := filepath.Join(t.TempDir(), "file")
	write(t, blocker, "not a directory")
	done := make(chan error, 1)
	go func() {
		_, err := archive(context.Background(), repo, "HEAD", filepath.Join(blocker, "dst"))
		done <- err
	}()
	select {
	case err := <-done:
		if err == nil {
			t.Fatal("want an error extracting under a regular file")
		}
	case <-time.After(10 * time.Second):
		t.Fatal("archive hung after an extraction error")
	}
}

// git pads an archive past the end marker the tar reader stops at. A user
// with many open pipes gets small ones, so the padding must be read too: here
// it is more than any default pipe holds.
func TestArchiveReadsAllOfGitsOutput(t *testing.T) {
	repo := t.TempDir()
	run(t, repo, "git", "init", "-q")
	commit(t, repo, "a.go")
	git, err := exec.LookPath("git")
	if err != nil {
		t.Fatal(err)
	}
	bin := t.TempDir()
	write(t, filepath.Join(bin, "git"), "#!/bin/sh\n'"+git+"' \"$@\" && exec head -c 2000000 /dev/zero\n")
	os.Chmod(filepath.Join(bin, "git"), 0o755)
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	files, err := archive(ctx, repo, "HEAD", t.TempDir())
	if err != nil || len(files) != 1 {
		t.Fatalf("files = %v, err = %v", files, err)
	}
}

func commit(t *testing.T, repo, file string) string {
	t.Helper()
	write(t, filepath.Join(repo, file), "// "+file+"\n")
	run(t, repo, "git", "add", ".")
	run(t, repo, "git", "commit", "-qm", file)
	return run(t, repo, "git", "rev-parse", "HEAD")
}

// --fetch on an existing checkout builds the upstream revision: a fetch moves
// only origin/*, not the local branch HEAD points at.
func TestBuildFetchExistingCheckoutUsesUpstream(t *testing.T) {
	for _, managed := range []bool{true, false} {
		t.Run(fmt.Sprint("managed=", managed), func(t *testing.T) {
			ws, repo, _ := setup(t)
			c, _ := Load(ws)
			c.Schema = nil
			c.Repos[0].URL = repo
			c.Repos[0].Path = filepath.Join(t.TempDir(), "clone")
			if !managed { // a developer's own checkout
				run(t, repo, "git", "clone", "-q", repo, c.Repos[0].Path)
			}
			build := func() string {
				t.Helper()
				m, err := Build(context.Background(), c, BuildOptions{Out: filepath.Join(t.TempDir(), "s"), CacheDir: t.TempDir(), Fetch: true})
				if err != nil {
					t.Fatal(err)
				}
				return m.Repos[0].Revision
			}
			build()
			upstream := commit(t, repo, "lib/shop/new.ex")
			if got := build(); got != upstream {
				t.Errorf("second fetch build = %s, want upstream %s", got, upstream)
			}
			// A configured branch resolves against origin too.
			run(t, repo, "git", "branch", "release")
			c.Repos[0].Ref = "release"
			build()
			run(t, repo, "git", "checkout", "-q", "release")
			rel := commit(t, repo, "lib/shop/rel.ex")
			run(t, repo, "git", "checkout", "-q", "main")
			if got := build(); got != rel {
				t.Errorf("ref=release build = %s, want %s", got, rel)
			}
		})
	}
}

// Fetch (build --fetch-only) is the only step that holds the token: it runs
// no plugin or prepare, stores no credential, and leaves everything a later
// Build without Fetch needs, offline and without a token.
func TestFetchOnlyThenOfflineBuild(t *testing.T) {
	const tok = "ghs_fetchonly"
	t.Setenv("GH_TOKEN", tok)
	ws, repo, _ := setup(t)
	bare := filepath.Join(t.TempDir(), "remote.git")
	run(t, repo, "git", "clone", "-q", "--bare", repo, bare)
	run(t, bare, "git", "config", "uploadpack.allowFilter", "true")
	run(t, bare, "git", "config", "uploadpack.allowAnySHA1InWant", "true")
	c, _ := Load(ws)
	c.Repos[0].URL = "file://" + bare
	clone := filepath.Join(t.TempDir(), "clone", "shop-app")
	c.Repos[0].Path = clone
	marker := filepath.Join(t.TempDir(), "ran")
	p := c.Plugins["fake"]
	p.Command = []string{"sh", "-c", "echo plugin >> " + marker + " && " + p.Command[2], "plugin", "{root}"}
	c.Plugins["fake"] = p
	c.Schema.Prepare = "echo prepare >> " + marker

	fetchOnly := func() {
		t.Helper()
		if err := Fetch(context.Background(), c, nil, nil); err != nil {
			t.Fatal(err)
		}
		if _, err := os.Stat(marker); err == nil {
			t.Fatalf("fetch-only ran a plugin or prepare: %s", mustRead(t, marker))
		}
		if cfg := run(t, clone, "git", "config", "--local", "--list"); strings.Contains(cfg, "extraheader") || strings.Contains(cfg, tok) ||
			strings.Contains(cfg, base64.StdEncoding.EncodeToString([]byte("x-access-token:"+tok))) {
			t.Fatalf("clone config stores a credential:\n%s", cfg)
		}
	}
	offlineBuild := func(want string) {
		t.Helper()
		t.Setenv("GH_TOKEN", "")
		os.Rename(bare, bare+".gone") // no network either
		defer os.Rename(bare+".gone", bare)
		defer t.Setenv("GH_TOKEN", tok)
		m, err := Build(context.Background(), c, BuildOptions{Out: filepath.Join(t.TempDir(), "s"), CacheDir: t.TempDir()})
		if err != nil {
			t.Fatal(err)
		}
		if m.Repos[0].Revision != want {
			t.Errorf("revision = %s, want %s", m.Repos[0].Revision, want)
		}
	}
	fetchOnly()
	if got := run(t, clone, "git", "config", "remote.origin.partialclonefilter"); got != "blob:none" {
		t.Fatalf("clone is not partial (filter %q)", got)
	}
	offlineBuild(run(t, repo, "git", "rev-parse", "HEAD"))

	// Upstream moves: the next fetch-only must move what the build uses.
	os.Remove(marker)
	upstream := commit(t, repo, "lib/shop/next.ex")
	run(t, repo, "git", "push", "-q", bare, "main")
	fetchOnly()
	offlineBuild(upstream)
}

func TestSchemaCacheKeysOnRevisionWithoutCacheKey(t *testing.T) {
	ws, repo, log := setup(t)
	c, _ := Load(ws)
	c.Schema.CacheKey = nil
	cache := t.TempDir()
	build := func() {
		t.Helper()
		if _, err := Build(context.Background(), c, BuildOptions{Out: filepath.Join(t.TempDir(), "s"), CacheDir: cache}); err != nil {
			t.Fatal(err)
		}
	}
	build()
	build()
	commit(t, repo, "lib/shop/x.ex")
	build()
	if n := strings.Count(mustRead(t, log), "prepared"); n != 2 {
		t.Errorf("prepare ran %d times, want 2 (cached per revision)", n)
	}
}

func TestSchemaCacheKeyMustMatch(t *testing.T) {
	ws, _, _ := setup(t)
	c, _ := Load(ws)
	c.Schema.CacheKey = []string{"priv/repo/migrations", "priv/repo/migratoins"}
	_, err := Build(context.Background(), c, BuildOptions{Out: filepath.Join(t.TempDir(), "s"), CacheDir: t.TempDir()})
	if err == nil || !strings.Contains(err.Error(), `cache_key "priv/repo/migratoins" matches nothing`) {
		t.Fatalf("got %v", err)
	}
}

// A failed build leaves no output directory (so a retry can run) and no
// temporary directory beside it.
func TestFailedBuildLeavesNoOutput(t *testing.T) {
	ws, _, _ := setup(t)
	c, _ := Load(ws)
	p := c.Plugins["fake"]
	good := p.Command
	p.Command = []string{"false"}
	c.Plugins["fake"] = p
	parent := t.TempDir()
	out := filepath.Join(parent, "snap")
	if _, err := Build(context.Background(), c, BuildOptions{Out: out, CacheDir: t.TempDir()}); err == nil {
		t.Fatal("want a plugin failure")
	}
	if left, _ := os.ReadDir(parent); len(left) != 0 {
		t.Fatalf("failed build left %v", left)
	}
	p.Command = good
	c.Plugins["fake"] = p
	if _, err := Build(context.Background(), c, BuildOptions{Out: out, CacheDir: t.TempDir()}); err != nil {
		t.Fatalf("retry: %v", err)
	}
	if _, err := bundle.Read(out); err != nil {
		t.Fatal(err)
	}
	if left, _ := os.ReadDir(parent); len(left) != 1 {
		t.Errorf("parent holds %v, want only the snapshot", left)
	}
}

func TestPluginAndPrepareStderrIsLogged(t *testing.T) {
	ws, _, _ := setup(t)
	c, _ := Load(ws)
	p := c.Plugins["fake"]
	p.Command = []string{"sh", "-c", "echo plugin-warning >&2 && " + p.Command[2], "plugin", "{root}"}
	c.Plugins["fake"] = p
	c.Schema.Prepare = "echo prepare-warning >&2"
	var logb strings.Builder
	if _, err := Build(context.Background(), c, BuildOptions{Out: filepath.Join(t.TempDir(), "s"), CacheDir: t.TempDir(), Log: &logb}); err != nil {
		t.Fatal(err)
	}
	for _, w := range []string{"plugin-warning", "prepare-warning"} {
		if !strings.Contains(logb.String(), w) {
			t.Errorf("log lacks %s:\n%s", w, logb.String())
		}
	}
}

// Fetch never moves a developer's own checkout, so when its branch is behind
// origin a later Build without Fetch would snapshot the stale commit: Fetch
// fails and says so instead.
func TestFetchOnlyRejectsStaleUserCheckout(t *testing.T) {
	ws, repo, _ := setup(t)
	c, _ := Load(ws)
	c.Schema = nil
	c.Repos[0].URL = repo
	c.Repos[0].Path = filepath.Join(t.TempDir(), "clone")
	run(t, repo, "git", "clone", "-q", repo, c.Repos[0].Path)
	if err := Fetch(context.Background(), c, nil, nil); err != nil {
		t.Fatalf("up-to-date checkout: %v", err)
	}
	commit(t, repo, "lib/shop/new.ex")
	err := Fetch(context.Background(), c, nil, nil)
	if err == nil || !strings.Contains(err.Error(), "differs from origin") {
		t.Fatalf("stale checkout: err = %v, want a differs-from-origin error", err)
	}
}

// A trailing-slash pattern takes the whole subtree; a glob's * stops at "/";
// only Markdown counts.
func TestIsDocPatterns(t *testing.T) {
	for _, tc := range []struct {
		file     string
		patterns []string
		want     bool
	}{
		{"docs/a.md", []string{"docs/"}, true},
		{"docs/x/y/b.md", []string{"docs/"}, true},
		{"docs/x/c.txt", []string{"docs/"}, false},
		{"docsextra/a.md", []string{"docs/"}, false},
		{"README.md", []string{"docs/"}, false},
		{"docs/a.md", []string{"docs/*.md"}, true},
		{"docs/x/b.md", []string{"docs/*.md"}, false},
		{"docs/x/b.md", []string{"docs/**/*.md"}, true}, // ** acts like *
		{"docs/x/y/b.md", []string{"docs/**/*.md"}, false},
		{"notes/n.md", nil, true},
	} {
		if got := isDoc(tc.file, tc.patterns); got != tc.want {
			t.Errorf("isDoc(%q, %q) = %v, want %v", tc.file, tc.patterns, got, tc.want)
		}
	}
}

// Local resolves every repo to a checkout and its HEAD: a [checkouts] entry
// from the user config, else the configured path, else a sibling of the
// workspace matched by origin URL or name. The checkout's HEAD wins over
// the configured ref, so a developer's branch is what gets mapped; a
// missing checkout is a clear error.
func TestLocalBuildsCheckoutHeads(t *testing.T) {
	ws, repo, _ := setup(t)
	run(t, ws, "git", "init", "-q", "-b", "main") // the workspace is a repo; its siblings are scanned
	c, _ := Load(ws)
	c.Schema = nil
	c.Repos[0].Ref = "origin/main" // as CI configures it; locally HEAD is a branch
	head := commit(t, repo, "lib/shop/billing.ex")
	write(t, filepath.Join(repo, "docs/dirty.md"), "uncommitted\n")

	paths, refs, err := Local(context.Background(), c, nil)
	if err != nil || paths["shop-app"] != repo || refs["shop-app"] != "HEAD" {
		t.Fatalf("Local = %v, %v, %v", paths, refs, err)
	}
	out := filepath.Join(t.TempDir(), "s")
	m, err := Build(context.Background(), c, BuildOptions{Out: out, CacheDir: t.TempDir(), Paths: paths, Refs: refs})
	if err != nil {
		t.Fatal(err)
	}
	if m.Repos[0].Revision != head {
		t.Errorf("revision = %s, want HEAD %s", m.Repos[0].Revision, head)
	}
	if _, err := os.Stat(filepath.Join(out, "docs/shop-app/docs/dirty.md")); err == nil {
		t.Error("an uncommitted file was snapshotted")
	}

	// The configured path is gone: a sibling with the repo's origin is found.
	moved := filepath.Join(filepath.Dir(repo), "renamed-app")
	os.Rename(repo, moved)
	run(t, moved, "git", "remote", "add", "origin", "https://github.com/example/shop-app")
	paths, _, err = Local(context.Background(), c, nil)
	if real, _ := filepath.EvalSymlinks(moved); err != nil || paths["shop-app"] != real {
		t.Errorf("sibling by origin: %v, %v", paths, err)
	}
	// A [checkouts] entry outranks both.
	elsewhere := filepath.Join(t.TempDir(), "x")
	run(t, filepath.Dir(elsewhere), "cp", "-R", moved, elsewhere)
	paths, _, err = Local(context.Background(), c, map[string]string{"shop-app": elsewhere})
	if err != nil || paths["shop-app"] != elsewhere {
		t.Errorf("explicit checkout: %v, %v", paths, err)
	}
	// Nothing anywhere: say where we looked.
	os.RemoveAll(moved)
	_, _, err = Local(context.Background(), c, nil)
	if err == nil || !strings.Contains(err.Error(), "shop-app") || !strings.Contains(err.Error(), c.RepoPath(c.Repos[0])) {
		t.Errorf("missing checkout: %v", err)
	}
}

// A relocated checkout (Paths, as build --local resolves it) builds with a
// schema: the cache key reads the checkout that is archived, not the
// configured path.
func TestSchemaKeyUsesTheResolvedCheckout(t *testing.T) {
	ws, repo, log := setup(t)
	moved := filepath.Join(t.TempDir(), "elsewhere")
	if err := os.Rename(repo, moved); err != nil {
		t.Fatal(err)
	}
	c, _ := Load(ws)
	m, err := Build(context.Background(), c, BuildOptions{Out: filepath.Join(t.TempDir(), "s"), CacheDir: t.TempDir(), Paths: map[string]string{"shop-app": moved}})
	if err != nil {
		t.Fatal(err)
	}
	if m.Repos[0].Revision != run(t, moved, "git", "rev-parse", "HEAD") || !strings.Contains(mustRead(t, log), "prepared") {
		t.Errorf("manifest %+v", m.Repos)
	}
}

// fakeDB is a SchemaDB that hands out a new port each Start and records
// stops.
type fakeDB struct{ starts, stops int }

func (f *fakeDB) Start(ctx context.Context, scratch string) (map[string]string, func(), error) {
	f.starts++
	if fi, err := os.Stat(scratch); err != nil || !fi.IsDir() {
		return nil, nil, fmt.Errorf("no scratch directory %s", scratch)
	}
	return map[string]string{"pg_host": "127.0.0.1", "pg_port": strconv.Itoa(40000 + f.starts)}, func() { f.stops++ }, nil
}

func (f *fakeDB) Key() string { return "fake 1" }

// A cartographer.toml [schema] with postgres = "managed" needs a database
// runner, expands its {pg_port} in env and command, stops it, and keys
// the cache on the unexpanded templates (another port hits the same key).
func TestLegacyManagedSchemaDB(t *testing.T) {
	ws, _, _ := setup(t)
	c, _ := Load(ws)
	fixture, _ := filepath.Abs("../../testdata/workspace-mini/snapshot")
	seen := filepath.Join(t.TempDir(), "seen")
	c.Schema.Postgres = "managed"
	c.Schema.Env = map[string]string{"TEST_DB_PORT": "{pg_port}"}
	c.Schema.Prepare = "echo env=$TEST_DB_PORT >> " + seen
	c.Schema.Command = []string{"sh", "-c", "echo arg=$1 >> " + seen + "; cat " + fixture + "/facts/schema.json", "capture", "{pg_host}:{pg_port}"}
	if _, err := Build(context.Background(), c, BuildOptions{Out: filepath.Join(t.TempDir(), "s"), CacheDir: t.TempDir()}); err == nil || !strings.Contains(err.Error(), "needs a database runner") {
		t.Fatalf("want a missing-runner error, got %v", err)
	}
	var keys []string
	db := &fakeDB{}
	for i := 0; i < 2; i++ {
		cache := t.TempDir()
		if _, err := Build(context.Background(), c, BuildOptions{Out: filepath.Join(t.TempDir(), "s"), CacheDir: cache, SchemaDB: db}); err != nil {
			t.Fatal(err)
		}
		k, _ := filepath.Glob(filepath.Join(cache, "schema", "*.json"))
		keys = append(keys, filepath.Base(k[0]))
	}
	if got := mustRead(t, seen); got != "env=40001\narg=127.0.0.1:40001\nenv=40002\narg=127.0.0.1:40002\n" {
		t.Errorf("prepare and capture saw:\n%s", got)
	}
	if db.starts != 2 || db.stops != 2 {
		t.Errorf("starts %d stops %d", db.starts, db.stops)
	}
	if keys[0] != keys[1] {
		t.Errorf("cache keys differ across ports: %v", keys)
	}
	managed, _ := schemaKey(context.Background(), c, "", Repo{}, "", "", db)
	other, _ := schemaKey(context.Background(), c, "", Repo{}, "", "", &otherDB{db})
	c.Schema.Postgres = ""
	plain, _ := schemaKey(context.Background(), c, "", Repo{}, "", "", nil)
	if managed == plain || managed == other {
		t.Error("the postgres setting or the database's version isn't in the key")
	}
}

type otherDB struct{ *fakeDB }

func (otherDB) Key() string { return "fake 2" }

// #6: an allowlisted docs entry that matches nothing is skipped with a
// warning in the build log and a doc_not_found note in the snapshot.
func TestBuildWarnsMissingDocs(t *testing.T) {
	ws, _, _ := setup(t)
	c, err := Load(ws)
	if err != nil {
		t.Fatal(err)
	}
	c.Repos[0].Docs = []string{"docs/orders.md", "docs/ci.md"}
	var log strings.Builder
	out := filepath.Join(t.TempDir(), "snap")
	m, err := Build(context.Background(), c, BuildOptions{Out: out, CacheDir: t.TempDir(), Now: time.Now(), Log: &log})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(log.String(), `shop-app: docs entry "docs/ci.md" (allowlisted) matched no Markdown file`) {
		t.Errorf("no warning for the missing doc:\n%s", log.String())
	}
	if strings.Contains(log.String(), `"docs/orders.md"`) {
		t.Errorf("warned about a doc that exists:\n%s", log.String())
	}
	b, err := bundle.Read(out)
	if err != nil {
		t.Fatal(err)
	}
	var notes []string
	for _, d := range b.Facts {
		for _, n := range d.Notes {
			if n.Kind == "doc_not_found" {
				notes = append(notes, n.File)
			}
		}
	}
	if strings.Join(notes, ",") != "docs/ci.md" {
		t.Errorf("doc_not_found notes = %v, want [docs/ci.md]; facts %v", notes, m.Facts)
	}
}

func TestUnmatchedDocs(t *testing.T) {
	files := []string{"README.md", "docs/a.md", "docs/x/b.md"}
	got := unmatchedDocs(files, []string{"README.md", "docs/", "guide/", "docs/*.txt", "CHANGES.md"})
	if strings.Join(got, ",") != "guide/,docs/*.txt,CHANGES.md" {
		t.Errorf("unmatchedDocs = %v", got)
	}
	if unmatchedDocs(files, nil) != nil || docsNotes("r", "c", nil) != nil {
		t.Error("no patterns must mean no notes")
	}
}

// R1-M1 (#39): a plugin named docs keeps its facts beside the docs notes.
func TestDocsNotesBesideAPluginNamedDocs(t *testing.T) {
	ws, _, _ := setup(t)
	toml := mustRead(t, filepath.Join(ws, FileName))
	toml = strings.Replace(toml, `plugins = ["fake"]`, `plugins = ["docs"]`, 1)
	toml = strings.Replace(toml, `[plugins.fake]`, `[plugins.docs]`, 1)
	write(t, filepath.Join(ws, FileName), toml)
	c, err := Load(ws)
	if err != nil {
		t.Fatal(err)
	}
	c.Repos[0].Docs = []string{"docs/ci.md"}
	out := filepath.Join(t.TempDir(), "snap")
	if _, err := Build(context.Background(), c, BuildOptions{Out: out, CacheDir: t.TempDir(), Now: time.Now()}); err != nil {
		t.Fatal(err)
	}
	b, err := bundle.Read(out)
	if err != nil {
		t.Fatal(err)
	}
	modules, notes := 0, 0
	for _, d := range b.Facts {
		modules += len(d.Modules)
		for _, n := range d.Notes {
			if n.Kind == "doc_not_found" {
				notes++
			}
		}
	}
	if modules == 0 || notes != 1 {
		t.Errorf("modules %d (want the plugin's), doc_not_found notes %d (want 1)", modules, notes)
	}
}
