// Command cartographer builds, serves and queries multi-repository system maps.
package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"

	"github.com/shermanhuman/cartographer/internal/bundle"
	"github.com/shermanhuman/cartographer/internal/extract"
	"github.com/shermanhuman/cartographer/internal/facts"
	"github.com/shermanhuman/cartographer/internal/gitenv"
	"github.com/shermanhuman/cartographer/internal/hook"
	"github.com/shermanhuman/cartographer/internal/mcpserver"
	"github.com/shermanhuman/cartographer/internal/output"
	"github.com/shermanhuman/cartographer/internal/project"
	"github.com/shermanhuman/cartographer/internal/query"
	"github.com/shermanhuman/cartographer/internal/render"
	"github.com/shermanhuman/cartographer/internal/scip"
	"github.com/shermanhuman/cartographer/internal/server"
	"github.com/shermanhuman/cartographer/internal/session"
	"github.com/shermanhuman/cartographer/internal/snapshot"
	"github.com/shermanhuman/cartographer/internal/store"
	"github.com/shermanhuman/cartographer/internal/userconfig"
	"github.com/shermanhuman/cartographer/internal/workspace"
	"github.com/shermanhuman/cartographer/plugins"
)

// version is set at build time with -ldflags "-X main.version=...".
var version = "dev"

const usage = `cartographer — multi-repository system map

Queries (token-budgeted, ranked; --format json prints the rendered lines as
{"header": [...], "body": [...], "footer": [...]} arrays, unbudgeted):
  status [project]            snapshot, repos, coverage, annotation review state
                              (a project name shows its newest main map)
  find <words> [--limit N] [--offset N]
                              search functions, modules, tables, files, docs
  evidence <repo-url> <revision> <id-or-label> [helper-id ...]
                              pinned source and test links (--format json gives a versioned object)
  show <ref>                  explain one entity and its neighbours
  callers <ref> [--depth N] [--limit N] [--offset N]
                              who calls it (cross-repo flagged)
  callees <ref> [--depth N] [--limit N] [--offset N]
                              what it calls
  impact <ref> [--depth N] [--limit N] [--offset N]
                              blast radius grouped by repo, context and tests
  path <a> <b>                shortest call chain
  table <name>                columns, keys and code that mentions a table
  context <name>              a module cluster: modules, tables, docs
  uncalled [--repo NAME] [--context NAME] [--kind GROUP,...] [--max N]
                              public Elixir functions and Go functions without a real
                              caller. Groups: dead, check (a runtime call may reach it),
                              test-only, island (only unused code calls it), same-module,
                              same-context; the last two are listed only by --kind.
                              --max exits 1 when the groups named (default dead) hold more

Sharing (GitHub Markdown, PDF, SVG):
  mermaid <ref> [--depth N] [--max N]  Mermaid call graph (≤40 nodes)
  embed <ref>                 issue-ready Markdown: summary, diagram, pinned links
  diff <base> <head>          PR impact comment comparing two snapshots
  export --pdf|--svg [--page|--snippet] -o FILE
         (--around <ref> [--depth N] | --context <name> | --table <name> | --annotation <id>)
                              print view through headless Chrome (optional)

Explaining (an agent's cartographer:explain skill runs these):
  explain todo [project] [--from DIR]... [--kind summary|entry|area|tour|domain|overview] [--batch N]
                              JSON batches of what has no explanation or a stale one, each
                              with its mapped commit and fingerprints; --from worktrees'
                              unmerged explanation files count as written
  explain add FILE --to DIR [--from DIR]... [--repo NAME] [--model M]
                              check, stamp and write the explanations in FILE into the
                              repo worktree DIR (.cartographer/annotations/generated/);
                              --from: the other repos' worktrees, as todo was given
  explain list [project] [--from DIR]...
                              every explanation with its status (generated or stale)
  explain remove ID... --to DIR
                              delete explanations whose subject is gone (todo: reason gone)
  explain reach <entry point id> [project]
                              a tour start's steps in call-graph order (JSON)

UI:
  serve [--port 7878] [--open]  browse the map at http://127.0.0.1:7878 (loopback only)

Projects (each repo's .cartographer/repo.toml, read from its fetched default branch):
  project add <member checkout | owner/name> [--yes] [--move]
                              register a project: fetch it, list its members and their checkouts
  project remove <name>       unregister it and delete its maps
  project list                registered projects, members, checkouts and last cycle
  project init <checkout> [--project NAME] [--anchor owner/name]
                              write a starter .cartographer/repo.toml (commits nothing)
  refresh [name] [--head --from <dir> --db PATH]
                              fetch and rebuild now (retries a failed build); --head maps
                              your working copies into a separate --db
                              Queries refresh a registered project in the background when
                              its last fetch is 15 minutes old.

Snapshots:
  pull [owner/name]           fetch the newest published snapshot (adds the source)
  workspace add <owner/name>  pull snapshots from this repository's releases
  workspace add <dir>         trust this local workspace: rebuild from it when checkouts move
  import <dir>                import a snapshot directory
  snapshots                   list imported snapshots
  mapped                      exit 0 if the current directory is a mapped repo

Building (in a workspace with cartographer.toml):
  init [dir]                  write a cartographer.toml template
  build [--out DIR] [--ref repo=sha]... [--import] [--local | --fetch | --fetch-only]
                              snapshot every repo and run its extractor plugins;
                              --local maps each checkout at its HEAD (no fetch, no token);
                              --import keeps the newest 10 snapshots per workspace
  publish <snapshot-dir>      pack and publish as a GitHub release, prune old ones
  review <annotation-id>      mark an annotation reviewed against the snapshot's code
  validate-facts <file>...    check extractor plugin output (facts v1, v2 or v3)
  extract scip --lang go|rust --repo NAME --root DIR [--revision REV] [--rust-build-scripts=false]
  extract kubernetes|urls --repo NAME --root DIR [--revision REV]
                              built-in extractors: Deployments and Services; URLs in YAML config
                              index a repository with scip-go or rust-analyzer (found on
                              PATH) and print its facts v2 document
  plugins-dir                 print the directory of the bundled extractor plugins

Agents:
  mcp                         stdio MCP server exposing the queries as map_* tools
  hook grep                   PreToolUse hook: one nudge per session in mapped repos with code

Other:
  version

Common flags: --db PATH (or $CARTOGRAPHER_DB), --snapshot ID, --no-pull,
--no-rebuild; on queries also --budget TOKENS and --format text|json.
--limit/--offset page find, callers, callees and impact.
"cartographer <command> --help" lists the flags a command takes.
Queries pull newer snapshots at most hourly and mark lines in files changed
since the snapshot with ⚠. When a checkout has commits past the snapshot and
its workspace is registered ("workspace add <dir>"), queries rebuild the map
in the background ("build --local --import").
A <ref> is an id, a label like Shop.Orders.create/2, or a unique search term.
`

func main() {
	if err := run(context.Background(), os.Args[1:], os.Stdout); err != nil {
		if errors.Is(err, errNotMapped) || errors.Is(err, errNoEvidence) {
			os.Exit(1)
		}
		fmt.Fprintln(os.Stderr, "cartographer:", err)
		os.Exit(1)
	}
}

type common struct {
	db                                          string
	snapshot                                    string
	budget                                      int
	limit                                       int
	offset                                      int
	depth                                       int
	format                                      string
	noPull, noRebuild                           bool
	workspace                                   string
	out                                         string
	plugins                                     string
	doImport                                    bool
	fetch, fetchOnly, local, background         bool
	refs                                        refFlags
	max                                         int
	port                                        int
	open                                        bool
	pdf, svg, page, snippet                     bool
	around, context, table, annotation, outFile string
	lang, repo, root, revision, cargoTargetDir  string
	rustBuildScripts                            bool
	yes, head, move                             bool
	from, projectName, anchor                   string
	froms                                       []string // every --from (explain todo/list)
	to, kind, model                             string
	batch                                       int
}

// fromFlag keeps every --from (explain todo takes several) and the last
// one (refresh --head takes one).
type fromFlag struct {
	all  *[]string
	last *string
}

func (f fromFlag) String() string {
	if f.last == nil {
		return ""
	}
	return *f.last
}
func (f fromFlag) Set(v string) error {
	*f.all = append(*f.all, v)
	*f.last = v
	return nil
}

type refFlags map[string]string

func (r *refFlags) String() string {
	if r == nil || len(*r) == 0 {
		return ""
	}
	return fmt.Sprint(map[string]string(*r))
}
func (r *refFlags) Set(v string) error {
	name, rev, ok := strings.Cut(v, "=")
	if !ok || name == "" || rev == "" {
		return fmt.Errorf("--ref wants repo=revision, got %q", v)
	}
	if *r == nil {
		*r = refFlags{}
	}
	(*r)[name] = rev
	return nil
}

func defaultDB() string {
	if p := os.Getenv("CARTOGRAPHER_DB"); p != "" {
		return p
	}
	return filepath.Join(session.DataDir(), store.DefaultFile(store.SchemaVersion()))
}

func flags(name string, c *common) *flag.FlagSet {
	fs := flag.NewFlagSet(name, flag.ContinueOnError)
	fs.StringVar(&c.db, "db", defaultDB(), "database path")
	fs.StringVar(&c.snapshot, "snapshot", "", "snapshot id (default newest)")
	fs.IntVar(&c.budget, "budget", output.DefaultBudget, "output budget in tokens")
	fs.IntVar(&c.limit, "limit", 0, "max results")
	fs.IntVar(&c.offset, "offset", 0, "skip results")
	fs.IntVar(&c.depth, "depth", 0, "traversal depth")
	fs.StringVar(&c.format, "format", "text", "text or json")
	fs.BoolVar(&c.noPull, "no-pull", os.Getenv("CARTOGRAPHER_NO_PULL") != "", "don't check for newer snapshots")
	fs.BoolVar(&c.noRebuild, "no-rebuild", os.Getenv("CARTOGRAPHER_NO_REBUILD") != "", "don't rebuild the map from local checkouts that moved past the snapshot")
	fs.StringVar(&c.workspace, "workspace", ".", "workspace directory (build/publish)")
	fs.StringVar(&c.out, "out", "", "snapshot output directory (build)")
	fs.StringVar(&c.plugins, "plugins", os.Getenv("CARTOGRAPHER_PLUGINS"), "extractor plugins directory ({plugins})")
	fs.BoolVar(&c.doImport, "import", false, "import the built snapshot into the local store")
	fs.BoolVar(&c.fetch, "fetch", false, "clone or fetch repos before building (CI)")
	fs.BoolVar(&c.fetchOnly, "fetch-only", false, "clone or fetch repos, then stop: no plugin or prepare runs (CI: the only step with the token)")
	fs.BoolVar(&c.local, "local", false, "snapshot each checkout at its HEAD, located like freshness (siblings, [checkouts]); no fetch, no token")
	fs.BoolVar(&c.background, "background", false, "with --local: an automatic rebuild; output goes to the workspace's rebuild log in the data dir")
	fs.Var(&c.refs, "ref", "repo=revision to snapshot instead of the configured ref (repeatable)")
	fs.IntVar(&c.max, "max", -1, "mermaid, embed: max diagram nodes (default 40); uncalled: exit 1 above this many")
	fs.IntVar(&c.port, "port", server.DefaultPort, "serve: port on 127.0.0.1")
	fs.BoolVar(&c.open, "open", false, "serve: open the browser")
	fs.BoolVar(&c.pdf, "pdf", false, "export: write a PDF")
	fs.BoolVar(&c.svg, "svg", false, "export: write the graph as SVG")
	fs.BoolVar(&c.page, "page", false, "export: whole page (default)")
	fs.BoolVar(&c.snippet, "snippet", false, "export: only the graph and details panel")
	fs.StringVar(&c.around, "around", "", "export: entity to center on")
	fs.StringVar(&c.context, "context", "", "export: context to show; uncalled: only this context or module")
	fs.StringVar(&c.table, "table", "", "export: table to show")
	fs.StringVar(&c.annotation, "annotation", "", "export: annotation (journey, investigation, note) to show")
	fs.StringVar(&c.outFile, "o", "", "export: output file")
	fs.StringVar(&c.lang, "lang", "", "extract: go or rust")
	fs.StringVar(&c.repo, "repo", "", "extract: repository name (the id prefix); uncalled: only this repository")
	fs.StringVar(&c.root, "root", ".", "extract: repository root")
	fs.StringVar(&c.revision, "revision", "", "extract: revision the root is at")
	fs.BoolVar(&c.rustBuildScripts, "rust-build-scripts", true, "extract: run Rust build scripts and proc macros")
	fs.StringVar(&c.cargoTargetDir, "cargo-target-dir", "", "extract: cargo's target directory for Rust (default: a throwaway one)")
	fs.BoolVar(&c.yes, "yes", false, "project add: register without asking")
	fs.BoolVar(&c.move, "move", false, "project add: move a registered project to another --db store")
	fs.BoolVar(&c.head, "head", false, "refresh: build the working copies as they are (with --from and its own --db)")
	fs.Var(fromFlag{&c.froms, &c.from}, "from", "refresh --head: a member checkout of the project to build; explain todo/list: a repo worktree whose explanation files count as written (repeatable)")
	fs.StringVar(&c.to, "to", "", "explain add: the repo worktree to write the explanation files into")
	fs.StringVar(&c.kind, "kind", "", "explain todo: summary, entry, area, tour, domain or overview; uncalled: groups to list (comma-separated)")
	fs.IntVar(&c.batch, "batch", 20, "explain todo: items per batch")
	fs.StringVar(&c.model, "model", "", "explain add: the model that wrote the explanations (generated.model)")
	fs.StringVar(&c.projectName, "project", "", "project init: the project the repo belongs to")
	fs.StringVar(&c.anchor, "anchor", "", "project init: the anchor repo (owner/name) holding the member list")
	return fs
}

// parse accepts flags before or after positional arguments.
func parse(fs *flag.FlagSet, args []string) ([]string, error) {
	var pos []string
	for len(args) > 0 {
		if err := fs.Parse(args); err != nil {
			return nil, err
		}
		args = fs.Args()
		if len(args) > 0 {
			pos = append(pos, args[0])
			args = args[1:]
		}
	}
	return pos, nil
}

// commandFirst moves common flags given before the command
// (`cartographer --db X find y`) to after it.
func commandFirst(args []string) ([]string, error) {
	if !strings.HasPrefix(args[0], "-") {
		return args, nil
	}
	fs := flags("cartographer", &common{})
	fs.SetOutput(io.Discard)
	if err := fs.Parse(args); err != nil {
		return nil, fmt.Errorf("%v; put the command first: cartographer <command> [flags]", err)
	}
	rest := fs.Args()
	if len(rest) == 0 {
		return nil, errors.New("no command; put the command first: cartographer <command> [flags]")
	}
	leading := args[:len(args)-len(rest)]
	return append(append([]string{rest[0]}, leading...), rest[1:]...), nil
}

func openStore(c *common) (*store.Store, error) {
	if err := os.MkdirAll(filepath.Dir(c.db), 0o755); err != nil {
		return nil, err
	}
	return store.Open(c.db)
}

func run(ctx context.Context, args []string, w io.Writer) error {
	// No git or ssh prompt from this process or anything it starts: a
	// background cartographer has no one to answer one (see internal/gitenv).
	gitenv.Apply()
	store.BinaryVersion = version // part of every map id
	if len(args) == 0 || args[0] == "help" || args[0] == "-h" || args[0] == "--help" {
		fmt.Fprint(w, usage)
		return nil
	}
	args, err := commandFirst(args)
	if err != nil {
		return err
	}
	cmd, args := args[0], args[1:]
	if _, ok := commandFlags[cmd]; !ok {
		return fmt.Errorf("unknown command %q (see `cartographer help`)", cmd)
	}
	var c common
	fs := flags(cmd, &c)
	fs.SetOutput(io.Discard)
	pos, err := parse(fs, args)
	if errors.Is(err, flag.ErrHelp) {
		commandHelp(w, fs, cmd)
		return nil
	}
	if err != nil {
		return fmt.Errorf("%s: %w (see `cartographer %s --help`)", cmd, err, cmd)
	}
	// --db naming an older schema's default store in the data directory
	// (carto.db from schema 5 on) means this schema's default store: opening
	// the old file would rebuild it, and project registrations already
	// resolve to the new one (#33, R2-n18).
	if c.db != ":memory:" {
		if abs, err := filepath.Abs(c.db); err == nil {
			c.db = store.Resolve(abs)
		}
	}
	if err := checkFormat(cmd, c.format); err != nil {
		return err
	}
	need := func(n int, what string) error {
		if len(pos) < n {
			return fmt.Errorf("%s: need %s", cmd, what)
		}
		return nil
	}

	switch cmd {
	case "version":
		fmt.Fprintln(w, "cartographer", version)
		return nil
	case "project":
		return projectCmd(ctx, w, &c, pos)
	case "explain":
		return explainCmd(ctx, w, &c, pos)
	case "refresh":
		dbSet := os.Getenv("CARTOGRAPHER_DB") != ""
		fs.Visit(func(f *flag.Flag) { dbSet = dbSet || f.Name == "db" })
		return refreshCmd(ctx, w, &c, pos, dbSet)
	case "validate-facts":
		if err := need(1, "a facts file"); err != nil {
			return err
		}
		return validateFacts(w, pos)
	case "import":
		if err := need(1, "a snapshot directory"); err != nil {
			return err
		}
		s, err := openStore(&c)
		if err != nil {
			return err
		}
		defer s.Close()
		id, err := s.Import(ctx, pos[0])
		if err != nil {
			return err
		}
		if err := s.Prune(ctx, store.DefaultKeep); err != nil {
			return err
		}
		fmt.Fprintln(w, "imported", id)
		return nil
	case "init":
		dir := "."
		if len(pos) > 0 {
			dir = pos[0]
		}
		target := filepath.Join(dir, workspace.FileName)
		if _, err := os.Stat(target); err == nil {
			return fmt.Errorf("%s already exists", target)
		}
		if err := os.MkdirAll(filepath.Join(dir, "annotations"), 0o755); err != nil {
			return err
		}
		if err := os.WriteFile(target, []byte(workspace.Template), 0o644); err != nil {
			return err
		}
		fmt.Fprintf(w, "wrote %s; edit repos and plugins, then run `cartographer build --local --import`\n", target)
		return nil
	case "build":
		if c.local && (c.fetch || c.fetchOnly) {
			return errors.New("build: --local builds what is checked out; drop --fetch/--fetch-only")
		}
		// Ctrl-C stops the plugins (own process groups) and cleans up.
		ctx, stop := withSignals(ctx)
		defer stop()
		if c.local {
			return localBuild(ctx, w, &c, nil)
		}
		cfg, err := workspace.Load(c.workspace)
		if err != nil {
			return err
		}
		if c.fetchOnly {
			if err := workspace.Fetch(ctx, cfg, c.refs, os.Stderr); err != nil {
				return err
			}
			fmt.Fprintf(w, "fetched %d repos\n", len(cfg.Repos))
			return nil
		}
		return buildCmd(ctx, w, &c, cfg)
	case "publish":
		if err := need(1, "a snapshot directory"); err != nil {
			return err
		}
		cfg, err := workspace.Load(c.workspace)
		if err != nil {
			return err
		}
		if cfg.Publish == "" {
			return errors.New("publish: set `publish = \"owner/name\"` in cartographer.toml")
		}
		b, err := bundle.Read(pos[0])
		if err != nil {
			return err
		}
		var buf bytes.Buffer
		if err := bundle.Pack(pos[0], &buf); err != nil {
			return err
		}
		gh := snapshot.NewGitHub()
		if _, err := gh.Publish(ctx, cfg.Publish, b.Manifest.ID, releaseNotes(b), buf.Bytes()); err != nil {
			return err
		}
		n, err := gh.Prune(ctx, cfg.Publish, cfg.Keep)
		if err != nil {
			return err
		}
		fmt.Fprintf(w, "published %s to %s (%d bytes); pruned %d old snapshot(s)\n", b.Manifest.ID, cfg.Publish, buf.Len(), n)
		return nil
	case "review":
		if err := need(1, "an annotation id"); err != nil {
			return err
		}
		if _, err := os.Stat(workspacePath(c.workspace)); err != nil {
			// No cartographer.toml: a project member checkout, whose
			// .cartographer/annotations this edits for you to commit.
			return reviewMember(ctx, w, &c, pos[0])
		}
		cfg, err := workspace.Load(c.workspace)
		if err != nil {
			return err
		}
		s, err := openStore(&c)
		if err != nil {
			return err
		}
		defer s.Close()
		sid := c.snapshot
		if sid == "" {
			if sid, err = s.Latest(ctx); err != nil {
				return err
			}
		}
		n, err := workspace.Review(ctx, cfg, s.DB, sid, pos[0])
		if err != nil {
			return err
		}
		fmt.Fprintf(w, "reviewed %s against %s: %d citations stamped; commit the annotation file\n", pos[0], sid, n)
		return nil
	case "extract":
		// A cancelled build SIGTERMs the indexer: stop it and remove the
		// index's temporary directory rather than leave it behind.
		ctx, stop := withSignals(ctx)
		defer stop()
		var d *facts.Doc
		var err error
		switch {
		case len(pos) == 1 && pos[0] == "scip":
			d, err = scip.Extract(ctx, scip.RunOptions{
				Options:          scip.Options{Lang: c.lang, Repo: c.repo, Root: c.root, Revision: c.revision},
				RustBuildScripts: c.rustBuildScripts,
				CargoTargetDir:   c.cargoTargetDir,
			})
		case len(pos) == 1 && pos[0] == "kubernetes":
			d, err = extract.Kubernetes(c.repo, c.root, c.revision)
		case len(pos) == 1 && pos[0] == "urls":
			d, err = extract.ConfigURLs(c.repo, c.root, c.revision)
		default:
			return errors.New("usage: cartographer extract scip|kubernetes|urls --repo NAME --root DIR [--revision REV] [--lang go|rust]")
		}
		if err != nil {
			return err
		}
		enc := json.NewEncoder(w)
		enc.SetIndent("", "  ")
		return enc.Encode(d)
	case "plugins-dir":
		dir, err := plugins.Extract(workspace.DefaultCacheDir())
		if err != nil {
			return err
		}
		fmt.Fprintln(w, dir)
		return nil
	case "workspace":
		if len(pos) < 2 || pos[0] != "add" {
			return errors.New("usage: cartographer workspace add <owner/name | dir>")
		}
		// A directory holding cartographer.toml is a local workspace to
		// rebuild from; anything else is a GitHub source to pull from.
		// Registering is the trust step: queries then run this workspace's
		// plugin commands to rebuild the map.
		if fi, err := os.Stat(filepath.Join(pos[1], workspace.FileName)); err == nil && !fi.IsDir() {
			dir, err := filepath.Abs(pos[1])
			if err != nil {
				return err
			}
			name := workspace.Name(dir)
			if name == "" {
				return fmt.Errorf("workspace add: %s has no `name`", filepath.Join(dir, workspace.FileName))
			}
			if err := userconfig.AddLocalWorkspace(dir); err != nil {
				return err
			}
			fmt.Fprintf(w, "added local workspace %s (%s) to %s; queries rebuild it when its checkouts move past the map\n", dir, name, userconfig.Path())
			if cfg, err := userconfig.Load(); err == nil {
				configWarnings(cfg, errOut)
			}
			return nil
		}
		if err := userconfig.AddWorkspace(pos[1]); err != nil {
			return err
		}
		fmt.Fprintf(w, "added %s to %s\n", pos[1], userconfig.Path())
		if cfg, err := userconfig.Load(); err == nil {
			configWarnings(cfg, errOut)
		}
		return nil
	case "pull":
		if len(pos) > 0 {
			if err := userconfig.AddWorkspace(pos[0]); err != nil {
				return err
			}
		}
		cfg, err := userconfig.Load()
		if err != nil {
			return err
		}
		configWarnings(cfg, errOut)
		if len(cfg.Workspaces) == 0 {
			return errors.New("no workspaces configured: cartographer pull <owner/name>")
		}
		s, err := openStore(&c)
		if err != nil {
			return err
		}
		defer s.Close()
		sess := &session.Session{Store: s, DataDir: filepath.Dir(c.db)}
		var failed error
		for _, src := range cfg.Workspaces {
			res, err := sess.Puller().Pull(ctx, src)
			if err != nil {
				fmt.Fprintf(w, "%s: %v\n", src, err)
				failed = errors.New("some pulls failed")
				continue
			}
			state := "up to date"
			if res.Imported {
				state = "imported"
			}
			fmt.Fprintf(w, "%s: %s %s\n", src, res.Snapshot, state)
		}
		return failed
	case "mcp":
		s, err := openStore(&c)
		if err != nil {
			return err
		}
		defer s.Close()
		// stdout carries the MCP protocol; warnings go to stderr.
		sess := newSession(&c, s, os.Stderr)
		sess.Background = true // long-lived: never hold a tool call for a pull
		// A client that closes stdin ends Serve, and SIGINT/SIGTERM cancel
		// ctx.
		ctx, cancel := withSignals(ctx)
		// Rebuilds are detached children (newSession): closing the server
		// leaves a running one to finish and import (#8).
		defer cancel()
		return mcpserver.Serve(ctx, mcpserver.Options{Version: version, Prepare: func(ctx context.Context) (*query.Q, error) {
			q, _, err := sess.Query(ctx)
			return q, err
		}, Extra: mcpserver.EmbedTool})
	case "hook":
		// Fail open: a hook never errors or blocks the agent.
		if len(pos) == 0 || pos[0] != "grep" {
			return nil
		}
		s, err := openStore(&c)
		if err != nil {
			return nil
		}
		defer s.Close()
		hook.Grep(ctx, os.Stdin, w, filepath.Dir(c.db), func(ctx context.Context, cwd string) bool {
			sess := newSession(&c, s, io.Discard)
			sess.Cwd, sess.AutoPull = cwd, false
			return sess.HasCode(ctx)
		})
		return nil
	case "mapped":
		s, err := openStore(&c)
		if err != nil {
			return err
		}
		defer s.Close()
		if !newSession(&c, s, io.Discard).Mapped(ctx) {
			return errNotMapped
		}
		fmt.Fprintln(w, "mapped")
		return nil
	case "serve":
		s, err := openStore(&c)
		if err != nil {
			return err
		}
		defer s.Close()
		return serve(ctx, w, s, &c)
	case "diff":
		if err := need(2, "base and head snapshot ids"); err != nil {
			return err
		}
		s, err := openStore(&c)
		if err != nil {
			return err
		}
		defer s.Close()
		out, err := render.Diff(ctx, s, pos[0], pos[1])
		if err != nil {
			return err
		}
		_, err = io.WriteString(w, out)
		return err
	case "snapshots":
		s, err := openStore(&c)
		if err != nil {
			return err
		}
		defer s.Close()
		list, err := s.Snapshots(ctx)
		if err != nil {
			return err
		}
		for _, si := range list {
			fmt.Fprintf(w, "%s  %s  %s\n", si.ID, si.Workspace, si.CreatedAt)
		}
		return nil
	}

	s, err := openStore(&c)
	if err != nil {
		return err
	}
	defer s.Close()
	sess := newSession(&c, s, os.Stderr)
	if cmd == "status" && len(pos) > 0 {
		// status <name>: that project's newest main map, wherever this runs.
		if len(pos) > 1 {
			return fmt.Errorf("status takes at most one project name, got %d", len(pos))
		}
		if c.snapshot == "" {
			id, err := sess.ProjectSnapshot(ctx, pos[0])
			var unknown *session.ErrUnknownProject
			if errors.As(err, &unknown) {
				return fmt.Errorf("%w; registered projects: %s", err, registeredNames())
			}
			if err != nil {
				return err
			}
			sess.Snapshot = id
		}
		pos = nil
	}
	q, rep, err := sess.Query(ctx)
	var first *session.ErrFirstBuild
	if errors.As(err, &first) {
		return err
	}
	if errors.Is(err, store.ErrNoSnapshot) {
		cwd, _ := os.Getwd()
		return errors.New("no map yet: " + session.NoMapAdvice(ctx, cwd, project.StateDir()))
	}
	if err != nil {
		return err
	}
	switch cmd {
	case "mermaid", "embed":
		if err := need(1, "a ref"); err != nil {
			return err
		}
		var out string
		if cmd == "mermaid" {
			out, err = render.Mermaid(ctx, q, pos[0], c.depth, c.max)
		} else {
			out, err = render.Embed(ctx, q, pos[0], c.depth, c.max)
		}
		if err != nil {
			return err
		}
		_, err = io.WriteString(w, out)
		return err
	case "evidence":
		if err := need(3, "repo URL, revision and entity ID or label"); err != nil {
			return err
		}
		e, err := q.EvidenceFor(ctx, pos[0], pos[1], pos[2], pos[3:])
		if err != nil {
			return err
		}
		if c.format == "json" {
			err = json.NewEncoder(w).Encode(e)
		} else {
			err = write(w, e.Doc(), c.format, c.budget)
		}
		if err == nil && e.Status != "ok" {
			err = errNoEvidence
		}
		return err
	case "export":
		return exportCmd(ctx, w, s, q, &c)
	case "uncalled":
		o := query.UncalledOptions{Repo: c.repo, Context: c.context, Limit: c.limit, Offset: c.offset}
		if c.kind != "" {
			o.Kinds = strings.Split(c.kind, ",")
		}
		d, n, err := q.Uncalled(ctx, o)
		if err != nil {
			return err
		}
		if err := write(w, d, c.format, c.budget); err != nil {
			return err
		}
		if c.max >= 0 && n > c.max {
			return fmt.Errorf("uncalled: %d functions, more than --max %d", n, c.max)
		}
		return nil
	}
	// status lists the repos itself, then the advice (q.Notes) last.
	notes := q.Notes
	q.Notes = nil
	d, err := Dispatch(ctx, q, cmd, pos, Opts{Depth: c.depth, Limit: c.limit, Offset: c.offset})
	if err != nil {
		return err
	}
	if cmd == "status" {
		for _, l := range rep.Lines() {
			d.L("%s", l)
		}
		for _, n := range notes {
			d.L("%s", n)
		}
	}
	return write(w, d, c.format, c.budget)
}

var errNotMapped = errors.New("not in a mapped repository")

// errNoEvidence exits 1 after the answer is printed, so a script can't take a
// refusal for evidence. main prints nothing more: the answer says why.
var errNoEvidence = errors.New("no evidence at that revision")

// registeredNames lists the registered projects for an error message.
func registeredNames() string {
	regs, _ := project.List(project.StateDir())
	if len(regs) == 0 {
		return "none (cartographer project add owner/name registers one)"
	}
	names := make([]string, len(regs))
	for i, r := range regs {
		names[i] = r.Name
	}
	return strings.Join(names, ", ")
}

// newSession builds a session for cwd. Every command, one-shot or
// long-lived (mcp, serve), rebuilds through a detached child (spawnRebuild,
// spawnProject), so a rebuild outlives the process that started it.
func newSession(c *common, s *store.Store, log io.Writer) *session.Session {
	cwd, _ := os.Getwd()
	db, _ := filepath.Abs(c.db)
	sess := &session.Session{Store: s, DataDir: filepath.Dir(c.db), DB: db, Cwd: cwd, Snapshot: c.snapshot, AutoPull: !c.noPull, Log: log, StateDir: project.StateDir()}
	if rebuildEnabled(c, log) {
		sess.Rebuild = spawnRebuild(c, log)
		sess.ProjectRebuild = spawnProject(c, log)
	}
	return sess
}

func releaseNotes(b *bundle.Bundle) string {
	var lines []string
	lines = append(lines, "cartographer snapshot of workspace `"+b.Manifest.Workspace+"`.", "", "| repo | revision |", "|---|---|")
	for _, r := range b.Manifest.Repos {
		lines = append(lines, fmt.Sprintf("| %s | %s |", r.Name, r.Revision))
	}
	return strings.Join(lines, "\n")
}

// Opts are the per-query options shared by the CLI and MCP.
type Opts struct{ Depth, Limit, Offset int }

// Dispatch runs one named query.
func Dispatch(ctx context.Context, q *query.Q, cmd string, pos []string, o Opts) (*output.Doc, error) {
	need := func(n int, what string) error {
		if len(pos) < n {
			return fmt.Errorf("%s: need %s", cmd, what)
		}
		return nil
	}
	switch cmd {
	case "status":
		return q.Status(ctx)
	case "find":
		if err := need(1, "search words"); err != nil {
			return nil, err
		}
		return q.Find(ctx, strings.Join(pos, " "), o.Limit, o.Offset)
	case "show", "entity":
		if err := need(1, "a ref"); err != nil {
			return nil, err
		}
		return q.Show(ctx, pos[0])
	case "callers", "callees":
		if err := need(1, "a ref"); err != nil {
			return nil, err
		}
		return q.Calls(ctx, pos[0], o.Depth, cmd == "callers", o.Limit, o.Offset)
	case "impact":
		if err := need(1, "a ref"); err != nil {
			return nil, err
		}
		return q.Impact(ctx, pos[0], o.Depth, o.Limit, o.Offset)
	case "path":
		if err := need(2, "two refs"); err != nil {
			return nil, err
		}
		return q.Path(ctx, pos[0], pos[1])
	case "table":
		if err := need(1, "a table name"); err != nil {
			return nil, err
		}
		return q.Table(ctx, pos[0])
	case "context":
		if err := need(1, "a context or module name"); err != nil {
			return nil, err
		}
		return q.Context(ctx, pos[0])
	}
	return nil, fmt.Errorf("unknown command %q (see `cartographer help`)", cmd)
}

func write(w io.Writer, d *output.Doc, format string, budget int) error {
	if format == "json" {
		enc := json.NewEncoder(w)
		enc.SetIndent("", "  ")
		return enc.Encode(map[string]any{"header": d.Header, "body": d.Body, "footer": d.Footer})
	}
	_, err := io.WriteString(w, d.Render(budget))
	return err
}

func validateFacts(w io.Writer, paths []string) error {
	bad := 0
	for _, p := range paths {
		f, err := os.Open(p)
		if err != nil {
			return err
		}
		d, err := facts.Decode(f)
		f.Close()
		if err == nil {
			err = d.Validate()
		}
		if err != nil {
			bad++
			fmt.Fprintf(w, "FAIL %s\n%v\n", p, err)
			continue
		}
		fmt.Fprintf(w, "ok   %s  (%d files, %d modules, %d functions, %d calls, %d tables)\n",
			p, len(d.Files), len(d.Modules), len(d.Functions), len(d.Calls), len(d.Tables))
	}
	if bad > 0 {
		return fmt.Errorf("%d of %d documents invalid", bad, len(paths))
	}
	return nil
}
