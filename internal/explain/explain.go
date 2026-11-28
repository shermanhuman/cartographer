// Package explain is the store side of `cartographer explain`: it lists
// what has no explanation or a stale one (Todo), checks and stamps the
// explanations an agent writes and puts them in a repo worktree (Add), and
// lists what exists (List). Explanations are generated annotations kept in
// each repo's .cartographer/annotations/generated/, one item per file; the
// map reads them at its next build (see docs/facts-format.md).
package explain

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"sort"
	"strings"

	"github.com/shermanhuman/cartographer/internal/bundle"
	"github.com/shermanhuman/cartographer/internal/fresh"
	"github.com/shermanhuman/cartographer/internal/project"
	"github.com/shermanhuman/cartographer/internal/query"
	"github.com/shermanhuman/cartographer/internal/store"
)

// By is the generated.by every explanation add stores carries.
const By = "cartographer:explain"

// Kinds an agent writes. A tour is stored as a journey with draft set.
const (
	KindSummary  = "summary"
	KindArea     = "area"
	KindTour     = "tour"
	KindDomain   = "domain"
	KindOverview = "overview"
	kindJourney  = "journey"
)

// GeneratedPath is a repo's generated explanations folder.
var GeneratedPath = project.AnnotationsDir + "/" + bundle.GeneratedDir

// Worktree is a checkout (usually a git worktree on an explain/* branch)
// of one of the map's repos.
type Worktree struct {
	Dir  string
	Repo string // the repo's name in the map
}

// Identify finds which of the map's repos dir is a checkout of, from its
// GitHub remote (origin first); repo, when set, names it instead.
func Identify(ctx context.Context, q *query.Q, dir, repo string) (Worktree, error) {
	abs, err := filepath.Abs(dir)
	if err != nil {
		return Worktree{}, err
	}
	if fi, err := os.Stat(abs); err != nil || !fi.IsDir() {
		return Worktree{}, fmt.Errorf("%s is not a directory", dir)
	}
	abs = gitTop(ctx, abs)
	repos, err := q.S.Repos(ctx, q.Snapshot)
	if err != nil {
		return Worktree{}, err
	}
	if repo != "" {
		for _, r := range repos {
			if r.Name == repo {
				return Worktree{abs, repo}, nil
			}
		}
		return Worktree{}, fmt.Errorf("the map has no repo %q", repo)
	}
	slug := project.Identify(ctx, abs)
	if slug == "" {
		return Worktree{}, fmt.Errorf("%s has no GitHub remote; name its repo with --repo", dir)
	}
	if name := byURL(repos, slug); name != "" {
		return Worktree{abs, name}, nil
	}
	for _, r := range repos {
		if strings.EqualFold(r.Name, project.RepoName(slug)) {
			return Worktree{abs, r.Name}, nil
		}
	}
	return Worktree{}, fmt.Errorf("%s (%s) is not one of the map's repos", dir, slug)
}

// Skip is a worktree explanation file that doesn't parse, left out (as
// the build leaves it out) and reported.
type Skip struct {
	File   string `json:"file"`
	Reason string `json:"reason"`
}

// IdentifyByURL is Identify matching only a repo whose URL is dir's
// GitHub remote (no name fallback), for choosing among several maps.
func IdentifyByURL(ctx context.Context, q *query.Q, dir string) (Worktree, bool) {
	abs, err := filepath.Abs(dir)
	if err != nil {
		return Worktree{}, false
	}
	abs = gitTop(ctx, abs)
	repos, err := q.S.Repos(ctx, q.Snapshot)
	if err != nil {
		return Worktree{}, false
	}
	if slug := project.Identify(ctx, abs); slug != "" {
		if name := byURL(repos, slug); name != "" {
			return Worktree{abs, name}, true
		}
	}
	return Worktree{}, false
}

func byURL(repos []store.RepoInfo, slug string) string {
	for _, r := range repos {
		if fresh.NormalizeURL(r.URL) == "github.com/"+strings.ToLower(slug) {
			return r.Name
		}
	}
	return ""
}

// ReadWorktree reads the generated explanations in a worktree; a file that
// doesn't parse is skipped, as the build skips it, and returned as a Skip.
func ReadWorktree(w Worktree) ([]bundle.Annotation, []Skip, error) {
	files, err := filepath.Glob(filepath.Join(w.Dir, filepath.FromSlash(GeneratedPath), "*.json"))
	if err != nil {
		return nil, nil, err
	}
	sort.Strings(files)
	var out []bundle.Annotation
	var skips []Skip
	for _, f := range files {
		raw, err := os.ReadFile(f)
		if err != nil {
			return nil, nil, err
		}
		a, err := bundle.ParseGenerated(raw)
		if err != nil {
			skips = append(skips, Skip{f, err.Error()})
			continue
		}
		out = append(out, a)
	}
	return out, skips, nil
}

// ID is the id an explanation of kind about gets, so a refresh of the
// same subject overwrites its file: an area or domain is named by its own
// id, a summary "summary:<about>", a tour "tour:<about>". The project's
// overview is OverviewID.
func ID(kind, about string) string {
	switch kind {
	case KindArea, KindDomain:
		return about
	case KindTour, kindJourney:
		return "tour:" + about
	}

	return kind + ":" + about
}

// OverviewID is the id of a project's overview, kept in its anchor repo.
func OverviewID(anchor string) string { return store.OverviewPrefix + anchor }

var unsafeChars = regexp.MustCompile(`[^A-Za-z0-9._-]+`)

// FileName is the file an explanation with id is kept in: the id with
// unsafe characters replaced, plus a short hash of the id when any were
// (so two ids never share a file).
func FileName(id string) string {
	safe := unsafeChars.ReplaceAllString(id, "_")
	if len(safe) > 100 {
		safe = safe[:100]
	}
	if safe != id {
		sum := sha256.Sum256([]byte(id))
		safe += "-" + hex.EncodeToString(sum[:4])
	}
	return safe + ".json"
}

// state is what exists: the snapshot's explanations, with the folder of
// each worktree replacing the snapshot's for that repo (the worktree is the
// proposed state: a file deleted there is gone, one added there counts).
type state struct {
	q      *query.Q
	items  map[string]bundle.Annotation // id -> item
	where  map[string]string            // id -> "snapshot" or a worktree dir
	skips  []Skip
	prints *store.Prints
}

func load(ctx context.Context, q *query.Q, worktrees []Worktree) (*state, error) {
	st := &state{q: q, items: map[string]bundle.Annotation{}, where: map[string]string{}}
	snap, err := q.Explanations(ctx)
	if err != nil {
		return nil, err
	}
	replaced := map[string]bool{}
	for _, w := range worktrees {
		replaced[w.Repo] = true
	}
	for _, e := range snap {
		if replaced[store.RepoOfID(e.ID)] {
			continue
		}
		st.items[e.ID] = e.Annotation
		st.where[e.ID] = "snapshot"
	}
	for _, w := range worktrees {
		anns, skips, err := ReadWorktree(w)
		if err != nil {
			return nil, err
		}
		st.skips = append(st.skips, skips...)
		for _, a := range anns {
			st.items[a.ID] = a
			st.where[a.ID] = w.Dir
		}
	}
	st.reprint()
	return st, nil
}

func (st *state) list() []bundle.Annotation {
	out := make([]bundle.Annotation, 0, len(st.items))
	for _, a := range st.items {
		out = append(out, a)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].ID < out[j].ID })
	return out
}

func (st *state) reprint() {
	st.prints = &store.Prints{Q: st.q.S.DB, Snapshot: st.q.Snapshot, Areas: store.AreasOf(st.list())}
}

// status is an item's freshness against the snapshot.
func (st *state) status(ctx context.Context, a bundle.Annotation) (store.StepStatus, error) {
	return store.GeneratedStatus(ctx, st.prints, a)
}

// Row is one explanation for `explain list`.
type Row struct {
	ID      string   `json:"id"`
	Kind    string   `json:"kind"`
	About   string   `json:"about"`
	Title   string   `json:"title,omitempty"`
	Status  string   `json:"status"`
	Reasons []string `json:"reasons,omitempty"`
	Where   string   `json:"where"` // snapshot, or the worktree holding it
}

// List lists every explanation the snapshot and the worktrees hold, with
// its status against the snapshot, and the worktree files it skipped.
func List(ctx context.Context, q *query.Q, worktrees []Worktree) ([]Row, []Skip, error) {
	st, err := load(ctx, q, worktrees)
	if err != nil {
		return nil, nil, err
	}
	var out []Row
	for _, a := range st.list() {
		s, err := st.status(ctx, a)
		if err != nil {
			return nil, nil, err
		}
		kind := a.Kind
		if kind == kindJourney && a.Draft {
			kind = KindTour
		}
		out = append(out, Row{ID: a.ID, Kind: kind, About: a.About, Title: a.Title, Status: s.Status, Reasons: s.Reasons, Where: st.where[a.ID]})
	}
	return out, st.skips, nil
}

// Remove deletes the explanations ids from the worktree (a gone item's
// file, so the merge retires it). An id with no file there is an error.
func Remove(w Worktree, ids []string) ([]string, error) {
	var removed []string
	for _, id := range ids {
		p := filepath.Join(w.Dir, filepath.FromSlash(GeneratedPath), FileName(id))
		if err := os.Remove(p); err != nil {
			if os.IsNotExist(err) {
				return removed, fmt.Errorf("explain remove: %s has no file for %s (%s)", w.Dir, id, FileName(id))
			}
			return removed, err
		}
		removed = append(removed, p)
	}
	return removed, nil
}

// writeItem writes one explanation to its file in the worktree, through a
// temporary file and a rename.
func writeItem(w Worktree, id string, item map[string]any) (string, error) {
	b, err := json.MarshalIndent(map[string]any{"annotations": []any{item}}, "", "  ")
	if err != nil {
		return "", err
	}
	p := filepath.Join(w.Dir, filepath.FromSlash(GeneratedPath), FileName(id))
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		return "", err
	}
	f, err := os.CreateTemp(filepath.Dir(p), "."+filepath.Base(p)+".tmp-")
	if err != nil {
		return "", err
	}
	_, err = f.Write(append(b, '\n'))
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	if err == nil {
		err = os.Chmod(f.Name(), 0o644)
	}
	if err == nil {
		err = os.Rename(f.Name(), p)
	}
	if err != nil {
		os.Remove(f.Name())
		return "", err
	}
	return p, nil
}

// gitTop is dir's worktree root (dir itself when git can't say).
func gitTop(ctx context.Context, dir string) string {
	out, err := exec.CommandContext(ctx, "git", "-C", dir, "rev-parse", "--show-toplevel").Output()
	if err != nil {
		return dir
	}
	return strings.TrimSpace(string(out))
}

var errNoItems = errors.New("explain add: the file has no annotations to add")
