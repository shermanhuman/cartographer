# cartographer

A system map for projects that span several repositories: a deterministic
call graph, the database schema, docs and human-reviewed journeys, in one
local SQLite file. Coding agents query it over MCP or the CLI with
token-budgeted answers; people browse it in a local web UI and share views
as Mermaid, PDF or SVG.

> Status: v0.2 in development. Design and checklist:
> [cartographer v1](https://github.com/shermanhuman/cartographer/issues/1).

## Why

Grepping across repositories to answer "who calls this?" or "what breaks if
I change it?" burns tokens and misses cross-repository links. cartographer
answers from a prebuilt map:

```text
$ cartographer impact Shop.Orders.total/1
map snapshot-20261015T120000Z-43385991 · shop-app@aaaaaaa shop-worker@bbbbbbb
impact of FN shop-app:Shop.Orders.total/1  lib/shop/orders.ex:20 (depth ≤3): 4 callers in 2 repo(s) · 1 cross-repo · 1 tests
shop-app
  Shop.Billing
    d1 FN shop-app:Shop.Billing.charge/2  lib/shop/billing.ex:5  [precise]
  ShopWeb.OrderController
    d2 FN shop-app:ShopWeb.OrderController.create/2  lib/shop_web/order_controller.ex:8  [precise]  via shop-app:Shop.Billing.charge/2
shop-worker ⇄ cross-repo
  Worker.Nightly
    d2 FN shop-worker:Worker.Nightly.run/0  lib/worker/nightly.ex:3  [heuristic]  via shop-app:Shop.Billing.charge/2
tests
    d1 FN shop-app:Shop.OrdersTest.test_total/1  test/shop/orders_test.exs:5  [precise]
```

Every line carries `file:line` and how the edge was established
(`precise`, `heuristic`, `candidate`). Lines in files changed since the
snapshot are marked ⚠.

## Install

```sh
mise use -g github:shermanhuman/cartographer
```

Agents (Claude Code and Codex) get the MCP tools, a skill and a grep nudge
from the plugin:

```text
/plugin marketplace add shermanhuman/cartographer      # Claude Code
/plugin install cartographer@cartographer
codex plugin marketplace add shermanhuman/cartographer  # Codex
```

## Map your project

A project is a set of repositories mapped together. Each mapped repository
carries its own settings in a committed `.cartographer/` folder, and one
repository lists the members by default. The map itself is never
committed or published: every machine builds it locally from each member's
default branch and keeps it in its own SQLite store.

### Discover members by GitHub topic

For an opt-in project repository named `project-shop`, commit just these
two keys in its default branch's `.cartographer/repo.toml`.

```toml
project = "shop"
membership = "github-topic"
```

Tag each member `project-shop` on GitHub. Each still needs its own
`.cartographer/repo.toml` with a project name and extraction settings.
Existing anchor links and lists can remain during migration. They have
no effect on this map, which uses default branches and default grouping.

Run `cartographer project add ~/projects/shop` from an authenticated
GitHub CLI environment. Review the displayed repositories before
confirming. Cartographer finds nested checkouts and prints clone commands
for missing ones. The project repository itself holds configuration only.
`project list` and `map_status` identify the registered source.

Each refresh reads the repositories accessible to the active GitHub
account through `gh api user/repos` and builds only the repositories you
approved, by GitHub id. Untagged members leave the next map, and status
names them. A newly tagged repository, or a different repository under an
approved one's name, waits: status lists it as awaiting your review, the
rest of the map keeps refreshing, and its code runs only after another
interactive `project add`, which marks each change `+` new, `~` replaced
or `-` removed before asking. An empty list, ambiguous names, failed
discovery or no approved member left keeps the last good map in place.
Topic registration does not support `--yes` or building from the project
folder with `--head`.

### List members in an anchor repository

```text
my-app/.cartographer/repo.toml        my-worker/.cartographer/repo.toml
  project = "shop"                      project = "shop"
  members = [                           anchor = "my-org/my-app"
    {repo = "my-org/my-app"},           extract = ["go"]
    {repo = "my-org/my-worker"},        docs = ["README.md"]
  ]
  extract = ["elixir", "javascript"]
  docs = ["README.md", "docs/billing.md"]
my-app/.cartographer/annotations/     hand-written journeys and notes (optional)
my-app/.cartographer/annotations/generated/
                                      explanations written by cartographer explain (optional)
```

`repo.toml` keys: `project`, `anchor` (another member's `owner/name`; omitted
in the anchor), `members` (anchor only), `extract` (`go`, `rust`, `elixir`,
`javascript`, `kubernetes`), `docs` (an audited list of Markdown to carry;
`false` for none; an entry that matches no Markdown file is skipped: the build
log names each one and `status` counts them as `doc_not_found`), and where
needed `source_roots` (folders to read, relative to the repo; omitted, Elixir
reads `lib` and JavaScript `assets/js`. It is one list for both extractors, so
a repo that sets it for Elixir must list its JavaScript roots too, as in
`source_roots = ["lib", "test", "assets/js"]`; Go and Rust ignore it), `images`
(container images built from this repo, so Kubernetes Services resolve to it),
`[schema]` (how to build the database schema; `postgres = "managed"` runs a
throwaway PostgreSQL), `entrypoints` (Elixir functions called from outside
the code, see [Code nobody calls](#code-nobody-calls)), `[rust] build_scripts` and `contexts_depth`.

```sh
cartographer project add ~/src/my-app     # or my-org/my-app; any member works
cartographer status                       # map id, freshness, coverage (in repo, external, unresolved, dynamic), your work
cartographer status sengastudio           # one project's newest map, from anywhere
cartographer refresh                      # fetch and rebuild now
cartographer project init ~/src/my-worker # a starter .cartographer/repo.toml, plus the git commands to commit it
cartographer refresh --head --from ~/src/my-app --db /tmp/try.db   # try uncommitted settings in a scratch store
cartographer status --db /tmp/try.db      # queries of that map need the same --db
```

`project add` reads the member's settings from its fetched default branch,
follows the anchor's member list, finds each member's checkout (a
`[checkouts]` entry, a sibling, or a repository under `checkout_roots`,
default `~/github`, whose remote is that GitHub repository), shows what it
will trust and asks. Registering trusts the members' default branches:
rebuilds run the schema step, rust-analyzer's build scripts and the
commands members declare. A member with no checkout gets its `git clone`
command; nothing is cloned for you. The project's maps are built into the
store `project add` ran against (its `--db`) and no other; `refresh --head`
refuses that store and the default one. Running `project add` again with a
different `--db` is refused unless you pass `--move`, so a scratch build can't
quietly take over a project's rebuilds.

From then on the map keeps itself current. When you use cartographer (a query
or `status`, an MCP tool call, the web map loading its status; not `project`,
`refresh`, `snapshots`, `review`, `hook` or `mapped`) against the project's
store and the last fetch is over 15 minutes old, a background rebuild fetches each member's default
branch into `refs/cartographer/<branch>` (your branches, files, `origin/*`
and tags are never touched), and rebuilds when anything moved. The query in
hand answers from the current map; the next one gets the new map. Each map
has an id, the hash of its contents: two machines showing the same id have
the same map. The header says what's mapped and how your checkout differs:

```text
map 7f3c9a1e · main as fetched 6 min ago · your checkout: fix/dialer, 2 ahead, 1 uncommitted, 3 files differ from the map
```

If anything else fails (a member missing, settings that don't parse, a
tool that won't install, an extractor error), nothing is imported: the previous map keeps answering and
the header names the repository, the step and the log. A failed set of
inputs is retried after six hours, when a fetch finds a new commit (the next
fetch, up to 15 minutes after the push), or by `cartographer refresh`. Turn automatic rebuilds off with `--no-rebuild`,
`CARTOGRAPHER_NO_REBUILD=1`, or `auto_rebuild = false` in the user config.

Building needs [mise](https://mise.jdx.dev): each extractor runs with the
language version its repository pins (`mise.toml`, `.mise.toml` or
`.tool-versions`), read from the nearest of those files at or above each of
its source roots, up to the repository root, the nearer file winning
language by language (as mise layers them). The Elixir extractor and the
schema step read from `source_roots` (default `lib`), so an app in `board/`
with `source_roots = ["board/lib"]` runs on `board/mise.toml`'s Erlang and
Elixir; Go and Rust read the root's. An extractor whose language no such
file pins can't run: the build skips it, logs a warning, and `status` names
it, why, and the source roots it looked from, under `extractor notes`
(its coverage row says `extractor skipped`); the rest of the map is
imported. The indexers (scip-go, rust-analyzer), PostgreSQL and
the Node and TypeScript compiler used for JavaScript and TypeScript are pinned by the cartographer
release. No other mise configuration is read. A tool mise doesn't have yet
is installed before the build starts, each install with its own 30-minute
limit, separate from the build's 15-minute limit; a failed install fails
that set of inputs like any other step. Reading a map needs only the
binary.

Extractors: Go and Rust through SCIP indexers (`cartographer extract scip`:
calls, interface and trait dispatch, `net/http` routes, HTTP requests), the
bundled Elixir extractor (AST: calls, Phoenix routes, `Req` requests, HEEx
templates: component calls and LiveView events to `handle_event`),
JavaScript and TypeScript (the TypeScript 6 compiler: resolved calls,
`fetch` requests, LiveView hook `pushEvent`), Kubernetes manifests and URLs in YAML configuration
(built in), and the PostgreSQL schema. Calls between services are linked
from a request to the route it reaches, never as `precise`: see
[the facts format](docs/facts-format.md).

### Workspaces (0.1)

The 0.1 layout still works: a workspace directory holding
`cartographer.toml` that lists the repositories, registered with
`workspace add <dir>` and rebuilt from each checkout's `HEAD` with
`build --local --import`. A workspace with a registered project's name is
ignored while the project is registered; `project remove` deletes the
project's maps from its store, so the workspace's own map answers again and
rebuilds as before.

## Query it

```sh
cartographer find billing charge
cartographer callers Shop.Orders.total/1 --depth 2
cartographer impact public.orders          # code that mentions a table, and its callers
cartographer uncalled --repo shop-app      # public functions nothing really calls
cartographer serve --open                  # the map in your browser (127.0.0.1)
cartographer embed Shop.Billing.charge/2   # Markdown + Mermaid for an issue
```

`serve` opens one project's map at `http://127.0.0.1:7878/#project=NAME`, and
lists the registered projects at `/api/projects`. Both are described in
[docs/serve-api.md](docs/serve-api.md).

`cartographer help` lists every command and `cartographer <command> --help`
its flags. The queries (`status`, `find`, `show`, `callers`, `callees`,
`impact`, `path`, `table`, `context`, `uncalled`) take `--budget` and `--format json`;
`find`, `callers`, `callees`, `impact` and `uncalled` also page with
`--limit`/`--offset`.

### Code nobody calls

`cartographer uncalled [--repo NAME] [--context NAME]` lists the public
Elixir functions and the Go functions that have no real caller, by group:

| Group (`--kind`) | The function |
|---|---|
| `dead` | nobody calls it |
| `check` | no code but tests calls it by name, but its module is passed around and its name is written down where a call at runtime could use it, or its module uses a library cartographer doesn't know, which may call it: the row says where, and whether tests call it. Read that line first |
| `test-only` | only tests call it |
| `island` | only unused code, or code only tests call, calls it |
| `same-module` | only its own module (a Go package) calls it: it could be private |
| `same-context` | only its own context calls it |

The first four are listed; the last two are counted until `--kind` names
them. Framework callbacks, routes, module-level code, configuration and
scripts count as callers. Go methods and the other languages are counted as
not judged. `--max N` exits 1 when the groups `--kind` names (`dead` without
it) hold more than N functions, for a check that keeps the number down.

A function that only a person or a release script calls is `dead` until
`.cartographer/repo.toml` names it. Name those first: what they call comes
off the list too.

```toml
entrypoints = ["Shop.Release.rollback/2", "Shop.Release.migrate", "Shop.Console.*"]
```

A map built by an older cartographer didn't record all of these callers, so
`uncalled` refuses it: run `cartographer refresh`.

Use [`evidence`](docs/serve-api.md#evidence-at-a-revision) for pinned source, test and helper links.
Its `--format json` returns the versioned API object. Agents can use `map_evidence`.

The user config, `~/.config/cartographer/config.toml` (`$CARTOGRAPHER_CONFIG`,
or under `$XDG_CONFIG_HOME`), records local workspaces and published ones,
and where checkouts live when they aren't siblings of the repository you
are in:

```toml
checkout_roots = ["~/github", "~/src"]          # where project add looks for members (default ~/github)
local_workspaces = ["~/src/my-project-map"]   # written by workspace add <dir>; a hand-listed entry still needs it (it records the trust digest)
workspaces = ["my-org/my-project-map"]        # workspace add <owner/name>, pull
# auto_rebuild = false

[checkouts]
shop-worker = "~/src/shop-worker"   # repository name = local path
```

A checkout whose `origin` is a fork or mirror (a URL no workspace lists)
maps only through its `[checkouts]` entry; otherwise cartographer never
guesses across projects by directory name.

## Explain it

The map says what calls what; explanations say what the code is for. The
`cartographer:explain` skill has an agent write them on top of the map:
a one-line summary of each area (a grouping of contexts the agent
proposes) and entry point (route or LiveView event handler), tours that
follow the call graph from an entry point, and a business view of
domains, flows and steps, each step linked to the code that carries it out,
and a short overview of the project for its Start here page.

```sh
cartographer explain todo breakdown --kind area --from ~/scratch/admin-explain > todo.json
cartographer explain add batch.json --to ~/scratch/admin-explain   # checks, stamps, writes the files
cartographer explain list breakdown                               # what exists, and what went stale
cartographer explain remove summary:… --to ~/scratch/admin-explain # retire one whose code is gone
```

`todo` hands out JSON batches, each with the commit its repo was mapped at
and the fingerprints of every entity in it. `add` refuses an explanation
that cites anything the map doesn't have, a tour step no earlier step
calls, an area set that leaves a context out or holds one twice, and a
business flow with no steps or a step with no code; it stamps the batch's
fingerprints and writes one file per explanation into that repository's
`.cartographer/annotations/generated/`. They reach the map through a pull
request: after it merges and the map rebuilds, `status` counts them
(areas, modules with a summary, entry points inside a tour, flows) and
marks any whose code changed since as stale, `serve` shows them (a Start
here page, a Business page, and the summary at the top of each inspector,
with ⚠ on stale text), and `map_entity`,
`map_context` and `map_find` show the summary. Where a repository has no
routes or handlers (a Rust app), tours start from named functions nothing
in it calls, and `status` shows a tour count. The format is in
[docs/facts-format.md](docs/facts-format.md#generated-explanations).

## Publish snapshots from CI (optional)

Teammates without every checkout, and pull-request impact comments, use
snapshots published as releases of the workspace repository. Set
`publish = "my-org/my-project-map"` in `cartographer.toml` and call the
reusable workflows: `build-snapshot.yml` from the workspace repository (on
dispatch and weekly), and `pr-impact.yml` from each product repository's
pull requests for a sticky impact comment. Pin both the workflow ref
(`@v0.1.2`) and its `cartographer-version` input to the same release; the
workflows install exactly that binary.

The workflows need a token that can read every repository in the workspace.
Simplest: a `repo-token` secret holding a fine-grained personal access token
with *Contents: read* on each repository. Or a GitHub App (`app-id`,
`app-private-key`); its permissions apply to the whole installation, so
scope each token: the reusable workflows mint theirs with
`permission-contents: read`, and a product repository that dispatches a
rebuild on push mints its token with `repositories: <workspace repo>` and
`permission-contents: write`. To publish by hand:

```sh
cartographer build --fetch --import       # origin's revisions, needs GH_TOKEN for private repos
cartographer publish .cartographer/snapshots/build-1234
```

In your own CI, keep the token away from plugin code: `cartographer build
--fetch-only` clones or fetches the repositories without running plugins or
schema `prepare`, so only that step needs `GH_TOKEN`; build in a later step
without it.

## Use a published map

```sh
cartographer pull my-org/my-project-map   # once; later pulls are automatic (hourly)
cartographer status                        # snapshot, freshness against your checkouts
```

Private workspaces need a GitHub token: `GH_TOKEN`/`GITHUB_TOKEN`, else
`gh auth token` (a `gh` on PATH, or one installed globally with mise).
Pulled and locally built snapshots coexist: the newest one of the
workspace answers.

## Credentials and prompts

Cartographer never opens a password dialog. Every git and ssh process it
starts, including extractor plugins, mise and detached rebuilds, runs with no
askpass program and no git terminal prompt: `GIT_TERMINAL_PROMPT=0`, an empty
`GIT_ASKPASS` and `SSH_ASKPASS_REQUIRE=never`. ssh itself may still ask on
the terminal a cartographer process is attached to (a passphrase or host
key, for a fetch your git config sends over ssh). On macOS and Linux,
automatic rebuilds, whether a command, an MCP server or `serve` started
them, run as detached processes in their own session, with no terminal: they
never prompt in the agent's terminal, and they finish even after the process
that started them exits. Credentials come from the machine's own git credential helpers (`gh auth setup-git`, a keychain helper)
or a token. A fetch they can't answer fails, and shows as a failed cycle in
`status` and `project list`; it never opens a dialog. Two things are outside
this promise: a credential helper that opens a browser on its own, and a
program that replaces its whole environment. Your own ssh setup
(`GIT_SSH_COMMAND`, `GIT_SSH`, `core.sshCommand`) is respected.

## Store files

The default store is `carto.db` in the data directory
(`~/.local/share/cartographer`). From the next schema change, each schema gets
its own file (`carto-v5.db`, and so on), so an older cartographer can never
open a newer store. The newer version starts its file fresh and rebuilds the
maps. A project registered against the default store follows it.

## How it works

```text
repos ──git archive──▶ plugins ──facts v1──▶ snapshot (tar.gz release)
                                                   │ pull
                                     SQLite store ◀┘  (calls resolved, contexts,
                                          │            doc links, annotation freshness)
             CLI · MCP server · web UI ◀──┘
```

## License

MIT
