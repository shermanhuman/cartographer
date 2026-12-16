package project

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/shermanhuman/cartographer/internal/fresh"
	"github.com/shermanhuman/cartographer/internal/rebuild"
	"github.com/shermanhuman/cartographer/internal/store"
	"github.com/shermanhuman/cartographer/internal/workspace"
)

// Runner runs a project's cycles: fetch every member, freeze the commits,
// and build and import when the inputs changed.
type Runner struct {
	StateDir string
	// Store is where maps are imported; DB is its file (for messages).
	Store *store.Store
	DB    string
	// PluginsDir holds the bundled plugins; PluginsDigest identifies them.
	PluginsDir, PluginsDigest string
	CacheDir                  string
	// Self is the cartographer executable (`extract scip`).
	Self string
	// Version is the cartographer version (inputs digest).
	Version string
	Mise    *Mise
	// Checkouts and Roots locate members (see Locator).
	Checkouts map[string]string
	Roots     []string
	// Now is the clock (default time.Now).
	Now      func() time.Time
	SchemaDB workspace.SchemaDB
	// BuildTimeout bounds the build after the fetches (default
	// rebuild.Timeout).
	BuildTimeout time.Duration
	// Log receives progress lines.
	Log io.Writer
}

func (r *Runner) now() time.Time {
	if r.Now != nil {
		return r.Now()
	}
	return time.Now()
}

func (r *Runner) logf(format string, a ...any) {
	if r.Log != nil {
		fmt.Fprintf(r.Log, format+"\n", a...)
	}
}

// Result is what one cycle did.
type Result struct {
	Imported bool
	Snapshot string
	// Skipped says why nothing was built ("" when something was).
	Skipped string
}

// Cycle runs one cycle of project name under its lock (rebuild.ErrRunning
// when another holds it). force is `cartographer refresh`: it runs whatever
// the cadence and retries a failed digest. A cycle that stops before
// importing records why in the state (Failure) and returns it.
func (r *Runner) Cycle(ctx context.Context, name string, force bool) (Result, error) {
	var res Result
	err := Lock(r.StateDir, name).Hold(name, func() error {
		var err error
		res, err = r.cycle(ctx, name, force)
		return err
	})
	return res, err
}

// fail records a failure and returns it. A cycle stopped by its caller
// (the session ended, Ctrl-C) is not a failure: nothing is recorded, so its
// inputs aren't held and the next cycle after the cadence tries them.
func (r *Runner) fail(ctx context.Context, name string, st *State, digest string, err error) error {
	if ctx.Err() != nil {
		return err
	}
	f := &Failure{At: r.now().UTC(), Digest: digest, Step: "build", Message: err.Error(), Log: LogPath(r.StateDir, name)}
	var se *StepError
	if errors.As(err, &se) {
		f.Repo, f.Commit, f.Step, f.Message = se.Repo, se.Commit, se.Step, se.Err.Error()
	}
	var ad *Advised
	if errors.As(err, &ad) {
		f.Advice = ad.Advice
	}
	st.Failed = f
	if serr := SaveState(r.StateDir, name, st); serr != nil {
		return errors.Join(err, serr)
	}
	return err
}

// prune removes old maps after an import (tests replace it).
var prune = func(ctx context.Context, s *store.Store) error { return s.Prune(ctx, store.DefaultKeep) }

// hookLocked runs at the start of every cycle, under the lock (tests).
var hookLocked = func() {}

// Advised is an error that ends in the command recovering from it. The
// header keeps Advice whole when it shortens the message.
type Advised struct{ Problem, Advice string }

func (e *Advised) Error() string { return e.Problem + ": " + e.Advice }

// ErrWrongStore is a main cycle asked to build into a store other than the
// one its project was registered with.
// Target is what `project add` takes to register it again (addTarget).
type ErrWrongStore struct{ Project, Target, Store, DB string }

func (e *ErrWrongStore) Error() string {
	if e.Store == "" {
		return fmt.Sprintf("project %s records no store: run cartographer project add %s --db %s", e.Project, shellQuote(e.Target), shellQuote(e.DB))
	}
	return fmt.Sprintf("project %s builds its maps into %s (recorded by project add), not %s: pass --db %s, or run `cartographer project add %s --db %s --move` to move it", e.Project, e.Store, e.DB, shellQuote(e.Store), shellQuote(e.Target), shellQuote(e.DB))
}

// addTarget is what `project add` takes to register reg again, in order:
// checkout dir when its own identity (origin first, as project add reads
// it) is one of reg's repos, else the anchor's recorded checkout when it
// still identifies as the anchor, else the anchor's owner/name. A fork
// clone's origin names the fork, which project add would take for the
// anchor. project add owner/name looks only in [checkouts] and the roots,
// so a project registered from outside them needs a checkout path.
func addTarget(ctx context.Context, reg *Registration, dir string) string {
	if dir != "" {
		if slug := Identify(ctx, dir); slug != "" {
			if _, ok := reg.Member(slug); ok || strings.EqualFold(slug, reg.Anchor) {
				return dir
			}
		}
	}
	if m, ok := reg.Member(reg.Anchor); ok && m.Path != "" && strings.EqualFold(Identify(ctx, m.Path), reg.Anchor) {
		return m.Path
	}
	return reg.Anchor
}

func (r *Runner) cycle(ctx context.Context, name string, force bool) (Result, error) {
	hookLocked()
	// Main maps go only into the store the project was registered with,
	// and a project removed meanwhile gets no new state.
	if reg, err := Load(r.StateDir, name); errors.Is(err, os.ErrNotExist) {
		return Result{}, fmt.Errorf("project %s is not registered", name)
	} else if err == nil && !reg.InStore(r.DB) {
		return Result{}, &ErrWrongStore{Project: name, Target: addTarget(ctx, reg, reg.Entry), Store: reg.Store, DB: r.DB}
	}
	now := r.now().UTC()
	st, err := LoadState(r.StateDir, name)
	if err != nil {
		return Result{}, err
	}
	if !force && !st.Due(now) {
		return Result{Skipped: "fetched " + now.Sub(st.Attempt).Round(time.Second).String() + " ago"}, nil
	}
	st.Attempt = now
	if err := SaveState(r.StateDir, name, st); err != nil {
		return Result{}, err
	}
	reg, err := Load(r.StateDir, name)
	if err != nil {
		return Result{}, r.fail(ctx, name, st, "", err)
	}
	env, err := gitEnv(r.StateDir)
	if err != nil {
		return Result{}, r.fail(ctx, name, st, "", err)
	}
	inputs, err := r.fetchAll(ctx, reg, st, env)
	if serr := SaveState(r.StateDir, name, st); serr != nil && err == nil {
		err = serr
	}
	if err != nil {
		return Result{}, r.fail(ctx, name, st, "", err)
	}
	// settled answers a cycle with nothing to build: its inputs are mapped
	// already, or failed within FailedRetry.
	settled := func(digest string) (Result, bool, error) {
		if have, ok, err := r.Store.Newest(ctx, name, "main"); err != nil {
			return Result{}, true, err
		} else if ok && have.InputsDigest == digest {
			st.Imported = digest
			st.Failed = nil
			return Result{Skipped: "unchanged"}, true, SaveState(r.StateDir, name, st)
		}
		if !force && st.held(digest, now) {
			return Result{Skipped: "these inputs failed " + now.Sub(st.Failed.At).Round(time.Minute).String() + " ago"}, true, nil
		}
		return Result{}, false, nil
	}
	digest := r.digest(ctx, inputs)
	if res, done, err := settled(digest); done {
		return res, err
	}
	// Only now, past the hold, are missing tools installed: a failed
	// install is the failure of these inputs, retried after FailedRetry
	// like any other. Installing can resolve a prefix pin, so the digest
	// is taken again.
	r.installTools(ctx, inputs)
	if d := r.digest(ctx, inputs); d != digest {
		digest = d
		if res, done, err := settled(digest); done {
			return res, err
		}
	}
	snap, err := r.buildImport(ctx, name, "main", inputs, digest, now)
	if err != nil {
		return Result{}, r.fail(ctx, name, st, digest, err)
	}
	st.Imported, st.ImportedAt, st.Failed = digest, now, nil
	return Result{Imported: true, Snapshot: snap}, SaveState(r.StateDir, name, st)
}

func (r *Runner) buildImport(ctx context.Context, name, source string, inputs []Input, digest string, now time.Time) (string, error) {
	timeout := r.BuildTimeout
	if timeout == 0 {
		timeout = rebuild.Timeout
	}
	bctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	var scratch string
	var err error
	if source == "head" {
		// No lock: a one-off build beside any main cycle's scratch. A
		// crashed one's leftovers, older than any build can run, go first.
		headDir := filepath.Join(r.StateDir, "head")
		sweepHead(headDir, timeout+time.Hour, r.now())
		if err = os.MkdirAll(headDir, 0o755); err == nil {
			scratch, err = os.MkdirTemp(headDir, "build-")
		}
	} else {
		scratch, err = Lock(r.StateDir, name).Scratch(name)
	}
	if err != nil {
		return "", err
	}
	defer os.RemoveAll(scratch)
	work := filepath.Join(scratch, "work")
	if err := os.MkdirAll(work, 0o755); err != nil {
		return "", err
	}
	self := r.Self
	if self == "" {
		if self, err = os.Executable(); err != nil {
			return "", err
		}
	}
	out := filepath.Join(scratch, "snapshot")
	m, err := Build(bctx, BuildOptions{
		Name: name, Source: source, Inputs: inputs, Out: out, Work: work,
		PluginsDir: r.PluginsDir, PluginsDigest: r.PluginsDigest, CacheDir: r.CacheDir,
		Self: self, Mise: r.Mise, SchemaDB: r.SchemaDB, Digest: digest, Version: r.Version, Now: now, Log: r.Log,
	})
	if err != nil {
		if errors.Is(bctx.Err(), context.DeadlineExceeded) && ctx.Err() == nil {
			err = fmt.Errorf("%w (the build stopped after its %s limit)", err, timeout)
		}
		return "", err
	}
	if _, err := r.Store.Import(ctx, out); err != nil {
		return "", &StepError{Step: "import", Err: err}
	}
	// The map is in: a failed prune only leaves old maps behind, so it is
	// logged, not reported as a failed build.
	if err := prune(ctx, r.Store); err != nil {
		r.logf("pruning old maps failed (the new map is imported): %v", err)
	}
	r.logf("imported %s", m.ID)
	return m.ID, nil
}

// sweepHead removes head/build-* scratch directories not touched for age
// (a --head build that crashed or was killed never removed its own).
func sweepHead(dir string, age time.Duration, now time.Time) {
	entries, _ := os.ReadDir(dir)
	for _, e := range entries {
		if !e.IsDir() || !strings.HasPrefix(e.Name(), "build-") {
			continue
		}
		if fi, err := e.Info(); err == nil && now.Sub(fi.ModTime()) > age {
			os.RemoveAll(filepath.Join(dir, e.Name()))
		}
	}
}

// digest is the inputs digest: each member's frozen commit (which fixes its
// settings and pins), the tools named, the plugins and the version, and for
// an Elixir member the Hex packages its locks pin that the cache holds
// (hexdeps.go).
func (r *Runner) digest(ctx context.Context, inputs []Input) string {
	h := sha256.New()
	fmt.Fprintf(h, "cartographer-inputs v1\nversion=%s\nplugins=%s\n", r.Version, r.PluginsDigest)
	sorted := append([]Input(nil), inputs...)
	sort.Slice(sorted, func(i, j int) bool { return sorted[i].Name() < sorted[j].Name() })
	for _, in := range sorted {
		fmt.Fprintf(h, "repo %s %s %s\n", in.Name(), strings.ToLower(in.Repo), in.Commit)
		if in.GitHubID != 0 {
			fmt.Fprintf(h, "  topic member %d\n", in.GitHubID)
		}
		for _, t := range toolsOf(in) {
			fmt.Fprintf(h, "  tool %s\n", t.Spec())
		}
		for _, s := range in.skipped() {
			fmt.Fprintf(h, "  skip %s\n", s)
		}
		hexDigestLines(ctx, h, in)
	}
	return hex.EncodeToString(h.Sum(nil))
}

// toolsOf lists the tools a member's extractors (and schema step) name;
// a step that can't run (StepPins.Err) names none: the build skips it.
func toolsOf(in Input) []Tool {
	var out []Tool
	for _, s := range in.Settings.Extract {
		ts, _ := in.stepTools(s)
		out = append(out, ts...)
	}
	if in.Settings.Schema != nil {
		ts, _ := in.stepTools("schema")
		out = append(out, ts...)
	}
	return out
}

// locate returns the member's recorded checkout if it is still there, else
// looks for it again (row 6).
func (r *Runner) locate(ctx context.Context, reg *Registration, slug string) string {
	if m, ok := reg.Member(slug); ok && m.Path != "" && isCheckout(m.Path) && Identify(ctx, m.Path) != "" && strings.EqualFold(Identify(ctx, m.Path), slug) {
		return m.Path
	}
	l := &Locator{Checkouts: r.Checkouts, Near: reg.Entry, Roots: r.Roots}
	if reg.Membership == topicMembership {
		if strings.EqualFold(slug, reg.Anchor) && strings.EqualFold(Identify(ctx, reg.Entry), slug) {
			return reg.Entry
		}
		l.Roots = append([]string{reg.Entry}, r.Roots...)
	}
	return l.Find(ctx, slug)
}

// fetchAll fetches the anchor, reads the member list from its frozen
// commit, fetches the members in parallel within FetchBudget, and returns
// every member's input. Results go into st; the registration is updated
// with the list as read and the paths found.
func (r *Runner) fetchAll(ctx context.Context, reg *Registration, st *State, env []string) ([]Input, error) {
	fctx, cancel := context.WithTimeout(ctx, FetchBudget)
	defer cancel()
	var mu sync.Mutex
	fetchOne := func(m Member) (string, error) {
		branch := m.Branch
		var ferr error
		commit := ""
		if branch == "" {
			if branch, ferr = DefaultBranch(fctx, env, m.Path, m.URL()); ferr != nil {
				mu.Lock()
				branch = st.Fetch[m.Name()].Branch // the one fetched before, if any
				mu.Unlock()
			}
		}
		if ferr == nil {
			commit, ferr = Fetch(fctx, env, m.Path, m.Repo, branch)
		}
		res := FetchResult{At: r.now().UTC(), Branch: branch}
		mu.Lock()
		prev := st.Fetch[m.Name()]
		mu.Unlock()
		res.LastOK = prev.LastOK
		if ferr != nil {
			res.Error = ferr.Error()
			if branch != "" {
				commit, _ = Fetched(ctx, m.Path, branch)
			}
		} else {
			res.LastOK = res.At
		}
		res.Commit = commit
		mu.Lock()
		st.Fetch[m.Name()] = res
		mu.Unlock()
		if commit == "" {
			if ferr == nil {
				ferr = errors.New("no fetched commit")
			}
			return "", &StepError{m.Repo, "", "fetch", fmt.Errorf("never fetched successfully: %v", ferr)}
		}
		if ferr != nil {
			r.logf("%s: fetch failed, using the last fetched commit %s: %v", m.Name(), short(commit), ferr)
		} else {
			r.logf("%s: fetched %s @ %s", m.Name(), branch, short(commit))
		}
		return commit, nil
	}

	// The frozen settings select a member list or GitHub topic discovery.
	anchor, _ := reg.Member(reg.Anchor)
	anchor.Repo = reg.Anchor
	if anchor.Path = r.locate(ctx, reg, reg.Anchor); anchor.Path == "" {
		return nil, &StepError{reg.Anchor, "", "checkout", &Advised{"no checkout (nothing is cloned)", CloneCommand(reg.Anchor, r.Roots)}}
	}
	ac, err := fetchOne(anchor)
	if err != nil {
		return nil, err
	}
	as, err := readSettings(ctx, anchor.Path, ac, reg.Anchor)
	if err != nil {
		return nil, err
	}
	if as.Project != reg.Name {
		return nil, &StepError{reg.Anchor, ac, "settings", &Advised{
			fmt.Sprintf("%s names project %q, but it is registered as %q", SettingsFile, as.Project, reg.Name),
			fmt.Sprintf("run cartographer project remove %s && cartographer project add %s --db %s", shellQuote(reg.Name), shellQuote(addTarget(ctx, reg, anchor.Path)), shellQuote(r.DB)),
		}}
	}
	if as.Anchor != "" {
		return nil, &StepError{reg.Anchor, ac, "settings", fmt.Errorf("the anchor's %s names another anchor, %s", SettingsFile, as.Anchor)}
	}
	review := reviewCommand(anchor.Path, r.DB)
	if reg.Membership != as.Membership {
		return nil, &StepError{reg.Anchor, ac, "settings", &Advised{"membership source changed", review}}
	}
	list := as.MemberList(reg.Anchor)
	var members, kept []Member
	if reg.Membership == topicMembership {
		found, err := topicMembers(fctx, reg.Name, reg.Anchor)
		if err != nil {
			return nil, &StepError{reg.Anchor, ac, "membership", err}
		}
		ms := make([]Member, len(found))
		for i, spec := range found {
			ms[i] = Member{Repo: spec.Repo, GitHubID: spec.githubID}
		}
		// Only approved GitHub ids are built. A replaced member keeps its
		// approved record, so it reads as replaced until project add.
		c := DiffMembers(reg.Members, ms)
		if len(c.Removed) > 0 {
			st.Left, st.LeftAt = c.Removed, r.now().UTC()
			r.logf("left the project (no longer tagged): %s", strings.Join(c.Removed, ", "))
		}
		st.Awaiting = nil
		if c.Pending() {
			st.Awaiting = &MembershipChange{Added: c.Added, Replaced: c.Replaced}
			r.logf("awaiting review: %s; %s", strings.Join(AwaitingReview(nil, st.Awaiting), ", "), review)
		}
		if len(c.Approved) == 0 {
			return nil, &StepError{reg.Anchor, ac, "membership", &Advised{"no approved member is still tagged project-" + reg.Name, review}}
		}
		members, kept = c.Approved, c.Kept
		reg.Entry = anchor.Path
	} else {
		for _, spec := range list {
			members = append(members, Member{Repo: spec.Repo, Branch: spec.Branch})
		}
	}
	var missing []string
	for i := range members {
		prev := members[i].Path // a topic member's approved checkout
		if strings.EqualFold(members[i].Repo, reg.Anchor) {
			members[i].Path = anchor.Path
		} else if members[i].Path = r.locate(ctx, reg, members[i].Repo); members[i].Path == "" {
			// A renamed repository's checkout still names the old remote.
			if prev != "" && isCheckout(prev) {
				members[i].Path = prev
			} else {
				missing = append(missing, members[i].Repo)
			}
		}
	}
	reg.Members = members
	if kept != nil {
		reg.Members = append(members, kept[len(members):]...)
	}
	if err := Save(r.StateDir, reg); err != nil {
		return nil, err
	}
	if len(missing) > 0 {
		roots := r.Roots
		if reg.Membership == topicMembership {
			roots = append([]string{reg.Entry}, r.Roots...) // beside the project folder first, as project add looks
		}
		var cmds []string
		for _, m := range missing {
			cmds = append(cmds, CloneCommand(m, roots))
		}
		return nil, &StepError{missing[0], "", "checkout", &Advised{"no checkout for " + strings.Join(missing, ", ") + " (nothing is cloned)", strings.Join(cmds, "; ")}}
	}

	inputs := make([]Input, len(members))
	errs := make([]error, len(members))
	var wg sync.WaitGroup
	for i, m := range members {
		if strings.EqualFold(m.Repo, reg.Anchor) {
			inputs[i] = Input{Member: m, Commit: ac}
			continue
		}
		wg.Add(1)
		go func() {
			defer wg.Done()
			c, err := fetchOne(m)
			inputs[i], errs[i] = Input{Member: m, Commit: c}, err
		}()
	}
	wg.Wait()
	if err := errors.Join(errs...); err != nil {
		for _, e := range errs {
			if e != nil {
				return nil, e
			}
		}
	}
	// Settings and pins, from each frozen commit.
	for i := range inputs {
		in := &inputs[i]
		s := as
		if !strings.EqualFold(in.Repo, reg.Anchor) {
			if s, err = readSettings(ctx, in.Path, in.Commit, in.Repo); err != nil {
				return nil, err
			}
		}
		if reg.Membership == topicMembership {
			// A member can also belong to an older anchor project. Its project
			// settings must never control this project's membership or grouping.
			if s.Membership != "" {
				return nil, &StepError{in.Repo, in.Commit, "settings", errors.New("a project repository cannot be a member")}
			}
			s.ContextsDepth = 0
		} else if err := checkMember(s, in.Repo, in.Commit, reg.Name, reg.Anchor); err != nil {
			return nil, err
		}
		in.Settings = s
		pins, err := ReadStepPins(func(p string) ([]byte, error) { return ReadAt(ctx, in.Path, in.Commit, p) }, s)
		if err != nil {
			return nil, &StepError{in.Repo, in.Commit, "tools", err}
		}
		in.Pins = pins
		r.resolvePins(ctx, in)
	}
	// The anchor goes first (its contexts_depth applies).
	sort.SliceStable(inputs, func(i, j int) bool {
		return strings.EqualFold(inputs[i].Repo, reg.Anchor) && !strings.EqualFold(inputs[j].Repo, reg.Anchor)
	})
	return inputs, nil
}

// resolvePins replaces each repo pin a member's steps use with the
// concrete version mise runs for it, so the inputs digest and the manifest
// name what actually ran. It installs nothing (installTools does): a tool
// mise doesn't have keeps its pin as written, as does one that can't be
// resolved (the build then fails at its tools step and says why).
func (r *Runner) resolvePins(ctx context.Context, in *Input) {
	if r.Mise == nil {
		return
	}
	var pinned []Tool
	for _, sp := range in.Pins {
		for l, v := range sp.Pins {
			if t := (Tool{Name: l, Version: v}); !slices.Contains(pinned, t) {
				pinned = append(pinned, t)
			}
		}
	}
	if len(pinned) == 0 {
		return
	}
	sort.Slice(pinned, func(i, j int) bool { return pinned[i].Spec() < pinned[j].Spec() })
	res, err := r.Mise.ResolveInstalled(ctx, pinned)
	if err != nil {
		r.logf("%s: tools: %v", in.Name(), err)
		return
	}
	got := map[Tool]string{}
	for i, t := range res {
		got[pinned[i]] = t.Version
	}
	for _, sp := range in.Pins {
		for l, v := range sp.Pins {
			sp.Pins[l] = got[Tool{Name: l, Version: v}]
		}
	}
}

// installTools installs every tool the inputs' builds run that mise
// doesn't have yet, then resolves their pins. It runs before the build,
// so the installs aren't inside the build's limit (BuildTimeout); each has
// its own (Mise.InstallTimeout). A failed install is logged
// and kept with its input: the build's tools step fails on it and says
// why, without running the installer again.
func (r *Runner) installTools(ctx context.Context, inputs []Input) {
	if r.Mise == nil {
		return
	}
	for i := range inputs {
		in := &inputs[i]
		if err := r.Mise.Install(ctx, toolsOf(*in)); err != nil {
			r.logf("%s: tools: %v", in.Name(), err)
			in.toolsErr = err
		}
		r.resolvePins(ctx, in)
	}
}

// checkMember fails closed on a member that doesn't line up with the
// project it is listed in.
func checkMember(s *Settings, slug, commit, project, anchor string) error {
	if s.Project != project {
		return &StepError{slug, commit, "settings", fmt.Errorf("%s names project %q, not %q", SettingsFile, s.Project, project)}
	}
	want := anchor
	if strings.EqualFold(slug, anchor) {
		want = ""
	}
	if !strings.EqualFold(s.Anchor, want) {
		got := s.Anchor
		if got == "" {
			got = "itself"
		}
		return &StepError{slug, commit, "settings", fmt.Errorf("%s names anchor %s, not %s", SettingsFile, got, anchor)}
	}
	return nil
}

// readSettings reads and parses a member's repo.toml at commit.
func readSettings(ctx context.Context, dir, commit, slug string) (*Settings, error) {
	b, err := ReadAt(ctx, dir, commit, SettingsFile)
	if errors.Is(err, ErrNoFile) {
		return nil, &StepError{slug, commit, "settings", fmt.Errorf("no %s on its fetched branch: run `cartographer project init %s` to write a starter one, then commit it to the branch", SettingsFile, dir)}
	}
	if err != nil {
		return nil, &StepError{slug, commit, "settings", err}
	}
	s, err := ParseSettings(b, slug)
	if err != nil {
		return nil, &StepError{slug, commit, "settings", fmt.Errorf("%s: %w", SettingsFile, err)}
	}
	return s, nil
}

// readWorkingSettings reads a member's repo.toml from its working copy.
func readWorkingSettings(dir, slug string) (*Settings, error) {
	b, err := os.ReadFile(filepath.Join(dir, filepath.FromSlash(SettingsFile)))
	if errors.Is(err, os.ErrNotExist) {
		return nil, &StepError{slug, "", "settings", fmt.Errorf("no %s in %s: run `cartographer project init %s` to write a starter one", SettingsFile, dir, dir)}
	}
	if err != nil {
		return nil, &StepError{slug, "", "settings", err}
	}
	s, err := ParseSettings(b, slug)
	if err != nil {
		return nil, &StepError{slug, "", "settings", fmt.Errorf("%s: %w", SettingsFile, err)}
	}
	return s, nil
}

// Head builds the working copies of the project that from (a member
// checkout) belongs to, as they are, settings included, and imports the
// result with source "head" ("your checkouts"). It needs no registration
// and keeps no state.
func (r *Runner) Head(ctx context.Context, from string) (Result, error) {
	root := fresh.Root(ctx, from)
	if root == "" {
		return Result{}, fmt.Errorf("%s is not in a git checkout", from)
	}
	slug := Identify(ctx, root)
	if slug == "" {
		return Result{}, fmt.Errorf("%s has no GitHub remote", root)
	}
	s, err := readWorkingSettings(root, slug)
	if err != nil {
		return Result{}, err
	}
	anchor, aroot, as := slug, root, s
	l := &Locator{Checkouts: r.Checkouts, Near: root, Roots: r.Roots, PreferNear: true}
	if s.Anchor != "" {
		anchor = s.Anchor
		if aroot = l.Find(ctx, anchor); aroot == "" {
			return Result{}, &StepError{anchor, "", "checkout", fmt.Errorf("no checkout: %s", CloneCommand(anchor, r.Roots))}
		}
		if as, err = readWorkingSettings(aroot, anchor); err != nil {
			return Result{}, err
		}
	}
	if as.Membership == topicMembership {
		return Result{}, errors.New("topic discovery requires project add and refresh without --head")
	}
	inList := false
	for _, spec := range as.MemberList(anchor) {
		inList = inList || strings.EqualFold(spec.Repo, slug)
	}
	if !inList {
		return Result{}, fmt.Errorf("%s isn't in %s's member list (members in its %s), so --from it builds nothing of its own", slug, anchor, SettingsFile)
	}
	var inputs []Input
	for _, spec := range as.MemberList(anchor) {
		m := Member{Repo: spec.Repo, Branch: spec.Branch}
		switch {
		case strings.EqualFold(spec.Repo, anchor):
			m.Path = aroot
		case strings.EqualFold(spec.Repo, slug):
			m.Path = root
		default:
			if m.Path = l.Find(ctx, spec.Repo); m.Path == "" {
				return Result{}, &StepError{spec.Repo, "", "checkout", fmt.Errorf("no checkout: %s", CloneCommand(spec.Repo, r.Roots))}
			}
		}
		r.logf("%s: working copy %s", spec.Repo, m.Path)
		ms := as
		if !strings.EqualFold(spec.Repo, anchor) {
			if ms, err = readWorkingSettings(m.Path, spec.Repo); err != nil {
				return Result{}, err
			}
		}
		if err := checkMember(ms, spec.Repo, "", as.Project, anchor); err != nil {
			return Result{}, err
		}
		pins, err := ReadStepPins(func(p string) ([]byte, error) {
			b, err := os.ReadFile(filepath.Join(m.Path, filepath.FromSlash(p)))
			if errors.Is(err, os.ErrNotExist) {
				return nil, ErrNoFile
			}
			return b, err
		}, ms)
		if err != nil {
			return Result{}, &StepError{spec.Repo, "", "tools", err}
		}
		inputs = append(inputs, Input{Member: m, Commit: fresh.Head(ctx, m.Path), Head: true, Settings: ms, Pins: pins})
	}
	r.installTools(ctx, inputs)
	sort.SliceStable(inputs, func(i, j int) bool {
		return strings.EqualFold(inputs[i].Repo, anchor) && !strings.EqualFold(inputs[j].Repo, anchor)
	})
	snap, err := r.buildImport(ctx, as.Project, "head", inputs, "", r.now().UTC())
	if err != nil {
		return Result{}, err
	}
	return Result{Imported: true, Snapshot: snap}, nil
}

// shellQuote quotes s for a POSIX shell when it holds anything but plain
// path characters, so advice with a path can be pasted as is.
func shellQuote(s string) string {
	if s == "" {
		return "''"
	}
	for _, r := range s {
		if !(r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' || strings.ContainsRune("/._-+:@", r)) {
			return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'"
		}
	}
	return s
}
