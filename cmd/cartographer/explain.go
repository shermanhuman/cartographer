package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"strings"

	"github.com/shermanhuman/cartographer/internal/explain"
	"github.com/shermanhuman/cartographer/internal/project"
	"github.com/shermanhuman/cartographer/internal/query"
	"github.com/shermanhuman/cartographer/internal/session"
	"github.com/shermanhuman/cartographer/internal/store"
)

// explainCmd runs explain todo, add and list.
func explainCmd(ctx context.Context, w io.Writer, c *common, pos []string) error {
	if len(pos) == 0 {
		return errors.New("usage: cartographer explain todo|add|list|remove|reach (see `cartographer explain --help`)")
	}
	sub, args := pos[0], pos[1:]
	s, err := openStore(c)
	if err != nil {
		return err
	}
	defer s.Close()
	switch sub {
	case "todo", "list":
		if len(args) > 1 {
			return fmt.Errorf("explain %s takes at most one project name", sub)
		}
		ws := ""
		if len(args) == 1 {
			ws = args[0]
		}
		q, err := explainQuery(ctx, c, s, ws)
		if err != nil {
			return err
		}
		var wts []explain.Worktree
		for _, d := range c.froms {
			wt, err := explain.Identify(ctx, q, d, "")
			if err != nil {
				return fmt.Errorf("explain %s: --from %w", sub, err)
			}
			wts = append(wts, wt)
		}
		enc := json.NewEncoder(w)
		enc.SetIndent("", "  ")
		if sub == "list" {
			rows, skips, err := explain.List(ctx, q, wts)
			if err != nil {
				return err
			}
			if c.format == "json" {
				return enc.Encode(map[string]any{"explanations": rows, "skipped": skips})
			}
			for _, sk := range skips {
				fmt.Fprintf(w, "skipped  %s: %s\n", sk.File, sk.Reason)
			}
			for _, r := range rows {
				fmt.Fprintf(w, "%-8s %-60s %-18s %s\n", r.Kind, r.ID, r.Status, r.Where)
				for _, why := range r.Reasons {
					fmt.Fprintf(w, "         %s\n", why)
				}
			}
			fmt.Fprintf(w, "%d explanations\n", len(rows))
			return nil
		}
		var kinds []string
		for _, k := range strings.Split(c.kind, ",") {
			if k = strings.TrimSpace(k); k != "" {
				kinds = append(kinds, k)
			}
		}
		ws, _ = s.Workspace(ctx, q.Snapshot)
		todo, err := explain.TodoList(ctx, q, wts, explain.TodoOptions{Kinds: kinds, Batch: c.batch, Anchor: anchorOf(ws)})
		if err != nil {
			return err
		}
		return enc.Encode(todo)
	case "add":
		if len(args) != 1 {
			return errors.New("usage: cartographer explain add FILE --to DIR")
		}
		if c.to == "" {
			return errors.New("explain add: --to DIR names the repo worktree to write into")
		}
		in, err := explain.ReadInput(args[0])
		if err != nil {
			return err
		}
		q, err := explainQuery(ctx, c, s, in.Workspace)
		if err != nil {
			return err
		}
		wt, err := explain.Identify(ctx, q, c.to, c.repo)
		if err != nil {
			return fmt.Errorf("explain add: --to %w", err)
		}
		var others []explain.Worktree
		for _, d := range c.froms {
			o, err := explain.Identify(ctx, q, d, "")
			if err != nil {
				return fmt.Errorf("explain add: --from %w", err)
			}
			others = append(others, o)
		}
		ws, _ := s.Workspace(ctx, q.Snapshot)
		res, err := explain.Add(ctx, q, in, wt, explain.AddOptions{Model: c.model, Anchor: anchorOf(ws)}, others...)
		if err != nil {
			return err
		}
		if c.format == "json" {
			enc := json.NewEncoder(w)
			enc.SetIndent("", "  ")
			if err := enc.Encode(res); err != nil {
				return err
			}
		} else {
			for _, st := range res.Stored {
				fmt.Fprintf(w, "stored  %s  %s\n", st.ID, st.File)
			}
			for _, r := range res.Refused {
				fmt.Fprintf(w, "refused %s: %s\n", r.ID, r.Reason)
			}
			fmt.Fprintf(w, "%d stored, %d refused (checked against %s); commit %s in %s\n", len(res.Stored), len(res.Refused), q.Snapshot, explain.GeneratedPath, wt.Dir)
		}
		if len(res.Refused) > 0 {
			return fmt.Errorf("explain add: %d refused", len(res.Refused))
		}
		return nil
	case "remove":
		if len(args) == 0 || c.to == "" {
			return errors.New("usage: cartographer explain remove ID... --to DIR")
		}
		_, wt, err := worktreeQuery(ctx, c, s, c.to)
		if err != nil {
			return fmt.Errorf("explain remove: --to %w", err)
		}
		removed, err := explain.Remove(wt, args)
		for _, p := range removed {
			fmt.Fprintf(w, "removed %s\n", p)
		}
		if err != nil {
			return err
		}
		fmt.Fprintf(w, "commit the removal in %s\n", wt.Dir)
		return nil
	case "reach":
		if len(args) < 1 || len(args) > 2 {
			return errors.New("usage: cartographer explain reach <entry point id> [project]")
		}
		ws := ""
		if len(args) == 2 {
			ws = args[1]
		}
		q, err := explainQuery(ctx, c, s, ws)
		if err != nil {
			return err
		}
		reach, err := q.Reach(ctx, args[0], 40)
		if err != nil {
			return err
		}
		if reach == nil {
			return fmt.Errorf("explain reach: %s is not a function, route or event handler of the map", args[0])
		}
		enc := json.NewEncoder(w)
		enc.SetIndent("", "  ")
		return enc.Encode(map[string]any{"start": args[0], "snapshot": q.Snapshot, "reach": reach})
	}
	return fmt.Errorf("explain: unknown subcommand %q (todo, add, list, remove, reach)", sub)
}

// explainQuery picks the snapshot: --snapshot, else workspace's newest
// main map (any map of it when it has no main one), else the map for the
// current directory, as other queries choose.
func explainQuery(ctx context.Context, c *common, s *store.Store, workspace string) (*query.Q, error) {
	if c.snapshot != "" {
		return query.New(ctx, s, c.snapshot)
	}
	if workspace != "" {
		if si, ok, err := s.Newest(ctx, workspace, "main"); err != nil {
			return nil, err
		} else if ok {
			return query.New(ctx, s, si.ID)
		}
		all, err := s.Snapshots(ctx)
		if err != nil {
			return nil, err
		}
		for _, si := range all {
			if si.Workspace == workspace {
				return query.New(ctx, s, si.ID)
			}
		}
		sess := newSession(c, s, os.Stderr)
		if _, err := sess.ProjectSnapshot(ctx, workspace); err != nil {
			return nil, err
		}
		return nil, fmt.Errorf("no map of %s yet", workspace)
	}
	sess := newSession(c, s, os.Stderr)
	q, _, err := sess.Query(ctx)
	if errors.Is(err, store.ErrNoSnapshot) {
		cwd, _ := os.Getwd()
		return nil, errors.New("no map yet: " + session.NoMapAdvice(ctx, cwd, project.StateDir()))
	}
	return q, err
}

// anchorOf is a registered project's anchor repo name, "" otherwise. A
// topic project's anchor is its project repository, which isn't mapped, so
// it is "" there too and explain uses the first mapped repository.
func anchorOf(workspace string) string {
	reg, err := project.Load(project.StateDir(), workspace)
	if err != nil || reg == nil || reg.Membership != "" {
		return ""
	}
	return project.RepoName(reg.Anchor)
}

// worktreeQuery picks the map dir is a worktree of (A2-2): --snapshot when
// given, else the newest map of each workspace, newest first, whose repos
// include dir's; the current directory plays no part.
func worktreeQuery(ctx context.Context, c *common, s *store.Store, dir string) (*query.Q, explain.Worktree, error) {
	if c.snapshot != "" {
		q, err := query.New(ctx, s, c.snapshot)
		if err != nil {
			return nil, explain.Worktree{}, err
		}
		wt, err := explain.Identify(ctx, q, dir, c.repo)
		return q, wt, err
	}
	all, err := s.Snapshots(ctx)
	if err != nil {
		return nil, explain.Worktree{}, err
	}
	// A remote URL match first; a repo name (or --repo) only when no map
	// has the URL.
	var match []string
	var q0 *query.Q
	var wt0 explain.Worktree
	for _, byName := range []bool{false, true} {
		seen := map[string]bool{}
		for _, si := range all {
			if seen[si.Workspace] {
				continue
			}
			seen[si.Workspace] = true
			q, err := query.New(ctx, s, si.ID)
			if err != nil {
				return nil, explain.Worktree{}, err
			}
			var wt explain.Worktree
			ok := false
			if byName {
				wt, err = explain.Identify(ctx, q, dir, c.repo)
				ok = err == nil
			} else if c.repo == "" {
				wt, ok = explain.IdentifyByURL(ctx, q, dir)
			}
			if ok {
				match = append(match, si.Workspace)
				if q0 == nil {
					q0, wt0 = q, wt
				}
			}
		}
		if len(match) > 0 {
			break
		}
	}
	switch len(match) {
	case 0:
		return nil, explain.Worktree{}, fmt.Errorf("%s is a checkout of no mapped repo", dir)
	case 1:
		return q0, wt0, nil
	}
	return nil, explain.Worktree{}, fmt.Errorf("%s is in the maps of %s; pick one with --snapshot", dir, strings.Join(match, ", "))
}
