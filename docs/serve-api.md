# The `serve` API

`cartographer serve` answers on 127.0.0.1 only. The map UI reads the JSON endpoints under `/api/`. Other local tools can read them too: Sugarhouse frames the UI and lists projects through them. Every endpoint except `/api/snapshots` and `/api/projects` answers for one snapshot.

## Choosing the snapshot

| Parameter | Snapshot used |
|---|---|
| `?snapshot=ID` | that snapshot; 404 if it isn't imported |
| `?project=NAME` | the newest **main** build of project NAME (the only builds a registered project shows; a newer published or head snapshot of the same name is skipped) |
| neither | the default: the map of the directory `serve` started in, else the newest snapshot |

When both parameters are given, `snapshot` wins.

With no map at all, every snapshot-scoped endpoint is a 404 whose `error` starts `no map yet:` and tells the reader to register a project with `cartographer project add owner/name` (registering is the user's call).

A `?project=` that resolves to nothing is a 404 that says why:

- **`no project NAME`:** NAME isn't registered with this store, and the store holds no main build under that name.
- **`no map of project NAME yet: …`:** the project is registered but has no build. The rest of the message says whether its first build is running, has just started (the lookup starts a due build), failed (with the reason), or is off.

With `?project=`, `/api/status`'s `default_snapshot` is the project's newest main build. `/api/snapshots?project=NAME` lists only that project's main builds, newest first. Each entry carries `source` (`main`, `head` or `published`).

## The UI's address

The UI keeps the same choice in its hash: `#project=NAME` or `#snapshot=ID`. It sends the choice on every API call and keeps it while you move around the map. Changing either one reloads the page onto that snapshot's data.

A `#project=` page resolves its build once, through `/api/status`, then sends that `snapshot` on every other call. A background rebuild therefore never mixes two builds on one page. Reloading opens the newest build again.

**Copy link:**
- **On a `#project=` page:** the link keeps `project` and pins a snapshot only when you picked an older build. It keeps opening the newest build after rebuilds.
- **Without a project:** the link pins the snapshot, as before.

**Theme:** the UI is night (the Mapleset plum) by default and day as `data-theme="light"` on `<html>`. It picks, in order:

1. `?theme=light` or `?theme=dark` in the query string (not the hash), for a host that frames the UI;
2. the parent page's `data-theme` when framed on the same origin (any value containing `light` is day), followed live;
3. the choice made with the switch in the top bar, kept in localStorage;
4. the system's `prefers-color-scheme`.

With 1 or 2 in force the switch is hidden, since the host decides. Print, PDF and SVG exports always use day.

## `GET /api/projects`

Lists the projects registered with the store `serve` uses, as `cartographer project list` shows them for this store:

```json
{
  "projects": [
    {
      "name": "breakdown",
      "anchor": "Applesauce-Labs/breakdown-admin",
      "members": ["Applesauce-Labs/breakdown-admin", "Applesauce-Labs/breakdown-sites"],
      "last_snapshot": "snapshot-20261124T231630Z-…",
      "last_cycle": {"state": "built", "at": "2026-11-24T23:16:30Z"}
    }
  ],
  "problems": [{"file": "…/projects/old.json", "error": "…"}]
}
```

- **`last_snapshot`** is the newest main build, or `""` before the first one.
- **`last_cycle.state`** is `running`, `failed` (with `error`), `built` or `never`.
- **`problems`** lists registrations that couldn't be read. Its store is unknown, so a problem may belong to another store's project. The readable projects still come back.
- **A registry that can't be read at all** is a 500 with the cause, never an empty list.

## `GET /api/start`

What a project's Start here page shows, for the chosen snapshot (`?project=` or `?snapshot=` as above):

```json
{
  "snapshot": "snapshot-…",
  "overview": {"id": "overview:admin", "annotation": "overview:admin", "title": "Breakdown", "summary": "…", "body": "…", "status": "generated"},
  "repos": [
    {"name": "admin", "revision": "…", "areas": [
      {"id": "area:admin:estimates", "title": "Estimates", "summary": "…", "members": ["ctx:admin:Admin.Estimates"], "status": "generated", "stand_in": false}
    ]},
    {"name": "sales", "revision": "…", "areas": [
      {"id": "ctx:sales:internal/dialer", "title": "internal/dialer", "summary": "", "members": ["ctx:sales:internal/dialer"], "modules": 4, "status": "", "stand_in": true}
    ]}
  ],
  "tours": [{"id": "tour:…", "annotation": "tour:…", "title": "An estimate is created", "summary": "…", "about": "…", "repo": "admin", "steps": 5, "status": "generated"}],
  "domains": [{"id": "domain:admin:estimates", "annotation": "domain:admin:estimates", "title": "Estimates", "summary": "…", "flows": [{"id": "accept", "title": "Customer accepts an estimate", "steps": 3}], "status": "generated · stale"}],
  "coverage": {"repos": [{"repo": "admin", "areas": 12, "contexts": 292, "contexts_in_area": 292, "modules": 466, "modules_with_summary": 0, "entry_points": 709, "entry_points_in_tour": 41, "tours": 9, "entry_points_with_summary": 709, "stale": 3}], "domains": 4, "flows": 17, "explanations": 750, "stale": 3}
}
```

- **`overview`:** the project's generated overview (`about` `project:<name>`), or `null` until one is written.
- **`areas`:** a repo's generated areas; until it has some, its contexts stand in (`stand_in: true`).
- **`status`:** `generated`, or `generated · stale` when the code it was written against changed (show ⚠).
- **`coverage`:** the numbers `cartographer status` prints. Where a repo's entry points are only candidates (no routes or event handlers), `candidates` is true: show its tour count, not a percentage.
- Generated items also come back from `/api/annotations` (tours as draft journeys, domains with nested steps), each step with the item's own status and reasons, but never as catalog nodes or in an entity's `annotations`.

### Explanations on entities

`GET /api/entity/{id}` adds `explanation` for a module, route or context: the summary written about it (`id`, `kind`, `title`, `summary`, `body`, `status`, `stale`, `reasons`), or `null`. Each of a module's `functions` carries its own, or else its module's with `"of": "module"`. A context also carries `area`, the area that lists it, or `null`. The UI shows them at the top of the inspector, with ⚠ when `stale`.

## Evidence at a revision

`GET /api/evidence?snapshot=ID&repo=URL&revision=SHA&id=ENTITY` answers for one imported snapshot. Use the exact repository URL and full revision from `/api/snapshots`. Give the entity ID or exact label from `find`. Repeat `helper=ID` to check known fixture, driver or doc IDs in the same repo. The CLI accepts those IDs as trailing arguments. Agents can use `map_evidence` with `repo`, `revision`, `id` and optional `helpers` in their selected snapshot.

Version 1 returns the snapshot ID, requested repo and revision, status, optional anchor, links and `note`, which always reads "Source evidence only. No verification was run." Only `ok` resolved an anchor. `unavailable` means that revision of the repository is absent in this snapshot: nothing else is substituted, and `mapped` names the revisions the snapshot does hold for that URL. A map of working copies (`refresh --head`) answers `unavailable` for every revision with `working_copy: true`: its files may hold uncommitted edits, so it stands for no commit. `missing` means no exact anchor in this repo. For `ambiguous`, use an explicit ID or narrow the map. An unknown snapshot gives HTTP 404. The CLI prints every answer and exits 1 unless the status is `ok`.

- Source links carry the mapped repository name, revision and file location. Check these before using evidence across repositories. Expand any linked ID with `show` in the same snapshot.
- Callers, callees and test callers show static edges and their precision, up to eight each. For a module, package, context or file anchor they cover all its functions, and its own test functions that call them count as test callers. `omitted` counts further edges. Use `callers` or `callees` to explore them. Event provenance distinguishes sends to a shared handler. A single clause points back to its containing function.
- Handwritten citations carry their annotation review status, including fingerprint drift. Table mentions are candidates, from the anchor's functions (or a file anchor's file). Documentation links identify mentions. A helper tagged `supplied` was named by the caller. Check `missing_helpers` for broken references.
- These are pointers to code, never a test result. Missing links can also mean extraction gaps. For a helper's prerequisites and cleanup, follow the pinned code and documentation. No commands are executed by this lookup.

### Try a known test fixture

From this repository with the current CLI built, use a temporary store.

```sh
scratch=$(mktemp -d)
cartographer import testdata/workspace-mini/snapshot --db "$scratch/map.db"
cartographer evidence --db "$scratch/map.db" --snapshot snapshot-20261015T120000Z \
  https://github.com/example/shop-app aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa \
  Shop.Orders.total/1 file:shop-app:test/shop/orders_test.exs --format json
```

Look for the supplied helper and the separate test caller `Shop.OrdersTest.test_total/1`. Change the revision by one character and expect `unavailable`, the mapped `aaaa…` revision named but unused, and exit status 1. Remove the temporary store when finished.

### Project listing and a browser example

On a snapshot containing the Cartographer CLI at the checkout's commit, run

```sh
cartographer evidence https://github.com/shermanhuman/cartographer "$(git rev-parse HEAD)" \
  cartographer:cmd/cartographer.projectCmd/4 \
  cartographer:cmd/cartographer.cliProject/1 \
  cartographer:cmd/cartographer.TestProjectListStore/1
```

The first helper builds a temporary checkout from a local bare Git repository. To discover it independently, ask for evidence on `cartographer:cmd/cartographer.TestProjectCommands/1` and look for the `cliProject` callee. With Go and Git installed, `go test ./cmd/cartographer -run '^TestProjectCommands$' -count=1` exercises that helper and cleans up the checkout. In the standalone browser, select the same snapshot and inspect the function's source and callees.

Before #72 the second helper is absent. On a checkout containing #72, `go test ./cmd/cartographer -run '^TestProjectListStore$' -count=1` exercises a named store and the legacy empty value with Go and Git installed. The test cleans up its temporary directory.

For a Phoenix app use its mapped repository URL, revision and the full `handle_event/3` ID. Its callers are the template clicks and hook `pushEvent` calls that send each event, with their provenance; a single clause (`…handle_event/3|name`) links back to its function. Inspect each caller's provenance before selecting an entry point. Exercise those actions with the app's own test users and disposable data. A link to the handler alone cannot establish that access works.
