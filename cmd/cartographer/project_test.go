package main

import (
	"bytes"
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/shermanhuman/cartographer/internal/project"
	"github.com/shermanhuman/cartographer/internal/store"
)

// cliProject makes acme/solo, its own anchor with no extractors, behind
// a bare origin reached through url.insteadOf, and its checkout.
func cliProject(t *testing.T) (checkout, upstream string) {
	t.Helper()
	dir := t.TempDir()
	cfg := filepath.Join(dir, "gitconfig")
	os.WriteFile(cfg, []byte("[init]\n\tdefaultBranch = main\n"), 0o644)
	t.Setenv("GIT_CONFIG_GLOBAL", cfg)
	t.Setenv("GIT_CONFIG_NOSYSTEM", "1")
	t.Setenv("CARTOGRAPHER_STATE", filepath.Join(dir, "state"))
	bare := filepath.Join(dir, "solo.git")
	os.MkdirAll(bare, 0o755)
	gitIn(t, bare, "init", "-q", "--bare", "-b", "main")
	gitIn(t, dir, "config", "--file", cfg, "url."+bare+".insteadOf", "https://github.com/acme/solo")
	upstream = filepath.Join(dir, "up")
	os.MkdirAll(filepath.Join(upstream, ".cartographer"), 0o755)
	os.WriteFile(filepath.Join(upstream, ".cartographer", "repo.toml"), []byte("project = \"solo\"\nmembers = [{repo = \"acme/solo\"}]\nextract = []\n"), 0o644)
	os.WriteFile(filepath.Join(upstream, "README.md"), []byte("# Solo\n"), 0o644)
	gitIn(t, upstream, "init", "-q", "-b", "main")
	gitIn(t, upstream, "add", ".")
	gitIn(t, upstream, "commit", "-qm", "init")
	gitIn(t, upstream, "push", "-q", bare, "HEAD:main")
	checkout = filepath.Join(dir, "github", "solo")
	gitIn(t, dir, "clone", "-q", bare, checkout)
	gitIn(t, checkout, "remote", "set-url", "origin", "git@github.com:acme/solo.git")
	return checkout, upstream
}

func TestProjectCommands(t *testing.T) {
	co, _ := cliProject(t)
	db := filepath.Join(t.TempDir(), "carto.db")
	stdin = strings.NewReader("n\n")
	defer func() { stdin = os.Stdin }()
	var buf bytes.Buffer
	if err := run(context.Background(), []string{"project", "add", co, "--db", db}, &buf); err == nil || !strings.Contains(buf.String(), "Register project solo? [y/N]") {
		t.Fatalf("declined: %v\n%s", err, buf.String())
	}
	if regs, _ := project.List(project.StateDir()); len(regs) != 0 {
		t.Fatal("registered without a yes")
	}
	stdin = strings.NewReader("") // not a terminal: no answer at all
	if err := run(context.Background(), []string{"project", "add", co, "--db", db}, &buf); err == nil || !strings.Contains(err.Error(), "pass --yes") {
		t.Errorf("no answer on stdin: %v", err)
	}
	out := cli(t, db, "project", "add", co, "--yes")
	if !strings.Contains(out, "acme/solo") || !strings.Contains(out, co) || !strings.Contains(out, "registered solo") {
		t.Fatalf("add:\n%s", out)
	}
	// The tests run with CARTOGRAPHER_NO_REBUILD: nothing builds by itself.
	if !strings.Contains(out, "automatic builds are off here") || strings.Contains(out, "the next command builds") {
		t.Errorf("add with rebuilds off promised a background build:\n%s", out)
	}
	if out := cli(t, db, "project", "add", co, "--yes"); !strings.Contains(out, "project solo is already registered") {
		t.Errorf("add over a registration says nothing:\n%s", out)
	}
	// #34: another --db must not silently move the registration.
	other := filepath.Join(t.TempDir(), "other.db")
	if err := run(context.Background(), []string{"project", "add", co, "--yes", "--db", other}, &buf); err == nil || !strings.Contains(err.Error(), "Pass --move") || !strings.Contains(err.Error(), "registered against store "+store.Resolve(db)) {
		t.Errorf("add against another store without --move: %v", err)
	}
	// The same store through a symlinked directory is the same store.
	link := filepath.Join(t.TempDir(), "link")
	if err := os.Symlink(filepath.Dir(db), link); err != nil {
		t.Fatal(err)
	}
	if err := run(context.Background(), []string{"project", "add", co, "--yes", "--db", filepath.Join(link, filepath.Base(db))}, &buf); err != nil {
		t.Errorf("add against the same store through a symlink: %v", err)
	}
	if reg, err := project.Load(project.StateDir(), "solo"); err != nil || reg.Store != store.Resolve(db) {
		t.Fatalf("refused add changed the registration: %+v %v", reg, err)
	}
	cli(t, other, "project", "add", co, "--yes", "--move")
	if reg, err := project.Load(project.StateDir(), "solo"); err != nil || reg.Store != store.Resolve(other) {
		t.Fatalf("--move didn't move it: %+v %v", reg, err)
	}
	cli(t, db, "project", "add", co, "--yes", "--move")
	// A refresh into another store refuses and advises a command; running
	// that command as written (plus --yes) moves the project there.
	err := run(context.Background(), []string{"refresh", "solo", "--db", other}, &buf)
	msg := ""
	if err != nil {
		msg = err.Error()
	}
	i := strings.Index(msg, "`cartographer project add ")
	j := strings.LastIndex(msg, "`")
	if i < 0 || j <= i {
		t.Fatalf("refresh into another store gave no command to run: %v", err)
	}
	advised := strings.Fields(msg[i+len("`cartographer ") : j])
	var advisedOut bytes.Buffer
	if err := run(context.Background(), append(advised, "--yes"), &advisedOut); err != nil {
		t.Fatalf("the advised command %q failed: %v\n%s", advised, err, advisedOut.String())
	}
	if reg, err := project.Load(project.StateDir(), "solo"); err != nil || reg.Store != store.Resolve(other) {
		t.Fatalf("the advised command didn't move the project: %+v %v", reg, err)
	}
	cli(t, db, "project", "add", co, "--yes", "--move")
	if out := cli(t, db, "project", "list"); !strings.Contains(out, "solo (anchor acme/solo)") || !strings.Contains(out, "never built") {
		t.Errorf("list:\n%s", out)
	}
	if out := cli(t, db, "refresh"); !strings.Contains(out, "solo: imported map ") {
		t.Fatalf("refresh:\n%s", out)
	}
	if out := cli(t, db, "refresh"); !strings.Contains(out, "nothing to build (unchanged)") {
		t.Errorf("second refresh:\n%s", out)
	}
	t.Chdir(co)
	if out := cli(t, db, "status", "--no-pull"); !strings.Contains(out, "main as fetched") || !strings.Contains(out, "your checkout: main") || !strings.Contains(out, "project solo · map id ") {
		t.Errorf("status:\n%s", out)
	}
	if err := run(context.Background(), []string{"refresh", "--head", "--from", co}, &buf); err == nil || !strings.Contains(err.Error(), "its own --db") {
		t.Errorf("refresh --head without --db: %v", err)
	}
	if err := run(context.Background(), []string{"refresh", "--head", "--from", co, "--db", db}, &buf); err == nil || !strings.Contains(err.Error(), "project solo's store") {
		t.Errorf("refresh --head into the project's store: %v", err)
	}
	headDB := filepath.Join(t.TempDir(), "head.db")
	if out := cli(t, headDB, "refresh", "--head", "--from", co); !strings.Contains(out, "your checkouts: imported map") {
		t.Errorf("refresh --head:\n%s", out)
	}
	// review edits the annotation in the checkout it runs in.
	os.MkdirAll(filepath.Join(co, ".cartographer", "annotations"), 0o755)
	os.WriteFile(filepath.Join(co, ".cartographer", "annotations", "n.json"), []byte(`{"annotations":[{"kind":"note","id":"n1","title":"N","cites":[]}]}`), 0o644)
	if out := cli(t, db, "review", "n1"); !strings.Contains(out, "reviewed n1 against snapshot-") || !strings.Contains(out, "commit .cartographer/annotations") {
		t.Errorf("review:\n%s", out)
	}
	if out := cli(t, db, "project", "remove", "solo"); !strings.Contains(out, "removed project solo") {
		t.Errorf("remove:\n%s", out)
	}
	if regs, _ := project.List(project.StateDir()); len(regs) != 0 {
		t.Error("still registered")
	}
	// An unregistered project's --head map is labelled all the same.
	if out := cli(t, headDB, "status", "--no-pull"); !strings.Contains(out, "your checkouts, built ") {
		t.Errorf("head status, unregistered:\n%s", out)
	}
}

// project add owner/name without a checkout prints the clone command and
// doesn't register; project init names the registered project.
func TestProjectAddWithoutCheckoutAndInit(t *testing.T) {
	co, _ := cliProject(t)
	db := filepath.Join(t.TempDir(), "carto.db")
	var buf bytes.Buffer
	err := run(context.Background(), []string{"project", "add", "acme/nowhere", "--yes", "--db", db}, &buf)
	if err == nil || !strings.Contains(err.Error(), "git clone https://github.com/acme/nowhere ") {
		t.Fatalf("%v", err)
	}
	if regs, _ := project.List(project.StateDir()); len(regs) != 0 {
		t.Fatal("registered")
	}
	cli(t, db, "project", "add", co, "--yes")
	os.Remove(filepath.Join(co, ".cartographer", "repo.toml"))
	out := cli(t, db, "project", "init", co)
	if !strings.Contains(out, "wrote "+filepath.Join(co, ".cartographer", "repo.toml")) || !strings.Contains(out, "git -C "+co+" switch -c cartographer-settings") {
		t.Errorf("init:\n%s", out)
	}
	if b, _ := os.ReadFile(filepath.Join(co, ".cartographer", "repo.toml")); !strings.Contains(string(b), `project = "solo"`) {
		t.Errorf("init wrote:\n%s", b)
	}
}

// A one-shot query from the checkout spawns the detached refresh child,
// which builds the map; the next query answers from it.
func TestQuerySpawnsAProjectRefresh(t *testing.T) {
	spawns := realChild(t)
	co, up := cliProject(t)
	db := filepath.Join(t.TempDir(), "carto.db")
	cli(t, db, "project", "add", co, "--yes")
	t.Chdir(co)
	var buf bytes.Buffer
	err := run(context.Background(), []string{"status", "--db", db, "--no-pull"}, &buf)
	if err == nil || !strings.Contains(err.Error(), "no map of project solo yet") {
		t.Fatalf("first query: %v\n%s", err, buf.String())
	}
	sd := project.StateDir()
	for deadline := time.Now().Add(30 * time.Second); ; time.Sleep(50 * time.Millisecond) {
		st, _ := project.LoadState(sd, "solo")
		_, running := project.Lock(sd, "solo").Running("solo")
		if st.Imported != "" && !running {
			break
		}
		if time.Now().After(deadline) {
			b, _ := os.ReadFile(project.LogPath(sd, "solo"))
			t.Fatalf("the child didn't build; log:\n%s", b)
		}
	}
	if spawns() != 1 {
		t.Errorf("%d spawns", spawns())
	}
	if out := cli(t, db, "status", "--no-pull"); !strings.Contains(out, "main as fetched") {
		t.Errorf("status:\n%s", out)
	}
	// Within the cadence, nothing is spawned however the upstream moves.
	gitIn(t, up, "commit", "-q", "--allow-empty", "-m", "more")
	cli(t, db, "status", "--no-pull")
	if spawns() != 1 {
		t.Errorf("%d spawns within the cadence", spawns())
	}
}

// The web map's status for a registered project's map is stale only when
// something differs or failed, not because its header line is set.
func TestServeStatusOfProjectMap(t *testing.T) {
	co, _ := cliProject(t)
	db := filepath.Join(t.TempDir(), "carto.db")
	cli(t, db, "project", "add", co, "--yes")
	cli(t, db, "refresh")
	t.Chdir(co)
	s, err := store.Open(db)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	sess := newSession(&common{db: db, noRebuild: true, noPull: true}, s, io.Discard)
	sess.Rebuild, sess.ProjectRebuild = nil, nil
	id, err := sess.Choose(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	status := func() map[string]any {
		v, err := serveStatus(sess)(context.Background(), id)
		if err != nil {
			t.Fatal(err)
		}
		return v.(map[string]any)
	}
	if st := status(); st["stale"] != false || st["summary"] == "" {
		t.Errorf("a current project map: %v", st)
	}
	os.WriteFile(filepath.Join(co, "README.md"), []byte("# Changed\n"), 0o644)
	sess.Forget()
	if st := status(); st["stale"] != true {
		t.Errorf("a changed file: %v", st)
	}
}

// An automatic refresh that can't start (here: its plugins are missing)
// leaves the error in the project's log and an attempt with a "start"
// failure in its state, so commands don't respawn it at once.
func TestBackgroundRefreshStartFailureIsRecorded(t *testing.T) {
	co, _ := cliProject(t)
	db := filepath.Join(t.TempDir(), "carto.db")
	cli(t, db, "project", "add", co, "--yes")
	var buf bytes.Buffer
	if err := run(context.Background(), []string{"refresh", "solo", "--background", "--plugins", filepath.Join(t.TempDir(), "missing"), "--db", db}, &buf); err == nil {
		t.Fatal("refresh with missing plugins succeeded")
	}
	sd := project.StateDir()
	st, err := project.LoadState(sd, "solo")
	if err != nil {
		t.Fatal(err)
	}
	if st.Attempt.IsZero() || st.Failed == nil || st.Failed.Step != "start" || st.Due(time.Now()) {
		t.Errorf("state %+v (failed %+v): want an attempt and a start failure", st, st.Failed)
	}
	if b, _ := os.ReadFile(project.LogPath(sd, "solo")); !strings.Contains(string(b), "the refresh could not start") {
		t.Errorf("log:\n%s", b)
	}
}

// A start failure recorded while another cycle holds the project's lock
// leaves that cycle's state and log alone (A-M5): its digest-bearing
// failure, and with it the six-hour hold, stay. Once the lock is free the
// failure is recorded; after the project is removed, nothing is.
func TestStartFailureWaitsForTheLock(t *testing.T) {
	co, _ := cliProject(t)
	db := filepath.Join(t.TempDir(), "carto.db")
	cli(t, db, "project", "add", co, "--yes")
	sd := project.StateDir()
	running := &project.State{Fetch: map[string]project.FetchResult{}, Attempt: time.Now().UTC(),
		Failed: &project.Failure{At: time.Now().UTC(), Digest: "d1", Step: "extract elixir", Message: "boom"}}
	if err := project.SaveState(sd, "solo", running); err != nil {
		t.Fatal(err)
	}
	os.WriteFile(project.LogPath(sd, "solo"), []byte("the running cycle's log\n"), 0o644)
	// The refresh child's store failed to open: that path reaches
	// startFailed before any running check.
	refresh := func() {
		t.Helper()
		if err := startFailed(sd, "solo", errors.New("store: unable to open")); err == nil {
			t.Fatal("startFailed lost its error")
		}
	}
	unlock, err := project.Lock(sd, "solo").Lock("solo")
	if err != nil {
		t.Fatal(err)
	}
	refresh()
	st, err := project.LoadState(sd, "solo")
	if err != nil {
		t.Fatal(err)
	}
	if st.Failed == nil || st.Failed.Step != "extract elixir" || st.Failed.Digest != "d1" {
		t.Errorf("while a cycle held the lock, the start failure replaced its state: failed %+v", st.Failed)
	}
	if b, _ := os.ReadFile(project.LogPath(sd, "solo")); string(b) != "the running cycle's log\n" {
		t.Errorf("while a cycle held the lock, its log became:\n%s", b)
	}
	unlock()
	refresh()
	if st, _ := project.LoadState(sd, "solo"); st.Failed == nil || st.Failed.Step != "start" {
		t.Errorf("with the lock free, failed %+v; want a start failure", st.Failed)
	}
	var buf bytes.Buffer
	if err := run(context.Background(), []string{"project", "remove", "solo", "--db", db}, &buf); err != nil {
		t.Fatal(err)
	}
	if err := startFailed(sd, "solo", errors.New("late")); err == nil {
		t.Error("startFailed lost its error")
	}
	if _, err := os.Stat(project.Dir(sd, "solo")); err == nil {
		t.Error("a start failure after remove recreated the project's state directory")
	}
}

// #33 (R2-n18): from schema 5 on, --db <data>/carto.db (the older schema's
// default file) is this schema's store: add, then refresh, builds into it
// instead of looping on "registered against another store".
func TestOldDefaultStoreNameMeansCurrentStore(t *testing.T) {
	co, _ := cliProject(t)
	data := t.TempDir()
	t.Setenv("CARTOGRAPHER_DATA", data)
	defer store.SetSchemaVersionForTest(5)()
	old := filepath.Join(data, "carto.db")
	cli(t, old, "project", "add", co, "--yes")
	var out bytes.Buffer
	if err := run(context.Background(), []string{"refresh", "solo", "--db", old}, &out); err != nil {
		t.Fatalf("refresh --db %s: %v\n%s", old, err, out.String())
	}
	if _, err := os.Stat(filepath.Join(data, "carto-v5.db")); err != nil {
		t.Errorf("no carto-v5.db store: %v", err)
	}
	if _, err := os.Stat(old); err == nil {
		t.Errorf("the old schema's file %s was created or opened", old)
	}
}

// R2-M2 (#42): --db :memory: stays the in-memory store, never a file.
func TestMemoryStoreStaysInMemory(t *testing.T) {
	t.Chdir(t.TempDir())
	var out bytes.Buffer
	run(context.Background(), []string{"snapshots", "--db", ":memory:"}, &out)
	if _, err := os.Stat(":memory:"); err == nil {
		t.Error("--db :memory: wrote a file named :memory:")
	}
}

// #69: replacing a registration describes the old one. A store is named
// as it was; a legacy registration with no store says so instead of
// leaving "store )".
func TestProjectAddReplaceNotice(t *testing.T) {
	co, _ := cliProject(t)
	db := filepath.Join(t.TempDir(), "carto.db")
	notice := func(out string) string {
		for _, l := range strings.Split(out, "\n") {
			if strings.HasPrefix(l, "project solo is already registered") {
				return l
			}
		}
		t.Fatalf("no replace notice:\n%s", out)
		return ""
	}
	cli(t, db, "project", "add", co, "--yes")
	want := "project solo is already registered (anchor acme/solo, store " + store.Resolve(db) + "); registering replaces it"
	if got := notice(cli(t, db, "project", "add", co, "--yes")); got != want {
		t.Errorf("replacing a registration with a store:\n got %s\nwant %s", got, want)
	}
	sd := project.StateDir()
	reg, err := project.Load(sd, "solo")
	if err != nil {
		t.Fatal(err)
	}
	reg.Store = "" // as recorded before stores were
	if err := project.Save(sd, reg); err != nil {
		t.Fatal(err)
	}
	want = "project solo is already registered (anchor acme/solo, no store recorded); registering replaces it"
	if got := notice(cli(t, db, "project", "add", co, "--yes")); got != want {
		t.Errorf("replacing a legacy registration:\n got %s\nwant %s", got, want)
	}
}

// #70: project list names a registration's store; a legacy registration
// with no store says so instead of a bare "store" line.
func TestProjectListStore(t *testing.T) {
	co, _ := cliProject(t)
	db := filepath.Join(t.TempDir(), "carto.db")
	cli(t, db, "project", "add", co, "--yes")
	lines := func() []string { return strings.Split(cli(t, db, "project", "list"), "\n") }
	has := func(ls []string, want string) bool {
		for _, l := range ls {
			if l == want {
				return true
			}
		}
		return false
	}
	named := "  store " + store.Resolve(db)
	if ls := lines(); !has(ls, named) || has(ls, "  no store recorded") {
		t.Errorf("listing a registration with a store: want the line %q\n%s", named, strings.Join(ls, "\n"))
	}
	sd := project.StateDir()
	reg, err := project.Load(sd, "solo")
	if err != nil {
		t.Fatal(err)
	}
	reg.Store = "" // as recorded before stores were
	if err := project.Save(sd, reg); err != nil {
		t.Fatal(err)
	}
	if ls := lines(); !has(ls, "  no store recorded") || has(ls, "  store ") {
		t.Errorf("listing a legacy registration: want the line %q and no bare %q\n%s", "  no store recorded", "  store ", strings.Join(ls, "\n"))
	}
}

// A previous --yes command must not grant execution rights to a changing GitHub list.
func TestTopicRegistrationConsent(t *testing.T) {
	co, up := cliProject(t)
	dir := filepath.Dir(up)
	db := filepath.Join(dir, "carto.db")
	cli(t, db, "project", "add", co, "--yes")
	gitIn(t, co, "remote", "set-url", "origin", "git@github.com:acme/project-solo.git")
	gitIn(t, dir, "config", "--file", os.Getenv("GIT_CONFIG_GLOBAL"), "--add", "url."+filepath.Join(dir, "solo.git")+".insteadOf", "https://github.com/acme/project-solo")
	if err := os.WriteFile(filepath.Join(up, project.SettingsFile), []byte("project='solo'\nmembership='github-topic'\n"), 0644); err != nil {
		t.Fatal(err)
	}
	gitIn(t, up, "commit", "-qam", "topic")
	gitIn(t, up, "push", "-q", filepath.Join(dir, "solo.git"), "HEAD:main")
	if err := os.WriteFile(filepath.Join(dir, "gh"), []byte(`#!/bin/sh
echo '[[{"id":1,"full_name":"acme/project-solo","topics":[]},{"id":2,"full_name":"other/worker","topics":["project-solo"]}]]'
`), 0755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", dir+":"+os.Getenv("PATH"))
	var buf bytes.Buffer
	if err := run(context.Background(), []string{"project", "add", co, "--db", db, "--yes"}, &buf); err == nil || !strings.Contains(err.Error(), "without --yes") {
		t.Fatalf("%v %s", err, buf.String())
	}
	if reg, err := project.Load(project.StateDir(), "solo"); err != nil || reg.Anchor != "acme/solo" {
		t.Fatalf("registration replaced: %v %v", reg, err)
	}
	stdin = strings.NewReader("y\n")
	defer func() { stdin = os.Stdin }()
	out := cli(t, db, "project", "add", co)
	if !strings.Contains(out, "GitHub topic project-solo") || !strings.Contains(out, "other/worker") || !strings.Contains(out, "execute code") {
		t.Fatal(out)
	}
	if reg, err := project.Load(project.StateDir(), "solo"); err != nil || len(reg.Members) != 1 || reg.Members[0].GitHubID != 2 {
		t.Fatalf("registration: %v %v", reg, err)
	}
}

// project add shows what changed in a topic project's members since you
// last approved them, before asking again.
func TestTopicMembershipChanges(t *testing.T) {
	co, up := cliProject(t)
	dir := filepath.Dir(up)
	db := filepath.Join(dir, "my maps", "carto.db") // a store path with a space
	gitIn(t, co, "remote", "set-url", "origin", "git@github.com:acme/project-solo.git")
	gitIn(t, dir, "config", "--file", os.Getenv("GIT_CONFIG_GLOBAL"), "--add", "url."+filepath.Join(dir, "solo.git")+".insteadOf", "https://github.com/acme/project-solo")
	if err := os.WriteFile(filepath.Join(up, project.SettingsFile), []byte("project='solo'\nmembership='github-topic'\n"), 0644); err != nil {
		t.Fatal(err)
	}
	gitIn(t, up, "commit", "-qam", "topic")
	gitIn(t, up, "push", "-q", filepath.Join(dir, "solo.git"), "HEAD:main")
	repos := filepath.Join(dir, "repos.json")
	list := func(rows string) {
		t.Helper()
		if err := os.WriteFile(repos, []byte(`[[{"id":1,"full_name":"acme/project-solo","topics":[]},`+rows+`]]`), 0644); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(filepath.Join(dir, "gh"), []byte("#!/bin/sh\ncat '"+repos+"'\n"), 0755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", dir+":"+os.Getenv("PATH"))
	defer func() { stdin = os.Stdin }()

	list(`{"id":2,"full_name":"other/worker","topics":["project-solo"]},{"id":5,"full_name":"other/gone","topics":["project-solo"]}`)
	stdin = strings.NewReader("y\n")
	cli(t, db, "project", "add", co)

	list(`{"id":3,"full_name":"acme/worker","topics":["project-solo"]},{"id":4,"full_name":"other/extra","topics":["project-solo"]}`)
	stdin = strings.NewReader("n\n")
	var buf bytes.Buffer
	if err := run(context.Background(), []string{"project", "add", co, "--db", db}, &buf); err == nil || !strings.Contains(err.Error(), "keeps the members you approved before") {
		t.Fatalf("declined review: %v", err)
	}
	out := buf.String()
	for _, want := range []string{
		"other/extra", "+ new (GitHub id 4), its code runs once you approve",
		"acme/worker", "~ replaces other/worker (GitHub id 2 -> 3, same name, different repository)",
		"other/gone", "- no longer tagged project-solo, leaves the map",
	} {
		if !strings.Contains(out, want) {
			t.Fatalf("missing %q:\n%s", want, out)
		}
	}
	if reg, err := project.Load(project.StateDir(), "solo"); err != nil || len(reg.Members) != 2 || reg.Members[0].GitHubID != 5 && reg.Members[1].GitHubID != 5 {
		t.Fatalf("a declined review changed the approved members: %v %v", reg, err)
	}
}
